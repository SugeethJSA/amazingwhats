package api

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/lugvitc/amazingwhats/internal/store"
	waCommon "github.com/polymorfa/hypermeow/proto/waCommon"
	waE2E "github.com/polymorfa/hypermeow/proto/waE2E"
	waHistorySync "github.com/polymorfa/hypermeow/proto/waHistorySync"
	waWeb "github.com/polymorfa/hypermeow/proto/waWeb"
	wastore "github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestIsOnDemandHistorySync(t *testing.T) {
	onDemand := &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum(),
	}}
	if !isOnDemandHistorySync(onDemand) {
		t.Fatal("ON_DEMAND sync must be recognised")
	}
	initial := &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_INITIAL_BOOTSTRAP.Enum(),
	}}
	if isOnDemandHistorySync(initial) {
		t.Fatal("INITIAL_BOOTSTRAP must not be treated as per-chat backfill")
	}
}

func TestHistoryBackfillExhausted(t *testing.T) {
	const chat = "123@s.whatsapp.net"
	makeSync := func(kind waHistorySync.Conversation_EndOfHistoryTransferType) *events.HistorySync {
		return &events.HistorySync{Data: &waHistorySync.HistorySync{
			SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum(),
			Conversations: []*waHistorySync.Conversation{{
				ID:                       proto.String(chat),
				EndOfHistoryTransferType: kind.Enum(),
			}},
		}}
	}

	if !historyBackfillExhausted(
		makeSync(waHistorySync.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY), chat) {
		t.Fatal("COMPLETE_AND_NO_MORE must end the backfill")
	}
	// The default enum value means "more messages remain on primary". Treating
	// it as terminal would silently truncate history.
	if historyBackfillExhausted(
		makeSync(waHistorySync.Conversation_COMPLETE_BUT_MORE_MESSAGES_REMAIN_ON_PRIMARY), chat) {
		t.Fatal("default/more-remain must not end the backfill")
	}
	if historyBackfillExhausted(
		makeSync(waHistorySync.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY),
		"other@s.whatsapp.net") {
		t.Fatal("a different conversation must not end this chat's backfill")
	}
}

func TestRegisterHistoryBackfillLimits(t *testing.T) {
	a := &Api{}
	if err := a.registerHistoryBackfill("a@s.whatsapp.net", types.MessageID("id-a"), "req-a"); err != nil {
		t.Fatal(err)
	}
	if err := a.registerHistoryBackfill("a@s.whatsapp.net", types.MessageID("x"), "req-b"); err == nil {
		t.Fatal("one request per chat must be enforced")
	}
	// Advance the global interval clock between assertions (no sleeping).
	a.lastHistoryRequest = time.Now().Add(-time.Hour)
	if err := a.registerHistoryBackfill("b@s.whatsapp.net", types.MessageID("x"), "req-c"); err != nil {
		t.Fatalf("a second chat should be allowed: %v", err)
	}
	if err := a.registerHistoryBackfill("c@s.whatsapp.net", types.MessageID("x"), "req-d"); err == nil {
		t.Fatal("concurrency cap must be enforced")
	}

	// Finishing a request frees its slot.
	a.finishHistoryBackfill("req-a", false, false)
	a.lastHistoryRequest = time.Now().Add(-time.Hour)
	if err := a.registerHistoryBackfill("c@s.whatsapp.net", types.MessageID("x"), "req-e"); err != nil {
		t.Fatalf("finished request must free its slot: %v", err)
	}

	rateLimited := &Api{lastHistoryRequest: time.Now()}
	if err := rateLimited.registerHistoryBackfill(
		"d@s.whatsapp.net", types.MessageID("x"), "req-f"); err == nil {
		t.Fatal("global request interval must be enforced")
	}
}

// --- In-memory fakes for chained backfill tests ---------------------------
// These replace only the thin seams in history_sync.go: no network, no DB,
// no real timers. Tests in this file are deliberately not parallel because
// the seams are package-level variables.

const fakeBackfillChat = "123@s.whatsapp.net"

type fakeHistorySend struct {
	requestID string
	anchorID  types.MessageID
	count     int
}

type fakeHistoryEvent struct {
	chatJID, sessionID, phase string
	stored                    int
	exhausted, failed         bool
}

type fakeHistoryDeps struct {
	mu        sync.Mutex
	anchor    types.MessageInfo
	anchorErr error
	sendErr   error
	nextID    int
	waits     int
	sends     []fakeHistorySend
	events    []fakeHistoryEvent
}

func installFakeHistoryDeps(t *testing.T, env *fakeHistoryDeps) {
	t.Helper()
	oldReady, oldAnchor, oldID, oldSend :=
		historyReady, historyAnchorForChat, historyNewRequestID, historySendPage
	oldTimer, oldContinue, oldWait, oldEmit :=
		historyScheduleTimeout, historyCanContinue, historyWaitInterval, historyBackfillEmitter
	t.Cleanup(func() {
		historyReady, historyAnchorForChat, historyNewRequestID, historySendPage =
			oldReady, oldAnchor, oldID, oldSend
		historyScheduleTimeout, historyCanContinue, historyWaitInterval, historyBackfillEmitter =
			oldTimer, oldContinue, oldWait, oldEmit
	})

	historyReady = func(a *Api) error { return nil }
	historyAnchorForChat = func(a *Api, chatJID string) (types.MessageInfo, error) {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.anchor, env.anchorErr
	}
	historyNewRequestID = func(a *Api) string {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.nextID++
		return "req-" + strconv.Itoa(env.nextID)
	}
	historySendPage = func(a *Api, anchor types.MessageInfo, count int, requestID string) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.sends = append(env.sends, fakeHistorySend{requestID, anchor.ID, count})
		return env.sendErr
	}
	historyScheduleTimeout = func(a *Api, sessionID string, d time.Duration) *time.Timer {
		// Long timer, stopped on finish. Tests never wait two real minutes.
		return time.NewTimer(time.Hour)
	}
	historyCanContinue = func(a *Api) bool { return true }
	historyWaitInterval = func(a *Api, cancel <-chan struct{}) bool {
		env.mu.Lock()
		env.waits++
		env.mu.Unlock()
		return true
	}
	historyBackfillEmitter = func(a *Api, chatJID, sessionID, phase string, stored int, exhausted, failed bool) {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.events = append(env.events, fakeHistoryEvent{
			chatJID: chatJID, sessionID: sessionID, phase: phase,
			stored: stored, exhausted: exhausted, failed: failed,
		})
	}
}

func fakeAnchor(id string) types.MessageInfo {
	jid, _ := types.ParseJID(fakeBackfillChat)
	return types.MessageInfo{
		ID:        types.MessageID(id),
		Chat:      jid,
		Timestamp: time.Unix(1700000000, 0),
	}
}

func setFakeAnchor(env *fakeHistoryDeps, id string) {
	env.mu.Lock()
	env.anchor = fakeAnchor(id)
	env.mu.Unlock()
}

func setFakeSendErr(env *fakeHistoryDeps, err error) {
	env.mu.Lock()
	env.sendErr = err
	env.mu.Unlock()
}

func fakeSends(env *fakeHistoryDeps) []fakeHistorySend {
	env.mu.Lock()
	defer env.mu.Unlock()
	return append([]fakeHistorySend(nil), env.sends...)
}

func fakeEvents(env *fakeHistoryDeps) []fakeHistoryEvent {
	env.mu.Lock()
	defer env.mu.Unlock()
	return append([]fakeHistoryEvent(nil), env.events...)
}

func countPhase(events []fakeHistoryEvent, phase string) int {
	n := 0
	for _, e := range events {
		if e.phase == phase {
			n++
		}
	}
	return n
}

func lastEvent(events []fakeHistoryEvent, phase string) (fakeHistoryEvent, bool) {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].phase == phase {
			return events[i], true
		}
	}
	return fakeHistoryEvent{}, false
}

func startFakeBackfill(t *testing.T, env *fakeHistoryDeps) (*Api, string) {
	t.Helper()
	setFakeAnchor(env, "m0")
	a := &Api{}
	if err := a.RequestHistorySync(fakeBackfillChat, 50); err != nil {
		t.Fatalf("RequestHistorySync: %v", err)
	}
	sends := fakeSends(env)
	if len(sends) != 1 {
		t.Fatalf("want 1 initial request, got %d", len(sends))
	}
	return a, sends[0].requestID
}

func TestHistoryBackfillChainsPagesWithOneSession(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	// Page 1 answered: rows stored and the oldest local anchor moved back.
	setFakeAnchor(env, "m1")
	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 50, false)

	sends := fakeSends(env)
	if len(sends) != 2 {
		t.Fatalf("non-exhausted chunk must request the next page, got %d sends", len(sends))
	}
	if sends[1].anchorID != "m1" || sends[1].count != 50 {
		t.Fatalf("next page must reuse the new anchor/count: %+v", sends[1])
	}
	if sends[1].requestID == sessionID {
		t.Fatal("each page needs its own message ID so the phone can correlate it")
	}
	events := fakeEvents(env)
	if countPhase(events, "started") != 1 || countPhase(events, "done") != 0 {
		t.Fatalf("chaining must not emit a second started or an early done: %+v", events)
	}
	chunk, ok := lastEvent(events, "chunk")
	if !ok || chunk.stored != 50 || chunk.exhausted || chunk.sessionID != sessionID {
		t.Fatalf("bad chunk event: %+v (found=%v)", chunk, ok)
	}

	// Page 2 says there is no more history.
	setFakeAnchor(env, "m2")
	a.handleHistoryBackfillChunk(a.pendingBackfills[sends[1].requestID], sends[1].requestID, 50, true)
	sends = fakeSends(env)
	if len(sends) != 2 {
		t.Fatalf("exhausted page must stop chaining, got %d sends", len(sends))
	}
	events = fakeEvents(env)
	if countPhase(events, "started") != 1 || countPhase(events, "done") != 1 {
		t.Fatalf("want exactly one started and one done: %+v", events)
	}
	chunk, _ = lastEvent(events, "chunk")
	if chunk.stored != 100 || !chunk.exhausted {
		t.Fatalf("chunk must carry the real accumulated count: %+v", chunk)
	}
	done, _ := lastEvent(events, "done")
	if done.stored != 100 || !done.exhausted || done.failed || done.sessionID != sessionID {
		t.Fatalf("bad final done: %+v", done)
	}
	if len(a.pendingBackfills) != 0 {
		t.Fatalf("finished session must be retired, got %d entries", len(a.pendingBackfills))
	}
}

func TestHistoryBackfillStopsOnExhaustedFirstChunk(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 12, true)

	if got := len(fakeSends(env)); got != 1 {
		t.Fatalf("exhausted first chunk must not request another page, got %d", got)
	}
	events := fakeEvents(env)
	if countPhase(events, "done") != 1 {
		t.Fatalf("want exactly one done: %+v", events)
	}
	done, _ := lastEvent(events, "done")
	if done.stored != 12 || !done.exhausted || done.failed {
		t.Fatalf("bad exhausted done: %+v", done)
	}
	if env.waits != 0 {
		t.Fatalf("exhausted page must not wait for a next page")
	}
}

func TestHistoryBackfillStopsAtPageCap(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	requestID := sessionID
	for i := 1; i < maxBackfillPages; i++ {
		setFakeAnchor(env, "m"+strconv.Itoa(i))
		a.handleHistoryBackfillChunk(a.pendingBackfills[requestID], requestID, 50, false)
		sends := fakeSends(env)
		requestID = sends[len(sends)-1].requestID
	}
	if got := len(fakeSends(env)); got != maxBackfillPages {
		t.Fatalf("want %d pages before the cap, got %d", maxBackfillPages, got)
	}

	// One more non-exhausted chunk hits the cap: stop, but do not claim the
	// phone said "no more messages".
	setFakeAnchor(env, "m-cap")
	a.handleHistoryBackfillChunk(a.pendingBackfills[requestID], requestID, 50, false)

	if got := len(fakeSends(env)); got != maxBackfillPages {
		t.Fatalf("cap must stop further requests, got %d", got)
	}
	events := fakeEvents(env)
	if countPhase(events, "done") != 1 {
		t.Fatalf("want exactly one done at the cap: %+v", events)
	}
	done, _ := lastEvent(events, "done")
	if done.exhausted || done.failed || done.stored != maxBackfillPages*50 {
		t.Fatalf("capped done must be honest and cumulative: %+v", done)
	}
}

func TestHistoryBackfillNoDoubleDone(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	a.finishHistoryBackfill(sessionID, false, false)
	a.finishHistoryBackfill(sessionID, true, false)
	// A late chunk from a retired session must not resurrect it.
	a.handleHistoryBackfillChunk(&historyBackfill{requestID: "stale", sessionID: "stale"}, "stale", 9, true)

	events := fakeEvents(env)
	if countPhase(events, "done") != 1 || countPhase(events, "chunk") != 0 {
		t.Fatalf("exactly one done and no post-finish chunk: %+v", events)
	}
	done, _ := lastEvent(events, "done")
	if done.exhausted || done.failed {
		t.Fatalf("first finish wins: %+v", done)
	}
}

func TestHistoryBackfillTimeoutFinishesHonestly(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	// Simulate the single overall timer firing after some pages were stored.
	setFakeAnchor(env, "m1")
	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 50, false)
	lastRequestID := fakeSends(env)[1].requestID
	setFakeAnchor(env, "m2")
	a.handleHistoryBackfillChunk(a.pendingBackfills[lastRequestID], lastRequestID, 25, false)
	a.finishHistoryBackfill(sessionID, false, true)

	events := fakeEvents(env)
	if countPhase(events, "done") != 1 {
		t.Fatalf("timeout must emit exactly one done: %+v", events)
	}
	done, _ := lastEvent(events, "done")
	if done.exhausted || !done.failed || done.stored != 75 {
		t.Fatalf("timeout must not claim exhaustion: %+v", done)
	}
}

func TestHistoryBackfillNoProgressStops(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	// Anchor unchanged: requesting it again would loop forever.
	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 0, false)

	if got := len(fakeSends(env)); got != 1 {
		t.Fatalf("no progress must stop chaining, got %d sends", got)
	}
	events := fakeEvents(env)
	done, ok := lastEvent(events, "done")
	if !ok || done.exhausted || done.failed || countPhase(events, "done") != 1 {
		t.Fatalf("no-progress stop must be honest: %+v", events)
	}
}

func TestHistoryBackfillAnchorErrorFinishesFailed(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	// A store failure while locating the next anchor must not be reported as
	// a successful load.
	env.anchorErr = errors.New("store failure")
	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 50, false)

	if got := len(fakeSends(env)); got != 1 {
		t.Fatalf("anchor failure must stop chaining, got %d sends", got)
	}
	events := fakeEvents(env)
	done, ok := lastEvent(events, "done")
	if !ok || done.exhausted || !done.failed || countPhase(events, "done") != 1 {
		t.Fatalf("anchor failure must be honest: %+v", events)
	}
}

func TestHistoryBackfillSendFailureFinishes(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	setFakeSendErr(env, errors.New("send failed"))
	setFakeAnchor(env, "m1")
	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 50, false)

	events := fakeEvents(env)
	if countPhase(events, "done") != 1 {
		t.Fatalf("failed send must finish once: %+v", events)
	}
	done, _ := lastEvent(events, "done")
	if done.exhausted || !done.failed || done.stored != 50 {
		t.Fatalf("bad failure done: %+v", done)
	}
}

func TestHistoryBackfillLateChunkAccumulatesWithoutDoubleChain(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	setFakeAnchor(env, "m1")
	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 50, false)
	page2 := fakeSends(env)[1].requestID

	// A duplicate/late chunk from page 1 still counts, but must not schedule
	// a second next page.
	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 7, false)
	if got := len(fakeSends(env)); got != 2 {
		t.Fatalf("late chunk must not double-chain, got %d sends", got)
	}

	setFakeAnchor(env, "m2")
	a.handleHistoryBackfillChunk(a.pendingBackfills[page2], page2, 5, true)

	done, _ := lastEvent(fakeEvents(env), "done")
	if done.stored != 62 || !done.exhausted {
		t.Fatalf("late chunk must be included in the real count: %+v", done)
	}
}

func TestHistoryBackfillForUsesStableSessionID(t *testing.T) {
	env := &fakeHistoryDeps{}
	installFakeHistoryDeps(t, env)
	a, sessionID := startFakeBackfill(t, env)

	setFakeAnchor(env, "m1")
	a.handleHistoryBackfillChunk(a.pendingBackfills[sessionID], sessionID, 50, false)
	page2 := fakeSends(env)[1].requestID

	syncEvent := &events.HistorySync{
		Data: &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum()},
		Notification: &waE2E.HistorySyncNotification{
			PeerDataRequestSessionID: proto.String(page2),
		},
	}
	_, gotSession, ok := a.historyBackfillFor(syncEvent)
	if !ok || gotSession != sessionID {
		t.Fatalf("per-page ID %q must map to logical session %q, got %q (ok=%v)",
			page2, sessionID, gotSession, ok)
	}
}

// --- History storage (edits, ordering) with in-memory fakes ----------------
// No whatsmeow client, no network and no SQLite: storeHistoryMessagesWith
// takes its side effects as a historyDeps value.

// fakeHistoryRow is one in-memory message row.
type fakeHistoryRow struct {
	chat, sender, text string
	ts                 int64
	edited             bool
}

// fakeHistoryStore is an in-memory historyStore: it keeps one row per message
// ID and records the mutations it applies so tests can assert their order.
type fakeHistoryStore struct {
	mu      sync.Mutex
	rows    map[string]*fakeHistoryRow
	calls   []string // "<kind>:<target>" in call order
	updates []string // edit texts in applied order
}

func newFakeHistoryStore() *fakeHistoryStore {
	return &fakeHistoryStore{rows: map[string]*fakeHistoryRow{}}
}

func (f *fakeHistoryStore) GetDecodedMessage(chatJID, messageID string) (*store.DecodedMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if row, ok := f.rows[messageID]; !ok || row.chat != chatJID {
		return nil, sql.ErrNoRows
	}
	return &store.DecodedMessage{}, nil
}

func (f *fakeHistoryStore) GetMessageWithMediaByID(messageID string) (*store.ExtendedMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.rows[messageID]; !ok {
		return nil, sql.ErrNoRows
	}
	return &store.ExtendedMessage{}, nil
}

func (f *fakeHistoryStore) UpdateMessageContent(messageID string, content *waE2E.Message, parsedHTML string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	text := fakeMessageText(content)
	if text == "" {
		text = parsedHTML
	}
	row, ok := f.rows[messageID]
	if !ok {
		return nil // the real store updates zero rows without an error
	}
	if text != "" {
		row.text = text
		row.edited = true
		f.updates = append(f.updates, text)
	}
	return nil
}

func (f *fakeHistoryStore) ProcessMessageEvent(_ context.Context, _ wastore.LIDStore, msg *events.Message, parsedHTML string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	kind, id := "message", msg.Info.ID
	if p := msg.Message.GetProtocolMessage(); p != nil {
		kind, id = p.GetType().String(), p.GetKey().GetID()
	} else if r := msg.Message.GetReactionMessage(); r != nil {
		kind, id = "reaction", r.GetKey().GetID()
	}
	f.calls = append(f.calls, kind+":"+id)
	if kind != "message" {
		return id // mutations never insert a row
	}
	text := fakeMessageText(msg.Message)
	if text == "" {
		text = parsedHTML
	}
	f.rows[id] = &fakeHistoryRow{
		chat: msg.Info.Chat.String(), sender: msg.Info.Sender.String(),
		text: text, ts: msg.Info.Timestamp.Unix(),
	}
	return id
}

func (f *fakeHistoryStore) callIndex(want string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.calls {
		if c == want {
			return i
		}
	}
	return -1
}

func fakeMessageText(m *waE2E.Message) string {
	if m == nil {
		return ""
	}
	if m.GetConversation() != "" {
		return m.GetConversation()
	}
	return m.GetExtendedTextMessage().GetText()
}

// fakeHistoryParse mirrors ParseWebMessage for the fields history storage
// uses (chat, ID, timestamp, raw message) without a whatsmeow client.
func fakeHistoryParse(chatJID types.JID, webMsg *waWeb.WebMessageInfo) (*events.Message, error) {
	info := types.MessageInfo{
		MessageSource: types.MessageSource{Chat: chatJID, IsFromMe: webMsg.GetKey().GetFromMe()},
		ID:            webMsg.GetKey().GetID(),
		Timestamp:     time.Unix(int64(webMsg.GetMessageTimestamp()), 0),
	}
	info.Sender = chatJID
	return &events.Message{Info: info, Message: webMsg.GetMessage()}, nil
}

func newFakeHistoryDeps(ms *fakeHistoryStore) historyDeps {
	return historyDeps{
		ctx:   context.Background(),
		parse: fakeHistoryParse,
		store: ms,
		html:  (&Api{}).processMessageText,
	}
}

func webHistoryMsg(id string, chat types.JID, ts int64, msg *waE2E.Message) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{
			ID:        proto.String(id),
			RemoteJID: proto.String(chat.String()),
		},
		MessageTimestamp: proto.Uint64(uint64(ts)),
		Message:          msg,
	}}
}

func editEnvelope(target, text string) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		Key:           &waCommon.MessageKey{ID: proto.String(target)},
		EditedMessage: &waE2E.Message{Conversation: proto.String(text)},
	}}
}

func revokeEnvelope(target string) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		Key:  &waCommon.MessageKey{ID: proto.String(target)},
	}}
}

func reactionEntry(target, emoji string) *waE2E.Message {
	return &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key:  &waCommon.MessageKey{ID: proto.String(target)},
		Text: proto.String(emoji),
	}}
}

func TestHistoryOrphanEditStoredUnderTargetID(t *testing.T) {
	ms := newFakeHistoryStore()
	chat := types.NewJID("111", types.DefaultUserServer)
	msgs := []*waHistorySync.HistorySyncMsg{
		webHistoryMsg("e1", chat, 100, editEnvelope("gone", "orphan edit")),
	}
	stored, failed := storeHistoryMessagesWith(newFakeHistoryDeps(ms), chat, msgs)
	if stored != 1 || failed != 0 {
		t.Fatalf("stored %d failed %d", stored, failed)
	}
	row := ms.rows["gone"]
	if row == nil || !row.edited || row.text != "orphan edit" {
		t.Fatalf("orphan edit row: %+v", row)
	}
	if ms.rows["e1"] != nil {
		t.Fatal("edit envelope stored as a row")
	}
}

func TestHistoryEditUpdatesExistingTargetInPlace(t *testing.T) {
	ms := newFakeHistoryStore()
	chat := types.NewJID("111", types.DefaultUserServer)
	ms.rows["m1"] = &fakeHistoryRow{chat: chat.String(), sender: "222@s.whatsapp.net", text: "original", ts: 50}
	msgs := []*waHistorySync.HistorySyncMsg{
		webHistoryMsg("e1", chat, 120, editEnvelope("m1", "edited")),
	}
	if stored, _ := storeHistoryMessagesWith(newFakeHistoryDeps(ms), chat, msgs); stored != 0 {
		t.Fatalf("an in-place edit stored %d new rows", stored)
	}
	row := ms.rows["m1"]
	if row.text != "edited" || !row.edited {
		t.Fatalf("edit not applied: %+v", row)
	}
	if row.chat != chat.String() || row.sender != "222@s.whatsapp.net" || row.ts != 50 {
		t.Fatalf("edit clobbered metadata: %+v", row)
	}
	if len(ms.calls) != 0 {
		t.Fatalf("edit went through the insert path: %v", ms.calls)
	}
}

func TestHistoryEditsAppliedInMessageTimeOrder(t *testing.T) {
	ms := newFakeHistoryStore()
	chat := types.NewJID("111", types.DefaultUserServer)
	ms.rows["m1"] = &fakeHistoryRow{chat: chat.String(), text: "original", ts: 50}
	msgs := []*waHistorySync.HistorySyncMsg{
		webHistoryMsg("e2", chat, 200, editEnvelope("m1", "second")), // newest listed first
		webHistoryMsg("e1", chat, 100, editEnvelope("m1", "first")),
	}
	storeHistoryMessagesWith(newFakeHistoryDeps(ms), chat, msgs)
	if row := ms.rows["m1"]; row.text != "second" {
		t.Fatalf("newest edit lost: %+v", row)
	}
	if len(ms.updates) != 2 || ms.updates[0] != "first" || ms.updates[1] != "second" {
		t.Fatalf("edits applied out of order: %v", ms.updates)
	}
}

func TestHistoryMutationsAppliedAfterTarget(t *testing.T) {
	ms := newFakeHistoryStore()
	chat := types.NewJID("111", types.DefaultUserServer)
	msgs := []*waHistorySync.HistorySyncMsg{
		webHistoryMsg("r1", chat, 10, revokeEnvelope("m1")),
		webHistoryMsg("x1", chat, 20, reactionEntry("m1", "👍")),
		webHistoryMsg("m1", chat, 30, &waE2E.Message{Conversation: proto.String("hello")}),
	}
	storeHistoryMessagesWith(newFakeHistoryDeps(ms), chat, msgs)
	if ms.rows["m1"] == nil {
		t.Fatal("target not stored")
	}
	target := ms.callIndex("message:m1")
	revoke := ms.callIndex("REVOKE:m1")
	reaction := ms.callIndex("reaction:m1")
	if target < 0 || revoke < target || reaction < target {
		t.Fatalf("mutations applied before their target: target=%d revoke=%d reaction=%d (%v)",
			target, revoke, reaction, ms.calls)
	}
}

// --- Avatar fetch backoff --------------------------------------------------

func TestAvatarBackoffState(t *testing.T) {
	now := time.Now()
	a := &Api{}
	const jid = "a@s.whatsapp.net"
	if a.avatarSkip(jid, now) {
		t.Fatal("an unknown JID must be fetched")
	}

	// The server says there is no avatar: skipped until the picture changes.
	a.recordAvatarResult(jid, false, false, true)
	if !a.avatarSkip(jid, now) {
		t.Fatal("a JID without an avatar must be skipped")
	}
	a.clearAvatarState(jid)
	if a.avatarSkip(jid, now) {
		t.Fatal("a picture change must clear the state")
	}

	// Offline failure: retried after Connected, not backed off.
	const off = "b@s.whatsapp.net"
	a.recordAvatarResult(off, true, true, false)
	if !a.avatarRetry[off] {
		t.Fatal("offline failure not queued for retry")
	}
	if _, ok := a.avatarFailed[off]; ok || a.avatarSkip(off, now) {
		t.Fatal("offline failure must not back off")
	}

	// Online failure: backed off, then the backoff expires.
	const fail = "c@s.whatsapp.net"
	a.recordAvatarResult(fail, true, false, false)
	if !a.avatarSkip(fail, now) {
		t.Fatal("online failure must back off")
	}
	if a.avatarSkip(fail, time.Now().Add(avatarBackoff+time.Second)) {
		t.Fatal("backoff must expire")
	}

	// Retries are bounded: after maxAvatarRetries the JID is given up.
	for range maxAvatarRetries {
		a.recordAvatarResult(fail, true, false, false)
	}
	if !a.avatarSkip(fail, time.Now().Add(avatarBackoff+time.Second)) {
		t.Fatal("retries are not bounded")
	}

	// A success clears everything.
	const ok = "d@s.whatsapp.net"
	a.recordAvatarResult(ok, true, false, false)
	a.recordAvatarResult(ok, false, false, false)
	if a.avatarSkip(ok, now) {
		t.Fatal("success must clear the backoff")
	}
}
