package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/polymorfa/hypermeow/proto/waCommon"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/proto/waWeb"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

const reactionTestChat = "120363000000000001@g.us"

// storedReaction is the emoji stored for sender's reaction to messageID, or ""
// when none is stored.
func storedReaction(t *testing.T, ms *MessageStore, messageID, sender string) string {
	t.Helper()
	var emoji string
	err := ms.db.QueryRow(`SELECT emoji FROM reactions WHERE message_id = ? AND sender_id = ?`, messageID, sender).Scan(&emoji)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return emoji
}

func mustAddReactionAt(t *testing.T, ms *MessageStore, messageID, sender, emoji string, at int64) {
	t.Helper()
	if err := ms.AddReactionToMessageAt(messageID, emoji, sender, at); err != nil {
		t.Fatal(err)
	}
}

func mustAddOwnReactionAt(t *testing.T, ms *MessageStore, messageID, sender, emoji string, at int64) {
	t.Helper()
	if err := ms.AddOwnReactionToMessage(messageID, emoji, sender, at); err != nil {
		t.Fatal(err)
	}
}

// historyReactionEvent is the history-sync shape of one reaction listed on a
// message (WebMessageInfo.Reactions, which ParseWebMessage ignores).
func historyReactionEvent(target, sender, emoji string, at int64) *events.Message {
	r := &waWeb.Reaction{
		Key:  &waCommon.MessageKey{ID: proto.String(target), Participant: proto.String(sender)},
		Text: proto.String(emoji),
	}
	if at != 0 {
		r.SenderTimestampMS = proto.Int64(at)
	}
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: types.JID{User: "120363000000000001", Server: types.GroupServer}},
			ID:            target,
		},
		SourceWebMsg: &waWeb.WebMessageInfo{Reactions: []*waWeb.Reaction{r}},
	}
}

// TestHistoryReactionNeverOverwritesNewer pins 0bf5e89's history merge rule:
// per reactor the newest reaction wins, whether the stored one came from a
// live event, from our own send, or from an earlier sync.
func TestHistoryReactionNeverOverwritesNewer(t *testing.T) {
	const (
		msgID  = "m1"
		sender = "alice@s.whatsapp.net"
	)
	tests := []struct {
		name  string
		prior func(*testing.T, *MessageStore)
		at    int64
		emoji string
		want  string
	}{
		{
			name:  "older history does not overwrite a newer live reaction",
			prior: func(t *testing.T, ms *MessageStore) { mustAddReactionAt(t, ms, msgID, sender, "👍", 2000) },
			at:    1000, emoji: "😂", want: "👍",
		},
		{
			name:  "unknown time does not overwrite a recorded reaction",
			prior: func(t *testing.T, ms *MessageStore) { mustAddReactionAt(t, ms, msgID, sender, "👍", 2000) },
			at:    0, emoji: "😂", want: "👍",
		},
		{
			name: "older history does not overwrite our own reaction",
			prior: func(t *testing.T, ms *MessageStore) {
				mustAddOwnReactionAt(t, ms, msgID, sender, "❤️", 5000)
			},
			at: 4000, emoji: "😂", want: "❤️",
		},
		{
			name:  "newer history does overwrite",
			prior: func(t *testing.T, ms *MessageStore) { mustAddReactionAt(t, ms, msgID, sender, "👍", 2000) },
			at:    3000, emoji: "🔥", want: "🔥",
		},
		{
			name:  "same time does not overwrite",
			prior: func(t *testing.T, ms *MessageStore) { mustAddReactionAt(t, ms, msgID, sender, "👍", 2000) },
			at:    2000, emoji: "😂", want: "👍",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ms := newTestMessageStore(t)
			insertTestMessage(t, ms, msgID, reactionTestChat, 100, "")
			tt.prior(t, ms)
			ms.mergeHistoryReactions(context.Background(), nil, historyReactionEvent(msgID, sender, tt.emoji, tt.at))
			if got := storedReaction(t, ms, msgID, sender); got != tt.want {
				t.Fatalf("stored reaction = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestHistoryReactionToUnstoredMessageSkipped: a listed reaction for a message
// that is not stored is skipped, and skipping it must not burn its time.
func TestHistoryReactionToUnstoredMessageSkipped(t *testing.T) {
	const (
		msgID  = "missing"
		sender = "alice@s.whatsapp.net"
	)
	ms := newTestMessageStore(t)
	ms.mergeHistoryReactions(context.Background(), nil, historyReactionEvent(msgID, sender, "👎", 1000))

	var count int
	if err := ms.db.QueryRow(`SELECT COUNT(*) FROM reactions WHERE message_id = ?`, msgID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("reaction rows for an unstored message = %d, want 0", count)
	}
	if ms.coversReactionTime(reactionTimeKey(msgID, sender), 1000) {
		t.Fatal("time recorded for a message that is not stored")
	}

	// Once the message exists the same listing applies.
	insertTestMessage(t, ms, msgID, reactionTestChat, 100, "")
	ms.mergeHistoryReactions(context.Background(), nil, historyReactionEvent(msgID, sender, "👎", 1000))
	if got := storedReaction(t, ms, msgID, sender); got != "👎" {
		t.Fatalf("stored reaction = %q, want %q", got, "👎")
	}
}

// TestAddReactionToMessageAtOrdersReactions covers the guard itself: an older
// reaction is dropped, an equal one is a duplicate and applied, and a removal
// blocks older re-adds.
func TestAddReactionToMessageAtOrdersReactions(t *testing.T) {
	const (
		msgID  = "m1"
		sender = "alice@s.whatsapp.net"
	)
	ms := newTestMessageStore(t)
	insertTestMessage(t, ms, msgID, reactionTestChat, 100, "")

	mustAddReactionAt(t, ms, msgID, sender, "👍", 2000)
	mustAddReactionAt(t, ms, msgID, sender, "😂", 1000) // older: ignored
	if got := storedReaction(t, ms, msgID, sender); got != "👍" {
		t.Fatalf("older reaction applied: %q", got)
	}
	mustAddReactionAt(t, ms, msgID, sender, "🔥", 2000) // equal: duplicate applied
	if got := storedReaction(t, ms, msgID, sender); got != "🔥" {
		t.Fatalf("equal-time reaction dropped: %q", got)
	}
	mustAddReactionAt(t, ms, msgID, sender, "", 3000) // removal
	if got := storedReaction(t, ms, msgID, sender); got != "" {
		t.Fatalf("removal not applied: %q", got)
	}
	mustAddReactionAt(t, ms, msgID, sender, "😢", 2500) // older than removal: ignored
	if got := storedReaction(t, ms, msgID, sender); got != "" {
		t.Fatalf("reaction older than the removal applied: %q", got)
	}
}

// TestReactionTimesBounded: the remembered times stay bounded and eviction
// never touches the reactions table.
func TestReactionTimesBounded(t *testing.T) {
	const (
		msgID  = "m1"
		sender = "alice@s.whatsapp.net"
	)
	ms := newTestMessageStore(t)
	insertTestMessage(t, ms, msgID, reactionTestChat, 100, "")
	mustAddReactionAt(t, ms, msgID, sender, "👍", 2000)

	ms.reactionTimesMu.Lock()
	for i := 0; i < maxReactionTimes+50; i++ {
		ms.setReactionTimeLocked(fmt.Sprintf("k-%d", i), int64(i+1))
	}
	n := len(ms.reactionTimes)
	ms.reactionTimesMu.Unlock()
	if n > maxReactionTimes {
		t.Fatalf("remembered times = %d, want at most %d", n, maxReactionTimes)
	}
	if got := storedReaction(t, ms, msgID, sender); got != "👍" {
		t.Fatalf("stored reaction corrupted by eviction: %q", got)
	}
}

// TestFailedReactionWriteDoesNotBurnTime: a write that fails (here: the
// message row does not exist, so the reactions foreign key rejects it) leaves
// the guard untouched, so a retry with the same or an older time still applies.
func TestFailedReactionWriteDoesNotBurnTime(t *testing.T) {
	const (
		msgID  = "not-yet-stored"
		sender = "alice@s.whatsapp.net"
	)
	ms := newTestMessageStore(t)
	if err := ms.AddReactionToMessageAt(msgID, "👍", sender, 2000); err == nil {
		t.Fatal("expected an error writing a reaction for a message that is not stored")
	}
	if ms.coversReactionTime(reactionTimeKey(msgID, sender), 2000) {
		t.Fatal("failed write burned the reaction time")
	}

	insertTestMessage(t, ms, msgID, reactionTestChat, 100, "")
	mustAddReactionAt(t, ms, msgID, sender, "👍", 1500) // older than the failed attempt: still admitted
	if got := storedReaction(t, ms, msgID, sender); got != "👍" {
		t.Fatalf("stored reaction = %q, want %q", got, "👍")
	}
}

// TestConcurrentReactionWritersKeepNewest: racing writers are serialized, so the
// highest time always ends stored no matter which goroutine started first.
func TestConcurrentReactionWritersKeepNewest(t *testing.T) {
	const (
		msgID   = "m1"
		sender  = "alice@s.whatsapp.net"
		writers = 16
	)
	ms := newTestMessageStore(t)
	insertTestMessage(t, ms, msgID, reactionTestChat, 100, "")

	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 1; i <= writers; i++ {
		wg.Add(1)
		go func(at int64) {
			defer wg.Done()
			errs <- ms.AddReactionToMessageAt(msgID, fmt.Sprintf("e%d", at), sender, at)
		}(int64(i))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got, want := storedReaction(t, ms, msgID, sender), fmt.Sprintf("e%d", writers); got != want {
		t.Fatalf("stored reaction = %q, want the newest %q", got, want)
	}
}

// TestProcessMessageEventCarriesReactionTime: a reaction event takes its own
// SenderTimestampMS (falling back to the carrying message's time) for both the
// stored reaction and Info.Timestamp, which the api layer turns into the
// reaction event's time.
func TestProcessMessageEventCarriesReactionTime(t *testing.T) {
	const (
		msgID  = "m1"
		sender = "456@s.whatsapp.net"
	)
	chat := types.JID{User: "120363000000000001", Server: types.GroupServer}
	ms := newTestMessageStore(t)
	insertTestMessage(t, ms, msgID, reactionTestChat, 100, "")
	ms.chatListMap.Set(chat.User, ChatMessage{}) // no chat-list migration on a nil LID store

	event := func(at int64) *events.Message {
		r := &waE2E.ReactionMessage{
			Key:  &waCommon.MessageKey{ID: proto.String(msgID)},
			Text: proto.String("👍"),
		}
		if at != 0 {
			r.SenderTimestampMS = proto.Int64(at)
		}
		return &events.Message{
			Info: types.MessageInfo{
				MessageSource: types.MessageSource{Chat: chat, Sender: types.JID{User: "456", Server: types.DefaultUserServer}},
				ID:            "reaction-1",
				Timestamp:     time.UnixMilli(9000),
			},
			Message: &waE2E.Message{ReactionMessage: r},
		}
	}

	first := event(5000)
	if got := ms.ProcessMessageEvent(context.Background(), nil, first, ""); got != msgID {
		t.Fatalf("processed = %q, want %q", got, msgID)
	}
	if !first.Info.Timestamp.Equal(time.UnixMilli(5000)) {
		t.Fatalf("event time = %v, want the reaction's 5000ms", first.Info.Timestamp)
	}
	if got := storedReaction(t, ms, msgID, sender); got != "👍" {
		t.Fatalf("stored reaction = %q", got)
	}

	// Without SenderTimestampMS the carrying message's time is used.
	second := event(0)
	ms.ProcessMessageEvent(context.Background(), nil, second, "")
	if !second.Info.Timestamp.Equal(time.UnixMilli(9000)) {
		t.Fatalf("event time = %v, want the message's 9000ms", second.Info.Timestamp)
	}
}
