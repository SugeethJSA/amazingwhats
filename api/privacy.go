package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"time"

	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
)

// redactJID returns a log-safe, non-reversible representation of a JID: a
// short hash of the full identifier plus its (non-personal) server/domain.
// This keeps diagnostics correlatable without exposing phone numbers or LIDs.
func redactJID(jid string) string {
	if jid == "" {
		return "<empty>"
	}
	server := ""
	if i := strings.LastIndexByte(jid, '@'); i >= 0 {
		server = jid[i+1:]
	}
	sum := sha256.Sum256([]byte(jid))
	digest := hex.EncodeToString(sum[:])
	if len(digest) > 8 {
		digest = digest[:8]
	}
	if server == "" {
		return digest
	}
	return digest + "@" + server
}

type PrivacySettingsResponse struct {
	GroupAdd     string `json:"group_add"`
	LastSeen     string `json:"last_seen"`
	Status       string `json:"status"`
	Profile      string `json:"profile"`
	ReadReceipts string `json:"read_receipts"`
	Online       string `json:"online"`
	CallAdd      string `json:"call_add"`
	// Defense is a single account-level setting ("on_standard" | "off") that
	// governs both blocking messages from unknown accounts and hiding the IP
	// address in calls. HyperMeow exposes no separate key for either.
	Defense string `json:"defense"`
}

type BlockedContact struct {
	JID  string `json:"jid"`
	Name string `json:"name"`
}

// privacyFetcher is the part of the WhatsApp client the privacy helpers
// need; *whatsmeow.Client implements it, and tests use a fake.
type privacyFetcher interface {
	TryFetchPrivacySettings(ctx context.Context, ignoreCache bool) (*types.PrivacySettings, error)
}

// privacySettingsCopy reads the client's privacy settings into a private
// value. HyperMeow keeps them in an atomic cache and its notification handler
// rewrites the cached struct IN PLACE on the event goroutine
// (parsePrivacySettings on the pointer TryFetchPrivacySettings returns), so
// fields must never be read off the shared pointer: the struct is copied
// once, immediately, and only the copy is used afterwards. ignoreCache forces
// a fresh reply from the server (it becomes the cache too, so the copy is
// still taken at once).
func privacySettingsCopy(client privacyFetcher, ctx context.Context, ignoreCache bool) (types.PrivacySettings, error) {
	if client == nil {
		return types.PrivacySettings{}, fmt.Errorf("WhatsApp client is not ready")
	}
	p, err := client.TryFetchPrivacySettings(ctx, ignoreCache)
	if err != nil {
		return types.PrivacySettings{}, err
	}
	if p == nil {
		return types.PrivacySettings{}, fmt.Errorf("the server returned no privacy settings")
	}
	return *p, nil
}

// privacyResponse maps a copied settings value to the wire DTO.
func privacyResponse(settings types.PrivacySettings) PrivacySettingsResponse {
	return PrivacySettingsResponse{
		GroupAdd:     string(settings.GroupAdd),
		LastSeen:     string(settings.LastSeen),
		Status:       string(settings.Status),
		Profile:      string(settings.Profile),
		ReadReceipts: string(settings.ReadReceipts),
		Online:       string(settings.Online),
		CallAdd:      string(settings.CallAdd),
		Defense:      string(settings.Defense),
	}
}

// readReceiptsKnown reports whether v is a meaningful read-receipts value
// and, if so, whether receipts are on. Only "all" and "none" are meaningful;
// anything else (including the empty value of a failed fetch) is unknown.
func readReceiptsKnown(v types.PrivacySetting) (on, known bool) {
	switch v {
	case types.PrivacySettingAll:
		return true, true
	case types.PrivacySettingNone:
		return false, true
	default:
		return false, false
	}
}

// readReceiptDecision reports whether a read receipt may be sent, given the
// server's read-receipts value and the error (if any) of resolving it. It
// fails closed: only a successfully read "all" allows the receipt. "none",
// a malformed/unrecognised value and an unavailable setting all suppress it,
// because a read receipt discloses that the message was read.
func readReceiptDecision(v types.PrivacySetting, err error) bool {
	if err != nil {
		return false
	}
	on, known := readReceiptsKnown(v)
	return known && on
}

// resolveReadReceipts reads the server's current read-receipts value for a
// receipt decision: a fresh private copy (privacySettingsCopy), never the
// shared cache. Any failure leaves the value unknown.
func (a *Api) resolveReadReceipts() (types.PrivacySetting, error) {
	client := a.waClient
	if client == nil {
		return "", fmt.Errorf("WhatsApp client is not ready")
	}
	p, err := privacySettingsCopy(client, a.ctx, true)
	if err != nil {
		return "", err
	}
	return p.ReadReceipts, nil
}

// GetPrivacySettings fetches the user's current privacy settings from the
// server. It reads a fresh private copy (privacySettingsCopy), never
// HyperMeow's shared cache, so a concurrent privacy notification cannot hand
// back a half-rewritten struct. A logout racing the call surfaces as an error
// instead of zero values.
func (a *Api) GetPrivacySettings() (PrivacySettingsResponse, error) {
	client := a.waClient
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return PrivacySettingsResponse{}, fmt.Errorf("not logged in")
	}
	settings, err := privacySettingsCopy(client, a.ctx, true)
	if err != nil {
		return PrivacySettingsResponse{}, err
	}
	return privacyResponse(settings), nil
}

// SetPrivacySetting updates a single privacy setting on the server.
// settingType: "groupadd", "last", "status", "profile", "readreceipts", "online", "calladd", "defense"
// value: "all", "contacts", "contact_blacklist", "none", "match_last_seen", "known", "on_standard" (defense on), "off" (defense off)
//
// The read-receipts category goes through setReadReceiptsCAS: it is written
// only against a value just read from the server, so a save (or a rollback)
// can never turn receipts on from an unknown/default state.
func (a *Api) SetPrivacySetting(settingType, value string) error {
	st := types.PrivacySettingType(settingType)
	val := types.PrivacySetting(value)
	if st == types.PrivacySettingTypeReadReceipts {
		return a.setReadReceiptsCAS(val)
	}
	client := a.waClient
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	if _, err := client.SetPrivacySetting(a.ctx, st, val); err != nil {
		return err
	}
	slog.Info(fmt.Sprintf("Set %s → %s", settingType, value), "source", "privacy")
	return nil
}

// setReadReceiptsCAS writes the read-receipts privacy category as a
// compare-and-set: the server's current value is read first (a fresh private
// copy), an equal value is a no-op, and turning receipts ON is refused while
// that value is unknown. Turning them on is the one direction that discloses
// reading, so it must never be the implicit result of a save or rollback over
// a default ("on") that was only assumed. loginMu (held by Logout and Login)
// keeps a logout from swapping the session between the read and the write.
func (a *Api) setReadReceiptsCAS(val types.PrivacySetting) error {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	client := a.waClient
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	cur, err := privacySettingsCopy(client, a.ctx, true)
	if err != nil {
		return fmt.Errorf("read the current read-receipt setting: %w", err)
	}
	if cur.ReadReceipts == val {
		return nil
	}
	if _, known := readReceiptsKnown(cur.ReadReceipts); !known && val == types.PrivacySettingAll {
		return fmt.Errorf("read receipts not changed: the server's current value is unknown")
	}
	if _, err := client.SetPrivacySetting(a.ctx, types.PrivacySettingTypeReadReceipts, val); err != nil {
		return err
	}
	slog.Info(fmt.Sprintf("Set readreceipts → %s", val), "source", "privacy")
	return nil
}

// GetBlockList returns all blocked contacts.
func (a *Api) GetBlockList() ([]BlockedContact, error) {
	if a.waClient.Store.ID == nil {
		return nil, fmt.Errorf("not logged in")
	}
	// An empty DHash forces a full fetch. A cached DHash can be added later to
	// skip the round-trip when the server-side blocklist has not changed.
	blocklist, err := a.waClient.GetBlocklist(a.ctx, "")
	if err != nil {
		return nil, err
	}
	result := make([]BlockedContact, 0, len(blocklist.Items))
	for _, item := range blocklist.Items {
		// Blocklist entries now carry both a LID and a PN. Prefer the PN so the
		// UI keeps showing phone-number JIDs, falling back to the LID, then run
		// it through the standard PN/LID canonicalization used by other contact
		// surfaces (LID -> PN lookup plus non-AD normalization).
		jid := item.PN
		if jid.IsEmpty() {
			jid = item.LID
		}
		jid = canonicalUserJID(a.ctx, a.waClient, jid)
		name := jid.User
		if contact, err := a.waClient.Store.Contacts.GetContact(a.ctx, jid); err == nil {
			if contact.FullName != "" {
				name = contact.FullName
			} else if contact.PushName != "" {
				name = contact.PushName
			}
		}
		result = append(result, BlockedContact{JID: jid.String(), Name: name})
	}
	return result, nil
}

// BlockContact blocks a contact by JID. The change is synced to other
// devices via IQ.
func (a *Api) BlockContact(jidStr string) error {
	if a.waClient.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	jid, err := types.ParseJID(jidStr)
	if err != nil {
		return err
	}
	// Empty DHash: a cached value can be supplied later to skip the round-trip.
	_, err = a.waClient.UpdateBlocklist(a.ctx, jid, events.BlocklistChangeActionBlock, "")
	if err != nil {
		return err
	}
	slog.Info("Blocked contact", "source", "contacts", "jid", redactJID(jid.String()))
	return nil
}

// UnblockContact unblocks a previously blocked contact.
func (a *Api) UnblockContact(jidStr string) error {
	if a.waClient.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	jid, err := types.ParseJID(jidStr)
	if err != nil {
		return err
	}
	// Empty DHash: a cached value can be supplied later to skip the round-trip.
	_, err = a.waClient.UpdateBlocklist(a.ctx, jid, events.BlocklistChangeActionUnblock, "")
	if err != nil {
		return err
	}
	slog.Info("Unblocked contact", "source", "contacts", "jid", redactJID(jid.String()))
	return nil
}

// SetDisappearingTimer sets the disappearing-message timer for a chat.
// timer: 0 (off), 86400 (24h), 604800 (7d), 7776000 (90d)
func (a *Api) SetDisappearingTimer(chatJID string, timerSeconds int64) error {
	if a.waClient.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return err
	}
	duration := time.Duration(timerSeconds) * time.Second
	err = a.waClient.SetDisappearingTimer(a.ctx, chat, duration, time.Now())
	if err != nil {
		return err
	}
	slog.Info("Set disappearing timer", "source", "chats", "jid", redactJID(chatJID), "timer_seconds", timerSeconds)
	return nil
}

// GetDisappearingTimer reads the timer from group metadata only. This is a
// per-chat value, not the account-level default (D-TIMER-001): for 1:1 chats it
// returns 0, which must never be presented as the account default being "Off".
func (a *Api) GetDisappearingTimer(chatJID string) (int64, error) {
	if a.waClient.Store.ID == nil {
		return 0, fmt.Errorf("not logged in")
	}
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return 0, err
	}
	if chat.Server == types.GroupServer {
		info, err := a.waClient.GetGroupInfo(a.ctx, chat)
		if err != nil {
			return 0, err
		}
		if info != nil {
			return int64(info.DisappearingTimer), nil
		}
	}
	return 0, nil
}

func (a *Api) SetStatusPrivacy(value string) error {
	client := a.waClient
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return fmt.Errorf("not logged in")
	}
	if _, err := client.SetPrivacySetting(a.ctx, types.PrivacySettingTypeStatus, types.PrivacySetting(value)); err != nil {
		return err
	}
	slog.Info(fmt.Sprintf("Set status privacy → %s", value), "source", "privacy")
	return nil
}

// TryFetchPrivacySettings fetches the user's privacy settings, either from
// the in-memory cache or from the server if ignoreCache is true. Either way
// the reply is a private copy taken at once: HyperMeow's cached struct is
// rewritten in place by its notification handler.
func (a *Api) TryFetchPrivacySettings(ignoreCache bool) (PrivacySettingsResponse, error) {
	client := a.waClient
	if client == nil {
		return PrivacySettingsResponse{}, fmt.Errorf("WhatsApp client is not ready")
	}
	settings, err := privacySettingsCopy(client, a.ctx, ignoreCache)
	if err != nil {
		return PrivacySettingsResponse{}, err
	}
	return privacyResponse(settings), nil
}

// handleBlocklistEvent processes a blocklist mutation from app state sync.
func (a *Api) handleBlocklistEvent(evt *events.Blocklist) {
	log.Printf("[Privacy] Blocklist changed: %d changes, action=\"%s\"", len(evt.Changes), evt.Action)
	a.app.Event.Emit("wa:chat_list_refresh")
}
