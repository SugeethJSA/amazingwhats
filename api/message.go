package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"time"

	"github.com/lugvitc/amazingwhats/internal/markdown"
	"github.com/lugvitc/amazingwhats/internal/store"
	mtypes "github.com/lugvitc/amazingwhats/internal/types"
	"github.com/polymorfa/hypermeow"
	"github.com/polymorfa/hypermeow/proto/waCommon"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

type MessageContent struct {
	Type            string   `json:"type"`
	Text            string   `json:"text,omitempty"`
	Base64Data      string   `json:"base64Data,omitempty"`
	Mimetype        string   `json:"mimetype,omitempty"`
	FileName        string   `json:"fileName,omitempty"`
	QuotedMessageID string   `json:"quotedMessageId,omitempty"`
	Mentions        []string `json:"mentions,omitempty"`
	// MentionAll encodes WhatsApp's non-JID "@all" group mention. It is a
	// separate flag because "@all" is NOT a MentionedJID: WhatsApp Web sets
	// ContextInfo.nonJIDMentions = MENTION_ALL (1) instead.
	MentionAll   bool   `json:"mentionAll,omitempty"`
	ClientTempID string `json:"clientTempId,omitempty"`
	Forwarded    bool   `json:"forwarded,omitempty"`
	// GifPlayback marks a video message as an animated GIF (whatsmeow's GIF
	// format: a video upload with the gifPlayback flag set).
	GifPlayback bool `json:"gifPlayback,omitempty"`
	// PTT marks an audio message as a push-to-talk voice note.
	PTT bool `json:"ptt,omitempty"`
	// Seconds is the voice note duration in seconds (only meaningful with PTT).
	Seconds uint32 `json:"seconds,omitempty"`
	// LinkPreview is optional, REAL metadata fetched by the composer for a URL
	// in a text draft. The send path never generates metadata or makes a network
	// call; it only forwards what the client already displayed.
	LinkPreview *SendLinkPreview `json:"linkPreview,omitempty"`
}

// uploadWithRetry wraps a.waClient.Upload with retries for transient network
// failures (whatsmeow's Upload performs a single HTTP request with no retry).
func (a *Api) uploadWithRetry(ctx context.Context, data []byte, appInfo whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	const maxAttempts = 3
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		uploaded, err := a.waClient.Upload(ctx, data, appInfo)
		if err == nil {
			return uploaded, nil
		}
		lastErr = err
		if attempt < maxAttempts {
			slog.Warn(fmt.Sprintf("Media upload attempt %d/%d failed: %v", attempt, maxAttempts, err), "source", "media")
			select {
			case <-ctx.Done():
				return whatsmeow.UploadResponse{}, ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
	}
	return whatsmeow.UploadResponse{}, lastErr
}

func (a *Api) processMessageText(msg *waE2E.Message) string {
	if msg == nil {
		return ""
	}
	var text string
	var mentionedJIDs []string
	var nonJIDMentions uint32

	if msg.GetConversation() != "" {
		text = msg.GetConversation()
	} else if msg.GetExtendedTextMessage() != nil {
		text = msg.GetExtendedTextMessage().GetText()
		if ci := msg.GetExtendedTextMessage().GetContextInfo(); ci != nil {
			mentionedJIDs = ci.GetMentionedJID()
			nonJIDMentions = ci.GetNonJIDMentions()
		}
	} else {
		switch {
		case msg.GetImageMessage() != nil:
			text = msg.GetImageMessage().GetCaption()
			if ci := msg.GetImageMessage().GetContextInfo(); ci != nil {
				mentionedJIDs = ci.GetMentionedJID()
				nonJIDMentions = ci.GetNonJIDMentions()
			}
		case msg.GetVideoMessage() != nil:
			text = msg.GetVideoMessage().GetCaption()
			if ci := msg.GetVideoMessage().GetContextInfo(); ci != nil {
				mentionedJIDs = ci.GetMentionedJID()
				nonJIDMentions = ci.GetNonJIDMentions()
			}
		case msg.GetDocumentMessage() != nil:
			text = msg.GetDocumentMessage().GetCaption()
			if ci := msg.GetDocumentMessage().GetContextInfo(); ci != nil {
				mentionedJIDs = ci.GetMentionedJID()
				nonJIDMentions = ci.GetNonJIDMentions()
			}
		}
	}

	if text == "" {
		return ""
	}

	// First convert Markdown to HTML (which handles escaping)
	htmlText := markdown.MarkdownLinesToHTML(text)

	// Then replace mentions in the HTML
	if len(mentionedJIDs) > 0 {
		htmlText = replaceMentions(htmlText, mentionedJIDs, a)
	}
	if nonJIDMentions&nonJIDMentionAll != 0 {
		htmlText = replaceMentionAll(htmlText)
	}

	return htmlText
}

// nonJIDMentionAll is WAWebNonJidMentionType.MENTION_ALL from WhatsApp Web.
const nonJIDMentionAll uint32 = 1

// maxPageSize is the hard upper bound for any frontend-supplied page/search
// limit. A negative limit would become "unlimited" in SQLite (huge scan) and
// also panics the store's `make([]row, 0, limit)` preallocation (D-AUD-005f).
const maxPageSize = 200

func (a *Api) FetchMessagesPaged(jid string, limit int, beforeTimestamp int64, beforeMessageID string) ([]store.DecodedMessage, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("limit must be positive")
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	messages, err := a.messageStore.GetDecodedMessagesPaged(jid, beforeTimestamp, beforeMessageID, limit)
	if err != nil {
		return nil, err
	}
	return messages, nil
}

func buildQuotedMessage(msg *store.ExtendedMessage) *waE2E.Message {
	if msg == nil {
		return nil
	}
	// Stored text is rendered HTML (D-AUD-005d); a quoted preview is sent as
	// plain WhatsApp text, so strip the markup before embedding it.
	text := markdown.StripHTML(msg.Text)
	var quotedMessage waE2E.Message
	if msg.ReplyToMessageID == "" {
		quotedMessage.Conversation = proto.String(text)
	} else {
		quotedMessage.ExtendedTextMessage = &waE2E.ExtendedTextMessage{
			Text: proto.String(text),
		}
	}

	if msg.Media == nil {
		return &quotedMessage
	}

	switch msg.Media.GetMediaGeneralType() {
	case mtypes.MediaTypeImage:
		width, height := msg.Media.GetDimensions()
		quotedMessage.ImageMessage = &waE2E.ImageMessage{
			URL:           proto.String(msg.Media.GetURL()),
			Mimetype:      proto.String(msg.Media.GetMimetype()),
			Caption:       proto.String(text),
			FileSHA256:    msg.Media.GetFileSHA256(),
			Width:         proto.Uint32(uint32(width)),
			Height:        proto.Uint32(uint32(height)),
			FileEncSHA256: msg.Media.GetFileEncSHA256(),
			DirectPath:    proto.String(msg.Media.GetDirectPath()),
		}
	case mtypes.MediaTypeVideo:
		quotedMessage.VideoMessage = &waE2E.VideoMessage{
			URL:           proto.String(msg.Media.GetURL()),
			Mimetype:      proto.String(msg.Media.GetMimetype()),
			Caption:       proto.String(text),
			FileSHA256:    msg.Media.GetFileSHA256(),
			FileEncSHA256: msg.Media.GetFileEncSHA256(),
			DirectPath:    proto.String(msg.Media.GetDirectPath()),
		}
	case mtypes.MediaTypeAudio:
		quotedMessage.AudioMessage = &waE2E.AudioMessage{
			URL:           proto.String(msg.Media.GetURL()),
			Mimetype:      proto.String(msg.Media.GetMimetype()),
			FileSHA256:    msg.Media.GetFileSHA256(),
			FileEncSHA256: msg.Media.GetFileEncSHA256(),
			DirectPath:    proto.String(msg.Media.GetDirectPath()),
		}
	case mtypes.MediaTypeDocument:
		quotedMessage.DocumentMessage = &waE2E.DocumentMessage{
			URL:           proto.String(msg.Media.GetURL()),
			Mimetype:      proto.String(msg.Media.GetMimetype()),
			Caption:       proto.String(text),
			FileSHA256:    msg.Media.GetFileSHA256(),
			FileEncSHA256: msg.Media.GetFileEncSHA256(),
			DirectPath:    proto.String(msg.Media.GetDirectPath()),
		}
	case mtypes.MediaTypeSticker:
		quotedMessage.StickerMessage = &waE2E.StickerMessage{
			URL:           proto.String(msg.Media.GetURL()),
			Mimetype:      proto.String(msg.Media.GetMimetype()),
			FileSHA256:    msg.Media.GetFileSHA256(),
			FileEncSHA256: msg.Media.GetFileEncSHA256(),
			DirectPath:    proto.String(msg.Media.GetDirectPath()),
		}
	default:
		break
	}

	return &quotedMessage
}

func (a *Api) buildQuotedContext(chatJID types.JID, quotedMessageID string) (*waE2E.ContextInfo, error) {
	if quotedMessageID == "" {
		return nil, nil
	}
	// A reply to an optimistic (still-pending) bubble has a temp ID that is not
	// a database row. The frontend already carries the local quoted payload, so
	// omit the protocol quote instead of failing the whole send or logging a
	// bogus "no rows" miss for a message that simply isn't sent yet.
	if store.IsOptimisticMessageID(quotedMessageID) {
		return nil, nil
	}

	msg, err := a.messageStore.GetMessageWithMedia(chatJID.String(), quotedMessageID)
	if err != nil {
		// Notification replies can arrive with an LID chat key while the local
		// row is stored under the canonical PN JID. Try both forms, then fall
		// back to a chat-unscoped ID lookup so the quote is not silently lost.
		if a.waClient != nil && a.waClient.Store != nil {
			canonical := canonicalUserJID(a.ctx, a.waClient, chatJID)
			if canonical.String() != chatJID.String() {
				msg, err = a.messageStore.GetMessageWithMedia(canonical.String(), quotedMessageID)
			}
		}
		if err != nil {
			msg, err = a.messageStore.GetMessageWithMediaByID(quotedMessageID)
		}
		if err != nil {
			return nil, fmt.Errorf("quoted message not found")
		}
	}

	quotedMessage := buildQuotedMessage(msg)

	if quotedMessage == nil {
		return nil, fmt.Errorf("failed to build quoted message")
	}

	stanzaID := quotedMessageID
	contextInfo := &waE2E.ContextInfo{
		StanzaID:      &stanzaID,
		QuotedMessage: quotedMessage,
	}

	if msg.Info.Sender.User != "" {
		contextInfo.Participant = proto.String(a.quotedParticipant(chatJID, msg.Info.Sender).String())
	}

	return contextInfo, nil
}

// quotedGroupInfo loads a group's roster when a reply needs its addressing
// mode. A variable so tests can fake it without a connection (the same seam
// pattern as sendGuardBlocklist).
var quotedGroupInfo = func(a *Api, ctx context.Context, chat types.JID) (*types.GroupInfo, error) {
	return a.waClient.GetGroupInfo(ctx, chat)
}

// quotedParticipant names a quoted message's sender in the form the chat
// addresses members by: in a LID-addressed group that is the sender's LID
// (like the keys of reactions, pins and revokes), everywhere else the stored
// form (the PN) stays. The group's roster carries the addressing mode; when it
// cannot be fetched, or the LID is unknown, the stored form is used unchanged.
func (a *Api) quotedParticipant(chat, sender types.JID) types.JID {
	sender = sender.ToNonAD()
	if chat.Server != types.GroupServer || sender.IsEmpty() || a.waClient == nil {
		return sender
	}
	info, err := quotedGroupInfo(a, a.ctx, chat)
	if err != nil || info == nil || info.AddressingMode != types.AddressingModeLID {
		return sender
	}
	if isLIDIdentityJID(sender) {
		return sender
	}
	if a.waClient.Store == nil || a.waClient.Store.LIDs == nil {
		return sender
	}
	lid, err := a.waClient.Store.LIDs.GetLIDForPN(a.ctx, sender)
	if err != nil || lid.IsEmpty() {
		return sender
	}
	return lid.ToNonAD()
}

// SendReaction reacts to a message with an emoji (empty emoji removes the
// reaction). senderJID is the original message's sender; empty means our own.
func (a *Api) SendReaction(chatJID, senderJID, messageID, emoji string) error {
	if a.waClient.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return err
	}
	sender := *a.waClient.Store.ID
	if senderJID != "" {
		if s, perr := types.ParseJID(senderJID); perr == nil {
			sender = s
		}
	}
	reactionMsg := a.waClient.BuildReaction(chat, sender, messageID, emoji)
	if _, err := a.waClient.SendMessage(a.ctx, chat, reactionMsg); err != nil {
		return err
	}
	// Persist our own reaction locally so it survives a reload. Ours is
	// authoritative: its time is recorded with the row, so neither an
	// out-of-order delivery nor a history sync may overwrite it with an older
	// one.
	_ = a.messageStore.AddOwnReactionToMessage(messageID, emoji, a.waClient.Store.ID.String(), time.Now().UnixMilli())
	return nil
}

// disableLinkPreviewsKey is the app_settings.json key persisted by the
// frontend Privacy > Advanced toggle. The backend reads the very same settings
// map every other api-level toggle reads (a.GetSettings -> internal/store), so
// this is a real user setting, never a guessed constant.
const disableLinkPreviewsKey = "disableLinkPreviews"

// linkPreviewsDisabled reads the local "Turn off link previews" setting.
// Missing, nil, or non-bool values default to false (previews enabled), which
// matches the shipped frontend default and never silently disables previews.
func linkPreviewsDisabled(settings map[string]any) bool {
	disabled, _ := settings[disableLinkPreviewsKey].(bool)
	return disabled
}

// stripGeneratedLinkPreview clears every field WhatsApp uses to carry a
// link-preview card on a text message.
//
// Enforcement is LOCAL TO THIS CLIENT: the setting is not synced to the paired
// phone, so a preview generated by the phone itself cannot be suppressed here.
// HyperMeow's SendMessage has no supported flag for disabling previews, and
// its appstate package only exports the IndexSettingDisableLinkPreviews key
// (no builder/getter), so stripping the fields from the outgoing protobuf
// before SendMessage is the only honest seam this client controls.
func stripGeneratedLinkPreview(msg *waE2E.Message) {
	if msg == nil {
		return
	}
	if etm := msg.GetExtendedTextMessage(); etm != nil {
		etm.MatchedText = nil
		etm.Description = nil
		etm.Title = nil
		etm.PreviewType = nil
		etm.JPEGThumbnail = nil
		etm.ThumbnailDirectPath = nil
		etm.ThumbnailSHA256 = nil
		etm.ThumbnailEncSHA256 = nil
		etm.MediaKey = nil
		etm.MediaKeyTimestamp = nil
		etm.ThumbnailHeight = nil
		etm.ThumbnailWidth = nil
		etm.FaviconMmsMetadata = nil
		etm.LinkPreviewMetadata = nil
	}
	// Conversation-only messages carry no preview fields today; clear the
	// message-level slot too in case another local path attaches one there.
	msg.StatusLinkPreviewMetadata = nil
}

// applyLinkPreviewSetting is the pure strip/keep decision used by the SendMessage
// text path. It leaves the message untouched unless the local setting disables
// previews; keeping the decision in a helper makes it testable offline.
func applyLinkPreviewSetting(msg *waE2E.Message, settings map[string]any) {
	if linkPreviewsDisabled(settings) {
		stripGeneratedLinkPreview(msg)
	}
}

// attachSentLinkPreview puts REAL, frontend-supplied metadata on an outgoing
// text message. There are no network calls and no generated title, description
// or image here: if the client did not supply a usable preview, or the local
// setting disables previews, the message is left untouched.
//
// Thumbnail upload is deliberately omitted. A text-only card is attached via
// MatchedText/Title/Description; PreviewType stays at its zero value (NONE)
// because claiming IMAGE without an uploaded thumbnail would be dishonest.
func attachSentLinkPreview(msg *waE2E.Message, preview *SendLinkPreview, settings map[string]any) {
	if msg == nil || preview == nil || linkPreviewsDisabled(settings) {
		return
	}
	matchedURL := strings.TrimSpace(preview.URL)
	lowerURL := strings.ToLower(matchedURL)
	if !strings.HasPrefix(lowerURL, "http://") && !strings.HasPrefix(lowerURL, "https://") {
		return
	}
	title := strings.TrimSpace(preview.Title)
	description := strings.TrimSpace(preview.Description)
	if title == "" && description == "" {
		// No real text metadata was fetched: never attach a bare URL as a card.
		return
	}

	// Only text messages may carry this metadata.
	if msg.GetConversation() == "" && msg.GetExtendedTextMessage() == nil {
		return
	}
	etm := msg.GetExtendedTextMessage()
	if etm == nil {
		// A plain Conversation has to be promoted to ExtendedTextMessage for
		// WhatsApp to render the card; the text itself is preserved verbatim.
		etm = &waE2E.ExtendedTextMessage{Text: proto.String(msg.GetConversation())}
		msg.Conversation = nil
		msg.ExtendedTextMessage = etm
	}
	etm.MatchedText = proto.String(matchedURL)
	if title != "" {
		etm.Title = proto.String(title)
	}
	if description != "" {
		etm.Description = proto.String(description)
	}
}

func (a *Api) SendMessage(chatJID string, content MessageContent) (string, error) {
	if a.waClient.Store.ID == nil {
		return "", fmt.Errorf("client not logged in")
	}

	parsedJID, err := types.ParseJID(chatJID)
	if err != nil {
		return "", err
	}
	// Refuse a blocked contact or a left group before building or uploading
	// anything (media is uploaded inside this function).
	if err := a.checkSendAllowed(a.ctx, parsedJID); err != nil {
		return "", err
	}

	var msgContent *waE2E.Message
	contextInfo, err := a.buildQuotedContext(parsedJID, content.QuotedMessageID)
	if err != nil {
		log.Println("Failed to build quoted context:", err)
		return "", err
	}
	if content.Forwarded {
		if contextInfo == nil {
			contextInfo = &waE2E.ContextInfo{}
		}
		contextInfo.IsForwarded = proto.Bool(true)
	}
	if content.MentionAll {
		// Verified from WhatsApp Web's own bundle: @all sets
		// ContextInfo.nonJIDMentions = MENTION_ALL (1), not a MentionedJID.
		if contextInfo == nil {
			contextInfo = &waE2E.ContextInfo{}
		}
		contextInfo.NonJIDMentions = proto.Uint32(nonJIDMentionAll)
	}

	switch content.Type {
	case "text":

		mentionedJIDs := content.Mentions

		// If we have mentions or quoted context, use ExtendedTextMessage
		if len(mentionedJIDs) > 0 || contextInfo != nil {
			if contextInfo == nil {
				contextInfo = &waE2E.ContextInfo{}
			}
			if len(mentionedJIDs) > 0 {
				contextInfo.MentionedJID = mentionedJIDs
			}
			msgContent = &waE2E.Message{
				ExtendedTextMessage: &waE2E.ExtendedTextMessage{
					Text:        &content.Text,
					ContextInfo: contextInfo,
				},
			}
		} else {
			msgContent = &waE2E.Message{
				Conversation: &content.Text,
			}
		}
	case "image":
		// Decode base64 image data
		imageData, err := base64.StdEncoding.DecodeString(content.Base64Data)
		if err != nil {
			return "", fmt.Errorf("failed to decode base64 image data: %v", err)
		}

		// Create image message
		mimeType := content.Mimetype
		if mimeType == "" {
			mimeType = "image/jpeg"
		}
		imageMsg := &waE2E.ImageMessage{
			Mimetype:      &mimeType,
			Caption:       &content.Text,
			JPEGThumbnail: nil, // We'll let WhatsApp generate the thumbnail
		}

		if len(content.Mentions) > 0 || contextInfo != nil {
			if contextInfo == nil {
				contextInfo = &waE2E.ContextInfo{}
			}
			if len(content.Mentions) > 0 {
				contextInfo.MentionedJID = content.Mentions
			}
			imageMsg.ContextInfo = contextInfo
		}

		// Upload the image
		uploaded, err := a.uploadWithRetry(a.ctx, imageData, whatsmeow.MediaImage)
		if err != nil {
			return "", fmt.Errorf("failed to upload image: %v", err)
		}

		imageMsg.URL = &uploaded.URL
		imageMsg.DirectPath = &uploaded.DirectPath
		imageMsg.MediaKey = uploaded.MediaKey
		imageMsg.FileEncSHA256 = uploaded.FileEncSHA256
		imageMsg.FileSHA256 = uploaded.FileSHA256
		imageMsg.FileLength = &uploaded.FileLength

		msgContent = &waE2E.Message{
			ImageMessage: imageMsg,
		}
	case "video":
		// Decode base64 video data
		videoData, err := base64.StdEncoding.DecodeString(content.Base64Data)
		if err != nil {
			return "", fmt.Errorf("failed to decode base64 video data: %v", err)
		}

		// Create video message
		mimeType := content.Mimetype
		if mimeType == "" {
			mimeType = "video/mp4"
		}
		videoMsg := &waE2E.VideoMessage{
			Mimetype:      &mimeType,
			Caption:       &content.Text,
			JPEGThumbnail: nil, // We'll let WhatsApp generate the thumbnail
		}

		// Sending a GIF = a video message flagged for gif playback. Receivers
		// render it as a looping animation instead of a regular video.
		if content.GifPlayback {
			videoMsg.GifPlayback = proto.Bool(true)
		}

		if len(content.Mentions) > 0 || contextInfo != nil {
			if contextInfo == nil {
				contextInfo = &waE2E.ContextInfo{}
			}
			if len(content.Mentions) > 0 {
				contextInfo.MentionedJID = content.Mentions
			}
			videoMsg.ContextInfo = contextInfo
		}

		// Upload the video
		uploaded, err := a.uploadWithRetry(a.ctx, videoData, whatsmeow.MediaVideo)
		if err != nil {
			return "", fmt.Errorf("failed to upload video: %v", err)
		}

		videoMsg.URL = &uploaded.URL
		videoMsg.DirectPath = &uploaded.DirectPath
		videoMsg.MediaKey = uploaded.MediaKey
		videoMsg.FileEncSHA256 = uploaded.FileEncSHA256
		videoMsg.FileSHA256 = uploaded.FileSHA256
		videoMsg.FileLength = &uploaded.FileLength

		msgContent = &waE2E.Message{
			VideoMessage: videoMsg,
		}
	case "audio":
		// Decode base64 audio data
		audioData, err := base64.StdEncoding.DecodeString(content.Base64Data)
		if err != nil {
			return "", fmt.Errorf("failed to decode base64 audio data: %v", err)
		}

		// Create audio message
		mimeType := content.Mimetype
		if mimeType == "" {
			mimeType = "audio/ogg"
		}
		audioMsg := &waE2E.AudioMessage{
			Mimetype: &mimeType,
		}

		// Mark as a voice note only when explicitly requested; leave fields nil
		// for ordinary audio files so their wire representation is unchanged.
		if content.PTT {
			audioMsg.PTT = proto.Bool(true)
		}
		if content.Seconds > 0 {
			audioMsg.Seconds = proto.Uint32(content.Seconds)
		}

		if contextInfo != nil {
			audioMsg.ContextInfo = contextInfo
		}

		// Upload the audio
		uploaded, err := a.uploadWithRetry(a.ctx, audioData, whatsmeow.MediaAudio)
		if err != nil {
			return "", fmt.Errorf("failed to upload audio: %v", err)
		}

		audioMsg.URL = &uploaded.URL
		audioMsg.DirectPath = &uploaded.DirectPath
		audioMsg.MediaKey = uploaded.MediaKey
		audioMsg.FileEncSHA256 = uploaded.FileEncSHA256
		audioMsg.FileSHA256 = uploaded.FileSHA256
		audioMsg.FileLength = &uploaded.FileLength

		msgContent = &waE2E.Message{
			AudioMessage: audioMsg,
		}
	case "document":
		// Decode base64 document data
		documentData, err := base64.StdEncoding.DecodeString(content.Base64Data)
		if err != nil {
			return "", fmt.Errorf("failed to decode base64 document data: %v", err)
		}

		// Create document message
		mimeType := content.Mimetype
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		fileName := strings.TrimSpace(content.FileName)
		if fileName == "" {
			fileName = "document"
		}
		documentMsg := &waE2E.DocumentMessage{
			Mimetype: &mimeType,
			FileName: &fileName,
			Caption:  &content.Text,
		}

		if len(content.Mentions) > 0 || contextInfo != nil {
			if contextInfo == nil {
				contextInfo = &waE2E.ContextInfo{}
			}
			if len(content.Mentions) > 0 {
				contextInfo.MentionedJID = content.Mentions
			}
			documentMsg.ContextInfo = contextInfo
		}

		// Upload the document
		uploaded, err := a.uploadWithRetry(a.ctx, documentData, whatsmeow.MediaDocument)
		if err != nil {
			return "", fmt.Errorf("failed to upload document: %v", err)
		}

		documentMsg.URL = &uploaded.URL
		documentMsg.DirectPath = &uploaded.DirectPath
		documentMsg.MediaKey = uploaded.MediaKey
		documentMsg.FileEncSHA256 = uploaded.FileEncSHA256
		documentMsg.FileSHA256 = uploaded.FileSHA256
		documentMsg.FileLength = &uploaded.FileLength

		msgContent = &waE2E.Message{
			DocumentMessage: documentMsg,
		}
	case "sticker":
		// Decode base64 sticker data
		stickerData, err := base64.StdEncoding.DecodeString(content.Base64Data)
		if err != nil {
			return "", fmt.Errorf("failed to decode base64 sticker data: %v", err)
		}

		// Create sticker message
		mimeType := content.Mimetype
		if mimeType == "" {
			mimeType = "image/webp"
		}
		stickerMsg := &waE2E.StickerMessage{
			Mimetype: &mimeType,
		}

		// Upload the sticker
		uploaded, err := a.uploadWithRetry(a.ctx, stickerData, whatsmeow.MediaImage) // Stickers use MediaImage
		if err != nil {
			return "", fmt.Errorf("failed to upload sticker: %v", err)
		}

		stickerMsg.URL = &uploaded.URL
		stickerMsg.DirectPath = &uploaded.DirectPath
		stickerMsg.MediaKey = uploaded.MediaKey
		stickerMsg.FileEncSHA256 = uploaded.FileEncSHA256
		stickerMsg.FileSHA256 = uploaded.FileSHA256
		stickerMsg.FileLength = &uploaded.FileLength

		msgContent = &waE2E.Message{
			StickerMessage: stickerMsg,
		}
	default:
		return "", fmt.Errorf("unsupported message type: %s", content.Type)
	}

	// D-LINKPREVTOGGLE-001: only the outgoing TEXT path is affected. A real,
	// already-fetched preview is attached only when the local setting allows
	// it; the strip is the backstop that removes every preview field when the
	// setting is off. Reactions, polls, calls, media, forwards and every other
	// path are untouched.
	if content.Type == "text" {
		settings := a.GetSettings()
		attachSentLinkPreview(msgContent, content.LinkPreview, settings)
		applyLinkPreviewSetting(msgContent, settings)
	}

	resp, err := a.waClient.SendMessage(a.ctx, parsedJID, msgContent)
	if err != nil {
		log.Println("SendMessage error:", err)
		return "", err
	}

	// Manually add to store and emit event so UI updates immediately
	msgEvent := &events.Message{
		Info: types.MessageInfo{
			ID:        resp.ID,
			Timestamp: resp.Timestamp,
			MessageSource: types.MessageSource{
				Chat:     parsedJID,
				IsFromMe: true,
				Sender:   *a.waClient.Store.ID,
			},
		},
		Message: msgContent,
	}
	parsedHTML := a.processMessageText(msgContent)
	messageID := a.messageStore.ProcessMessageEvent(a.ctx, a.waClient.Store.LIDs, msgEvent, parsedHTML)

	// Extract message text for chat list update
	var messageText string
	if msgContent.GetConversation() != "" {
		messageText = msgContent.GetConversation()
	} else if msgContent.GetExtendedTextMessage() != nil {
		messageText = msgContent.GetExtendedTextMessage().GetText()
	} else {
		switch {
		case msgContent.GetImageMessage() != nil:
			messageText = "image"
		case msgContent.GetVideoMessage() != nil:
			if msgContent.GetVideoMessage().GetGifPlayback() {
				messageText = "gif"
			} else {
				messageText = "video"
			}
		case msgContent.GetAudioMessage() != nil:
			messageText = "audio"
		case msgContent.GetDocumentMessage() != nil:
			messageText = "document"
		case msgContent.GetStickerMessage() != nil:
			messageText = "sticker"
		default:
			messageText = "message"
		}
	}

	var msg any
	if messageID != "" {
		decodedMsg, err := a.messageStore.GetDecodedMessage(parsedJID.String(), messageID)
		if err == nil {
			msg = decodedMsg
		}
	}

	if msg == nil {
		msg = struct {
			Info    types.MessageInfo
			Content *waE2E.Message
		}{
			Info:    msgEvent.Info,
			Content: msgEvent.Message,
		}
	}

	a.app.Event.Emit("wa:new_message", map[string]any{
		"chatId":       parsedJID.String(),
		"message":      msg,
		"clientTempId": content.ClientTempID,
		"messageText":  messageText,
		"parsedHTML":   parsedHTML,
		"timestamp":    resp.Timestamp.Unix(),
		"sender":       "You",
		"isFromMe":     true,
	})

	return resp.ID, nil
}

// ForwardMessage retrieves the original message from sourceJID/messageID and
// forwards it to targetJID with the forwarded flag set.
func (a *Api) ForwardMessage(sourceJID, messageID, targetJID string) error {
	if a.waClient.Store.ID == nil {
		return fmt.Errorf("client not logged in")
	}
	// Optimistic bubbles exist only in the frontend until the send is confirmed.
	// There is nothing to download or re-upload yet, so fail early with an
	// actionable message instead of resolving a temp ID against the DB.
	if store.IsOptimisticMessageID(messageID) {
		return fmt.Errorf("message is still sending and cannot be forwarded yet")
	}

	source, err := types.ParseJID(sourceJID)
	if err != nil {
		return fmt.Errorf("invalid source JID: %v", err)
	}
	target, err := types.ParseJID(targetJID)
	if err != nil {
		return fmt.Errorf("invalid target JID: %v", err)
	}
	// Check the target before downloading or re-uploading the original media.
	if err := a.checkSendAllowed(a.ctx, target); err != nil {
		return err
	}

	msg, err := a.messageStore.GetMessageWithMedia(source.String(), messageID)
	if err != nil {
		return fmt.Errorf("original message not found: %v", err)
	}

	var msgContent *waE2E.Message
	forwarded := proto.Bool(true)

	// Determine the message type from the media type
	if msg.Media != nil {
		// Media message – download original, re-upload, send with forwarded flag
		data, err := a.waClient.Download(a.ctx, msg.Media)
		if err != nil {
			return fmt.Errorf("failed to download media: %v", err)
		}

		mediaType := msg.Media.GetMediaType()
		uploaded, err := a.uploadWithRetry(a.ctx, data, mediaType)
		if err != nil {
			return fmt.Errorf("failed to upload media: %v", err)
		}

		caption := markdown.StripHTML(msg.Text)
		contextInfo := &waE2E.ContextInfo{IsForwarded: forwarded}

		switch msg.Media.GetMediaGeneralType() {
		case mtypes.MediaTypeImage:
			img := &waE2E.ImageMessage{
				Caption:       &caption,
				Mimetype:      proto.String(msg.Media.GetMimetype()),
				URL:           &uploaded.URL,
				DirectPath:    &uploaded.DirectPath,
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    &uploaded.FileLength,
				ContextInfo:   contextInfo,
			}
			msgContent = &waE2E.Message{ImageMessage: img}
		case mtypes.MediaTypeVideo:
			vid := &waE2E.VideoMessage{
				Caption:       &caption,
				Mimetype:      proto.String(msg.Media.GetMimetype()),
				URL:           &uploaded.URL,
				DirectPath:    &uploaded.DirectPath,
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    &uploaded.FileLength,
				ContextInfo:   contextInfo,
			}
			msgContent = &waE2E.Message{VideoMessage: vid}
		case mtypes.MediaTypeAudio:
			aud := &waE2E.AudioMessage{
				Mimetype:      proto.String(msg.Media.GetMimetype()),
				URL:           &uploaded.URL,
				DirectPath:    &uploaded.DirectPath,
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    &uploaded.FileLength,
				ContextInfo:   contextInfo,
			}
			msgContent = &waE2E.Message{AudioMessage: aud}
		case mtypes.MediaTypeDocument:
			doc := &waE2E.DocumentMessage{
				Caption:       &caption,
				Mimetype:      proto.String(msg.Media.GetMimetype()),
				URL:           &uploaded.URL,
				DirectPath:    &uploaded.DirectPath,
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    &uploaded.FileLength,
				ContextInfo:   contextInfo,
			}
			msgContent = &waE2E.Message{DocumentMessage: doc}
		case mtypes.MediaTypeSticker:
			sticker := &waE2E.StickerMessage{
				Mimetype:      proto.String(msg.Media.GetMimetype()),
				URL:           &uploaded.URL,
				DirectPath:    &uploaded.DirectPath,
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    &uploaded.FileLength,
			}
			msgContent = &waE2E.Message{StickerMessage: sticker}
		default:
			return fmt.Errorf("unsupported media type for forwarding")
		}
	} else {
		// Text-only message
		plainText := markdown.StripHTML(msg.Text)
		contextInfo := &waE2E.ContextInfo{IsForwarded: forwarded}
		msgContent = &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        &plainText,
				ContextInfo: contextInfo,
			},
		}
	}

	// Route through the local-echo helper (D-AUD-005b) so the chat we forwarded
	// into shows the forwarded message immediately via wa:new_message instead
	// of waiting for the protocol round-trip to echo it back.
	if _, err = a.sendAndStoreLocal(target, msgContent, messagePreview(msgContent)); err != nil {
		return fmt.Errorf("failed to send forwarded message: %v", err)
	}
	return nil
}

func (a *Api) MarkRead(chatJID string, messageIDs []string, Type string) error {
	parsedChatJID, err := types.ParseJID(chatJID)
	if err != nil {
		return err
	}
	if Type == "read-msg" {
		// A read receipt discloses that the message was read, so it is sent
		// only when the server's read-receipt setting is known to be "all".
		// Resolving it explicitly (fresh copy) and failing closed here stops
		// HyperMeow's own MarkRead from consulting GetPrivacySettings, whose
		// zero value on a failed fetch sends a real "read". The local read
		// state is the frontend's (unreadCount); nothing in the backend marks
		// messages read, so a suppressed receipt changes nothing local.
		rr, rrErr := a.resolveReadReceipts()
		if !readReceiptDecision(rr, rrErr) {
			slog.Debug("Read receipt suppressed", "source", "message", "reason", "read receipts are off or unknown")
			return nil
		}
		for _, msgID := range messageIDs {
			// Optimistic temp IDs are local-only bubbles: no store row and no
			// WhatsApp message to acknowledge yet. Skipping them here is what
			// stops the repeated INFO-log pair ("Failed to get message" +
			// "GetMessageWithMedia error") for a pending send.
			if store.IsOptimisticMessageID(msgID) {
				continue
			}
			msg, err := a.messageStore.GetMessageWithMedia(chatJID, msgID)
			if err != nil {
				// Belt and braces: never log an expected optimistic miss even if
				// one reaches the store through another path.
				if errors.Is(err, store.ErrOptimisticMessage) {
					continue
				}
				// Genuine failures and genuinely missing real IDs still log.
				log.Printf("Failed to get message %s: %v", msgID, err)
				continue
			}
			senderJID := msg.Info.Sender
			ids := []types.MessageID{msgID}
			err = a.waClient.MarkRead(a.ctx, ids, time.Now(), parsedChatJID, senderJID, types.ReceiptTypeRead)
			if err != nil {
				log.Printf("MarkRead error for message %s: %v", msgID, err)
			}
		}
	}
	return nil
}

// ---- Message pins ----

// PinExpirySeconds mirrors WhatsApp's default pin duration (7 days).
const PinExpirySeconds = 7 * 24 * 60 * 60

func (a *Api) GetPinnedMessages(chatJID string) ([]store.PinnedMessage, error) {
	return a.messageStore.GetPinnedMessages(chatJID)
}

// SetMessagePinned pins or unpins a message for everyone in the chat and
// records the change locally.
func (a *Api) SetMessagePinned(chatJID, senderJID, messageID string, fromMe, pin bool) error {
	if a.waClient.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return err
	}

	key := &waCommon.MessageKey{
		RemoteJID: proto.String(chatJID),
		FromMe:    proto.Bool(fromMe),
		ID:        proto.String(messageID),
	}
	if chat.Server == types.GroupServer && !fromMe && senderJID != "" {
		key.Participant = proto.String(senderJID)
	}

	pinType := waE2E.PinInChatMessage_PIN_FOR_ALL
	if !pin {
		pinType = waE2E.PinInChatMessage_UNPIN_FOR_ALL
	}
	msg := &waE2E.Message{
		PinInChatMessage: &waE2E.PinInChatMessage{
			Key:               key,
			Type:              &pinType,
			SenderTimestampMS: proto.Int64(time.Now().UnixMilli()),
		},
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAddOnDurationInSecs: proto.Uint32(uint32(PinExpirySeconds)),
		},
	}
	if _, err := a.waClient.SendMessage(a.ctx, chat, msg); err != nil {
		return err
	}

	sender := a.waClient.Store.ID.String()
	if err := a.messageStore.ApplyMessagePin(chatJID, sender, messageID, pin, PinExpirySeconds); err != nil {
		log.Println("SetMessagePinned: failed to persist:", err)
	}
	a.app.Event.Emit("wa:pinned_update", map[string]any{"chatId": chatJID})
	return nil
}

// messagePreview returns a short label for a built message, used as the
// chat-list / event preview when synthesizing a local echo (ForwardMessage,
// SendLocation) that did not go through SendMessage's own extraction.
func messagePreview(msg *waE2E.Message) string {
	if msg == nil {
		return "message"
	}
	if text := msg.GetConversation(); text != "" {
		return text
	}
	if etm := msg.GetExtendedTextMessage(); etm != nil && etm.GetText() != "" {
		return etm.GetText()
	}
	switch {
	case msg.GetImageMessage() != nil:
		return "image"
	case msg.GetVideoMessage() != nil:
		if msg.GetVideoMessage().GetGifPlayback() {
			return "gif"
		}
		return "video"
	case msg.GetAudioMessage() != nil:
		return "audio"
	case msg.GetDocumentMessage() != nil:
		return "document"
	case msg.GetStickerMessage() != nil:
		return "sticker"
	case msg.GetLocationMessage() != nil:
		return "📍 Location"
	default:
		return "message"
	}
}

// sendAndStoreLocal sends a prebuilt message and records it locally so the
// UI shows it immediately, mirroring SendMessage's echo path.
func (a *Api) sendAndStoreLocal(chat types.JID, msgContent *waE2E.Message, preview string) (string, error) {
	resp, err := a.waClient.SendMessage(a.ctx, chat, msgContent)
	if err != nil {
		return "", err
	}
	msgEvent := &events.Message{
		Info: types.MessageInfo{
			ID:        resp.ID,
			Timestamp: resp.Timestamp,
			MessageSource: types.MessageSource{
				Chat:     chat,
				IsFromMe: true,
				Sender:   *a.waClient.Store.ID,
			},
		},
		Message: msgContent,
	}
	messageID := a.messageStore.ProcessMessageEvent(a.ctx, a.waClient.Store.LIDs, msgEvent, "")

	var msg any
	if messageID != "" {
		if decodedMsg, derr := a.messageStore.GetDecodedMessage(chat.String(), messageID); derr == nil {
			msg = decodedMsg
		}
	}
	a.app.Event.Emit("wa:new_message", map[string]any{
		"chatId":      chat.String(),
		"message":     msg,
		"messageText": preview,
		"timestamp":   resp.Timestamp.Unix(),
		"sender":      "You",
		"isFromMe":    true,
	})
	return resp.ID, nil
}

// SendPoll creates a poll in the chat. selectableCount 1 = single answer,
// 0 or len(options) = multiple answers allowed.
func (a *Api) SendPoll(chatJID, name string, options []string, selectableCount int) (string, error) {
	if a.waClient.Store.ID == nil {
		return "", fmt.Errorf("client not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	clean := make([]string, 0, len(options))
	for _, o := range options {
		if o = strings.TrimSpace(o); o != "" {
			clean = append(clean, o)
		}
	}
	if name == "" || len(clean) < 2 {
		return "", fmt.Errorf("a poll needs a question and at least two options")
	}
	msg := a.waClient.BuildPollCreation(name, clean, selectableCount)
	return a.sendAndStoreLocal(chat, msg, "📊 "+name)
}

// SendShareContact shares a contact card in the chat.
func (a *Api) SendShareContact(chatJID, displayName, phone string) (string, error) {
	if a.waClient.Store.ID == nil {
		return "", fmt.Errorf("client not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return "", err
	}
	if err := a.checkSendAllowed(a.ctx, chat); err != nil {
		return "", err
	}
	displayName = strings.TrimSpace(displayName)
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone)
	if displayName == "" || digits == "" {
		return "", fmt.Errorf("contact needs a name and a phone number")
	}
	vcard := fmt.Sprintf(
		"BEGIN:VCARD\nVERSION:3.0\nFN:%s\nTEL;type=CELL;waid=%s:+%s\nEND:VCARD",
		displayName, digits, digits)
	msg := &waE2E.Message{
		ContactMessage: &waE2E.ContactMessage{
			DisplayName: &displayName,
			Vcard:       &vcard,
		},
	}
	return a.sendAndStoreLocal(chat, msg, "👤 "+displayName)
}

// emitRefreshedMessage emits a wa:new_message carrying the current decoded row
// for messageID so an open chat updates in place after a locally initiated
// edit, revoke or delete-for-me (D-AUD-005a). It mirrors the incoming path in
// api.go, which also emits the refreshed decoded message.
func (a *Api) emitRefreshedMessage(chatJID, messageID string) {
	// No stored row exists for a pending bubble; there is nothing to refresh
	// until wa:new_message reconciles it to the real ID.
	if store.IsOptimisticMessageID(messageID) {
		return
	}
	msg, err := a.messageStore.GetDecodedMessage(chatJID, messageID)
	if err != nil || msg == nil {
		return
	}
	a.app.Event.Emit("wa:new_message", map[string]any{
		"chatId":   chatJID,
		"message":  msg,
		"isFromMe": true,
	})
}

// EditMessage replaces the text of a previously-sent message. Only text
// edits are supported; media message captions can't be edited via this API.
// Unlike the upstream backend there is no edit re-send queue here: the edit is
// sent once, so a stale re-send cannot overwrite a newer queued one.
func (a *Api) EditMessage(chatJID, messageID, newText string) (string, error) {
	if a.waClient.Store.ID == nil {
		return "", fmt.Errorf("not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return "", err
	}
	plainText := markdown.StripHTML(newText)
	msg := a.waClient.BuildEdit(chat, messageID, &waE2E.Message{
		Conversation: &plainText,
	})
	resp, err := a.waClient.SendMessage(a.ctx, chat, msg)
	if err != nil {
		return "", err
	}
	// Persist rendered HTML, not an empty string: the store keeps text as HTML
	// and the decoded-message shape must match the incoming edit path in api.go.
	editedHTML := a.processMessageText(&waE2E.Message{Conversation: &plainText})
	err = a.messageStore.UpdateMessageContent(messageID, &waE2E.Message{Conversation: &plainText}, editedHTML)
	if err != nil {
		log.Println("EditMessage: failed to persist edit locally:", err)
	}
	a.app.Event.Emit("wa:chat_list_refresh")
	a.emitRefreshedMessage(chat.String(), messageID)
	return resp.ID, nil
}

// RevokeMessage deletes a message for everyone in the chat (delete for
// everyone). For groups, the sender must be the original author; admins
// can revoke any message.
func (a *Api) RevokeMessage(chatJID, messageID string) error {
	if a.waClient.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return err
	}
	revokeMsg := a.waClient.BuildRevoke(chat, types.EmptyJID, messageID)
	_, err = a.waClient.SendMessage(a.ctx, chat, revokeMsg)
	if err != nil {
		return err
	}
	err = a.messageStore.MarkMessageDeleted(messageID)
	if err != nil {
		log.Println("RevokeMessage: failed to mark deleted locally:", err)
	}
	a.app.Event.Emit("wa:chat_list_refresh")
	a.emitRefreshedMessage(chat.String(), messageID)
	return nil
}

// SendLocation sends a location message (latitude, longitude, optional name).
func (a *Api) SendLocation(chatJID string, latitude, longitude float64, name string) (string, error) {
	if a.waClient.Store.ID == nil {
		return "", fmt.Errorf("not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return "", err
	}
	locMsg := &waE2E.Message{
		LocationMessage: &waE2E.LocationMessage{
			DegreesLatitude:  &latitude,
			DegreesLongitude: &longitude,
			Name:             &name,
		},
	}
	preview := "📍 Location"
	if name = strings.TrimSpace(name); name != "" {
		preview = "📍 " + name
	}
	// Local echo + wa:new_message (D-AUD-005b) so an open chat shows the pin.
	msgID, err := a.sendAndStoreLocal(chat, locMsg, preview)
	if err != nil {
		return "", err
	}
	slog.Info("Sent location message", "source", "messages", "id", msgID)
	return msgID, nil
}

// DeleteForMe removes a message from the local database only. The message
// remains visible to other chat participants.
func (a *Api) DeleteForMe(chatJID string, messageID string) error {
	if a.waClient.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	err := a.messageStore.MarkMessageDeleted(messageID)
	if err != nil {
		return err
	}
	a.app.Event.Emit("wa:chat_list_refresh")
	a.emitRefreshedMessage(chatJID, messageID)
	return nil
}
