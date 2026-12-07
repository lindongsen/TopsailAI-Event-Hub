package unit

import (
	"strings"
	"testing"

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
		"host=127.0.0.1 port=5432 user=data_hub dbname=ignored sslmode=disable")
	require.NoError(t, err)

	assert.Contains(t, maintenanceDSN, "/postgres")
	assert.Contains(t, targetDSN, "/data_hub_event_hub")
	assert.NotContains(t, targetDSN, "ignored", "the database name must not come from the DSN")
}

// TestBootstrapDSNsOmitsEmptyPassword proves an empty password never produces the
// ambiguous `password= dbname=` form that makes drivers swallow later keys.
func TestBootstrapDSNsOmitsEmptyPassword(t *testing.T) {
	_, targetDSN, err := db.BootstrapDSNs(
		"host=127.0.0.1 port=5432 user=data_hub dbname=data_hub_event_hub sslmode=disable")
	require.NoError(t, err)

	assert.NotContains(t, targetDSN, "password")
	assert.Contains(t, targetDSN, "sslmode=disable")
}

// TestBootstrapDSNsKeepsPassword proves a supplied password survives the rewrite.
func TestBootstrapDSNsKeepsPassword(t *testing.T) {
	_, targetDSN, err := db.BootstrapDSNs(
		"host=127.0.0.1 port=5432 user=data_hub password=secret dbname=data_hub_event_hub sslmode=disable")
	require.NoError(t, err)

	assert.Contains(t, targetDSN, "secret")
	assert.Contains(t, targetDSN, "/data_hub_event_hub")
}

// TestBootstrapDSNsRejectsMalformedDSN proves a bad DSN fails loudly at startup.
func TestBootstrapDSNsRejectsMalformedDSN(t *testing.T) {
	_, _, err := db.BootstrapDSNs("this is not a dsn")
	assert.Error(t, err)
}
