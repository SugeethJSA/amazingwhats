package api

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestSanitizeRemoteName covers the boundary helper applied to every remote
// name (push name, contact name, group subject, channel title): bidi
// overrides/isolates and other format characters are dropped, control
// characters collapse to one space, invalid UTF-8 becomes utf8.RuneError,
// the result is trimmed and capped, and an ordinary name is untouched.
func TestSanitizeRemoteName(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain name unchanged", "Alice Smith", "Alice Smith"},
		{"accented name unchanged", "José Ñuñez", "José Ñuñez"},
		{"trimmed", "  pad  ", "pad"},

		// Bidi formatting: U+202E reverses everything after it, isolates
		// hide the phone number's direction from the surrounding text.
		{"rtl override dropped", "e\u202Evil", "evil"},
		{"rtl override in middle", "in\u202Evoice", "invoice"},
		{"bidi isolates dropped", "x\u2066y\u2067z\u2068w\u2069", "xyzw"},
		{"bidi embeddings and marks dropped", "\u202Aabc\u202C\u200Edef\u200F\u061Cghi", "abcdefghi"},
		{"bidi only becomes empty", "\u202E\u2066\u2069", ""},

		// Other format characters: invisible, so dropped.
		{"zero width characters dropped", "a\u200Bb\uFEFFc\u2060d\u00ADe", "abcde"},

		// ZWJ/ZWNJ are shaping characters, not formatting noise.
		{"zwj emoji sequence kept", "👨\u200D👩\u200D👧", "👨\u200D👩\u200D👧"},
		{"zwnj kept", "क्\u200Cष", "क्\u200Cष"},
		{"trailing zwj dropped", "Ada\u200D", "Ada"},
		{"trailing joiner after space", "Ada \u200D", "Ada"},
		{"trailing joiners and spaces", "Ada \u200D \u200D", "Ada"},

		// Controls: one space per run, then trimmed.
		{"nul and controls become one space", "a\x00\x01\x1Fb", "a b"},
		{"control run collapses", "a\n\tb", "a b"},
		{"crlf collapses", "a\r\nb", "a b"},
		{"controls only", "\x00\x01\x1F", ""},
		{"ansi escape loses esc", "\x1b[31mred\x1b[0m", "[31mred [0m"},
		{"line and paragraph separators", "a\u2028b\u2029c", "a b c"},

		// Invalid UTF-8: each run of bad bytes becomes one U+FFFD.
		{"invalid utf8 replaced", "Al\xffice\xc3", "Al\uFFFDice\uFFFD"},
		{"invalid utf8 run is one replacement", "a\xff\xfe\xfdb", "a\uFFFDb"},
		{"invalid utf8 then text", "\xff bad", "\uFFFD bad"},

		// Cap: by runes, never splitting one.
		{"overlong ascii capped", strings.Repeat("A", 300), strings.Repeat("A", remoteNameMax)},
		{"overlong multibyte capped by runes", strings.Repeat("é", 200), strings.Repeat("é", remoteNameMax)},
		{"cap leaves no trailing space", strings.Repeat("a", remoteNameMax-1) + " b", strings.Repeat("a", remoteNameMax-1)},
		{"joiner at cap boundary", strings.Repeat("a", remoteNameMax-1) + "\u200D" + "b", strings.Repeat("a", remoteNameMax-1)},
		{"space and joiner at cap boundary", strings.Repeat("a", remoteNameMax-2) + " \u200D" + "tail", strings.Repeat("a", remoteNameMax-2)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizeRemoteName(tt.in)
			if got != tt.want {
				t.Fatalf("sanitizeRemoteName(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("sanitizeRemoteName(%q) = %q is not valid UTF-8", tt.in, got)
			}
			// The documented guarantee: never a trailing space or joiner.
			for _, suffix := range []string{" ", "\u200c", "\u200d"} {
				if strings.HasSuffix(got, suffix) {
					t.Fatalf("sanitizeRemoteName(%q) = %q ends with %q", tt.in, got, suffix)
				}
			}
		})
	}
}
