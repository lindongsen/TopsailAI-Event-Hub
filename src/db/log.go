package db

import "event_hub/src/utils"

// Info logs an informational message from the database layer.
func Info(msg string, fields map[string]any) {
	utils.Info(msg, fields)
}

// Warn logs a warning message from the database layer.
func Warn(msg string, fields map[string]any) {
	utils.Warn(msg, fields)
}
