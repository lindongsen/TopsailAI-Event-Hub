package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"event_hub/src/models"
)

// ErrEventNotFound reports that no stored event matches the requested identifier.
var ErrEventNotFound = errors.New("event not found")

// ErrRepositoryUnavailable reports a repository built without a connection pool.
// It is an error rather than a panic so a misconfigured service reports the
// problem through the normal failure path instead of crashing a request.
var ErrRepositoryUnavailable = errors.New("event repository has no database connection")

// EventRepository owns reads and writes of the events table. It is the only
// writer of that table, so no other component needs to know its SQL.
type EventRepository struct {
	conn *sql.DB
}

// NewEventRepository builds a repository over the given pool.
func NewEventRepository(conn *sql.DB) *EventRepository {
	return &EventRepository{conn: conn}
}

// available reports whether the repository can reach a connection pool.
func (r *EventRepository) available() error {
	if r == nil || r.conn == nil {
		return ErrRepositoryUnavailable
	}
	return nil
}

// Insert stores an event and its labels in one transaction, reporting whether the
// event was newly created.
//
// The event row and its label rows commit together. A label write failure rolls
// the whole unit back, so a stored event always carries the labels its rules
// produced. A record that exists without its labels would silently defeat every
// label query and make the classification untrustworthy, which is worse than a
// failure the caller can retry.
//
// The insert is idempotent on the primary key, which is derived from
// (source, cloud_event_id). A duplicate submission therefore returns the existing
// record instead of creating a second one, and concurrent retries cannot race
// into two rows because the database enforces the key. Labels are only written
// when the event row was actually created, so a replay cannot rewrite the
// classification of an existing record.
func (r *EventRepository) Insert(ctx context.Context, event *models.Event) (bool, error) {
	if err := r.available(); err != nil {
		return false, err
	}

	tx, err := r.conn.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin event transaction: %w", err)
	}
	// Rollback is a no-op after a successful commit, so it is safe to defer
	// unconditionally: every early return leaves no partial write behind.
	defer func() { _ = tx.Rollback() }()

	insertEvent := `
		INSERT INTO events (
			id, cloud_event_id, source, type, intake_path, signal_rule_id,
			subject, data, create_at_ms, update_at_ms
		) VALUES (` + placeholders(1, 10) + `)
		ON CONFLICT (id) DO NOTHING`

	result, err := tx.ExecContext(ctx, insertEvent,
		event.ID, event.CloudEventID, event.Source, event.Type, event.IntakePath,
		event.SignalRuleID, event.Subject, event.Data, event.CreateAtMs, event.UpdateAtMs)
	if err != nil {
		return false, fmt.Errorf("insert event: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("insert event rows affected: %w", err)
	}
	created := affected == 1

	if created {
		if err := insertLabels(ctx, tx, event); err != nil {
			return false, err
		}
		// Delivery intent commits with the event. A delivery row written after
		// the commit would leave a window where a stored event has no delivery
		// row, and that window is a silently lost action.
		if err := insertDeliveries(ctx, tx, event); err != nil {
			return false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit event transaction: %w", err)
	}
	return created, nil
}

// insertLabels writes every label of an event inside the caller's transaction.
//
// The primary key (event_id, label_key) makes a duplicate key impossible, so a
// label set that somehow repeats a key fails loudly instead of silently keeping
// one of the two values.
func insertLabels(ctx context.Context, tx *sql.Tx, event *models.Event) error {
	if len(event.Labels) == 0 {
		return nil
	}

	insertLabel := `
		INSERT INTO event_labels (event_id, label_key, label_value, create_at_ms)
		VALUES (` + placeholders(1, 4) + `)`

	for _, label := range event.Labels {
		if _, err := tx.ExecContext(ctx, insertLabel,
			event.ID, label.Key, label.Value, event.CreateAtMs); err != nil {
			return fmt.Errorf("insert event label %q: %w", label.Key, err)
		}
	}
	return nil
}

// insertDeliveries writes every delivery row of an event inside the caller's
// transaction.
//
// The rows are written only when the event row was actually created, so a replay
// of an existing event cannot enqueue a second notification for the same fact.
// That keeps a retried submission from paging an operator twice.
func insertDeliveries(ctx context.Context, tx *sql.Tx, event *models.Event) error {
	if len(event.Deliveries) == 0 {
		return nil
	}

	for index := range event.Deliveries {
		delivery := &event.Deliveries[index]
		delivery.EventID = event.ID
		if err := InsertTx(ctx, tx, delivery); err != nil {
			return fmt.Errorf("insert delivery for rule %q: %w", delivery.ActionRuleID, err)
		}
	}
	return nil
}

// GetByID returns one stored event with its labels, or ErrEventNotFound.
func (r *EventRepository) GetByID(ctx context.Context, id string) (*models.Event, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	query := `
		SELECT id, cloud_event_id, source, type, intake_path, signal_rule_id,
		       subject, data, create_at_ms, update_at_ms
		FROM events
		WHERE id = ` + placeholder(1)

	var event models.Event
	err := r.conn.QueryRowContext(ctx, query, id).Scan(
		&event.ID, &event.CloudEventID, &event.Source, &event.Type, &event.IntakePath,
		&event.SignalRuleID, &event.Subject, &event.Data, &event.CreateAtMs, &event.UpdateAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrEventNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get event: %w", err)
	}

	labels, err := r.labelsFor(ctx, []string{event.ID})
	if err != nil {
		return nil, err
	}
	event.Labels = labelsOf(labels, event.ID)
	return &event, nil
}

// labelsOf returns the labels of one event, using an empty slice when the event
// carries none. A nil slice would serialise as JSON null, while the documented
// shape of an unlabelled event is an empty array.
func labelsOf(grouped map[string][]models.Label, eventID string) []models.Label {
	if labels, ok := grouped[eventID]; ok {
		return labels
	}
	return []models.Label{}
}

// labelsFor loads the labels of several events in one query.
//
// One query for the whole page keeps a list of N events from issuing N extra
// round trips, which would turn a page read into an N+1 pattern.
//
// The identifier set is expanded into an `IN (...)` list rather than bound as one
// array parameter. PostgreSQL's `= ANY($1)` has no SQLite equivalent, and an
// expanded list is accepted by both engines, so one statement serves both.
func (r *EventRepository) labelsFor(ctx context.Context, eventIDs []string) (map[string][]models.Label, error) {
	grouped := make(map[string][]models.Label, len(eventIDs))
	if len(eventIDs) == 0 {
		return grouped, nil
	}

	query := `
		SELECT event_id, label_key, label_value
		FROM event_labels
		WHERE event_id IN (` + placeholders(1, len(eventIDs)) + `)
		ORDER BY event_id ASC, label_key ASC`

	args := make([]any, 0, len(eventIDs))
	for _, id := range eventIDs {
		args = append(args, id)
	}

	rows, err := r.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list event labels: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var eventID string
		var label models.Label
		if err := rows.Scan(&eventID, &label.Key, &label.Value); err != nil {
			return nil, fmt.Errorf("scan event label: %w", err)
		}
		grouped[eventID] = append(grouped[eventID], label)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate event labels: %w", err)
	}
	return grouped, nil
}

// List returns stored events matching the filter plus the total match count.
//
// Every filter is applied in SQL so pagination stays correct: filtering after
// fetching a page would return short pages and a wrong total.
func (r *EventRepository) List(ctx context.Context, filter models.ListFilter) ([]models.Event, int64, error) {
	if err := r.available(); err != nil {
		return nil, 0, err
	}

	conditions, args := buildConditions(filter)

	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	var total int64
	countQuery := "SELECT count(*) FROM events" + where
	if err := r.conn.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count events: %w", err)
	}

	// ORDER BY is mandatory: without it the physical order is unspecified and
	// pagination could repeat or skip rows between pages.
	listQuery := `
		SELECT id, cloud_event_id, source, type, intake_path, signal_rule_id,
		       subject, data, create_at_ms, update_at_ms
		FROM events` + where + `
		ORDER BY create_at_ms DESC, id ASC
		LIMIT ` + placeholder(len(args)+1) + ` OFFSET ` + placeholder(len(args)+2)

	listArgs := append(append([]any{}, args...), filter.Limit, filter.Offset)

	rows, err := r.conn.QueryContext(ctx, listQuery, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()

	events := make([]models.Event, 0, filter.Limit)
	for rows.Next() {
		var event models.Event
		if err := rows.Scan(
			&event.ID, &event.CloudEventID, &event.Source, &event.Type, &event.IntakePath,
			&event.SignalRuleID, &event.Subject, &event.Data, &event.CreateAtMs, &event.UpdateAtMs); err != nil {
			return nil, 0, fmt.Errorf("scan event: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate events: %w", err)
	}

	// Labels are loaded for the whole page in one query rather than one query
	// per event, so a page read does not become an N+1 pattern.
	eventIDs := make([]string, 0, len(events))
	for index := range events {
		eventIDs = append(eventIDs, events[index].ID)
	}
	labels, err := r.labelsFor(ctx, eventIDs)
	if err != nil {
		return nil, 0, err
	}
	for index := range events {
		events[index].Labels = labelsOf(labels, events[index].ID)
	}
	return events, total, nil
}

// facetLimit bounds each distinct-value list. A deployment with many distinct
// sources or label pairs must not turn one facet read into an unbounded scan,
// and a dropdown with more entries than this is not usable anyway.
const facetLimit = 200

// Facets returns the distinct filter values present in stored events.
//
// Each list is read with GROUP BY plus ORDER BY so the result is deterministic
// and the database can use the existing indexes on source, type, and
// (label_key, label_value). The lists are bounded by facetLimit, so a large
// deployment cannot make this read grow without limit.
func (r *EventRepository) Facets(ctx context.Context) (*models.EventFacets, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	sources, err := r.distinctStrings(ctx, "SELECT source FROM events GROUP BY source ORDER BY source ASC LIMIT "+placeholder(1))
	if err != nil {
		return nil, fmt.Errorf("list event sources: %w", err)
	}
	types, err := r.distinctStrings(ctx, "SELECT type FROM events GROUP BY type ORDER BY type ASC LIMIT "+placeholder(1))
	if err != nil {
		return nil, fmt.Errorf("list event types: %w", err)
	}

	labelQuery := `
		SELECT label_key, label_value
		FROM event_labels
		GROUP BY label_key, label_value
		ORDER BY label_key ASC, label_value ASC
		LIMIT ` + placeholder(1)
	rows, err := r.conn.QueryContext(ctx, labelQuery, facetLimit)
	if err != nil {
		return nil, fmt.Errorf("list event labels: %w", err)
	}
	defer rows.Close()

	labels := make([]models.Label, 0)
	for rows.Next() {
		var label models.Label
		if err := rows.Scan(&label.Key, &label.Value); err != nil {
			return nil, fmt.Errorf("scan event label facet: %w", err)
		}
		labels = append(labels, label)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate event label facets: %w", err)
	}

	return &models.EventFacets{Sources: sources, Types: types, Labels: labels}, nil
}

// distinctStrings runs a single-column distinct query and returns the values.
// The result is an empty slice rather than nil, so an empty table serialises as
// an empty array instead of JSON null.
func (r *EventRepository) distinctStrings(ctx context.Context, query string) ([]string, error) {
	rows, err := r.conn.QueryContext(ctx, query, facetLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	values := make([]string, 0)
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// buildConditions translates a filter into SQL conditions and ordered arguments.
// Values are always bound as parameters, never interpolated, so a filter value
// containing quotes or other special characters cannot alter the statement.
func buildConditions(filter models.ListFilter) ([]string, []any) {
	var conditions []string
	var args []any

	if filter.Type != "" {
		args = append(args, filter.Type)
		conditions = append(conditions, "type = "+placeholder(len(args)))
	}
	if filter.Source != "" {
		args = append(args, filter.Source)
		conditions = append(conditions, "source = "+placeholder(len(args)))
	}
	if filter.IntakePath != "" {
		args = append(args, filter.IntakePath)
		conditions = append(conditions, "intake_path = "+placeholder(len(args)))
	}
	// Each requested label becomes its own EXISTS clause, so several labels are
	// combined with AND: an event must carry every one of them. A join would
	// multiply rows and break both the count and the page size.
	for _, label := range filter.Labels {
		args = append(args, label.Key, label.Value)
		conditions = append(conditions, "EXISTS (SELECT 1 FROM event_labels el"+
			" WHERE el.event_id = events.id"+
			" AND el.label_key = "+placeholder(len(args)-1)+
			" AND el.label_value = "+placeholder(len(args))+")")
	}
	if filter.StartMs > 0 {
		args = append(args, filter.StartMs)
		conditions = append(conditions, "create_at_ms >= "+placeholder(len(args)))
	}
	if filter.EndMs > 0 {
		args = append(args, filter.EndMs)
		conditions = append(conditions, "create_at_ms <= "+placeholder(len(args)))
	}
	return conditions, args
}

// DeleteOlderThan removes up to batchSize events whose create_at_ms is older
// than cutoffMs, together with their labels and deliveries, and returns how many
// events were removed.
//
// The delete is bounded so a large backlog is drained in steps instead of one
// long transaction that holds the write lock. Dependent rows are removed first
// inside the same transaction, so the result does not depend on whether the
// engine enforces ON DELETE CASCADE.
//
// An event that still has a pending delivery is skipped: its action has not been
// attempted yet, and removing the event would silently discard a notification
// that was planned. Such an event is retried by a later sweep once its delivery
// reaches a terminal status.
func (r *EventRepository) DeleteOlderThan(ctx context.Context, cutoffMs int64, batchSize int) (int, error) {
	if err := r.available(); err != nil {
		return 0, err
	}
	if batchSize <= 0 {
		return 0, nil
	}

	tx, err := r.conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin retention transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	selectQuery := `
		SELECT id FROM events
		WHERE create_at_ms < ` + placeholder(1) + `
		  AND NOT EXISTS (
			SELECT 1 FROM deliveries d
			WHERE d.event_id = events.id AND d.status = ` + placeholder(2) + `
		  )
		ORDER BY create_at_ms ASC, id ASC
		LIMIT ` + placeholder(3)

	rows, err := tx.QueryContext(ctx, selectQuery, cutoffMs, models.DeliveryStatusPending, batchSize)
	if err != nil {
		return 0, fmt.Errorf("select expired events: %w", err)
	}

	ids := make([]string, 0, batchSize)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan expired event: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("iterate expired events: %w", err)
	}
	rows.Close()

	if len(ids) == 0 {
		return 0, nil
	}

	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	inList := placeholders(1, len(ids))

	if _, err := tx.ExecContext(ctx,
		"DELETE FROM event_labels WHERE event_id IN ("+inList+")", args...); err != nil {
		return 0, fmt.Errorf("delete expired event labels: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM deliveries WHERE event_id IN ("+inList+")", args...); err != nil {
		return 0, fmt.Errorf("delete expired deliveries: %w", err)
	}
	result, err := tx.ExecContext(ctx,
		"DELETE FROM events WHERE id IN ("+inList+")", args...)
	if err != nil {
		return 0, fmt.Errorf("delete expired events: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete expired events rows affected: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit retention transaction: %w", err)
	}
	return int(affected), nil
}
