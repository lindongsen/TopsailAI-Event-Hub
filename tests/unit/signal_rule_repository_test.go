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

// ruleIDSequence makes every generated identifier unique within a process, so a
// leftover row from an interrupted run can never collide with a new one.
var ruleIDSequence atomic.Int64

// newSignalRuleRepository opens a repository over the test database.
//
// The pool is closed through t.Cleanup rather than a returned function: cleanup
// callbacks run last-in-first-out, so a row deletion registered after this call
// runs before the pool closes. Closing the pool with defer would run first and
// leave the rows behind.
func newSignalRuleRepository(t *testing.T) *repositories.SignalRuleRepository {
	t.Helper()
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	return repositories.NewSignalRuleRepository(conn.Conn())
}

// uniqueRuleID returns an identifier that cannot collide with another test or
// another run of the same test.
func uniqueRuleID(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("rule_test_%s_%d_%d", t.Name(), time.Now().UnixNano(), ruleIDSequence.Add(1))
}

// sampleRule builds a stored rule with the given identifier.
func sampleRule(id string, priority int) *models.SignalRule {
	now := time.Now().UTC().UnixMilli()
	return &models.SignalRule{
		ID:       id,
		Name:     "test rule",
		Enabled:  true,
		Priority: priority,
		Conditions: []models.Condition{
			{Field: models.FieldType, Operator: models.OperatorEquals, Value: "log.error"},
		},
		CreateAtMs: now,
		UpdateAtMs: now,
	}
}

// removeRules deletes the given rules after the test, before the pool closes.
func removeRules(t *testing.T, repo *repositories.SignalRuleRepository, ids ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, id := range ids {
			_ = repo.Delete(context.Background(), id)
		}
	})
}

// TestSignalRuleRepositoryWithoutConnection proves every method reports an
// unavailable repository instead of panicking on a nil pool.
func TestSignalRuleRepositoryWithoutConnection(t *testing.T) {
	repo := repositories.NewSignalRuleRepository(nil)
	ctx := context.Background()

	assert.True(t, errors.Is(repo.Insert(ctx, sampleRule("rule_x", 1)), repositories.ErrRepositoryUnavailable))
	assert.True(t, errors.Is(repo.Update(ctx, sampleRule("rule_x", 1)), repositories.ErrRepositoryUnavailable))
	assert.True(t, errors.Is(repo.Delete(ctx, "rule_x"), repositories.ErrRepositoryUnavailable))

	_, err := repo.GetByID(ctx, "rule_x")
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	_, err = repo.List(ctx)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	_, err = repo.ListEnabled(ctx)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}

// TestSignalRuleRepositoryInsertAndGet proves a stored rule round-trips with its
// conditions intact.
func TestSignalRuleRepositoryInsertAndGet(t *testing.T) {
	repo := newSignalRuleRepository(t)
	ctx := context.Background()

	id := uniqueRuleID(t)
	removeRules(t, repo, id)

	rule := sampleRule(id, 10)
	require.NoError(t, repo.Insert(ctx, rule))

	stored, err := repo.GetByID(ctx, id)
	require.NoError(t, err)

	assert.Equal(t, id, stored.ID)
	assert.Equal(t, "test rule", stored.Name)
	assert.True(t, stored.Enabled)
	assert.Equal(t, 10, stored.Priority)
	require.Len(t, stored.Conditions, 1)
	assert.Equal(t, models.FieldType, stored.Conditions[0].Field)
	assert.Equal(t, models.OperatorEquals, stored.Conditions[0].Operator)
	assert.Equal(t, "log.error", stored.Conditions[0].Value)
	assert.Equal(t, rule.CreateAtMs, stored.CreateAtMs)
}

// TestSignalRuleRepositoryGetMissing proves an unknown identifier reports not
// found rather than an empty rule.
func TestSignalRuleRepositoryGetMissing(t *testing.T) {
	repo := newSignalRuleRepository(t)

	_, err := repo.GetByID(context.Background(), "rule_does_not_exist")
	assert.True(t, errors.Is(err, repositories.ErrSignalRuleNotFound))
}

// TestSignalRuleRepositoryUpdateChangesFields proves an update replaces the
// mutable fields and reports a missing rule as not found.
func TestSignalRuleRepositoryUpdateChangesFields(t *testing.T) {
	repo := newSignalRuleRepository(t)
	ctx := context.Background()

	id := uniqueRuleID(t)
	removeRules(t, repo, id)
	require.NoError(t, repo.Insert(ctx, sampleRule(id, 10)))

	updated := sampleRule(id, 99)
	updated.Name = "renamed rule"
	updated.Enabled = false
	updated.UpdateAtMs = time.Now().UTC().UnixMilli() + 1000
	require.NoError(t, repo.Update(ctx, updated))

	stored, err := repo.GetByID(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "renamed rule", stored.Name)
	assert.False(t, stored.Enabled)
	assert.Equal(t, 99, stored.Priority)
	assert.Equal(t, updated.UpdateAtMs, stored.UpdateAtMs)

	missing := sampleRule("rule_does_not_exist", 1)
	assert.True(t, errors.Is(repo.Update(ctx, missing), repositories.ErrSignalRuleNotFound))
}

// TestSignalRuleRepositoryDeleteRemovesRule proves a delete removes the row and a
// second delete reports not found.
func TestSignalRuleRepositoryDeleteRemovesRule(t *testing.T) {
	repo := newSignalRuleRepository(t)
	ctx := context.Background()

	id := uniqueRuleID(t)
	removeRules(t, repo, id)
	require.NoError(t, repo.Insert(ctx, sampleRule(id, 10)))

	require.NoError(t, repo.Delete(ctx, id))
	_, err := repo.GetByID(ctx, id)
	assert.True(t, errors.Is(err, repositories.ErrSignalRuleNotFound))
	assert.True(t, errors.Is(repo.Delete(ctx, id), repositories.ErrSignalRuleNotFound))
}

// TestSignalRuleRepositoryListOrdersByPriority proves both list methods return
// rules in evaluation order, so the service can take the first match.
func TestSignalRuleRepositoryListOrdersByPriority(t *testing.T) {
	repo := newSignalRuleRepository(t)
	ctx := context.Background()

	lowID := uniqueRuleID(t) + "_low"
	highID := uniqueRuleID(t) + "_high"
	offID := uniqueRuleID(t) + "_off"
	removeRules(t, repo, lowID, highID, offID)

	require.NoError(t, repo.Insert(ctx, sampleRule(lowID, 1)))
	require.NoError(t, repo.Insert(ctx, sampleRule(highID, 100)))
	disabled := sampleRule(offID, 50)
	disabled.Enabled = false
	require.NoError(t, repo.Insert(ctx, disabled))

	all, err := repo.List(ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(all), 3)
	assert.Less(t, indexOfRule(all, highID), indexOfRule(all, lowID),
		"higher priority must come first")

	enabled, err := repo.ListEnabled(ctx)
	require.NoError(t, err)
	assert.Equal(t, -1, indexOfRule(enabled, offID),
		"a disabled rule must not be returned by ListEnabled")
	assert.Less(t, indexOfRule(enabled, highID), indexOfRule(enabled, lowID))
}

// indexOfRule returns the position of a rule identifier, or -1 when absent.
func indexOfRule(rules []models.SignalRule, id string) int {
	for index := range rules {
		if rules[index].ID == id {
			return index
		}
	}
	return -1
}
