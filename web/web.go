// Package web owns the embedded operator dashboard.
package web

import "embed"

// Assets contains the complete static dashboard. Keeping the files embedded
// lets the service expose the page without a runtime filesystem dependency.
//
//go:embed index.html assets/*
var Assets embed.FS
