package query

const (

	// Messages database queries (messages.db)
	CreateMessagesTable = `
	CREATE TABLE IF NOT EXISTS messages (
		message_id TEXT PRIMARY KEY,
		chat_jid TEXT NOT NULL,
		sender_jid TEXT NOT NULL,
		timestamp INTEGER NOT NULL,
		is_from_me BOOLEAN NOT NULL,
		text TEXT,
		has_media BOOLEAN DEFAULT FALSE,
		reply_to_message_id TEXT,
		edited BOOLEAN DEFAULT FALSE,
		forwarded BOOLEAN DEFAULT FALSE,
		type INTEGER DEFAULT 0
	);
		CREATE INDEX IF NOT EXISTS idx_messages_chat_jid ON messages(chat_jid);
		CREATE INDEX IF NOT EXISTS idx_messages_sender_jid ON messages(sender_jid);
		CREATE INDEX IF NOT EXISTS idx_messages_timestamp ON messages(timestamp DESC);
		CREATE INDEX IF NOT EXISTS idx_messages_chat_cursor ON messages(chat_jid, timestamp DESC, message_id DESC);
	`

	// InsertMessage upserts a message in place rather than using REPLACE. REPLACE
	// deletes the old row before inserting the new one, which fires the ON DELETE
	// CASCADE on child tables (reactions, and any other FK that references
	// messages) and silently loses reactions on a history re-sync. DO UPDATE
	// keeps the same row identity and refreshes every column from the incoming
	// row, preserving the old REPLACE semantics for the message itself while
	// leaving dependent rows intact.
	InsertMessage = `
	INSERT INTO messages
	(message_id, chat_jid, sender_jid, timestamp, is_from_me, text, has_media, reply_to_message_id, edited, forwarded, type)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(message_id) DO UPDATE SET
		chat_jid = excluded.chat_jid,
		sender_jid = excluded.sender_jid,
		timestamp = excluded.timestamp,
		is_from_me = excluded.is_from_me,
		text = excluded.text,
		has_media = excluded.has_media,
		reply_to_message_id = excluded.reply_to_message_id,
		edited = excluded.edited,
		forwarded = excluded.forwarded,
		type = excluded.type;
	`

	UpdateMessage = `
	UPDATE messages
	SET text = ?, edited = TRUE
	WHERE message_id = ?
	`

	SelectMessageByID = `
	SELECT chat_jid, sender_jid, timestamp, is_from_me, text, has_media, reply_to_message_id, edited, forwarded
	FROM messages
	WHERE message_id = ?
	`

	SelectDecodedMessageByChatAndID = `
	SELECT m.sender_jid, m.timestamp, m.is_from_me, m.text, m.reply_to_message_id, m.edited, m.forwarded,
	       mm.type, mm.file_name, mm.width, mm.height, mm.gif_playback,
	       lp.url, lp.title, lp.description,
	       CASE WHEN length(COALESCE(lp.thumbnail, x'')) > 0 OR
	                      (COALESCE(lp.direct_path, '') <> '' AND length(COALESCE(lp.media_key, x'')) > 0)
	            THEN 1 ELSE 0 END
	FROM messages AS m
	LEFT JOIN message_media AS mm ON mm.message_id = m.message_id
	LEFT JOIN link_previews AS lp ON lp.message_id = m.message_id
	WHERE m.chat_jid = ? AND m.message_id = ?
	LIMIT 1
	`

	// Migration queries for messages.db
	//
	// updateCanonicalJID only canonicalizes JIDs whose ActualAgent() is
	// types.LIDDomain, i.e. JIDs on types.HiddenUserServer ("lid"). Restrict the
	// per-connect migration scan to those rows: plain (user@lid) and AD
	// (user.agent:device@lid) forms both end in "@lid". Rows on other servers
	// (including "hosted.lid", which resolves to HostedLIDDomain) and rows
	// where neither JID is a LID can never be changed by the migration, so
	// skipping them preserves the exact semantics while avoiding a full-table
	// scan on every reconnect.
	SelectAllMessagesJIDs = `
	SELECT message_id, chat_jid, sender_jid
	FROM messages
	WHERE chat_jid LIKE '%@lid'
	   OR sender_jid LIKE '%@lid';
	`

	UpdateMessageJIDs = `
	UPDATE messages
	SET chat_jid = ?, sender_jid = ?
	WHERE message_id = ?;
	`

	// Messages.db paged queries (for frontend)
	SelectMessagesByChatBeforeCursor = `
	SELECT m.message_id, m.chat_jid, m.sender_jid, m.timestamp, m.is_from_me, m.text, m.reply_to_message_id, m.edited, m.forwarded,
	       mm.type, mm.file_name, mm.width, mm.height, mm.gif_playback,
	       lp.url, lp.title, lp.description,
	       CASE WHEN length(COALESCE(lp.thumbnail, x'')) > 0 OR
	                      (COALESCE(lp.direct_path, '') <> '' AND length(COALESCE(lp.media_key, x'')) > 0)
	            THEN 1 ELSE 0 END
	FROM (
		SELECT message_id, chat_jid, sender_jid, timestamp, is_from_me, text, reply_to_message_id, edited, forwarded
		FROM messages
		WHERE chat_jid = ?
		  AND (timestamp < ? OR (timestamp = ? AND message_id < ?))
		ORDER BY timestamp DESC, message_id DESC
		LIMIT ?
	) AS m 
	LEFT JOIN message_media AS mm ON mm.message_id = m.message_id
	LEFT JOIN link_previews AS lp ON lp.message_id = m.message_id
	ORDER BY m.timestamp ASC, m.message_id ASC
	`

	SelectLatestMessagesByChat = `
	SELECT m.message_id, m.chat_jid, m.sender_jid, m.timestamp, m.is_from_me, m.text, m.reply_to_message_id, m.edited, m.forwarded,
	       mm.type, mm.file_name, mm.width, mm.height, mm.gif_playback,
	       lp.url, lp.title, lp.description,
	       CASE WHEN length(COALESCE(lp.thumbnail, x'')) > 0 OR
	                      (COALESCE(lp.direct_path, '') <> '' AND length(COALESCE(lp.media_key, x'')) > 0)
	            THEN 1 ELSE 0 END
	FROM (
		SELECT message_id, chat_jid, sender_jid, timestamp, is_from_me, text, reply_to_message_id, edited, forwarded
		FROM messages
		WHERE chat_jid = ?
		ORDER BY timestamp DESC, message_id DESC
		LIMIT ?
	) AS m
	LEFT JOIN message_media AS mm ON mm.message_id = m.message_id
	LEFT JOIN link_previews AS lp ON lp.message_id = m.message_id
	ORDER BY m.timestamp ASC, m.message_id ASC
	`

	// SelectOldestMessageInfoByChat returns the local anchor for on-demand
	// history backfill. WA Web pages backwards from the OLDEST local message;
	// using the newest one would only re-fetch messages we already have.
	SelectOldestMessageInfoByChat = `
	SELECT message_id, is_from_me, timestamp
	FROM messages
	WHERE chat_jid = ?
	ORDER BY timestamp ASC, message_id ASC
	LIMIT 1;
	`

	// SelectDecodedMessagesByIDPrefix is completed with a placeholder list and
	// a closing parenthesis. It loads quoted-message summaries in one query.
	SelectDecodedMessagesByIDPrefix = `
	SELECT m.message_id, m.sender_jid, m.text, mm.type, mm.file_name,
	       mm.width, mm.height, mm.gif_playback
	FROM messages AS m
	LEFT JOIN message_media AS mm ON mm.message_id = m.message_id
	WHERE m.message_id IN (
	`

	SelectMessageByChatAndID = `
	SELECT sender_jid, timestamp, is_from_me, text, has_media, reply_to_message_id, edited, forwarded
	FROM messages
	WHERE chat_jid = ? AND message_id = ?
	LIMIT 1
	`

	// Chat list from messages.db
	SelectDecodedChatList = `
	SELECT m.message_id, m.chat_jid, m.sender_jid, m.timestamp, m.is_from_me, m.text, m.reply_to_message_id, m.edited, m.forwarded, mm.type, mm.file_name
	FROM (
		SELECT 
			message_id, chat_jid, sender_jid, timestamp, is_from_me, text, reply_to_message_id, edited, forwarded,
			ROW_NUMBER() OVER (
				PARTITION BY chat_jid
				ORDER BY timestamp DESC
			) AS rn
		FROM messages
	) AS m
	LEFT JOIN message_media AS mm ON mm.message_id = m.message_id
	WHERE rn = 1
	  AND m.chat_jid NOT LIKE '%@newsletter'
	  AND m.chat_jid NOT LIKE '%@broadcast'
	ORDER BY m.timestamp DESC;
	`

	// Same as SelectDecodedChatList but only Channels (newsletter feeds).
	SelectDecodedChannelList = `
	SELECT m.message_id, m.chat_jid, m.sender_jid, m.timestamp, m.is_from_me, m.text, m.reply_to_message_id, m.edited, m.forwarded, mm.type, mm.file_name
	FROM (
		SELECT
			message_id, chat_jid, sender_jid, timestamp, is_from_me, text, reply_to_message_id, edited, forwarded,
			ROW_NUMBER() OVER (
				PARTITION BY chat_jid
				ORDER BY timestamp DESC
			) AS rn
		FROM messages
	) AS m
	LEFT JOIN message_media AS mm ON mm.message_id = m.message_id
	WHERE rn = 1
	  AND m.chat_jid LIKE '%@newsletter'
	ORDER BY m.timestamp DESC;
	`

	UpdateMessagesChat = `
	UPDATE messages
	SET chat_jid = ?
	WHERE chat_jid = ?;
	`

	// LID->PN migration helpers for secondary tables. Each query selects the
	// distinct JID values in a column so they can be canonicalized one at a
	// time (the LID store only resolves a single LID per call).
	SelectDistinctJIDColumnReactionsSender = `
	SELECT DISTINCT sender_id FROM reactions WHERE sender_id IS NOT NULL AND sender_id != '';
	`
	SelectDistinctJIDColumnPinnedMessagesChat = `
	SELECT DISTINCT chat_jid FROM pinned_messages WHERE chat_jid IS NOT NULL AND chat_jid != '';
	`
	SelectDistinctJIDColumnPinnedMessagesSender = `
	SELECT DISTINCT sender_jid FROM pinned_messages WHERE sender_jid IS NOT NULL AND sender_jid != '';
	`
	SelectDistinctJIDColumnPinnedChats = `
	SELECT DISTINCT chat_jid FROM pinned_chats WHERE chat_jid IS NOT NULL AND chat_jid != '';
	`
	SelectDistinctJIDColumnArchivedChats = `
	SELECT DISTINCT chat_jid FROM archived_chats WHERE chat_jid IS NOT NULL AND chat_jid != '';
	`
	SelectDistinctJIDColumnMutedChats = `
	SELECT DISTINCT chat_jid FROM muted_chats WHERE chat_jid IS NOT NULL AND chat_jid != '';
	`
	SelectDistinctJIDColumnReadReceipts = `
	SELECT DISTINCT chat_jid FROM read_receipts WHERE chat_jid IS NOT NULL AND chat_jid != '';
	`

	UpdateReactionsSenderJID      = `UPDATE reactions SET sender_id = ? WHERE sender_id = ?;`
	UpdatePinnedMessagesChatJID   = `UPDATE pinned_messages SET chat_jid = ? WHERE chat_jid = ?;`
	UpdatePinnedMessagesSenderJID = `UPDATE pinned_messages SET sender_jid = ? WHERE sender_jid = ?;`
	UpdatePinnedChatsJID          = `UPDATE pinned_chats SET chat_jid = ? WHERE chat_jid = ?;`
	UpdateArchivedChatsJID        = `UPDATE archived_chats SET chat_jid = ? WHERE chat_jid = ?;`
	UpdateMutedChatsJID           = `UPDATE muted_chats SET chat_jid = ? WHERE chat_jid = ?;`
	UpdateReadReceiptsJID         = `UPDATE read_receipts SET chat_jid = ? WHERE chat_jid = ?;`

	// ESCAPE '\' keeps user-supplied %, _ and \ literal so a search for "100%"
	// or "a_b" does not match every row (D-AUD-005e). The caller escapes the
	// query with escapeLike() before binding it.
	SearchMessagesSelect = `
SELECT m.chat_jid, m.message_id, m.sender_jid, m.timestamp, m.text, m.is_from_me, m.has_media, COALESCE(mm.type, 0), m.edited, m.forwarded
FROM messages m
LEFT JOIN message_media mm ON mm.message_id = m.message_id
WHERE COALESCE(m.text, '') LIKE '%' || ? || '%' ESCAPE '\'
`
)
