package api

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/polymorfa/hypermeow/types"
)

// These tests replace only the seams declared in new_chat_search.go, including
// a fake clock. They are deliberately not parallel: the seams and the cache
// are package-level state. No client, database or network is touched.

type newChatSearchEnv struct {
	contacts   []Contact
	groups     []*types.GroupInfo
	contactErr error
	groupErr   error

	contactCalls int
	groupCalls   int
	numberCalls  []string
	numberResult map[string][]OnWhatsAppResult
	numberErr    error

	now time.Time
}

func installNewChatSearchFakes(t *testing.T, env *newChatSearchEnv) {
	t.Helper()
	oldFetch, oldGroups, oldNumber, oldNow :=
		newChatFetchContacts, newChatListJoinedGroups, newChatIsOnWhatsApp, newChatNow
	if env.now.IsZero() {
		env.now = time.Unix(1700000000, 0)
	}
	t.Cleanup(func() {
		newChatFetchContacts = oldFetch
		newChatListJoinedGroups = oldGroups
		newChatIsOnWhatsApp = oldNumber
		newChatNow = oldNow
		(&Api{}).RefreshNewChatCache()
	})
	(&Api{}).RefreshNewChatCache()

	newChatNow = func() time.Time { return env.now }
	newChatFetchContacts = func(a *Api) ([]Contact, error) {
		env.contactCalls++
		if env.contactErr != nil {
			return nil, env.contactErr
		}
		return env.contacts, nil
	}
	newChatListJoinedGroups = func(a *Api) ([]*types.GroupInfo, error) {
		env.groupCalls++
		if env.groupErr != nil {
			return nil, env.groupErr
		}
		return env.groups, nil
	}
	newChatIsOnWhatsApp = func(a *Api, numbers []string) ([]OnWhatsAppResult, error) {
		env.numberCalls = append(env.numberCalls, numbers...)
		if env.numberErr != nil {
			return nil, env.numberErr
		}
		out := make([]OnWhatsAppResult, 0)
		for _, n := range numbers {
			out = append(out, env.numberResult[n]...)
		}
		return out, nil
	}
}

func (e *newChatSearchEnv) advance(d time.Duration) { e.now = e.now.Add(d) }

func newChatTestGroup(jid, name string) *types.GroupInfo {
	parsed, err := types.ParseJID(jid)
	if err != nil {
		panic(err)
	}
	return &types.GroupInfo{
		JID:       parsed,
		GroupName: types.GroupName{Name: name},
	}
}

func onWhatsAppYes(jid string) []OnWhatsAppResult {
	return []OnWhatsAppResult{{Query: "+" + strings.TrimSuffix(jid, "@"+string(types.DefaultUserServer)), JID: jid, IsOnWhatsApp: true}}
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
			{JID: "919000000002@s.whatsapp.net", FullName: "Grace Hopper"},  // no "ada" match
			{JID: "919000000001@s.whatsapp.net", FullName: "Ada Duplicate"}, // duplicate JID
		},
		groups: []*types.GroupInfo{
			newChatTestGroup("120363000001@g.us", "Ada Project"),        // subject match
			newChatTestGroup("120363000002@g.us", "Book Club"),          // no match
			newChatTestGroup("120363000003@s.whatsapp.net", "Ada Fake"), // wrong server
			newChatTestGroup("", "Ada Empty"),                           // empty JID
			newChatTestGroup("120363000001@g.us", "Ada Project Again"),  // duplicate JID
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
			Source:    newChatSourceContact,
		},
		{
			JID:       "120363000001@g.us",
			Name:      "Ada Project",
			Type:      "group",
			AvatarURL: "", // honest: no group avatar in joined-group metadata
			Phno:      "", // honest: groups have no phone number
			Source:    newChatSourceGroup,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SearchNewChats = %+v, want %+v", got, want)
	}
	if env.contactCalls != 1 || env.groupCalls != 1 {
		t.Fatalf("source calls = contacts %d, groups %d; want 1 each", env.contactCalls, env.groupCalls)
	}
	if len(env.numberCalls) != 0 {
		t.Fatalf("number lookups = %v, want none for a name query", env.numberCalls)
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

	// The "@" makes this a JID query, not a phone-number lookup.
	got, err := (&Api{}).SearchNewChats("120363999999@g.us")
	if err != nil {
		t.Fatalf("SearchNewChats unexpected error: %v", err)
	}
	want := []NewChatResult{{
		JID:       "120363999999@g.us",
		Name:      "120363999999",
		Type:      "group",
		AvatarURL: "",
		Phno:      "",
		Source:    newChatSourceGroup,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SearchNewChats = %+v, want %+v", got, want)
	}
	if len(env.numberCalls) != 0 {
		t.Fatalf("number lookups = %v, want none for a JID query", env.numberCalls)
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
		if r.Type != "contact" || r.AvatarURL != "" || r.Source != newChatSourceContact {
			t.Fatalf("unexpected contact row: %+v", r)
		}
	}
}

// --- Cache behaviour -------------------------------------------------------

func TestSearchNewChatsCacheHitAvoidsSourceCallsWithinTTL(t *testing.T) {
	env := &newChatSearchEnv{
		contacts: []Contact{
			{JID: "919000000001@s.whatsapp.net", FullName: "Ada Lovelace"},
			{JID: "919000000002@s.whatsapp.net", FullName: "Grace Hopper"},
		},
		groups: []*types.GroupInfo{newChatTestGroup("120363000001@g.us", "Ada Project")},
	}
	installNewChatSearchFakes(t, env)

	api := &Api{}
	first, err := api.SearchNewChats("ada")
	if err != nil {
		t.Fatal(err)
	}
	second, err := api.SearchNewChats("grace")
	if err != nil {
		t.Fatal(err)
	}
	third, err := api.SearchNewChats("nobody")
	if err != nil {
		t.Fatal(err)
	}

	if len(first) != 2 || len(second) != 1 || len(third) != 0 {
		t.Fatalf("result counts = %d, %d, %d; want 2, 1, 0", len(first), len(second), len(third))
	}
	if env.contactCalls != 1 {
		t.Fatalf("contact source calls = %d, want 1 (cached within TTL)", env.contactCalls)
	}
	if env.groupCalls != 1 {
		t.Fatalf("group source calls = %d, want 1 (cached within TTL)", env.groupCalls)
	}
}

func TestSearchNewChatsTTLExpiryRefreshes(t *testing.T) {
	env := &newChatSearchEnv{
		contacts: []Contact{{JID: "919000000001@s.whatsapp.net", FullName: "Ada"}},
		groups:   []*types.GroupInfo{newChatTestGroup("120363000001@g.us", "Ada")},
	}
	installNewChatSearchFakes(t, env)

	api := &Api{}
	if _, err := api.SearchNewChats("ada"); err != nil {
		t.Fatal(err)
	}
	if env.contactCalls != 1 || env.groupCalls != 1 {
		t.Fatalf("initial calls = contacts %d, groups %d; want 1 each", env.contactCalls, env.groupCalls)
	}

	// Groups have the shorter TTL: just past it, contacts must still be cached.
	env.advance(newChatGroupsTTL + time.Second)
	if _, err := api.SearchNewChats("ada"); err != nil {
		t.Fatal(err)
	}
	if env.groupCalls != 2 {
		t.Fatalf("group calls after group TTL = %d, want 2", env.groupCalls)
	}
	if env.contactCalls != 1 {
		t.Fatalf("contact calls after group TTL = %d, want 1 (still fresh)", env.contactCalls)
	}

	// Now past the contacts TTL as well.
	env.advance(newChatContactsTTL)
	if _, err := api.SearchNewChats("ada"); err != nil {
		t.Fatal(err)
	}
	if env.contactCalls != 2 {
		t.Fatalf("contact calls after contact TTL = %d, want 2", env.contactCalls)
	}
}

func TestRefreshNewChatCacheForcesRefetch(t *testing.T) {
	env := &newChatSearchEnv{
		contacts: []Contact{{JID: "919000000001@s.whatsapp.net", FullName: "Ada"}},
	}
	installNewChatSearchFakes(t, env)

	api := &Api{}
	if _, err := api.SearchNewChats("ada"); err != nil {
		t.Fatal(err)
	}
	api.RefreshNewChatCache()
	if _, err := api.SearchNewChats("ada"); err != nil {
		t.Fatal(err)
	}
	if env.contactCalls != 2 {
		t.Fatalf("contact calls after explicit refresh = %d, want 2", env.contactCalls)
	}
}

func TestSearchNewChatsFiltersCachedSnapshotByNamePhoneAndJID(t *testing.T) {
	env := &newChatSearchEnv{
		contacts: []Contact{{
			JID:      "919000000001@s.whatsapp.net",
			FullName: "Ada Lovelace",
			Phno:     "+91 90000 00001",
		}},
	}
	installNewChatSearchFakes(t, env)

	api := &Api{}
	cases := []struct {
		query string
		want  int
	}{
		{"ada", 1},          // name
		{"90000", 1},        // formatted phone
		{"919000000001", 1}, // JID (also a number, but already a local contact)
		{"nobody", 0},       // no match
	}
	for _, tc := range cases {
		got, err := api.SearchNewChats(tc.query)
		if err != nil {
			t.Fatalf("SearchNewChats(%q): %v", tc.query, err)
		}
		if len(got) != tc.want {
			t.Fatalf("SearchNewChats(%q) len = %d, want %d; got %+v", tc.query, len(got), tc.want, got)
		}
	}
	if env.contactCalls != 1 {
		t.Fatalf("contact source calls = %d, want 1 across all queries", env.contactCalls)
	}
	if len(env.numberCalls) != 0 {
		t.Fatalf("number lookups = %v, want none (number is already a local contact)", env.numberCalls)
	}
}

// --- Phone-number lookup ---------------------------------------------------

func TestSearchNewChatsNumberLookupOnlyServerConfirmedJIDs(t *testing.T) {
	env := &newChatSearchEnv{
		numberResult: map[string][]OnWhatsAppResult{
			"+919000000009": onWhatsAppYes("919000000009@s.whatsapp.net"),
			"+919000000008": {{JID: "919000000008@s.whatsapp.net", IsOnWhatsApp: false}},
			"+919000000007": {{JID: "", IsOnWhatsApp: true}},
		},
	}
	installNewChatSearchFakes(t, env)

	api := &Api{}
	got, err := api.SearchNewChats("+91 90000 00009")
	if err != nil {
		t.Fatal(err)
	}
	want := []NewChatResult{{
		JID:       "919000000009@s.whatsapp.net",
		Name:      newChatPhoneDisplay("919000000009"),
		Type:      "contact",
		AvatarURL: "",
		Phno:      "+919000000009",
		Source:    newChatSourceNumber,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("confirmed number result = %+v, want %+v", got, want)
	}

	for _, q := range []string{"+91 90000 00008", "+91 90000 00007"} {
		rows, err := api.SearchNewChats(q)
		if err != nil {
			t.Fatalf("SearchNewChats(%q): %v", q, err)
		}
		if len(rows) != 0 {
			t.Fatalf("SearchNewChats(%q) = %+v, want no fabricated rows", q, rows)
		}
	}

	wantCalls := []string{"+919000000009", "+919000000008", "+919000000007"}
	if !reflect.DeepEqual(env.numberCalls, wantCalls) {
		t.Fatalf("number lookups = %v, want %v", env.numberCalls, wantCalls)
	}
}

func TestSearchNewChatsNumberLookupIsCached(t *testing.T) {
	env := &newChatSearchEnv{
		numberResult: map[string][]OnWhatsAppResult{
			"+919000000009": onWhatsAppYes("919000000009@s.whatsapp.net"),
		},
	}
	installNewChatSearchFakes(t, env)

	api := &Api{}
	for i := 0; i < 3; i++ {
		rows, err := api.SearchNewChats("+91 90000 00009")
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].Source != newChatSourceNumber {
			t.Fatalf("result %d = %+v, want one number row", i, rows)
		}
	}
	if len(env.numberCalls) != 1 {
		t.Fatalf("number lookups = %v, want 1 (cached within TTL)", env.numberCalls)
	}

	// Expiring the cache must re-issue the lookup.
	env.advance(newChatNumberTTL + time.Second)
	if _, err := api.SearchNewChats("+91 90000 00009"); err != nil {
		t.Fatal(err)
	}
	if len(env.numberCalls) != 2 {
		t.Fatalf("number lookups after TTL = %v, want 2", env.numberCalls)
	}
}

func TestSearchNewChatsSkipsNumberLookupForLocalContact(t *testing.T) {
	env := &newChatSearchEnv{
		contacts: []Contact{{
			JID:      "919000000009@s.whatsapp.net",
			FullName: "Nine",
			Phno:     "+91 90000 00009",
		}},
		numberResult: map[string][]OnWhatsAppResult{
			"+919000000009": onWhatsAppYes("919000000009@s.whatsapp.net"),
		},
	}
	installNewChatSearchFakes(t, env)

	got, err := (&Api{}).SearchNewChats("+91 90000 00009")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Source != newChatSourceContact || got[0].Name != "Nine" {
		t.Fatalf("result = %+v, want the local contact row", got)
	}
	if len(env.numberCalls) != 0 {
		t.Fatalf("number lookups = %v, want none for a number already in contacts", env.numberCalls)
	}
}

func TestSearchNewChatsIgnoresNonPhoneQueries(t *testing.T) {
	env := &newChatSearchEnv{
		numberResult: map[string][]OnWhatsAppResult{
			"+919000000009": onWhatsAppYes("919000000009@s.whatsapp.net"),
		},
	}
	installNewChatSearchFakes(t, env)

	api := &Api{}
	for _, q := range []string{"ada", "919", "120363000001@g.us", "call-me"} {
		if _, err := api.SearchNewChats(q); err != nil {
			t.Fatalf("SearchNewChats(%q): %v", q, err)
		}
	}
	if len(env.numberCalls) != 0 {
		t.Fatalf("number lookups = %v, want none for non-phone queries", env.numberCalls)
	}
}

// --- Bounds and honesty ----------------------------------------------------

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

	t.Run("a number row cannot exceed the bound", func(t *testing.T) {
		contacts := make([]Contact, 0, maxNewChatResults)
		for i := 0; i < maxNewChatResults; i++ {
			contacts = append(contacts, Contact{
				JID:      fmt.Sprintf("919%09d@s.whatsapp.net", i),
				FullName: "Match",
				Phno:     "+91 90000 00099", // the phone query matches every row
			})
		}
		env := &newChatSearchEnv{
			contacts: contacts,
			numberResult: map[string][]OnWhatsAppResult{
				"+919000000099": onWhatsAppYes("919000000099@s.whatsapp.net"),
			},
		}
		installNewChatSearchFakes(t, env)

		got, err := (&Api{}).SearchNewChats("+91 90000 00099")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != maxNewChatResults {
			t.Fatalf("len = %d, want %d", len(got), maxNewChatResults)
		}
		for _, r := range got {
			if r.Source != newChatSourceContact {
				t.Fatalf("number row leaked past the bound: %+v", r)
			}
		}
	})
}

func TestSearchNewChatsFailureIsHonest(t *testing.T) {
	t.Run("contact source error", func(t *testing.T) {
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

	t.Run("group source error", func(t *testing.T) {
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

	t.Run("number lookup error", func(t *testing.T) {
		env := &newChatSearchEnv{numberErr: errors.New("whatsapp lookup unavailable")}
		installNewChatSearchFakes(t, env)

		got, err := (&Api{}).SearchNewChats("+91 90000 00009")
		if err == nil || !strings.Contains(err.Error(), "whatsapp lookup unavailable") {
			t.Fatalf("error = %v, want the real lookup error", err)
		}
		if got != nil {
			t.Fatalf("results = %+v, want nil on failure (no fabricated rows)", got)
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
	if env.contactCalls != 0 || env.groupCalls != 0 || len(env.numberCalls) != 0 {
		t.Fatalf("empty query touched sources: contacts=%d groups=%d numbers=%v",
			env.contactCalls, env.groupCalls, env.numberCalls)
	}
}
