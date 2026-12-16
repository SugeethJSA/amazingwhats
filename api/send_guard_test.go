package api

import (
	"context"
	"errors"
	"testing"

	"github.com/polymorfa/hypermeow"
	wastore "github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
)

// fakeSendGuard replaces the guard's lookups with fakes: no HyperMeow client,
// no SQLite and no network. The seams are package-level state, so these tests
// are deliberately not parallel.
type fakeSendGuard struct {
	blocklist    *types.Blocklist
	blocklistErr error
	blockCalls   int

	groups     []types.JID
	groupsErr  error
	groupsSet  bool
	groupCalls int
}

func (f *fakeSendGuard) install(t *testing.T) {
	t.Helper()
	oldBlock, oldGroups := sendGuardBlocklist, sendGuardJoinedGroups
	t.Cleanup(func() { sendGuardBlocklist, sendGuardJoinedGroups = oldBlock, oldGroups })

	sendGuardBlocklist = func(a *Api, ctx context.Context) (*types.Blocklist, error) {
		f.blockCalls++
		return f.blocklist, f.blocklistErr
	}
	if f.groupsSet {
		sendGuardJoinedGroups = func(a *Api, ctx context.Context) ([]types.JID, error) {
			f.groupCalls++
			return f.groups, f.groupsErr
		}
	} else {
		sendGuardJoinedGroups = nil
	}
}

// TestCheckSendAllowed covers every state the guard can see: a blocked
// contact, a left group, an allowed chat, and state that is missing or could
// not be loaded (which must fail open, never refuse).
func TestCheckSendAllowed(t *testing.T) {
	dm := types.NewJID("15550100", types.DefaultUserServer)
	lid := types.NewJID("99887766", types.HiddenUserServer)
	otherDM := types.NewJID("15550200", types.DefaultUserServer)
	group := types.NewJID("120363000000000001", types.GroupServer)
	newsletter := types.NewJID("120363000000000002", types.NewsletterServer)
	blocked := &types.Blocklist{Items: []types.BlocklistItem{{PN: dm, LID: lid}}}

	tests := []struct {
		name           string
		chat           types.JID
		env            fakeSendGuard
		wantRefused    bool
		wantBlockCalls int
		wantGroupCalls int
	}{
		{
			name: "blocked contact", chat: dm,
			env:            fakeSendGuard{blocklist: blocked},
			wantRefused:    true,
			wantBlockCalls: 1,
		},
		{
			name: "blocked contact addressed by LID", chat: lid,
			env:            fakeSendGuard{blocklist: blocked},
			wantRefused:    true,
			wantBlockCalls: 1,
		},
		{
			name: "unblocked contact", chat: otherDM,
			env:            fakeSendGuard{blocklist: blocked},
			wantBlockCalls: 1,
		},
		{
			name: "empty blocklist", chat: dm,
			env:            fakeSendGuard{blocklist: &types.Blocklist{}},
			wantBlockCalls: 1,
		},
		{
			name: "missing blocklist", chat: dm,
			env:            fakeSendGuard{},
			wantBlockCalls: 1,
		},
		{
			name: "blocklist unavailable fails open", chat: dm,
			env:            fakeSendGuard{blocklistErr: errors.New("offline")},
			wantBlockCalls: 1,
		},
		{
			name: "left group", chat: group,
			env:            fakeSendGuard{groupsSet: true},
			wantRefused:    true,
			wantGroupCalls: 1,
		},
		{
			name: "joined group", chat: group,
			env:            fakeSendGuard{groupsSet: true, groups: []types.JID{group}},
			wantGroupCalls: 1,
		},
		{
			name: "group membership unknown", chat: group,
			env: fakeSendGuard{},
		},
		{
			name: "group membership unavailable fails open", chat: group,
			env:            fakeSendGuard{groupsSet: true, groupsErr: errors.New("offline")},
			wantGroupCalls: 1,
		},
		{
			name: "blocked contact does not refuse a group", chat: group,
			env:            fakeSendGuard{blocklist: blocked, groupsSet: true, groups: []types.JID{group}},
			wantGroupCalls: 1,
		},
		{
			name: "other chat kinds are not checked", chat: newsletter,
			env: fakeSendGuard{blocklist: blocked, groupsSet: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := tc.env
			env.install(t)

			err := (&Api{}).checkSendAllowed(context.Background(), tc.chat)
			if tc.wantRefused {
				if !errors.Is(err, ErrSendBlockedChat) {
					t.Fatalf("err = %v, want ErrSendBlockedChat", err)
				}
			} else if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if env.blockCalls != tc.wantBlockCalls {
				t.Errorf("blocklist calls = %d, want %d", env.blockCalls, tc.wantBlockCalls)
			}
			if env.groupCalls != tc.wantGroupCalls {
				t.Errorf("joined-group calls = %d, want %d", env.groupCalls, tc.wantGroupCalls)
			}
		})
	}
}

// fakeSendGuardLIDs is the minimum LIDStore needed by the send guard's
// counterpart lookup. Stored values are returned verbatim so a test can hand
// back a device-suffixed (AD) JID and prove the guard normalizes it.
type fakeSendGuardLIDs struct {
	pnByLID map[types.JID]types.JID
	lidByPN map[types.JID]types.JID
}

func (s *fakeSendGuardLIDs) PutManyLIDMappings(ctx context.Context, mappings []wastore.LIDMapping) error {
	for _, m := range mappings {
		if err := s.PutLIDMapping(ctx, m.LID, m.PN); err != nil {
			return err
		}
	}
	return nil
}

func (s *fakeSendGuardLIDs) PutLIDMapping(_ context.Context, lid, jid types.JID) error {
	if s.pnByLID == nil {
		s.pnByLID = make(map[types.JID]types.JID)
	}
	if s.lidByPN == nil {
		s.lidByPN = make(map[types.JID]types.JID)
	}
	s.pnByLID[lid.ToNonAD()] = jid.ToNonAD()
	s.lidByPN[jid.ToNonAD()] = lid.ToNonAD()
	return nil
}

func (s *fakeSendGuardLIDs) GetPNForLID(_ context.Context, lid types.JID) (types.JID, error) {
	if pn, ok := s.pnByLID[lid.ToNonAD()]; ok {
		return pn, nil
	}
	return types.EmptyJID, errors.New("no PN for LID")
}

func (s *fakeSendGuardLIDs) GetLIDForPN(_ context.Context, pn types.JID) (types.JID, error) {
	if lid, ok := s.lidByPN[pn.ToNonAD()]; ok {
		return lid, nil
	}
	return types.EmptyJID, errors.New("no LID for PN")
}

func (s *fakeSendGuardLIDs) GetManyLIDsForPNs(_ context.Context, pns []types.JID) (map[types.JID]types.JID, error) {
	out := make(map[types.JID]types.JID)
	for _, pn := range pns {
		if lid, ok := s.lidByPN[pn.ToNonAD()]; ok {
			out[pn.ToNonAD()] = lid
		}
	}
	return out, nil
}

// TestIsBlockedChatCounterpartLookup proves that a blocklist entry carrying
// only one addressing form still blocks the chat addressed by the other, and
// that both resolved counterparts are normalized with ToNonAD before matching
// (IsBlocked compares JIDs exactly, so an AD JID would otherwise miss).
func TestIsBlockedChatCounterpartLookup(t *testing.T) {
	pn := types.NewJID("15550100", types.DefaultUserServer)
	lid := types.NewJID("99887766", types.HiddenUserServer)
	adPN := types.JID{User: pn.User, Server: pn.Server, Device: 2}
	adLID := types.JID{User: lid.User, Server: lid.Server, Device: 3}
	otherPN := types.NewJID("15550200", types.DefaultUserServer)

	pnOnly := &types.Blocklist{Items: []types.BlocklistItem{{PN: pn}}}
	lidOnly := &types.Blocklist{Items: []types.BlocklistItem{{LID: lid}}}

	tests := []struct {
		name      string
		chat      types.JID
		blocklist *types.Blocklist
		lids      *fakeSendGuardLIDs
		want      bool
	}{
		{
			name: "PN entry found from LID chat", chat: lid,
			blocklist: pnOnly,
			lids:      &fakeSendGuardLIDs{pnByLID: map[types.JID]types.JID{lid: pn}},
			want:      true,
		},
		{
			name: "LID entry found from PN chat", chat: pn,
			blocklist: lidOnly,
			lids:      &fakeSendGuardLIDs{lidByPN: map[types.JID]types.JID{pn: lid}},
			want:      true,
		},
		{
			name: "AD chat is normalized before lookup", chat: adLID,
			blocklist: pnOnly,
			lids:      &fakeSendGuardLIDs{pnByLID: map[types.JID]types.JID{lid: pn}},
			want:      true,
		},
		{
			name: "resolved PN from LID store is normalized", chat: lid,
			blocklist: pnOnly,
			lids:      &fakeSendGuardLIDs{pnByLID: map[types.JID]types.JID{lid: adPN}},
			want:      true,
		},
		{
			name: "resolved LID from LID store is normalized", chat: pn,
			blocklist: lidOnly,
			lids:      &fakeSendGuardLIDs{lidByPN: map[types.JID]types.JID{pn: adLID}},
			want:      true,
		},
		{
			name: "resolved counterpart that is not blocked", chat: lid,
			blocklist: &types.Blocklist{Items: []types.BlocklistItem{{PN: otherPN}}},
			lids:      &fakeSendGuardLIDs{pnByLID: map[types.JID]types.JID{lid: pn}},
		},
		{
			name: "unknown counterpart is allowed", chat: lid,
			blocklist: pnOnly,
			lids:      &fakeSendGuardLIDs{},
		},
	}

	oldBlock := sendGuardBlocklist
	t.Cleanup(func() { sendGuardBlocklist = oldBlock })

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			blocklist := tc.blocklist
			sendGuardBlocklist = func(a *Api, ctx context.Context) (*types.Blocklist, error) {
				return blocklist, nil
			}
			a := &Api{waClient: whatsmeow.NewClient(&wastore.Device{LIDs: tc.lids}, nil)}

			got, err := a.isBlockedChat(context.Background(), tc.chat)
			if err != nil {
				t.Fatalf("isBlockedChat() err = %v, want nil", err)
			}
			if got != tc.want {
				t.Errorf("isBlockedChat(%s) = %v, want %v", tc.chat, got, tc.want)
			}
		})
	}
}
