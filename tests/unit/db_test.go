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

// TestListMigrationsFindsEmbeddedSchema proves migrations are compiled into the
// binary, so the service never depends on the repository layout at runtime.
func TestListMigrationsFindsEmbeddedSchema(t *testing.T) {
	files, err := db.ListMigrations()
	require.NoError(t, err)
	require.NotEmpty(t, files, "at least one migration must be embedded")

	assert.Equal(t, 1, files[0].Version)
	assert.Equal(t, "001_initial_schema.sql", files[0].Name)
	assert.Contains(t, files[0].Content, "CREATE TABLE IF NOT EXISTS events")
}

// TestListMigrationsIsOrdered proves migrations apply in version order.
func TestListMigrationsIsOrdered(t *testing.T) {
	files, err := db.ListMigrations()
	require.NoError(t, err)
	for i := 1; i < len(files); i++ {
		assert.Less(t, files[i-1].Version, files[i].Version,
			"migrations must be sorted ascending by version")
	}
}

// TestInitialSchemaHasNoIdentityColumn is the schema-level proof of the contract
// invariant "origin is a field, identity is not". A stored identity column would
// make the same event produce different rows for different callers.
//
// SQL comments are stripped first: the migration deliberately documents the
// absence of an identity column, and that prose must not be mistaken for a column.
func TestInitialSchemaHasNoIdentityColumn(t *testing.T) {
	files, err := db.ListMigrations()
	require.NoError(t, err)
	require.NotEmpty(t, files)

	schema := stripSQLComments(files[0].Content)
	for _, forbidden := range []string{
		"external_id", "external_user_id", "user_id", "owner_id", "actor_id", "identity",
	} {
		assert.NotContains(t, schema, forbidden,
			"schema must not contain an identity column: %s", forbidden)
	}
}

// stripSQLComments removes full-line `--` comments so assertions inspect only
// executable schema statements.
func stripSQLComments(sqlText string) string {
	var kept []string
	for _, line := range strings.Split(sqlText, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// TestInitialSchemaCarriesOriginFields proves every origin field required to
// distinguish the two intake paths exists in the stored schema.
func TestInitialSchemaCarriesOriginFields(t *testing.T) {
	files, err := db.ListMigrations()
	require.NoError(t, err)
	require.NotEmpty(t, files)

	schema := files[0].Content
	for _, required := range []string{
		"source", "type", "intake_path", "signal_rule_id",
	} {
		assert.Contains(t, schema, required,
			"schema must carry the origin field: %s", required)
	}
}

// TestInitialSchemaUsesMillisecondTimestamps proves the schema stays portable by
// using BIGINT millisecond columns instead of a database-specific date type.
func TestInitialSchemaUsesMillisecondTimestamps(t *testing.T) {
	files, err := db.ListMigrations()
	require.NoError(t, err)
	require.NotEmpty(t, files)

	schema := files[0].Content
	assert.Contains(t, schema, "create_at_ms    BIGINT NOT NULL")
	assert.Contains(t, schema, "update_at_ms    BIGINT NOT NULL")
	assert.NotContains(t, schema, "TIMESTAMP", "a database-specific date type is forbidden")
}

// TestBootstrapDSNsDeriveFixedDatabaseName proves the application database name is
// fixed by code, not taken from input.
func TestBootstrapDSNsDeriveFixedDatabaseName(t *testing.T) {
	maintenanceDSN, targetDSN, err := db.BootstrapDSNs(
		"host=127.0.0.1 port=5432 user=event_hub dbname=ignored sslmode=disable")
	require.NoError(t, err)

	assert.Contains(t, maintenanceDSN, "/postgres")
	assert.Contains(t, targetDSN, "/event_hub")
	assert.NotContains(t, targetDSN, "ignored", "the database name must not come from the DSN")
}

// TestBootstrapDSNsOmitsEmptyPassword proves an empty password never produces the
// ambiguous `password= dbname=` form that makes drivers swallow later keys.
func TestBootstrapDSNsOmitsEmptyPassword(t *testing.T) {
	_, targetDSN, err := db.BootstrapDSNs(
		"host=127.0.0.1 port=5432 user=event_hub dbname=event_hub sslmode=disable")
	require.NoError(t, err)

	assert.NotContains(t, targetDSN, "password")
	assert.Contains(t, targetDSN, "sslmode=disable")
}

// TestBootstrapDSNsKeepsPassword proves a supplied password survives the rewrite.
func TestBootstrapDSNsKeepsPassword(t *testing.T) {
	_, targetDSN, err := db.BootstrapDSNs(
		"host=127.0.0.1 port=5432 user=event_hub password=secret dbname=event_hub sslmode=disable")
	require.NoError(t, err)

	assert.Contains(t, targetDSN, "secret")
	assert.Contains(t, targetDSN, "/event_hub")
}

// TestBootstrapDSNsRejectsMalformedDSN proves a bad DSN fails loudly at startup.
func TestBootstrapDSNsRejectsMalformedDSN(t *testing.T) {
	_, _, err := db.BootstrapDSNs("this is not a dsn")
	assert.Error(t, err)
}

// TestParseDialectAcceptsSupportedEngines proves the two supported names resolve
// and that an unset value means the default rather than an error.
func TestParseDialectAcceptsSupportedEngines(t *testing.T) {
	cases := map[string]db.Dialect{
		"":         db.DialectPostgres,
		"postgres": db.DialectPostgres,
		"POSTGRES": db.DialectPostgres,
		" sqlite ": db.DialectSQLite,
		"SQLite":   db.DialectSQLite,
	}
	for value, expected := range cases {
		actual, err := db.ParseDialect(value)
		require.NoError(t, err, "value %q must be accepted", value)
		assert.Equal(t, expected, actual, "value %q must resolve to %s", value, expected)
	}
}

// TestParseDialectRejectsUnknownEngine proves a typo refuses to start instead of
// surfacing later as a confusing driver error.
func TestParseDialectRejectsUnknownEngine(t *testing.T) {
	for _, value := range []string{"mysql", "postgresql", "sqlite3", "mssql"} {
		_, err := db.ParseDialect(value)
		assert.Error(t, err, "value %q must be rejected", value)
	}
}

// TestDialectDriverNames proves each dialect maps to the driver registered with
// database/sql.
func TestDialectDriverNames(t *testing.T) {
	assert.Equal(t, "pgx", db.DialectPostgres.DriverName())
	assert.Equal(t, "sqlite", db.DialectSQLite.DriverName())
}

// TestSQLiteDSNGainsRequiredPragmas proves the connection settings SQLite needs
// are applied automatically, so a caller can supply a bare file path.
//
// Without foreign_keys the ON DELETE CASCADE that keeps label and delivery rows
// consistent would silently do nothing, which is a data-integrity failure rather
// than a performance one.
func TestSQLiteDSNGainsRequiredPragmas(t *testing.T) {
	normalized := db.DialectSQLite.NormalizeDSN("/tmp/event_hub.db")

	// The path is preserved verbatim. A `file:` prefix is deliberately not added:
	// it would turn a `#` in the path into a URI fragment delimiter.
	assert.True(t, strings.HasPrefix(normalized, "/tmp/event_hub.db?"),
		"the caller's path must be preserved, got %q", normalized)
	assert.Contains(t, normalized, "_pragma=foreign_keys(1)")
	assert.Contains(t, normalized, "_pragma=busy_timeout(5000)")
	assert.Contains(t, normalized, "_pragma=journal_mode(WAL)")
	assert.Contains(t, normalized, "_txlock=immediate")
}

// TestSQLiteDSNKeepsCallerSettings proves an existing query string is extended
// rather than replaced, so a caller's own parameters survive.
func TestSQLiteDSNKeepsCallerSettings(t *testing.T) {
	normalized := db.DialectSQLite.NormalizeDSN("file:/tmp/event_hub.db?cache=shared")

	assert.Contains(t, normalized, "cache=shared")
	assert.Contains(t, normalized, "_pragma=foreign_keys(1)")
}

// TestSQLiteDSNRespectsExplicitPragmas proves a caller who configured pragmas
// keeps full control instead of receiving a second, conflicting value.
func TestSQLiteDSNRespectsExplicitPragmas(t *testing.T) {
	explicit := "file:/tmp/event_hub.db?_pragma=foreign_keys(0)"
	assert.Equal(t, explicit, db.DialectSQLite.NormalizeDSN(explicit))
}

// TestPostgresDSNIsUnchanged proves the PostgreSQL path is untouched, so adding
// SQLite support cannot alter how an existing deployment connects.
func TestPostgresDSNIsUnchanged(t *testing.T) {
	dsn := "host=127.0.0.1 port=5432 user=event_hub dbname=event_hub sslmode=disable"
	assert.Equal(t, dsn, db.DialectPostgres.NormalizeDSN(dsn))
}

// TestSQLiteBootstrapCreatesMissingDirectory proves bootstrap prepares the file
// location, because SQLite reports only "unable to open database file" when the
// directory is absent.
func TestSQLiteBootstrapCreatesMissingDirectory(t *testing.T) {
	dir := t.TempDir()
	dsn := "file:" + filepath.Join(dir, "nested", "deeper", "event_hub.db")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := db.Bootstrap(ctx, db.DialectSQLite, dsn)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	info, err := os.Stat(filepath.Join(dir, "nested", "deeper", "event_hub.db"))
	require.NoError(t, err, "bootstrap must create the database file")
	assert.False(t, info.IsDir())
}

// TestSQLiteBootstrapIsIdempotent proves a restart reuses the file and applies no
// migration twice.
func TestSQLiteBootstrapIsIdempotent(t *testing.T) {
	dsn := "file:" + filepath.Join(t.TempDir(), "event_hub.db")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	first, err := db.Bootstrap(ctx, db.DialectSQLite, dsn)
	require.NoError(t, err)
	require.NoError(t, first.Close())

	second, err := db.Bootstrap(ctx, db.DialectSQLite, dsn)
	require.NoError(t, err)
	require.NoError(t, second.Close())
}

// TestSQLiteInMemoryBootstrapYieldsUsableSchema proves an in-memory database is
// migrated on the pool the caller keeps.
//
// An in-memory SQLite database exists only while a connection to it is open, so
// migrating on a throwaway connection and then opening a second pool would report
// success while handing back an empty database. This test fails if bootstrap ever
// goes back to that shape.
func TestSQLiteInMemoryBootstrapYieldsUsableSchema(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := db.Bootstrap(ctx, db.DialectSQLite, ":memory:")
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	// The schema must be visible through the returned pool, not only during
	// migration.
	var count int
	require.NoError(t, conn.Conn().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM deliveries").Scan(&count))
	assert.Equal(t, 0, count)

	// A write must also succeed, proving the pool is a live connection rather than
	// a handle to a database that no longer exists.
	_, err = conn.Conn().ExecContext(ctx,
		"INSERT INTO events (id, source, type, intake_path, data, create_at_ms, update_at_ms)"+
			" VALUES ($1, $2, $3, $4, $5, $6, $7)",
		"evt-memory-1", "test", "memory.probe", "api", "{}", 1, 1)
	require.NoError(t, err)
}

// TestMigrateRefusesInMemorySQLite proves the standalone migration entry point
// refuses a database it cannot leave behind, instead of reporting a false success.
func TestMigrateRefusesInMemorySQLite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := db.Migrate(ctx, db.DialectSQLite, ":memory:")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "in-memory")
}
