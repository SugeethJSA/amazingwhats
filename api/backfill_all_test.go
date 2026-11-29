package api

import (
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polymorfa/hypermeow/types"
)

// These tests replace only the thin seams declared in backfill_all.go. They
// are deliberately not parallel: the seams are package-level variables, and
// sleep/clock/watcher are injected so no test ever waits in real time.

type backfillAllEvent struct {
	phase    string
	progress BackfillProgress
}

type backfillAllEnv struct {
	mu sync.Mutex

	groups  []*types.GroupInfo
	listErr error

	errFor     func(jid string) error
	sessionFor func(jid string) string
	calls      []string
	counts     []int
	attempts   map[string]int
	sleeps     []time.Duration

	events []backfillAllEvent

	// Injected history stream: the fake watcher exposes the handler so a test
	// can feed REAL-SHAPED wa:history_backfill events deterministically.
	emitHistory func(backfillHistoryEvent)
	watchCount  int
	unsubCount  int
	run         *backfillAllRun
	now         time.Time

	// Concurrency probe: the first two in-flight calls rendezvous so the test
	// observes real parallelism deterministically instead of relying on luck.
	probeConcurrency bool
	active           int32
	peak             int32
	gate             chan struct{}
	gateOnce         sync.Once
}

func installBackfillAllFakes(t *testing.T, env *backfillAllEnv) {
	t.Helper()
	if env.now.IsZero() {
		env.now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	oldList, oldReq, oldSession, oldEmit, oldSleep :=
		backfillAllListJoinedGroups, backfillAllRequest, backfillAllSessionForChat, backfillAllEmitter, backfillAllSleep
	oldWatch, oldWatchers, oldNow, oldStall :=
		backfillAllWatchHistory, backfillAllStartWatchers, backfillAllNow, backfillAllStallAfter
	backfillRunMu.Lock()
	oldActive, oldProgress := activeBackfillRun, lastBackfillProgress
	backfillRunMu.Unlock()
	t.Cleanup(func() {
		backfillRunMu.Lock()
		activeBackfillRun, lastBackfillProgress = oldActive, oldProgress
		backfillRunMu.Unlock()
		backfillAllListJoinedGroups, backfillAllRequest, backfillAllSessionForChat, backfillAllEmitter, backfillAllSleep =
			oldList, oldReq, oldSession, oldEmit, oldSleep
		backfillAllWatchHistory, backfillAllStartWatchers, backfillAllNow, backfillAllStallAfter =
			oldWatch, oldWatchers, oldNow, oldStall
	})

	backfillAllListJoinedGroups = func(a *Api) ([]*types.GroupInfo, error) {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.groups, env.listErr
	}

	backfillAllRequest = func(a *Api, jid string, count int) error {
		env.mu.Lock()
		env.calls = append(env.calls, jid)
		env.counts = append(env.counts, count)
		if env.attempts == nil {
			env.attempts = make(map[string]int)
		}
		env.attempts[jid]++
		errFor, gate, probe := env.errFor, env.gate, env.probeConcurrency
		env.mu.Unlock()

		if probe {
			cur := atomic.AddInt32(&env.active, 1)
			for {
				peak := atomic.LoadInt32(&env.peak)
				if cur <= peak || atomic.CompareAndSwapInt32(&env.peak, peak, cur) {
					break
				}
			}
			if cur <= 2 {
				select {
				case <-gate:
				case <-time.After(250 * time.Millisecond):
				}
			}
			if cur == 2 {
				env.gateOnce.Do(func() { close(gate) })
			}
			atomic.AddInt32(&env.active, -1)
		}

		if errFor != nil {
			return errFor(jid)
		}
		return nil
	}

	// Immediate no-op: tests assert that the retry wait was requested, never
	// actually spend 2.1 seconds.
	backfillAllSleep = func(d time.Duration) {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.sleeps = append(env.sleeps, d)
	}

	backfillAllSessionForChat = func(a *Api, jid string) string {
		env.mu.Lock()
		defer env.mu.Unlock()
		if env.sessionFor != nil {
			return env.sessionFor(jid)
		}
		return ""
	}

	backfillAllEmitter = func(a *Api, p BackfillProgress) {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.events = append(env.events, backfillAllEvent{phase: p.Phase, progress: p})
	}

	backfillAllWatchHistory = func(a *Api, handle func(backfillHistoryEvent)) func() {
		env.mu.Lock()
		env.emitHistory = handle
		env.watchCount++
		env.mu.Unlock()
		return func() {
			env.mu.Lock()
			env.unsubCount++
			env.mu.Unlock()
		}
	}

	// No ticker in tests: the run is captured so a test can drive checkStalls
	// with an injected clock instead of waiting five seconds.
	backfillAllStartWatchers = func(r *backfillAllRun) {
		env.mu.Lock()
		env.run = r
		env.mu.Unlock()
	}

	backfillAllNow = func() time.Time {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.now
	}
	backfillAllStallAfter = 30 * time.Second
}

func (e *backfillAllEnv) advance(d time.Duration) time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
	return e.now
}

func (e *backfillAllEnv) attempt(jid string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.attempts[jid]
}

func (e *backfillAllEnv) callSnapshot() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.calls...)
}

func (e *backfillAllEnv) countSnapshot() []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]int(nil), e.counts...)
}

func (e *backfillAllEnv) sleepSnapshot() []time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]time.Duration(nil), e.sleeps...)
}

func (e *backfillAllEnv) eventSnapshot() []backfillAllEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]backfillAllEvent(nil), e.events...)
}

func (e *backfillAllEnv) capturedRun() *backfillAllRun {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.run
}

func (e *backfillAllEnv) feed(evt backfillHistoryEvent) {
	e.mu.Lock()
	handle := e.emitHistory
	e.mu.Unlock()
	if handle != nil {
		handle(evt)
	}
}

func backfillGroupJID(jid string) *types.GroupInfo {
	parsed, err := types.ParseJID(jid)
	if err != nil {
		panic(err)
	}
	return &types.GroupInfo{JID: parsed}
}

func assertBackfillCounts(t *testing.T, r BackfillAllResult, groups, started, skipped, failed int) {
	t.Helper()
	if r.Groups != groups || r.Started != started || r.Skipped != skipped || r.Failed != failed {
		t.Fatalf("counts = {groups:%d started:%d skipped:%d failed:%d}, want {%d %d %d %d}",
			r.Groups, r.Started, r.Skipped, r.Failed, groups, started, skipped, failed)
	}
	if r.Started+r.Skipped+r.Failed != r.Groups {
		t.Fatalf("outcomes must sum to groups: %+v", r)
	}
}

func assertProgressCounts(t *testing.T, p BackfillProgress, groups, started, skipped, failed int) {
	t.Helper()
	if p.Groups != groups || p.Started != started || p.Skipped != skipped || p.Failed != failed {
		t.Fatalf("progress counts = {groups:%d started:%d skipped:%d failed:%d}, want {%d %d %d %d}",
			p.Groups, p.Started, p.Skipped, p.Failed, groups, started, skipped, failed)
	}
}

func assertRetryWaits(t *testing.T, env *backfillAllEnv, want int) {
	t.Helper()
	sleeps := env.sleepSnapshot()
	if len(sleeps) != want {
		t.Fatalf("retry waits = %d, want %d", len(sleeps), want)
	}
	for _, d := range sleeps {
		if d != backfillAllRetryWait {
			t.Fatalf("retry wait = %v, want %v", d, backfillAllRetryWait)
		}
	}
}

func TestBackfillAllGroupsEmpty(t *testing.T) {
	env := &backfillAllEnv{groups: nil}
	installBackfillAllFakes(t, env)

	res, err := (&Api{}).BackfillAllGroups()
	if err != nil {
		t.Fatalf("empty enumeration must not fail: %v", err)
	}
	assertBackfillCounts(t, res, 0, 0, 0, 0)
	if len(res.Sessions) != 0 {
		t.Fatalf("no chats started, so no sessions: %+v", res.Sessions)
	}
	if calls := env.callSnapshot(); len(calls) != 0 {
		t.Fatalf("no per-chat requests should be made: %v", calls)
	}
	assertRetryWaits(t, env, 0)
	events := env.eventSnapshot()
	if len(events) != 2 || events[0].phase != "started" || events[1].phase != "done" {
		t.Fatalf("want started + done with no progress for an empty run: %+v", events)
	}
	assertProgressCounts(t, events[1].progress, 0, 0, 0, 0)
	if len(events[1].progress.Chats) != 0 {
		t.Fatalf("no chats means an empty per-chat list: %+v", events[1].progress.Chats)
	}
}

func TestBackfillAllGroupsRetryThenSuccess(t *testing.T) {
	const jid = "111@g.us"
	env := &backfillAllEnv{groups: []*types.GroupInfo{backfillGroupJID(jid)}}
	env.errFor = func(string) error {
		if env.attempt(jid) <= 2 {
			return errors.New("history requests are rate limited; try again in a moment")
		}
		return nil
	}
	env.sessionFor = func(string) string { return "sess-111" }
	installBackfillAllFakes(t, env)

	res, err := (&Api{}).BackfillAllGroups()
	if err != nil {
		t.Fatal(err)
	}
	assertBackfillCounts(t, res, 1, 1, 0, 0)
	if got := env.attempt(jid); got != 3 {
		t.Fatalf("attempts = %d, want 3 (two retries)", got)
	}
	assertRetryWaits(t, env, 2)
	if len(res.Sessions) != 1 || res.Sessions[0] != "sess-111" {
		t.Fatalf("started chat must carry its real session: %+v", res.Sessions)
	}
}

func TestBackfillAllGroupsRetryExhaustedSkipped(t *testing.T) {
	const jid = "111@g.us"
	env := &backfillAllEnv{groups: []*types.GroupInfo{backfillGroupJID(jid)}}
	env.errFor = func(string) error {
		return errors.New("too many history requests in progress")
	}
	installBackfillAllFakes(t, env)

	res, err := (&Api{}).BackfillAllGroups()
	if err != nil {
		t.Fatal(err)
	}
	assertBackfillCounts(t, res, 1, 0, 1, 0)
	if got, want := env.attempt(jid), 1+backfillAllMaxRetries; got != want {
		t.Fatalf("attempts = %d, want bounded cap %d", got, want)
	}
	assertRetryWaits(t, env, backfillAllMaxRetries)
	if len(res.Sessions) != 0 {
		t.Fatalf("a skipped chat must not report a session: %+v", res.Sessions)
	}
}

func TestBackfillAllGroupsFiltersAndCountsHonestly(t *testing.T) {
	groupJIDs := []string{
		"111@g.us",
		"222@g.us",
		"333@g.us",
		"444@g.us",
		"555@g.us",
	}
	env := &backfillAllEnv{
		groups: []*types.GroupInfo{
			backfillGroupJID(groupJIDs[0]),
			backfillGroupJID(groupJIDs[1]),
			backfillGroupJID(groupJIDs[2]),
			backfillGroupJID(groupJIDs[3]),
			backfillGroupJID(groupJIDs[4]),
			backfillGroupJID(groupJIDs[0]),          // duplicate
			backfillGroupJID("1234@s.whatsapp.net"), // not a group
			nil,                                     // skipped defensively
		},
	}
	env.errFor = func(jid string) error {
		switch jid {
		case groupJIDs[0]:
			// Rate-limited twice, then succeeds: a real start.
			if env.attempt(jid) <= 2 {
				return errors.New("history requests are rate limited; try again in a moment")
			}
			return nil
		case groupJIDs[1]:
			return errors.New("history request already in progress for this chat")
		case groupJIDs[2]:
			return errors.New("history requests are rate limited; try again in a moment")
		case groupJIDs[3]:
			return errors.New("too many history requests in progress")
		default:
			return errors.New("could not request history from your phone")
		}
	}
	env.sessionFor = func(jid string) string {
		if jid == groupJIDs[0] {
			return "sess-111"
		}
		return ""
	}
	installBackfillAllFakes(t, env)

	res, err := (&Api{}).BackfillAllGroups()
	if err != nil {
		t.Fatalf("per-chat outcomes must not fail the whole call: %v", err)
	}
	assertBackfillCounts(t, res, 5, 1, 3, 1)
	if len(res.Sessions) != 1 || res.Sessions[0] != "sess-111" {
		t.Fatalf("only a real started session should be reported: %+v", res.Sessions)
	}

	calls := env.callSnapshot()
	// 3 (retry-then-success) + 3*5 (exhausted) + 1 (real failure).
	if len(calls) != 3+3*(1+backfillAllMaxRetries)+1 {
		t.Fatalf("unexpected total attempts: %d (%v)", len(calls), calls)
	}
	for _, c := range calls {
		valid := false
		for _, want := range groupJIDs {
			if c == want {
				valid = true
				break
			}
		}
		if !valid {
			t.Fatalf("ineligible JID was attempted: %s", c)
		}
	}
	for _, n := range env.countSnapshot() {
		if n != backfillAllPageSize {
			t.Fatalf("per-chat page size = %d, want %d", n, backfillAllPageSize)
		}
	}
	// 2 retries for the eventual success + 4 each for three exhausted chats.
	assertRetryWaits(t, env, 2+3*backfillAllMaxRetries)

	events := env.eventSnapshot()
	if len(events) < 3 {
		t.Fatalf("want started + progress + done, got %d events", len(events))
	}
	if events[0].phase != "started" || events[0].progress.Groups != 5 ||
		events[0].progress.Started != 0 || events[0].progress.Skipped != 0 || events[0].progress.Failed != 0 {
		t.Fatalf("started event must carry a real baseline only: %+v", events[0])
	}
	// The initial baseline must already carry the real per-chat rows, with no
	// fabricated stored counts and honest queued statuses.
	if len(events[0].progress.Chats) != 5 {
		t.Fatalf("baseline rows = %d, want 5 real groups", len(events[0].progress.Chats))
	}
	for _, c := range events[0].progress.Chats {
		if c.Status != "queued" || c.Stored != 0 || c.Stalled || c.Type != "group" || c.JID == "" {
			t.Fatalf("baseline row must be an honest queued group: %+v", c)
		}
	}
	last := events[len(events)-1]
	if last.phase != "done" {
		t.Fatalf("last phase = %q, want done", last.phase)
	}
	assertProgressCounts(t, last.progress, 5, 1, 3, 1)
	if len(last.progress.Chats) != 5 {
		t.Fatalf("final rows = %d, want 5", len(last.progress.Chats))
	}
}

func TestBackfillAllGroupsBoundedParallelism(t *testing.T) {
	const total = 12
	groups := make([]*types.GroupInfo, 0, total)
	for i := range total {
		groups = append(groups, backfillGroupJID(strconv.Itoa(i)+"@"+types.GroupServer))
	}

	env := &backfillAllEnv{
		groups:           groups,
		gate:             make(chan struct{}),
		probeConcurrency: true,
	}
	installBackfillAllFakes(t, env)

	res, err := (&Api{}).BackfillAllGroups()
	if err != nil {
		t.Fatal(err)
	}
	assertBackfillCounts(t, res, total, total, 0, 0)

	peak := atomic.LoadInt32(&env.peak)
	if peak < 2 {
		t.Fatalf("workers never ran in parallel (peak=%d)", peak)
	}
	if peak > maxConcurrentBackfills {
		t.Fatalf("parallelism exceeded the existing cap: peak=%d, max=%d", peak, maxConcurrentBackfills)
	}
	if calls := env.callSnapshot(); len(calls) != total {
		t.Fatalf("every group must be attempted exactly once: %d calls", len(calls))
	}
	assertRetryWaits(t, env, 0)
}

func TestBackfillAllGroupsEnumerationFailure(t *testing.T) {
	env := &backfillAllEnv{
		groups:  []*types.GroupInfo{backfillGroupJID("111@g.us")},
		listErr: errors.New("whatsapp is offline"),
	}
	installBackfillAllFakes(t, env)

	res, err := (&Api{}).BackfillAllGroups()
	if err == nil {
		t.Fatal("enumeration error must be returned")
	}
	assertBackfillCounts(t, res, 0, 0, 0, 0)
	if calls := env.callSnapshot(); len(calls) != 0 {
		t.Fatalf("no per-chat work after a failed enumeration: %v", calls)
	}
	if events := env.eventSnapshot(); len(events) != 0 {
		t.Fatalf("no progress events after a failed enumeration: %+v", events)
	}
	assertRetryWaits(t, env, 0)
}

func TestIsBackfillAllRetryable(t *testing.T) {
	retryable := []string{
		"history request already in progress for this chat",
		"too many history requests in progress",
		"history requests are rate limited; try again in a moment",
	}
	for _, msg := range retryable {
		if !isBackfillAllRetryable(errors.New(msg)) {
			t.Fatalf("should be classified as retryable: %q", msg)
		}
	}
	failures := []string{
		"not connected",
		"message store unavailable",
		"invalid chat",
		"no messages in this chat yet",
		"could not request history from your phone",
	}
	for _, msg := range failures {
		if isBackfillAllRetryable(errors.New(msg)) {
			t.Fatalf("should be classified as a real failure: %q", msg)
		}
	}
	if isBackfillAllRetryable(nil) {
		t.Fatal("a nil error is a success, not a retry")
	}
}

// ---- per-chat aggregation, no double counting, stall flag ------------------

// TestBackfillAllPerChatAggregation feeds real-shaped wa:history_backfill
// events through the injected listener and checks that sessionID correlates to
// the right chat and that stored counts are taken verbatim, never summed.
func TestBackfillAllPerChatAggregation(t *testing.T) {
	const (
		jidA = "111@g.us"
		jidB = "222@g.us"
		sidA = "sess-a"
		sidB = "sess-b"
	)
	env := &backfillAllEnv{
		groups: []*types.GroupInfo{
			backfillGroupJID(jidA),
			backfillGroupJID(jidB),
		},
	}
	env.sessionFor = func(jid string) string {
		if jid == jidA {
			return sidA
		}
		return sidB
	}
	installBackfillAllFakes(t, env)

	a := &Api{}
	if _, err := a.BackfillAllGroups(); err != nil {
		t.Fatal(err)
	}
	run := env.capturedRun()
	if run == nil {
		t.Fatal("the run was not captured by the watcher seam")
	}

	// A started event establishes the sessionID -> chatJID correlation.
	env.feed(backfillHistoryEvent{chatJID: jidA, sessionID: sidA, phase: "started", stored: 0})
	// A chunk carries the accumulated total (not a delta). Two chunks for the
	// same session must be reflected as the LATEST total, not added together.
	env.feed(backfillHistoryEvent{chatJID: jidA, sessionID: sidA, phase: "chunk", stored: 12})
	env.feed(backfillHistoryEvent{chatJID: jidA, sessionID: sidA, phase: "chunk", stored: 30})
	// A redelivered older chunk must NOT reduce or inflate the count.
	env.feed(backfillHistoryEvent{chatJID: jidA, sessionID: sidA, phase: "chunk", stored: 12})
	env.feed(backfillHistoryEvent{chatJID: jidB, sessionID: sidB, phase: "chunk", stored: 7})
	env.feed(backfillHistoryEvent{chatJID: jidB, sessionID: sidB, phase: "done", done: true, stored: 9, exhausted: true})

	p := run.progress("progress")
	if len(p.Chats) != 2 {
		t.Fatalf("rows = %d, want 2", len(p.Chats))
	}
	byJID := make(map[string]BackfillChatProgress, len(p.Chats))
	for _, c := range p.Chats {
		byJID[c.JID] = c
	}
	if byJID[jidA].Stored != 30 || byJID[jidA].Status != "active" {
		t.Fatalf("chat A must show its real total and active state: %+v", byJID[jidA])
	}
	if byJID[jidA].SessionID != sidA {
		t.Fatalf("sessionID was not correlated: %+v", byJID[jidA])
	}
	if byJID[jidB].Stored != 9 || byJID[jidB].Status != "done" {
		t.Fatalf("chat B must show its terminal total and done state: %+v", byJID[jidB])
	}
	if p.TotalStored != 39 {
		t.Fatalf("total stored = %d, want 30 + 9 = 39", p.TotalStored)
	}

	// The binding must return the same honest snapshot a fresh window sees.
	got := a.GetBackfillProgress()
	if len(got.Chats) != 2 || got.TotalStored != 39 {
		t.Fatalf("binding snapshot diverged from emitted progress: %+v", got)
	}
}

func TestBackfillAllNoDoubleCounting(t *testing.T) {
	const (
		jid  = "111@g.us"
		sess = "sess-x"
	)
	env := &backfillAllEnv{groups: []*types.GroupInfo{backfillGroupJID(jid)}}
	env.sessionFor = func(string) string { return sess }
	installBackfillAllFakes(t, env)

	if _, err := (&Api{}).BackfillAllGroups(); err != nil {
		t.Fatal(err)
	}
	run := env.capturedRun()
	// The SAME accumulated total delivered three times must still be 5, not 15.
	for range 3 {
		env.feed(backfillHistoryEvent{chatJID: jid, sessionID: sess, phase: "chunk", stored: 5})
	}
	p := run.progress("progress")
	if p.TotalStored != 5 || p.Chats[0].Stored != 5 {
		t.Fatalf("duplicate chunks must not double count: total=%d row=%+v", p.TotalStored, p.Chats[0])
	}
}

// TestBackfillAllStallFlag proves the flag is derived from a real absence of
// chunks, clears on the next chunk or done, and never touches the session.
func TestBackfillAllStallFlag(t *testing.T) {
	const (
		jid  = "111@g.us"
		sess = "sess-stall"
	)
	env := &backfillAllEnv{groups: []*types.GroupInfo{backfillGroupJID(jid)}}
	env.sessionFor = func(string) string { return sess }
	installBackfillAllFakes(t, env)

	if _, err := (&Api{}).BackfillAllGroups(); err != nil {
		t.Fatal(err)
	}
	run := env.capturedRun()
	env.feed(backfillHistoryEvent{chatJID: jid, sessionID: sess, phase: "chunk", stored: 4})

	// Well before the bound: no stall.
	if run.checkStalls(env.advance(backfillAllStallAfter - time.Second)) {
		t.Fatal("stalled too early")
	}
	if run.progress("progress").Chats[0].Stalled {
		t.Fatal("premature stall flag")
	}

	// Past the bound with no new chunk: one honest stall flag, count unchanged.
	if !run.checkStalls(env.advance(2 * time.Second)) {
		t.Fatal("expected the stall flag to flip")
	}
	p := run.progress("progress")
	if !p.Chats[0].Stalled || p.Stalled != 1 || p.TotalStored != 4 {
		t.Fatalf("stall must not fabricate messages: %+v", p)
	}
	// Repeated checks are idempotent (no event churn).
	if run.checkStalls(env.advance(time.Second)) {
		t.Fatal("an already-stalled chat must not flip again")
	}

	// A real chunk clears the flag and keeps the accumulated total.
	env.feed(backfillHistoryEvent{chatJID: jid, sessionID: sess, phase: "chunk", stored: 6})
	p = run.progress("progress")
	if p.Chats[0].Stalled || p.Stalled != 0 || p.TotalStored != 6 {
		t.Fatalf("a new chunk must clear the stall: %+v", p)
	}

	// A stalled chat that finishes is no longer active or stalled.
	run.checkStalls(env.advance(backfillAllStallAfter + time.Second))
	env.feed(backfillHistoryEvent{chatJID: jid, sessionID: sess, phase: "done", done: true, stored: 8, exhausted: true})
	p = run.progress("done")
	if p.Chats[0].Stalled || p.Chats[0].Status != "done" || p.TotalStored != 8 {
		t.Fatalf("done must settle a stalled chat honestly: %+v", p)
	}
	if len(run.active) != 0 {
		t.Fatalf("done must retire the session, got %d active", len(run.active))
	}
}

func TestBackfillAllRejectsOverlappingRun(t *testing.T) {
	env := &backfillAllEnv{groups: []*types.GroupInfo{backfillGroupJID("111@g.us")}}
	installBackfillAllFakes(t, env)

	backfillRunMu.Lock()
	previous := activeBackfillRun
	activeBackfillRun = &backfillAllRun{}
	backfillRunMu.Unlock()
	t.Cleanup(func() {
		backfillRunMu.Lock()
		activeBackfillRun = previous
		backfillRunMu.Unlock()
	})

	if _, err := (&Api{}).BackfillAllGroups(); err == nil {
		t.Fatal("an overlapping all-groups backfill must be rejected")
	}
	if len(env.calls) != 0 {
		t.Fatalf("no requests must be issued for a rejected run, got %v", env.calls)
	}
}

func TestBackfillAllIgnoresUncorrelatedJIDOnlyEvents(t *testing.T) {
	const (
		jid  = "111@g.us"
		sess = "sess-a"
	)
	env := &backfillAllEnv{groups: []*types.GroupInfo{backfillGroupJID(jid)}}
	env.sessionFor = func(string) string { return sess }
	installBackfillAllFakes(t, env)

	a := &Api{}
	if _, err := a.BackfillAllGroups(); err != nil {
		t.Fatal(err)
	}
	run := env.capturedRun()
	if run == nil {
		t.Fatal("the run was not captured")
	}

	// A JID-only event from another session must not be attributed to this
	// chat; only events that carry a session this run started are accepted.
	env.feed(backfillHistoryEvent{chatJID: jid, phase: "chunk", stored: 99})
	p := run.progress("progress")
	if p.Chats[0].Stored != 0 || p.Chats[0].Status != "active" {
		t.Fatalf("uncorrelated event must not change per-chat counts or terminal state: %+v", p.Chats[0])
	}

	env.feed(backfillHistoryEvent{chatJID: jid, sessionID: sess, phase: "chunk", stored: 12})
	p = run.progress("progress")
	if p.Chats[0].Stored != 12 || p.Chats[0].Status != "active" {
		t.Fatalf("correlated event must update per-chat state: %+v", p.Chats[0])
	}
}

func TestBackfillAllProgressWindowLifecycleOnEnumerationFailure(t *testing.T) {
	env := &backfillAllEnv{
		groups:  []*types.GroupInfo{backfillGroupJID("111@g.us")},
		listErr: errors.New("offline"),
	}
	installBackfillAllFakes(t, env)

	if _, err := (&Api{}).BackfillAllGroups(); err == nil {
		t.Fatal("expected enumeration error")
	}
	if env.watchCount != 0 || env.unsubCount != 0 {
		t.Fatalf("no listener should be installed after a failed enumeration: %d/%d",
			env.watchCount, env.unsubCount)
	}
}
