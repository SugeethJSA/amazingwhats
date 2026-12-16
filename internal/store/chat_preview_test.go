package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

// historySyncMessage builds the minimal event ProcessMessageEvent needs for a
// plain text message, as delivered by a history-sync chunk.
func historySyncMessage(chat types.JID, id string, timestamp int64, text string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   chat,
				Sender: types.JID{User: "456", Server: chat.Server},
			},
			ID:        id,
			Timestamp: time.Unix(timestamp, 0),
		},
		Message: &waE2E.Message{Conversation: proto.String(text)},
	}
}

// TestProcessMessageEventPreviewGuard pins the chat-list preview rule: an
// older history-sync message must not overwrite a newer cached preview, while
// a same-second tie does overwrite (upstream 5502e19 uses >=).
func TestProcessMessageEventPreviewGuard(t *testing.T) {
	const ts = int64(1_700_000_000)
	tests := []struct {
		name       string
		incomingTS int64
		wantText   string
		wantTime   int64
	}{
		{name: "older backfill keeps newer preview", incomingTS: ts - 60, wantText: "newest", wantTime: ts},
		{name: "same-second tie overwrites", incomingTS: ts, wantText: "incoming", wantTime: ts},
		{name: "newer message overwrites", incomingTS: ts + 60, wantText: "incoming", wantTime: ts + 60},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ms := newTestMessageStore(t)
			chat := types.JID{User: fmt.Sprintf("123%02d", i), Server: "s.whatsapp.net"}
			ms.chatListMap.Set(chat.User, ChatMessage{
				JID:         chat,
				MessageText: "newest",
				MessageTime: ts,
			})

			stored := ms.ProcessMessageEvent(context.Background(), nil,
				historySyncMessage(chat, fmt.Sprintf("incoming-%d", i), tt.incomingTS, "incoming"), "")
			if stored == "" {
				t.Fatal("ProcessMessageEvent did not store the message")
			}

			preview, ok := ms.chatListMap.Get(chat.User)
			if !ok {
				t.Fatal("preview missing from chatListMap")
			}
			if preview.MessageText != tt.wantText || preview.MessageTime != tt.wantTime {
				t.Fatalf("preview = (%q, %d), want (%q, %d)",
					preview.MessageText, preview.MessageTime, tt.wantText, tt.wantTime)
			}
		})
	}
}
