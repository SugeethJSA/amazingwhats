package applog

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// openAndClose opens a session and closes it immediately, so the assertions
// below read a settled file rather than a still-open write handle.
func openAndClose(t *testing.T, path string) {
	t.Helper()
	f, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession(%q): %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close session file: %v", err)
	}
}

// parseSessionHeader verifies the single real header line and returns its
// parsed UTC timestamp. No value is fabricated: everything comes from the
// bytes actually written to the file.
func parseSessionHeader(t *testing.T, content string) time.Time {
	t.Helper()
	trimmedSuffix := strings.TrimSuffix(headerSuffix, "\n")
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly one header line, got %d: %q", len(lines), content)
	}
	line := lines[0]
	if !strings.HasPrefix(line, headerPrefix) || !strings.HasSuffix(line, trimmedSuffix) {
		t.Fatalf("header line has unexpected shape: %q", line)
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(line, headerPrefix), trimmedSuffix)
	if !strings.HasSuffix(stamp, "Z") {
		t.Fatalf("header timestamp is not UTC (no Z suffix): %q", stamp)
	}
	parsed, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatalf("header timestamp %q is not RFC3339: %v", stamp, err)
	}
	return parsed
}

func TestOpenSessionTruncatesExistingContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("stale line from an earlier run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	openAndClose(t, path)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "stale line") {
		t.Fatalf("old content survived OpenSession: %q", got)
	}
	parseSessionHeader(t, string(got))
}

func TestOpenSessionWritesParseableUTCHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	openAndClose(t, path)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	parseSessionHeader(t, string(got))
}

func TestOpenSessionCreatesParentDirectories(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "logs")
	path := filepath.Join(dir, "app.log")
	openAndClose(t, path)

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("parent directory not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("parent path is not a directory: %s", dir)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("log file not created: %v", err)
	}
}

func TestOpenSessionFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	f, err := OpenSession(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	perm := info.Mode().Perm()
	// Windows cannot represent POSIX permission bits: Go reports 0666 for a
	// writable file there. Check the meaningful part on every OS (owner rw, no
	// execute bits), and require the exact 0600 on POSIX.
	if perm&0o600 != 0o600 || perm&0o111 != 0 {
		t.Fatalf("log file mode = %v, want owner rw with no execute bits", perm)
	}
	if runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("log file mode = %v, want 0600", perm)
	}
}

func TestOpenSessionRejectsEmptyPath(t *testing.T) {
	for _, path := range []string{"", "   ", "\t\n"} {
		f, err := OpenSession(path)
		if f != nil {
			_ = f.Close()
		}
		if err == nil {
			t.Fatalf("OpenSession(%q) succeeded, want error", path)
		}
		if !strings.Contains(err.Error(), "empty log file path") {
			t.Fatalf("OpenSession(%q) error = %q, want plain empty-path error", path, err)
		}
	}
}

func TestOpenSessionRepeatedStartsFreshSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")

	f, err := OpenSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("stale line from session one\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	openAndClose(t, path) // second start must discard everything above

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "stale line") {
		t.Fatalf("previous session survived a new OpenSession: %q", got)
	}
	if n := strings.Count(string(got), headerPrefix); n != 1 {
		t.Fatalf("expected exactly one session header, got %d: %q", n, got)
	}
	parseSessionHeader(t, string(got))
}
