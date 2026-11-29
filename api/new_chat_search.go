package api

import (
	"errors"
	"strings"

	"github.com/polymorfa/hypermeow/types"
)

// NewChatResult is one real, locally-known person or group that the UI can
// open as a new conversation. Every field comes from an existing data source:
// contacts from the local contact store (SearchContacts -> FetchContacts) and
// groups from the joined-group metadata returned by HyperMeow. Nothing is
// fabricated: avatar_url is an honest empty string when the source has no
// avatar, and phno is empty for groups because a group has no phone number.
type NewChatResult struct {
	JID       string `json:"jid"`
	Name      string `json:"name"`
	Type      string `json:"type"` // "contact" or "group"
	AvatarURL string `json:"avatar_url"`
	Phno      string `json:"phno"`
}

// maxNewChatResults bounds a single search so a large contact/group store can
// never produce an unbounded response to the UI.
const maxNewChatResults = 50

// Thin seams around the two real data sources. Production calls the existing
// store/library paths; offline tests replace these vars with in-memory fakes
// so no client, database or network is involved.
var (
	newChatSearchContacts = func(a *Api, query string) ([]Contact, error) {
		if a == nil {
			return nil, errors.New("api is nil")
		}
		// SearchContacts itself reads the local contact store via FetchContacts
		// and already matches name / phone / JID case-insensitively.
		return a.SearchContacts(query)
	}

	newChatListJoinedGroups = func(a *Api) ([]*types.GroupInfo, error) {
		if a == nil || a.waClient == nil {
			return nil, errors.New("not connected")
		}
		return a.waClient.GetJoinedGroups(a.ctx)
	}
)

// SearchNewChats merges real local contacts and real joined groups that match
// query. Contacts are matched by the existing SearchContacts path; groups are
// matched here against their subject or JID (case-insensitive) because
// GetJoinedGroups returns every joined group, not a filtered set. Results are
// de-duplicated by JID and capped at maxNewChatResults.
//
// Failure is honest: if either source errors, the error is returned with no
// results, never a partial or invented list. An empty query returns no results
// without touching either source.
func (a *Api) SearchNewChats(query string) ([]NewChatResult, error) {
	out := make([]NewChatResult, 0)
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return out, nil
	}

	contacts, err := newChatSearchContacts(a, q)
	if err != nil {
		return nil, err
	}
	groups, err := newChatListJoinedGroups(a)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{}, len(contacts)+len(groups))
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

	for _, c := range contacts {
		name := c.FullName
		if name == "" {
			name = c.PushName
		}
		if name == "" {
			name = c.Short
		}
		if name == "" {
			// Last resort is still real data: the phone user from the JID,
			// then the formatted number. Never a placeholder string.
			if jid, parseErr := types.ParseJID(c.JID); parseErr == nil {
				name = jid.User
			}
			if name == "" {
				name = c.Phno
			}
		}
		if name == "" {
			continue
		}
		if !appendResult(NewChatResult{
			JID:       c.JID,
			Name:      name,
			Type:      "contact",
			AvatarURL: c.AvatarURL, // honest: empty when the store has none
			Phno:      c.Phno,
		}) {
			return out, nil
		}
	}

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
		}) {
			return out, nil
		}
	}

	return out, nil
}
