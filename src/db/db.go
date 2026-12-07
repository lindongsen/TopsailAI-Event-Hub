package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

// DB wraps the application database connection pool.
type DB struct {
	conn    *sql.DB
	dialect Dialect
}

// Open connects to the application database and verifies reachability.
//
// The pool is tuned per engine. PostgreSQL serves many concurrent connections, so
// a pool of 25 keeps intake parallel. SQLite has a single writer, so a larger pool
// would only convert a serialized write into SQLITE_BUSY errors; one connection
// makes every write wait its turn instead of failing.
func Open(ctx context.Context, dialect Dialect, dsn string) (*DB, error) {
	conn, err := sql.Open(dialect.DriverName(), dialect.NormalizeDSN(dsn))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	if dialect.IsSQLite() {
		// One connection serializes writers. Reads are served from the same
		// connection, which is acceptable because SQLite reads are in-process and
		// the service's read volume is bounded by its own API traffic.
		conn.SetMaxOpenConns(1)
		conn.SetMaxIdleConns(1)
		conn.SetConnMaxLifetime(0)
	} else {
		conn.SetMaxOpenConns(25)
		conn.SetMaxIdleConns(5)
		conn.SetConnMaxLifetime(time.Hour)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := conn.PingContext(pingCtx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return &DB{conn: conn, dialect: dialect}, nil
}

// Dialect reports the engine this connection speaks to.
func (d *DB) Dialect() Dialect {
	if d == nil {
		return DialectPostgres
	}
	return d.dialect
}

// Ping verifies the database is still reachable.
func (d *DB) Ping(ctx context.Context) error {
	if d == nil || d.conn == nil {
		return fmt.Errorf("database connection is nil")
	}
	return d.conn.PingContext(ctx)
}

// Close releases the connection pool.
func (d *DB) Close() error {
	if d == nil || d.conn == nil {
		return nil
	}
	return d.conn.Close()
}

// Conn exposes the underlying pool for repositories.
func (d *DB) Conn() *sql.DB {
	if d == nil {
		return nil
	}
	return d.conn
}
