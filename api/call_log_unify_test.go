package api

import (
	"context"
	"errors"
	"testing"

	"github.com/lugvitc/amazingwhats/internal/store"
	"github.com/polymorfa/hypermeow/types"
)

// Offline seams. Only the two narrow methods the call-log enrichment needs are
// implemented: no whatsmeow client, network or SQLite database is involved.
type unifyLIDStore struct {
	byLID map[types.JID]types.JID
}

func (s *unifyLIDStore) GetPNForLID(_ context.Context, lid types.JID) (types.JID, error) {
	if pn, ok := s.byLID[lid.ToNonAD()]; ok {
		return pn, nil
	}
	return types.EmptyJID, errors.New("no PN for LID")
}

type unifyContactStore struct {
	byJID map[types.JID]types.ContactInfo
	err   error
}

func (s *unifyContactStore) GetContact(_ context.Context, jid types.JID) (types.ContactInfo, error) {
	if s.err != nil {
		return types.ContactInfo{}, s.err
	}
	if info, ok := s.byJID[jid.ToNonAD()]; ok {
		return info, nil
	}
	return types.ContactInfo{}, nil
}

func TestCanonicalCallLogJID(t *testing.T) {
	t.Parallel()

	lid := types.JID{User: "123456789012345", Server: types.HiddenUserServer}
	pn := types.JID{User: "919676700203", Server: types.DefaultUserServer}
	unknownLID := types.JID{User: "999999999999999", Server: types.HiddenUserServer}
	group := types.JID{User: "120363123456789012", Server: types.GroupServer}
	adLID := types.JID{User: lid.User, Server: types.HiddenUserServer, Device: 2}

	lids := &unifyLIDStore{byLID: map[types.JID]types.JID{lid.ToNonAD(): pn}}
	ctx := context.Background()

	tests := []struct {
		name string
		lids callLogLIDResolver
		in   string
		want string
	}{
		{name: "LID maps to PN", lids: lids, in: lid.String(), want: pn.String()},
		{name: "AD device LID maps to PN", lids: lids, in: adLID.String(), want: pn.String()},
		{name: "unknown LID is kept, not invented", lids: lids, in: unknownLID.String(), want: unknownLID.String()},
		{name: "no LID store keeps LID", lids: nil, in: lid.String(), want: lid.String()},
		{name: "PN is unchanged", lids: lids, in: pn.String(), want: pn.String()},
		{name: "group JID is unchanged", lids: lids, in: group.String(), want: group.String()},
		{name: "empty input", lids: lids, in: "  ", want: ""},
		{name: "malformed input", lids: lids, in: "not a jid", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := canonicalCallLogJID(ctx, tt.lids, tt.in); got != tt.want {
				t.Errorf("canonicalCallLogJID(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestCallLogContactName(t *testing.T) {
	t.Parallel()

	pn := types.JID{User: "919676700203", Server: types.DefaultUserServer}
	ctx := context.Background()

	tests := []struct {
		name     string
		contacts callLogContactResolver
		jid      string
		want     string
	}{
		{
			name: "FullName wins over PushName and short",
			contacts: &unifyContactStore{byJID: map[types.JID]types.ContactInfo{
				pn: {FullName: "  Alice Full  ", PushName: "Alice Push", FirstName: "Al"},
			}},
			jid: pn.String(), want: "Alice Full",
		},
		{
			name: "PushName is used when FullName is empty",
			contacts: &unifyContactStore{byJID: map[types.JID]types.ContactInfo{
				pn: {PushName: "Alice Push", FirstName: "Al"},
			}},
			jid: pn.String(), want: "Alice Push",
		},
		{
			name: "short is the last real fallback",
			contacts: &unifyContactStore{byJID: map[types.JID]types.ContactInfo{
				pn: {FirstName: "Al"},
			}},
			jid: pn.String(), want: "Al",
		},
		{
			name:     "lookup error yields no name",
			contacts: &unifyContactStore{err: errors.New("contact store unavailable")},
			jid:      pn.String(), want: "",
		},
		{
			name:     "unknown contact yields no name",
			contacts: &unifyContactStore{byJID: map[types.JID]types.ContactInfo{}},
			jid:      pn.String(), want: "",
		},
		{
			name:     "nil store yields no name",
			contacts: nil,
			jid:      pn.String(), want: "",
		},
		{
			name:     "empty JID yields no name",
			contacts: &unifyContactStore{},
			jid:      "", want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := callLogContactName(ctx, tt.contacts, tt.jid); got != tt.want {
				t.Errorf("callLogContactName(%q) = %q, want %q", tt.jid, got, tt.want)
			}
		})
	}
}

func TestEnrichCallLogEntries(t *testing.T) {
	t.Parallel()

	lid := types.JID{User: "123456789012345", Server: types.HiddenUserServer}
	pn := types.JID{User: "919676700203", Server: types.DefaultUserServer}
	unknownLID := types.JID{User: "999999999999999", Server: types.HiddenUserServer}
	group := types.JID{User: "120363123456789012", Server: types.GroupServer}

	lids := &unifyLIDStore{byLID: map[types.JID]types.JID{lid.ToNonAD(): pn}}
	contacts := &unifyContactStore{byJID: map[types.JID]types.ContactInfo{
		pn: {FullName: "Bob Caller"},
	}}
	rows := []store.CallLogEntry{
		{
			CallID: "c1", PeerJID: lid.String(), IsIncoming: true, Result: "missed",
			StartedAt: 1700000000, DurationSecs: 0, Source: "history",
		},
		{
			CallID: "c2", PeerJID: unknownLID.String(), GroupJID: group.String(),
			IsIncoming: false, Result: "answered", StartedAt: 1700000100,
			DurationSecs: 42, Source: "appstate",
		},
	}

	got := enrichCallLogEntries(context.Background(), lids, contacts, rows)
	if len(got) != len(rows) {
		t.Fatalf("got %d entries, want %d", len(got), len(rows))
	}

	// 1:1 LID caller: canonical PN key + real contact name, other fields intact.
	if got[0].PeerJID != pn.String() {
		t.Errorf("entry 0 PeerJID = %q, want %q", got[0].PeerJID, pn.String())
	}
	if got[0].Name != "Bob Caller" {
		t.Errorf("entry 0 Name = %q, want %q", got[0].Name, "Bob Caller")
	}
	if got[0].CallID != "c1" || got[0].StartedAt != 1700000000 || got[0].Result != "missed" || !got[0].IsIncoming || got[0].Source != "history" {
		t.Errorf("entry 0 lost its persisted fields: %+v", got[0])
	}

	// Unknown LID and a group with no contact row: honest empty name, no
	// invented identity and no fabricated display text.
	if got[1].PeerJID != unknownLID.String() {
		t.Errorf("entry 1 PeerJID = %q, want %q", got[1].PeerJID, unknownLID.String())
	}
	if got[1].GroupJID != group.String() {
		t.Errorf("entry 1 GroupJID = %q, want %q", got[1].GroupJID, group.String())
	}
	if got[1].Name != "" {
		t.Errorf("entry 1 Name = %q, want empty", got[1].Name)
	}
	if got[1].DurationSecs != 42 || got[1].Source != "appstate" {
		t.Errorf("entry 1 lost its persisted fields: %+v", got[1])
	}

	// Enrichment is read-only: the stored rows must remain untouched.
	if rows[0].PeerJID != lid.String() {
		t.Errorf("enrichment mutated the stored row: %q", rows[0].PeerJID)
	}
}
