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
// sleep is injected as a no-op so no test ever waits in real time.

type backfillAllEvent struct {
	phase  string
	result BackfillAllResult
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
	oldList, oldReq, oldSession, oldEmit, oldSleep :=
		backfillAllListJoinedGroups, backfillAllRequest, backfillAllSessionForChat, backfillAllEmitter, backfillAllSleep
	t.Cleanup(func() {
		backfillAllListJoinedGroups, backfillAllRequest, backfillAllSessionForChat, backfillAllEmitter, backfillAllSleep =
			oldList, oldReq, oldSession, oldEmit, oldSleep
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

	backfillAllEmitter = func(a *Api, result BackfillAllResult, phase string) {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.events = append(env.events, backfillAllEvent{phase: phase, result: result})
	}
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
	assertBackfillCounts(t, events[1].result, 0, 0, 0, 0)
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
	if events[0].phase != "started" || events[0].result.Groups != 5 ||
		events[0].result.Started != 0 || events[0].result.Skipped != 0 || events[0].result.Failed != 0 {
		t.Fatalf("started event must carry a real baseline only: %+v", events[0])
	}
	last := events[len(events)-1]
	if last.phase != "done" {
		t.Fatalf("last phase = %q, want done", last.phase)
	}
	assertBackfillCounts(t, last.result, 5, 1, 3, 1)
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
