package db

import (
	"fmt"
	"strings"
)

// Dialect identifies the SQL engine the service stores data in.
//
// The service supports two engines and nothing else. A dialect is a closed set
// rather than a free-form string so an unsupported value is rejected at startup
// instead of failing later on the first query.
type Dialect string

const (
	// DialectPostgres is the production engine. It is the default so an existing
	// deployment keeps working without a configuration change.
	DialectPostgres Dialect = "postgres"
	// DialectSQLite is the embedded engine. It needs no server, which makes a
	// development checkout and a single-node install runnable without one.
	DialectSQLite Dialect = "sqlite"
)

// sqlitePragmas are the connection settings SQLite needs to behave like a server
// database rather than a bare file.
//
//   - foreign_keys: SQLite ignores foreign keys unless asked, so the ON DELETE
//     CASCADE that keeps label and delivery rows consistent would silently do
//     nothing.
//   - busy_timeout: a concurrent writer waits instead of failing immediately with
//     SQLITE_BUSY.
//   - journal_mode(WAL): readers do not block the writer, so a page read cannot
//     stall intake.
//   - _txlock=immediate: a transaction takes the write lock when it begins, so two
//     writers cannot both read then deadlock on upgrade.
const sqlitePragmas = "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"

// ParseDialect validates a configured driver name.
//
// An empty value means "use the default", because an unset variable must not be
// an error. Anything else outside the supported set is rejected: a service that
// starts with a driver it cannot use is worse than one that refuses to start.
func ParseDialect(value string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", string(DialectPostgres):
		return DialectPostgres, nil
	case string(DialectSQLite):
		return DialectSQLite, nil
	default:
		return "", fmt.Errorf("unsupported database driver %q: must be %q or %q",
			value, DialectPostgres, DialectSQLite)
	}
}

// DriverName returns the name the driver registered with database/sql.
func (d Dialect) DriverName() string {
	if d == DialectSQLite {
		return "sqlite"
	}
	return "pgx"
}

// IsSQLite reports whether the dialect is the embedded engine.
func (d Dialect) IsSQLite() bool {
	return d == DialectSQLite
}

// String renders the dialect for logging.
func (d Dialect) String() string {
	if d == "" {
		return string(DialectPostgres)
	}
	return string(d)
}

// NormalizeDSN applies the connection settings each engine needs.
//
// PostgreSQL takes the DSN as given: pgx already understands both the URL and the
// key/value forms. SQLite needs the pragmas above, and they must be added without
// discarding settings the caller supplied, so an existing query string is extended
// rather than replaced.
func (d Dialect) NormalizeDSN(dsn string) string {
	if !d.IsSQLite() {
		return dsn
	}
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return trimmed
	}
	// A caller that already configured pragmas keeps full control; appending a
	// second value for the same pragma would make the effective setting depend on
	// the driver's ordering rules rather than on the caller's intent.
	if strings.Contains(trimmed, "_pragma=") || strings.Contains(trimmed, "_txlock=") {
		return trimmed
	}
	if strings.Contains(trimmed, "?") {
		return trimmed + "&" + sqlitePragmas
	}
	return trimmed + "?" + sqlitePragmas
}

// sqliteFilePath extracts the on-disk path from a SQLite DSN.
//
// It returns an empty string for an in-memory database, which has no file and
// therefore no directory to create.
func sqliteFilePath(dsn string) string {
	if isSQLiteMemoryDSN(dsn) {
		return ""
	}
	path := strings.TrimSpace(dsn)
	if idx := strings.Index(path, "?"); idx >= 0 {
		path = path[:idx]
	}
	// A URI authority form such as file:///abs/path keeps its leading slash after
	// the prefix is removed, so the path stays absolute.
	return strings.TrimPrefix(path, "file:")
}

// isSQLiteMemoryDSN reports whether a SQLite DSN names an in-memory database.
//
// Both spellings are recognized: the bare `:memory:` form and the URI form
// `file:name?mode=memory&cache=shared`. The distinction matters because an
// in-memory database is destroyed when its last connection closes, so it cannot
// be migrated on a connection that is about to be discarded.
func isSQLiteMemoryDSN(dsn string) bool {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return false
	}
	path := trimmed
	query := ""
	if idx := strings.Index(path, "?"); idx >= 0 {
		path, query = path[:idx], path[idx+1:]
	}
	if strings.TrimPrefix(path, "file:") == ":memory:" {
		return true
	}
	for _, param := range strings.Split(query, "&") {
		key, value, found := strings.Cut(param, "=")
		if found && strings.EqualFold(strings.TrimSpace(key), "mode") &&
			strings.EqualFold(strings.TrimSpace(value), "memory") {
			return true
		}
	}
	return false
}
