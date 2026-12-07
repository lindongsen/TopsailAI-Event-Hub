package repositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"event_hub/src/models"
)

// ErrSignalRuleNotFound reports that no stored signal rule matches the identifier.
var ErrSignalRuleNotFound = errors.New("signal rule not found")

// SignalRuleRepository owns reads and writes of the signal_rules table.
type SignalRuleRepository struct {
	conn *sql.DB
}

// NewSignalRuleRepository builds a repository over the given pool.
func NewSignalRuleRepository(conn *sql.DB) *SignalRuleRepository {
	return &SignalRuleRepository{conn: conn}
}

// available reports whether the repository can reach a connection pool.
func (r *SignalRuleRepository) available() error {
	if r == nil || r.conn == nil {
		return ErrRepositoryUnavailable
	}
	return nil
}

// Insert stores a new signal rule.
func (r *SignalRuleRepository) Insert(ctx context.Context, rule *models.SignalRule) error {
	if err := r.available(); err != nil {
		return err
	}

	conditions, err := json.Marshal(rule.Conditions)
	if err != nil {
		return fmt.Errorf("encode signal rule conditions: %w", err)
	}

	const query = `
		INSERT INTO signal_rules (id, name, enabled, priority, conditions, create_at_ms, update_at_ms)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`

	if _, err := r.conn.ExecContext(ctx, query,
		rule.ID, rule.Name, rule.Enabled, rule.Priority, string(conditions),
		rule.CreateAtMs, rule.UpdateAtMs); err != nil {
		return fmt.Errorf("insert signal rule: %w", err)
	}
	return nil
}

// Update replaces the mutable fields of a stored rule.
func (r *SignalRuleRepository) Update(ctx context.Context, rule *models.SignalRule) error {
	if err := r.available(); err != nil {
		return err
	}

	conditions, err := json.Marshal(rule.Conditions)
	if err != nil {
		return fmt.Errorf("encode signal rule conditions: %w", err)
	}

	const query = `
		UPDATE signal_rules
		SET name = $2, enabled = $3, priority = $4, conditions = $5, update_at_ms = $6
		WHERE id = $1`

	result, err := r.conn.ExecContext(ctx, query,
		rule.ID, rule.Name, rule.Enabled, rule.Priority, string(conditions), rule.UpdateAtMs)
	if err != nil {
		return fmt.Errorf("update signal rule: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update signal rule rows affected: %w", err)
	}
	if affected == 0 {
		return ErrSignalRuleNotFound
	}
	return nil
}

// Delete removes a stored rule.
func (r *SignalRuleRepository) Delete(ctx context.Context, id string) error {
	if err := r.available(); err != nil {
		return err
	}

	result, err := r.conn.ExecContext(ctx, "DELETE FROM signal_rules WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("delete signal rule: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete signal rule rows affected: %w", err)
	}
	if affected == 0 {
		return ErrSignalRuleNotFound
	}
	return nil
}

// GetByID returns one stored rule or ErrSignalRuleNotFound.
func (r *SignalRuleRepository) GetByID(ctx context.Context, id string) (*models.SignalRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, create_at_ms, update_at_ms
		FROM signal_rules
		WHERE id = $1`

	rule, err := scanSignalRule(r.conn.QueryRowContext(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSignalRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get signal rule: %w", err)
	}
	return rule, nil
}

// List returns every stored rule, enabled or not, in evaluation order.
//
// Disabled rules are returned on purpose: an operator must be able to see a rule
// they switched off, otherwise a disabled rule becomes invisible and its
// existence is forgotten.
func (r *SignalRuleRepository) List(ctx context.Context) ([]models.SignalRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, create_at_ms, update_at_ms
		FROM signal_rules
		ORDER BY priority DESC, id ASC`

	rows, err := r.conn.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list signal rules: %w", err)
	}
	defer rows.Close()

	rules := make([]models.SignalRule, 0)
	for rows.Next() {
		rule, err := scanSignalRule(rows)
		if err != nil {
			return nil, fmt.Errorf("scan signal rule: %w", err)
		}
		rules = append(rules, *rule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate signal rules: %w", err)
	}
	return rules, nil
}

// ListEnabled returns only enabled rules, in evaluation order.
func (r *SignalRuleRepository) ListEnabled(ctx context.Context) ([]models.SignalRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, create_at_ms, update_at_ms
		FROM signal_rules
		WHERE enabled = TRUE
		ORDER BY priority DESC, id ASC`

	rows, err := r.conn.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list enabled signal rules: %w", err)
	}
	defer rows.Close()

	rules := make([]models.SignalRule, 0)
	for rows.Next() {
		rule, err := scanSignalRule(rows)
		if err != nil {
			return nil, fmt.Errorf("scan signal rule: %w", err)
		}
		rules = append(rules, *rule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate enabled signal rules: %w", err)
	}
	return rules, nil
}

// scanner is the shared shape of *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// scanSignalRule reads one rule row, decoding its stored conditions.
func scanSignalRule(row scanner) (*models.SignalRule, error) {
	var rule models.SignalRule
	var conditions string

	if err := row.Scan(&rule.ID, &rule.Name, &rule.Enabled, &rule.Priority,
		&conditions, &rule.CreateAtMs, &rule.UpdateAtMs); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(conditions), &rule.Conditions); err != nil {
		return nil, fmt.Errorf("decode conditions for rule %s: %w", rule.ID, err)
	}
	return &rule, nil
}
