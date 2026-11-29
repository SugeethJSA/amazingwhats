package api

import (
	"errors"
	"sync"
	"time"

	"github.com/polymorfa/hypermeow"
	waHistorySync "github.com/polymorfa/hypermeow/proto/waHistorySync"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
)

const (
	// A chained backfill is one logical request made up of many on-demand
	// pages. The timeout covers the whole chain, not each individual page.
	historyBackfillTimeout     = 2 * time.Minute
	historyBackfillMinInterval = 2 * time.Second
	maxConcurrentBackfills     = 2
	// One "Load older" click may walk many pages, but must never loop forever.
	// Reaching the cap ends the session honestly: exhausted=false, failed=false.
	maxBackfillPages = 50
)

// historyBackfill is one logical backfill session. pendingBackfills holds an
// entry for every request ID issued by this session (all pointing at the same
// struct), so late/duplicate chunks from an earlier page remain correlatable
// and still contribute to the real stored count. sessionID never changes, so
// the frontend sees one "started", a continuous stream of "chunk" events and
// exactly one "done".
type historyBackfill struct {
	chatJID     string
	anchorID    types.MessageID   // anchor used by the current (latest) request
	sessionID   string            // stable logical ID used in emitted events
	requestID   string            // current page's request/message ID (map key)
	count       int               // messages asked for per page
	pages       int               // requests issued so far, including the first
	stored      int               // real accumulated count of stored rows
	chainedFrom map[string]bool   // request IDs that already triggered a next page
	timer       *time.Timer       // one overall timeout for the whole session
	done        chan struct{}     // closed when the session finishes
	doneOnce    sync.Once
}

// Thin seams around the concrete whatsmeow/store calls. Production uses the
// real implementations; unit tests replace them with in-memory fakes so no
// network or database is involved.
var (
	historyReady = func(a *Api) error {
		if a.waClient == nil || a.waClient.Store.ID == nil {
			return errors.New("not connected")
		}
		if a.messageStore == nil {
			return errors.New("message store unavailable")
		}
		return nil
	}
	historyAnchorForChat = func(a *Api, chatJID string) (types.MessageInfo, error) {
		return a.messageStore.GetOldestMessageInfo(chatJID)
	}
	historyNewRequestID = func(a *Api) string {
		return string(a.waClient.GenerateMessageID())
	}
	historySendPage = func(a *Api, anchor types.MessageInfo, count int, requestID string) error {
		message := a.waClient.BuildHistorySyncRequest(&anchor, count)
		_, err := a.waClient.SendMessage(a.ctx, a.waClient.Store.ID.ToNonAD(), message, whatsmeow.SendRequestExtra{
			Peer: true,
			ID:   types.MessageID(requestID),
		})
		return err
	}
	historyScheduleTimeout = func(a *Api, sessionID string, d time.Duration) *time.Timer {
		return time.AfterFunc(d, func() { a.finishHistoryBackfill(sessionID, false, true) })
	}
	historyCanContinue = func(a *Api) bool {
		return !a.isShuttingDown() && a.waClient != nil && a.waClient.Store.ID != nil
	}
	// historyWaitInterval enforces the global gap between requests. It returns
	// false if the session was finished while waiting (cancel is its done chan).
	historyWaitInterval = func(a *Api, cancel <-chan struct{}) bool {
		a.historyBackfillMu.Lock()
		next := a.lastHistoryRequest.Add(historyBackfillMinInterval)
		a.historyBackfillMu.Unlock()
		delay := time.Until(next)
		if delay <= 0 {
			return true
		}
		t := time.NewTimer(delay)
		defer t.Stop()
		select {
		case <-t.C:
			return true
		case <-cancel:
			return false
		}
	}
	historyBackfillEmitter = func(a *Api, chatJID, sessionID, phase string, stored int, exhausted, failed bool) {
		if a.app == nil {
			return
		}
		a.app.Event.Emit("wa:history_backfill", map[string]any{
			"chatJID":   chatJID,
			"sessionID": sessionID,
			"phase":     phase,
			"stored":    stored,
			"exhausted": exhausted,
			"failed":    failed,
			"done":      phase == "done",
		})
	}
)

// RequestHistorySync asks the primary device for messages immediately BEFORE
// the oldest message we have in a chat. Subsequent pages are requested
// automatically by handleHistoryBackfillChunk until the phone says there is
// no more history, or the chain is stopped by a cap, timeout or failure.
func (a *Api) RequestHistorySync(chatJID string, count int) error {
	if err := historyReady(a); err != nil {
		return err
	}
	if count < 1 || count > 50 {
		count = 50
	}

	if chatJID == "" {
		chats := a.messageStore.GetChatList()
		if len(chats) == 0 {
			return errors.New("no chat history available to request")
		}
		chatJID = chats[0].JID.String()
	}
	jid, err := types.ParseJID(chatJID)
	if err != nil {
		return errors.New("invalid chat")
	}
	chatJID = jid.String()

	anchor, err := historyAnchorForChat(a, chatJID)
	if err != nil {
		// sql.ErrNoRows is intentionally treated as "no local anchor"; the UI
		// shows a generic message rather than a backend error string.
		return errors.New("no messages in this chat yet")
	}

	requestID := historyNewRequestID(a)
	if err := a.registerHistoryBackfill(chatJID, anchor.ID, types.MessageID(requestID), count); err != nil {
		return err
	}

	if err := historySendPage(a, anchor, count, requestID); err != nil {
		a.finishHistoryBackfill(requestID, false, true)
		return errors.New("could not request history from your phone")
	}

	a.emitHistoryBackfill(chatJID, requestID, "started", 0, false, false)
	a.startHistoryTimeout(requestID)
	return nil
}

func (a *Api) startHistoryTimeout(sessionID string) {
	a.historyBackfillMu.Lock()
	pending := a.pendingBackfills[sessionID]
	a.historyBackfillMu.Unlock()
	if pending == nil {
		return
	}
	timer := historyScheduleTimeout(a, sessionID, historyBackfillTimeout)
	a.historyBackfillMu.Lock()
	defer a.historyBackfillMu.Unlock()
	if a.pendingBackfills[sessionID] != pending {
		// The session finished before the timer could be attached.
		timer.Stop()
		return
	}
	pending.timer = timer
}

// registerHistoryBackfill keeps the existing per-chat dedupe, concurrency cap
// and global rate limit. The optional count lets a caller set the page size;
// the existing three-argument callers keep the 50-message default.
func (a *Api) registerHistoryBackfill(chatJID string, anchorID, requestID types.MessageID, count ...int) error {
	pageSize := 50
	if len(count) > 0 && count[0] > 0 {
		pageSize = count[0]
	}
	a.historyBackfillMu.Lock()
	defer a.historyBackfillMu.Unlock()
	if a.pendingBackfills == nil {
		a.pendingBackfills = make(map[string]*historyBackfill)
	}
	if a.backfillByChat == nil {
		a.backfillByChat = make(map[string]string)
	}
	if a.activeHistoryBackfillsLocked() >= maxConcurrentBackfills {
		return errors.New("too many history requests in progress")
	}
	if _, busy := a.backfillByChat[chatJID]; busy {
		return errors.New("history request already in progress for this chat")
	}
	if !a.lastHistoryRequest.IsZero() && time.Since(a.lastHistoryRequest) < historyBackfillMinInterval {
		return errors.New("history requests are rate limited; try again in a moment")
	}
	sessionID := string(requestID)
	a.pendingBackfills[sessionID] = &historyBackfill{
		chatJID:     chatJID,
		anchorID:    anchorID,
		sessionID:   sessionID,
		requestID:   sessionID,
		count:       pageSize,
		pages:       1,
		chainedFrom: make(map[string]bool),
		done:        make(chan struct{}),
	}
	a.backfillByChat[chatJID] = sessionID
	a.lastHistoryRequest = time.Now()
	return nil
}

// activeHistoryBackfillsLocked counts distinct logical sessions, not request
// IDs: a single session keeps one map entry per page it has issued.
func (a *Api) activeHistoryBackfillsLocked() int {
	sessions := make(map[string]struct{}, len(a.pendingBackfills))
	for _, bf := range a.pendingBackfills {
		sessions[bf.sessionID] = struct{}{}
	}
	return len(sessions)
}

func isOnDemandHistorySync(v *events.HistorySync) bool {
	return v != nil && v.Data != nil && v.Data.GetSyncType() == waHistorySync.HistorySync_ON_DEMAND
}

// historyBackfillFor correlates an ON_DEMAND response with an outstanding
// request. It returns the stable logical session ID, not the per-page request
// ID, so all pages of one chain belong to the same UI session.
//
// There is deliberately no dedup by v.MessageID: a redelivered chunk is harmless
// because message inserts are idempotent, whereas dropping the terminal chunk
// would delay completion until the timeout.
func (a *Api) historyBackfillFor(v *events.HistorySync) (*historyBackfill, string, bool) {
	if !isOnDemandHistorySync(v) {
		return nil, "", false
	}
	requestID := v.Notification.GetPeerDataRequestSessionID()
	if requestID == "" {
		return nil, "", false
	}
	a.historyBackfillMu.Lock()
	defer a.historyBackfillMu.Unlock()
	pending := a.pendingBackfills[requestID]
	if pending == nil {
		return nil, "", false
	}
	return pending, pending.sessionID, true
}

func historyBackfillExhausted(v *events.HistorySync, chatJID string) bool {
	if v == nil || v.Data == nil {
		return false
	}
	for _, conv := range v.Data.GetConversations() {
		if conv.GetID() != chatJID && conv.GetPnJID() != chatJID && conv.GetLidJID() != chatJID {
			continue
		}
		if conv.GetEndOfHistoryTransferType() ==
			waHistorySync.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY {
			return true
		}
	}
	return false
}

// handleHistoryBackfillChunk is called by processHistorySync after the chunk's
// rows have been stored. accumulated is always the real number of rows stored
// so far in this session; nothing is fabricated.
func (a *Api) handleHistoryBackfillChunk(pending *historyBackfill, requestID string, stored int, exhausted bool) {
	a.historyBackfillMu.Lock()
	// Use the request ID carried by THIS chunk, not pending.requestID: a
	// sibling chunk may already have advanced the chain while these rows were
	// being stored. Earlier page IDs stay mapped to the session for exactly
	// this reason.
	if a.pendingBackfills[requestID] != pending {
		// Stale/duplicate chunk for a finished session: rows are already stored
		// idempotently, but it must not emit events or trigger another page.
		a.historyBackfillMu.Unlock()
		return
	}
	sessionID := pending.sessionID
	chatJID := pending.chatJID
	pending.stored += stored
	total := pending.stored
	// A page may arrive as several chunks. Only the first one for a given
	// request ID may schedule the next page; every chunk still adds to the
	// accumulated count, and a later chunk may still be the exhausted one.
	shouldChain := !exhausted && !pending.chainedFrom[requestID]
	if shouldChain {
		pending.chainedFrom[requestID] = true
	}
	// Emit under the lock so a timeout/concurrent finish cannot emit "done"
	// before this chunk and leave the UI's live indicator stuck on.
	a.emitHistoryBackfill(chatJID, sessionID, "chunk", total, exhausted, false)
	a.historyBackfillMu.Unlock()

	if exhausted {
		// completeHistoryBackfill removes the session under the lock and emits
		// a single done; repeated calls are no-ops (no double-done).
		a.completeHistoryBackfill(sessionID, true, false)
		return
	}
	if shouldChain {
		a.chainHistoryBackfill(pending)
	}
}

// chainHistoryBackfill issues the next on-demand request for the same chat
// using the NEW oldest local anchor. It never emits "started" or "done" itself
// except when terminating the session, and it never fabricates progress.
func (a *Api) chainHistoryBackfill(bf *historyBackfill) {
	a.historyBackfillMu.Lock()
	live := a.pendingBackfills[bf.requestID] == bf
	pages := bf.pages
	oldRequestID := bf.requestID
	a.historyBackfillMu.Unlock()
	if !live {
		return
	}

	// Stop conditions that imply "we cannot honestly claim no more history".
	if pages >= maxBackfillPages {
		a.finishHistoryBackfill(bf.sessionID, false, false)
		return
	}
	if !historyCanContinue(a) {
		a.finishHistoryBackfill(bf.sessionID, false, true)
		return
	}
	// Respect the same global gap the first request used. This also gives
	// sibling chunks of the current page time to arrive and be counted.
	if !historyWaitInterval(a, bf.done) {
		return // session finished (timeout/logout) while waiting
	}

	anchor, err := historyAnchorForChat(a, bf.chatJID)
	if err != nil {
		// A real store failure must not be reported as a successful load.
		a.finishHistoryBackfill(bf.sessionID, false, true)
		return
	}
	if anchor.ID == "" {
		// No anchor means there is nothing more to page through; this is an
		// honest no-progress stop, not a failure.
		a.finishHistoryBackfill(bf.sessionID, false, false)
		return
	}
	newRequestID := historyNewRequestID(a)
	if newRequestID == "" || newRequestID == oldRequestID {
		a.finishHistoryBackfill(bf.sessionID, false, true)
		return
	}

	a.historyBackfillMu.Lock()
	if a.pendingBackfills[oldRequestID] != bf {
		a.historyBackfillMu.Unlock()
		return
	}
	if anchor.ID == bf.anchorID {
		// No new oldest row: the phone made no progress. Stop honestly rather
		// than re-requesting the same anchor forever.
		a.historyBackfillMu.Unlock()
		a.finishHistoryBackfill(bf.sessionID, false, false)
		return
	}
	a.advanceHistoryBackfillLocked(bf, anchor, newRequestID)
	a.historyBackfillMu.Unlock()

	if err := historySendPage(a, anchor, bf.count, newRequestID); err != nil {
		a.finishHistoryBackfill(bf.sessionID, false, true)
	}
}

// advanceHistoryBackfillLocked moves the current request key forward while
// keeping every earlier request ID mapped to the same session (for late
// chunks), and refreshes the global rate-limit clock.
func (a *Api) advanceHistoryBackfillLocked(bf *historyBackfill, anchor types.MessageInfo, requestID string) {
	bf.requestID = requestID
	bf.anchorID = anchor.ID
	bf.pages++
	a.pendingBackfills[requestID] = bf
	a.backfillByChat[bf.chatJID] = bf.sessionID
	a.lastHistoryRequest = time.Now()
}

func (a *Api) finishHistoryBackfill(sessionID string, exhausted, failed bool) {
	a.completeHistoryBackfill(sessionID, exhausted, failed)
}

// completeHistoryBackfill atomically retires the session, then emits exactly
// one done with the real accumulated count. Repeated calls are no-ops, which
// prevents double-done (including between a timer and a chunk handler).
func (a *Api) completeHistoryBackfill(sessionID string, exhausted, failed bool) {
	a.historyBackfillMu.Lock()
	bf := a.findHistoryBackfillLocked(sessionID)
	if bf == nil {
		a.historyBackfillMu.Unlock()
		return
	}
	for requestID, candidate := range a.pendingBackfills {
		if candidate == bf {
			delete(a.pendingBackfills, requestID)
		}
	}
	delete(a.backfillByChat, bf.chatJID)
	if bf.timer != nil {
		bf.timer.Stop()
	}
	bf.doneOnce.Do(func() { close(bf.done) })
	chatJID, total := bf.chatJID, bf.stored
	a.historyBackfillMu.Unlock()

	a.emitHistoryBackfill(chatJID, sessionID, "done", total, exhausted, failed)
}

func (a *Api) findHistoryBackfillLocked(sessionID string) *historyBackfill {
	for _, bf := range a.pendingBackfills {
		if bf.sessionID == sessionID {
			return bf
		}
	}
	return nil
}

func (a *Api) emitHistoryBackfill(chatJID, sessionID, phase string, stored int, exhausted, failed bool) {
	historyBackfillEmitter(a, chatJID, sessionID, phase, stored, exhausted, failed)
}
