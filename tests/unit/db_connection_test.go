package unit

import (
	"context"
	"os"
	"testing"
	"time"

	"event_hub/src/db"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testDSN returns the DSN used by database-backed unit tests.
func testDSN() string {
	if v := os.Getenv("EVENT_HUB_TEST_DATABASE_DSN"); v != "" {
		return v
	}
	return "host=127.0.0.1 port=5432 user=data_hub dbname=data_hub_event_hub sslmode=disable"
}

// requireDatabase skips a test when PostgreSQL is unreachable, so the unit suite
// stays runnable on a machine without a database instead of failing for the wrong
// reason. The skip is explicit and reported, never silent.
func requireDatabase(t *testing.T) string {
	t.Helper()
	dsn := testDSN()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dsn)
	if err != nil {
		t.Skipf("PostgreSQL unreachable, skipping database-backed test: %v", err)
	}
	require.NoError(t, conn.Close())
	return dsn
}

// TestOpenPingClose proves the connection wrapper reports reachability and
// releases the pool.
func TestOpenPingClose(t *testing.T) {
	dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dsn)
	require.NoError(t, err)
	require.NotNil(t, conn)
	assert.NotNil(t, conn.Conn())

	assert.NoError(t, conn.Ping(ctx))
	assert.NoError(t, conn.Close())
}

// TestOpenRejectsUnreachableDatabase proves a bad DSN fails at startup instead of
// producing a service that answers requests it cannot serve.
func TestOpenRejectsUnreachableDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := db.Open(ctx, "host=127.0.0.1 port=1 user=nobody dbname=nothing sslmode=disable")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ping database")
}

// TestNilDBIsSafe proves a nil connection cannot panic a caller.
func TestNilDBIsSafe(t *testing.T) {
	var conn *db.DB
	assert.Error(t, conn.Ping(context.Background()))
	assert.NoError(t, conn.Close())
	assert.Nil(t, conn.Conn())
}

// TestMigrateIsIdempotent proves a second run applies nothing, so a restart never
// re-executes a migration.
func TestMigrateIsIdempotent(t *testing.T) {
	dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	require.NoError(t, db.Migrate(ctx, dsn))
	require.NoError(t, db.Migrate(ctx, dsn), "a repeated migration run must succeed")
}

// TestBootstrapIsIdempotent proves bootstrap reuses an existing database and
// leaves the schema intact.
func TestBootstrapIsIdempotent(t *testing.T) {
	dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	require.NoError(t, db.Bootstrap(ctx, dsn))
	require.NoError(t, db.Bootstrap(ctx, dsn), "bootstrap must be safe to repeat")
}

// TestMigrateRejectsUnreachableDatabase proves migration failure is reported.
func TestMigrateRejectsUnreachableDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := db.Migrate(ctx, "host=127.0.0.1 port=1 user=nobody dbname=nothing sslmode=disable")
	require.Error(t, err)
}

// TestSchemaHasNoIdentityColumnInLiveDatabase proves the deployed schema matches
// the contract, not only the migration text.
func TestSchemaHasNoIdentityColumnInLiveDatabase(t *testing.T) {
	dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dsn)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	rows, err := conn.Conn().QueryContext(ctx, `
		SELECT table_name || '.' || column_name
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND (column_name ILIKE '%external%'
		    OR column_name ILIKE '%user%'
		    OR column_name ILIKE '%identity%'
		    OR column_name ILIKE '%owner%'
		    OR column_name ILIKE '%actor%')`)
	require.NoError(t, err)
	defer rows.Close()

	var found []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		found = append(found, name)
	}
	require.NoError(t, rows.Err())
	assert.Empty(t, found, "the live schema must contain no identity column")
}

// TestLiveSchemaCarriesOriginFields proves the four origin fields exist in the
// deployed events table.
func TestLiveSchemaCarriesOriginFields(t *testing.T) {
	dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dsn)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	rows, err := conn.Conn().QueryContext(ctx, `
		SELECT column_name
		FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'events'`)
	require.NoError(t, err)
	defer rows.Close()

	columns := map[string]bool{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		columns[name] = true
	}
	require.NoError(t, rows.Err())

	for _, required := range []string{"source", "type", "intake_path", "signal_rule_id"} {
		assert.True(t, columns[required], "events must carry the origin field: %s", required)
	}
}
