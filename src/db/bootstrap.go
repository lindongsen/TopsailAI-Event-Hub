package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	// DatabaseName is the application-owned PostgreSQL database.
	DatabaseName = "event_hub"
	// maintenanceDatabase is the always-present database used to create ours.
	maintenanceDatabase = "postgres"
)

// Bootstrap prepares the database, opens the connection pool, and applies the
// embedded migrations. It is idempotent: an existing database is reused, and
// applied migrations are skipped.
//
// The returned pool is the one the service must use. Migrations are applied on
// that same pool rather than on a throwaway connection, because an in-memory
// SQLite database exists only as long as a connection to it is open: migrating
// on a separate connection and then opening a second pool would hand the service
// an empty database with no schema.
//
// The two engines need different preparation. PostgreSQL requires connecting to a
// maintenance database to create the application database. SQLite creates the file
// on first connect, so the only preparation is making sure its directory exists;
// creating a database is not a step that can fail for lack of privilege.
func Bootstrap(ctx context.Context, dialect Dialect, dsn string) (*DB, error) {
	targetDSN := dsn
	if dialect.IsSQLite() {
		if err := prepareSQLiteDirectory(dsn); err != nil {
			return nil, err
		}
	} else {
		// PostgreSQL bootstrap rewrites the database name to the fixed constant,
		// so the pool must be opened on the rewritten DSN. Opening the caller's
		// original DSN would connect to a database bootstrap never prepared.
		rewritten, err := preparePostgres(ctx, dsn)
		if err != nil {
			return nil, err
		}
		targetDSN = rewritten
	}

	conn, err := Open(ctx, dialect, targetDSN)
	if err != nil {
		return nil, err
	}

	if err := migrateOn(ctx, conn.Conn(), dialect); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// prepareSQLiteDirectory creates the parent directory of a file-backed database.
//
// The directory is created because SQLite reports a bare "unable to open database
// file" when it is missing, which does not say which directory is absent. An
// in-memory database has no directory and needs no preparation.
func prepareSQLiteDirectory(dsn string) error {
	path := sqliteFilePath(dsn)
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create sqlite directory %s: %w", dir, err)
	}
	return nil
}

// preparePostgres creates the fixed application database when it is absent and
// returns the DSN that points at it.
func preparePostgres(ctx context.Context, dsn string) (string, error) {
	maintenanceDSN, targetDSN, err := BootstrapDSNs(dsn)
	if err != nil {
		return "", err
	}

	maintenance, err := sql.Open("pgx", maintenanceDSN)
	if err != nil {
		return "", fmt.Errorf("open maintenance database: %w", err)
	}
	defer maintenance.Close()

	if err := maintenance.PingContext(ctx); err != nil {
		return "", fmt.Errorf("connect to maintenance database: %w", err)
	}

	exists, err := databaseExists(ctx, maintenance, DatabaseName)
	if err != nil {
		return "", fmt.Errorf("detect target database: %w", err)
	}
	if exists {
		Info("target database already exists", map[string]any{"database": DatabaseName})
	} else if err := createDatabase(ctx, maintenance, DatabaseName); err != nil {
		// A missing CREATE privilege is recoverable only if a DBA pre-created the
		// database; report the failure instead of pretending bootstrap succeeded.
		return "", fmt.Errorf("create database %s: %w", DatabaseName, err)
	} else {
		Info("target database created", map[string]any{"database": DatabaseName})
	}

	return targetDSN, nil
}

// BootstrapDSNs derives the maintenance and fixed application database DSNs.
//
// The database name is replaced with a constant, but every connection setting
// from the caller's DSN is preserved. Dropping a setting such as sslmode would
// silently change how the service connects, so the rewrite must be lossless.
//
// This function is PostgreSQL-specific by nature: SQLite has no maintenance
// database and no database name to rewrite.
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
