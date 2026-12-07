package db

import "time"

// nowMillis returns the current UTC time in milliseconds.
// Every timestamp column in this service is a BIGINT millisecond value, so the
// schema stays portable and never depends on a database-specific date type.
func nowMillis() int64 {
	return time.Now().UTC().UnixMilli()
}
