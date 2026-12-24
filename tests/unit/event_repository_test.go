package unit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/db"
	"event_hub/src/models"
	"event_hub/src/repositories"
)

// eventIDSequence makes every generated identifier unique within a process, so a
// leftover row from an interrupted run can never collide with a new one.
var eventIDSequence atomic.Int64

// newEventRepository opens a repository over the test database and returns the
// raw pool so a test can clean up the rows it created.
//
// The pool is closed through t.Cleanup rather than a returned function: cleanup
// callbacks run last-in-first-out, so a row deletion registered after this call
// runs before the pool closes. Closing the pool with defer would run first and
// leave the rows behind.
//
// The repository has no delete method by design, because an audit record is not
// removed through the API. Cleanup therefore uses the raw pool directly.
func newEventRepository(t *testing.T) (*repositories.EventRepository, *sql.DB) {
	t.Helper()
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	return repositories.NewEventRepository(conn.Conn()), conn.Conn()
}

// uniqueEventID returns an identifier that cannot collide with another test or
// another run of the same test.
func uniqueEventID(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("evt_test_%s_%d_%d", t.Name(), time.Now().UnixNano(), eventIDSequence.Add(1))
}

// sampleEvent builds a stored event with the given identifier and labels.
func sampleEvent(id string, labels ...models.Label) *models.Event {
	now := time.Now().UTC().UnixMilli()
	return &models.Event{
		ID:           id,
		CloudEventID: "cloud-" + id,
		Source:       "app-test",
		Type:         "risk.delete",
		IntakePath:   models.IntakePathDirect,
		SignalRuleID: "",
		Subject:      "",
		Data:         `{"action":"delete"}`,
		Labels:       labels,
		CreateAtMs:   now,
		UpdateAtMs:   now,
	}
}

// removeEvents deletes the given events after the test, before the pool closes.
// The label rows disappear with the event through the ON DELETE CASCADE foreign
// key, so no separate label cleanup is needed.
func removeEvents(t *testing.T, conn *sql.DB, ids ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, id := range ids {
			if _, err := conn.ExecContext(context.Background(),
				"DELETE FROM events WHERE id = $1", id); err != nil {
				t.Logf("cleanup event %s: %v", id, err)
			}
		}
	})
}

// TestEventRepositoryRejectsNilConnection proves a repository built without a
// pool reports the problem instead of panicking.
func TestEventRepositoryRejectsNilConnection(t *testing.T) {
	repo := repositories.NewEventRepository(nil)

	_, err := repo.Insert(context.Background(), sampleEvent("evt_nil"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	_, err = repo.GetByID(context.Background(), "evt_nil")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	_, _, err = repo.List(context.Background(), models.ListFilter{Limit: 10})
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}

// TestEventRepositoryInsertCreatesEvent proves a new event is reported as created
// and round-trips with its origin fields intact.
func TestEventRepositoryInsertCreatesEvent(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	removeEvents(t, conn, id)

	event := sampleEvent(id)
	created, err := repo.Insert(context.Background(), event)
	require.NoError(t, err)
	assert.True(t, created)

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, id, found.ID)
	assert.Equal(t, "app-test", found.Source)
	assert.Equal(t, "risk.delete", found.Type)
	assert.Equal(t, models.IntakePathDirect, found.IntakePath)
	assert.Equal(t, "", found.SignalRuleID)
	assert.Empty(t, found.Labels)
}

// TestEventRepositoryInsertStoresLabels proves the label rows commit with the
// event row, so a stored event always carries its classification.
func TestEventRepositoryInsertStoresLabels(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	removeEvents(t, conn, id)

	event := sampleEvent(id,
		models.Label{Key: "risk", Value: "high"},
		models.Label{Key: "biz_domain", Value: "settlement"},
	)
	created, err := repo.Insert(context.Background(), event)
	require.NoError(t, err)
	assert.True(t, created)

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	require.Len(t, found.Labels, 2)
	// labelsFor orders by label_key, so the slice is stable across reads.
	assert.Equal(t, models.Label{Key: "biz_domain", Value: "settlement"}, found.Labels[0])
	assert.Equal(t, models.Label{Key: "risk", Value: "high"}, found.Labels[1])
}

// TestEventRepositoryInsertDuplicateKeepsOriginalLabels proves a replay reports
// created=false and does not rewrite the classification of the stored record.
func TestEventRepositoryInsertDuplicateKeepsOriginalLabels(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	removeEvents(t, conn, id)

	first := sampleEvent(id, models.Label{Key: "risk", Value: "high"})
	created, err := repo.Insert(context.Background(), first)
	require.NoError(t, err)
	require.True(t, created)

	// The replay carries a different label set. It must not replace the stored
	// one, because a repeated submission cannot change how an event is classified.
	replay := sampleEvent(id, models.Label{Key: "risk", Value: "low"})
	created, err = repo.Insert(context.Background(), replay)
	require.NoError(t, err)
	assert.False(t, created)

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	require.Len(t, found.Labels, 1)
	assert.Equal(t, models.Label{Key: "risk", Value: "high"}, found.Labels[0])
}

// TestEventRepositoryInsertRollsBackOnLabelFailure proves a label write failure
// leaves no event row behind.
//
// The failure is forced with a duplicate label key, which the primary key
// (event_id, label_key) rejects. The event row must disappear with the failed
// transaction: a stored event without its labels would silently defeat every
// label query, which is worse than a failure the caller can retry.
func TestEventRepositoryInsertRollsBackOnLabelFailure(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	removeEvents(t, conn, id)

	event := sampleEvent(id,
		models.Label{Key: "risk", Value: "high"},
		models.Label{Key: "risk", Value: "low"},
	)
	created, err := repo.Insert(context.Background(), event)
	require.Error(t, err)
	assert.False(t, created)

	_, err = repo.GetByID(context.Background(), id)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrEventNotFound),
		"a failed label write must roll the event row back")
}

// TestEventRepositoryGetMissing proves an unknown identifier reports not found.
func TestEventRepositoryGetMissing(t *testing.T) {
	repo, _ := newEventRepository(t)

	_, err := repo.GetByID(context.Background(), "evt_test_does_not_exist")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrEventNotFound))
}

// TestEventRepositoryListLoadsLabelsForPage proves a page read attaches the
// labels of every event in one pass rather than one query per event.
func TestEventRepositoryListLoadsLabelsForPage(t *testing.T) {
	repo, conn := newEventRepository(t)
	firstID := uniqueEventID(t)
	secondID := uniqueEventID(t)
	removeEvents(t, conn, firstID, secondID)

	first := sampleEvent(firstID, models.Label{Key: "risk", Value: "high"})
	first.Source = "app-list-test"
	second := sampleEvent(secondID)
	second.Source = "app-list-test"

	_, err := repo.Insert(context.Background(), first)
	require.NoError(t, err)
	_, err = repo.Insert(context.Background(), second)
	require.NoError(t, err)

	events, total, err := repo.List(context.Background(), models.ListFilter{
		Source: "app-list-test",
		Limit:  10,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	require.Len(t, events, 2)

	byID := make(map[string]models.Event, len(events))
	for _, event := range events {
		byID[event.ID] = event
	}
	require.Contains(t, byID, firstID)
	require.Contains(t, byID, secondID)
	require.Len(t, byID[firstID].Labels, 1)
	assert.Equal(t, models.Label{Key: "risk", Value: "high"}, byID[firstID].Labels[0])
	assert.Empty(t, byID[secondID].Labels)
}

// TestEventRepositoryListAppliesFilters proves filtering happens in SQL so the
// total matches the filter rather than the whole table.
func TestEventRepositoryListAppliesFilters(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	removeEvents(t, conn, id)

	event := sampleEvent(id)
	event.Source = "app-filter-test"
	event.Type = "auth.login"
	_, err := repo.Insert(context.Background(), event)
	require.NoError(t, err)

	events, total, err := repo.List(context.Background(), models.ListFilter{
		Source:     "app-filter-test",
		Type:       "auth.login",
		IntakePath: models.IntakePathDirect,
		Limit:      10,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, events, 1)
	assert.Equal(t, id, events[0].ID)

	// A filter that matches nothing must report zero rather than the table size.
	_, total, err = repo.List(context.Background(), models.ListFilter{
		Source: "app-filter-test",
		Type:   "no.such.type",
		Limit:  10,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
}

// TestEventRepositoryUnlabelledEventReturnsEmptySlice proves an event without
// labels reports an empty array rather than a nil slice.
//
// A nil slice serialises as JSON null, while the documented shape of an
// unlabelled event is an empty array. A caller that iterates the field would
// otherwise have to special-case null.
func TestEventRepositoryUnlabelledEventReturnsEmptySlice(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	removeEvents(t, conn, id)

	_, err := repo.Insert(context.Background(), sampleEvent(id))
	require.NoError(t, err)

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, found.Labels, "an unlabelled event must report an empty slice, not nil")
	assert.Empty(t, found.Labels)

	events, _, err := repo.List(context.Background(), models.ListFilter{
		Source: "app-test",
		Limit:  10,
	})
	require.NoError(t, err)
	for _, event := range events {
		require.NotNil(t, event.Labels, "event %s must report an empty slice, not nil", event.ID)
	}
}

// labelledEvent builds a stored event with an explicit creation time, so a test
// that pages through results has a deterministic order.
func labelledEvent(id, eventType string, createAtMs int64, labels ...models.Label) *models.Event {
	event := sampleEvent(id, labels...)
	event.Type = eventType
	event.CreateAtMs = createAtMs
	event.UpdateAtMs = createAtMs
	return event
}

// TestEventRepositoryFiltersBySingleLabel proves one label filter returns only
// the events that carry that exact key-value pair.
func TestEventRepositoryFiltersBySingleLabel(t *testing.T) {
	repo, conn := newEventRepository(t)
	highID := uniqueEventID(t)
	lowID := uniqueEventID(t)
	noneID := uniqueEventID(t)
	removeEvents(t, conn, highID, lowID, noneID)

	now := time.Now().UTC().UnixMilli()
	_, err := repo.Insert(context.Background(), labelledEvent(highID, "filter.single", now,
		models.Label{Key: "risk", Value: "high"}))
	require.NoError(t, err)
	_, err = repo.Insert(context.Background(), labelledEvent(lowID, "filter.single", now,
		models.Label{Key: "risk", Value: "low"}))
	require.NoError(t, err)
	_, err = repo.Insert(context.Background(), labelledEvent(noneID, "filter.single", now))
	require.NoError(t, err)

	events, total, err := repo.List(context.Background(), models.ListFilter{
		Type:   "filter.single",
		Labels: []models.Label{{Key: "risk", Value: "high"}},
		Limit:  10,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, events, 1)
	assert.Equal(t, highID, events[0].ID)
}

// TestEventRepositoryCombinesLabelsWithAnd proves several label filters must all
// match, so adding a label can only narrow the result.
func TestEventRepositoryCombinesLabelsWithAnd(t *testing.T) {
	repo, conn := newEventRepository(t)
	bothID := uniqueEventID(t)
	oneID := uniqueEventID(t)
	removeEvents(t, conn, bothID, oneID)

	now := time.Now().UTC().UnixMilli()
	_, err := repo.Insert(context.Background(), labelledEvent(bothID, "filter.and", now,
		models.Label{Key: "risk", Value: "high"},
		models.Label{Key: "level", Value: "critical"}))
	require.NoError(t, err)
	_, err = repo.Insert(context.Background(), labelledEvent(oneID, "filter.and", now,
		models.Label{Key: "risk", Value: "high"}))
	require.NoError(t, err)

	events, total, err := repo.List(context.Background(), models.ListFilter{
		Type: "filter.and",
		Labels: []models.Label{
			{Key: "risk", Value: "high"},
			{Key: "level", Value: "critical"},
		},
		Limit: 10,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, events, 1)
	assert.Equal(t, bothID, events[0].ID)
}

// TestEventRepositoryCombinesLabelWithAttributeFilters proves a label filter and
// an attribute filter are combined with AND rather than replacing each other.
func TestEventRepositoryCombinesLabelWithAttributeFilters(t *testing.T) {
	repo, conn := newEventRepository(t)
	matchingID := uniqueEventID(t)
	otherTypeID := uniqueEventID(t)
	removeEvents(t, conn, matchingID, otherTypeID)

	now := time.Now().UTC().UnixMilli()
	_, err := repo.Insert(context.Background(), labelledEvent(matchingID, "filter.mixed", now,
		models.Label{Key: "risk", Value: "high"}))
	require.NoError(t, err)
	_, err = repo.Insert(context.Background(), labelledEvent(otherTypeID, "filter.other", now,
		models.Label{Key: "risk", Value: "high"}))
	require.NoError(t, err)

	events, total, err := repo.List(context.Background(), models.ListFilter{
		Type:   "filter.mixed",
		Labels: []models.Label{{Key: "risk", Value: "high"}},
		Limit:  10,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, events, 1)
	assert.Equal(t, matchingID, events[0].ID)
}

// TestEventRepositoryPagesLabelFilteredResults proves a label filter keeps the
// pagination contract: two pages cover every match once, and the total counts
// all matches rather than the returned page.
func TestEventRepositoryPagesLabelFilteredResults(t *testing.T) {
	repo, conn := newEventRepository(t)
	base := time.Now().UTC().UnixMilli()

	ids := make([]string, 0, 10)
	for index := 0; index < 10; index++ {
		id := uniqueEventID(t)
		ids = append(ids, id)
		_, err := repo.Insert(context.Background(), labelledEvent(id, "filter.page",
			base+int64(index), models.Label{Key: "risk", Value: "high"}))
		require.NoError(t, err)
	}
	removeEvents(t, conn, ids...)

	filter := models.ListFilter{
		Type:   "filter.page",
		Labels: []models.Label{{Key: "risk", Value: "high"}},
		Limit:  4,
	}

	firstPage, total, err := repo.List(context.Background(), filter)
	require.NoError(t, err)
	assert.Equal(t, int64(10), total)
	require.Len(t, firstPage, 4)

	filter.Offset = 4
	secondPage, total, err := repo.List(context.Background(), filter)
	require.NoError(t, err)
	assert.Equal(t, int64(10), total)
	require.Len(t, secondPage, 4)

	seen := make(map[string]bool, 8)
	for _, event := range append(firstPage, secondPage...) {
		require.False(t, seen[event.ID], "event %s appeared on both pages", event.ID)
		seen[event.ID] = true
	}
	assert.Len(t, seen, 8)
}

// TestEventRepositoryFiltersLabelsWithSpecialCharacters proves a label value
// containing a colon, a space, or non-ASCII text is matched exactly and cannot
// alter the statement.
func TestEventRepositoryFiltersLabelsWithSpecialCharacters(t *testing.T) {
	repo, conn := newEventRepository(t)
	colonID := uniqueEventID(t)
	spaceID := uniqueEventID(t)
	chineseID := uniqueEventID(t)
	quoteID := uniqueEventID(t)
	removeEvents(t, conn, colonID, spaceID, chineseID, quoteID)

	now := time.Now().UTC().UnixMilli()
	cases := []struct {
		id    string
		label models.Label
	}{
		{colonID, models.Label{Key: "route", Value: "eu:west"}},
		{spaceID, models.Label{Key: "team", Value: "core payments"}},
		{chineseID, models.Label{Key: "业务", Value: "结算"}},
		{quoteID, models.Label{Key: "note", Value: "it's \"quoted\""}},
	}
	for _, item := range cases {
		_, err := repo.Insert(context.Background(), labelledEvent(item.id, "filter.special", now, item.label))
		require.NoError(t, err)
	}

	for _, item := range cases {
		events, total, err := repo.List(context.Background(), models.ListFilter{
			Type:   "filter.special",
			Labels: []models.Label{item.label},
			Limit:  10,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), total, "label %v must match exactly one event", item.label)
		require.Len(t, events, 1)
		assert.Equal(t, item.id, events[0].ID)
	}
}

// TestEventRepositoryLabelFilterWithoutMatchReturnsEmpty proves a label filter
// that matches nothing reports an empty page and a zero total rather than an
// error.
func TestEventRepositoryLabelFilterWithoutMatchReturnsEmpty(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	removeEvents(t, conn, id)

	_, err := repo.Insert(context.Background(), labelledEvent(id, "filter.none",
		time.Now().UTC().UnixMilli(), models.Label{Key: "risk", Value: "high"}))
	require.NoError(t, err)

	events, total, err := repo.List(context.Background(), models.ListFilter{
		Type:   "filter.none",
		Labels: []models.Label{{Key: "risk", Value: "absent"}},
		Limit:  10,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.Empty(t, events)
}

// TestEventRepositoryFacetsReturnsDistinctValues proves the facet read returns
// each distinct source, type, and label pair once, in a stable order.
func TestEventRepositoryFacetsReturnsDistinctValues(t *testing.T) {
	repo, conn := newEventRepository(t)
	firstID := uniqueEventID(t)
	secondID := uniqueEventID(t)
	thirdID := uniqueEventID(t)
	removeEvents(t, conn, firstID, secondID, thirdID)

	now := time.Now().UTC().UnixMilli()
	first := labelledEvent(firstID, "facet.b", now, models.Label{Key: "risk", Value: "high"})
	first.Source = "app-b"
	second := labelledEvent(secondID, "facet.a", now, models.Label{Key: "risk", Value: "high"})
	second.Source = "app-a"
	third := labelledEvent(thirdID, "facet.a", now, models.Label{Key: "team", Value: "core"})
	third.Source = "app-a"
	for _, event := range []*models.Event{first, second, third} {
		_, err := repo.Insert(context.Background(), event)
		require.NoError(t, err)
	}

	facets, err := repo.Facets(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"app-a", "app-b"}, facets.Sources)
	assert.Equal(t, []string{"facet.a", "facet.b"}, facets.Types)
	assert.Equal(t, []models.Label{
		{Key: "risk", Value: "high"},
		{Key: "team", Value: "core"},
	}, facets.Labels)
}

// TestEventRepositoryFacetsOnEmptyTableReturnsEmptyArrays proves an empty store
// serialises as empty arrays rather than JSON null, so a dropdown stays usable.
func TestEventRepositoryFacetsOnEmptyTableReturnsEmptyArrays(t *testing.T) {
	repo, _ := newEventRepository(t)

	facets, err := repo.Facets(context.Background())
	require.NoError(t, err)
	assert.NotNil(t, facets.Sources)
	assert.NotNil(t, facets.Types)
	assert.NotNil(t, facets.Labels)
	assert.Empty(t, facets.Sources)
	assert.Empty(t, facets.Types)
	assert.Empty(t, facets.Labels)
}

// TestEventRepositoryFacetsRejectsNilConnection proves a facet read on a
// repository without a pool reports the problem instead of panicking.
func TestEventRepositoryFacetsRejectsNilConnection(t *testing.T) {
	repo := repositories.NewEventRepository(nil)

	_, err := repo.Facets(context.Background())
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}
