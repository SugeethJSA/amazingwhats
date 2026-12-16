package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/polymorfa/hypermeow/types"
)

// ErrSendBlockedChat marks a send refused locally because the target chat is
// not one we may write to: the contact is blocked or the group chat was left.
// The wrapped text names the reason; callers match with errors.Is.
var ErrSendBlockedChat = errors.New("cannot send to this chat")

// sendGuardTimeout bounds the blocklist lookup done before a send, so a slow
// or unreachable server cannot hold the send indefinitely.
const sendGuardTimeout = 5 * time.Second

// sendGuardBlocklist loads the current blocklist for the send guard. It is a
// package-level seam (the same pattern as newChatListJoinedGroups) so tests can
// fake it without a HyperMeow client, a database or network access.
var sendGuardBlocklist = func(a *Api, ctx context.Context) (*types.Blocklist, error) {
	if a == nil || a.waClient == nil {
		return nil, errors.New("whatsapp client is not ready")
	}
	return a.waClient.GetBlocklist(ctx, "")
}

// sendGuardJoinedGroups lists the groups we are still a participant of.
//
// It is nil in production on purpose: this tree keeps no local joined-group
// set, and the only sources (GetJoinedGroups, GetGroupInfo) are server round
// trips that do not belong on every send. Group membership is therefore
// unknown to the guard and the send is allowed - WhatsApp itself rejects a
// message to a group we left. A local membership cache can plug in here later
// without touching any send path.
var sendGuardJoinedGroups func(a *Api, ctx context.Context) ([]types.JID, error)

// checkSendAllowed refuses a send to a contact we blocked or a group we left.
// It returns an error wrapping ErrSendBlockedChat when the chat is refused.
// Lookups that fail or are unavailable fail open: a send the server would
// reject anyway is preferable to breaking messaging when the state is unknown.
// D-SENDGUARD-001.
func (a *Api) checkSendAllowed(ctx context.Context, chat types.JID) error {
	switch chat.Server {
	case types.DefaultUserServer, types.HiddenUserServer:
		blocked, err := a.isBlockedChat(ctx, chat)
		if err != nil {
			slog.Warn("Send guard: blocklist unavailable, allowing send", "source", "messages", "err", err)
			return nil
		}
		if blocked {
			return fmt.Errorf("%w: contact is blocked", ErrSendBlockedChat)
		}
	case types.GroupServer:
		left, known, err := a.hasLeftGroup(ctx, chat)
		if err != nil {
			slog.Warn("Send guard: group membership unavailable, allowing send", "source", "messages", "err", err)
			return nil
		}
		if known && left {
			return fmt.Errorf("%w: you are no longer a member of this group", ErrSendBlockedChat)
		}
	}
	return nil
}

// isBlockedChat reports whether chat is on the blocklist. A blocklist entry
// carries both addressing forms of an identity, so a chat addressed by LID or
// PN matches directly; the counterpart form is resolved best effort.
func (a *Api) isBlockedChat(ctx context.Context, chat types.JID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, sendGuardTimeout)
	defer cancel()

	list, err := sendGuardBlocklist(a, ctx)
	if err != nil {
		return false, err
	}
	if list == nil {
		return false, nil
	}

	jid := chat.ToNonAD()
	if list.IsBlocked(jid) {
		return true, nil
	}
	// The entry may carry only the other addressing form of the same contact.
	// IsBlocked compares JIDs exactly, so the resolved counterpart is stripped
	// of its device suffix in both directions before matching.
	if a != nil && a.waClient != nil {
		if jid.Server == types.HiddenUserServer {
			if pn, err := a.waClient.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() && list.IsBlocked(pn.ToNonAD()) {
				return true, nil
			}
		} else if lid, err := a.waClient.Store.LIDs.GetLIDForPN(ctx, jid); err == nil && !lid.IsEmpty() && list.IsBlocked(lid.ToNonAD()) {
			return true, nil
		}
	}
	return false, nil
}

// hasLeftGroup reports whether chat is a group we are no longer in. known is
// false when membership is unknown (no local source), in which case left is
// meaningless.
func (a *Api) hasLeftGroup(ctx context.Context, chat types.JID) (left, known bool, err error) {
	if sendGuardJoinedGroups == nil {
		return false, false, nil
	}
	groups, err := sendGuardJoinedGroups(a, ctx)
	if err != nil {
		return false, false, err
	}
	target := chat.ToNonAD()
	for _, group := range groups {
		if group.ToNonAD() == target {
			return false, true, nil
		}
	}
	return true, true, nil
}
