package api

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nyaruka/phonenumbers"
	"github.com/polymorfa/hypermeow/types"
)

// NewChatResult is one real person or group the UI can open as a new
// conversation. Every field comes from an existing data source:
//
//   - Source "contact": the row came from the local contact store snapshot;
//   - Source "number": a phone number was confirmed on WhatsApp by
//     IsOnWhatsApp and the canonical JID came back from the server;
//   - Source "group": the row came from joined-group metadata.
//
// Nothing is fabricated: avatar_url is an honest empty string when the source
// has no avatar, phno is empty for groups, and a phone number that the server
// does not confirm never produces a row. Source lets the UI label rows
// honestly ("In your contacts" vs "WhatsApp account found by number").
type NewChatResult struct {
	JID       string `json:"jid"`
	Name      string `json:"name"`
	Type      string `json:"type"` // "contact" or "group"
	AvatarURL string `json:"avatar_url"`
	Phno      string `json:"phno"`
	Source    string `json:"source"` // "contact", "number" or "group"
}

const (
	newChatSourceContact = "contact"
	newChatSourceNumber  = "number"
	newChatSourceGroup   = "group"
)

// maxNewChatResults bounds a single search so a large contact/group store can
// never produce an unbounded response to the UI.
const maxNewChatResults = 50

// Snapshot TTLs. Contacts change rarely and are expensive to parse from the
// store; joined groups change more often (a group can be joined/left at any
// time) so they get the shorter TTL. Number lookups are network calls and get
// their own short TTL plus an explicit entry cap below.
const (
	newChatContactsTTL = 60 * time.Second
	newChatGroupsTTL   = 30 * time.Second
	newChatNumberTTL   = 60 * time.Second
	newChatNumberCap   = 256
)

// newChatNumberEntry caches a normalized phone number against the canonical
// JID the server returned. An empty jid is a cached negative result ("not on
// WhatsApp" / no usable JID) and is just as important to cache as a positive
// one: it prevents a network call on every keystroke for unknown numbers.
type newChatNumberEntry struct {
	jid string
	at  time.Time
}

// The cache is process-wide (one Api instance per app) and mutex-guarded so
// concurrent Wails calls cannot race or stampede the underlying sources.
// A failed refresh leaves the previous snapshot in place; the next search
// retries after the TTL, which keeps failures honest without serving partial
// data.
var newChatCache = struct {
	mu            sync.Mutex
	contacts      []Contact
	contactsAt    time.Time
	contactsValid bool
	groups        []*types.GroupInfo
	groupsAt      time.Time
	groupsValid   bool
	numbers       map[string]newChatNumberEntry
}{
	numbers: make(map[string]newChatNumberEntry),
}

// newChatNow is a clock seam so offline tests can advance time without
// sleeping. Production always uses time.Now.
var newChatNow = time.Now

// Thin seams around the three real data sources. Production calls the existing
// store/library paths; offline tests replace these vars with in-memory fakes
// so no client, database or network is involved. The contacts seam returns the
// *whole* snapshot (not a query-filtered slice) because filtering now happens
// locally against the cache.
var (
	newChatFetchContacts = func(a *Api) ([]Contact, error) {
		if a == nil || a.waClient == nil {
			return nil, errors.New("not connected")
		}
		return a.FetchContacts()
	}

	newChatListJoinedGroups = func(a *Api) ([]*types.GroupInfo, error) {
		if a == nil || a.waClient == nil {
			return nil, errors.New("not connected")
		}
		return a.waClient.GetJoinedGroups(a.ctx)
	}

	newChatIsOnWhatsApp = func(a *Api, numbers []string) ([]OnWhatsAppResult, error) {
		if a == nil || a.waClient == nil {
			return nil, errors.New("not connected")
		}
		return a.IsOnWhatsApp(numbers)
	}
)

// RefreshNewChatCache is the explicit invalidation path: it drops the cached
// contacts, groups and number lookups so the next SearchNewChats re-reads every
// source. TTL expiry already bounds staleness on its own; call this after a
// contact sync, group join/leave or number update when immediate freshness is
// wanted.
func (a *Api) RefreshNewChatCache() {
	newChatCache.mu.Lock()
	defer newChatCache.mu.Unlock()
	newChatCache.contactsValid = false
	newChatCache.groupsValid = false
	newChatCache.numbers = make(map[string]newChatNumberEntry)
}

func newChatCachedContacts(a *Api) ([]Contact, error) {
	newChatCache.mu.Lock()
	defer newChatCache.mu.Unlock()
	now := newChatNow()
	if newChatCache.contactsValid && now.Sub(newChatCache.contactsAt) < newChatContactsTTL {
		return newChatCache.contacts, nil
	}
	contacts, err := newChatFetchContacts(a)
	if err != nil {
		return nil, err
	}
	newChatCache.contacts = contacts
	newChatCache.contactsAt = now
	newChatCache.contactsValid = true
	return contacts, nil
}

func newChatCachedGroups(a *Api) ([]*types.GroupInfo, error) {
	newChatCache.mu.Lock()
	defer newChatCache.mu.Unlock()
	now := newChatNow()
	if newChatCache.groupsValid && now.Sub(newChatCache.groupsAt) < newChatGroupsTTL {
		return newChatCache.groups, nil
	}
	groups, err := newChatListJoinedGroups(a)
	if err != nil {
		return nil, err
	}
	newChatCache.groups = groups
	newChatCache.groupsAt = now
	newChatCache.groupsValid = true
	return groups, nil
}

// newChatCachedNumber performs (at most once per TTL) the server lookup for a
// normalized E164 number string and returns the canonical JID only when the
// server confirms the account. Unknown / unregistered numbers yield "".
func newChatCachedNumber(a *Api, e164 string) (string, error) {
	newChatCache.mu.Lock()
	defer newChatCache.mu.Unlock()
	now := newChatNow()
	if entry, ok := newChatCache.numbers[e164]; ok && now.Sub(entry.at) < newChatNumberTTL {
		return entry.jid, nil
	}

	results, err := newChatIsOnWhatsApp(a, []string{"+" + e164})
	if err != nil {
		return "", err
	}
	jid := ""
	for _, r := range results {
		if r.IsOnWhatsApp && r.JID != "" {
			jid = r.JID
			break
		}
	}

	// Keep the lookup map bounded. Drop expired entries first; only if the
	// map is still full do we clear it wholesale (a coarse but safe policy
	// for a short-TTL, low-cardinality cache).
	if len(newChatCache.numbers) >= newChatNumberCap {
		for key, entry := range newChatCache.numbers {
			if now.Sub(entry.at) >= newChatNumberTTL {
				delete(newChatCache.numbers, key)
			}
		}
		if len(newChatCache.numbers) >= newChatNumberCap {
			newChatCache.numbers = make(map[string]newChatNumberEntry)
		}
	}
	newChatCache.numbers[e164] = newChatNumberEntry{jid: jid, at: now}
	return jid, nil
}

// newChatPhoneQuery reports whether raw looks like a phone number (not a JID),
// returning its normalized E164 digits. Formatting characters are allowed;
// letters and JIDs are not. It reuses normalizeUserJIDString so a number is
// canonicalized by the exact same boundary as the rest of the app.
func newChatPhoneQuery(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "@") {
		return "", false
	}
	digits := 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case strings.ContainsRune("+-() .", r):
			// display formatting only
		default:
			return "", false
		}
	}
	if digits < 7 {
		return "", false
	}
	jid, err := normalizeUserJIDString(s)
	if err != nil || jid.User == "" {
		return "", false
	}
	return jid.User, true
}

func newChatPhoneDisplay(e164 string) string {
	if num, err := phonenumbers.Parse("+"+e164, ""); err == nil {
		return phonenumbers.Format(num, phonenumbers.INTERNATIONAL)
	}
	return "+" + e164
}

func newChatContactDisplayName(c Contact) string {
	if c.FullName != "" {
		return c.FullName
	}
	if c.PushName != "" {
		return c.PushName
	}
	if c.Short != "" {
		return c.Short
	}
	// Last resort is still real data: the phone user from the JID, then the
	// formatted number. Never a placeholder string.
	if jid, err := types.ParseJID(c.JID); err == nil && jid.User != "" {
		return jid.User
	}
	return c.Phno
}

// SearchNewChats filters the cached contact/group snapshots by query (name,
// phone or JID) and, for phone-shaped queries not already covered by a local
// contact, asks IsOnWhatsApp for a server-confirmed canonical JID. Both
// snapshots and number lookups are cached with a short TTL; no query hits the
// contact store or the joined-group network call directly.
//
// Failure is honest: if any source errors, the error is returned with no
// results, never a partial or invented list. An empty query returns no results
// without touching either source. Results are de-duplicated by JID and capped
// at maxNewChatResults.
func (a *Api) SearchNewChats(query string) ([]NewChatResult, error) {
	out := make([]NewChatResult, 0)
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return out, nil
	}

	contacts, err := newChatCachedContacts(a)
	if err != nil {
		return nil, err
	}
	groups, err := newChatCachedGroups(a)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{}, len(contacts)+len(groups)+1)
	// appendResult returns false once the bound is reached so the caller can
	// stop early; malformed and duplicate rows are skipped, not counted.
	appendResult := func(r NewChatResult) bool {
		if r.JID == "" {
			return true
		}
		if _, duplicate := seen[r.JID]; duplicate {
			return true
		}
		seen[r.JID] = struct{}{}
		out = append(out, r)
		return len(out) < maxNewChatResults
	}

	// 1. Locally cached contacts, filtered by name / phone / JID.
	for _, c := range contacts {
		name := newChatContactDisplayName(c)
		if name == "" {
			continue
		}
		if !strings.Contains(strings.ToLower(name), q) &&
			!strings.Contains(strings.ToLower(c.Phno), q) &&
			!strings.Contains(strings.ToLower(c.JID), q) {
			continue
		}
		if !appendResult(NewChatResult{
			JID:       c.JID,
			Name:      name,
			Type:      "contact",
			AvatarURL: c.AvatarURL, // honest: empty when the store has none
			Phno:      c.Phno,
			Source:    newChatSourceContact,
		}) {
			return out, nil
		}
	}

	// 2. Locally cached joined groups, filtered by subject / JID.
	for _, g := range groups {
		// Only real, non-empty group JIDs are eligible. "@g.us" is what
		// types.GroupServer represents, so a malformed server can never leak
		// into the UI as a chattable group.
		if g == nil || g.JID.IsEmpty() || g.JID.Server != types.GroupServer {
			continue
		}
		jid := g.JID.String()
		name := g.Name // embedded types.GroupName — the group subject
		if name == "" {
			name = g.JID.User
		}
		if name == "" {
			continue
		}
		if !strings.Contains(strings.ToLower(name), q) &&
			!strings.Contains(strings.ToLower(jid), q) {
			continue
		}
		if !appendResult(NewChatResult{
			JID:       jid,
			Name:      name,
			Type:      "group",
			AvatarURL: "", // joined-group metadata carries no avatar URL
			Phno:      "", // a group has no phone number
			Source:    newChatSourceGroup,
		}) {
			return out, nil
		}
	}

	// 3. A phone-shaped query that is not already a local contact gets one
	// cached IsOnWhatsApp lookup. A row is emitted only for a server-confirmed
	// JID — an unknown or unregistered number produces nothing.
	if e164, ok := newChatPhoneQuery(query); ok {
		pnJID := e164 + "@" + string(types.DefaultUserServer)
		if _, alreadyLocal := seen[pnJID]; !alreadyLocal {
			jid, err := newChatCachedNumber(a, e164)
			if err != nil {
				return nil, err
			}
			if jid != "" && !appendResult(NewChatResult{
				JID:       jid,
				Name:      newChatPhoneDisplay(e164),
				Type:      "contact",
				AvatarURL: "", // unknown until a profile photo is fetched
				Phno:      "+" + e164,
				Source:    newChatSourceNumber,
			}) {
				return out, nil
			}
		}
	}

	return out, nil
}
