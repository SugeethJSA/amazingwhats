package api

import (
	"testing"

	"github.com/polymorfa/hypermeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// Offline tests for D-LINKPREVTOGGLE-001. No network, no HyperMeow client and
// no appstate patches: only the pure strip/keep decision and protobuf fields.

func previewTestMessage() *waE2E.Message {
	previewType := waE2E.ExtendedTextMessage_IMAGE
	return &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:                proto.String("see https://example.com/article"),
			MatchedText:         proto.String("https://example.com/article"),
			Description:         proto.String("A real description"),
			Title:               proto.String("A real title"),
			PreviewType:         &previewType,
			JPEGThumbnail:       []byte{1, 2, 3},
			ThumbnailDirectPath: proto.String("/path/to/poster"),
			ThumbnailSHA256:     []byte{4},
			ThumbnailEncSHA256:  []byte{5},
			MediaKey:            []byte{6},
			MediaKeyTimestamp:   proto.Int64(7),
			ThumbnailHeight:     proto.Uint32(8),
			ThumbnailWidth:      proto.Uint32(9),
			FaviconMmsMetadata:  &waE2E.MMSThumbnailMetadata{},
			LinkPreviewMetadata: &waE2E.LinkPreviewMetadata{
				UrlMetadata: &waE2E.URLMetadata{},
			},
		},
		StatusLinkPreviewMetadata: &waE2E.StatusLinkPreviewMetadata{},
	}
}

func assertPreviewStripped(t *testing.T, msg *waE2E.Message) {
	t.Helper()
	etm := msg.GetExtendedTextMessage()
	if etm == nil {
		t.Fatal("text message lost its ExtendedTextMessage")
	}
	if got := etm.GetText(); got != "see https://example.com/article" {
		t.Errorf("message text was changed: %q", got)
	}
	checks := map[string]bool{
		"matchedText":         etm.GetMatchedText() != "",
		"description":         etm.GetDescription() != "",
		"title":               etm.GetTitle() != "",
		"previewType":         etm.GetPreviewType() != waE2E.ExtendedTextMessage_NONE,
		"jpegThumbnail":       len(etm.GetJPEGThumbnail()) > 0,
		"thumbnailDirectPath": etm.GetThumbnailDirectPath() != "",
		"thumbnailSHA256":     len(etm.GetThumbnailSHA256()) > 0,
		"thumbnailEncSHA256":  len(etm.GetThumbnailEncSHA256()) > 0,
		"mediaKey":            len(etm.GetMediaKey()) > 0,
		"mediaKeyTimestamp":   etm.GetMediaKeyTimestamp() != 0,
		"thumbnailHeight":     etm.GetThumbnailHeight() != 0,
		"thumbnailWidth":      etm.GetThumbnailWidth() != 0,
		"faviconMetadata":     etm.GetFaviconMmsMetadata() != nil,
		"linkPreviewMetadata": etm.GetLinkPreviewMetadata() != nil,
		"statusPreview":       msg.GetStatusLinkPreviewMetadata() != nil,
	}
	for name, stillSet := range checks {
		if stillSet {
			t.Errorf("preview field %s was not stripped", name)
		}
	}
}

func assertPreviewKept(t *testing.T, msg *waE2E.Message) {
	t.Helper()
	etm := msg.GetExtendedTextMessage()
	if etm == nil {
		t.Fatal("text message lost its ExtendedTextMessage")
	}
	if etm.GetMatchedText() == "" || etm.GetTitle() == "" || etm.GetDescription() == "" {
		t.Fatal("preview fields were stripped while previews were enabled")
	}
	if etm.GetPreviewType() == waE2E.ExtendedTextMessage_NONE {
		t.Error("preview type was cleared while previews were enabled")
	}
	if etm.GetLinkPreviewMetadata() == nil {
		t.Error("link preview metadata was cleared while previews were enabled")
	}
	if msg.GetStatusLinkPreviewMetadata() == nil {
		t.Error("message-level preview metadata was cleared while previews were enabled")
	}
}

func TestLinkPreviewsDisabledSetting(t *testing.T) {
	tests := []struct {
		name     string
		settings map[string]any
		want     bool
	}{
		{"missing key defaults to enabled", map[string]any{}, false},
		{"nil value defaults to enabled", map[string]any{disableLinkPreviewsKey: nil}, false},
		{"false keeps previews enabled", map[string]any{disableLinkPreviewsKey: false}, false},
		{"true disables previews", map[string]any{disableLinkPreviewsKey: true}, true},
		{"wrong type defaults to enabled", map[string]any{disableLinkPreviewsKey: "true"}, false},
		{"other settings are ignored", map[string]any{"readReceipts": false}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := linkPreviewsDisabled(tc.settings); got != tc.want {
				t.Errorf("linkPreviewsDisabled(%v) = %v, want %v", tc.settings, got, tc.want)
			}
		})
	}
}

func TestApplyLinkPreviewSettingStripsWhenDisabled(t *testing.T) {
	msg := previewTestMessage()
	applyLinkPreviewSetting(msg, map[string]any{disableLinkPreviewsKey: true})
	assertPreviewStripped(t, msg)
}

func TestApplyLinkPreviewSettingKeepsWhenEnabled(t *testing.T) {
	for _, settings := range []map[string]any{
		{},
		{disableLinkPreviewsKey: false},
		{disableLinkPreviewsKey: nil},
		{disableLinkPreviewsKey: "true"},
	} {
		msg := previewTestMessage()
		applyLinkPreviewSetting(msg, settings)
		assertPreviewKept(t, msg)
	}
}

func TestStripGeneratedLinkPreviewConversationMessage(t *testing.T) {
	// A plain conversation has no preview fields; stripping must leave the
	// text and the message shape untouched (and never panic).
	msg := &waE2E.Message{Conversation: proto.String("https://example.com")}
	stripGeneratedLinkPreview(msg)
	if got := msg.GetConversation(); got != "https://example.com" {
		t.Errorf("conversation text was changed: %q", got)
	}
	if msg.GetExtendedTextMessage() != nil {
		t.Error("strip changed a conversation message into an extended text message")
	}
}

func TestStripGeneratedLinkPreviewNilMessage(t *testing.T) {
	// A nil message must be a no-op, not a panic.
	stripGeneratedLinkPreview(nil)
}

func realSentPreview() *SendLinkPreview {
	return &SendLinkPreview{
		URL:         "https://example.com/article",
		Title:       "Real fetched title",
		Description: "Real fetched description",
		ImageURL:    "https://example.com/poster.png",
	}
}

func TestAttachSentLinkPreviewWhenEnabled(t *testing.T) {
	msg := &waE2E.Message{Conversation: proto.String("see https://example.com/article today")}
	attachSentLinkPreview(msg, realSentPreview(), map[string]any{})

	etm := msg.GetExtendedTextMessage()
	if etm == nil {
		t.Fatal("real preview was not attached to the text message")
	}
	if msg.GetConversation() != "" {
		t.Error("conversation text was left behind after promoting to ExtendedTextMessage")
	}
	if got := etm.GetText(); got != "see https://example.com/article today" {
		t.Errorf("message text changed: %q", got)
	}
	if got := etm.GetMatchedText(); got != "https://example.com/article" {
		t.Errorf("MatchedText = %q", got)
	}
	if got := etm.GetTitle(); got != "Real fetched title" {
		t.Errorf("Title = %q", got)
	}
	if got := etm.GetDescription(); got != "Real fetched description" {
		t.Errorf("Description = %q", got)
	}
	if etm.PreviewType != nil {
		t.Error("text-only preview must not claim an image PreviewType")
	}
	if len(etm.GetJPEGThumbnail()) != 0 || etm.GetLinkPreviewMetadata() != nil {
		t.Error("text-only preview must not fabricate a thumbnail")
	}
}

func TestAttachSentLinkPreviewWhenDisabled(t *testing.T) {
	msg := &waE2E.Message{Conversation: proto.String("see https://example.com/article")}
	attachSentLinkPreview(msg, realSentPreview(), map[string]any{disableLinkPreviewsKey: true})
	if msg.GetExtendedTextMessage() != nil {
		t.Error("preview was attached while link previews were turned off")
	}
	if got := msg.GetConversation(); got != "see https://example.com/article" {
		t.Errorf("conversation text changed: %q", got)
	}
}

func TestAttachSentLinkPreviewNoPreview(t *testing.T) {
	// No preview supplied: the message must be byte-for-byte untouched.
	msg := previewTestMessage()
	before := msg.String()
	attachSentLinkPreview(msg, nil, map[string]any{})
	if got := msg.String(); got != before {
		t.Error("a message changed even though no preview was supplied")
	}
}

func TestAttachSentLinkPreviewNilSafety(t *testing.T) {
	attachSentLinkPreview(nil, realSentPreview(), map[string]any{})
	attachSentLinkPreview(&waE2E.Message{}, nil, nil)
}

func TestAttachSentLinkPreviewRejectsUnsafeURL(t *testing.T) {
	for _, raw := range []string{"", "   ", "javascript:alert(1)", "example.com"} {
		msg := &waE2E.Message{Conversation: proto.String("some text")}
		attachSentLinkPreview(msg, &SendLinkPreview{URL: raw, Title: "Real title"}, map[string]any{})
		if msg.GetExtendedTextMessage() != nil {
			t.Errorf("attached a preview for unsafe URL %q", raw)
		}
	}
	// A page with no fetched text metadata is never turned into a bare card.
	msg := &waE2E.Message{Conversation: proto.String("https://example.com")}
	attachSentLinkPreview(msg, &SendLinkPreview{URL: "https://example.com"}, map[string]any{})
	if msg.GetExtendedTextMessage() != nil {
		t.Error("attached a bare URL as a preview without real metadata")
	}
}

func TestAttachSentLinkPreviewPreservesContextInfo(t *testing.T) {
	msg := &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        proto.String("reply https://example.com/article"),
			ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("quoted-1")},
		},
	}
	attachSentLinkPreview(msg, realSentPreview(), map[string]any{})
	etm := msg.GetExtendedTextMessage()
	if etm.GetContextInfo() == nil || etm.GetContextInfo().GetStanzaID() != "quoted-1" {
		t.Error("attaching a preview destroyed the quoted-message context")
	}
	if etm.GetMatchedText() != "https://example.com/article" {
		t.Error("preview was not attached to the existing ExtendedTextMessage")
	}
}

func TestAttachThenStripEndToEnd(t *testing.T) {
	msg := &waE2E.Message{Conversation: proto.String("see https://example.com/article")}
	settings := map[string]any{}
	// Enabled: real metadata is attached.
	attachSentLinkPreview(msg, realSentPreview(), settings)
	if msg.GetExtendedTextMessage() == nil {
		t.Fatal("preview was not attached while enabled")
	}
	// User turns the setting off: the very same message is stripped again.
	settings[disableLinkPreviewsKey] = true
	applyLinkPreviewSetting(msg, settings)
	assertPreviewStripped(t, msg)
}
