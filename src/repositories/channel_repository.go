package repositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"event_hub/src/models"
)

// ErrChannelNotFound reports that no stored channel matches the identifier.
var ErrChannelNotFound = errors.New("channel not found")

// ErrActionRuleNotFound reports that no stored action rule matches the identifier.
var ErrActionRuleNotFound = errors.New("action rule not found")

// ChannelRepository owns reads and writes of the channels table.
type ChannelRepository struct {
	conn *sql.DB
}

// NewChannelRepository builds a repository over the given pool.
func NewChannelRepository(conn *sql.DB) *ChannelRepository {
	return &ChannelRepository{conn: conn}
}

// available reports whether the repository can reach a connection pool.
func (r *ChannelRepository) available() error {
	if r == nil || r.conn == nil {
		return ErrRepositoryUnavailable
	}
	return nil
}

// Insert stores a new channel.
func (r *ChannelRepository) Insert(ctx context.Context, channel *models.Channel) error {
	if err := r.available(); err != nil {
		return err
	}

	config, err := json.Marshal(channel.Config)
	if err != nil {
		return fmt.Errorf("encode channel config: %w", err)
	}

	const query = `
		INSERT INTO channels (id, name, kind, config, enabled, create_at_ms, update_at_ms)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`

	if _, err := r.conn.ExecContext(ctx, query,
		channel.ID, channel.Name, channel.Kind, string(config), channel.Enabled,
		channel.CreateAtMs, channel.UpdateAtMs); err != nil {
		return fmt.Errorf("insert channel: %w", err)
	}
	return nil
}

// Update replaces the mutable fields of a stored channel.
func (r *ChannelRepository) Update(ctx context.Context, channel *models.Channel) error {
	if err := r.available(); err != nil {
		return err
	}

	config, err := json.Marshal(channel.Config)
	if err != nil {
		return fmt.Errorf("encode channel config: %w", err)
	}

	const query = `
		UPDATE channels
		SET name = $2, kind = $3, config = $4, enabled = $5, update_at_ms = $6
		WHERE id = $1`

	result, err := r.conn.ExecContext(ctx, query,
		channel.ID, channel.Name, channel.Kind, string(config), channel.Enabled, channel.UpdateAtMs)
	if err != nil {
		return fmt.Errorf("update channel: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update channel rows affected: %w", err)
	}
	if affected == 0 {
		return ErrChannelNotFound
	}
	return nil
}

// Delete removes a stored channel.
func (r *ChannelRepository) Delete(ctx context.Context, id string) error {
	if err := r.available(); err != nil {
		return err
	}

	result, err := r.conn.ExecContext(ctx, "DELETE FROM channels WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete channel rows affected: %w", err)
	}
	if affected == 0 {
		return ErrChannelNotFound
	}
	return nil
}

// GetByID returns one stored channel or ErrChannelNotFound.
func (r *ChannelRepository) GetByID(ctx context.Context, id string) (*models.Channel, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, kind, config, enabled, create_at_ms, update_at_ms
		FROM channels
		WHERE id = $1`

	channel, err := scanChannel(r.conn.QueryRowContext(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrChannelNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get channel: %w", err)
	}
	return channel, nil
}

// List returns every stored channel, enabled or not.
//
// Disabled channels are returned on purpose: an operator must be able to see a
// destination they switched off, otherwise its existence is forgotten.
func (r *ChannelRepository) List(ctx context.Context) ([]models.Channel, error) {
	if err := r.available(); err != nil {
		return nil, err
	}

	const query = `
		SELECT id, name, kind, config, enabled, create_at_ms, update_at_ms
		FROM channels
		ORDER BY create_at_ms ASC, id ASC`

	rows, err := r.conn.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	defer rows.Close()

	channels := make([]models.Channel, 0)
	for rows.Next() {
		channel, err := scanChannel(rows)
		if err != nil {
			return nil, fmt.Errorf("scan channel: %w", err)
		}
		channels = append(channels, *channel)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate channels: %w", err)
	}
	return channels, nil
}

// scanChannel reads one channel row, decoding its stored configuration.
func scanChannel(row scanner) (*models.Channel, error) {
	var channel models.Channel
	var config string

	if err := row.Scan(&channel.ID, &channel.Name, &channel.Kind, &config,
		&channel.Enabled, &channel.CreateAtMs, &channel.UpdateAtMs); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(config), &channel.Config); err != nil {
		return nil, fmt.Errorf("decode config for channel %s: %w", channel.ID, err)
	}
	return &channel, nil
}
