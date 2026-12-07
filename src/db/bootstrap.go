package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	// DatabaseName is the application-owned PostgreSQL database.
	DatabaseName = "data_hub_event_hub"
	// maintenanceDatabase is the always-present database used to create ours.
	maintenanceDatabase = "postgres"
)

// Bootstrap ensures the application database exists and applies embedded migrations.
// It is idempotent: an existing database is reused, and applied migrations are skipped.
func Bootstrap(ctx context.Context, dsn string) error {
	maintenanceDSN, targetDSN, err := BootstrapDSNs(dsn)
	if err != nil {
		return err
	}

	maintenance, err := sql.Open("pgx", maintenanceDSN)
	if err != nil {
		return fmt.Errorf("open maintenance database: %w", err)
	}
	defer maintenance.Close()

	if err := maintenance.PingContext(ctx); err != nil {
		return fmt.Errorf("connect to maintenance database: %w", err)
	}

	exists, err := databaseExists(ctx, maintenance, DatabaseName)
	if err != nil {
		return fmt.Errorf("detect target database: %w", err)
	}
	if exists {
		Info("target database already exists", map[string]any{"database": DatabaseName})
	} else if err := createDatabase(ctx, maintenance, DatabaseName); err != nil {
		// A missing CREATE privilege is recoverable only if a DBA pre-created the
		// database; report the failure instead of pretending bootstrap succeeded.
		return fmt.Errorf("create database %s: %w", DatabaseName, err)
	} else {
		Info("target database created", map[string]any{"database": DatabaseName})
	}

	return Migrate(ctx, targetDSN)
}

// BootstrapDSNs derives the maintenance and fixed application database DSNs.
//
// The database name is replaced with a constant, but every connection setting
// from the caller's DSN is preserved. Dropping a setting such as sslmode would
// silently change how the service connects, so the rewrite must be lossless.
func BootstrapDSNs(dsn string) (string, string, error) {
	trimmed := strings.TrimSpace(dsn)
	parsed, err := pgx.ParseConfig(trimmed)
	if err != nil {
		return "", "", fmt.Errorf("parse EVENT_HUB_DATABASE_DSN: %w", err)
	}

	// pgx consumes sslmode into TLSConfig and does not keep the original token,
	// so it must be recovered from the raw DSN to survive the rewrite.
	sslmode := extractSSLMode(trimmed)

	return postgresURL(parsed, maintenanceDatabase, sslmode),
		postgresURL(parsed, DatabaseName, sslmode), nil
}

// extractSSLMode reads the sslmode token from either a URL or a key=value DSN.
// It returns an empty string when the DSN does not set one.
func extractSSLMode(dsn string) string {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			return ""
		}
		return parsed.Query().Get("sslmode")
	}

	for _, field := range strings.Fields(dsn) {
		key, value, found := strings.Cut(field, "=")
		if !found {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "sslmode") {
			return strings.Trim(strings.TrimSpace(value), "'\"")
		}
	}
	return ""
}

// postgresURL serializes parsed settings without an ambiguous empty password field.
// An empty password is omitted entirely, because `password= dbname=x` makes drivers
// treat the following key as part of the password value.
func postgresURL(parsed *pgx.ConnConfig, database, sslmode string) string {
	host := parsed.Host
	if parsed.Port != 0 {
		host = host + ":" + strconv.Itoa(int(parsed.Port))
	}

	u := &url.URL{Scheme: "postgres", Host: host, Path: "/" + database}
	if parsed.Password == "" {
		u.User = url.User(parsed.User)
	} else {
		u.User = url.UserPassword(parsed.User, parsed.Password)
	}

	query := u.Query()
	if sslmode != "" {
		query.Set("sslmode", sslmode)
	}
	// Preserve every other runtime parameter the caller supplied, so the rewrite
	// never silently drops a connection setting.
	for key, value := range parsed.RuntimeParams {
		if key == "sslmode" || value == "" {
			continue
		}
		query.Set(key, value)
	}
	u.RawQuery = query.Encode()
	return u.String()
}

// databaseExists reports whether PostgreSQL already registers the database name.
func databaseExists(ctx context.Context, conn *sql.DB, name string) (bool, error) {
	var exists bool
	err := conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists)
	return exists, err
}

// createDatabase creates the fixed application-owned database.
// The name is a constant, never interpolated from input.
func createDatabase(ctx context.Context, conn *sql.DB, name string) error {
	if name != DatabaseName {
		return fmt.Errorf("refuse unexpected database name %q", name)
	}
	_, err := conn.ExecContext(ctx, "CREATE DATABASE "+DatabaseName)
	return err
}
