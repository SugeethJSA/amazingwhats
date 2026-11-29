package api

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/polymorfa/hypermeow/types"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// BackfillAllResult is the honest outcome of one BackfillAllGroups run.
//
// Groups is the number of real group JIDs we actually attempted (after
// filtering and de-duplication). Started + Skipped + Failed + TimedOut always
// equals Groups: no outcome is counted twice and success is never fabricated.
// Skipped is reserved for genuinely ineligible chats (none are expected); a
// chat that could not get a request slot before the hard deadline is TimedOut.
type BackfillAllResult struct {
	Groups   int      `json:"groups"`
	Started  int      `json:"started"`
	Skipped  int      `json:"skipped"`
	Failed   int      `json:"failed"`
	TimedOut int      `json:"timedOut"`
	Sessions []string `json:"sessions,omitempty"`
}

// BackfillChatProgress is one real chat's live row in the dedicated progress
// window. Every field is derived from an actual joined group or an actual
// wa:history_backfill event; nothing here is invented or incremented locally.
type BackfillChatProgress struct {
	JID       string `json:"jid"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	Stored    int    `json:"stored"`
	SessionID string `json:"sessionID,omitempty"`
	Error     string `json:"error,omitempty"`
	Stalled   bool   `json:"stalled"`
}

// BackfillProgress is the payload of every wa:backfill_all_progress event.
// It carries the honest aggregate counts plus the real per-chat rows so a
// second window can render live progress without inventing any state.
type BackfillProgress struct {
	Phase        string                 `json:"phase"`
	Groups       int                    `json:"groups"`
	Started      int                    `json:"started"`
	Skipped      int                    `json:"skipped"`
	Failed       int                    `json:"failed"`
	TimedOut     int                    `json:"timedOut"`
	Done         bool                   `json:"done"`
	RequestsDone bool                   `json:"requestsDone"`
	TotalStored  int                    `json:"totalStored"`
	Stalled      int                    `json:"stalled"`
	Chats        []BackfillChatProgress `json:"chats"`
}

// backfillHistoryEvent is the decoded shape of an existing wa:history_backfill
// event. history_sync.go is not modified: we observe the events it already
// publishes and correlate sessionID -> chatJID from them.
type backfillHistoryEvent struct {
	chatJID   string
	sessionID string
	phase     string
	stored    int
	exhausted bool
	failed    bool
	done      bool
}

const (
	// Same page size the per-chat "Load older" action uses.
	backfillAllPageSize = 50
	// Bounded by the existing per-chat concurrency cap. We never spawn one
	// goroutine per group: at most maxConcurrentBackfills workers exist.
	backfillAllWorkers = maxConcurrentBackfills
	// A little above historyBackfillMinInterval (2s) so a requeued chat lands
	// after the global rate-limit window has actually opened. The wait is
	// bounded and the chat goes to the BACK of the work deque — it is never
	// retried in place and never silently dropped.
	backfillAllRetryWait = 2100 * time.Millisecond
	// Hard ceiling on request issuing. Every chat that has not obtained a real
	// request slot by then is reported as timedOut (honest terminal state) so a
	// busy phone can never make this loop forever.
	backfillAllRunDeadline = 10 * time.Minute
	// The honest detail attached to a deadline-exhausted chat. It never claims
	// the chat was skipped or that any messages were stored.
	backfillAllTimeoutDetail = "The 10-minute deadline was reached before this chat could be started. Try another backfill run."
)

var (
	// An active session with no new wa:history_backfill chunk for this long is
	// flagged stalled. The session itself is left alone: the phone may just be
	// slow. The flag clears on the next chunk or on done.
	backfillAllStallAfter = 30 * time.Second
	// How often the stall watcher re-checks live sessions.
	backfillAllStallTick = 5 * time.Second
	// Final safety net for the background listener: the request deadline plus
	// the longest per-session timeout and a little slack. By then every session
	// has either settled or hit its own timeout, so the watcher can be torn down.
	backfillAllFinalSafety = backfillAllRunDeadline + historyBackfillTimeout + 30*time.Second

	// Injectable so offline tests never sleep or wait on real clocks.
	backfillAllNow   = time.Now
	backfillAllSleep = time.Sleep
)

// Thin seams around the WhatsApp and per-chat backfill calls. Production uses
// the real implementations; offline tests replace them with in-memory fakes so
// no network or database is involved.
var (
	backfillAllListJoinedGroups = func(a *Api) ([]*types.GroupInfo, error) {
		if a == nil || a.waClient == nil {
			return nil, errors.New("not connected")
		}
		return a.waClient.GetJoinedGroups(a.ctx)
	}

	// Reuse the existing per-chat path verbatim. It owns dedupe, the
	// max-concurrent cap, the global rate limit and the chained paging.
	backfillAllRequest = func(a *Api, chatJID string, count int) error {
		return a.RequestHistorySync(chatJID, count)
	}

	// RequestHistorySync returns only an error, so the most we can honestly
	// report is the session ID that is actually registered for this chat. A
	// fast-completing session may already be retired; an empty ID is omitted.
	backfillAllSessionForChat = func(a *Api, chatJID string) string {
		if a == nil {
			return ""
		}
		a.historyBackfillMu.Lock()
		defer a.historyBackfillMu.Unlock()
		return a.backfillByChat[chatJID]
	}

	// The progress event is emitted as a typed struct so both the main window
	// and the dedicated progress window receive identical, honest data.
	backfillAllEmitter = func(a *Api, progress BackfillProgress) {
		if a == nil || a.app == nil {
			return
		}
		a.app.Event.Emit("wa:backfill_all_progress", progress)
	}

	// Subscribe to the EXISTING wa:history_backfill stream. The returned func
	// unsubscribes. Nil-safe for offline tests (no app, no events).
	backfillAllWatchHistory = func(a *Api, handle func(backfillHistoryEvent)) func() {
		if a == nil || a.app == nil {
			return func() {}
		}
		return a.app.Event.On("wa:history_backfill", func(event *application.CustomEvent) {
			if e, ok := decodeBackfillHistoryEvent(event.Data); ok {
				handle(e)
			}
		})
	}

	// Window visibility is a seam so offline tests can assert exactly when the
	// shared window is shown/hidden (including that a rejected run does not
	// touch it) without constructing a real WebviewWindow.
	backfillAllSetWindowVisible = func(a *Api, show bool) {
		a.showBackfillWindow(show)
	}

	// The stall watcher is a seam: production starts a real ticker; offline
	// tests replace it with a no-op and drive checkStalls explicitly.
	backfillAllStartWatchers = func(r *backfillAllRun) {
		ticker := time.NewTicker(backfillAllStallTick)
		requestDeadline := time.NewTimer(backfillAllRunDeadline)
		finalSafety := time.NewTimer(backfillAllFinalSafety)
		go func() {
			defer ticker.Stop()
			defer requestDeadline.Stop()
			defer finalSafety.Stop()
			for {
				select {
				case <-ticker.C:
					if r.checkStalls(backfillAllNow()) {
						emitBackfillProgress(r.api, r, r.currentPhase())
					}
					r.maybeFinish()
				case <-requestDeadline.C:
					// Stop issuing new requests. Workers/schedulers drain the
					// remaining deque items as honest timedOut outcomes.
					r.expireQueue()
				case <-finalSafety.C:
					// Sessions have had their own timeout window too: tear down
					// the listener even if a terminal event never arrived.
					r.forceFinish()
					return
				case <-r.stop:
					return
				}
			}
		}()
	}
)

// decodeBackfillHistoryEvent accepts the shapes Wails can deliver to a Go
// listener: the original map[string]any, a JSON payload, or a struct round trip.
func decodeBackfillHistoryEvent(data any) (backfillHistoryEvent, bool) {
	var e backfillHistoryEvent
	var m map[string]any
	switch v := data.(type) {
	case map[string]any:
		m = v
	case []byte:
		if json.Unmarshal(v, &m) != nil {
			return e, false
		}
	case string:
		if json.Unmarshal([]byte(v), &m) != nil {
			return e, false
		}
	default:
		b, err := json.Marshal(data)
		if err != nil || json.Unmarshal(b, &m) != nil {
			return e, false
		}
	}
	str := func(key string) string {
		if s, ok := m[key].(string); ok {
			return s
		}
		return ""
	}
	num := func(key string) int {
		switch n := m[key].(type) {
		case int:
			return n
		case int64:
			return int(n)
		case float64:
			return int(n)
		case json.Number:
			i, _ := n.Int64()
			return int(i)
		}
		return 0
	}
	flag := func(key string) bool {
		b, _ := m[key].(bool)
		return b
	}
	e.chatJID = str("chatJID")
	e.sessionID = str("sessionID")
	e.phase = str("phase")
	e.stored = num("stored")
	e.exhausted = flag("exhausted")
	e.failed = flag("failed")
	e.done = flag("done") || e.phase == "done"
	if e.phase == "" {
		return e, false
	}
	return e, true
}

// backfillChatState is the mutable per-chat row owned by one run.
type backfillChatState struct {
	jid          string
	name         string
	typ          string
	status       string
	stored       int
	sessionID    string
	err          string
	stalled      bool
	lastActivity time.Time
}

// backfillChatsFromGroups derives the initial queued rows from the REAL joined
// group list. Only group JIDs are eligible (matching BackfillAllGroups) and a
// defensive de-dup keeps every row unique. type is computed from the JID server
// so a non-group would be labelled honestly rather than fabricated as a group.
func backfillChatsFromGroups(groups []*types.GroupInfo) []*backfillChatState {
	chats := make([]*backfillChatState, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		if g == nil || g.JID.IsEmpty() || g.JID.Server != types.GroupServer {
			continue
		}
		jid := g.JID.String()
		if _, duplicate := seen[jid]; duplicate {
			continue
		}
		seen[jid] = struct{}{}
		typ := "group"
		if g.JID.Server != types.GroupServer {
			typ = "contact"
		}
		chats = append(chats, &backfillChatState{
			jid: jid, name: g.Name, typ: typ, status: "queued",
		})
	}
	return chats
}

type backfillAllOutcome uint8

const (
	outcomeStarted backfillAllOutcome = iota
	outcomeSkipped
	outcomeFailed
	outcomeTimedOut
)

// backfillAllRun owns one run's honest state. Every mutation is under mu so
// worker goroutines and the event-listener goroutine cannot race.
type backfillAllRun struct {
	mu sync.Mutex

	api     *Api
	chats   []*backfillChatState
	byJID   map[string]*backfillChatState
	bySess  map[string]*backfillChatState
	active  map[string]struct{} // live session IDs
	stop    chan struct{}
	stopOne sync.Once
	unsub   func()

	groups   int
	started  int
	skipped  int
	failed   int
	timedOut int
	sessions []string

	// expired is closed once the hard request deadline is reached. Workers and
	// requeue schedulers check it before touching the deque so no chat is ever
	// requeued forever.
	expired    chan struct{}
	expireOnce sync.Once

	phase        string
	requestsDone bool
	finished     bool
}

func newBackfillAllRun(a *Api, chats []*backfillChatState) *backfillAllRun {
	r := &backfillAllRun{
		api: a, chats: chats,
		byJID:   make(map[string]*backfillChatState, len(chats)),
		bySess:  make(map[string]*backfillChatState),
		active:  make(map[string]struct{}),
		stop:    make(chan struct{}),
		expired: make(chan struct{}),
		phase:   "started",
	}
	for _, c := range chats {
		r.byJID[c.jid] = c
	}
	return r
}

func (r *backfillAllRun) result() BackfillAllResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	return BackfillAllResult{
		Groups: r.groups, Started: r.started, Skipped: r.skipped, Failed: r.failed,
		TimedOut: r.timedOut, Sessions: append([]string(nil), r.sessions...),
	}
}

func (r *backfillAllRun) currentPhase() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.phase
}

func (r *backfillAllRun) record(outcome backfillAllOutcome, jid, sessionID, errMsg string) {
	r.mu.Lock()
	switch outcome {
	case outcomeStarted:
		r.started++
		if sessionID != "" {
			r.sessions = append(r.sessions, sessionID)
		}
	case outcomeSkipped:
		r.skipped++
	case outcomeFailed:
		r.failed++
	case outcomeTimedOut:
		r.timedOut++
	}
	if c := r.byJID[jid]; c != nil {
		switch outcome {
		case outcomeStarted:
			c.status = "active"
			c.sessionID = sessionID
			c.err = ""
			c.stalled = false
			if sessionID != "" {
				r.bySess[sessionID] = c
			}
		case outcomeSkipped:
			c.status = "skipped"
			if errMsg != "" {
				c.err = errMsg
			}
		case outcomeFailed:
			c.status = "failed"
			if errMsg != "" {
				c.err = errMsg
			}
		case outcomeTimedOut:
			// An honest terminal state for a chat that never got a real
			// request slot before the deadline. It is NOT "skipped": the chat
			// was eligible, the phone was just too busy.
			c.status = "timed out"
			c.stalled = false
			if errMsg != "" {
				c.err = errMsg
			}
		}
	}
	r.mu.Unlock()
	emitBackfillProgress(r.api, r, "progress")
}

// markWaiting records a transient "cannot start right now" refusal. It changes
// only that chat's live row (to "waiting", with the real reason); it counts no
// outcome yet because the chat is going back into the deque.
func (r *backfillAllRun) markWaiting(jid, errMsg string) {
	r.mu.Lock()
	if c := r.byJID[jid]; c != nil {
		c.status = "waiting"
		c.err = errMsg
	}
	r.mu.Unlock()
	emitBackfillProgress(r.api, r, "progress")
}

// isExpired reports whether the hard request deadline has been reached.
func (r *backfillAllRun) isExpired() bool {
	select {
	case <-r.expired:
		return true
	default:
		return false
	}
}

// expireQueue closes the request-issuing gate. It does NOT assign outcomes:
// every remaining deque item is drained by its worker/scheduler, which records
// an honest timedOut result exactly once. That keeps each chat counted once.
func (r *backfillAllRun) expireQueue() {
	r.expireOnce.Do(func() { close(r.expired) })
	emitBackfillProgress(r.api, r, r.currentPhase())
}

// applyHistory folds one real wa:history_backfill event into the run. It
// returns true only when the event matched a chat we actually requested.
//
// `stored` in that event is ALREADY the session's accumulated total, so we take
// max(previous, event.stored) rather than adding: a duplicate/re-chunked event
// can never double count.
func (r *backfillAllRun) applyHistory(e backfillHistoryEvent, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	var c *backfillChatState
	if e.sessionID != "" {
		c = r.bySess[e.sessionID]
	}
	// A JID-only fallback would attribute another run's (or a manual
	// backfill's) events to a chat this run may have skipped. Only a session
	// this run actually started may update per-chat progress.
	if c == nil {
		return false
	}
	if e.sessionID != "" {
		r.bySess[e.sessionID] = c
		c.sessionID = e.sessionID
	}
	if e.stored > c.stored {
		c.stored = e.stored
	}
	c.lastActivity = now
	c.stalled = false
	if e.done {
		delete(r.active, e.sessionID)
		if e.failed {
			c.status = "failed"
		} else {
			c.status = "done"
		}
		return true
	}
	// "started" and "chunk" both mean this chat is genuinely in flight.
	r.active[e.sessionID] = struct{}{}
	c.status = "active"
	return true
}

// checkStalls flags active sessions whose last real chunk is older than the
// bounded interval. It never touches the underlying backfill session: a stall
// is an observation, not an intervention. Returns true if any flag changed.
func (r *backfillAllRun) checkStalls(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for sid := range r.active {
		c := r.bySess[sid]
		if c == nil || c.status == "done" || c.status == "failed" {
			delete(r.active, sid)
			continue
		}
		if !c.stalled && now.Sub(c.lastActivity) >= backfillAllStallAfter {
			c.stalled = true
			changed = true
		}
	}
	return changed
}

func (r *backfillAllRun) progress(phase string) BackfillProgress {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := BackfillProgress{
		Phase: phase, Groups: r.groups, Started: r.started,
		Skipped: r.skipped, Failed: r.failed, TimedOut: r.timedOut,
		Done: phase == "done", RequestsDone: r.requestsDone,
		Chats: make([]BackfillChatProgress, 0, len(r.chats)),
	}
	for _, c := range r.chats {
		p.Chats = append(p.Chats, BackfillChatProgress{
			JID: c.jid, Name: c.name, Type: c.typ, Status: c.status,
			Stored: c.stored, SessionID: c.sessionID, Error: c.err, Stalled: c.stalled,
		})
		p.TotalStored += c.stored
		if c.stalled {
			p.Stalled++
		}
	}
	return p
}

func (r *backfillAllRun) markRequestsDone() {
	r.mu.Lock()
	r.requestsDone = true
	r.phase = "done"
	r.mu.Unlock()
	emitBackfillProgress(r.api, r, "done")
	r.maybeFinish()
}

// maybeFinish hides the window only once request issuing is done AND every
// started session has emitted a terminal event. This keeps the window live
// while the phone is still sending chunks instead of vanishing the moment the
// requests were dispatched.
func (r *backfillAllRun) maybeFinish() {
	r.mu.Lock()
	if !r.requestsDone || len(r.active) > 0 || r.finished {
		r.mu.Unlock()
		return
	}
	r.finished = true
	r.mu.Unlock()
	r.forceFinish()
}

// forceFinish is the bounded safety net: it always tears down watchers and
// hides the window, even if a terminal event never arrived.
func (r *backfillAllRun) forceFinish() {
	r.stopOne.Do(func() { close(r.stop) })
	r.mu.Lock()
	unsub := r.unsub
	r.unsub = nil
	r.mu.Unlock()
	if unsub != nil {
		unsub()
	}
	backfillRunMu.Lock()
	current := activeBackfillRun == r
	backfillRunMu.Unlock()
	// Never hide the shared window on behalf of an older run: a newer run may
	// be using it right now.
	if current && r.api != nil {
		backfillAllSetWindowVisible(r.api, false)
	}
	backfillRunMu.Lock()
	if activeBackfillRun == r {
		activeBackfillRun = nil
	}
	backfillRunMu.Unlock()
}

var (
	backfillRunMu        sync.RWMutex
	activeBackfillRun    *backfillAllRun
	lastBackfillProgress BackfillProgress
)

func emitBackfillProgress(a *Api, r *backfillAllRun, phase string) {
	p := r.progress(phase)
	backfillRunMu.Lock()
	lastBackfillProgress = p
	backfillRunMu.Unlock()
	// A late watcher tick during shutdown must not emit into a torn-down event
	// system. The snapshot above is still recorded so a fresh window is honest.
	if a != nil && a.isShuttingDown() {
		return
	}
	backfillAllEmitter(a, p)
}

// GetBackfillProgress is a real binding used by the window's Refresh button
// and by a freshly opened window that missed the early events. It returns the
// last honestly emitted snapshot; when no run has happened yet it is idle.
func (a *Api) GetBackfillProgress() BackfillProgress {
	backfillRunMu.RLock()
	p := lastBackfillProgress
	backfillRunMu.RUnlock()
	if p.Chats == nil {
		p.Chats = []BackfillChatProgress{}
	}
	return p
}

// isBackfillAllRetryable classifies the explicit "cannot start right now"
// errors returned by registerHistoryBackfill (via RequestHistorySync). These
// are transient: another chat is in progress, the per-chat dedupe is busy, or
// the global rate-limit window is still open. They are NEVER terminal: the chat
// goes back into the deque after a bounded wait until it starts, fails for a
// real reason, or the hard deadline expires. history_sync.go is left untouched:
// these are its published
// error strings, matched by substring so a caller-added suffix cannot change
// the classification.
func isBackfillAllRetryable(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "already in progress") ||
		strings.Contains(msg, "too many history requests in progress") ||
		strings.Contains(msg, "rate limited")
}

// BackfillAllGroups enumerates every joined WhatsApp group and asks the phone
// for older messages in each one through the existing per-chat backfill path.
// Nothing is deleted, migrated or rewritten: every request only appends new
// rows via the normal history-sync insert path.
//
// Requests are issued by a small bounded worker pool (maxConcurrentBackfills),
// never one goroutine per group. The per-chat path still enforces dedupe, the
// concurrency cap and the global rate limit. A chat refused for one of those
// transient reasons is put back at the TAIL of the work deque after a bounded
// ~2.1s wait — it is never retried in place and never silently dropped. Only a
// real protocol error is terminal failed; a chat still dequeued when the hard
// deadline expires is honestly reported as timedOut. Nothing is ever counted
// as started unless RequestHistorySync succeeded.
//
// A dedicated progress window is shown for the whole operation (including the
// background chunks that arrive after this call returns) and hidden when all
// sessions settle.
func (a *Api) BackfillAllGroups() (BackfillAllResult, error) {
	var result BackfillAllResult

	// One logical operation at a time: this call returns when request issuing
	// finishes, but its sessions keep streaming. A second run would overwrite
	// the shared progress state and hide the shared window mid-flight.
	// Claim the single-run slot atomically: a second concurrent caller must be
	// rejected before it can enumerate groups or touch the shared window.
	backfillRunMu.Lock()
	if activeBackfillRun != nil {
		backfillRunMu.Unlock()
		return result, errors.New("a backfill for all groups is already in progress")
	}
	activeBackfillRun = &backfillAllRun{}
	backfillRunMu.Unlock()

	groups, err := backfillAllListJoinedGroups(a)
	if err != nil {
		backfillRunMu.Lock()
		activeBackfillRun = nil
		backfillRunMu.Unlock()
		// Enumeration failed: there is no honest count to report.
		return result, err
	}

	chats := backfillChatsFromGroups(groups)
	jids := make([]string, 0, len(chats))
	for _, c := range chats {
		jids = append(jids, c.jid)
	}

	run := newBackfillAllRun(a, chats)
	run.groups = len(jids)

	backfillRunMu.Lock()
	activeBackfillRun = run
	lastBackfillProgress = BackfillProgress{Phase: "started", Chats: []BackfillChatProgress{}}
	backfillRunMu.Unlock()

	// Show first so the window is on screen before the first event is emitted.
	// Only a run that passed the single-run guard reaches this line.
	backfillAllSetWindowVisible(a, true)

	// Observe the EXISTING per-chat event stream. Correlation is done entirely
	// from those events; no history_sync.go change is needed.
	unsub := backfillAllWatchHistory(a, func(e backfillHistoryEvent) {
		if run.applyHistory(e, backfillAllNow()) {
			emitBackfillProgress(a, run, run.currentPhase())
		}
	})
	run.mu.Lock()
	if unsub == nil {
		unsub = func() {}
	}
	run.unsub = unsub
	run.mu.Unlock()
	backfillAllStartWatchers(run)

	// A "started" event with the discovered group count gives the window a
	// real baseline before any per-chat request is attempted.
	emitBackfillProgress(a, run, "started")

	if len(jids) == 0 {
		run.markRequestsDone()
		return run.result(), nil
	}

	// One deque of JIDs, drained by a bounded number of workers. outstanding
	// counts every chat that has NOT reached a terminal outcome yet (queued, in
	// flight, or sleeping before its requeue). It is only ever decremented, so
	// Wait can safely run concurrently with the workers.
	work := make(chan string, len(jids))
	var outstanding sync.WaitGroup
	outstanding.Add(len(jids))
	for _, jid := range jids {
		work <- jid
	}

	workers := backfillAllWorkers
	if workers < 1 {
		workers = 1
	}
	if workers > len(jids) {
		workers = len(jids)
	}

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for jid := range work {
				if run.isExpired() {
					run.record(outcomeTimedOut, jid, "", backfillAllTimeoutDetail)
					outstanding.Done()
					continue
				}
				err := backfillAllRequest(a, jid, backfillAllPageSize)
				switch {
				case err == nil:
					run.record(outcomeStarted, jid, backfillAllSessionForChat(a, jid), "")
					outstanding.Done()
				case isBackfillAllRetryable(err):
					run.markWaiting(jid, err.Error())
					// Bounded wait, then back to the TAIL of the deque. The
					// chat stays outstanding: it has no outcome yet.
					go func(jid string) {
						backfillAllSleep(backfillAllRetryWait)
						if run.isExpired() {
							run.record(outcomeTimedOut, jid, "", backfillAllTimeoutDetail)
							outstanding.Done()
							return
						}
						work <- jid
					}(jid)
				default:
					// A real protocol error will not improve by waiting.
					run.record(outcomeFailed, jid, "", err.Error())
					outstanding.Done()
				}
			}
		}()
	}

	// Close the deque only after every chat has settled — a scheduler may still
	// be sleeping, and sending on a closed channel would panic.
	allSettled := make(chan struct{})
	go func() { outstanding.Wait(); close(allSettled) }()
	<-allSettled
	close(work)
	wg.Wait()

	final := run.result()
	run.markRequestsDone()
	return final, nil
}

// ---- dedicated progress window -------------------------------------------

// The handle lives at package scope, like the call window: Wails binds every
// exported METHOD of the registered service, so the setter is a package-level
// function (not an Api method) and only cmd/run.go can inject the window.
var (
	backfillWindowMu sync.RWMutex
	backfillWindow   *application.WebviewWindow
)

// SetBackfillWindow injects the single hidden progress window created in
// cmd/run.go. Not an Api method, so it never becomes a JS binding.
func SetBackfillWindow(w *application.WebviewWindow) {
	backfillWindowMu.Lock()
	backfillWindow = w
	backfillWindowMu.Unlock()
}

func getBackfillWindow() *application.WebviewWindow {
	backfillWindowMu.RLock()
	w := backfillWindow
	backfillWindowMu.RUnlock()
	return w
}

// showBackfillWindow reveals or hides the dedicated window. Webview operations
// must run on Wails' main thread. Lifecycle-safe: it is a no-op after shutdown
// or when no window is injected, it re-checks the handle inside the queued
// callback (a destroyed/replaced window must not be touched), and it never
// lets a late callback panic bring down the app.
func (a *Api) showBackfillWindow(show bool) {
	if a == nil || a.isShuttingDown() {
		return
	}
	w := getBackfillWindow()
	if w == nil {
		return
	}
	// A watcher can outlive app.Run(); dispatching on a torn-down application
	// would panic before the callback even runs.
	defer func() { _ = recover() }()
	application.InvokeAsync(func() {
		// The handle may have been cleared while this callback waited on the
		// main thread. Touching that window would be use-after-destroy.
		if getBackfillWindow() != w {
			return
		}
		if show {
			w.UnMinimise()
			w.Show()
			w.Focus()
			return
		}
		w.Hide()
	})
}

// ShowBackfillWindow is the frontend-facing visibility control. Showing is
// owned exclusively by BackfillAllGroups (the single-run guard lives there),
// so a redundant/rejected ShowBackfillWindow(true) — for example a second
// Settings click while a run is active — never reveals or re-shows the shared
// window. Only an explicit false (hide) is honoured here; the window's own
// Close button uses CloseBackfillWindow below.
func (a *Api) ShowBackfillWindow(show bool) {
	if show {
		return
	}
	backfillAllSetWindowVisible(a, false)
}

// CloseBackfillWindow is the window's Close button. Hiding (rather than
// destroying) keeps the single window reusable for later runs; it is
// idempotent and safe to call repeatedly.
func (a *Api) CloseBackfillWindow() {
	backfillAllSetWindowVisible(a, false)
}
