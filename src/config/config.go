package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"

	"event_hub/src/db"
)

// Config holds all runtime configuration for the event_hub service.
// Every field has a default so the service can start without manual tuning.
type Config struct {
	Port int    `env:"EVENT_HUB_PORT" default:"8005"`
	Host string `env:"EVENT_HUB_HOST" default:""`

	// DatabaseDriver selects the SQL engine. Supported values are "postgres"
	// and "sqlite". PostgreSQL is the default so an existing deployment keeps
	// working without a configuration change.
	DatabaseDriver string `env:"EVENT_HUB_DATABASE_DRIVER" default:"postgres"`

	// DatabaseDSN points at the database. For PostgreSQL the database name is
	// fixed by the bootstrap step, so the DSN only supplies connection settings
	// and credentials. For SQLite it is a file path or a file: URI, and the
	// pragmas the service needs are appended automatically.
	DatabaseDSN string `env:"EVENT_HUB_DATABASE_DSN" default:"host=127.0.0.1 port=5432 user=event_hub dbname=event_hub sslmode=disable"`

	// AuditWriteFailClosed selects the behaviour when an audit record cannot be
	// persisted. The default refuses the operation instead of discarding the
	// record; the permissive mode must log the degradation.
	AuditWriteFailClosed bool `env:"EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED" default:"true"`

	DefaultListLimit int `env:"EVENT_HUB_DEFAULT_LIST_LIMIT" default:"20"`
	MaxListLimit     int `env:"EVENT_HUB_MAX_LIST_LIMIT" default:"100"`

	ShutdownTimeoutSeconds int `env:"EVENT_HUB_SHUTDOWN_TIMEOUT_SECONDS" default:"10"`

	// DeliveryMaxAttempts bounds how many times one delivery is attempted before
	// it is marked dead. The budget is configuration because the right number
	// depends on the destination and the incident, not on the code.
	DeliveryMaxAttempts int `env:"EVENT_HUB_DELIVERY_MAX_ATTEMPTS" default:"5"`

	// DeliveryBackoffBaseMs is the wait before the second attempt. Later attempts
	// double it, so a destination that is down is not hammered by every poll tick.
	DeliveryBackoffBaseMs int `env:"EVENT_HUB_DELIVERY_BACKOFF_BASE_MS" default:"1000"`

	// DeliveryTimeoutSeconds bounds one action attempt. A destination that accepts
	// the connection and never answers would otherwise hold a worker slot forever.
	// It bounds the adaptor process as well, because the budget belongs to the
	// deployment rather than to one transport.
	DeliveryTimeoutSeconds int `env:"EVENT_HUB_DELIVERY_TIMEOUT_SECONDS" default:"10"`

	// DeliveryPollIntervalMs is how often the worker looks for pending deliveries.
	DeliveryPollIntervalMs int `env:"EVENT_HUB_DELIVERY_POLL_INTERVAL_MS" default:"1000"`

	// RetentionDays bounds how long a stored event is kept. An event older than
	// this many days is removed by the retention sweep, together with its labels
	// and deliveries, so the store cannot grow without bound. The value is
	// configuration because the right window depends on the deployment, not on
	// the code. It must be positive: there is no "keep forever" setting, because
	// unbounded growth is the failure this mechanism exists to prevent.
	RetentionDays int `env:"EVENT_HUB_RETENTION_DAYS" default:"30"`

	// RetentionIntervalMs is how often the retention sweep runs.
	RetentionIntervalMs int `env:"EVENT_HUB_RETENTION_INTERVAL_MS" default:"3600000"`

	// RetentionBatchSize bounds how many events one delete statement removes, so
	// a large backlog is drained in bounded steps instead of one long
	// transaction that holds the write lock.
	RetentionBatchSize int `env:"EVENT_HUB_RETENTION_BATCH_SIZE" default:"500"`
	// ActionAdaptorManifest names a JSON document mapping a channel kind to the
	// adaptor binary that performs it.
	//
	// The mapping is deployment configuration and never an API field: PRD
	// invariant 15 forbids a caller-supplied script, and a kind-to-binary mapping
	// a request could set would make the service a remote-code-execution entry
	// point. Only the process owner can write this file.
	//
	// An empty value resolves the shipped adaptors next to the service binary and
	// then on PATH, so a plain build works without any configuration.
	ActionAdaptorManifest string `env:"EVENT_HUB_ACTION_ADAPTOR_MANIFEST" default:""`

	// RedactFields adds field names to the built-in redaction list. It extends
	// the default list and never replaces it, so a deployment cannot remove a
	// baseline name and silently weaken the guarantee.
	RedactFields []string `env:"EVENT_HUB_REDACT_FIELDS"`

	// DashboardIdentities lists the caller identities the dashboard offers as a
	// dropdown. The service stores no identity, so the candidate list is
	// deployment configuration rather than a database read. An empty list keeps
	// the dashboard's free-text identity field, so no deployment breaks.
	DashboardIdentities []string `env:"EVENT_HUB_DASHBOARD_IDENTITIES"`
	LogLevel            string   `env:"EVENT_HUB_LOG_LEVEL" default:"info"`
	LogOutput           string   `env:"EVENT_HUB_LOG_OUTPUT" default:"stdout"`
	LogFilePath         string   `env:"EVENT_HUB_LOG_FILE_PATH" default:""`
	LogMaxSizeMB        int      `env:"EVENT_HUB_LOG_MAX_SIZE_MB" default:"100"`
	LogMaxBackups       int      `env:"EVENT_HUB_LOG_MAX_BACKUPS" default:"10"`
	LogMaxAgeDays       int      `env:"EVENT_HUB_LOG_MAX_AGE_DAYS" default:"30"`

	// dotEnvFiles records which dotenv files contributed, for startup logging.
	// It is unexported because it is diagnostic state, not configuration.
	dotEnvFiles []string
}

// DefaultConfig returns a configuration populated with built-in defaults.
func DefaultConfig() *Config {
	return &Config{
		Port:                   8005,
		Host:                   "",
		DatabaseDriver:         "postgres",
		DatabaseDSN:            "host=127.0.0.1 port=5432 user=event_hub dbname=event_hub sslmode=disable",
		AuditWriteFailClosed:   true,
		DefaultListLimit:       20,
		MaxListLimit:           100,
		ShutdownTimeoutSeconds: 10,
		DeliveryMaxAttempts:    5,
		DeliveryBackoffBaseMs:  1000,
		DeliveryTimeoutSeconds: 10,
		DeliveryPollIntervalMs: 1000,
		RetentionDays:          30,
		RetentionIntervalMs:    3600000,
		RetentionBatchSize:     500,
		LogLevel:               "info",
		LogOutput:              "stdout",
		LogMaxSizeMB:           100,
		LogMaxBackups:          10,
		LogMaxAgeDays:          30,
	}
}

// Load resolves configuration with the precedence required by the project
// convention: process environment, then .env.local, then .env, then defaults.
//
// godotenv never overrides a key that is already set, so the higher-priority
// file must be loaded first. Loading .env first would let it shadow .env.local,
// which is the defect recorded in data_pool/issues/config-dotenv-precedence-inverts-env-local.md.
func Load() (*Config, error) {
	files := loadDotEnvFiles()
	cfg := DefaultConfig()
	if err := applyEnv(cfg); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.dotEnvFiles = files
	return cfg, nil
}

// LoadFromEnv resolves configuration from the process environment only.
// It exists so tests and one-shot commands never depend on dotenv files.
func LoadFromEnv() (*Config, error) {
	cfg := DefaultConfig()
	if err := applyEnv(cfg); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// loadDotEnvFiles loads dotenv files in descending priority order and returns
// the names that were actually applied. Values are never logged.
func loadDotEnvFiles() []string {
	var applied []string
	for _, name := range []string{".env.local", ".env"} {
		if _, err := os.Stat(name); err != nil {
			continue
		}
		if err := godotenv.Load(name); err != nil {
			continue
		}
		applied = append(applied, name)
	}
	return applied
}

// DotEnvFiles reports which dotenv files contributed to this configuration.
func (c *Config) DotEnvFiles() []string {
	return c.dotEnvFiles
}

// applyEnv copies every supported environment variable onto the configuration.
func applyEnv(cfg *Config) error {
	cfg.Port = getInt("EVENT_HUB_PORT", cfg.Port)
	cfg.Host = getString("EVENT_HUB_HOST", cfg.Host)
	cfg.DatabaseDriver = getString("EVENT_HUB_DATABASE_DRIVER", cfg.DatabaseDriver)
	cfg.DatabaseDSN = getString("EVENT_HUB_DATABASE_DSN", cfg.DatabaseDSN)
	cfg.AuditWriteFailClosed = getBool("EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED", cfg.AuditWriteFailClosed)
	cfg.DefaultListLimit = getInt("EVENT_HUB_DEFAULT_LIST_LIMIT", cfg.DefaultListLimit)
	cfg.MaxListLimit = getInt("EVENT_HUB_MAX_LIST_LIMIT", cfg.MaxListLimit)
	cfg.ShutdownTimeoutSeconds = getInt("EVENT_HUB_SHUTDOWN_TIMEOUT_SECONDS", cfg.ShutdownTimeoutSeconds)
	cfg.DeliveryMaxAttempts = getInt("EVENT_HUB_DELIVERY_MAX_ATTEMPTS", cfg.DeliveryMaxAttempts)
	cfg.RetentionDays = getInt("EVENT_HUB_RETENTION_DAYS", cfg.RetentionDays)
	cfg.RetentionIntervalMs = getInt("EVENT_HUB_RETENTION_INTERVAL_MS", cfg.RetentionIntervalMs)
	cfg.RetentionBatchSize = getInt("EVENT_HUB_RETENTION_BATCH_SIZE", cfg.RetentionBatchSize)
	cfg.DeliveryBackoffBaseMs = getInt("EVENT_HUB_DELIVERY_BACKOFF_BASE_MS", cfg.DeliveryBackoffBaseMs)
	cfg.DeliveryTimeoutSeconds = getInt("EVENT_HUB_DELIVERY_TIMEOUT_SECONDS", cfg.DeliveryTimeoutSeconds)
	cfg.DeliveryPollIntervalMs = getInt("EVENT_HUB_DELIVERY_POLL_INTERVAL_MS", cfg.DeliveryPollIntervalMs)
	cfg.RedactFields = getList("EVENT_HUB_REDACT_FIELDS", cfg.RedactFields)
	cfg.DashboardIdentities = getList("EVENT_HUB_DASHBOARD_IDENTITIES", cfg.DashboardIdentities)
	cfg.LogLevel = getString("EVENT_HUB_LOG_LEVEL", cfg.LogLevel)
	cfg.LogOutput = getString("EVENT_HUB_LOG_OUTPUT", cfg.LogOutput)
	cfg.ActionAdaptorManifest = getString("EVENT_HUB_ACTION_ADAPTOR_MANIFEST", cfg.ActionAdaptorManifest)
	cfg.LogFilePath = getString("EVENT_HUB_LOG_FILE_PATH", cfg.LogFilePath)
	cfg.LogMaxSizeMB = getInt("EVENT_HUB_LOG_MAX_SIZE_MB", cfg.LogMaxSizeMB)
	cfg.LogMaxBackups = getInt("EVENT_HUB_LOG_MAX_BACKUPS", cfg.LogMaxBackups)
	cfg.LogMaxAgeDays = getInt("EVENT_HUB_LOG_MAX_AGE_DAYS", cfg.LogMaxAgeDays)
	return nil
}

// Validate rejects a configuration that cannot serve correctly. A service that
// starts with a wrong value is worse than one that refuses to start.
func (c *Config) Validate() error {
	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("invalid EVENT_HUB_PORT: %d", c.Port)
	}
	if strings.TrimSpace(c.DatabaseDSN) == "" {
		return fmt.Errorf("EVENT_HUB_DATABASE_DSN is required")
	}
	// The driver name is validated here rather than at first query so a typo
	// refuses to start instead of surfacing as a confusing connection error.
	switch strings.ToLower(strings.TrimSpace(c.DatabaseDriver)) {
	case "", "postgres", "sqlite":
	default:
		return fmt.Errorf("EVENT_HUB_DATABASE_DRIVER must be 'postgres' or 'sqlite', got %q", c.DatabaseDriver)
	}
	if c.DefaultListLimit <= 0 {
		return fmt.Errorf("EVENT_HUB_DEFAULT_LIST_LIMIT must be positive")
	}
	if c.MaxListLimit <= 0 {
		return fmt.Errorf("EVENT_HUB_MAX_LIST_LIMIT must be positive")
	}
	if c.DefaultListLimit > c.MaxListLimit {
		return fmt.Errorf("EVENT_HUB_DEFAULT_LIST_LIMIT cannot exceed EVENT_HUB_MAX_LIST_LIMIT")
	}
	if c.ShutdownTimeoutSeconds <= 0 {
		return fmt.Errorf("EVENT_HUB_SHUTDOWN_TIMEOUT_SECONDS must be positive")
	}
	if c.DeliveryMaxAttempts <= 0 {
		return fmt.Errorf("EVENT_HUB_DELIVERY_MAX_ATTEMPTS must be positive")
	}
	if c.DeliveryBackoffBaseMs <= 0 {
		return fmt.Errorf("EVENT_HUB_DELIVERY_BACKOFF_BASE_MS must be positive")
	}
	if c.DeliveryTimeoutSeconds <= 0 {
		return fmt.Errorf("EVENT_HUB_DELIVERY_TIMEOUT_SECONDS must be positive")
	}
	if c.DeliveryPollIntervalMs <= 0 {
		return fmt.Errorf("EVENT_HUB_DELIVERY_POLL_INTERVAL_MS must be positive")
	}
	if c.RetentionDays <= 0 {
		return fmt.Errorf("EVENT_HUB_RETENTION_DAYS must be positive")
	}
	if c.RetentionIntervalMs <= 0 {
		return fmt.Errorf("EVENT_HUB_RETENTION_INTERVAL_MS must be positive")
	}
	if c.RetentionBatchSize <= 0 {
		return fmt.Errorf("EVENT_HUB_RETENTION_BATCH_SIZE must be positive")
	}
	if c.LogOutput != "stdout" && c.LogOutput != "file" {
		return fmt.Errorf("EVENT_HUB_LOG_OUTPUT must be 'stdout' or 'file'")
	}
	if c.LogOutput == "file" && c.LogFilePath == "" {
		return fmt.Errorf("EVENT_HUB_LOG_FILE_PATH is required when EVENT_HUB_LOG_OUTPUT=file")
	}
	switch strings.ToLower(c.LogLevel) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("EVENT_HUB_LOG_LEVEL must be one of: debug, info, warn, error")
	}
	if c.LogMaxSizeMB <= 0 || c.LogMaxBackups <= 0 || c.LogMaxAgeDays <= 0 {
		return fmt.Errorf("log rotation bounds must be positive")
	}
	return nil
}

// Dialect resolves the configured driver name into the database dialect.
//
// Validate has already rejected an unsupported value, so a failure here can only
// mean the configuration was mutated after validation; it is still reported
// rather than silently defaulting.
func (c *Config) Dialect() (db.Dialect, error) {
	return db.ParseDialect(c.DatabaseDriver)
}

// ActionAdaptorManifestBytes returns the raw manifest document, or nil when the
// configuration named none.
//
// The document is read here rather than inside the adaptor package so the
// configuration boundary stays the only place that touches the filesystem for
// startup configuration. A read failure is returned rather than treated as
// "no manifest", because silently falling back to the built-in resolution would
// hide a deployment mistake behind a service that appears to work.
func (c *Config) ActionAdaptorManifestBytes() ([]byte, error) {
	if strings.TrimSpace(c.ActionAdaptorManifest) == "" {
		return nil, nil
	}

	raw, err := os.ReadFile(c.ActionAdaptorManifest)
	if err != nil {
		return nil, fmt.Errorf("read action adaptor manifest %q: %w", c.ActionAdaptorManifest, err)
	}
	return raw, nil
}

// Addr returns the listen address for the HTTP server.
func (c *Config) Addr() string {
	return fmt.Sprintf("%s:%d", c.Host, c.Port)
}

func getString(key, defaultValue string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultValue
}

func getInt(key string, defaultValue int) int {
	v := os.Getenv(key)
	if v == "" {
		return defaultValue
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return defaultValue
	}
	return i
}

func getBool(key string, defaultValue bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return defaultValue
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return defaultValue
	}
	return b
}

// getList reads a comma-separated environment variable into a slice.
//
// An unset or blank variable returns the default. Blank entries are dropped so a
// trailing comma does not inject an empty field name into the redaction set.
func getList(key string, defaultValue []string) []string {
	v := os.Getenv(key)
	if strings.TrimSpace(v) == "" {
		return defaultValue
	}

	parts := strings.Split(v, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		values = append(values, trimmed)
	}
	if len(values) == 0 {
		return defaultValue
	}
	return values
}
