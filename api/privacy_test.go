package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/polymorfa/hypermeow/types"
)

// TestRedactJID verifies the documented shape of the log-safe JID token:
// the first eight hex characters of SHA-256(full JID), optionally followed by
// "@" and the server/domain. Crucially, neither the phone number / LID user
// part nor the full JID may appear in the result.
func TestRedactJID(t *testing.T) {
	tests := []struct {
		name string
		jid  string
	}{
		{"empty", ""},
		{"phone JID", "1234567890@s.whatsapp.net"},
		{"phone JID with device", "1234567890:12@s.whatsapp.net"},
		{"LID JID", "9876543210@lid"},
		{"group JID", "120363000000000001@g.us"},
		{"newsletter JID", "1234567890@newsletter"},
		{"no server", "bareuser"},
		{"empty user with server", "@s.whatsapp.net"},
		{"multiple at signs uses last", "user@inner@outer.example"},
		{"single character", "a"},
		{"abc golden", "abc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := redactJID(tt.jid)
			if tt.jid == "" {
				if got != "<empty>" {
					t.Fatalf("redactJID(%q) = %q, want %q", tt.jid, got, "<empty>")
				}
				return
			}

			// Independently derive the expected token from the documented
			// contract (truncated SHA-256 plus the non-personal server part).
			sum := sha256.Sum256([]byte(tt.jid))
			want := hex.EncodeToString(sum[:])[:8]
			server := ""
			if i := strings.LastIndexByte(tt.jid, '@'); i >= 0 {
				server = tt.jid[i+1:]
			}
			if server != "" {
				want += "@" + server
			}
			if got != want {
				t.Fatalf("redactJID(%q) = %q, want %q", tt.jid, got, want)
			}

			digestPart := got
			if i := strings.IndexByte(got, '@'); i >= 0 {
				digestPart = got[:i]
			}
			if len(digestPart) != 8 {
				t.Fatalf("digest part %q has length %d, want 8", digestPart, len(digestPart))
			}
			if _, err := hex.DecodeString(digestPart); err != nil {
				t.Fatalf("digest part %q is not hex: %v", digestPart, err)
			}

			userPart := tt.jid
			if i := strings.LastIndexByte(userPart, '@'); i >= 0 {
				userPart = userPart[:i]
			}
			// Skip the substring leak checks for very short user parts: an
			// eight-character hex digest can coincidentally contain a one- or
			// two-character fragment, which is not a leak. An empty user part
			// is just the server, which is intentionally preserved verbatim.
			if len(userPart) < 3 {
				return
			}
			if strings.Contains(got, tt.jid) {
				t.Fatalf("redactJID(%q) leaked the full JID: %q", tt.jid, got)
			}
			if strings.Contains(got, userPart) {
				t.Fatalf("redactJID(%q) leaked user part %q: %q", tt.jid, userPart, got)
			}
		})
	}
}

func TestRedactJIDKnownSHA256Prefix(t *testing.T) {
	t.Parallel()

	// SHA-256("abc") = ba7816bf8f01cfea414140de5dae2223...
	// SHA-256("a")   = ca978112ca1bbdcafac231b39a23dc4d...
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"abc", "abc", "ba7816bf"},
		{"a", "a", "ca978112"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := redactJID(tt.in); got != tt.want {
				t.Fatalf("redactJID(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestRedactJIDIsDeterministicAndDistinct(t *testing.T) {
	t.Parallel()

	const a = "1234567890@s.whatsapp.net"
	const b = "1234567891@s.whatsapp.net"

	first := redactJID(a)
	if again := redactJID(a); again != first {
		t.Fatalf("redactJID is not deterministic: %q then %q", first, again)
	}
	if other := redactJID(b); other == first {
		t.Fatalf("distinct JIDs collapsed to the same token %q", first)
	}
	if !strings.HasSuffix(first, "@s.whatsapp.net") || !strings.HasSuffix(redactJID(b), "@s.whatsapp.net") {
		t.Fatal("server suffix was not preserved for phone-number JIDs")
	}
}

// TestDefensePrivacyConstants is an offline guard against upstream drift. The
// frontend sends the literal strings below, so a dependency change that
// renames them must fail a test rather than silently break the binding.
func TestDefensePrivacyConstants(t *testing.T) {
	t.Parallel()

	if got := string(types.PrivacySettingTypeDefense); got != "defense" {
		t.Fatalf("PrivacySettingTypeDefense = %q, want %q", got, "defense")
	}
	if got := string(types.PrivacySettingOnStandard); got != "on_standard" {
		t.Fatalf("PrivacySettingOnStandard = %q, want %q", got, "on_standard")
	}
	if got := string(types.PrivacySettingOff); got != "off" {
		t.Fatalf("PrivacySettingOff = %q, want %q", got, "off")
	}
}

// fakePrivacyFetcher is a privacyFetcher with a fixed reply that records the
// ignoreCache flag of each call.
type fakePrivacyFetcher struct {
	settings *types.PrivacySettings
	err      error
	ignore   []bool
}

func (f *fakePrivacyFetcher) TryFetchPrivacySettings(_ context.Context, ignoreCache bool) (*types.PrivacySettings, error) {
	f.ignore = append(f.ignore, ignoreCache)
	return f.settings, f.err
}

// TestPrivacySettingsCopy: the value is copied at once (a later in-place
// rewrite by HyperMeow's notification handler cannot change it), the
// ignoreCache flag is passed through, and failures are reported instead of a
// zero value dressed up as success.
func TestPrivacySettingsCopy(t *testing.T) {
	t.Parallel()

	t.Run("copies at once", func(t *testing.T) {
		t.Parallel()
		src := &types.PrivacySettings{ReadReceipts: types.PrivacySettingAll}
		f := &fakePrivacyFetcher{settings: src}
		got, err := privacySettingsCopy(f, context.Background(), true)
		if err != nil || got.ReadReceipts != types.PrivacySettingAll {
			t.Fatalf("copy = %+v, %v", got, err)
		}
		src.ReadReceipts = types.PrivacySettingNone // rewritten in place afterwards
		if got.ReadReceipts != types.PrivacySettingAll {
			t.Fatal("the returned value shares memory with the client's struct")
		}
		if len(f.ignore) != 1 || !f.ignore[0] {
			t.Fatalf("ignoreCache calls = %v, want [true]", f.ignore)
		}
	})

	t.Run("cache read passes false", func(t *testing.T) {
		t.Parallel()
		f := &fakePrivacyFetcher{settings: &types.PrivacySettings{}}
		if _, err := privacySettingsCopy(f, context.Background(), false); err != nil {
			t.Fatal(err)
		}
		if len(f.ignore) != 1 || f.ignore[0] {
			t.Fatalf("ignoreCache calls = %v, want [false]", f.ignore)
		}
	})

	t.Run("fetch error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("iq timeout")
		if _, err := privacySettingsCopy(&fakePrivacyFetcher{err: boom}, context.Background(), true); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("nil reply", func(t *testing.T) {
		t.Parallel()
		if _, err := privacySettingsCopy(&fakePrivacyFetcher{}, context.Background(), true); err == nil {
			t.Fatal("nil reply accepted")
		}
	})

	t.Run("nil fetcher", func(t *testing.T) {
		t.Parallel()
		if _, err := privacySettingsCopy(nil, context.Background(), true); err == nil {
			t.Fatal("nil fetcher accepted")
		}
	})
}

// TestReadReceiptDecision: a read receipt is sent only for a successfully
// read "all"; "none", malformed values and an unavailable setting fail
// closed.
func TestReadReceiptDecision(t *testing.T) {
	t.Parallel()

	boom := errors.New("privacy fetch failed")
	for _, tt := range []struct {
		name string
		v    types.PrivacySetting
		err  error
		want bool
	}{
		{"all", types.PrivacySettingAll, nil, true},
		{"none", types.PrivacySettingNone, nil, false},
		{"empty", "", nil, false},
		{"malformed", types.PrivacySetting("yes"), nil, false},
		{"other category value", types.PrivacySettingContacts, nil, false},
		{"all but fetch failed", types.PrivacySettingAll, boom, false},
		{"none and fetch failed", types.PrivacySettingNone, boom, false},
		{"unknown and fetch failed", "", boom, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := readReceiptDecision(tt.v, tt.err); got != tt.want {
				t.Fatalf("readReceiptDecision(%q, %v) = %v, want %v", tt.v, tt.err, got, tt.want)
			}
		})
	}
}

// TestPrivacySettingsResponseDefenseJSON is an offline binding guard: the
// Defense field must reach the frontend under the "defense" JSON key with the
// real HyperMeow value. It needs neither a logged-in client nor a network.
func TestPrivacySettingsResponseDefenseJSON(t *testing.T) {
	t.Parallel()

	const want = string(types.PrivacySettingOnStandard)
	data, err := json.Marshal(PrivacySettingsResponse{Defense: want})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	raw, ok := decoded["defense"]
	if !ok {
		t.Fatalf("PrivacySettingsResponse JSON has no \"defense\" key: %s", data)
	}
	var got string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("defense value is not a JSON string: %v", err)
	}
	if got != want {
		t.Fatalf("defense = %q, want %q", got, want)
	}
}
