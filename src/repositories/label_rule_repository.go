package repositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"event_hub/src/models"
)

// ErrLabelRuleNotFound reports that no stored label rule matches the identifier.
var ErrLabelRuleNotFound = errors.New("label rule not found")

// LabelRuleRepository owns reads and writes of the label_rules table.
type LabelRuleRepository struct {
	conn *sql.DB
}

// NewLabelRuleRepository builds a repository over the given pool.
func NewLabelRuleRepository(conn *sql.DB) *LabelRuleRepository {
	return &LabelRuleRepository{conn: conn}
}

// available reports whether the repository can reach a connection pool.
func (r *LabelRuleRepository) available() error {
	if r == nil || r.conn == nil {
		return ErrRepositoryUnavailable
	}
	return nil
}

// Insert stores a new label rule.
func (r *LabelRuleRepository) Insert(ctx context.Context, rule *models.LabelRule) error {
	if err := r.available(); err != nil {
		return err
	}

	conditions, err := json.Marshal(rule.Conditions)
	if err != nil {
		return fmt.Errorf("encode label rule conditions: %w", err)
	}
	labels, err := json.Marshal(rule.Labels)
	if err != nil {
		return fmt.Errorf("encode label rule labels: %w", err)
	}

	const query = `
		INSERT INTO label_rules (id, name, enabled, priority, conditions, labels, create_at_ms, update_at_ms)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`

	if _, err := r.conn.ExecContext(ctx, query,
		rule.ID, rule.Name, rule.Enabled, rule.Priority, string(conditions), string(labels),
		rule.CreateAtMs, rule.UpdateAtMs); err != nil {
		return fmt.Errorf("insert label rule: %w", err)
	}
	return nil
}

// Update replaces the mutable fields of a stored rule.
func (r *LabelRuleRepository) Update(ctx context.Context, rule *models.LabelRule) error {
	if err := r.available(); err != nil {
		return err
	}

	conditions, err := json.Marshal(rule.Conditions)
	if err != nil {
		return fmt.Errorf("encode label rule conditions: %w", err)
	}
	labels, err := json.Marshal(rule.Labels)
	if err != nil {
		return fmt.Errorf("encode label rule labels: %w", err)
	}

	const query = `
		UPDATE label_rules
		SET name = $2, enabled = $3, priority = $4, conditions = $5, labels = $6, update_at_ms = $7
		WHERE id = $1`

	result, err := r.conn.ExecContext(ctx, query,
		rule.ID, rule.Name, rule.Enabled, rule.Priority, string(conditions), string(labels),
		rule.UpdateAtMs)
	if err != nil {
		return fmt.Errorf("update label rule: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update label rule rows affected: %w", err)
	}
	if affected == 0 {
		return ErrLabelRuleNotFound
	}
	return nil
}

// Delete removes a stored rule.
func (r *LabelRuleRepository) Delete(ctx context.Context, id string) error {
	if err := r.available(); err != nil {
		return err
	}

	result, err := r.conn.ExecContext(ctx, "DELETE FROM label_rules WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("delete label rule: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete label rule rows affected: %w", err)
	}
	if affected == 0 {
		return ErrLabelRuleNotFound
	}
	return nil
}

// GetByID returns one stored rule or ErrLabelRuleNotFound.
func (r *LabelRuleRepository) GetByID(ctx context.Context, id string) (*models.LabelRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, labels, create_at_ms, update_at_ms
		FROM label_rules
		WHERE id = $1`

	rule, err := scanLabelRule(r.conn.QueryRowContext(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrLabelRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get label rule: %w", err)
	}
	return rule, nil
}

// List returns every stored rule, enabled or not, in evaluation order.
//
// Disabled rules are returned on purpose: an operator must be able to see a rule
// they switched off, otherwise a disabled rule becomes invisible and its
// existence is forgotten.
func (r *LabelRuleRepository) List(ctx context.Context) ([]models.LabelRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, labels, create_at_ms, update_at_ms
		FROM label_rules
		ORDER BY priority DESC, id ASC`

	return r.query(ctx, query)
}

// ListEnabled returns only enabled rules, in evaluation order.
func (r *LabelRuleRepository) ListEnabled(ctx context.Context) ([]models.LabelRule, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, enabled, priority, conditions, labels, create_at_ms, update_at_ms
		FROM label_rules
		WHERE enabled = TRUE
		ORDER BY priority DESC, id ASC`

	return r.query(ctx, query)
}

// query runs a rule listing statement and decodes every row.
func (r *LabelRuleRepository) query(ctx context.Context, statement string) ([]models.LabelRule, error) {
	rows, err := r.conn.QueryContext(ctx, statement)
	if err != nil {
		return nil, fmt.Errorf("list label rules: %w", err)
	}
	defer rows.Close()

	rules := make([]models.LabelRule, 0)
	for rows.Next() {
		rule, err := scanLabelRule(rows)
		if err != nil {
			return nil, fmt.Errorf("scan label rule: %w", err)
		}
		rules = append(rules, *rule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate label rules: %w", err)
	}
	return rules, nil
}

// scanLabelRule reads one rule row, decoding its stored conditions and labels.
func scanLabelRule(row scanner) (*models.LabelRule, error) {
	var rule models.LabelRule
	var conditions string
	var labels string

	if err := row.Scan(&rule.ID, &rule.Name, &rule.Enabled, &rule.Priority,
		&conditions, &labels, &rule.CreateAtMs, &rule.UpdateAtMs); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(conditions), &rule.Conditions); err != nil {
		return nil, fmt.Errorf("decode conditions for label rule %s: %w", rule.ID, err)
	}
	if err := json.Unmarshal([]byte(labels), &rule.Labels); err != nil {
		return nil, fmt.Errorf("decode labels for label rule %s: %w", rule.ID, err)
	}
	return &rule, nil
}
