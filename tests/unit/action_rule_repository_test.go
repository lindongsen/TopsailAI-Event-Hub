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

// actionRuleIDSequence makes every generated identifier unique within a process,
// so a leftover row from an interrupted run can never collide with a new one.
var actionRuleIDSequence atomic.Int64

// newActionRuleRepository opens a repository over the test database.
//
// The pool is closed through t.Cleanup rather than a returned function: cleanup
// callbacks run last-in-first-out, so a row deletion registered after this call
// runs before the pool closes. Closing the pool with defer would run first and
// leave the rows behind.
func newActionRuleRepository(t *testing.T) *repositories.ActionRuleRepository {
	t.Helper()
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	return repositories.NewActionRuleRepository(conn.Conn())
}

// uniqueActionRuleID returns an identifier that cannot collide with another test
// or another run of the same test.
func uniqueActionRuleID(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("arule_test_%s_%d_%d", t.Name(), time.Now().UnixNano(), actionRuleIDSequence.Add(1))
}

// sampleActionRule builds a stored rule with the given identifier and priority.
func sampleActionRule(id string, priority int) *models.ActionRule {
	now := time.Now().UTC().UnixMilli()
	return &models.ActionRule{
		ID:       id,
		Name:     "test action rule",
		Enabled:  true,
		Priority: priority,
		Conditions: []models.Condition{
			{Field: models.FieldType, Operator: models.OperatorEquals, Value: "risk.delete"},
		},
		ChannelID:  "chan_test_destination",
		CreateAtMs: now,
		UpdateAtMs: now,
	}
}

// removeActionRules deletes the given rules after the test, before the pool closes.
func removeActionRules(t *testing.T, repo *repositories.ActionRuleRepository, ids ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, id := range ids {
			// A rule already deleted by the test itself is not an error here.
			if err := repo.Delete(context.Background(), id); err != nil &&
				!errors.Is(err, repositories.ErrActionRuleNotFound) {
				t.Logf("cleanup action rule %s: %v", id, err)
			}
		}
	})
}

// TestActionRuleRepositoryRejectsNilConnection proves a repository built without a
// pool reports the problem instead of panicking.
func TestActionRuleRepositoryRejectsNilConnection(t *testing.T) {
	repo := repositories.NewActionRuleRepository(nil)

	_, err := repo.List(context.Background())
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	err = repo.Insert(context.Background(), sampleActionRule("arule_nil", 0))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	_, err = repo.GetByID(context.Background(), "arule_nil")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}

// TestActionRuleRepositoryInsertAndGet proves a stored rule round-trips with its
// conditions and channel intact.
func TestActionRuleRepositoryInsertAndGet(t *testing.T) {
	repo := newActionRuleRepository(t)
	id := uniqueActionRuleID(t)
	removeActionRules(t, repo, id)

	rule := sampleActionRule(id, 10)
	rule.Conditions = []models.Condition{
		{Field: models.FieldType, Operator: models.OperatorEquals, Value: "risk.delete"},
		{Field: models.LabelPrefix + "risk", Operator: models.OperatorEquals, Value: "high"},
	}
	require.NoError(t, repo.Insert(context.Background(), rule))

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, id, found.ID)
	assert.Equal(t, "test action rule", found.Name)
	assert.True(t, found.Enabled)
	assert.Equal(t, 10, found.Priority)
	assert.Equal(t, "chan_test_destination", found.ChannelID)
	require.Len(t, found.Conditions, 2)
	assert.Equal(t, models.LabelPrefix+"risk", found.Conditions[1].Field)
}

// TestActionRuleRepositoryGetMissing proves an unknown identifier reports not
// found.
func TestActionRuleRepositoryGetMissing(t *testing.T) {
	repo := newActionRuleRepository(t)

	_, err := repo.GetByID(context.Background(), "arule_absent_identifier")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrActionRuleNotFound))
}

// TestActionRuleRepositoryUpdate proves an update replaces the mutable fields.
func TestActionRuleRepositoryUpdate(t *testing.T) {
	repo := newActionRuleRepository(t)
	id := uniqueActionRuleID(t)
	removeActionRules(t, repo, id)

	rule := sampleActionRule(id, 10)
	require.NoError(t, repo.Insert(context.Background(), rule))

	rule.Name = "renamed"
	rule.Priority = 50
	rule.ChannelID = "chan_other_destination"
	rule.UpdateAtMs = time.Now().UTC().UnixMilli()
	require.NoError(t, repo.Update(context.Background(), rule))

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, "renamed", found.Name)
	assert.Equal(t, 50, found.Priority)
	assert.Equal(t, "chan_other_destination", found.ChannelID)
}

// TestActionRuleRepositoryUpdateMissing proves updating an unknown rule reports
// not found rather than silently succeeding.
func TestActionRuleRepositoryUpdateMissing(t *testing.T) {
	repo := newActionRuleRepository(t)

	err := repo.Update(context.Background(), sampleActionRule("arule_absent_update", 0))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrActionRuleNotFound))
}

// TestActionRuleRepositoryDelete proves a delete removes the row and a second
// delete reports not found.
func TestActionRuleRepositoryDelete(t *testing.T) {
	repo := newActionRuleRepository(t)
	id := uniqueActionRuleID(t)

	require.NoError(t, repo.Insert(context.Background(), sampleActionRule(id, 10)))
	require.NoError(t, repo.Delete(context.Background(), id))

	err := repo.Delete(context.Background(), id)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrActionRuleNotFound))
}

// TestActionRuleRepositoryListOrdersByPriority proves the list is ordered by
// priority descending, which is the order delivery planning depends on.
func TestActionRuleRepositoryListOrdersByPriority(t *testing.T) {
	repo := newActionRuleRepository(t)
	lowID := uniqueActionRuleID(t)
	highID := uniqueActionRuleID(t)
	removeActionRules(t, repo, lowID, highID)

	require.NoError(t, repo.Insert(context.Background(), sampleActionRule(lowID, 1)))
	require.NoError(t, repo.Insert(context.Background(), sampleActionRule(highID, 999)))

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

// TestActionRuleRepositoryListEnabledExcludesDisabled proves a disabled rule is
// absent from the planning set but still present in the full list.
func TestActionRuleRepositoryListEnabledExcludesDisabled(t *testing.T) {
	repo := newActionRuleRepository(t)
	disabledID := uniqueActionRuleID(t)
	removeActionRules(t, repo, disabledID)

	rule := sampleActionRule(disabledID, 10)
	rule.Enabled = false
	require.NoError(t, repo.Insert(context.Background(), rule))

	enabled, err := repo.ListEnabled(context.Background())
	require.NoError(t, err)
	for _, candidate := range enabled {
		assert.NotEqual(t, disabledID, candidate.ID,
			"a disabled rule must not appear in the planning set")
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
