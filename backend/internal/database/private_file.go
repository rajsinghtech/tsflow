package database

import (
	"os"
	"strings"
)

// createPrivateFile creates a missing database file readable only by its
// owner. SQLite gives the -wal and -shm files the same mode. Existing files
// keep theirs, and any failure is left for SQLite to report.
func createPrivateFile(path string) {
	if path == "" || path == ":memory:" || strings.HasPrefix(path, "file:") {
		return
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		f.Close()
	}
}
