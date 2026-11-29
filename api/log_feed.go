package api

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/lugvitc/amazingwhats/internal/applog"
)

// D-HEALTHLOG-001: let the Health screen show the app's OWN existing debug log
// as infos/alerts. This file only READS the file the app already writes (see
// main.go / tools/app-run.ps1). It deliberately does not add a logger, a log
// call, a new dependency, or any network activity. All parsing is best-effort
// presentation of real bytes: a line that cannot be parsed is shown as plain
// text, never replaced by an invented message.

const (
	// appLogFileName and appLogFileEnvVar match tools/app-run.ps1 exactly:
	// $log = Join-Path $env:TEMP 'amazingwhats-app.log'
	// $env:AMAZINGWHATS_LOG_FILE = $log
	// The default path now comes from applog.DefaultPath() below; this name is
	// retained for the reader tests and as the documented file name.
	appLogFileName   = "amazingwhats-app.log"
	appLogFileEnvVar = "AMAZINGWHATS_LOG_FILE"

	// maxAppLogReadBytes bounds a single read so a runaway log can never make
	// one UI call allocate without limit. Only the tail of the file is read.
	maxAppLogReadBytes = 512 * 1024

	// Default/cap for the frontend's bounded limit control (100/200/500).
	defaultAppLogLineLimit = 200
	maxAppLogLineLimit     = 500
)

// AppLogLine is one real line from the app log, with a best-effort parse into
// time/level/message. Raw is always the exact original text (minus line
// terminators); the derived fields may be empty for plain lines.
type AppLogLine struct {
	Raw     string `json:"raw"`
	Time    string `json:"time"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

// appLogFilePath resolves the same destination main.go writes to: an explicit
// AMAZINGWHATS_LOG_FILE (set by app-run.ps1) wins; otherwise the default
// path from applog.DefaultPath(), the very same helper main.go uses for the
// opt-in "Enable app log file" setting. Writer and reader cannot drift.
func appLogFilePath() string {
	if path := strings.TrimSpace(os.Getenv(appLogFileEnvVar)); path != "" {
		return path
	}
	return applog.DefaultPath()
}

// GetAppLogLines returns the last `limit` lines of the app's own log file,
// newest first (oldest last). limit is clamped to [1, maxAppLogLineLimit];
// a non-positive value uses the default of 200.
//
// A missing or unreadable file returns an empty slice and the real error so
// the UI can show an honest hint. No lines are fabricated and no secrets are
// written anywhere: this is a read-only view of an existing file.
func (a *Api) GetAppLogLines(limit int) ([]AppLogLine, error) {
	return readAppLogLines(appLogFilePath(), limit)
}

// readAppLogLines tail-reads at most maxAppLogReadBytes from the end of path,
// drops an incomplete leading line caused by seeking into the middle of one,
// and parses each complete line. The selected tail window is returned in
// reverse file order (newest first): for an append-only log, file order is the
// true chronological order, so no timestamp parsing is needed to sort it.
// It is a pure file operation (no receiver state, no network) so it can be
// tested offline with a temp file.
func readAppLogLines(path string, limit int) ([]AppLogLine, error) {
	limit = clampAppLogLimit(limit)

	f, err := os.Open(path)
	if err != nil {
		return []AppLogLine{}, fmt.Errorf("open app log: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return []AppLogLine{}, fmt.Errorf("stat app log: %w", err)
	}
	if info.IsDir() {
		return []AppLogLine{}, fmt.Errorf("app log path is a directory: %s", path)
	}

	size := info.Size()
	start := int64(0)
	if size > maxAppLogReadBytes {
		start = size - maxAppLogReadBytes
	}

	// When the window starts mid-line, remember the preceding byte: if it was
	// a newline the first element is a complete line, otherwise it is a
	// partial line. The same "drop element 0" rule handles both cases.
	var preceding byte
	if start > 0 {
		if _, err := f.Seek(start-1, io.SeekStart); err != nil {
			return []AppLogLine{}, fmt.Errorf("seek app log: %w", err)
		}
		var b [1]byte
		if _, err := f.Read(b[:]); err != nil && err != io.EOF {
			return []AppLogLine{}, fmt.Errorf("read app log boundary: %w", err)
		}
		preceding = b[0]
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return []AppLogLine{}, fmt.Errorf("seek app log: %w", err)
		}
	}

	buf := make([]byte, size-start)
	n, readErr := io.ReadFull(f, buf)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return []AppLogLine{}, fmt.Errorf("read app log: %w", readErr)
	}

	text := string(buf[:n])
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if start > 0 {
		if preceding == '\n' {
			// The window starts exactly at a new line: prepend the separator so
			// element 0 is an empty string and is dropped with the partial case.
			text = "\n" + text
		}
	}

	lines := strings.Split(text, "\n")
	if start > 0 && len(lines) > 0 {
		lines = lines[1:] // drop the partial line (or the synthetic empty one)
	}
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // trailing newline is not an empty line
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}

	// Reverse the selected window so the newest line is first. File order is
	// the true chronological order for an append-only log; every selected line
	// is kept exactly once, including lines with no parseable timestamp.
	out := make([]AppLogLine, 0, len(lines))
	for i := len(lines) - 1; i >= 0; i-- {
		out = append(out, parseAppLogLine(lines[i]))
	}
	return out, nil
}

func clampAppLogLimit(limit int) int {
	if limit <= 0 {
		return defaultAppLogLineLimit
	}
	if limit > maxAppLogLineLimit {
		return maxAppLogLineLimit
	}
	return limit
}

// stdLogLineRE matches the standard library log package's default prefix,
// e.g. "2026/11/27 22:54:52 reconnect attempt failed".
var stdLogLineRE = regexp.MustCompile(`^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2})\s+(.*)$`)

// parseAppLogLine recognises the two formats the app actually emits plus a
// plain-line fallback. Unknown shapes keep their full text in Raw/Message.
func parseAppLogLine(line string) AppLogLine {
	out := AppLogLine{Raw: line}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return out
	}

	// slog.TextHandler / logfmt: time=... level=INFO msg="..." source=app
	if fields := parseLogfmtFields(trimmed); len(fields) > 0 {
		out.Time = fields["time"]
		out.Level = normalizeAppLogLevel(fields["level"])
		out.Message = fields["msg"]
		if out.Message == "" {
			out.Message = trimmed
		}
		return out
	}

	// Standard log package: 2026/11/27 22:54:52 message
	if m := stdLogLineRE.FindStringSubmatch(trimmed); m != nil {
		out.Time = m[1]
		out.Level, out.Message = splitLeadingAppLogLevel(strings.TrimSpace(m[2]))
		return out
	}

	// Plain line. A leading [LEVEL] or LEVEL: token is still a real part of
	// the line; recognise it as a level but keep the remaining text verbatim.
	out.Level, out.Message = splitLeadingAppLogLevel(trimmed)
	return out
}

// parseLogfmtFields parses key=value pairs with support for Go-quoted values
// (slog quotes strings containing spaces or quotes). It returns nil as soon
// as a token is not a valid key=value pair, so ordinary prose is never
// mistaken for structured log data.
func parseLogfmtFields(s string) map[string]string {
	fields := make(map[string]string)
	for len(s) > 0 {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			break
		}
		eq := strings.IndexByte(s, '=')
		if eq <= 0 || !validLogfmtKey(s[:eq]) {
			return nil
		}
		key := s[:eq]
		s = s[eq+1:]

		var value string
		if len(s) > 0 && s[0] == '"' {
			j := 1
			for j < len(s) {
				if s[j] == '\\' {
					j += 2
					continue
				}
				if s[j] == '"' {
					break
				}
				j++
			}
			if j >= len(s) {
				return nil // unterminated quote: not trustworthy logfmt
			}
			quoted := s[:j+1]
			if unquoted, err := strconv.Unquote(quoted); err == nil {
				value = unquoted
			} else {
				value = strings.Trim(quoted, `"`)
			}
			s = s[j+1:]
		} else {
			if end := strings.IndexAny(s, " \t"); end >= 0 {
				value, s = s[:end], s[end:]
			} else {
				value, s = s, ""
			}
		}
		fields[key] = value
	}
	if len(fields) == 0 {
		return nil
	}
	return fields
}

func validLogfmtKey(key string) bool {
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// splitLeadingAppLogLevel pulls a leading severity token out of a plain log
// line. The token is removed from the message only for display; Raw keeps it.
func splitLeadingAppLogLevel(text string) (level, rest string) {
	rest = text
	end := strings.IndexAny(text, " \t:")
	if end <= 0 {
		return "", rest
	}
	token := strings.Trim(text[:end], "[]")
	normalized := normalizeAppLogLevel(token)
	if normalized == "" {
		return "", rest
	}
	rest = strings.TrimSpace(text[end:])
	rest = strings.TrimPrefix(rest, ":")
	return normalized, strings.TrimSpace(rest)
}

func normalizeAppLogLevel(level string) string {
	switch strings.ToUpper(strings.Trim(level, "[]")) {
	case "ERROR", "ERR", "WARN", "WARNING", "INFO", "DEBUG", "FATAL", "PANIC", "CRITICAL", "TRACE":
		l := strings.ToUpper(strings.Trim(level, "[]"))
		if l == "WARNING" || l == "CRITICAL" {
			return "WARN"
		}
		if l == "ERR" {
			return "ERROR"
		}
		return l
	default:
		return ""
	}
}
