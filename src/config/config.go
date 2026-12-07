package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

// Config holds all runtime configuration for the event_hub service.
// Every field has a default so the service can start without manual tuning.
type Config struct {
	Port int    `env:"EVENT_HUB_PORT" default:"8005"`
	Host string `env:"EVENT_HUB_HOST" default:""`

	// DatabaseDSN points at the shared PostgreSQL instance. The database name
	// is fixed by the bootstrap step, so the DSN only supplies connection
	// settings and credentials.
	DatabaseDSN string `env:"EVENT_HUB_DATABASE_DSN" default:"host=127.0.0.1 port=5432 user=data_hub dbname=data_hub_event_hub sslmode=disable"`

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

	// DeliveryTimeoutSeconds bounds one HTTP attempt. A destination that accepts
	// the connection and never answers would otherwise hold a worker slot forever.
	DeliveryTimeoutSeconds int `env:"EVENT_HUB_DELIVERY_TIMEOUT_SECONDS" default:"10"`

	// DeliveryPollIntervalMs is how often the worker looks for pending deliveries.
	DeliveryPollIntervalMs int `env:"EVENT_HUB_DELIVERY_POLL_INTERVAL_MS" default:"1000"`

	// RedactFields adds field names to the built-in redaction list. It extends
	// the default list and never replaces it, so a deployment cannot remove a
	// baseline name and silently weaken the guarantee.
	RedactFields []string `env:"EVENT_HUB_REDACT_FIELDS"`

	LogLevel      string `env:"EVENT_HUB_LOG_LEVEL" default:"info"`
	LogOutput     string `env:"EVENT_HUB_LOG_OUTPUT" default:"stdout"`
	LogFilePath   string `env:"EVENT_HUB_LOG_FILE_PATH" default:""`
	LogMaxSizeMB  int    `env:"EVENT_HUB_LOG_MAX_SIZE_MB" default:"100"`
	LogMaxBackups int    `env:"EVENT_HUB_LOG_MAX_BACKUPS" default:"10"`
	LogMaxAgeDays int    `env:"EVENT_HUB_LOG_MAX_AGE_DAYS" default:"30"`

	// dotEnvFiles records which dotenv files contributed, for startup logging.
	// It is unexported because it is diagnostic state, not configuration.
	dotEnvFiles []string
}

// DefaultConfig returns a configuration populated with built-in defaults.
func DefaultConfig() *Config {
	return &Config{
		Port:                   8005,
		Host:                   "",
		DatabaseDSN:            "host=127.0.0.1 port=5432 user=data_hub dbname=data_hub_event_hub sslmode=disable",
		AuditWriteFailClosed:   true,
		DefaultListLimit:       20,
		MaxListLimit:           100,
		ShutdownTimeoutSeconds: 10,
		DeliveryMaxAttempts:    5,
		DeliveryBackoffBaseMs:  1000,
		DeliveryTimeoutSeconds: 10,
		DeliveryPollIntervalMs: 1000,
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
	cfg.DatabaseDSN = getString("EVENT_HUB_DATABASE_DSN", cfg.DatabaseDSN)
	cfg.AuditWriteFailClosed = getBool("EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED", cfg.AuditWriteFailClosed)
	cfg.DefaultListLimit = getInt("EVENT_HUB_DEFAULT_LIST_LIMIT", cfg.DefaultListLimit)
	cfg.MaxListLimit = getInt("EVENT_HUB_MAX_LIST_LIMIT", cfg.MaxListLimit)
	cfg.ShutdownTimeoutSeconds = getInt("EVENT_HUB_SHUTDOWN_TIMEOUT_SECONDS", cfg.ShutdownTimeoutSeconds)
	cfg.DeliveryMaxAttempts = getInt("EVENT_HUB_DELIVERY_MAX_ATTEMPTS", cfg.DeliveryMaxAttempts)
	cfg.DeliveryBackoffBaseMs = getInt("EVENT_HUB_DELIVERY_BACKOFF_BASE_MS", cfg.DeliveryBackoffBaseMs)
	cfg.DeliveryTimeoutSeconds = getInt("EVENT_HUB_DELIVERY_TIMEOUT_SECONDS", cfg.DeliveryTimeoutSeconds)
	cfg.DeliveryPollIntervalMs = getInt("EVENT_HUB_DELIVERY_POLL_INTERVAL_MS", cfg.DeliveryPollIntervalMs)
	cfg.RedactFields = getList("EVENT_HUB_REDACT_FIELDS", cfg.RedactFields)
	cfg.LogLevel = getString("EVENT_HUB_LOG_LEVEL", cfg.LogLevel)
	cfg.LogOutput = getString("EVENT_HUB_LOG_OUTPUT", cfg.LogOutput)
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
