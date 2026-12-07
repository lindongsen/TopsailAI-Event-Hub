package unit

import (
	"context"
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

// labelRuleIDSequence makes every generated identifier unique within a process,
// so a leftover row from an interrupted run can never collide with a new one.
var labelRuleIDSequence atomic.Int64

// newLabelRuleRepository opens a repository over the test database.
//
// The pool is closed through t.Cleanup rather than a returned function: cleanup
// callbacks run last-in-first-out, so a row deletion registered after this call
// runs before the pool closes. Closing the pool with defer would run first and
// leave the rows behind.
func newLabelRuleRepository(t *testing.T) *repositories.LabelRuleRepository {
	t.Helper()
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	return repositories.NewLabelRuleRepository(conn.Conn())
}

// uniqueLabelRuleID returns an identifier that cannot collide with another test
// or another run of the same test.
func uniqueLabelRuleID(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("lrule_test_%s_%d_%d", t.Name(), time.Now().UnixNano(), labelRuleIDSequence.Add(1))
}

// sampleLabelRule builds a stored rule with the given identifier and priority.
func sampleLabelRule(id string, priority int) *models.LabelRule {
	now := time.Now().UTC().UnixMilli()
	return &models.LabelRule{
		ID:       id,
		Name:     "test label rule",
		Enabled:  true,
		Priority: priority,
		Conditions: []models.Condition{
			{Field: models.FieldType, Operator: models.OperatorEquals, Value: "auth.login"},
		},
		Labels:     map[string]string{"risk": "high"},
		CreateAtMs: now,
		UpdateAtMs: now,
	}
}

// removeLabelRules deletes the given rules after the test, before the pool closes.
func removeLabelRules(t *testing.T, repo *repositories.LabelRuleRepository, ids ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, id := range ids {
			// A rule already deleted by the test itself is not an error here.
			if err := repo.Delete(context.Background(), id); err != nil &&
				!errors.Is(err, repositories.ErrLabelRuleNotFound) {
				t.Logf("cleanup label rule %s: %v", id, err)
			}
		}
	})
}

// TestLabelRuleRepositoryRejectsNilConnection proves a repository built without a
// pool reports the problem instead of panicking.
func TestLabelRuleRepositoryRejectsNilConnection(t *testing.T) {
	repo := repositories.NewLabelRuleRepository(nil)

	_, err := repo.List(context.Background())
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	err = repo.Insert(context.Background(), sampleLabelRule("lrule_nil", 0))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}

// TestLabelRuleRepositoryInsertAndGet proves a stored rule round-trips with its
// conditions and labels intact.
func TestLabelRuleRepositoryInsertAndGet(t *testing.T) {
	repo := newLabelRuleRepository(t)
	id := uniqueLabelRuleID(t)
	removeLabelRules(t, repo, id)

	rule := sampleLabelRule(id, 10)
	rule.Labels = map[string]string{"risk": "high", "biz_domain": "settlement"}
	require.NoError(t, repo.Insert(context.Background(), rule))

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, id, found.ID)
	assert.Equal(t, "test label rule", found.Name)
	assert.True(t, found.Enabled)
	assert.Equal(t, 10, found.Priority)
	assert.Equal(t, rule.Labels, found.Labels)
	require.Len(t, found.Conditions, 1)
	assert.Equal(t, models.FieldType, found.Conditions[0].Field)
}

// TestLabelRuleRepositoryGetMissing proves an unknown identifier reports not found.
func TestLabelRuleRepositoryGetMissing(t *testing.T) {
	repo := newLabelRuleRepository(t)

	_, err := repo.GetByID(context.Background(), "lrule_absent_identifier")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrLabelRuleNotFound))
}

// TestLabelRuleRepositoryUpdate proves an update replaces the mutable fields.
func TestLabelRuleRepositoryUpdate(t *testing.T) {
	repo := newLabelRuleRepository(t)
	id := uniqueLabelRuleID(t)
	removeLabelRules(t, repo, id)

	rule := sampleLabelRule(id, 10)
	require.NoError(t, repo.Insert(context.Background(), rule))

	rule.Name = "renamed"
	rule.Priority = 50
	rule.Labels = map[string]string{"risk": "critical"}
	rule.UpdateAtMs = time.Now().UTC().UnixMilli()
	require.NoError(t, repo.Update(context.Background(), rule))

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, "renamed", found.Name)
	assert.Equal(t, 50, found.Priority)
	assert.Equal(t, "critical", found.Labels["risk"])
}

// TestLabelRuleRepositoryUpdateMissing proves updating an unknown rule reports
// not found rather than silently succeeding.
func TestLabelRuleRepositoryUpdateMissing(t *testing.T) {
	repo := newLabelRuleRepository(t)

	err := repo.Update(context.Background(), sampleLabelRule("lrule_absent_update", 0))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrLabelRuleNotFound))
}

// TestLabelRuleRepositoryDelete proves a delete removes the row and a second
// delete reports not found.
func TestLabelRuleRepositoryDelete(t *testing.T) {
	repo := newLabelRuleRepository(t)
	id := uniqueLabelRuleID(t)

	require.NoError(t, repo.Insert(context.Background(), sampleLabelRule(id, 10)))
	require.NoError(t, repo.Delete(context.Background(), id))

	err := repo.Delete(context.Background(), id)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrLabelRuleNotFound))
}

// TestLabelRuleRepositoryListOrdersByPriority proves the list is ordered by
// priority descending, which is the order label resolution depends on.
func TestLabelRuleRepositoryListOrdersByPriority(t *testing.T) {
	repo := newLabelRuleRepository(t)
	lowID := uniqueLabelRuleID(t)
	highID := uniqueLabelRuleID(t)
	removeLabelRules(t, repo, lowID, highID)

	require.NoError(t, repo.Insert(context.Background(), sampleLabelRule(lowID, 1)))
	require.NoError(t, repo.Insert(context.Background(), sampleLabelRule(highID, 999)))

	rules, err := repo.List(context.Background())
	require.NoError(t, err)

	highIndex, lowIndex := -1, -1
	for index, rule := range rules {
		if rule.ID == highID {
			highIndex = index
		}
		if rule.ID == lowID {
			lowIndex = index
		}
	}
	require.NotEqual(t, -1, highIndex)
	require.NotEqual(t, -1, lowIndex)
	assert.Less(t, highIndex, lowIndex, "the higher-priority rule must come first")
}

// TestLabelRuleRepositoryListEnabledExcludesDisabled proves a disabled rule is
// absent from the evaluation set but still present in the full list.
func TestLabelRuleRepositoryListEnabledExcludesDisabled(t *testing.T) {
	repo := newLabelRuleRepository(t)
	disabledID := uniqueLabelRuleID(t)
	removeLabelRules(t, repo, disabledID)

	rule := sampleLabelRule(disabledID, 10)
	rule.Enabled = false
	require.NoError(t, repo.Insert(context.Background(), rule))

	enabled, err := repo.ListEnabled(context.Background())
	require.NoError(t, err)
	for _, candidate := range enabled {
		assert.NotEqual(t, disabledID, candidate.ID,
			"a disabled rule must not appear in the evaluation set")
	}

	all, err := repo.List(context.Background())
	require.NoError(t, err)
	found := false
	for _, candidate := range all {
		if candidate.ID == disabledID {
			found = true
		}
	}
	assert.True(t, found, "a disabled rule must stay visible in the full list")
}
