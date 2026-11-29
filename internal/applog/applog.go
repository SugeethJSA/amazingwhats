// Package applog owns the app's own log-file destination. It is deliberately
// small, dependency-free, and offline-testable: it opens a fresh file for one
// app session and stamps that file with one real session-start header.
package applog

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	headerPrefix = "=== amazingwhats session started "
	headerSuffix = " ===\n"
	dirPerm      = 0o700
	filePerm     = 0o600
)

// OpenSession creates (or truncates) path for a new app session and writes a
// single session-start header with a UTC RFC3339 timestamp. The returned file
// is left open with its offset just after the header, so the caller can use it
// for stdout/stderr/log output without losing the marker.
//
// The file is always fresh: O_TRUNC removes every line from an earlier run.
// An empty or whitespace-only path is rejected with a plain error. On any
// failure the file is closed (when it was opened) and the real error returned;
// no caller stream is touched.
func OpenSession(path string) (*os.File, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("applog: empty log file path")
	}
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return nil, fmt.Errorf("applog: create log directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, filePerm)
	if err != nil {
		return nil, fmt.Errorf("applog: open log file: %w", err)
	}

	header := headerPrefix + time.Now().UTC().Format(time.RFC3339) + headerSuffix
	n, err := io.WriteString(f, header)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("applog: write session header: %w", err)
	}
	if n != len(header) {
		_ = f.Close()
		return nil, fmt.Errorf("applog: write session header: short write (%d of %d bytes)", n, len(header))
	}
	return f, nil
}
