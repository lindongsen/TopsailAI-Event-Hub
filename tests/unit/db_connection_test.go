package unit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"event_hub/src/db"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testDialect returns the engine the database-backed unit tests run against.
//
// SQLite is the default because it needs no server, so the suite is runnable on a
// clean machine. PostgreSQL is still exercised by setting
// EVENT_HUB_TEST_DATABASE_DRIVER=postgres, which is what CI uses to prove the
// production engine keeps working.
func testDialect(t *testing.T) db.Dialect {
	t.Helper()
	dialect, err := db.ParseDialect(os.Getenv("EVENT_HUB_TEST_DATABASE_DRIVER"))
	require.NoError(t, err)
	return dialect
}

// testDSN returns the DSN used by database-backed unit tests.
//
// A SQLite DSN is a per-test file under the temporary directory, so tests never
// share state and a leftover file cannot change another test's result. The file is
// removed by t.TempDir when the test ends.
func testDSN(t *testing.T) string {
	t.Helper()
	if v := os.Getenv("EVENT_HUB_TEST_DATABASE_DSN"); v != "" {
		return v
	}
	if testDialect(t).IsSQLite() {
		return "file:" + filepath.Join(t.TempDir(), "event_hub_test.db")
	}
	return "host=127.0.0.1 port=5432 user=event_hub dbname=event_hub sslmode=disable"
}

// requireDatabase prepares a migrated database and returns its dialect and DSN.
//
// The schema is applied before the test runs, so a repository test can insert rows
// immediately. A test is skipped only when PostgreSQL is configured but
// unreachable; SQLite cannot be unreachable, so a failure there is a real failure
// and must not be hidden behind a skip.
func requireDatabase(t *testing.T) (db.Dialect, string) {
	t.Helper()
	dialect := testDialect(t)
	dsn := testDSN(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := db.Bootstrap(ctx, dialect, dsn)
	if err != nil {
		if dialect.IsSQLite() {
			require.NoError(t, err, "SQLite bootstrap must not fail")
		}
		t.Skipf("database unreachable, skipping database-backed test: %v", err)
	}
	// The pool is closed here because each test opens its own; the schema lives in
	// a file, so it survives the close.
	require.NoError(t, conn.Close())
	return dialect, dsn
}

// TestOpenPingClose proves the connection wrapper reports reachability and
// releases the pool.
func TestOpenPingClose(t *testing.T) {
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	require.NotNil(t, conn)
	assert.NotNil(t, conn.Conn())
	assert.Equal(t, dialect, conn.Dialect())

	assert.NoError(t, conn.Ping(ctx))
	assert.NoError(t, conn.Close())
}

// TestOpenRejectsUnreachableDatabase proves a bad DSN fails at startup instead of
// producing a service that answers requests it cannot serve.
func TestOpenRejectsUnreachableDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := db.Open(ctx, db.DialectPostgres,
		"host=127.0.0.1 port=1 user=nobody dbname=nothing sslmode=disable")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ping database")
}

// TestNilDBIsSafe proves a nil connection cannot panic a caller.
func TestNilDBIsSafe(t *testing.T) {
	var conn *db.DB
	assert.Error(t, conn.Ping(context.Background()))
	assert.NoError(t, conn.Close())
	assert.Nil(t, conn.Conn())
	assert.Equal(t, db.DialectPostgres, conn.Dialect())
}

// TestMigrateIsIdempotent proves a second run applies nothing, so a restart never
// re-executes a migration.
func TestMigrateIsIdempotent(t *testing.T) {
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	require.NoError(t, db.Migrate(ctx, dialect, dsn))
	require.NoError(t, db.Migrate(ctx, dialect, dsn), "a repeated migration run must succeed")
}

// TestBootstrapIsIdempotent proves bootstrap reuses an existing database and
// leaves the schema intact.
func TestBootstrapIsIdempotent(t *testing.T) {
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	first, err := db.Bootstrap(ctx, dialect, dsn)
	require.NoError(t, err)
	require.NoError(t, first.Close())

	second, err := db.Bootstrap(ctx, dialect, dsn)
	require.NoError(t, err, "bootstrap must be safe to repeat")
	require.NoError(t, second.Close())
}

// TestMigrateRejectsUnreachableDatabase proves migration failure is reported.
func TestMigrateRejectsUnreachableDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := db.Migrate(ctx, db.DialectPostgres,
		"host=127.0.0.1 port=1 user=nobody dbname=nothing sslmode=disable")
	require.Error(t, err)
}

// tableColumns returns the column names of one table for the active engine.
//
// PostgreSQL exposes them through information_schema; SQLite exposes them through
// PRAGMA table_info. Both are introspection, not application SQL, so the branch
// lives in the test rather than in the service.
func tableColumns(t *testing.T, dialect db.Dialect, conn *db.DB, table string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var query string
	if dialect.IsSQLite() {
		query = "PRAGMA table_info(" + table + ")"
	} else {
		query = "SELECT column_name FROM information_schema.columns" +
			" WHERE table_schema = 'public' AND table_name = '" + table + "'"
	}

	rows, err := conn.Conn().QueryContext(ctx, query)
	require.NoError(t, err)
	defer rows.Close()

	var columns []string
	for rows.Next() {
		if dialect.IsSQLite() {
			// PRAGMA table_info yields (cid, name, type, notnull, dflt_value, pk).
			var cid, notNull, primaryKey int
			var name, columnType string
			var defaultValue any
			require.NoError(t, rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey))
			columns = append(columns, name)
			continue
		}
		var name string
		require.NoError(t, rows.Scan(&name))
		columns = append(columns, name)
	}
	require.NoError(t, rows.Err())
	return columns
}

// TestSchemaHasNoIdentityColumnInLiveDatabase proves the deployed schema matches
// the contract, not only the migration text.
func TestSchemaHasNoIdentityColumnInLiveDatabase(t *testing.T) {
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	// Every table is inspected, not only events: an identity column on a related
	// table would be just as much a contract violation.
	for _, table := range []string{
		"events", "event_labels", "signals", "signal_rules",
		"label_rules", "action_rules", "channels", "deliveries",
	} {
		for _, column := range tableColumns(t, dialect, conn, table) {
			lowered := strings.ToLower(column)
			for _, marker := range []string{"external", "user", "identity", "owner", "actor"} {
				assert.NotContains(t, lowered, marker,
					"table %s must not carry an identity column: %s", table, column)
			}
		}
	}
}

// TestLiveSchemaCarriesOriginFields proves the four origin fields exist in the
// deployed events table.
func TestLiveSchemaCarriesOriginFields(t *testing.T) {
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	columns := map[string]bool{}
	for _, name := range tableColumns(t, dialect, conn, "events") {
		columns[name] = true
	}

	for _, required := range []string{"source", "type", "intake_path", "signal_rule_id"} {
		assert.True(t, columns[required], "events must carry the origin field: %s", required)
	}
}
