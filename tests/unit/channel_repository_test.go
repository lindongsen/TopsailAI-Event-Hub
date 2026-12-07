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

// channelIDSequence makes every generated identifier unique within a process, so
// a leftover row from an interrupted run can never collide with a new one.
var channelIDSequence atomic.Int64

// newChannelRepository opens a repository over the test database.
//
// The pool is closed through t.Cleanup rather than a returned function: cleanup
// callbacks run last-in-first-out, so a row deletion registered after this call
// runs before the pool closes. Closing the pool with defer would run first and
// leave the rows behind.
func newChannelRepository(t *testing.T) *repositories.ChannelRepository {
	t.Helper()
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	return repositories.NewChannelRepository(conn.Conn())
}

// uniqueChannelID returns an identifier that cannot collide with another test or
// another run of the same test.
func uniqueChannelID(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("chan_test_%s_%d_%d", t.Name(), time.Now().UnixNano(), channelIDSequence.Add(1))
}

// sampleChannel builds a stored channel with the given identifier.
func sampleChannel(id string) *models.Channel {
	now := time.Now().UTC().UnixMilli()
	return &models.Channel{
		ID:         id,
		Name:       "test channel",
		Kind:       models.ChannelKindWebhook,
		Config:     map[string]string{models.ChannelConfigURL: "https://example.com/hook"},
		Enabled:    true,
		CreateAtMs: now,
		UpdateAtMs: now,
	}
}

// removeChannels deletes the given channels after the test, before the pool
// closes.
func removeChannels(t *testing.T, repo *repositories.ChannelRepository, ids ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, id := range ids {
			// A channel already deleted by the test itself is not an error here.
			if err := repo.Delete(context.Background(), id); err != nil &&
				!errors.Is(err, repositories.ErrChannelNotFound) {
				t.Logf("cleanup channel %s: %v", id, err)
			}
		}
	})
}

// TestChannelRepositoryRejectsNilConnection proves a repository built without a
// pool reports the problem instead of panicking.
func TestChannelRepositoryRejectsNilConnection(t *testing.T) {
	repo := repositories.NewChannelRepository(nil)

	_, err := repo.List(context.Background())
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	err = repo.Insert(context.Background(), sampleChannel("chan_nil"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	_, err = repo.GetByID(context.Background(), "chan_nil")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}

// TestChannelRepositoryInsertAndGet proves a stored channel round-trips with its
// configuration intact.
func TestChannelRepositoryInsertAndGet(t *testing.T) {
	repo := newChannelRepository(t)
	id := uniqueChannelID(t)
	removeChannels(t, repo, id)

	channel := sampleChannel(id)
	channel.Config[models.ChannelConfigURL] = "https://hooks.example.com/services/abc"
	require.NoError(t, repo.Insert(context.Background(), channel))

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, id, found.ID)
	assert.Equal(t, "test channel", found.Name)
	assert.Equal(t, models.ChannelKindWebhook, found.Kind)
	assert.True(t, found.Enabled)
	assert.Equal(t, "https://hooks.example.com/services/abc", found.Config[models.ChannelConfigURL])
}

// TestChannelRepositoryGetMissing proves an unknown identifier reports not found.
func TestChannelRepositoryGetMissing(t *testing.T) {
	repo := newChannelRepository(t)

	_, err := repo.GetByID(context.Background(), "chan_absent_identifier")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrChannelNotFound))
}

// TestChannelRepositoryUpdate proves an update replaces the mutable fields.
func TestChannelRepositoryUpdate(t *testing.T) {
	repo := newChannelRepository(t)
	id := uniqueChannelID(t)
	removeChannels(t, repo, id)

	channel := sampleChannel(id)
	require.NoError(t, repo.Insert(context.Background(), channel))

	channel.Name = "renamed"
	channel.Enabled = false
	channel.Config[models.ChannelConfigURL] = "https://other.example.com/hook"
	channel.UpdateAtMs = time.Now().UTC().UnixMilli()
	require.NoError(t, repo.Update(context.Background(), channel))

	found, err := repo.GetByID(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, "renamed", found.Name)
	assert.False(t, found.Enabled)
	assert.Equal(t, "https://other.example.com/hook", found.Config[models.ChannelConfigURL])
}

// TestChannelRepositoryUpdateMissing proves updating an unknown channel reports
// not found rather than silently succeeding.
func TestChannelRepositoryUpdateMissing(t *testing.T) {
	repo := newChannelRepository(t)

	err := repo.Update(context.Background(), sampleChannel("chan_absent_update"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrChannelNotFound))
}

// TestChannelRepositoryDelete proves a delete removes the row and a second delete
// reports not found.
func TestChannelRepositoryDelete(t *testing.T) {
	repo := newChannelRepository(t)
	id := uniqueChannelID(t)

	require.NoError(t, repo.Insert(context.Background(), sampleChannel(id)))
	require.NoError(t, repo.Delete(context.Background(), id))

	err := repo.Delete(context.Background(), id)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrChannelNotFound))
}

// TestChannelRepositoryListIncludesDisabled proves a disabled channel stays
// visible in the full list.
//
// An operator who switched a destination off must still be able to see it.
// Hiding it would let its existence be forgotten, and a rule pointing at it would
// then look like a rule pointing nowhere.
func TestChannelRepositoryListIncludesDisabled(t *testing.T) {
	repo := newChannelRepository(t)
	disabledID := uniqueChannelID(t)
	removeChannels(t, repo, disabledID)

	channel := sampleChannel(disabledID)
	channel.Enabled = false
	require.NoError(t, repo.Insert(context.Background(), channel))

	all, err := repo.List(context.Background())
	require.NoError(t, err)

	found := false
	for _, candidate := range all {
		if candidate.ID == disabledID {
			found = true
			assert.False(t, candidate.Enabled)
		}
	}
	assert.True(t, found, "a disabled channel must stay visible in the full list")
}
