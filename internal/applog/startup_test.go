package applog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lugvitc/amazingwhats/internal/misc"
)

// ConfigDir is a process-wide variable, so these tests must NOT run in
// parallel. Each test points it at a throwaway directory and restores it.
func useTempConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	original := misc.ConfigDir
	misc.ConfigDir = dir
	t.Cleanup(func() { misc.ConfigDir = original })
	return dir
}

func writeSettings(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, settingsFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write app settings: %v", err)
	}
}

func TestAutoLoggingEnabled(t *testing.T) {
	cases := []struct {
		name    string
		content string
		write   bool // false means "no settings file at all"
		want    bool
	}{
		{"literal true", `{"autoLogging":true}`, true, true},
		{"literal false", `{"autoLogging":false}`, true, false},
		{"missing key", `{"runInBackground":true}`, true, false},
		{"malformed JSON", `{"autoLogging":`, true, false},
		{"string is not a bool", `{"autoLogging":"true"}`, true, false},
		{"number is not a bool", `{"autoLogging":1}`, true, false},
		{"null is not a bool", `{"autoLogging":null}`, true, false},
		{"empty file", "", true, false},
		{"missing file", "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := useTempConfigDir(t)
			// The env var must not influence the persisted-setting read; that
			// independence is what lets main.go give the env var precedence.
			t.Setenv("AMAZINGWHATS_LOG_FILE", filepath.Join(t.TempDir(), "env-forced.log"))
			if tc.write {
				writeSettings(t, dir, tc.content)
			}

			if got := AutoLoggingEnabled(); got != tc.want {
				t.Fatalf("AutoLoggingEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDefaultPathShape(t *testing.T) {
	got := DefaultPath()
	want := filepath.Join(os.TempDir(), "amazingwhats-app.log")
	if got != want {
		t.Fatalf("DefaultPath() = %q, want %q", got, want)
	}
	if filepath.Base(got) != "amazingwhats-app.log" {
		t.Fatalf("DefaultPath() base = %q, want amazingwhats-app.log", filepath.Base(got))
	}
	if strings.TrimSpace(got) == "" {
		t.Fatal("DefaultPath() is empty")
	}
}

// startupPath mirrors main.go's startup decision exactly so the precedence is
// verifiable offline without importing package main: an explicit env var is
// force-on, otherwise the setting selects the default path, otherwise off.
func startupPath() string {
	path := os.Getenv("AMAZINGWHATS_LOG_FILE")
	if strings.TrimSpace(path) == "" {
		if AutoLoggingEnabled() {
			path = DefaultPath()
		} else {
			path = ""
		}
	}
	return path
}

func TestStartupPathPrecedence(t *testing.T) {
	cases := []struct {
		name    string
		content string
		env     string
		want    string
	}{
		{"setting on, no env", `{"autoLogging":true}`, "", "DEFAULT"},
		{"env overrides setting on", `{"autoLogging":true}`, "FORCED", "FORCED"},
		{"setting off, no env", `{"autoLogging":false}`, "", ""},
		{"env forces on with setting off", `{"autoLogging":false}`, "FORCED", "FORCED"},
		{"malformed setting fails closed", `{"autoLogging":`, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := useTempConfigDir(t)
			writeSettings(t, dir, tc.content)

			forced := filepath.Join(t.TempDir(), "forced.log")
			env := ""
			if tc.env == "FORCED" {
				env = forced
			}
			t.Setenv("AMAZINGWHATS_LOG_FILE", env)

			want := tc.want
			switch want {
			case "DEFAULT":
				want = DefaultPath()
			case "FORCED":
				want = forced
			}
			if got := startupPath(); got != want {
				t.Fatalf("startupPath() = %q, want %q", got, want)
			}
		})
	}
}
