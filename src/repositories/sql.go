// Package repositories owns every SQL statement the service issues.
//
// Portability invariant: statements are written in the subset of SQL that
// PostgreSQL and SQLite both accept, so one statement serves both engines.
// Verified on both engines: `$n` positional placeholders, `TRUE`, `ON CONFLICT
// (id) DO NOTHING`, `LIMIT`/`OFFSET`, `count(*)`, `IN (...)`, and `EXISTS`
// subqueries behave identically.
//
// Two constructs are engine-specific and must never be written unconditionally:
//
//   - `x = ANY($1)` with a slice argument is PostgreSQL array binding. It is
//     replaced by an expanded `IN ($1,$2,...)` list, which both engines accept.
//   - `FOR UPDATE SKIP LOCKED` is PostgreSQL row locking with no SQLite
//     equivalent. SQLite relies on its single-writer transaction instead, so the
//     clause is appended only for PostgreSQL.
//
// A repository therefore takes a dialect only when it needs one of those branches.
package repositories

import (
	"strconv"
)

// placeholder renders one positional parameter reference.
//
// `$n` is used for both engines rather than `?` for SQLite: SQLite accepts
// numbered parameters, and one syntax keeps every statement readable and
// identical across engines.
func placeholder(position int) string {
	return "$" + strconv.Itoa(position)
}

// placeholders renders a comma-separated parameter list of the given length,
// starting at the given position. It expands a slice argument into an `IN (...)`
// list, which both engines accept.
func placeholders(start, count int) string {
	if count <= 0 {
		return ""
	}
	out := placeholder(start)
	for offset := 1; offset < count; offset++ {
		out += "," + placeholder(start+offset)
	}
	return out
}
