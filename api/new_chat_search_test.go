package api

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/polymorfa/hypermeow/types"
)

// These tests replace only the two thin seams declared in new_chat_search.go.
// They are deliberately not parallel: the seams are package-level variables.
// No client, database or network is touched.

type newChatSearchEnv struct {
	contacts   []Contact
	groups     []*types.GroupInfo
	contactErr error
	groupErr   error

	contactQueries []string
	groupCalls     int
}

func installNewChatSearchFakes(t *testing.T, env *newChatSearchEnv) {
	t.Helper()
	oldSearch, oldList := newChatSearchContacts, newChatListJoinedGroups
	t.Cleanup(func() {
		newChatSearchContacts, newChatListJoinedGroups = oldSearch, oldList
	})

	// Mirror the real SearchContacts predicate so the mixed test verifies the
	// merge, not a fake that returns already-filtered rows.
	newChatSearchContacts = func(a *Api, query string) ([]Contact, error) {
		env.contactQueries = append(env.contactQueries, query)
		if env.contactErr != nil {
			return nil, env.contactErr
		}
		q := strings.ToLower(query)
		out := make([]Contact, 0, len(env.contacts))
		for _, c := range env.contacts {
			if strings.Contains(strings.ToLower(c.FullName), q) ||
				strings.Contains(strings.ToLower(c.Short), q) ||
				strings.Contains(strings.ToLower(c.PushName), q) ||
				strings.Contains(c.Phno, q) ||
				strings.Contains(c.JID, q) {
				out = append(out, c)
			}
		}
		return out, nil
	}

	newChatListJoinedGroups = func(a *Api) ([]*types.GroupInfo, error) {
		env.groupCalls++
		return env.groups, env.groupErr
	}
}

func newChatTestGroup(jid, name string) *types.GroupInfo {
	parsed, err := types.ParseJID(jid)
	if err != nil {
		panic(err)
	}
	return &types.GroupInfo{
		JID:      parsed,
		GroupName: types.GroupName{Name: name},
	}
}

func TestSearchNewChatsMergesFiltersAndDedupes(t *testing.T) {
	env := &newChatSearchEnv{
		contacts: []Contact{
			{
				JID:       "919000000001@s.whatsapp.net",
				FullName:  "Ada Lovelace",
				Phno:      "+91 90000 00001",
				AvatarURL: "data:image/png;base64,REAL",
			},
			{JID: "919000000002@s.whatsapp.net", FullName: "Grace Hopper"}, // no "ada" match
			{JID: "919000000001@s.whatsapp.net", FullName: "Ada Duplicate"}, // duplicate JID
		},
		groups: []*types.GroupInfo{
			newChatTestGroup("120363000001@g.us", "Ada Project"),          // subject match
			newChatTestGroup("120363000002@g.us", "Book Club"),            // no match
			newChatTestGroup("120363000003@s.whatsapp.net", "Ada Fake"),   // wrong server
			newChatTestGroup("", "Ada Empty"),                             // empty JID
			newChatTestGroup("120363000001@g.us", "Ada Project Again"),    // duplicate JID
		},
	}
	installNewChatSearchFakes(t, env)

	got, err := (&Api{}).SearchNewChats("  aDa  ")
	if err != nil {
		t.Fatalf("SearchNewChats unexpected error: %v", err)
	}
	want := []NewChatResult{
		{
			JID:       "919000000001@s.whatsapp.net",
			Name:      "Ada Lovelace",
			Type:      "contact",
			AvatarURL: "data:image/png;base64,REAL",
			Phno:      "+91 90000 00001",
		},
		{
			JID:       "120363000001@g.us",
			Name:      "Ada Project",
			Type:      "group",
			AvatarURL: "", // honest: no group avatar in joined-group metadata
			Phno:      "", // honest: groups have no phone number
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SearchNewChats = %+v, want %+v", got, want)
	}
	if len(env.contactQueries) != 1 || env.contactQueries[0] != "ada" {
		t.Fatalf("contact search queries = %v, want [ada] (trimmed, lowercased)", env.contactQueries)
	}
	if env.groupCalls != 1 {
		t.Fatalf("group lister calls = %d, want 1", env.groupCalls)
	}
}

func TestSearchNewChatsMatchesGroupByJIDAndUsesRealNameFallback(t *testing.T) {
	env := &newChatSearchEnv{
		groups: []*types.GroupInfo{
			// Empty subject: the JID user is real data, not a fabricated name.
			newChatTestGroup("120363999999@g.us", ""),
		},
	}
	installNewChatSearchFakes(t, env)

	got, err := (&Api{}).SearchNewChats("120363999999")
	if err != nil {
		t.Fatalf("SearchNewChats unexpected error: %v", err)
	}
	want := []NewChatResult{{
		JID:       "120363999999@g.us",
		Name:      "120363999999",
		Type:      "group",
		AvatarURL: "",
		Phno:      "",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SearchNewChats = %+v, want %+v", got, want)
	}
}

func TestSearchNewChatsContactNameFallbacksAreReal(t *testing.T) {
	env := &newChatSearchEnv{
		contacts: []Contact{
			{JID: "919000000009@s.whatsapp.net", PushName: "Pushy"},
			{JID: "919000000010@s.whatsapp.net", Short: "Shorty"},
			{JID: "919000000011@s.whatsapp.net", Phno: "+91 90000 00011"},
		},
	}
	installNewChatSearchFakes(t, env)

	// "919" matches every JID above, so all three rows must appear with a
	// real name taken from push name / short name / JID phone respectively.
	got, err := (&Api{}).SearchNewChats("919")
	if err != nil {
		t.Fatalf("SearchNewChats unexpected error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(SearchNewChats) = %d, want 3; got %+v", len(got), got)
	}
	if got[0].Name != "Pushy" || got[1].Name != "Shorty" || got[2].Name != "919000000011" {
		t.Fatalf("name fallbacks = %q, %q, %q; want Pushy, Shorty, 919000000011",
			got[0].Name, got[1].Name, got[2].Name)
	}
	for _, r := range got {
		if r.Type != "contact" || r.AvatarURL != "" {
			t.Fatalf("unexpected contact row: %+v", r)
		}
	}
}

func TestSearchNewChatsBoundsResults(t *testing.T) {
	t.Run("contacts fill the bound", func(t *testing.T) {
		contacts := make([]Contact, 0, 60)
		for i := 0; i < 60; i++ {
			contacts = append(contacts, Contact{
				JID:      fmt.Sprintf("919%09d@s.whatsapp.net", i),
				FullName: fmt.Sprintf("Match %d", i),
			})
		}
		env := &newChatSearchEnv{contacts: contacts}
		installNewChatSearchFakes(t, env)

		got, err := (&Api{}).SearchNewChats("Match")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != maxNewChatResults {
			t.Fatalf("len = %d, want %d", len(got), maxNewChatResults)
		}
	})

	t.Run("groups fill the bound", func(t *testing.T) {
		groups := make([]*types.GroupInfo, 0, 60)
		for i := 0; i < 60; i++ {
			groups = append(groups, newChatTestGroup(
				fmt.Sprintf("120363%06d@g.us", i),
				fmt.Sprintf("Match Group %d", i),
			))
		}
		env := &newChatSearchEnv{groups: groups}
		installNewChatSearchFakes(t, env)

		got, err := (&Api{}).SearchNewChats("Match")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != maxNewChatResults {
			t.Fatalf("len = %d, want %d", len(got), maxNewChatResults)
		}
		for _, r := range got {
			if r.Type != "group" {
				t.Fatalf("result type = %q, want group", r.Type)
			}
		}
	})
}

func TestSearchNewChatsFailureIsHonest(t *testing.T) {
	t.Run("contact search error", func(t *testing.T) {
		env := &newChatSearchEnv{
			contactErr: errors.New("contact store unavailable"),
			groups:     []*types.GroupInfo{newChatTestGroup("120363000001@g.us", "Ada")},
		}
		installNewChatSearchFakes(t, env)

		got, err := (&Api{}).SearchNewChats("ada")
		if err == nil || !strings.Contains(err.Error(), "contact store unavailable") {
			t.Fatalf("error = %v, want the real contact error", err)
		}
		if got != nil {
			t.Fatalf("results = %+v, want nil on failure (no partial/fabricated rows)", got)
		}
		if env.groupCalls != 0 {
			t.Fatalf("group lister called %d times after contact failure, want 0", env.groupCalls)
		}
	})

	t.Run("group lister error", func(t *testing.T) {
		env := &newChatSearchEnv{
			contacts: []Contact{{JID: "919000000001@s.whatsapp.net", FullName: "Ada"}},
			groupErr: errors.New("group metadata unavailable"),
		}
		installNewChatSearchFakes(t, env)

		got, err := (&Api{}).SearchNewChats("ada")
		if err == nil || !strings.Contains(err.Error(), "group metadata unavailable") {
			t.Fatalf("error = %v, want the real group error", err)
		}
		if got != nil {
			t.Fatalf("results = %+v, want nil on failure (no partial/fabricated rows)", got)
		}
	})
}

func TestSearchNewChatsEmptyQueryDoesNotTouchSources(t *testing.T) {
	env := &newChatSearchEnv{
		contacts: []Contact{{JID: "919000000001@s.whatsapp.net", FullName: "Ada"}},
		groups:   []*types.GroupInfo{newChatTestGroup("120363000001@g.us", "Ada")},
	}
	installNewChatSearchFakes(t, env)

	got, err := (&Api{}).SearchNewChats("   ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("results = %+v, want an empty list", got)
	}
	if len(env.contactQueries) != 0 || env.groupCalls != 0 {
		t.Fatalf("empty query touched sources: contacts=%v groups=%d", env.contactQueries, env.groupCalls)
	}
}
