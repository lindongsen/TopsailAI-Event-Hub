package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"event_hub/src/db"
	"event_hub/src/models"
)

// ErrDeliveryNotFound reports that no stored delivery matches the identifier.
var ErrDeliveryNotFound = errors.New("delivery not found")

// DeliveryRepository owns reads and writes of the deliveries table.
//
// It is the only component that knows the delivery SQL. The worker depends on it
// through an interface so the retry policy can be verified without a live
// database.
type DeliveryRepository struct {
	conn    *sql.DB
	dialect db.Dialect
}

// NewDeliveryRepository builds a repository over the given pool.
//
// The dialect is required because the claim query is the one statement whose
// concurrency control differs between engines.
func NewDeliveryRepository(conn *sql.DB, dialect db.Dialect) *DeliveryRepository {
	return &DeliveryRepository{conn: conn, dialect: dialect}
}

// available reports whether the repository can reach a connection pool.
func (r *DeliveryRepository) available() error {
	if r == nil || r.conn == nil {
		return ErrRepositoryUnavailable
	}
	return nil
}

// InsertTx writes one delivery row inside the caller's transaction.
//
// The delivery intent must commit with the event that produced it. Writing the
// row after the event commits would leave a window where a stored event has no
// delivery row, and that window is a silently lost action: the event looks
// complete, the query returns it, and nobody is ever notified.
func InsertTx(ctx context.Context, tx *sql.Tx, delivery *models.Delivery) error {
	if tx == nil {
		return fmt.Errorf("insert delivery: no transaction")
	}

	query := `
		INSERT INTO deliveries (
			id, event_id, action_rule_id, channel_id, status, attempts,
			last_error, create_at_ms, update_at_ms
		) VALUES (` + placeholders(1, 9) + `)`

	if _, err := tx.ExecContext(ctx, query,
		delivery.ID, delivery.EventID, delivery.ActionRuleID, delivery.ChannelID,
		delivery.Status, delivery.Attempts, delivery.LastError,
		delivery.CreateAtMs, delivery.UpdateAtMs); err != nil {
		return fmt.Errorf("insert delivery: %w", err)
	}
	return nil
}

// ClaimPending reserves up to limit pending deliveries for one worker and
// increments their attempt counters.
//
// The attempt counter is incremented before the HTTP call, not after it. A worker
// that crashes mid-call therefore leaves a row that is still pending and already
// counted, so the delivery is retried and the attempt budget still bounds the
// total number of tries. Incrementing afterwards would let a crash loop retry
// forever without ever consuming the budget.
//
// A row is eligible only when next_attempt_at_ms has passed. Without that filter
// the backoff would exist only in the service layer and every poll tick would
// retry immediately, burning the whole attempt budget in a few seconds and
// turning a short destination outage into a dead action.
//
// Two workers must not claim the same row. PostgreSQL enforces that with
// FOR UPDATE SKIP LOCKED: a second worker skips a locked row instead of blocking
// on it and then delivering the same action again. SQLite has no row locking, so
// it relies on its single-writer transaction instead: the pool holds one
// connection and the transaction begins as an immediate (write) transaction, so a
// second claim cannot read the same rows until the first commits.
func (r *DeliveryRepository) ClaimPending(ctx context.Context, limit, maxAttempts int, nowMs int64) ([]models.Delivery, error) {
	if err := r.available(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		return []models.Delivery{}, nil
	}

	tx, err := r.conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin delivery claim transaction: %w", err)
	}
	// Rollback is a no-op after a successful commit, so every early return
	// leaves no half-claimed row behind.
	defer func() { _ = tx.Rollback() }()

	selectQuery := `
		SELECT id, event_id, action_rule_id, channel_id, status, attempts,
		       last_error, create_at_ms, update_at_ms, next_attempt_at_ms,
		       result_status, result
		FROM deliveries
		WHERE status = $1 AND attempts < $2 AND next_attempt_at_ms <= $3
		ORDER BY create_at_ms ASC, id ASC
		LIMIT $4`
	if !r.dialect.IsSQLite() {
		selectQuery += `
		FOR UPDATE SKIP LOCKED`
	}

	rows, err := tx.QueryContext(ctx, selectQuery,
		models.DeliveryStatusPending, maxAttempts, nowMs, limit)
	if err != nil {
		return nil, fmt.Errorf("select pending deliveries: %w", err)
	}

	claimed := make([]models.Delivery, 0, limit)
	for rows.Next() {
		var delivery models.Delivery
		if err := rows.Scan(&delivery.ID, &delivery.EventID, &delivery.ActionRuleID,
			&delivery.ChannelID, &delivery.Status, &delivery.Attempts,
			&delivery.LastError, &delivery.CreateAtMs, &delivery.UpdateAtMs,
			&delivery.NextAttemptAtMs, &delivery.ResultStatus, &delivery.Result); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan pending delivery: %w", err)
		}
		claimed = append(claimed, delivery)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate pending deliveries: %w", err)
	}
	rows.Close()

	if len(claimed) == 0 {
		return claimed, nil
	}

	const updateQuery = `
		UPDATE deliveries
		SET attempts = attempts + 1, update_at_ms = $2
		WHERE id = $1`

	for index := range claimed {
		claimed[index].Attempts++
		claimed[index].UpdateAtMs = nowMs
		if _, err := tx.ExecContext(ctx, updateQuery, claimed[index].ID, nowMs); err != nil {
			return nil, fmt.Errorf("claim delivery %s: %w", claimed[index].ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit delivery claim transaction: %w", err)
	}
	return claimed, nil
}

// MarkDelivered records a successful attempt.
//
// The result status is derived from the transition rather than passed in, so the
// stored outcome can never disagree with the status it was written with: a
// delivered row is a success and nothing else.
func (r *DeliveryRepository) MarkDelivered(ctx context.Context, id, result string, nowMs int64) error {
	return r.updateStatus(ctx, id, models.DeliveryStatusDelivered, models.DeliveryResultSuccess, "", result, nowMs)
}

// MarkRetry records a failed attempt that stays pending for another try.
//
// The row keeps status pending so the backlog an operator sees is exactly the set
// of deliveries still waiting for a successful attempt. nextAttemptAtMs is the
// earliest time the next attempt may run, which is how the backoff is enforced:
// the claim query skips a row until that moment arrives.
func (r *DeliveryRepository) MarkRetry(ctx context.Context, id, lastError, result string, nowMs, nextAttemptAtMs int64) error {
	if err := r.available(); err != nil {
		return err
	}

	const query = `
		UPDATE deliveries
		SET status = $2, last_error = $3, update_at_ms = $4, next_attempt_at_ms = $5,
		    result_status = $6, result = $7
		WHERE id = $1`

	affected, err := r.execUpdate(ctx, query, id, models.DeliveryStatusPending, lastError,
		nowMs, nextAttemptAtMs, models.DeliveryResultFailure, result)
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDeliveryNotFound
	}
	return nil
}

// MarkDead records that the attempt budget is exhausted.
//
// A dead delivery is kept rather than deleted: it is the evidence that an action
// was never delivered, and deleting it would erase the only trace of the loss.
func (r *DeliveryRepository) MarkDead(ctx context.Context, id, lastError, result string, nowMs int64) error {
	return r.updateStatus(ctx, id, models.DeliveryStatusDead, models.DeliveryResultFailure, lastError, result, nowMs)
}

// updateStatus writes one status transition that needs no retry schedule.
//
// resultStatus is passed in rather than derived from status because the two
// transitions that reach here disagree: a delivered row is a success, while a
// dead row is a failure. Deriving it would make one of the two wrong.
func (r *DeliveryRepository) updateStatus(ctx context.Context, id, status, resultStatus, lastError, result string, nowMs int64) error {
	if err := r.available(); err != nil {
		return err
	}

	const query = `
		UPDATE deliveries
		SET status = $2, last_error = $3, update_at_ms = $4,
		    result_status = $5, result = $6
		WHERE id = $1`

	affected, err := r.execUpdate(ctx, query, id, status, lastError, nowMs, resultStatus, result)
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDeliveryNotFound
	}
	return nil
}

// execUpdate runs one delivery update and returns how many rows it changed.
func (r *DeliveryRepository) execUpdate(ctx context.Context, query string, args ...any) (int64, error) {
	result, err := r.conn.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("update delivery: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("update delivery rows affected: %w", err)
	}
	return affected, nil
}

// GetByID returns one stored delivery or ErrDeliveryNotFound.
func (r *DeliveryRepository) GetByID(ctx context.Context, id string) (*models.Delivery, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, event_id, action_rule_id, channel_id, status, attempts,
		       last_error, create_at_ms, update_at_ms, next_attempt_at_ms,
		       result_status, result
		FROM deliveries
		WHERE id = $1`

	var delivery models.Delivery
	err := r.conn.QueryRowContext(ctx, query, id).Scan(
		&delivery.ID, &delivery.EventID, &delivery.ActionRuleID, &delivery.ChannelID,
		&delivery.Status, &delivery.Attempts, &delivery.LastError,
		&delivery.CreateAtMs, &delivery.UpdateAtMs, &delivery.NextAttemptAtMs,
		&delivery.ResultStatus, &delivery.Result)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDeliveryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get delivery: %w", err)
	}
	return &delivery, nil
}

// List returns stored deliveries matching the filter plus the total match count.
//
// Every filter is applied in SQL so pagination stays correct: filtering after
// fetching a page would return short pages and a wrong total.
func (r *DeliveryRepository) List(ctx context.Context, filter models.DeliveryFilter) ([]models.Delivery, int64, error) {
	if err := r.available(); err != nil {
		return nil, 0, err
	}

	var conditions []string
	var args []any

	if filter.EventID != "" {
		args = append(args, filter.EventID)
		conditions = append(conditions, "event_id = "+placeholder(len(args)))
	}
	if filter.ChannelID != "" {
		args = append(args, filter.ChannelID)
		conditions = append(conditions, "channel_id = "+placeholder(len(args)))
	}
	if filter.Status != "" {
		args = append(args, filter.Status)
		conditions = append(conditions, "status = "+placeholder(len(args)))
	}
	if filter.ActionRuleID != "" {
		args = append(args, filter.ActionRuleID)
		conditions = append(conditions, "action_rule_id = "+placeholder(len(args)))
	}
	if filter.ResultStatus != "" {
		args = append(args, filter.ResultStatus)
		conditions = append(conditions, "result_status = "+placeholder(len(args)))
	}

	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	var total int64
	if err := r.conn.QueryRowContext(ctx, "SELECT count(*) FROM deliveries"+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count deliveries: %w", err)
	}

	// ORDER BY is mandatory: without it the physical order is unspecified and
	// pagination could repeat or skip rows between pages.
	query := `
		SELECT id, event_id, action_rule_id, channel_id, status, attempts,
		       last_error, create_at_ms, update_at_ms, next_attempt_at_ms,
		       result_status, result
		FROM deliveries` + where + `
		ORDER BY create_at_ms DESC, id ASC
		LIMIT ` + placeholder(len(args)+1) + ` OFFSET ` + placeholder(len(args)+2)

	listArgs := append(append([]any{}, args...), filter.Limit, filter.Offset)

	rows, err := r.conn.QueryContext(ctx, query, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list deliveries: %w", err)
	}
	defer rows.Close()

	deliveries := make([]models.Delivery, 0, filter.Limit)
	for rows.Next() {
		var delivery models.Delivery
		if err := rows.Scan(&delivery.ID, &delivery.EventID, &delivery.ActionRuleID,
			&delivery.ChannelID, &delivery.Status, &delivery.Attempts,
			&delivery.LastError, &delivery.CreateAtMs, &delivery.UpdateAtMs,
			&delivery.NextAttemptAtMs, &delivery.ResultStatus, &delivery.Result); err != nil {
			return nil, 0, fmt.Errorf("scan delivery: %w", err)
		}
		deliveries = append(deliveries, delivery)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate deliveries: %w", err)
	}
	return deliveries, total, nil
}

// CountPending returns how many deliveries are still waiting for a successful
// attempt.
//
// The backlog is computed on demand rather than tracked in memory. A tracked
// gauge drifts the moment a worker crashes between claiming a row and recording
// the outcome, and a drifted gauge is worse than no gauge because it looks
// authoritative. A count over the table cannot drift.
func (r *DeliveryRepository) CountPending(ctx context.Context) (int64, error) {
	if err := r.available(); err != nil {
		return 0, err
	}

	const query = `SELECT count(*) FROM deliveries WHERE status = $1`

	var total int64
	if err := r.conn.QueryRowContext(ctx, query, models.DeliveryStatusPending).Scan(&total); err != nil {
		return 0, fmt.Errorf("count pending deliveries: %w", err)
	}
	return total, nil
}
