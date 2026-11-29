package api

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/polymorfa/hypermeow/types"
)

// BackfillAllResult is the honest outcome of one BackfillAllGroups run.
//
// Groups is the number of real group JIDs we actually attempted (after
// filtering and de-duplication). Started + Skipped + Failed always equals
// Groups: no outcome is counted twice and success is never fabricated.
type BackfillAllResult struct {
	Groups   int      `json:"groups"`
	Started  int      `json:"started"`
	Skipped  int      `json:"skipped"`
	Failed   int      `json:"failed"`
	Sessions []string `json:"sessions,omitempty"`
}

const (
	// Same page size the per-chat "Load older" action uses.
	backfillAllPageSize = 50
	// Bounded by the existing per-chat concurrency cap. We never spawn one
	// goroutine per group: at most maxConcurrentBackfills workers exist.
	backfillAllWorkers = maxConcurrentBackfills
	// A little above historyBackfillMinInterval (2s) so a retry lands after
	// the global rate-limit window has actually opened.
	backfillAllRetryWait = 2100 * time.Millisecond
	// Retries after the initial attempt. 4 retries => at most 5 attempts per
	// chat, so a busy/rate-limited chat can never spin forever.
	backfillAllMaxRetries = 4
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

	// Injectable so offline tests never sleep. Production waits out the real
	// global rate-limit window between retry attempts.
	backfillAllSleep = time.Sleep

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

	backfillAllEmitter = func(a *Api, result BackfillAllResult, phase string) {
		if a == nil || a.app == nil {
			return
		}
		a.app.Event.Emit("wa:backfill_all_progress", map[string]any{
			"phase":   phase,
			"groups":  result.Groups,
			"started": result.Started,
			"skipped": result.Skipped,
			"failed":  result.Failed,
			"done":    phase == "done",
		})
	}
)

type backfillAllOutcome uint8

const (
	outcomeStarted backfillAllOutcome = iota
	outcomeSkipped
	outcomeFailed
)

// isBackfillAllRetryable classifies the explicit "cannot start right now"
// errors returned by registerHistoryBackfill (via RequestHistorySync). These
// are transient: another chat is in progress, the per-chat dedupe is busy, or
// the global rate-limit window is still open. They are retried with a real
// wait, and only counted as skipped once the bounded attempts are exhausted.
// history_sync.go is deliberately left untouched: these are its published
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
// transient reasons is retried after a real ~2.1s wait, up to a bounded cap;
// only when those attempts are exhausted is it honestly counted as skipped.
// Nothing is ever counted as started unless RequestHistorySync succeeded.
func (a *Api) BackfillAllGroups() (BackfillAllResult, error) {
	var result BackfillAllResult

	groups, err := backfillAllListJoinedGroups(a)
	if err != nil {
		// Enumeration failed: there is no honest count to report.
		return result, err
	}

	// Only real group JIDs are eligible. Defensive de-duplication keeps the
	// counts honest even if the server returns a group twice.
	jids := make([]string, 0, len(groups))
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
		jids = append(jids, jid)
	}
	result.Groups = len(jids)

	var mu sync.Mutex
	snapshot := func() BackfillAllResult {
		mu.Lock()
		defer mu.Unlock()
		snap := result
		snap.Sessions = append([]string(nil), result.Sessions...)
		return snap
	}
	emit := func(phase string, snap BackfillAllResult) {
		backfillAllEmitter(a, snap, phase)
	}
	record := func(outcome backfillAllOutcome, sessionID string) {
		mu.Lock()
		switch outcome {
		case outcomeStarted:
			result.Started++
			if sessionID != "" {
				result.Sessions = append(result.Sessions, sessionID)
			}
		case outcomeSkipped:
			result.Skipped++
		case outcomeFailed:
			result.Failed++
		}
		snap := result
		snap.Sessions = append([]string(nil), result.Sessions...)
		mu.Unlock()
		emit("progress", snap)
	}

	// A "started" event with the discovered group count gives the frontend a
	// real baseline before any per-chat request is attempted.
	emit("started", snapshot())

	if len(jids) == 0 {
		emit("done", snapshot())
		return result, nil
	}

	workers := backfillAllWorkers
	if workers < 1 {
		workers = 1
	}
	if workers > len(jids) {
		workers = len(jids)
	}

	jobs := make(chan string)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for jid := range jobs {
				// A transient refusal is retried with a bounded attempt cap.
				// pending stays non-nil only while every attempt was retryable,
				// so a chat is counted exactly once at the end.
				var pending error
				retryLoop:
				for attempt := 0; attempt <= backfillAllMaxRetries; attempt++ {
					err := backfillAllRequest(a, jid, backfillAllPageSize)
					switch {
					case err == nil:
						record(outcomeStarted, backfillAllSessionForChat(a, jid))
						pending = nil
						break retryLoop
					case isBackfillAllRetryable(err):
						pending = err
						if attempt < backfillAllMaxRetries {
							backfillAllSleep(backfillAllRetryWait)
						}
					default:
						// A real error will not improve by waiting.
						record(outcomeFailed, "")
						pending = nil
						break retryLoop
					}
				}
				if pending != nil {
					// Every attempt was rate-limited/deduped: honestly skipped.
					record(outcomeSkipped, "")
				}
			}
		}()
	}
	for _, jid := range jids {
		jobs <- jid
	}
	close(jobs)
	wg.Wait()

	final := snapshot()
	emit("done", final)
	return final, nil
}
