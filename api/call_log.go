package api

import (
	"context"
	"log"
	"strings"

	"github.com/lugvitc/amazingwhats/internal/store"
	"github.com/polymorfa/hypermeow/appstate"
	"github.com/polymorfa/hypermeow/proto/waSyncAction"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
)

// CallLogEntry is the Wails-facing call-history row. It mirrors the persisted
// store.CallLogEntry field-for-field and adds `name`: the real contact display
// name resolved from the contact store at read time. `name` is "" when no real
// name is known — the frontend then keeps its honest JID fallback. Nothing is
// ever invented from a JID on the backend.
type CallLogEntry struct {
	CallID       string `json:"call_id"`
	PeerJID      string `json:"peer_jid"`
	GroupJID     string `json:"group_jid"`
	IsIncoming   bool   `json:"is_incoming"`
	IsVideo      bool   `json:"is_video"`
	Result       string `json:"result"`
	StartedAt    int64  `json:"started_at"`
	DurationSecs int64  `json:"duration_secs"`
	Source       string `json:"source"`
	Name         string `json:"name"`
}

// callLogLIDResolver and callLogContactResolver are the narrow seams used to
// enrich call-log rows. They are satisfied by hypermeow's real LID/contact
// stores and by in-memory fakes in offline tests, so no network or DB is needed
// to verify canonicalization and name fallback.
type callLogLIDResolver interface {
	GetPNForLID(ctx context.Context, lid types.JID) (types.JID, error)
}

type callLogContactResolver interface {
	GetContact(ctx context.Context, jid types.JID) (types.ContactInfo, error)
}

// canonicalCallLogJID mirrors canonicalUserJID (api/contact.go): for display
// and chat lookups an @lid user JID is mapped to its PN when the LID store
// knows the mapping, and any AD device suffix is stripped. An unknown LID is
// left as a LID — we never fabricate an identity. Group JIDs are unaffected
// because their domain is not LIDDomain. Malformed/empty input yields "".
func canonicalCallLogJID(ctx context.Context, lids callLogLIDResolver, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	jid, err := types.ParseJID(raw)
	if err != nil || jid.IsEmpty() || jid.User == "" {
		return ""
	}
	if lids != nil && jid.ActualAgent() == types.LIDDomain {
		if pn, err := lids.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() && pn.User != "" {
			jid = pn
		}
	}
	return jid.ToNonAD().String()
}

// callLogContactName returns the real display name for a JID, in priority
// order FullName -> PushName -> FirstName (the API's "short"). A failed lookup
// or a contact with no name data yields "": callers must not substitute a
// made-up name. Group JIDs naturally resolve to "" in the contact store; the
// frontend keeps its own JID fallback for those rows.
func callLogContactName(ctx context.Context, contacts callLogContactResolver, jidStr string) string {
	if contacts == nil || jidStr == "" {
		return ""
	}
	jid, err := types.ParseJID(jidStr)
	if err != nil || jid.IsEmpty() || jid.User == "" {
		return ""
	}
	info, err := contacts.GetContact(ctx, jid)
	if err != nil {
		return ""
	}
	for _, candidate := range []string{info.FullName, info.PushName, info.FirstName} {
		if name := strings.TrimSpace(candidate); name != "" {
			return name
		}
	}
	return ""
}

// enrichCallLogEntries canonicalizes peer/group JIDs for chat lookup and adds
// the resolved contact name. It is deliberately a pure function over the seams
// so it can be tested without a MessageStore, a client or a DB.
func enrichCallLogEntries(
	ctx context.Context,
	lids callLogLIDResolver,
	contacts callLogContactResolver,
	rows []store.CallLogEntry,
) []CallLogEntry {
	out := make([]CallLogEntry, 0, len(rows))
	for _, row := range rows {
		entry := CallLogEntry{
			CallID:       row.CallID,
			IsIncoming:   row.IsIncoming,
			IsVideo:      row.IsVideo,
			Result:       row.Result,
			StartedAt:    row.StartedAt,
			DurationSecs: row.DurationSecs,
			Source:       row.Source,
		}
		entry.PeerJID = canonicalCallLogJID(ctx, lids, row.PeerJID)
		entry.GroupJID = canonicalCallLogJID(ctx, lids, row.GroupJID)
		chatJID := entry.GroupJID
		if chatJID == "" {
			chatJID = entry.PeerJID
		}
		entry.Name = callLogContactName(ctx, contacts, chatJID)
		out = append(out, entry)
	}
	return out
}

func (a *Api) callLogLIDStore() callLogLIDResolver {
	if a.waClient == nil || a.waClient.Store == nil {
		return nil
	}
	return a.waClient.Store.LIDs
}

func (a *Api) callLogContactStore() callLogContactResolver {
	if a.waClient == nil || a.waClient.Store == nil {
		return nil
	}
	return a.waClient.Store.Contacts
}

// GetRecentCalls is the Wails binding for the Calls screen. It returns
// structured call history newest first, with the limit clamped to 1..500 in
// the store layer. JIDs are canonicalized (LID->PN) and a real contact name is
// attached on read, so the call list and the chat list agree on both the chat
// key and the title. Enrichment is read-only: stored rows keep their original
// JIDs and need no migration.
func (a *Api) GetRecentCalls(limit int) ([]CallLogEntry, error) {
	if a.messageStore == nil {
		return []CallLogEntry{}, nil
	}
	rows, err := a.messageStore.GetRecentCalls(limit)
	if err != nil {
		return nil, err
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return enrichCallLogEntries(ctx, a.callLogLIDStore(), a.callLogContactStore(), rows), nil
}

// callLogRecordsFromHistory maps the call-log records carried in a HistorySync
// payload into structured rows. Nil records and records without a call ID are
// skipped: the ID is the primary key used for de-duplication.
// normalizeCallLogTime converts a history timestamp to Unix seconds. The
// protobuf does not document units; WhatsApp has shipped both seconds and
// milliseconds, so values above 1e12 are treated as milliseconds. Without this,
// a millisecond value would render as a date tens of thousands of years out.
func normalizeCallLogTime(v int64) int64 {
	if v > 1e12 {
		return v / 1000
	}
	return v
}

func callLogRecordsFromHistory(records []*waSyncAction.CallLogRecord) []store.CallLogEntry {
	out := make([]store.CallLogEntry, 0, len(records))
	for _, record := range records {
		if record == nil {
			continue
		}
		callID := record.GetCallID()
		if callID == "" {
			continue
		}
		out = append(out, store.CallLogEntry{
			CallID:       callID,
			PeerJID:      record.GetCallCreatorJID(),
			GroupJID:     record.GetGroupJID(),
			IsIncoming:   record.GetIsIncoming(),
			IsVideo:      record.GetIsVideo(),
			Result:       record.GetCallResult().String(),
			StartedAt:    normalizeCallLogTime(record.GetStartTime()),
			DurationSecs: record.GetDuration(),
			Source:       "history",
		})
	}
	return out
}

// storeCallLogRecords persists a batch of structured call-log rows and, on
// success, notifies the frontend that the call log changed. Errors are logged
// once per batch (never once per record) and never propagate into the event
// handlers that call this.
func (a *Api) storeCallLogRecords(records []store.CallLogEntry) {
	if len(records) == 0 {
		return
	}
	if err := a.messageStore.UpsertCallLogEntries(records); err != nil {
		log.Printf("Failed to store %d structured call log records: %v", len(records), err)
		return
	}
	a.app.Event.Emit("wa:call_log_updated")
}

// callLogEntryFromAppState converts a generic app-state mutation into a
// structured call-log row. Only the two call-log indexes are considered; the
// first index component is the mutation type (e.g. "call_log").
//
// SET (IndexCallLog): the record is read from
// SyncActionValue.GetCallLogAction().GetCallLogRecord() and mapped like a
// history-sync record, with Source="appstate".
//
// DELETE (IndexDeleteIndividualCallLog): deliberately not applied. HyperMeow
// only emits *events.AppState for SyncdMutation_SET mutations, so a delete
// should not reach this handler. Even if one did, DeleteIndividualCallLogAction
// carries only PeerJID + IsIncoming and no CallID; this table is keyed by
// call_id, so there is no safe way to target a single row. Deleting by peer and
// direction would remove unrelated calls. We return ok=false rather than
// delete blindly; deletions are left to a future explicit design.
func callLogEntryFromAppState(v *events.AppState) (store.CallLogEntry, bool) {
	if v == nil || len(v.Index) == 0 {
		return store.CallLogEntry{}, false
	}

	switch v.Index[0] {
	case appstate.IndexCallLog:
		record := v.GetCallLogAction().GetCallLogRecord()
		if record == nil || record.GetCallID() == "" {
			return store.CallLogEntry{}, false
		}
		return store.CallLogEntry{
			CallID:       record.GetCallID(),
			PeerJID:      record.GetCallCreatorJID(),
			GroupJID:     record.GetGroupJID(),
			IsIncoming:   record.GetIsIncoming(),
			IsVideo:      record.GetIsVideo(),
			Result:       record.GetCallResult().String(),
			StartedAt:    normalizeCallLogTime(record.GetStartTime()),
			DurationSecs: record.GetDuration(),
			Source:       "appstate",
		}, true
	case appstate.IndexDeleteIndividualCallLog:
		// No call_id key available; see the doc comment. Do not delete blindly.
		return store.CallLogEntry{}, false
	default:
		return store.CallLogEntry{}, false
	}
}
