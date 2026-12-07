package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// migrationsFS embeds every migration into the binary. The service never reads
// migration files from disk at runtime, so it works identically in a container,
// in tests, and in local development.
//
//go:embed migrations/*.sql
var migrationsFS embed.FS

// migrationsDir is the directory inside the embedded filesystem.
const migrationsDir = "migrations"

// Migrate opens its own connection, applies every embedded migration that has not
// been applied yet, and closes the connection.
//
// It is the standalone entry point used by tests and tooling. The service itself
// goes through Bootstrap, which migrates on the pool it keeps, because an
// in-memory SQLite database would be destroyed when a throwaway connection closes.
func Migrate(ctx context.Context, dialect Dialect, dsn string) error {
	if dialect.IsSQLite() && isSQLiteMemoryDSN(dsn) {
		// Migrating an in-memory database on a connection that is about to close
		// would report success while leaving nothing behind. Refusing is honest.
		return fmt.Errorf("cannot migrate an in-memory sqlite database on a temporary connection: use Bootstrap")
	}

	conn, err := sql.Open(dialect.DriverName(), dialect.NormalizeDSN(dsn))
	if err != nil {
		return fmt.Errorf("open target database: %w", err)
	}
	defer conn.Close()

	// SQLite serializes writers, so the migration connection must not compete with
	// the service pool for the single write lock.
	if dialect.IsSQLite() {
		conn.SetMaxOpenConns(1)
	}

	if err := conn.PingContext(ctx); err != nil {
		return fmt.Errorf("connect to target database: %w", err)
	}

	return migrateOn(ctx, conn, dialect)
}

// migrateOn applies pending migrations using an existing pool.
//
// The pool is not closed here: the caller owns it, and for SQLite an in-memory
// database lives exactly as long as that pool does.
func migrateOn(ctx context.Context, conn *sql.DB, dialect Dialect) error {
	files, err := ListMigrations()
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no embedded migrations found")
	}

	if err := ensureMigrationsTable(ctx, conn); err != nil {
		return err
	}

	applied := 0
	for _, file := range files {
		done, err := isApplied(ctx, conn, file.Version)
		if err != nil {
			return err
		}
		if done {
			continue
		}
		if err := applyMigration(ctx, conn, file); err != nil {
			return err
		}
		applied++
	}

	Info("database migrations completed", map[string]any{
		"driver":  dialect.String(),
		"total":   len(files),
		"applied": applied,
	})
	return nil
}

// MigrationFile is one embedded migration.
type MigrationFile struct {
	Version int
	Name    string
	Content string
}

// ListMigrations returns every embedded migration ordered by version.
func ListMigrations() ([]MigrationFile, error) {
	entries, err := migrationsFS.ReadDir(migrationsDir)
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}

	var files []MigrationFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		version, err := parseVersion(entry.Name())
		if err != nil {
			return nil, err
		}
		content, err := migrationsFS.ReadFile(migrationsDir + "/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", entry.Name(), err)
		}
		files = append(files, MigrationFile{Version: version, Name: entry.Name(), Content: string(content)})
	}

	sort.Slice(files, func(i, j int) bool { return files[i].Version < files[j].Version })
	return files, nil
}

// parseVersion extracts the numeric prefix from a migration filename.
func parseVersion(name string) (int, error) {
	digits := name
	if idx := strings.Index(name, "_"); idx > 0 {
		digits = name[:idx]
	} else {
		digits = strings.TrimSuffix(name, ".sql")
	}
	version, err := strconv.Atoi(digits)
	if err != nil {
		return 0, fmt.Errorf("migration %q has no numeric version prefix", name)
	}
	return version, nil
}

// ensureMigrationsTable creates the bookkeeping table when it is absent.
func ensureMigrationsTable(ctx context.Context, conn *sql.DB) error {
	_, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at_ms BIGINT NOT NULL
	)`)
	if err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	return nil
}

// isApplied reports whether a migration version was already recorded.
func isApplied(ctx context.Context, conn *sql.DB, version int) (bool, error) {
	var count int
	err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = $1", version).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check migration %d: %w", version, err)
	}
	return count > 0, nil
}

// applyMigration runs one migration and records it in the same transaction, so a
// failure never leaves a half-applied schema recorded as complete.
func applyMigration(ctx context.Context, conn *sql.DB, file MigrationFile) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration %d: %w", file.Version, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, file.Content); err != nil {
		return fmt.Errorf("apply migration %s: %w", file.Name, err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO schema_migrations (version, applied_at_ms) VALUES ($1, $2)",
		file.Version, nowMillis()); err != nil {
		return fmt.Errorf("record migration %s: %w", file.Name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %s: %w", file.Name, err)
	}
	Info("migration applied", map[string]any{"version": file.Version, "name": file.Name})
	return nil
}
