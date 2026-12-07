package unit

import (
	"os"
	"path/filepath"
	"testing"

	"event_hub/src/config"
	"event_hub/src/db"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clearConfigEnv removes every supported variable so a test starts from defaults.
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"EVENT_HUB_PORT", "EVENT_HUB_HOST", "EVENT_HUB_DATABASE_DRIVER", "EVENT_HUB_DATABASE_DSN",
		"EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED", "EVENT_HUB_DEFAULT_LIST_LIMIT",
		"EVENT_HUB_MAX_LIST_LIMIT", "EVENT_HUB_SHUTDOWN_TIMEOUT_SECONDS",
		"EVENT_HUB_DELIVERY_MAX_ATTEMPTS", "EVENT_HUB_DELIVERY_BACKOFF_BASE_MS",
		"EVENT_HUB_DELIVERY_TIMEOUT_SECONDS", "EVENT_HUB_DELIVERY_POLL_INTERVAL_MS",
		"EVENT_HUB_REDACT_FIELDS",
		"EVENT_HUB_LOG_LEVEL", "EVENT_HUB_LOG_OUTPUT", "EVENT_HUB_LOG_FILE_PATH",
		"EVENT_HUB_LOG_MAX_SIZE_MB", "EVENT_HUB_LOG_MAX_BACKUPS", "EVENT_HUB_LOG_MAX_AGE_DAYS",
	} {
		_ = os.Unsetenv(key)
	}
}

// TestDefaultConfigIsValid proves the service can start with no configuration.
func TestDefaultConfigIsValid(t *testing.T) {
	clearConfigEnv(t)
	cfg := config.DefaultConfig()
	require.NoError(t, cfg.Validate())
	assert.Equal(t, 8005, cfg.Port)
	assert.True(t, cfg.AuditWriteFailClosed, "audit writes must fail closed by default")
	assert.Equal(t, ":8005", cfg.Addr())
}

// TestLoadFromEnvOverridesDefaults proves environment values win over defaults.
func TestLoadFromEnvOverridesDefaults(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("EVENT_HUB_PORT", "9123")
	t.Setenv("EVENT_HUB_LOG_LEVEL", "debug")
	t.Setenv("EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED", "false")

	cfg, err := config.LoadFromEnv()
	require.NoError(t, err)
	assert.Equal(t, 9123, cfg.Port)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.False(t, cfg.AuditWriteFailClosed)
}

// TestDotEnvLocalTakesPrecedenceOverDotEnv is the regression test for the defect
// recorded in data_pool/issues/config-dotenv-precedence-inverts-env-local.md.
// godotenv never overrides an existing key, so .env.local must be loaded first.
func TestDotEnvLocalTakesPrecedenceOverDotEnv(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, ".env"), "EVENT_HUB_PORT=7001\nEVENT_HUB_LOG_LEVEL=warn\n")
	writeFixture(t, filepath.Join(dir, ".env.local"), "EVENT_HUB_PORT=7002\n")

	restore := chdir(t, dir)
	defer restore()

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, 7002, cfg.Port, ".env.local must win over .env")
	assert.Equal(t, "warn", cfg.LogLevel, "a key only present in .env must still apply")
}

// TestProcessEnvBeatsDotEnvFiles proves the documented precedence order.
func TestProcessEnvBeatsDotEnvFiles(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, ".env"), "EVENT_HUB_PORT=7001\n")
	writeFixture(t, filepath.Join(dir, ".env.local"), "EVENT_HUB_PORT=7002\n")

	restore := chdir(t, dir)
	defer restore()

	t.Setenv("EVENT_HUB_PORT", "7003")

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, 7003, cfg.Port, "process environment must win")
}

// TestDotEnvFilesReportsAppliedFiles proves startup logging can name the sources.
func TestDotEnvFilesReportsAppliedFiles(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, ".env"), "EVENT_HUB_PORT=7001\n")

	restore := chdir(t, dir)
	defer restore()

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, []string{".env"}, cfg.DotEnvFiles())
}

// TestValidateRejectsBadValues proves invalid configuration refuses to start.
func TestValidateRejectsBadValues(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*config.Config)
	}{
		{"port out of range", func(c *config.Config) { c.Port = 70000 }},
		{"negative port", func(c *config.Config) { c.Port = -1 }},
		{"empty dsn", func(c *config.Config) { c.DatabaseDSN = "   " }},
		{"unknown driver", func(c *config.Config) { c.DatabaseDriver = "mysql" }},
		{"zero default limit", func(c *config.Config) { c.DefaultListLimit = 0 }},
		{"zero max limit", func(c *config.Config) { c.MaxListLimit = 0 }},
		{"default exceeds max", func(c *config.Config) { c.DefaultListLimit = 200; c.MaxListLimit = 100 }},
		{"zero shutdown timeout", func(c *config.Config) { c.ShutdownTimeoutSeconds = 0 }},
		{"unknown log output", func(c *config.Config) { c.LogOutput = "syslog" }},
		{"file output without path", func(c *config.Config) { c.LogOutput = "file"; c.LogFilePath = "" }},
		{"unknown log level", func(c *config.Config) { c.LogLevel = "trace" }},
		{"zero rotation size", func(c *config.Config) { c.LogMaxSizeMB = 0 }},
		{"zero rotation backups", func(c *config.Config) { c.LogMaxBackups = 0 }},
		{"zero rotation age", func(c *config.Config) { c.LogMaxAgeDays = 0 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			tc.mutate(cfg)
			assert.Error(t, cfg.Validate())
		})
	}
}

// TestValidateAcceptsFileLogging proves a complete file configuration is valid.
func TestValidateAcceptsFileLogging(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.LogOutput = "file"
	cfg.LogFilePath = "/tmp/event_hub.log"
	assert.NoError(t, cfg.Validate())
}

// TestGetHelpersFallBackOnInvalidInput proves a malformed value cannot crash startup.
func TestGetHelpersFallBackOnInvalidInput(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("EVENT_HUB_PORT", "not-a-number")
	t.Setenv("EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED", "not-a-bool")

	cfg, err := config.LoadFromEnv()
	require.NoError(t, err)
	assert.Equal(t, 8005, cfg.Port, "invalid integer must fall back to the default")
	assert.True(t, cfg.AuditWriteFailClosed, "invalid boolean must fall back to the default")
}

// TestDatabaseDriverDefaultsToPostgres proves an existing deployment keeps
// working without a configuration change, because PostgreSQL stays the default.
func TestDatabaseDriverDefaultsToPostgres(t *testing.T) {
	clearConfigEnv(t)

	cfg, err := config.LoadFromEnv()
	require.NoError(t, err)
	assert.Equal(t, "postgres", cfg.DatabaseDriver)

	dialect, err := cfg.Dialect()
	require.NoError(t, err)
	assert.Equal(t, db.DialectPostgres, dialect)
}

// TestDatabaseDriverSelectsSQLite proves the embedded engine can be selected from
// the environment and resolves to the SQLite dialect.
func TestDatabaseDriverSelectsSQLite(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("EVENT_HUB_DATABASE_DRIVER", "sqlite")
	t.Setenv("EVENT_HUB_DATABASE_DSN", "/tmp/event_hub.db")

	cfg, err := config.LoadFromEnv()
	require.NoError(t, err)

	dialect, err := cfg.Dialect()
	require.NoError(t, err)
	assert.Equal(t, db.DialectSQLite, dialect)
}

// TestDatabaseDriverIsCaseInsensitive proves an operator writing "SQLite" is not
// punished for capitalisation.
func TestDatabaseDriverIsCaseInsensitive(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("EVENT_HUB_DATABASE_DRIVER", "SQLite")

	cfg, err := config.LoadFromEnv()
	require.NoError(t, err)

	dialect, err := cfg.Dialect()
	require.NoError(t, err)
	assert.Equal(t, db.DialectSQLite, dialect)
}

// TestRedactFieldsDefaultsToEmpty proves the built-in redaction list is not
// duplicated into configuration, because the defaults live in one place and a
// second copy would drift.
func TestRedactFieldsDefaultsToEmpty(t *testing.T) {
	clearConfigEnv(t)

	cfg, err := config.LoadFromEnv()
	require.NoError(t, err)
	assert.Empty(t, cfg.RedactFields)
}

// TestRedactFieldsParsesCommaSeparatedList proves the configured additions are
// split and trimmed, because an operator writes them as one comma-separated
// value and stray spaces must not become part of a field name.
func TestRedactFieldsParsesCommaSeparatedList(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("EVENT_HUB_REDACT_FIELDS", " pin , otp ,, ")

	cfg, err := config.LoadFromEnv()
	require.NoError(t, err)
	assert.Equal(t, []string{"pin", "otp"}, cfg.RedactFields)
}

// TestRedactFieldsBlankValueKeepsDefault proves a whitespace-only value is
// treated as unset, because an empty list must not be mistaken for a deliberate
// configuration.
func TestRedactFieldsBlankValueKeepsDefault(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("EVENT_HUB_REDACT_FIELDS", "   ")

	cfg, err := config.LoadFromEnv()
	require.NoError(t, err)
	assert.Empty(t, cfg.RedactFields)
}

// writeFixture writes a small fixture file.
func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// chdir moves into dir and returns a function restoring the previous directory.
func chdir(t *testing.T, dir string) func() {
	t.Helper()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	return func() {
		require.NoError(t, os.Chdir(previous))
	}
}
