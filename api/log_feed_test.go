package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// All tests are offline and in-memory/temp-file only: no client, no store, no
// network, no logger is touched.

func writeTestAppLog(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), appLogFileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write test log: %v", err)
	}
	return path
}

func TestParseAppLogLine(t *testing.T) {
	cases := []struct {
		name, line, time, level, message string
	}{
		{
			name:    "slog text handler",
			line:    `time=2026-11-27T22:54:52.123Z level=INFO msg="Connected to server" source=app`,
			time:    "2026-11-27T22:54:52.123Z",
			level:   "INFO",
			message: "Connected to server",
		},
		{
			name:    "slog quoted time and escaped quotes in message",
			line:    `time="2026-11-27T22:54:52Z" level=ERROR msg="failed: \"bad\" thing" source=reconnect`,
			time:    "2026-11-27T22:54:52Z",
			level:   "ERROR",
			message: `failed: "bad" thing`,
		},
		{
			name:    "slog lowercase level normalised, equals inside message",
			line:    `time=2026-11-27T22:54:52Z level=warn msg="config a=b looks wrong"`,
			time:    "2026-11-27T22:54:52Z",
			level:   "WARN",
			message: "config a=b looks wrong",
		},
		{
			name:    "standard log package prefix",
			line:    "2026/11/27 22:54:52 reconnect attempt 3 failed",
			time:    "2026/11/27 22:54:52",
			level:   "",
			message: "reconnect attempt 3 failed",
		},
		{
			name:    "standard log prefix with bracket level",
			line:    "2026/11/27 22:54:52 [WARN] cache miss",
			time:    "2026/11/27 22:54:52",
			level:   "WARN",
			message: "cache miss",
		},
		{
			name:    "plain line",
			line:    "just a plain line",
			time:    "",
			level:   "",
			message: "just a plain line",
		},
		{
			name:    "plain line with leading level",
			line:    "ERROR: all attempts exhausted",
			time:    "",
			level:   "ERROR",
			message: "all attempts exhausted",
		},
		{
			name:    "prose containing equals stays plain",
			line:    "User foo=bar logged in",
			time:    "",
			level:   "",
			message: "User foo=bar logged in",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseAppLogLine(tc.line)
			if got.Raw != tc.line {
				t.Errorf("Raw = %q, want exact original %q", got.Raw, tc.line)
			}
			if got.Time != tc.time {
				t.Errorf("Time = %q, want %q", got.Time, tc.time)
			}
			if got.Level != tc.level {
				t.Errorf("Level = %q, want %q", got.Level, tc.level)
			}
			if got.Message != tc.message {
				t.Errorf("Message = %q, want %q", got.Message, tc.message)
			}
		})
	}
}

func TestReadAppLogLinesTailAndOrder(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&b, "line-%03d\n", i)
	}
	path := writeTestAppLog(t, b.String())

	lines, err := readAppLogLines(path, 10)
	if err != nil {
		t.Fatalf("readAppLogLines: %v", err)
	}
	if len(lines) != 10 {
		t.Fatalf("got %d lines, want 10", len(lines))
	}
	for i := range 10 {
		expected := fmt.Sprintf("line-%03d", 249-i)
		if lines[i].Raw != expected || lines[i].Message != expected {
			t.Errorf("line %d = (%q, %q), want %q", i, lines[i].Raw, lines[i].Message, expected)
		}
	}
}

// Ordering must be strict newest-first even when some lines carry no parseable
// timestamp: file order is the only trustworthy chronology for an append-only
// log. This also proves no selected line is lost or duplicated by the reversal.
func TestReadAppLogLinesNewestFirstWithMixedParseableLines(t *testing.T) {
	fileLines := []string{
		`2026/11/27 22:54:52 first parsed`,
		`a plain line with no time`,
		`time=2026-11-27T22:54:53Z level=INFO msg="third parsed"`,
		`[WARN] fourth line without a timestamp`,
		`2026/11/27 22:54:55 fifth parsed`,
	}
	var b strings.Builder
	for _, line := range fileLines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	path := writeTestAppLog(t, b.String())

	lines, err := readAppLogLines(path, len(fileLines))
	if err != nil {
		t.Fatalf("readAppLogLines: %v", err)
	}
	if len(lines) != len(fileLines) {
		t.Fatalf("got %d lines, want %d: %#v", len(lines), len(fileLines), lines)
	}

	seen := make(map[string]int, len(fileLines))
	for i, line := range lines {
		want := fileLines[len(fileLines)-1-i]
		if line.Raw != want {
			t.Errorf("line %d Raw = %q, want newest-first %q", i, line.Raw, want)
		}
		seen[line.Raw]++
	}
	for _, want := range fileLines {
		if seen[want] != 1 {
			t.Errorf("line %q appeared %d times, want exactly once", want, seen[want])
		}
	}
}

// A file larger than the byte cap must never be read from the beginning: the
// unique marker on the first (very long) line is outside the window, and the
// partial line at the window boundary must be dropped, never shown truncated.
func TestReadAppLogLinesBoundedRead(t *testing.T) {
	var b strings.Builder
	b.WriteString(strings.Repeat("A", maxAppLogReadBytes+64*1024))
	b.WriteByte('\n')
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&b, "tail-%03d\n", i)
	}
	path := writeTestAppLog(t, b.String())

	lines, err := readAppLogLines(path, 200)
	if err != nil {
		t.Fatalf("readAppLogLines: %v", err)
	}
	if len(lines) != 200 {
		t.Fatalf("got %d lines, want 200", len(lines))
	}
	if lines[0].Raw != "tail-199" || lines[len(lines)-1].Raw != "tail-000" {
		t.Fatalf("unexpected tail window: first=%q last=%q", lines[0].Raw, lines[len(lines)-1].Raw)
	}
	for i, line := range lines {
		if strings.Contains(line.Raw, "AAAA") {
			t.Fatalf("line %d came from outside the bounded window: %q", i, line.Raw)
		}
	}
}

func TestReadAppLogLinesMissingAndEmpty(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.log")
	lines, err := readAppLogLines(missing, 10)
	if err == nil {
		t.Fatal("missing file: want an honest error, got nil")
	}
	if lines == nil || len(lines) != 0 {
		t.Fatalf("missing file: want empty non-nil slice, got %#v", lines)
	}

	empty := writeTestAppLog(t, "")
	lines, err = readAppLogLines(empty, 10)
	if err != nil {
		t.Fatalf("empty file: %v", err)
	}
	if len(lines) != 0 {
		t.Fatalf("empty file: got %d lines, want 0", len(lines))
	}
}

func TestReadAppLogLinesCRLFAndNoTrailingNewline(t *testing.T) {
	path := writeTestAppLog(t, "first\r\nsecond\r\nthird")
	lines, err := readAppLogLines(path, 10)
	if err != nil {
		t.Fatalf("readAppLogLines: %v", err)
	}
	want := []string{"third", "second", "first"}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d: %#v", len(lines), len(want), lines)
	}
	for i, raw := range want {
		if lines[i].Raw != raw {
			t.Errorf("line %d = %q, want %q", i, lines[i].Raw, raw)
		}
	}
}

func TestReadAppLogLinesClampsLimit(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 520; i++ {
		fmt.Fprintf(&b, "n-%03d\n", i)
	}
	path := writeTestAppLog(t, b.String())

	for _, tc := range []struct {
		limit, want int
	}{
		{0, defaultAppLogLineLimit},
		{-5, defaultAppLogLineLimit},
		{999, maxAppLogLineLimit},
		{25, 25},
	} {
		lines, err := readAppLogLines(path, tc.limit)
		if err != nil {
			t.Fatalf("limit %d: %v", tc.limit, err)
		}
		if len(lines) != tc.want {
			t.Errorf("limit %d: got %d lines, want %d", tc.limit, len(lines), tc.want)
		}
	}
}

func TestGetAppLogLinesUsesConfiguredPath(t *testing.T) {
	path := writeTestAppLog(t, "time=2026-11-27T22:54:52Z level=INFO msg=\"from env path\"\n")
	t.Setenv(appLogFileEnvVar, path)

	if got := appLogFilePath(); got != path {
		t.Fatalf("appLogFilePath = %q, want %q", got, path)
	}
	lines, err := (&Api{}).GetAppLogLines(5)
	if err != nil {
		t.Fatalf("GetAppLogLines: %v", err)
	}
	if len(lines) != 1 || lines[0].Message != "from env path" || lines[0].Level != "INFO" {
		t.Fatalf("GetAppLogLines = %#v, want the real line from the configured path", lines)
	}
}
