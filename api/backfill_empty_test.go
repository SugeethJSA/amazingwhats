package api

import (
	"errors"
	"strings"
	"testing"
)

// TestBackfillEmptyUnavailableIsHonest pins the UPSTREAM-BLOCKED outcome: an
// anchorless chat must never produce a request, stored rows, or a success flag.
// The pinned HyperMeow builder only understands "messages before a known
// message" (see the file:line evidence on BackfillEmptyUnavailable), so the
// only truthful result is the unavailable error.
func TestBackfillEmptyUnavailableIsHonest(t *testing.T) {
	const chat = "123@s.whatsapp.net"

	got, err := (&Api{}).BackfillEmptyChat(chat)
	if !errors.Is(err, BackfillEmptyUnavailable) {
		t.Fatalf("empty-chat backfill must report the upstream limitation, got %v", err)
	}
	if got.ChatJID != chat {
		t.Fatalf("validated JID changed unexpectedly: %q", got.ChatJID)
	}
	if got.Stored != 0 {
		t.Fatalf("no rows can be stored without a verified request, got Stored=%d", got.Stored)
	}
	if got.Available {
		t.Fatal("Available=true would claim a path the pinned client does not have")
	}
	if !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("error must say the operation is unavailable, got %q", err.Error())
	}

	// Invalid input is an input error, not the upstream limitation and never
	// a fabricated success.
	bad, badErr := (&Api{}).BackfillEmptyChat("a.b.c@s.whatsapp.net")
	if badErr == nil {
		t.Fatal("invalid JID must be rejected")
	}
	if errors.Is(badErr, BackfillEmptyUnavailable) {
		t.Fatalf("invalid JID must not be reported as an upstream limitation: %v", badErr)
	}
	if bad.Stored != 0 || bad.Available {
		t.Fatalf("invalid input still produced a result: %+v", bad)
	}

	// No receiver state (offline/no client) can turn this into a success.
	nilGot, nilErr := (*Api)(nil).BackfillEmptyChat(chat)
	if !errors.Is(nilErr, BackfillEmptyUnavailable) {
		t.Fatalf("nil receiver must stay unavailable, got %v", nilErr)
	}
	if nilGot.Stored != 0 || nilGot.Available {
		t.Fatalf("nil receiver produced a fabricated result: %+v", nilGot)
	}
}
