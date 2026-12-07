package repositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"event_hub/src/models"
)

// ActionRuleRepository owns reads and writes of the action_rules table.
type ActionRuleRepository struct {
	conn *sql.DB
}

// NewActionRuleRepository builds a repository over the given pool.
func NewActionRuleRepository(conn *sql.DB) *ActionRuleRepository {
	return &ActionRuleRepository{conn: conn}
}

// available reports whether the repository can reach a connection pool.
func (r *ActionRuleRepository) available() error {
	if r == nil || r.conn == nil {
		return ErrRepositoryUnavailable
	}
	return nil
}

// Insert stores a new action rule.
func (r *ActionRuleRepository) Insert(ctx context.Context, rule *models.ActionRule) error {
	if err := r.available(); err != nil {
		return err
	}

	conditions, err := json.Marshal(rule.Conditions)
	if err != nil {
		return fmt.Errorf("encode action rule conditions: %w", err)
	}

	const query = `
		INSERT INTO action_rules (id, name, enabled, priority, conditions, channel_id, create_at_ms, update_at_ms)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`

	if _, err := r.conn.ExecContext(ctx, query,
		rule.ID, rule.Name, rule.Enabled, rule.Priority, string(conditions),
		rule.ChannelID, rule.CreateAtMs, rule.UpdateAtMs); err != nil {
		return fmt.Errorf("insert action rule: %w", err)
	}
	return nil
}

// Update replaces the mutable fields of a stored rule.
func (r *ActionRuleRepository) Update(ctx context.Context, rule *models.ActionRule) error {
	if err := r.available(); err != nil {
		return err
	}

	conditions, err := json.Marshal(rule.Conditions)
	if err != nil {
		return fmt.Errorf("encode action rule conditions: %w", err)
	}

	const query = `
		UPDATE action_rules
		SET name = $2, enabled = $3, priority = $4, conditions = $5, channel_id = $6, update_at_ms = $7
		WHERE id = $1`

	result, err := r.conn.ExecContext(ctx, query,
		rule.ID, rule.Name, rule.Enabled, rule.Priority, string(conditions),
		rule.ChannelID, rule.UpdateAtMs)
	if err != nil {
		return fmt.Errorf("update action rule: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update action rule rows affected: %w", err)
	}
	if affected == 0 {
		return ErrActionRuleNotFound
	}
	return nil
}

// Delete removes a stored rule.
func (r *ActionRuleRepository) Delete(ctx context.Context, id string) error {
	if err := r.available(); err != nil {
		return err
	}

	result, err := r.conn.ExecContext(ctx, "DELETE FROM action_rules WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("delete action rule: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete action rule rows affected: %w", err)
	}
	if affected == 0 {
		return ErrActionRuleNotFound
	}
	return nil
}

// GetByID returns one stored rule or ErrActionRuleNotFound.
func (r *ActionRuleRepository) GetByID(ctx context.Context, id string) (*models.ActionRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, channel_id, create_at_ms, update_at_ms
		FROM action_rules
		WHERE id = $1`

	rule, err := scanActionRule(r.conn.QueryRowContext(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrActionRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get action rule: %w", err)
	}
	return rule, nil
}

// List returns every stored rule, enabled or not, in evaluation order.
func (r *ActionRuleRepository) List(ctx context.Context) ([]models.ActionRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, channel_id, create_at_ms, update_at_ms
		FROM action_rules
		ORDER BY priority DESC, id ASC`

	return r.query(ctx, query)
}

// ListEnabled returns only enabled rules, in evaluation order.
func (r *ActionRuleRepository) ListEnabled(ctx context.Context) ([]models.ActionRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, channel_id, create_at_ms, update_at_ms
		FROM action_rules
		WHERE enabled = TRUE
		ORDER BY priority DESC, id ASC`

	return r.query(ctx, query)
}

// query runs a rule listing statement and decodes every row.
func (r *ActionRuleRepository) query(ctx context.Context, statement string) ([]models.ActionRule, error) {
	rows, err := r.conn.QueryContext(ctx, statement)
	if err != nil {
		return nil, fmt.Errorf("list action rules: %w", err)
	}
	defer rows.Close()

	rules := make([]models.ActionRule, 0)
	for rows.Next() {
		rule, err := scanActionRule(rows)
		if err != nil {
			return nil, fmt.Errorf("scan action rule: %w", err)
		}
		rules = append(rules, *rule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate action rules: %w", err)
	}
	return rules, nil
}

// scanActionRule reads one rule row, decoding its stored conditions.
func scanActionRule(row scanner) (*models.ActionRule, error) {
	var rule models.ActionRule
	var conditions string

	if err := row.Scan(&rule.ID, &rule.Name, &rule.Enabled, &rule.Priority,
		&conditions, &rule.ChannelID, &rule.CreateAtMs, &rule.UpdateAtMs); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(conditions), &rule.Conditions); err != nil {
		return nil, fmt.Errorf("decode conditions for action rule %s: %w", rule.ID, err)
	}
	return &rule, nil
}
