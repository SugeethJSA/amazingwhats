package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lugvitc/amazingwhats/internal/markdown"
	"github.com/lugvitc/amazingwhats/internal/misc"
	"github.com/lugvitc/amazingwhats/internal/query"
	mtypes "github.com/lugvitc/amazingwhats/internal/types"
	"github.com/lugvitc/amazingwhats/internal/wa"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
)

type Reaction struct {
	ID        int    `json:"id"`
	MessageID string `json:"message_id"`
	SenderID  string `json:"sender_id"`
	Emoji     string `json:"emoji"`
}

type ExtendedMessage struct {
	Info             types.MessageInfo
	Text             string
	ReplyToMessageID string
	Media            *wa.Media
	Edited           bool
	Forwarded        bool
	Reactions        []Reaction
}

// ChatMessage represents a chat in the chat list
type ChatMessage struct {
	JID         types.JID
	MessageText string
	MessageTime int64
	Sender      string
	IsFromMe    bool
}

// DecodedMessage represents a message from messages.db with decoded fields
type DecodedMessage struct {
	Type             mtypes.MediaType    `json:"type"`
	ReplyToMessageID string              `json:"reply_to_message_id"`
	Edited           bool                `json:"edited"`
	Forwarded        bool                `json:"forwarded"`
	Reactions        []Reaction          `json:"reactions"`
	LinkPreview      *DecodedLinkPreview `json:"link_preview,omitempty"`
	// Info provides compatibility with frontend that expects types.MessageInfo structure
	Info DecodedMessageInfo `json:"Info"`
	// Content provides a minimal content structure for frontend rendering
	Content *DecodedMessageContent `json:"Content"`
}

type DecodedLinkPreview struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	HasPoster   bool   `json:"has_poster"`
}

// DecodedMessageInfo is a simplified MessageInfo for frontend compatibility
type DecodedMessageInfo struct {
	ID        string `json:"ID"`
	Timestamp string `json:"Timestamp"`
	IsFromMe  bool   `json:"IsFromMe"`
	PushName  string `json:"PushName"`
	Sender    string `json:"Sender"`
	Chat      string `json:"Chat"`
}

// DecodedMessageContent provides minimal content info for frontend rendering
type DecodedMessageContent struct {
	Conversation        string                  `json:"conversation,omitempty"`
	ExtendedTextMessage *ExtendedTextContent    `json:"extendedTextMessage,omitempty"`
	ImageMessage        *MediaMessageContent    `json:"imageMessage,omitempty"`
	VideoMessage        *MediaMessageContent    `json:"videoMessage,omitempty"`
	AudioMessage        *MediaMessageContent    `json:"audioMessage,omitempty"`
	DocumentMessage     *DocumentMessageContent `json:"documentMessage,omitempty"`
	StickerMessage      *MediaMessageContent    `json:"stickerMessage,omitempty"`
}

type ExtendedTextContent struct {
	Text        string       `json:"text,omitempty"`
	ContextInfo *ContextInfo `json:"contextInfo,omitempty"`
}

type MediaMessageContent struct {
	Caption       string       `json:"caption,omitempty"`
	Mimetype      string       `json:"mimetype,omitempty"`
	GifPlayback   bool         `json:"gifPlayback,omitempty"`
	Width         int          `json:"width,omitempty"`
	Height        int          `json:"height,omitempty"`
	PTT           bool         `json:"ptt,omitempty"`
	Seconds       uint32       `json:"seconds,omitempty"`
	Waveform      []byte       `json:"waveform,omitempty"`
	DirectPath    string       `json:"directPath,omitempty"`
	FileEncSHA256 string       `json:"fileEncSHA256,omitempty"`
	ContextInfo   *ContextInfo `json:"contextInfo,omitempty"`
}

type DocumentMessageContent struct {
	Caption     string       `json:"caption,omitempty"`
	FileName    string       `json:"fileName,omitempty"`
	Mimetype    string       `json:"mimetype,omitempty"`
	ContextInfo *ContextInfo `json:"contextInfo,omitempty"`
}

type ContextInfo struct {
	StanzaID      string                 `json:"stanzaId,omitempty"`
	Participant   string                 `json:"participant,omitempty"`
	QuotedMessage *DecodedMessageContent `json:"quotedMessage,omitempty"`
}

type writeJob func(*sql.Tx) error

type writeRequest struct {
	job  writeJob
	done chan error
}

type pttCacheEntry struct {
	ptt      bool
	seconds  uint32
	waveform []byte
}

type MessageStore struct {
	db *sql.DB

	// [chatJID.User] = ChatMessage
	chatListMap   misc.VMap[string, ChatMessage]
	reactionCache misc.NMap[string, string, []string]
	pttCache      map[string]pttCacheEntry
	pttCacheMu    sync.RWMutex

	// Newest reaction time per (message, sender), in Unix milliseconds, so an
	// older live or history reaction never overwrites a newer one. In memory
	// only: the reactions table keeps no time, so the times are lost on
	// restart and a history sync can then re-list an older reaction over a
	// newer stored one. Known cross-restart gap, not fixed here.
	reactionTimesMu sync.Mutex
	reactionTimes   map[string]int64

	stmtInsertMessage *sql.Stmt
	stmtInsertMedia   *sql.Stmt
	stmtUpdateMessage *sql.Stmt
	stmtUpdateMedia   *sql.Stmt

	writeMu    sync.RWMutex
	writeCh    chan writeRequest
	writerDone chan struct{}
	closed     bool
}

// NewMessageStore opens (and, if needed, migrates) the local message cache.
// A malformed sqlite_master entry makes every later query fail, including
// sign-in, even though the cache is disposable. Quarantine the DB once and
// rebuild it in that case; the WhatsApp session lives in a separate file.
func NewMessageStore() (*MessageStore, error) {
	ms, err := newMessageStoreOnce()
	if err == nil || !isCorruptMessageSchema(err) {
		return ms, err
	}
	log.Printf("message store schema is corrupt; rebuilding local cache: %v", err)
	if qerr := quarantineMessageDB(); qerr != nil {
		return nil, errors.Join(err, qerr)
	}
	return newMessageStoreOnce()
}

func isCorruptMessageSchema(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"malformed database schema",
		"database disk image is malformed",
		"file is not a database",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func quarantineMessageDB() error {
	stamp := time.Now().Format("20060102T150405.000000000")
	// Rename WAL sidecars first: a fresh messages.db must never be opened next
	// to a stale WAL that could replay the corrupt schema back into it.
	for _, suffix := range []string{"-wal", "-shm", ""} {
		name := filepath.Join(misc.ConfigDir, "messages.db"+suffix)
		if _, err := os.Stat(name); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		dest := name + ".corrupt-" + stamp
		if err := os.Rename(name, dest); err != nil {
			return fmt.Errorf("quarantine %s: %w", filepath.Base(name), err)
		}
		log.Printf("message store: quarantined %s as %s", filepath.Base(name), filepath.Base(dest))
	}
	return nil
}

func newMessageStoreOnce() (*MessageStore, error) {
	db, err := openDB()
	if err != nil {
		return nil, err
	}

	ms := &MessageStore{
		db:            db,
		chatListMap:   misc.NewVMap[string, ChatMessage](),
		reactionCache: misc.NewNMap[string, string, []string](),
		pttCache:      make(map[string]pttCacheEntry),
		reactionTimes: make(map[string]int64),
		writeCh:       make(chan writeRequest, 100),
		writerDone:    make(chan struct{}),
	}

	go ms.runWriter()

	err = ms.runSync(func(tx *sql.Tx) error {
		_, err := tx.Exec(query.CreateMessagesTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreateMessageMediaTable)
		if err != nil {
			return err
		}
		// Migrate pre-existing tables. Each column is added by its own Exec with
		// its own duplicate-column check: bundling several ALTERs into one Exec
		// aborts at the first "duplicate column name" error and skips the rest.
		for _, mig := range []string{
			query.AddGifPlaybackColumn,
			query.AddThumbnailColumn,
			query.AddPTTColumn,
			query.AddSecondsColumn,
			query.AddWaveformColumn,
			query.AddFileLengthColumn,
		} {
			if _, aerr := tx.Exec(mig); aerr != nil && !strings.Contains(aerr.Error(), "duplicate column") {
				return aerr
			}
		}
		_, err = tx.Exec(query.CreatePinnedMessagesTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreatePinnedChatsTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreateMutedChatsTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreateArchivedChatsTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreateReactionsTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreateReadReceiptsTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreateMessageReceiptsTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreateCallLogTable)
		if err != nil {
			return err
		}
		// The fork poll schema is authoritative. A database created by upstream
		// has incompatible polls/poll_votes tables, against which the fork's
		// CREATE TABLE IF NOT EXISTS would silently no-op. Detect and move such
		// tables aside BEFORE the fork CREATEs; the data is backfilled from the
		// backups after this transaction commits (backfill uses store methods
		// that start their own write transactions).
		pollsUpstream, votesUpstream, err := pollTablesHaveUpstreamShape(tx)
		if err != nil {
			return err
		}
		if pollsUpstream {
			if _, err := tx.Exec(`ALTER TABLE polls RENAME TO ` + pollsBackupTable); err != nil {
				return err
			}
		}
		if votesUpstream {
			if _, err := tx.Exec(`ALTER TABLE poll_votes RENAME TO ` + votesBackupTable); err != nil {
				return err
			}
			// The fork index must be created fresh on the new fork table.
			if _, err := tx.Exec(`DROP INDEX IF EXISTS idx_poll_votes_poll`); err != nil {
				return err
			}
		}
		_, err = tx.Exec(query.CreatePollsTable)
		if err != nil {
			return err
		}
		_, err = tx.Exec(query.CreatePollVotesTable)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(query.CreateLinkPreviewsTable); err != nil {
			return err
		}
		// Add poster-download key columns to pre-existing link_previews tables.
		for _, mig := range []string{
			query.AddLinkPreviewDirectPath, query.AddLinkPreviewMediaKey,
			query.AddLinkPreviewFileSHA, query.AddLinkPreviewFileEncSHA,
		} {
			if _, aerr := tx.Exec(mig); aerr != nil && !strings.Contains(aerr.Error(), "duplicate column") {
				return aerr
			}
		}
		return nil
	})

	if err != nil {
		_ = ms.Close()
		return nil, err
	}

	// Restore any upstream-shaped poll data the init transaction moved aside,
	// then drop the backups. This is a no-op on fresh/fork-shaped databases.
	if err := ms.maybeBackfillPollTables(); err != nil {
		_ = ms.Close()
		return nil, err
	}

	// Fail fast if the authoritative fork schema is not actually installed:
	// continuing with an upstream-shaped table would corrupt future votes.
	if err := assertPollSchemaShape(ms.db); err != nil {
		_ = ms.Close()
		return nil, err
	}

	// These statements outlive individual write transactions, so prepare them
	// on the database rather than on a transaction (transaction statements are
	// closed on commit and would be re-prepared for every write).
	ms.stmtInsertMessage, err = db.Prepare(query.InsertMessage)
	if err == nil {
		ms.stmtInsertMedia, err = db.Prepare(query.InsertMessageMedia)
	}
	if err == nil {
		ms.stmtUpdateMessage, err = db.Prepare(query.UpdateMessage)
	}
	if err == nil {
		ms.stmtUpdateMedia, err = db.Prepare(query.UpdateMessageMediaByMessageID)
	}

	if err != nil {
		_ = ms.Close()
		return nil, err
	}

	return ms, nil
}

func (ms *MessageStore) runWriter() {
	defer close(ms.writerDone)
	for req := range ms.writeCh {
		func() {
			defer func() {
				if r := recover(); r != nil {
					err := fmt.Errorf("PANIC in message store writer: %v", r)
					log.Println(err)
					if req.done != nil {
						req.done <- err
						close(req.done)
					}
				}
			}()
			tx, err := ms.db.BeginTx(context.Background(), nil)
			if err == nil {
				defer func() { _ = tx.Rollback() }()
				err = req.job(tx)
				if err == nil {
					err = tx.Commit()
				}
			}

			if req.done != nil {
				req.done <- err
				close(req.done)
			} else if err != nil {
				log.Println("asynchronous message-store write failed:", err)
			}
		}()
	}
}

func (ms *MessageStore) runSync(job writeJob) error {
	done := make(chan error, 1)
	if err := ms.enqueueWrite(writeRequest{job: job, done: done}); err != nil {
		return err
	}
	return <-done
}

func (ms *MessageStore) enqueueWrite(req writeRequest) error {
	ms.writeMu.RLock()
	defer ms.writeMu.RUnlock()
	if ms.closed {
		return errors.New("message store is closed")
	}
	ms.writeCh <- req
	return nil
}

// Close drains committed writes, closes prepared statements, and then closes
// the database. Callers must stop the WhatsApp event source before calling it.
func (ms *MessageStore) Close() error {
	ms.writeMu.Lock()
	if ms.closed {
		ms.writeMu.Unlock()
		return nil
	}
	ms.closed = true
	close(ms.writeCh)
	ms.writeMu.Unlock()
	<-ms.writerDone

	var closeErr error
	// Fold the WAL back into the main file on a clean shutdown. This keeps
	// messages.db self-contained across restarts and updates, and avoids
	// leaving a sidecar that a later startup could replay incorrectly.
	if _, err := ms.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		closeErr = errors.Join(closeErr, fmt.Errorf("wal checkpoint: %w", err))
	}
	for _, stmt := range []*sql.Stmt{
		ms.stmtInsertMessage,
		ms.stmtInsertMedia,
		ms.stmtUpdateMessage,
		ms.stmtUpdateMedia,
	} {
		if stmt != nil {
			closeErr = errors.Join(closeErr, stmt.Close())
		}
	}
	return errors.Join(closeErr, ms.db.Close())
}

// openDB opens a connection to messages.db. foreign_keys, busy_timeout and
// synchronous are set per-connection through the DSN (see
// misc.GetSQLiteAddress); journal_mode is a database-level setting, so it only
// needs to be applied once here. The extra PRAGMAs below are kept as a
// belt-and-suspenders measure for the first connection.
func openDB() (*sql.DB, error) {
	db, err := sql.Open("sqlite3", misc.GetSQLiteAddress("messages.db"))
	if err != nil {
		return nil, err
	}

	pragmas := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=NORMAL;`,
		`PRAGMA busy_timeout=5000;`,
		`PRAGMA foreign_keys=ON;`,
	}

	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	return db, nil
}

// UnwrapMessage peels off container messages (ephemeral / view-once /
// device-sent / document-with-caption) to reach the real content. whatsmeow
// does this for live messages, but not for history-sync (ParseWebMessage),
// which otherwise leaves disappearing-message content looking "unsupported".
func UnwrapMessage(m *waE2E.Message) *waE2E.Message {
	for m != nil {
		switch {
		case m.GetEphemeralMessage().GetMessage() != nil:
			m = m.GetEphemeralMessage().GetMessage()
		case m.GetViewOnceMessage().GetMessage() != nil:
			m = m.GetViewOnceMessage().GetMessage()
		case m.GetViewOnceMessageV2().GetMessage() != nil:
			m = m.GetViewOnceMessageV2().GetMessage()
		case m.GetViewOnceMessageV2Extension().GetMessage() != nil:
			m = m.GetViewOnceMessageV2Extension().GetMessage()
		case m.GetDeviceSentMessage().GetMessage() != nil:
			m = m.GetDeviceSentMessage().GetMessage()
		case m.GetDocumentWithCaptionMessage().GetMessage() != nil:
			m = m.GetDocumentWithCaptionMessage().GetMessage()
		default:
			return m
		}
	}
	return m
}

// ExtractMessageText extracts a text representation from a WhatsApp message
func ExtractMessageText(msg *waE2E.Message) string {
	if msg.GetConversation() != "" {
		return msg.GetConversation()
	}
	if msg.GetExtendedTextMessage() != nil {
		return msg.GetExtendedTextMessage().GetText()
	}
	switch {
	case msg.GetImageMessage() != nil:
		return "image"
	case msg.GetVideoMessage() != nil:
		return "video"
	case msg.GetAudioMessage() != nil:
		return "audio"
	case msg.GetDocumentMessage() != nil:
		return "document"
	case msg.GetStickerMessage() != nil:
		return "sticker"
	default:
		if preview, ok := SpecialPreview(msg); ok {
			return preview
		}
		return "message"
	}
}

func updateCanonicalJID(ctx context.Context, js store.LIDStore, jid *types.JID) (changed bool) {
	if jid == nil {
		return
	}
	if jid.ActualAgent() != types.LIDDomain {
		return
	}
	canonicalJID, err := js.GetPNForLID(ctx, *jid)
	if err != nil {
		log.Println("Failed to get PN for LID:", err)
		return
	}
	changed = true
	*jid = canonicalJID
	return
}

// MigrateLIDToPN rewrites stored LID JIDs to their PN equivalents and returns
// the number of message rows actually changed. The call site uses the count so
// a steady-state reconnect stays quiet instead of claiming work was done.
func (ms *MessageStore) MigrateLIDToPN(ctx context.Context, sd store.LIDStore) (int, error) {
	changed := 0
	err := ms.runSync(func(tx *sql.Tx) error {
		rows, err := tx.Query(query.SelectAllMessagesJIDs)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()

		// SelectAllMessagesJIDs only returns LID-domain candidates now. On a
		// steady-state reconnect the scan is empty, so keep the lifecycle logs
		// quiet unless there is actual work to do. The migration itself stays
		// idempotent: running it again with no LID rows changes nothing.
		sawCandidates := false
		defer func() {
			if sawCandidates {
				log.Println("Migration task completed.")
			}
		}()

		stmtUpdate, err := tx.Prepare(query.UpdateMessageJIDs)
		if err != nil {
			return err
		}
		defer func() { _ = stmtUpdate.Close() }()

		var (
			msgID  string
			chat   string
			sender string
			oC, oS string
		)

		for rows.Next() {
			if err := rows.Scan(&msgID, &chat, &sender); err != nil {
				continue
			}
			if !sawCandidates {
				sawCandidates = true
				log.Println("Starting LID to PN migration for messages...")
				log.Println("Fetching LID-domain messages for migration...")
			}

			chatJid, _ := types.ParseJID(chat)
			senderJid, _ := types.ParseJID(sender)

			oC = chatJid.String()
			oS = senderJid.String()

			cc := updateCanonicalJID(ctx, sd, &chatJid)
			sc := updateCanonicalJID(ctx, sd, &senderJid)

			if !cc && !sc {
				continue
			}

			if cc {
				log.Printf("Migrated message %s chat from LID %s to PN %s\n",
					msgID, oC, chatJid.String())
			}
			if sc {
				log.Printf("Migrated message %s sender from LID %s to PN %s\n",
					msgID, oS, senderJid.String())
			}

			_, err = stmtUpdate.Exec(
				chatJid.String(),
				senderJid.String(),
				msgID,
			)

			if err != nil {
				log.Println("Failed to update message during LID to PN migration:", err)
				continue
			}
			changed++
		}

		// Migrate JID columns in all secondary tables (reactions, pins,
		// archives, mutes, read receipts) so LID references don't leak into
		// them and break lookups after a LID->PN relink.
		for _, job := range []struct {
			selectSQL string
			updateSQL string
			column    string
		}{
			{query.SelectDistinctJIDColumnReactionsSender, query.UpdateReactionsSenderJID, "reactions.sender_id"},
			{query.SelectDistinctJIDColumnPinnedMessagesChat, query.UpdatePinnedMessagesChatJID, "pinned_messages.chat_jid"},
			{query.SelectDistinctJIDColumnPinnedMessagesSender, query.UpdatePinnedMessagesSenderJID, "pinned_messages.sender_jid"},
			{query.SelectDistinctJIDColumnPinnedChats, query.UpdatePinnedChatsJID, "pinned_chats.chat_jid"},
			{query.SelectDistinctJIDColumnArchivedChats, query.UpdateArchivedChatsJID, "archived_chats.chat_jid"},
			{query.SelectDistinctJIDColumnMutedChats, query.UpdateMutedChatsJID, "muted_chats.chat_jid"},
			{query.SelectDistinctJIDColumnReadReceipts, query.UpdateReadReceiptsJID, "read_receipts.chat_jid"},
		} {
			if err := migrateJIDColumn(ctx, sd, tx, job.selectSQL, job.updateSQL, job.column); err != nil {
				log.Printf("LID migration failed for %s: %v", job.column, err)
			}
		}

		return nil
	})
	return changed, err
}

// migrateJIDColumn canonicalizes every distinct JID in a table column from LID
// to PN using the whatsmeow LID store, updating rows in place.
func migrateJIDColumn(ctx context.Context, sd store.LIDStore, tx *sql.Tx, selectSQL, updateSQL, column string) error {
	rows, err := tx.Query(selectSQL)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	var raw string
	for rows.Next() {
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		jid, err := types.ParseJID(raw)
		if err != nil {
			continue
		}
		original := jid.String()
		if !updateCanonicalJID(ctx, sd, &jid) {
			continue
		}
		converted := jid.String()
		if converted == original {
			continue
		}
		if _, err := tx.Exec(updateSQL, converted, original); err != nil {
			log.Printf("Failed to migrate %s from %s to %s: %v", column, original, converted, err)
			continue
		}
		log.Printf("Migrated %s from LID %s to PN %s", column, original, converted)
	}
	return rows.Err()
}

// migrateChatlist migrates chatlist entries from LID to PN when a new PN chat is detected
func (ms *MessageStore) migrateChatlist(ctx context.Context, sd store.LIDStore, chat types.JID) {
	if chat.ActualAgent() == types.LIDDomain {
		// not a jid, skip
		return
	}
	if _, ok := ms.chatListMap.Get(chat.User); ok {
		// not a new jid, skip
		return
	}
	// new chat in chatlist
	// check if a corresponding lid exists
	lid, err := sd.GetLIDForPN(ctx, chat)
	if err != nil {
		return
	}
	if lid.User == "" {
		return
	}
	// check if lid has a chatlist entry (means there are messages for this lid chat)
	if _, ok := ms.chatListMap.Get(lid.User); !ok {
		// no messages for this lid chat, nothing to migrate
		return
	}
	// migrate all messages from this lid to pn
	// hack: we won't update the msginfo, just update chat marker in messages for now
	// complete the migrate on next restart when chat != msginfo.chat
	if err := ms.runSync(func(tx *sql.Tx) error {
		_, err := tx.Exec(
			query.UpdateMessagesChat,
			chat.String(),
			lid.String(),
		)
		return err
	}); err != nil {
		log.Printf("Failed to migrate messages.chat marker from LID %s to PN %s: %v\n", lid.String(), chat.String(), err)
		return
	}
	log.Printf("Migrated messages.chat marker from LID %s to PN %s\n", lid.String(), chat.String())

	// delete lid chatlist entry from cache
	ms.chatListMap.Delete(lid.User)
}

// ProcessMessageEvent processes a new message event and stores it in messages.db
func (ms *MessageStore) ProcessMessageEvent(ctx context.Context, sd store.LIDStore, msg *events.Message, parsedHTML string) string {
	ms.migrateChatlist(ctx, sd, msg.Info.Chat)

	updateCanonicalJID(ctx, sd, &msg.Info.Chat)
	updateCanonicalJID(ctx, sd, &msg.Info.Sender)

	// Handle reactions
	if reactionMsg := msg.Message.GetReactionMessage(); reactionMsg != nil {
		targetID := reactionMsg.GetKey().GetID()
		reaction := reactionMsg.GetText()
		senderJID := msg.Info.Sender.String()
		// A reaction carries its own time (SenderTimestampMS), else its
		// message's. Recording it keeps an out-of-order delivery or a history
		// sync from replacing a newer reaction, and the events the api layer
		// emits from this one (which read Info.Timestamp) carry it too.
		at := reactionTime(reactionMsg.GetSenderTimestampMS(), msg.Info.Timestamp)
		msg.Info.Timestamp = at
		err := ms.AddReactionToMessageAt(targetID, reaction, senderJID, unixMS(at))
		if err != nil {
			log.Println("Failed to add reaction:", err)
			return ""
		}
		return targetID
	}

	// Handle message edits
	if protoMsg := msg.Message.GetProtocolMessage(); protoMsg != nil && protoMsg.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT {
		targetID := protoMsg.GetKey().GetID()
		newContent := protoMsg.GetEditedMessage()
		if targetID == "" || newContent == nil {
			return ""
		}

		err := ms.UpdateMessageContent(targetID, newContent, parsedHTML)
		if err != nil {
			log.Println("Failed to update edited message:", err)
			return ""
		}
		return targetID
	}

	// Handle revokes: replace the target's content with a deleted marker.
	if protoMsg := msg.Message.GetProtocolMessage(); protoMsg != nil && protoMsg.GetType() == waE2E.ProtocolMessage_REVOKE {
		targetID := protoMsg.GetKey().GetID()
		if targetID == "" {
			return ""
		}
		if err := ms.MarkMessageDeleted(targetID); err != nil {
			log.Println("Failed to mark message deleted:", err)
			return ""
		}
		return targetID
	}

	// Protocol noise (poll votes, keep-in-chat, remaining protocol messages)
	// must not create visible rows or bump the chat list.
	if ShouldSkipMessage(msg.Message) && msg.Message.GetPinInChatMessage() == nil {
		return ""
	}

	chat := msg.Info.Chat.User

	// Update chatListMap with the new latest message
	var messageText string
	if parsedHTML != "" {
		messageText = parsedHTML
	} else {
		messageText = ExtractMessageText(msg.Message)
	}
	// Sender is the canonical sender JID (resolved by the api layer to a
	// display name for the chat list) plus a flag so the UI can prefix
	// "You: " for own messages. Keep it a JID here so the in-memory cache
	// stays consistent with the rows loaded from messages.db.
	chatMsg := ChatMessage{
		JID:         msg.Info.Chat,
		MessageText: messageText,
		MessageTime: msg.Info.Timestamp.Unix(),
		Sender:      msg.Info.Sender.String(),
		IsFromMe:    msg.Info.IsFromMe,
	}

	// History syncs (especially on-demand backfills) contain old messages and
	// may arrive newest-first. Never let one of those replace a newer chat-list
	// preview that is already cached. The check-and-set holds the map's own
	// mutex (VMap exposes it via GetMapWithMutex) so two concurrent events --
	// e.g. a live message and a backfill -- cannot both read the same stale
	// preview and then let the older one win.
	previewMap, previewMu := ms.chatListMap.GetMapWithMutex()
	previewMu.Lock()
	if current, ok := previewMap[chat]; !ok || chatMsg.MessageTime >= current.MessageTime {
		previewMap[chat] = chatMsg
	}
	previewMu.Unlock()

	err := ms.InsertMessage(&msg.Info, msg.Message, parsedHTML)
	if err != nil {
		log.Println("Failed to insert message:", err)
		return ""
	}
	// History sync lists a message's reactions beside it instead of sending
	// them as events (ParseWebMessage ignores them): merge them, never
	// replacing a newer reaction.
	ms.mergeHistoryReactions(ctx, sd, msg)
	return msg.Info.ID
}

// mergeHistoryReactions applies the reactions listed on a synced message
// (WebMessageInfo.Reactions, which ParseWebMessage does not turn into
// events). Per reactor the listed reaction is applied only when it is not
// older than the one already recorded (live, our own, or from an earlier
// sync), so history never overwrites a newer reaction with an older one.
// Reactions listed for messages that are not stored are skipped, like the
// upstream backend does on ErrNotFound.
func (ms *MessageStore) mergeHistoryReactions(ctx context.Context, sd store.LIDStore, msg *events.Message) {
	web := msg.SourceWebMsg
	if web == nil || len(web.GetReactions()) == 0 {
		return
	}
	for _, r := range web.GetReactions() {
		targetID := r.GetKey().GetID()
		if targetID == "" {
			targetID = msg.Info.ID
		}
		sender := r.GetKey().GetParticipant()
		if r.GetKey().GetFromMe() || sender == "" {
			sender = msg.Info.Sender.String()
		}
		jid, err := types.ParseJID(sender)
		if err != nil {
			continue
		}
		jid = jid.ToNonAD()
		updateCanonicalJID(ctx, sd, &jid)
		at := r.GetSenderTimestampMS()
		if ms.coversReactionTime(reactionTimeKey(targetID, jid.String()), at) {
			continue // a live (or our own) reaction as new or newer is stored
		}
		var exists int
		if ms.db.QueryRow(`SELECT 1 FROM messages WHERE message_id = ?`, targetID).Scan(&exists) != nil {
			continue
		}
		if err := ms.AddReactionToMessageAt(targetID, r.GetText(), jid.String(), at); err != nil {
			log.Println("Failed to add history reaction:", err)
		}
	}
}

// InsertMessage inserts a new message into messages.db
func (ms *MessageStore) InsertMessage(info *types.MessageInfo, msg *waE2E.Message, parsedHTML string) error {
	msg = UnwrapMessage(msg)
	var (
		text, fileName, replyToMessageID string
		forwarded                        = false
		emc                              wa.ExtendedMediaContent
		mediaType                        mtypes.MediaType
		width, height                    int
	)

	var messageType mtypes.MessageType

	// todo: add a flush system on pin expiry
	switch {
	case msg.PinInChatMessage != nil && msg.PinInChatMessage.Key != nil:
		pin := msg.PinInChatMessage
		switch *pin.Type {
		case waE2E.PinInChatMessage_PIN_FOR_ALL:
			var dur uint32
			if msg.GetMessageContextInfo() != nil {
				dur = *msg.GetMessageContextInfo().MessageAddOnDurationInSecs
			}
			err := ms.runSync(func(tx *sql.Tx) error {
				_, err := tx.Exec(query.InsertPinnedMessages, pin.Key.ID, info.Chat.String(), info.Sender.String(), info.Timestamp.Unix(), dur)
				return err
			})
			if err != nil {
				return err
			}
		case waE2E.PinInChatMessage_UNPIN_FOR_ALL:
			// do not process the message further
			return ms.runSync(func(tx *sql.Tx) error {
				_, err := tx.Exec(query.DeletePinnedMessageByMessageId, pin.Key.ID)
				return err
			})
		default:
			log.Println("unknown pin type", pin.Type, "in message:", msg)
		}
		messageType = mtypes.MessageTypeMessagePinned
	default:
		messageType = mtypes.MessageTypeNormal
	}

	text, fileName, replyToMessageID, forwarded, emc, mediaType, width, height = extractMessageContent(msg)

	// Optional media metadata must be bound as SQL NULL when the underlying
	// protobuf field is absent. A Go zero value (false/0) would be bound as a
	// real 0/false, and the COALESCE clauses in InsertMessageMedia would then
	// overwrite metadata already cached for the row during a re-sync.
	var (
		gifPlayback sql.NullBool
		ptt         sql.NullBool
		seconds     sql.NullInt64
		fileLength  sql.NullInt64
	)
	// gifPlayback marks a video that should loop like a GIF.
	if v := msg.GetVideoMessage(); v != nil && v.GifPlayback != nil {
		gifPlayback = sql.NullBool{Bool: v.GetGifPlayback(), Valid: true}
	}
	// PTA (Push-to-Audio / voice note) fields.
	if a := msg.GetAudioMessage(); a != nil {
		if a.PTT != nil {
			ptt = sql.NullBool{Bool: a.GetPTT(), Valid: true}
		}
		if a.Seconds != nil {
			seconds = sql.NullInt64{Int64: int64(a.GetSeconds()), Valid: true}
		}
	}
	// A nil waveform slice binds as SQL NULL, which COALESCE preserves.
	waveform := msg.GetAudioMessage().GetWaveform()
	if fl, ok := getFileLength(msg); ok {
		fileLength = sql.NullInt64{Int64: fl, Valid: true}
	}

	// Embedded preview thumbnail (WhatsApp ships a small JPEG in the message) so
	// videos show a preview + play button in the list without downloading them.
	var thumbnail []byte
	if v := msg.GetVideoMessage(); v != nil {
		thumbnail = v.GetJPEGThumbnail()
	} else if p := msg.GetPtvMessage(); p != nil {
		thumbnail = p.GetJPEGThumbnail()
	} else if i := msg.GetImageMessage(); i != nil {
		thumbnail = i.GetJPEGThumbnail()
	}

	// Link preview (title/description/thumbnail) from a text message with a URL.
	// The poster image is usually a downloadable reference rather than embedded,
	// so keep its keys to fetch it lazily later.
	var lpURL, lpTitle, lpDesc, lpDirectPath string
	var lpThumb, lpMediaKey, lpFileSHA, lpFileEncSHA []byte
	if etm := msg.GetExtendedTextMessage(); etm != nil && (etm.GetTitle() != "" || len(etm.GetJPEGThumbnail()) > 0 || etm.GetThumbnailDirectPath() != "") {
		lpURL = etm.GetMatchedText()
		lpTitle = etm.GetTitle()
		lpDesc = etm.GetDescription()
		lpThumb = etm.GetJPEGThumbnail()
		lpDirectPath = etm.GetThumbnailDirectPath()
		lpMediaKey = etm.GetMediaKey()
		lpFileSHA = etm.GetThumbnailSHA256()
		lpFileEncSHA = etm.GetThumbnailEncSHA256()
	}
	hasPreview := lpTitle != "" || len(lpThumb) > 0 || lpDirectPath != ""

	if parsedHTML != "" {
		text = parsedHTML
	}

	// Message types with no plain-text body (polls, locations, contacts,
	// invites, events…) render as prebuilt HTML cards.
	if text == "" && emc == nil {
		if special, ok := DescribeSpecialMessage(msg); ok {
			text = special
		}
	}

	err := ms.runSync(func(tx *sql.Tx) error {
		_, err := tx.Stmt(ms.stmtInsertMessage).Exec(
			info.ID,
			info.Chat.String(),
			info.Sender.String(),
			info.Timestamp.Unix(),
			info.IsFromMe,
			text,
			emc != nil,
			replyToMessageID,
			false,
			forwarded,
			messageType,
		)
		if err != nil {
			return err
		}
		if hasPreview {
			if _, perr := tx.Exec(query.InsertLinkPreview, info.ID, lpURL, lpTitle, lpDesc, lpThumb,
				lpDirectPath, lpMediaKey, lpFileSHA, lpFileEncSHA); perr != nil {
				return perr
			}
		}
		// no media to process
		if emc == nil {
			return nil
		}
		_, err = tx.Stmt(ms.stmtInsertMedia).Exec(
			info.ID,
			mediaType,
			emc.GetURL(),
			emc.GetMimetype(),
			emc.GetDirectPath(),
			emc.GetMediaKey(),
			emc.GetFileSHA256(),
			emc.GetFileEncSHA256(),
			width, height,
			fileName,
			gifPlayback,
			thumbnail,
			ptt,
			seconds,
			waveform,
			fileLength,
		)
		if err != nil {
			return err
		}
		// Also cache PTT data in-memory for immediate use by the frontend.
		ms.CachePTT(info.ID, ptt.Bool, uint32(seconds.Int64), waveform)
		return nil
	})
	if err != nil {
		return err
	}

	// Remember poll question + options so incoming votes (which carry only
	// SHA-256 hashes of option names) can be mapped back to option indices.
	if poll := PollCreation(msg); poll != nil {
		opts := make([]string, 0, len(poll.GetOptions()))
		for _, o := range poll.GetOptions() {
			opts = append(opts, o.GetOptionName())
		}
		if perr := ms.SavePollMetadata(info.Chat.String(), info.ID, poll.GetName(), opts); perr != nil {
			log.Println("Failed to save poll metadata:", perr)
		}
	}
	return nil
}

// InsertSystemMessage inserts a system-generated status message (e.g. "X joined
// the group") into the messages table so it appears in the chat history as a
// user‑facing line item. The text is passed through StripHTML so remote-
// controlled values that flow into these messages (contact names, push names)
// can never smuggle HTML/script into the UI.
func (ms *MessageStore) InsertSystemMessage(chatJID, messageID, text string, timestamp int64) error {
	text = markdown.StripHTML(text)
	if err := ms.runSync(func(tx *sql.Tx) error {
		_, err := tx.Stmt(ms.stmtInsertMessage).Exec(
			messageID,
			chatJID,
			"", // sender_jid – empty for system
			timestamp,
			false, // is_from_me
			text,  // text — starts with "[system]" for frontend detection
			false, // has_media
			"",    // reply_to_message_id
			false, // edited
			false, // forwarded
			0,     // type – MediaTypeNone
		)
		return err
	}); err != nil {
		return err
	}
	// A system line becomes the chat preview (group events, security-code
	// changes, etc.), so drop the cached row before the UI refresh runs.
	ms.invalidateChatListCacheForMessage(messageID)
	return nil
}

// invalidateChatListCacheForMessage drops the per-chat preview cache entry for
// the chat owning messageID so the next GetChatList recomputes it from the DB.
// Both edits (D-AUD-005c) and deletes change the cached preview text.
func (ms *MessageStore) invalidateChatListCacheForMessage(messageID string) {
	var chatJID string
	if err := ms.db.QueryRow(`SELECT chat_jid FROM messages WHERE message_id = ?`, messageID).Scan(&chatJID); err != nil {
		return
	}
	jid, err := types.ParseJID(chatJID)
	if err != nil {
		return
	}
	ms.chatListMap.Delete(jid.User)
}

// UpdateMessageContent updates an existing message's content
func (ms *MessageStore) UpdateMessageContent(messageID string, content *waE2E.Message, parsedHTML string) error {

	var (
		text, fileName string
		emc            wa.ExtendedMediaContent
		mediaType      mtypes.MediaType
		width, height  int
	)

	text, fileName, _, _, emc, mediaType, width, height = extractMessageContent(content)

	if text == "" {
		return nil
	}

	if parsedHTML != "" {
		text = parsedHTML
	}

	err := ms.runSync(func(tx *sql.Tx) error {
		_, err := tx.Stmt(ms.stmtUpdateMessage).Exec(
			text,
			messageID,
		)
		if err != nil {
			return err
		}
		// no media to process
		if emc == nil {
			return nil
		}

		_, err = tx.Stmt(ms.stmtUpdateMedia).Exec(
			mediaType,
			emc.GetURL(),
			emc.GetMimetype(),
			emc.GetDirectPath(),
			emc.GetMediaKey(),
			emc.GetFileSHA256(),
			emc.GetFileEncSHA256(),
			width, height,
			fileName,
			messageID,
		)
		return err
	})
	if err != nil {
		return err
	}
	ms.invalidateChatListCacheForMessage(messageID)
	return nil
}

// IsOptimisticMessageID reports whether id is a client-generated optimistic
// ("pending") message ID. The frontend creates these locally (temp-<ts>-<rand>)
// and they never exist in messages.db: the real WhatsApp ID replaces them once
// the send is confirmed via the clientTempId on wa:new_message. A store lookup
// with such an ID is therefore an expected miss, not an error condition to log.
func IsOptimisticMessageID(id string) bool {
	return strings.HasPrefix(id, "temp-")
}

// ErrOptimisticMessage is returned by message lookups given a client-side
// optimistic ID. It is a typed, expected "not persisted yet" result: callers
// should skip the ID silently, and the store never logs it as an error.
var ErrOptimisticMessage = errors.New("optimistic message is not persisted")

// GetMessageWithMedia returns a message with its raw protobuf content for media download
func (ms *MessageStore) GetMessageWithMedia(chatJID string, messageID string) (*ExtendedMessage, error) {
	// An optimistic ID has no row by design. Return a typed sentinel without a
	// DB round-trip and without the INFO log below; real missing rows and real
	// DB failures still return/log their underlying error unchanged.
	if IsOptimisticMessageID(messageID) {
		return nil, ErrOptimisticMessage
	}
	var (
		sender    string
		timestamp int64
		isFromMe  bool
		text      sql.NullString
		hasMedia  bool
		replyTo   sql.NullString
		edited    bool
		forwarded bool
	)

	err := ms.db.QueryRow(query.SelectMessageByChatAndID, chatJID, messageID).Scan(
		&sender,
		&timestamp,
		&isFromMe,
		&text,
		&hasMedia,
		&replyTo,
		&edited,
		&forwarded,
	)

	if err != nil {
		log.Println("GetMessageWithMedia error:", err)
		return nil, err
	}

	chatParsed, _ := types.ParseJID(chatJID)
	senderParsed, _ := types.ParseJID(sender)

	var media *wa.Media

	if hasMedia {
		var (
			mediaType     int
			url           sql.NullString
			mimetype      sql.NullString
			directPath    sql.NullString
			fileName      sql.NullString
			mediaKey      []byte
			fileSHA256    []byte
			fileEncSHA256 []byte
			width, height int
			fileLength    int64
		)
		err = ms.db.QueryRow(query.SelectMessageMediaByMessageID, messageID).Scan(
			&mediaType,
			&url,
			&mimetype,
			&directPath,
			&mediaKey,
			&fileSHA256,
			&fileEncSHA256,
			&width,
			&height,
			&fileName,
			&fileLength,
		)
		if err != nil {
			log.Println("GetMessageWithMedia media query error:", err)
			return nil, err
		}
		media = wa.NewMedia(
			directPath.String,
			mediaKey, fileSHA256, fileEncSHA256,
			url.String,
			mimetype.String,
			width, height,
			mtypes.MediaType(mediaType),
			fileName.String,
		)
		media.SetFileLength(fileLength)
	}

	return &ExtendedMessage{
		Info: types.MessageInfo{
			ID:        messageID,
			Timestamp: time.Unix(timestamp, 0),
			MessageSource: types.MessageSource{
				Chat:     chatParsed,
				Sender:   senderParsed,
				IsFromMe: isFromMe,
			},
		},
		Text:             text.String,
		ReplyToMessageID: replyTo.String,
		Media:            media,
		Edited:           edited,
		Forwarded:        forwarded,
	}, nil
}

// GetMessageWithMediaByID returns a message with its raw protobuf content for media download
func (ms *MessageStore) GetMessageWithMediaByID(messageID string) (*ExtendedMessage, error) {
	if IsOptimisticMessageID(messageID) {
		return nil, ErrOptimisticMessage
	}
	var (
		chat      string
		sender    string
		timestamp int64
		isFromMe  bool
		text      sql.NullString
		hasMedia  bool
		replyTo   sql.NullString
		edited    bool
		forwarded bool
	)

	err := ms.db.QueryRow(query.SelectMessageByID, messageID).Scan(
		&chat,
		&sender,
		&timestamp,
		&isFromMe,
		&text,
		&hasMedia,
		&replyTo,
		&edited,
		&forwarded,
	)

	if err != nil {
		return nil, err
	}

	chatParsed, _ := types.ParseJID(chat)
	senderParsed, _ := types.ParseJID(sender)

	var media *wa.Media

	if hasMedia {
		var (
			mediaType     int
			url           sql.NullString
			mimetype      sql.NullString
			directPath    sql.NullString
			fileName      sql.NullString
			mediaKey      []byte
			fileSHA256    []byte
			fileEncSHA256 []byte
			width, height int
			fileLength    int64
		)
		err = ms.db.QueryRow(query.SelectMessageMediaByMessageID, messageID).Scan(
			&mediaType,
			&url,
			&mimetype,
			&directPath,
			&mediaKey,
			&fileSHA256,
			&fileEncSHA256,
			&width,
			&height,
			&fileName,
			&fileLength,
		)
		if err != nil {
			return nil, err
		}
		media = wa.NewMedia(
			directPath.String,
			mediaKey, fileSHA256, fileEncSHA256,
			url.String,
			mimetype.String,
			width, height,
			mtypes.MediaType(mediaType),
			fileName.String,
		)
		media.SetFileLength(fileLength)
	}

	return &ExtendedMessage{
		Info: types.MessageInfo{
			ID:        messageID,
			Timestamp: time.Unix(timestamp, 0),
			MessageSource: types.MessageSource{
				Chat:     chatParsed,
				Sender:   senderParsed,
				IsFromMe: isFromMe,
			},
		},
		Text:             text.String,
		ReplyToMessageID: replyTo.String,
		Media:            media,
		Edited:           edited,
		Forwarded:        forwarded,
	}, nil
}

// GetChatList returns the chat list from messages.db
// GetChatList returns the regular chat list (channels/broadcast excluded).
func (ms *MessageStore) GetChatList() []ChatMessage {
	return ms.chatListFromQuery(query.SelectDecodedChatList)
}

// GetChannelList returns only Channel (newsletter) feeds.
func (ms *MessageStore) GetChannelList() []ChatMessage {
	return ms.chatListFromQuery(query.SelectDecodedChannelList)
}

func (ms *MessageStore) chatListFromQuery(q string) []ChatMessage {
	rows, err := ms.db.Query(q)
	if err != nil {
		log.Println("Failed to query chat list:", err)
		return []ChatMessage{}
	}
	defer func() { _ = rows.Close() }()

	var chatList []ChatMessage

	for rows.Next() {
		var (
			messageID string
			chatJID   string
			senderJID string
			timestamp int64
			isFromMe  bool
			msgType   sql.NullInt32
			text      sql.NullString
			replyTo   sql.NullString
			fileName  sql.NullString
			edited    bool
			forwarded bool
		)

		if err := rows.Scan(
			&messageID,
			&chatJID,
			&senderJID,
			&timestamp,
			&isFromMe,
			&text,
			&replyTo,
			&edited,
			&forwarded,
			&msgType,
			&fileName,
		); err != nil {
			log.Println("Failed to scan chat list row:", err)
			continue
		}

		jid, err := types.ParseJID(chatJID)
		if err != nil {
			continue
		}

		// Check per-chat cache first
		if cachedChat, ok := ms.chatListMap.Get(jid.User); ok {
			chatList = append(chatList, cachedChat)
			continue
		}

		var messageText string
		if text.Valid {
			messageText = text.String
		}

		chatMsg := ChatMessage{
			JID:         jid,
			MessageText: messageText,
			MessageTime: timestamp,
			Sender:      senderJID,
			IsFromMe:    isFromMe,
		}

		// Cache per-chat entry
		ms.chatListMap.Set(jid.User, chatMsg)
		chatList = append(chatList, chatMsg)
	}
	return chatList
}

// GetReactionsByMessageID returns all reactions for a message
func (ms *MessageStore) GetReactionsByMessageID(messageID string) ([]Reaction, error) {
	underlying, mu := ms.reactionCache.GetMapWithMutex()
	mu.RLock()
	cached, ok := underlying[messageID]
	mu.RUnlock()
	if ok {
		var reactions []Reaction
		for emoji, senders := range cached {
			for _, sender := range senders {
				reactions = append(reactions, Reaction{
					MessageID: messageID,
					SenderID:  sender,
					Emoji:     emoji,
				})
			}
		}
		return reactions, nil
	}

	rows, err := ms.db.Query(query.SelectReactionsByMessageID, messageID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var reactions []Reaction
	cacheMap := make(map[string][]string)
	for rows.Next() {
		var reaction Reaction
		err := rows.Scan(&reaction.ID, &reaction.MessageID, &reaction.SenderID, &reaction.Emoji)
		if err != nil {
			return nil, err
		}
		reactions = append(reactions, reaction)
		cacheMap[reaction.Emoji] = append(cacheMap[reaction.Emoji], reaction.SenderID)
	}

	underlying, mu = ms.reactionCache.GetMapWithMutex()
	mu.Lock()
	underlying[messageID] = cacheMap
	ms.trimReactionCacheLocked(underlying)
	mu.Unlock()
	return reactions, nil
}

// AddReactionToMessage adds or removes a reaction to/from a message
func (ms *MessageStore) AddReactionToMessage(targetID, reaction, senderJID string) error {
	return ms.AddReactionToMessageAt(targetID, reaction, senderJID, 0)
}

// AddReactionToMessageAt is AddReactionToMessage for a reaction made at Unix
// milliseconds at (0 = unknown). One older than the reaction already recorded
// for the same sender and message is ignored: reactions can be delivered out
// of order or replayed by history sync.
func (ms *MessageStore) AddReactionToMessageAt(targetID, reaction, senderJID string, at int64) error {
	return ms.addReactionAt(targetID, reaction, senderJID, at, false)
}

// AddOwnReactionToMessage stores our own reaction made at Unix milliseconds at
// (0 = unknown). Our own reactions are authoritative: one is never refused for
// being older than a recorded reaction (a skewed history time cannot undo it),
// and its time is recorded after the write so history cannot overwrite it.
func (ms *MessageStore) AddOwnReactionToMessage(targetID, reaction, senderJID string, at int64) error {
	return ms.addReactionAt(targetID, reaction, senderJID, at, true)
}

// addReactionAt applies a reaction at at, guarded by its recorded time.
func (ms *MessageStore) addReactionAt(targetID, reaction, senderJID string, at int64, own bool) error {
	key := reactionTimeKey(targetID, senderJID)
	// Hold the guard for the whole apply: the time is recorded only after the
	// row is written, so a failed write never burns it, and a racing writer
	// cannot slip an older reaction in between a newer write and its record.
	// Reactions are rare, so serializing them here is cheap and keeps the
	// stored row and the guard exactly in step.
	ms.reactionTimesMu.Lock()
	defer ms.reactionTimesMu.Unlock()
	if at > 0 && !own {
		if prev, ok := ms.reactionTimes[key]; ok && at < prev {
			return nil
		}
	}
	if err := ms.applyReaction(targetID, reaction, senderJID); err != nil {
		return err
	}
	if at > 0 {
		if prev, ok := ms.reactionTimes[key]; own && ok && at < prev {
			at = prev // our own reaction never lowers the recorded time
		}
		ms.setReactionTimeLocked(key, at)
	}
	return nil
}

// applyReaction writes or removes the reaction row and mirrors the change in
// the reaction cache.
func (ms *MessageStore) applyReaction(targetID, reaction, senderJID string) error {
	// If reaction is empty, remove all reactions from this sender for this message
	if reaction == "" {
		err := ms.runSync(func(tx *sql.Tx) error {
			_, err := tx.Exec(`DELETE FROM reactions WHERE message_id = ? AND sender_id = ?`, targetID, senderJID)
			return err
		})
		if err != nil {
			return err
		}
		// Update cache: remove senderJID from all emojis for targetID
		underlying, mu := ms.reactionCache.GetMapWithMutex()
		mu.Lock()
		if inner, ok := underlying[targetID]; ok {
			for emoji, senders := range inner {
				newSenders := make([]string, 0, len(senders))
				for _, s := range senders {
					if s != senderJID {
						newSenders = append(newSenders, s)
					}
				}
				if len(newSenders) == 0 {
					delete(inner, emoji)
				} else {
					inner[emoji] = newSenders
				}
			}
			if len(inner) == 0 {
				delete(underlying, targetID)
			}
		}
		mu.Unlock()
		return nil
	}

	err := ms.runSync(func(tx *sql.Tx) error {
		// Delete any existing reaction from this sender for this message
		_, err := tx.Exec(query.DeleteReactionsByMessageIDAndSenderID, targetID, senderJID)
		if err != nil {
			return err
		}

		// Insert the new reaction
		_, err = tx.Exec(query.InsertReaction, targetID, senderJID, reaction)
		return err
	})
	if err != nil {
		return err
	}
	// Update cache: remove sender from all emojis, then add to new emoji
	underlying, mu := ms.reactionCache.GetMapWithMutex()
	mu.Lock()
	inner := underlying[targetID]
	if inner == nil {
		inner = make(map[string][]string)
		underlying[targetID] = inner
	}
	ms.trimReactionCacheLocked(underlying)
	// Remove from all
	for emoji, senders := range inner {
		newSenders := make([]string, 0, len(senders))
		for _, s := range senders {
			if s != senderJID {
				newSenders = append(newSenders, s)
			}
		}
		if len(newSenders) == 0 {
			delete(inner, emoji)
		} else {
			inner[emoji] = newSenders
		}
	}
	// Add to new emoji
	inner[reaction] = append(inner[reaction], senderJID)
	mu.Unlock()
	return nil
}

// maxReactionTimes bounds the remembered (message, sender) reaction times;
// like the reaction cache, half are dropped when it is full. Forgetting a time
// can only let an old replay through, never lose a stored reaction.
const maxReactionTimes = 4096

// reactionTimeKey identifies one reactor's reaction to one message.
func reactionTimeKey(messageID, senderID string) string {
	return messageID + "\x00" + senderID
}

// reactionTime is when a reaction listed at ms was made: its own
// SenderTimestampMS, else the time of the message carrying it.
func reactionTime(ms int64, carried time.Time) time.Time {
	if ms > 0 {
		return time.UnixMilli(ms)
	}
	return carried
}

// unixMS is t in Unix milliseconds; 0 for the zero time (never negative).
func unixMS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// coversReactionTime reports whether the reaction recorded for key is as new
// as at or newer (any recorded reaction covers an unknown time 0): history
// must not overwrite it. It records nothing.
func (ms *MessageStore) coversReactionTime(key string, at int64) bool {
	ms.reactionTimesMu.Lock()
	defer ms.reactionTimesMu.Unlock()
	prev, ok := ms.reactionTimes[key]
	return ok && prev >= at
}

// setReactionTimeLocked stores at under key, dropping half of the entries when
// the map is full. Caller holds reactionTimesMu.
func (ms *MessageStore) setReactionTimeLocked(key string, at int64) {
	if ms.reactionTimes == nil {
		ms.reactionTimes = make(map[string]int64)
	}
	if _, ok := ms.reactionTimes[key]; !ok && len(ms.reactionTimes) >= maxReactionTimes {
		for k := range ms.reactionTimes {
			delete(ms.reactionTimes, k)
			if len(ms.reactionTimes) <= maxReactionTimes/2 {
				break
			}
		}
	}
	ms.reactionTimes[key] = at
}

// extractMessageContent extracts text, reply info, and media from a WhatsApp message
func extractMessageContent(msg *waE2E.Message) (text, fileName, replyToMessageID string, forwarded bool, emc wa.ExtendedMediaContent, mediaType mtypes.MediaType, width, height int) {
	switch {
	case msg.GetConversation() != "":
		text = msg.GetConversation()
	case msg.GetExtendedTextMessage() != nil:
		contextInfo := msg.GetExtendedTextMessage().GetContextInfo()
		text = msg.GetExtendedTextMessage().GetText()
		replyToMessageID = contextInfo.GetStanzaID()
		forwarded = contextInfo.GetIsForwarded()
	}

	switch {
	case msg.GetImageMessage() != nil:
		emc = msg.GetImageMessage()
		text = msg.GetImageMessage().GetCaption()
		width = int(msg.GetImageMessage().GetWidth())
		height = int(msg.GetImageMessage().GetHeight())
		mediaType = mtypes.MediaTypeImage
		if contextInfo := msg.GetImageMessage().GetContextInfo(); contextInfo != nil {
			replyToMessageID = contextInfo.GetStanzaID()
			forwarded = contextInfo.GetIsForwarded()
		}
	case msg.GetVideoMessage() != nil:
		emc = msg.GetVideoMessage()
		text = msg.GetVideoMessage().GetCaption()
		width = int(msg.GetVideoMessage().GetWidth())
		height = int(msg.GetVideoMessage().GetHeight())
		mediaType = mtypes.MediaTypeVideo
		if contextInfo := msg.GetVideoMessage().GetContextInfo(); contextInfo != nil {
			replyToMessageID = contextInfo.GetStanzaID()
			forwarded = contextInfo.GetIsForwarded()
		}
	case msg.GetDocumentMessage() != nil:
		emc = msg.GetDocumentMessage()
		text = msg.GetDocumentMessage().GetCaption()
		fileName = msg.GetDocumentMessage().GetFileName()
		mediaType = mtypes.MediaTypeDocument
		if contextInfo := msg.GetDocumentMessage().GetContextInfo(); contextInfo != nil {
			replyToMessageID = contextInfo.GetStanzaID()
			forwarded = contextInfo.GetIsForwarded()
		}
	case msg.GetAudioMessage() != nil:
		emc = msg.GetAudioMessage()
		mediaType = mtypes.MediaTypeAudio
		if contextInfo := msg.GetAudioMessage().GetContextInfo(); contextInfo != nil {
			replyToMessageID = contextInfo.GetStanzaID()
			forwarded = contextInfo.GetIsForwarded()
		}
	case msg.GetPtvMessage() != nil:
		// Round video notes are plain VideoMessages in a different envelope.
		emc = msg.GetPtvMessage()
		width = int(msg.GetPtvMessage().GetWidth())
		height = int(msg.GetPtvMessage().GetHeight())
		mediaType = mtypes.MediaTypeVideo
		if contextInfo := msg.GetPtvMessage().GetContextInfo(); contextInfo != nil {
			replyToMessageID = contextInfo.GetStanzaID()
			forwarded = contextInfo.GetIsForwarded()
		}
	case msg.GetStickerMessage() != nil:
		emc = msg.GetStickerMessage()
		mediaType = mtypes.MediaTypeSticker
		width = int(msg.GetStickerMessage().GetWidth())
		height = int(msg.GetStickerMessage().GetHeight())
		if contextInfo := msg.GetStickerMessage().GetContextInfo(); contextInfo != nil {
			replyToMessageID = contextInfo.GetStanzaID()
			forwarded = contextInfo.GetIsForwarded()
		}
	default:
		if text == "" {
			return
		}
	}

	return
}

// getFileLength returns the decrypted size WhatsApp reports for a media
// message and whether the field was actually present. The boolean lets the
// caller bind an absent value as SQL NULL (so a re-sync cannot overwrite a
// cached file_length with 0); it is used to display accurate download progress.
func getFileLength(msg *waE2E.Message) (int64, bool) {
	toInt64 := func(v uint64) (int64, bool) {
		if v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	}
	var fileLength *uint64
	switch {
	case msg.GetImageMessage() != nil:
		fileLength = msg.GetImageMessage().FileLength
	case msg.GetVideoMessage() != nil:
		fileLength = msg.GetVideoMessage().FileLength
	case msg.GetDocumentMessage() != nil:
		fileLength = msg.GetDocumentMessage().FileLength
	case msg.GetAudioMessage() != nil:
		fileLength = msg.GetAudioMessage().FileLength
	case msg.GetPtvMessage() != nil:
		fileLength = msg.GetPtvMessage().FileLength
	case msg.GetStickerMessage() != nil:
		fileLength = msg.GetStickerMessage().FileLength
	}
	if fileLength == nil {
		return 0, false
	}
	return toInt64(*fileLength)
}

type decodedPageRow struct {
	message     DecodedMessage
	text        string
	fileName    string
	width       int
	height      int
	gif         bool
	linkPreview *DecodedLinkPreview
}

type quotedContent struct {
	sender  string
	content *DecodedMessageContent
}

// GetOldestMessageInfo returns the oldest locally stored message in a chat.
// It is the anchor for on-demand history backfill: the primary device sends
// messages immediately BEFORE the given message, so the newest message would
// just re-fetch history we already have.
func (ms *MessageStore) GetOldestMessageInfo(chatJID string) (types.MessageInfo, error) {
	var (
		id       string
		isFromMe bool
		unixSec  int64
	)
	err := ms.db.QueryRow(query.SelectOldestMessageInfoByChat, chatJID).
		Scan(&id, &isFromMe, &unixSec)
	if err != nil {
		return types.MessageInfo{}, err
	}
	jid, err := types.ParseJID(chatJID)
	if err != nil {
		return types.MessageInfo{}, err
	}
	return types.MessageInfo{
		ID:        types.MessageID(id),
		Chat:      jid,
		IsFromMe:  isFromMe,
		Timestamp: time.Unix(unixSec, 0),
	}, nil
}

// GetDecodedMessagesPaged returns a stable page of decoded messages. The
// timestamp and message ID form a compound cursor, so messages that share the
// same second cannot fall between pages.
func (ms *MessageStore) GetDecodedMessagesPaged(chatJID string, beforeTimestamp int64, beforeMessageID string, limit int) ([]DecodedMessage, error) {
	var rows *sql.Rows
	var err error

	if beforeTimestamp == 0 {
		rows, err = ms.db.Query(query.SelectLatestMessagesByChat, chatJID, limit)
	} else {
		rows, err = ms.db.Query(
			query.SelectMessagesByChatBeforeCursor,
			chatJID,
			beforeTimestamp,
			beforeTimestamp,
			beforeMessageID,
			limit,
		)
	}

	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	page := make([]decodedPageRow, 0, limit)

	for rows.Next() {
		var (
			msgID              string
			chatJIDRow         string
			senderJID          string
			timestamp          int64
			isFromMe           bool
			text               sql.NullString
			replyTo            sql.NullString
			edited, forwarded  bool
			msgType            sql.NullInt32
			fileName           sql.NullString
			width, height      sql.NullInt64
			gif                sql.NullBool
			previewURL         sql.NullString
			previewTitle       sql.NullString
			previewDescription sql.NullString
			previewHasPoster   sql.NullBool
		)

		err := rows.Scan(
			&msgID,
			&chatJIDRow,
			&senderJID,
			&timestamp,
			&isFromMe,
			&text,
			&replyTo,
			&edited,
			&forwarded,
			&msgType,
			&fileName,
			&width,
			&height,
			&gif,
			&previewURL,
			&previewTitle,
			&previewDescription,
			&previewHasPoster,
		)
		if err != nil {
			return nil, err
		}

		var linkPreview *DecodedLinkPreview
		if previewURL.Valid || previewTitle.Valid || previewDescription.Valid || previewHasPoster.Bool {
			linkPreview = &DecodedLinkPreview{
				URL: previewURL.String, Title: previewTitle.String,
				Description: previewDescription.String, HasPoster: previewHasPoster.Bool,
			}
		}
		page = append(page, decodedPageRow{
			message: DecodedMessage{
				Type:             mtypes.MediaType(msgType.Int32),
				ReplyToMessageID: replyTo.String,
				Edited:           edited,
				Forwarded:        forwarded,
				Info: DecodedMessageInfo{
					ID:        msgID,
					Timestamp: time.Unix(timestamp, 0).Format(time.RFC3339),
					IsFromMe:  isFromMe,
					PushName:  "",
					Sender:    senderJID,
					Chat:      chatJIDRow,
				},
			},
			text:        text.String,
			fileName:    fileName.String,
			width:       int(width.Int64),
			height:      int(height.Int64),
			gif:         gif.Bool,
			linkPreview: linkPreview,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	messageIDs := make([]string, 0, len(page))
	quotedIDs := make([]string, 0, len(page))
	for i := range page {
		messageIDs = append(messageIDs, page[i].message.Info.ID)
		if page[i].message.ReplyToMessageID != "" {
			quotedIDs = append(quotedIDs, page[i].message.ReplyToMessageID)
		}
	}

	reactions, err := ms.loadReactionsByMessageIDs(messageIDs)
	if err != nil {
		return nil, err
	}
	quoted, err := ms.loadQuotedContents(quotedIDs)
	if err != nil {
		return nil, err
	}

	messages := make([]DecodedMessage, 0, len(page))
	for i := range page {
		item := &page[i]
		item.message.Reactions = reactions[item.message.Info.ID]
		item.message.LinkPreview = item.linkPreview

		var contextInfo *ContextInfo
		if replyID := item.message.ReplyToMessageID; replyID != "" {
			contextInfo = &ContextInfo{StanzaID: replyID}
			if quote, ok := quoted[replyID]; ok {
				contextInfo.Participant = quote.sender
				contextInfo.QuotedMessage = quote.content
			}
		}
		item.message.Content = buildDecodedContentValues(
			item.text,
			item.fileName,
			item.message.Type,
			item.width,
			item.height,
			item.gif,
			contextInfo,
		)
		ms.applyPTT(item.message.Info.ID, item.message.Content)
		messages = append(messages, item.message)
	}

	return messages, nil
}

func placeholders(ids []string) (string, []any) {
	marks := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args[i] = id
	}
	return strings.Join(marks, ","), args
}

func (ms *MessageStore) loadReactionsByMessageIDs(messageIDs []string) (map[string][]Reaction, error) {
	result := make(map[string][]Reaction, len(messageIDs))
	if len(messageIDs) == 0 {
		return result, nil
	}
	marks, args := placeholders(messageIDs)
	rows, err := ms.db.Query(query.SelectReactionsByMessageIDsPrefix+marks+") ORDER BY id ASC", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var reaction Reaction
		if err := rows.Scan(&reaction.ID, &reaction.MessageID, &reaction.SenderID, &reaction.Emoji); err != nil {
			return nil, err
		}
		result[reaction.MessageID] = append(result[reaction.MessageID], reaction)
	}
	return result, rows.Err()
}

func (ms *MessageStore) loadQuotedContents(messageIDs []string) (map[string]quotedContent, error) {
	result := make(map[string]quotedContent, len(messageIDs))
	if len(messageIDs) == 0 {
		return result, nil
	}
	marks, args := placeholders(messageIDs)
	rows, err := ms.db.Query(query.SelectDecodedMessagesByIDPrefix+marks+")", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			messageID     string
			sender        string
			text          sql.NullString
			msgType       sql.NullInt32
			fileName      sql.NullString
			width, height sql.NullInt64
			gif           sql.NullBool
		)
		if err := rows.Scan(&messageID, &sender, &text, &msgType, &fileName, &width, &height, &gif); err != nil {
			return nil, err
		}
		result[messageID] = quotedContent{
			sender: sender,
			content: buildDecodedContentValues(
				text.String,
				fileName.String,
				mtypes.MediaType(msgType.Int32),
				int(width.Int64),
				int(height.Int64),
				gif.Bool,
				nil,
			),
		}
	}
	return result, rows.Err()
}

// buildDecodedContent creates a DecodedMessageContent from DecodedMessage fields
func (ms *MessageStore) buildDecodedContent(
	_ string, messageID, text, replyToMessageId, fileName string,
	mediaType mtypes.MediaType,
) *DecodedMessageContent {
	var contextInfo *ContextInfo
	if replyToMessageId != "" {
		contextInfo = &ContextInfo{StanzaID: replyToMessageId}
		if quoted, err := ms.loadQuotedContents([]string{replyToMessageId}); err == nil {
			if quote, ok := quoted[replyToMessageId]; ok {
				contextInfo.Participant = quote.sender
				contextInfo.QuotedMessage = quote.content
			}
		}
	}
	width, height := ms.mediaDimensions(messageID)
	return buildDecodedContentValues(text, fileName, mediaType, width, height, ms.isGifPlayback(messageID), contextInfo)
}

func buildDecodedContentValues(
	text, fileName string,
	mediaType mtypes.MediaType,
	width, height int,
	gifPlayback bool,
	contextInfo *ContextInfo,
) *DecodedMessageContent {
	content := &DecodedMessageContent{}

	// Based on message type, populate the appropriate content field
	switch mediaType {
	case mtypes.MediaTypeNone:
		if contextInfo != nil {
			content.ExtendedTextMessage = &ExtendedTextContent{
				Text:        text,
				ContextInfo: contextInfo,
			}
		} else {
			content.Conversation = text
		}
	case mtypes.MediaTypeImage:
		content.ImageMessage = &MediaMessageContent{
			Caption:     text,
			Width:       width,
			Height:      height,
			ContextInfo: contextInfo,
		}
	case mtypes.MediaTypeVideo:
		content.VideoMessage = &MediaMessageContent{
			Caption:     text,
			GifPlayback: gifPlayback,
			Width:       width,
			Height:      height,
			ContextInfo: contextInfo,
		}
	case mtypes.MediaTypeAudio:
		content.AudioMessage = &MediaMessageContent{
			ContextInfo: contextInfo,
		}
	case mtypes.MediaTypeDocument:
		content.DocumentMessage = &DocumentMessageContent{
			FileName:    fileName,
			Caption:     text,
			ContextInfo: contextInfo,
		}
	case mtypes.MediaTypeSticker:
		content.StickerMessage = &MediaMessageContent{
			Width:       width,
			Height:      height,
			ContextInfo: contextInfo,
		}
	default:
		content.Conversation = text
	}

	return content
}

const maxPTTCache = 500
const maxReactionCache = 2000

// trimReactionCacheLocked removes random entries when the reaction cache
// exceeds maxReactionCache. Must be called while holding the reaction cache
// write lock.
func (ms *MessageStore) trimReactionCacheLocked(m map[string]map[string][]string) {
	if len(m) < maxReactionCache {
		return
	}
	target := maxReactionCache / 2
	for k := range m {
		delete(m, k)
		if len(m) <= target {
			break
		}
	}
}

// CachePTT stores PTA (voice note) metadata for a message so the frontend
// can render voice notes with duration and waveform data.
func (ms *MessageStore) CachePTT(messageID string, ptt bool, seconds uint32, waveform []byte) {
	ms.pttCacheMu.Lock()
	defer ms.pttCacheMu.Unlock()
	if len(ms.pttCache) >= maxPTTCache {
		for k := range ms.pttCache {
			delete(ms.pttCache, k)
			if len(ms.pttCache) <= maxPTTCache/2 {
				break
			}
		}
	}
	ms.pttCache[messageID] = pttCacheEntry{ptt: ptt, seconds: seconds, waveform: waveform}
}

// applyPTT patches PTT metadata onto a DecodedMessageContent if available.
func (ms *MessageStore) applyPTT(messageID string, content *DecodedMessageContent) {
	ms.pttCacheMu.RLock()
	entry, ok := ms.pttCache[messageID]
	ms.pttCacheMu.RUnlock()
	if !ok {
		return
	}
	if content.AudioMessage != nil {
		content.AudioMessage.PTT = entry.ptt
		content.AudioMessage.Seconds = entry.seconds
		content.AudioMessage.Waveform = entry.waveform
	}
}

// applyMediaMeta enriches media messages with direct_path and file_enc_sha256
// so the frontend can call DeleteMedia on WhatsApp servers.
func (ms *MessageStore) applyMediaMeta(messageID string, content *DecodedMessageContent) {
	if messageID == "" || content == nil {
		return
	}
	var directPath, fileEncSHA256 sql.NullString
	if err := ms.db.QueryRow(query.SelectMediaMetaByMessageID, messageID).Scan(&directPath, &fileEncSHA256); err != nil {
		return
	}
	if content.ImageMessage != nil {
		content.ImageMessage.DirectPath = directPath.String
		content.ImageMessage.FileEncSHA256 = fileEncSHA256.String
	}
	if content.VideoMessage != nil {
		content.VideoMessage.DirectPath = directPath.String
		content.VideoMessage.FileEncSHA256 = fileEncSHA256.String
	}
	if content.StickerMessage != nil {
		content.StickerMessage.DirectPath = directPath.String
		content.StickerMessage.FileEncSHA256 = fileEncSHA256.String
	}
	if content.AudioMessage != nil {
		content.AudioMessage.DirectPath = directPath.String
		content.AudioMessage.FileEncSHA256 = fileEncSHA256.String
	}
	if content.DocumentMessage != nil {
		// Document messages store media metadata differently; skip for now.
	}
}

// mediaDimensions returns the stored intrinsic width/height for a media
// message so the frontend can reserve the final layout box before the media
// loads (prevents scroll jumps in the virtualized list). Returns zeros when
// unknown (older rows or protos without dimensions).
func (ms *MessageStore) mediaDimensions(messageID string) (int, int) {
	if messageID == "" {
		return 0, 0
	}
	var width, height sql.NullInt64
	if err := ms.db.QueryRow(query.SelectDimensionsByMessageID, messageID).Scan(&width, &height); err != nil {
		return 0, 0
	}
	return int(width.Int64), int(height.Int64)
}

// isGifPlayback reports whether a video message was flagged as GIF playback
// (short, looping, muted). Missing rows / older messages default to false.
func (ms *MessageStore) isGifPlayback(messageID string) bool {
	if messageID == "" {
		return false
	}
	var gif sql.NullBool
	if err := ms.db.QueryRow(query.SelectGifPlaybackByMessageID, messageID).Scan(&gif); err != nil {
		return false
	}
	return gif.Bool
}

// GetThumbnail returns the stored preview JPEG bytes for a message, or nil if
// none was stored (e.g. messages synced before the thumbnail column existed).
func (ms *MessageStore) GetThumbnail(messageID string) []byte {
	var thumb []byte
	if err := ms.db.QueryRow(query.SelectThumbnailByMessageID, messageID).Scan(&thumb); err != nil {
		return nil
	}
	return thumb
}

// CacheThumbnail persists a generated (or negative-cache sentinel) thumbnail
// so it is only computed once per message.
func (ms *MessageStore) CacheThumbnail(messageID string, data []byte) error {
	return ms.runSync(func(tx *sql.Tx) error {
		_, err := tx.Exec(query.UpdateThumbnailByMessageID, data, messageID)
		return err
	})
}

// LinkPreview is the stored preview for a URL in a text message.
type LinkPreview struct {
	URL         string
	Title       string
	Description string
	Thumbnail   []byte
}

// GetLinkPreview returns the stored link preview for a message, or nil if none.
func (ms *MessageStore) GetLinkPreview(messageID string) *LinkPreview {
	var lp LinkPreview
	err := ms.db.QueryRow(query.SelectLinkPreviewByMessageID, messageID).
		Scan(&lp.URL, &lp.Title, &lp.Description, &lp.Thumbnail)
	if err != nil {
		return nil
	}
	return &lp
}

// LinkPreviewMedia holds a cached poster (if any) and the keys to download it.
type LinkPreviewMedia struct {
	Thumbnail     []byte
	DirectPath    string
	MediaKey      []byte
	FileSHA256    []byte
	FileEncSHA256 []byte
}

// GetLinkPreviewMedia returns the cached poster and its download keys.
func (ms *MessageStore) GetLinkPreviewMedia(messageID string) *LinkPreviewMedia {
	var m LinkPreviewMedia
	var dp sql.NullString
	err := ms.db.QueryRow(query.SelectLinkPreviewMediaByMessageID, messageID).
		Scan(&m.Thumbnail, &dp, &m.MediaKey, &m.FileSHA256, &m.FileEncSHA256)
	if err != nil {
		return nil
	}
	m.DirectPath = dp.String
	return &m
}

// CacheLinkPreviewThumbnail stores a downloaded poster so it's only fetched once.
func (ms *MessageStore) CacheLinkPreviewThumbnail(messageID string, data []byte) error {
	return ms.runSync(func(tx *sql.Tx) error {
		_, err := tx.Exec(query.UpdateLinkPreviewThumbnail, data, messageID)
		return err
	})
}

// GetDecodedMessage returns a single decoded message from messages.db
func (ms *MessageStore) GetDecodedMessage(chatJID string, messageID string) (*DecodedMessage, error) {
	var (
		sender             string
		timestamp          int64
		isFromMe           bool
		replyTo            sql.NullString
		edited, forwarded  bool
		text               sql.NullString
		msgType            sql.NullInt32
		fileName           sql.NullString
		width, height      sql.NullInt64
		gif                sql.NullBool
		previewURL         sql.NullString
		previewTitle       sql.NullString
		previewDescription sql.NullString
		previewHasPoster   sql.NullBool
	)

	// Use runSync to ensure read consistency with pending writes
	err := ms.runSync(func(tx *sql.Tx) error {
		err := tx.QueryRow(query.SelectDecodedMessageByChatAndID, chatJID, messageID).Scan(
			&sender,
			&timestamp,
			&isFromMe,
			&text,
			&replyTo,
			&edited,
			&forwarded,
			&msgType,
			&fileName,
			&width,
			&height,
			&gif,
			&previewURL,
			&previewTitle,
			&previewDescription,
			&previewHasPoster,
		)

		if err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	msg := DecodedMessage{
		Type:             mtypes.MediaType(msgType.Int32),
		Edited:           edited,
		Forwarded:        forwarded,
		ReplyToMessageID: replyTo.String,
		Info: DecodedMessageInfo{
			ID:        messageID,
			Timestamp: time.Unix(timestamp, 0).Format(time.RFC3339),
			IsFromMe:  isFromMe,
			PushName:  "",
			Sender:    sender,
			Chat:      chatJID,
		},
	}
	if previewURL.Valid || previewTitle.Valid || previewDescription.Valid || previewHasPoster.Bool {
		msg.LinkPreview = &DecodedLinkPreview{
			URL: previewURL.String, Title: previewTitle.String,
			Description: previewDescription.String, HasPoster: previewHasPoster.Bool,
		}
	}

	// Load reactions outside transaction to avoid nested runSync
	reactions, err := ms.GetReactionsByMessageID(messageID)
	if err == nil {
		msg.Reactions = reactions
	}

	var contextInfo *ContextInfo
	if msg.ReplyToMessageID != "" {
		contextInfo = &ContextInfo{StanzaID: msg.ReplyToMessageID}
		if quoted, loadErr := ms.loadQuotedContents([]string{msg.ReplyToMessageID}); loadErr == nil {
			if quote, ok := quoted[msg.ReplyToMessageID]; ok {
				contextInfo.Participant = quote.sender
				contextInfo.QuotedMessage = quote.content
			}
		}
	}
	msg.Content = buildDecodedContentValues(
		text.String,
		fileName.String,
		msg.Type,
		int(width.Int64),
		int(height.Int64),
		gif.Bool,
		contextInfo,
	)
	ms.applyPTT(messageID, msg.Content)
	ms.applyMediaMeta(messageID, msg.Content)

	return &msg, nil
}

// GetDecodedChatList returns the chat list from messages.db with the latest message for each chat
func (ms *MessageStore) GetDecodedChatList() ([]DecodedMessage, error) {
	rows, err := ms.db.Query(query.SelectDecodedChatList)
	if err != nil {
		log.Println("Failed to query decoded chat list:", err)
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var messages []DecodedMessage

	for rows.Next() {
		var (
			messageId         string
			chat              string
			sender            string
			timestamp         int64
			isFromMe          bool
			text              sql.NullString
			replyTo           sql.NullString
			edited, forwarded bool
			msgType           sql.NullInt32
			fileName          sql.NullString
		)

		err := rows.Scan(
			&messageId,
			&chat,
			&sender,
			&timestamp,
			&isFromMe,
			&text,
			&replyTo,
			&edited,
			&forwarded,
			&msgType,
			&fileName,
		)
		if err != nil {
			log.Println("Failed to scan decoded message for chat list:", err)
			continue
		}

		msg := DecodedMessage{
			Type:             mtypes.MediaType(msgType.Int32),
			Edited:           edited,
			Forwarded:        forwarded,
			ReplyToMessageID: replyTo.String,
			Info: DecodedMessageInfo{
				ID:        messageId,
				Timestamp: time.Unix(timestamp, 0).Format(time.RFC3339),
				IsFromMe:  isFromMe,
				PushName:  "",
				Sender:    sender,
				Chat:      chat,
			},
		}

		// Populate Content for frontend rendering
		msg.Content = ms.buildDecodedContent(chat, messageId, text.String, msg.ReplyToMessageID, fileName.String, msg.Type)

		messages = append(messages, msg)
	}

	return messages, nil
}

// ---- Pins ----

// PinnedMessage is a pinned message row joined with its stored text, used by
// the pinned-messages banner in a chat.
type PinnedMessage struct {
	MessageID string `json:"message_id"`
	SenderJID string `json:"sender_jid"`
	PinnedAt  int64  `json:"pinned_at"`
	Text      string `json:"text"`
}

// GetPinnedMessages returns the non-expired pinned messages of a chat in pin
// order (oldest first).
func (ms *MessageStore) GetPinnedMessages(chatJID string) ([]PinnedMessage, error) {
	rows, err := ms.db.Query(query.GetChatPinnedMessagesWithText, chatJID, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var pins []PinnedMessage
	for rows.Next() {
		var p PinnedMessage
		if err := rows.Scan(&p.MessageID, &p.SenderJID, &p.PinnedAt, &p.Text); err != nil {
			return nil, err
		}
		pins = append(pins, p)
	}
	return pins, rows.Err()
}

// ApplyMessagePin records a locally-sent pin/unpin so the UI reflects it
// immediately (incoming pin events are handled by ProcessMessageEvent).
func (ms *MessageStore) ApplyMessagePin(chatJID, senderJID, messageID string, pin bool, expiry int64) error {
	return ms.runSync(func(tx *sql.Tx) error {
		if pin {
			_, err := tx.Exec(query.InsertPinnedMessages,
				messageID, chatJID, senderJID, time.Now().Unix(), expiry)
			return err
		}
		_, err := tx.Exec(query.DeletePinnedMessageByMessageId, messageID)
		return err
	})
}

// SetChatPinned stores whether a chat is pinned in the chat list.
func (ms *MessageStore) SetChatPinned(chatJID string, pinned bool, ts int64) error {
	return ms.runSync(func(tx *sql.Tx) error {
		if pinned {
			_, err := tx.Exec(query.UpsertPinnedChat, chatJID, ts)
			return err
		}
		_, err := tx.Exec(query.DeletePinnedChat, chatJID)
		return err
	})
}

// GetPinnedChats returns chat JID -> pinned-at for every pinned chat.
func (ms *MessageStore) GetPinnedChats() map[string]int64 {
	pins := make(map[string]int64)
	rows, err := ms.db.Query(query.SelectPinnedChats)
	if err != nil {
		return pins
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var jid string
		var ts int64
		if rows.Scan(&jid, &ts) == nil {
			pins[jid] = ts
		}
	}
	return pins
}

// SetChatArchived stores whether a chat is archived.
func (ms *MessageStore) SetChatArchived(chatJID string, archived bool, ts int64) error {
	return ms.runSync(func(tx *sql.Tx) error {
		if archived {
			_, err := tx.Exec(query.UpsertArchivedChat, chatJID, ts)
			return err
		}
		_, err := tx.Exec(query.DeleteArchivedChat, chatJID)
		return err
	})
}

// GetArchivedChats returns chat JID -> archived-at for every archived chat.
func (ms *MessageStore) GetArchivedChats() map[string]int64 {
	archived := make(map[string]int64)
	rows, err := ms.db.Query(query.SelectArchivedChats)
	if err != nil {
		return archived
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var jid string
		var ts int64
		if rows.Scan(&jid, &ts) == nil {
			archived[jid] = ts
		}
	}
	return archived
}

// DeleteChatMessages removes all messages for a chat JID and every dependent
// row in ONE atomic transaction. There is no chat_list table in messages.db
// (the chat list is derived from messages), so no such DELETE is attempted.
// Child tables have no reliable FK cascade from messages, so they are removed
// explicitly, scoped to the chat's message IDs where they key on message_id.
// The API layer emits wa:chat_list_refresh only after this returns nil.
func (ms *MessageStore) DeleteChatMessages(chatJID string) error {
	return ms.runSync(func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`DELETE FROM message_media WHERE message_id IN (SELECT message_id FROM messages WHERE chat_jid = ?)`,
			`DELETE FROM reactions WHERE message_id IN (SELECT message_id FROM messages WHERE chat_jid = ?)`,
			`DELETE FROM pinned_messages WHERE chat_jid = ?`,
			`DELETE FROM polls WHERE chat_jid = ?`,
			`DELETE FROM poll_votes WHERE chat_jid = ?`,
			`DELETE FROM link_previews WHERE message_id IN (SELECT message_id FROM messages WHERE chat_jid = ?)`,
		} {
			if _, err := tx.Exec(stmt, chatJID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`DELETE FROM messages WHERE chat_jid = ?`, chatJID)
		return err
	})
}

// MarkMessageDeleted replaces a revoked message's content with a deleted
// marker, mirroring WhatsApp's "This message was deleted".
func (ms *MessageStore) MarkMessageDeleted(messageID string) error {
	err := ms.runSync(func(tx *sql.Tx) error {
		_, err := tx.Exec(
			`UPDATE messages SET text = ?, has_media = 0 WHERE message_id = ?`,
			`<i>🚫 This message was deleted</i>`, messageID)
		return err
	})
	if err != nil {
		return err
	}
	ms.invalidateChatListCacheForMessage(messageID)
	return nil
}

// MessageSearchResult holds a raw row from the search query.
type MessageSearchResult struct {
	ChatJID   string
	MessageID string
	SenderJID string
	Timestamp int64
	Text      string
	IsFromMe  bool
	HasMedia  bool
	MediaType int
	Edited    bool
	Forwarded bool
}

// escapeLike escapes the LIKE metacharacters so user input is matched
// literally. SearchMessagesSelect and SearchSuggestions both use ESCAPE '\'.
func escapeLike(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(s)
}

// SearchMessages searches the messages table with optional filters.
func (ms *MessageStore) SearchMessages(textQuery string, mediaTypeFilter string, senderFilter string, limit, offset int) ([]MessageSearchResult, error) {
	q := query.SearchMessagesSelect
	args := []any{escapeLike(textQuery)}

	if senderFilter != "" {
		q += " AND m.sender_jid = ?"
		args = append(args, senderFilter)
	}

	if mediaTypeFilter != "" {
		switch mediaTypeFilter {
		case "text":
			q += " AND m.has_media = 0"
		case "image":
			q += " AND m.has_media = 1 AND mm.type = ?"
			args = append(args, mtypes.MediaTypeImage)
		case "video":
			q += " AND m.has_media = 1 AND mm.type = ?"
			args = append(args, mtypes.MediaTypeVideo)
		case "audio":
			q += " AND m.has_media = 1 AND mm.type = ?"
			args = append(args, mtypes.MediaTypeAudio)
		case "document":
			q += " AND m.has_media = 1 AND mm.type = ?"
			args = append(args, mtypes.MediaTypeDocument)
		case "sticker":
			q += " AND m.has_media = 1 AND mm.type = ?"
			args = append(args, mtypes.MediaTypeSticker)
		}
	}

	q += " ORDER BY m.timestamp DESC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := ms.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var results []MessageSearchResult
	for rows.Next() {
		var (
			r    MessageSearchResult
			text sql.NullString
		)
		if err := rows.Scan(
			&r.ChatJID, &r.MessageID, &r.SenderJID, &r.Timestamp,
			&text, &r.IsFromMe, &r.HasMedia, &r.MediaType, &r.Edited, &r.Forwarded,
		); err != nil {
			return nil, err
		}
		r.Text = text.String
		results = append(results, r)
	}
	return results, rows.Err()
}

// SearchSuggestions returns distinct chat JIDs whose messages match the query,
// ordered by most recent message first.
func (ms *MessageStore) SearchSuggestions(query string, limit int) ([]string, error) {
	rows, err := ms.db.Query(`
		SELECT chat_jid FROM messages
		WHERE COALESCE(text, '') LIKE '%' || ? || '%' ESCAPE '\'
		GROUP BY chat_jid
		ORDER BY MAX(timestamp) DESC
		LIMIT ?`, escapeLike(query), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var jid string
		if err := rows.Scan(&jid); err != nil {
			return nil, err
		}
		out = append(out, jid)
	}
	return out, rows.Err()
}
