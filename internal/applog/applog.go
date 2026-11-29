// Package applog owns the app's own log-file destination. It is deliberately
// small, free of external dependencies, and offline-testable: it opens a fresh
// file for one app session and stamps that file with one real session-start
// header, and resolves the startup destination without touching any store.
package applog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lugvitc/amazingwhats/internal/misc"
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

const (
	settingsFileName = "app_settings.json"
	autoLoggingKey   = "autoLogging"
)

// DefaultPath is the destination used when file logging is enabled by the
// setting rather than forced by the AMAZINGWHATS_LOG_FILE environment variable.
// api/log_feed.go resolves its reader path through this same helper, so the
// writer and the reader cannot drift apart.
func DefaultPath() string {
	return filepath.Join(os.TempDir(), "amazingwhats-app.log")
}

// AutoLoggingEnabled reports whether the user opted into a per-session log
// file in Settings > General > Startup and session ("Enable app log file").
//
// It reads the persisted app_settings.json directly and deliberately does NOT
// initialise the settings store: main() runs before LoadSettings is called
// (cmd/run.go and the API startup), so calling it here would double-initialise
// that store. The check fails closed: a missing or unreadable file, malformed
// JSON, a missing key, or a non-boolean / false value all return false. There
// is no network access and no logging side effect.
func AutoLoggingEnabled() bool {
	f, err := os.Open(filepath.Join(misc.ConfigDir, settingsFileName))
	if err != nil {
		return false
	}
	defer f.Close()

	var data map[string]any
	if err := json.NewDecoder(f).Decode(&data); err != nil {
		return false
	}
	value, ok := data[autoLoggingKey]
	return ok && value == true
}
