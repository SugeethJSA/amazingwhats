package api

import (
	"context"
	"errors"
	"testing"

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
