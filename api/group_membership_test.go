package api

import (
	"errors"
	"fmt"
	"testing"

	"github.com/polymorfa/hypermeow/types"
)

// D-GROUPMEMBER-001: self-membership reconciliation for group participant
// lists. These tests exercise only pure helpers and in-memory ledgers - no
// HyperMeow client, no SQLite and no network.

func gmPN(user string) types.JID  { return types.NewJID(user, types.DefaultUserServer) }
func gmLID(user string) types.JID { return types.NewJID(user, types.HiddenUserServer) }
func gmGroup(user string) types.JID {
	return types.NewJID(user, types.GroupServer)
}

// gmAD makes an AD form (agent/device set) so tests prove ToNonAD matching.
func gmAD(jid types.JID, device uint16) types.JID {
	jid.Device = device
	return jid
}

func gmParticipant(jid, pn, lid types.JID, admin, super bool) types.GroupParticipant {
	return types.GroupParticipant{JID: jid, PhoneNumber: pn, LID: lid, IsAdmin: admin, IsSuperAdmin: super}
}

func gmInfo(count int, participants ...types.GroupParticipant) *types.GroupInfo {
	return &types.GroupInfo{ParticipantCount: count, Participants: participants}
}

func gmWantMembership(t *testing.T, got groupSelfState, want groupMembership, wantAdmin bool) {
	t.Helper()
	if got.Membership != want {
		t.Fatalf("membership = %q, want %q", got.Membership, want)
	}
	if got.IsAdmin != wantAdmin {
		t.Fatalf("admin = %v, want %v", got.IsAdmin, wantAdmin)
	}
}

// TestGroupSelfStateFields pins the flattening invariant: SelfIsMember is
// exactly the "member" tri-state and admin never survives a non-member state.
func TestGroupSelfStateFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		state          groupSelfState
		wantMembership string
		wantMember     bool
		wantAdmin      bool
	}{
		{"unknown", groupSelfState{Membership: groupMembershipUnknown}, "unknown", false, false},
		{"member", groupSelfState{Membership: groupMembershipMember}, "member", true, false},
		{"member admin", groupSelfState{Membership: groupMembershipMember, IsAdmin: true}, "member", true, true},
		{"left drops a stray admin", groupSelfState{Membership: groupMembershipLeft, IsAdmin: true}, "not_member", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			membership, member, admin := tt.state.fields()
			if membership != tt.wantMembership || member != tt.wantMember || admin != tt.wantAdmin {
				t.Fatalf("fields() = (%q, %v, %v), want (%q, %v, %v)",
					membership, member, admin, tt.wantMembership, tt.wantMember, tt.wantAdmin)
			}
		})
	}
}

// TestMatchSelfInRoster covers matching through every identity field a row can
// carry (primary JID, PN and LID), device-suffix normalization, and the rule
// that admin is only taken from a row that actually lists us.
func TestMatchSelfInRoster(t *testing.T) {
	t.Parallel()

	pn := gmPN("15550100")
	lid := gmLID("99887766")
	otherPN := gmPN("15550200")
	otherLID := gmLID("11223344")
	self := []types.JID{pn, lid}

	tests := []struct {
		name         string
		self         []types.JID
		participants []types.GroupParticipant
		wantListed   bool
		wantAdmin    bool
	}{
		{
			name: "primary PN matches",
			self: self,
			participants: []types.GroupParticipant{
				gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false),
			},
			wantListed: true,
		},
		{
			name: "primary LID matches",
			self: self,
			participants: []types.GroupParticipant{
				gmParticipant(lid, types.EmptyJID, types.EmptyJID, false, false),
			},
			wantListed: true,
		},
		{
			name: "phone number field matches when primary is LID",
			self: []types.JID{pn},
			participants: []types.GroupParticipant{
				gmParticipant(lid, pn, types.EmptyJID, false, false),
			},
			wantListed: true,
		},
		{
			name: "LID field matches when primary is PN",
			self: []types.JID{lid},
			participants: []types.GroupParticipant{
				gmParticipant(pn, types.EmptyJID, lid, false, false),
			},
			wantListed: true,
		},
		{
			name: "empty primary still matches through LID field",
			self: []types.JID{lid},
			participants: []types.GroupParticipant{
				gmParticipant(types.EmptyJID, types.EmptyJID, lid, false, false),
			},
			wantListed: true,
		},
		{
			name: "device suffix on self is normalized",
			self: []types.JID{gmAD(pn, 4)},
			participants: []types.GroupParticipant{
				gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false),
			},
			wantListed: true,
		},
		{
			name: "device suffix on participant is normalized",
			self: []types.JID{pn},
			participants: []types.GroupParticipant{
				gmParticipant(gmAD(pn, 7), types.EmptyJID, types.EmptyJID, false, false),
			},
			wantListed: true,
		},
		{
			name: "unrelated participant is not self",
			self: self,
			participants: []types.GroupParticipant{
				gmParticipant(otherPN, types.EmptyJID, otherLID, true, true),
			},
		},
		{
			name: "no self identities never matches",
			self: nil,
			participants: []types.GroupParticipant{
				gmParticipant(pn, types.EmptyJID, types.EmptyJID, true, false),
			},
		},
		{
			name: "admin flag comes from our row only",
			self: self,
			participants: []types.GroupParticipant{
				gmParticipant(otherPN, types.EmptyJID, otherLID, true, true),
				gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false),
			},
			wantListed: true,
		},
		{
			name: "super admin counts as admin",
			self: self,
			participants: []types.GroupParticipant{
				gmParticipant(types.EmptyJID, types.EmptyJID, lid, false, true),
			},
			wantListed: true,
			wantAdmin:  true,
		},
		{
			name: "admin on any duplicate self row wins",
			self: self,
			participants: []types.GroupParticipant{
				gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false),
				gmParticipant(types.EmptyJID, pn, lid, true, false),
			},
			wantListed: true,
			wantAdmin:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			listed, admin := matchSelfInRoster(tt.self, tt.participants)
			if listed != tt.wantListed || admin != tt.wantAdmin {
				t.Fatalf("matchSelfInRoster() = (%v, %v), want (%v, %v)", listed, admin, tt.wantListed, tt.wantAdmin)
			}
		})
	}
}

// TestRosterCoversAllMembers pins the partial/full rule: only a positive
// server count that both the raw rows and the de-duplicated identities reach
// makes absence meaningful.
func TestRosterCoversAllMembers(t *testing.T) {
	t.Parallel()

	a := gmParticipant(gmPN("111"), types.EmptyJID, types.EmptyJID, false, false)
	b := gmParticipant(gmPN("222"), types.EmptyJID, types.EmptyJID, false, false)
	c := gmParticipant(gmPN("333"), types.EmptyJID, types.EmptyJID, false, false)
	aPN := gmPN("111")
	aLID := gmLID("9001")
	aAsLIDRow := gmParticipant(aLID, types.EmptyJID, types.EmptyJID, false, false)
	aWithBoth := gmParticipant(aLID, aPN, types.EmptyJID, false, false)
	aAsPNRow := gmParticipant(aPN, types.EmptyJID, aLID, false, false)

	tests := []struct {
		name         string
		count        int
		participants []types.GroupParticipant
		want         bool
	}{
		{"unknown count is never complete", 0, nil, false},
		{"unknown count with rows is never complete", 0, []types.GroupParticipant{a, b}, false},
		{"short list is partial", 42, []types.GroupParticipant{a}, false},
		{"exact count is complete", 2, []types.GroupParticipant{a, b}, true},
		{"longer list is complete", 2, []types.GroupParticipant{a, b, c}, true},
		{"duplicate LID+PN rows do not complete the roster", 2, []types.GroupParticipant{aWithBoth, aAsPNRow}, false},
		{"duplicates that still leave enough people are complete", 2, []types.GroupParticipant{aAsLIDRow, aAsPNRow, b}, true},
		{"same user on different servers is a different person", 2, []types.GroupParticipant{
			gmParticipant(gmPN("111"), types.EmptyJID, types.EmptyJID, false, false),
			gmParticipant(gmLID("111"), types.EmptyJID, types.EmptyJID, false, false),
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := rosterCoversAllMembers(tt.count, tt.participants); got != tt.want {
				t.Fatalf("rosterCoversAllMembers(%d, %d rows) = %v, want %v", tt.count, len(tt.participants), got, tt.want)
			}
		})
	}
}

// TestUniqueGroupParticipants pins the identity de-duplication that roster
// completeness relies on.
func TestUniqueGroupParticipants(t *testing.T) {
	t.Parallel()

	pn := gmPN("111")
	lid := gmLID("9001")

	tests := []struct {
		name         string
		participants []types.GroupParticipant
		want         int
	}{
		{"empty roster", nil, 0},
		{"one row carrying every form", []types.GroupParticipant{
			gmParticipant(lid, pn, types.EmptyJID, false, false),
		}, 1},
		{"same person as LID and PN rows", []types.GroupParticipant{
			gmParticipant(lid, types.EmptyJID, types.EmptyJID, false, false),
			gmParticipant(pn, types.EmptyJID, lid, false, false),
		}, 1},
		{"two distinct people", []types.GroupParticipant{
			gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false),
			gmParticipant(gmPN("222"), types.EmptyJID, types.EmptyJID, false, false),
		}, 2},
		{"same user on different servers stays distinct", []types.GroupParticipant{
			gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false),
			gmParticipant(gmLID("111"), types.EmptyJID, types.EmptyJID, false, false),
		}, 2},
		{"identity-less rows count for nothing", []types.GroupParticipant{
			gmParticipant(types.EmptyJID, types.EmptyJID, types.EmptyJID, false, false),
		}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := uniqueGroupParticipants(tt.participants); got != tt.want {
				t.Fatalf("uniqueGroupParticipants() = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestGroupMembershipPartialRosterKeepsConfirmed is the core port: a partial
// participant list that omits us must not clear a confirmed membership, and
// must never invent admin rights.
func TestGroupMembershipPartialRosterKeepsConfirmed(t *testing.T) {
	t.Parallel()

	group := gmGroup("120363000000000001")
	pn := gmPN("15550100")
	lid := gmLID("99887766")
	self := []types.JID{pn, lid}
	other := gmParticipant(gmPN("15550200"), types.EmptyJID, types.EmptyJID, false, false)

	l := newGroupMembershipLedger()

	// A roster that lists us as admin confirms membership and admin.
	state := l.resolveGroupSelf(group, self, gmInfo(2, gmParticipant(pn, types.EmptyJID, types.EmptyJID, true, false), other), l.begin())
	gmWantMembership(t, state, groupMembershipMember, true)

	// A partial roster (42 members, one row) omits us: membership stays and
	// admin is not guessed.
	state = l.resolveGroupSelf(group, self, gmInfo(42, other), l.begin())
	gmWantMembership(t, state, groupMembershipMember, false)

	// With no confirmed state a partial roster is unknown - never "left".
	fresh := newGroupMembershipLedger()
	state = fresh.resolveGroupSelf(group, self, gmInfo(42, other), fresh.begin())
	gmWantMembership(t, state, groupMembershipUnknown, false)
}

// TestGroupMembershipCompleteRosterClears proves the other direction: a full
// roster without us is definitive, a partial one afterwards cannot undo it,
// and a roster listing us again re-confirms.
func TestGroupMembershipCompleteRosterClears(t *testing.T) {
	t.Parallel()

	group := gmGroup("120363000000000002")
	pn := gmPN("15550100")
	self := []types.JID{pn}
	other1 := gmParticipant(gmPN("15550200"), types.EmptyJID, types.EmptyJID, false, false)
	other2 := gmParticipant(gmPN("15550300"), types.EmptyJID, types.EmptyJID, false, false)

	l := newGroupMembershipLedger()

	// Confirm via a complete roster that lists us.
	state := l.resolveGroupSelf(group, self, gmInfo(2, gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false), other1), l.begin())
	gmWantMembership(t, state, groupMembershipMember, false)

	// A complete roster without us is definitive.
	state = l.resolveGroupSelf(group, self, gmInfo(2, other1, other2), l.begin())
	gmWantMembership(t, state, groupMembershipLeft, false)

	// A later partial list cannot resurrect us...
	state = l.resolveGroupSelf(group, self, gmInfo(42, other1), l.begin())
	gmWantMembership(t, state, groupMembershipLeft, false)

	// ...but a roster that lists us again can.
	state = l.resolveGroupSelf(group, self, gmInfo(2, other1, gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false)), l.begin())
	gmWantMembership(t, state, groupMembershipMember, false)
}

// TestGroupMembershipDuplicateRowsCannotClear is the re-audit finding: raw row
// count can reach ParticipantCount while the roster still omits us, because one
// person is repeated as a LID row and a PN row. That must stay partial and keep
// the confirmed membership.
func TestGroupMembershipDuplicateRowsCannotClear(t *testing.T) {
	t.Parallel()

	group := gmGroup("120363000000000006")
	pn := gmPN("15550100")
	lid := gmLID("99887766")
	self := []types.JID{pn, lid}
	otherPN := gmPN("15550200")
	otherLID := gmLID("11223344")

	l := newGroupMembershipLedger()

	// Confirmed member.
	state := l.resolveGroupSelf(group, self, gmInfo(2,
		gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false),
		gmParticipant(otherPN, types.EmptyJID, types.EmptyJID, false, false),
	), l.begin())
	gmWantMembership(t, state, groupMembershipMember, false)

	// Two raw rows reach ParticipantCount, but both are the same person:
	// the roster is partial and must not clear membership.
	state = l.resolveGroupSelf(group, self, gmInfo(2,
		gmParticipant(otherPN, types.EmptyJID, otherLID, false, false),
		gmParticipant(otherLID, otherPN, types.EmptyJID, false, false),
	), l.begin())
	gmWantMembership(t, state, groupMembershipMember, false)

	// Control: two genuinely distinct people is a complete roster.
	state = l.resolveGroupSelf(group, self, gmInfo(2,
		gmParticipant(otherPN, types.EmptyJID, types.EmptyJID, false, false),
		gmParticipant(gmPN("15550300"), types.EmptyJID, types.EmptyJID, false, false),
	), l.begin())
	gmWantMembership(t, state, groupMembershipLeft, false)
}

// TestGroupMembershipAccountIsolation is the other re-audit finding: the same
// group JID under a different account must not read the previous account's
// state, even when the roster is partial.
func TestGroupMembershipAccountIsolation(t *testing.T) {
	t.Parallel()

	group := gmGroup("120363000000000007")
	pnA := gmPN("15550100")
	lidA := gmLID("99887766")
	pnB := gmPN("15550400")
	lidB := gmLID("88776655")
	selfA := []types.JID{pnA, lidA}
	selfB := []types.JID{pnB, lidB}
	other := gmParticipant(gmPN("15550200"), types.EmptyJID, types.EmptyJID, false, false)

	l := newGroupMembershipLedger()

	// Account A is confirmed a member.
	state := l.resolveGroupSelf(group, selfA, gmInfo(1, gmParticipant(pnA, types.EmptyJID, types.EmptyJID, false, false)), l.begin())
	gmWantMembership(t, state, groupMembershipMember, false)

	// Account B sees the same group JID with a partial roster omitting B:
	// A's state must not leak across accounts.
	state = l.resolveGroupSelf(group, selfB, gmInfo(42, other), l.begin())
	gmWantMembership(t, state, groupMembershipUnknown, false)
}

// TestGroupMembershipExplicitRemovalSupersedes models the race upstream fixes
// with snapshots: a roster lookup started before a leave must not overwrite it
// when it finishes later.
func TestGroupMembershipExplicitRemovalSupersedes(t *testing.T) {
	t.Parallel()

	group := gmGroup("120363000000000003")
	pn := gmPN("15550100")
	self := []types.JID{pn}
	l := newGroupMembershipLedger()

	// A roster lookup starts...
	oldSeq := l.begin()
	// ...and while it is in flight the user leaves.
	l.record(groupMembershipEntryKey(groupMembershipAccountKey(self), group), false, l.begin())

	// The stale roster lists us, but it must not undo the leave.
	state := l.resolveGroupSelf(group, self, gmInfo(1, gmParticipant(pn, types.EmptyJID, types.EmptyJID, true, false)), oldSeq)
	gmWantMembership(t, state, groupMembershipLeft, false)

	// A newer roster re-confirms after a rejoin.
	state = l.resolveGroupSelf(group, self, gmInfo(1, gmParticipant(pn, types.EmptyJID, types.EmptyJID, false, false)), l.begin())
	gmWantMembership(t, state, groupMembershipMember, false)
}

// TestReconcileJoinedMembership proves the joined-groups list is a positive
// confirmation source: it re-confirms known leaves (and reports them for a UI
// refresh), never marks absent groups left, and older responses lose to newer
// observations.
func TestReconcileJoinedMembership(t *testing.T) {
	t.Parallel()

	a := gmGroup("120363000000000004")
	b := gmGroup("120363000000000005")
	account := groupMembershipAccountKey([]types.JID{gmPN("15550100")})
	keyA := groupMembershipEntryKey(account, a)
	keyB := groupMembershipEntryKey(account, b)

	l := newGroupMembershipLedger()

	// First sighting is a confirmation, not a rejoin: no refresh.
	if got := reconcileJoinedMembership(l, account, []types.JID{a}, l.begin()); len(got) != 0 {
		t.Fatalf("first confirmation reported a rejoin: %v", got)
	}
	if member, known := l.lookup(keyA); !known || !member {
		t.Fatalf("joined group not recorded: member=%v known=%v", member, known)
	}

	// A known leave followed by the joined list is a rejoin.
	l.record(keyA, false, l.begin())
	if got := reconcileJoinedMembership(l, account, []types.JID{a, b}, l.begin()); len(got) != 1 || got[0] != groupMembershipKey(a) {
		t.Fatalf("rejoin = %v, want [%s]", got, groupMembershipKey(a))
	}

	// Absence from the joined list never marks a group left.
	if member, _ := l.lookup(keyB); !member {
		t.Fatalf("joined group %s was not recorded as member", keyB)
	}

	// An older joined list cannot undo a newer leave.
	oldSeq := l.begin()
	l.record(keyB, false, l.begin())
	if got := reconcileJoinedMembership(l, account, []types.JID{b}, oldSeq); len(got) != 0 {
		t.Fatalf("stale joined list reported a rejoin: %v", got)
	}
	if member, _ := l.lookup(keyB); member {
		t.Fatalf("stale joined list undid a newer leave")
	}
}

// TestSelfGroupIdentities covers how both addressing forms of our account are
// assembled, including a failing or missing PN<->LID mapping.
func TestSelfGroupIdentities(t *testing.T) {
	t.Parallel()

	pn := gmPN("15550100")
	lid := gmLID("99887766")

	tests := []struct {
		name string
		own  types.JID
		alt  func(types.JID) (types.JID, error)
		want []types.JID
	}{
		{
			name: "counterpart form is added",
			own:  pn,
			alt:  func(types.JID) (types.JID, error) { return lid, nil },
			want: []types.JID{pn, lid},
		},
		{
			name: "device suffixes are stripped on both forms",
			own:  gmAD(pn, 3),
			alt:  func(types.JID) (types.JID, error) { return gmAD(lid, 5), nil },
			want: []types.JID{pn, lid},
		},
		{
			name: "failed lookup keeps the reported form",
			own:  pn,
			alt:  func(types.JID) (types.JID, error) { return types.EmptyJID, errors.New("no mapping") },
			want: []types.JID{pn},
		},
		{
			name: "empty counterpart is ignored",
			own:  pn,
			alt:  func(types.JID) (types.JID, error) { return types.EmptyJID, nil },
			want: []types.JID{pn},
		},
		{
			name: "same counterpart is not duplicated",
			own:  pn,
			alt:  func(types.JID) (types.JID, error) { return gmAD(pn, 9), nil },
			want: []types.JID{pn},
		},
		{
			name: "nil lookup keeps the reported form",
			own:  pn,
			alt:  nil,
			want: []types.JID{pn},
		},
		{
			name: "empty own identity",
			own:  types.EmptyJID,
			alt:  func(types.JID) (types.JID, error) { return lid, nil },
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := selfGroupIdentities(tt.own, tt.alt)
			if len(got) != len(tt.want) {
				t.Fatalf("selfGroupIdentities() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("selfGroupIdentities() = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// TestGroupMembershipAccountKey pins the account identity used to scope the
// ledger: PN preferred, LID fallback, device suffix stripped.
func TestGroupMembershipAccountKey(t *testing.T) {
	t.Parallel()

	pn := gmPN("15550100")
	lid := gmLID("99887766")

	tests := []struct {
		name string
		self []types.JID
		want string
	}{
		{"PN preferred over LID", []types.JID{lid, gmAD(pn, 3)}, pn.String()},
		{"LID fallback", []types.JID{gmAD(lid, 2)}, lid.String()},
		{"no identity", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := groupMembershipAccountKey(tt.self); got != tt.want {
				t.Fatalf("groupMembershipAccountKey() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestGroupMembershipLedgerOverflow pins the bounded-ledger behavior: once the
// cap is reached a new entry resets the map instead of growing it, and state is
// re-derived afterwards rather than being trusted.
func TestGroupMembershipLedgerOverflow(t *testing.T) {
	t.Parallel()

	l := newGroupMembershipLedger()
	for i := 0; i < maxGroupMembershipEntries; i++ {
		l.record(groupMembershipEntryKey("acct", gmGroup(fmt.Sprintf("%d", i))), true, l.begin())
	}
	first := groupMembershipEntryKey("acct", gmGroup("0"))
	if _, known := l.lookup(first); !known {
		t.Fatalf("entry missing before the bound was reached")
	}

	l.record(groupMembershipEntryKey("acct", gmGroup("overflow")), true, l.begin())
	if _, known := l.lookup(first); known {
		t.Fatalf("ledger exceeded its bound without dropping old entries")
	}
	if member, known := l.lookup(groupMembershipEntryKey("acct", gmGroup("overflow"))); !known || !member {
		t.Fatalf("new entry not stored after reset: member=%v known=%v", member, known)
	}
}
