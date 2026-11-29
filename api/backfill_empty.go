package api

import (
	"errors"

	"github.com/polymorfa/hypermeow/types"
)

// BackfillEmptyUnavailable is the honest outcome for "Load older" on a chat
// with no locally stored messages. It is not a transient failure: with the
// pinned HyperMeow build there is no verifiable request that can ask for an
// initial page, so no request is sent and no rows or success are fabricated.
//
// Evidence (pinned version: go.mod:14,
// github.com/polymorfa/hypermeow v0.0.0-20261121205317-6e3f26d9b53f):
//
//   - <hypermeow>/send.go:614-638 is the only builder for an on-demand request.
//     Its doc says the response contains `count` messages "immediately before
//     the given message", and its body (lines 628-633) only copies
//     ChatJID / ID / IsFromMe / Timestamp from a *types.MessageInfo. An empty
//     anchor would put OldestMsgID="" and
//     OldestMsgTimestampMS=time.Time{}.Unix() (a large negative number) on the
//     wire; nothing in the pinned source says the server reads either as
//     "start from the newest message".
//   - <hypermeow>/proto/waE2E/WAWebProtobufsE2E.proto:888-902 defines the only
//     initial-history affordance: Mode=INITIAL_REVERSE_HISTORY (field 8).
//     The compiled type <hypermeow>/proto/waE2E/WAWebProtobufsE2E.pb.go:22413-22424
//     exposes fields only through AccountLid (field 6), and its embedded
//     descriptor (lines 25898-25907) stops at supportInlineResponse (field 7).
//     Field 8 is therefore unreachable at runtime; setting it would be an
//     invented protocol, not a request HyperMeow can build.
//   - <hypermeow>/proto/waE2E/WAWebProtobufsE2E.proto:937-941,952-957 also
//     defines FULL_HISTORY_SYNC_ON_DEMAND / FullHistorySyncOnDemandRequest,
//     which looks like a server-side history path, but the pinned client ships
//     only generated structs for it: no builder, no send helper, no response
//     handler (send.go:621 is the sole on-demand builder). Its required
//     requestMetadata/config cannot be derived from source, so using it would
//     be guesswork rather than a real path.
//   - api/history_sync.go:138-143 makes RequestHistorySync return
//     "no messages in this chat yet" when there is no anchor, and
//     api/history_sync.go:64-71 sends exactly what BuildHistorySyncRequest
//     returns. api/api.go:1897-1956 only stores rows from a real ON_DEMAND
//     HistorySync event (<hypermeow>/message.go:837-843), so with no verified
//     request there is no honest way to produce progress at all.
//
// The newest HyperMeow is this same pinned revision; there is no upgrade that
// would expose the mode field or a full-history builder. Until upstream adds
// one, this error is the truthful answer for an anchorless chat.
var BackfillEmptyUnavailable = errors.New("backfilling a chat with no local messages is unavailable in this build")

// BackfillEmptyResult is the outcome of BackfillEmptyChat. In this build it is
// always zero-valued except for the validated ChatJID: Stored stays 0 and
// Available stays false because no request is ever sent.
type BackfillEmptyResult struct {
	ChatJID   string `json:"chatJID"`
	Stored    int    `json:"stored"`
	Available bool   `json:"available"`
}

// BackfillEmptyChat validates the chat and reports honestly that an anchorless
// backfill cannot be performed by the pinned HyperMeow client. It deliberately
// does not build a zero-anchor ON_DEMAND request or emit a "started"/"done"
// event: neither is backed by the pinned protocol source (see
// BackfillEmptyUnavailable above). A future upstream builder for
// INITIAL_REVERSE_HISTORY or FULL_HISTORY_SYNC_ON_DEMAND can replace the final
// return without changing callers.
func (a *Api) BackfillEmptyChat(chatJID string) (BackfillEmptyResult, error) {
	result := BackfillEmptyResult{ChatJID: chatJID}
	if a == nil {
		return result, BackfillEmptyUnavailable
	}
	if chatJID == "" {
		return result, errors.New("invalid chat")
	}
	jid, err := types.ParseJID(chatJID)
	if err != nil {
		return result, errors.New("invalid chat")
	}
	result.ChatJID = jid.String()
	return result, BackfillEmptyUnavailable
}
