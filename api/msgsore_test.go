package api

import (
	"context"
	"errors"
	"testing"

	"github.com/polymorfa/hypermeow"
	wastore "github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
)

// quoteTestLIDs is the minimum LIDStore needed by quotedParticipant; err
// makes every PN lookup fail.
type quoteTestLIDs struct {
	lidByPN map[types.JID]types.JID
	err     error
}

func (s *quoteTestLIDs) PutManyLIDMappings(ctx context.Context, mappings []wastore.LIDMapping) error {
	for _, m := range mappings {
		if err := s.PutLIDMapping(ctx, m.LID, m.PN); err != nil {
			return err
		}
	}
	return nil
}

func (s *quoteTestLIDs) PutLIDMapping(_ context.Context, lid, jid types.JID) error {
	if s.lidByPN == nil {
		s.lidByPN = make(map[types.JID]types.JID)
	}
	s.lidByPN[jid.ToNonAD()] = lid.ToNonAD()
	return nil
}

func (s *quoteTestLIDs) GetPNForLID(_ context.Context, lid types.JID) (types.JID, error) {
	for pn, mapped := range s.lidByPN {
		if mapped == lid.ToNonAD() {
			return pn, nil
		}
	}
	return types.EmptyJID, errors.New("no PN for LID")
}

func (s *quoteTestLIDs) GetLIDForPN(_ context.Context, pn types.JID) (types.JID, error) {
	if s.err != nil {
		return types.EmptyJID, s.err
	}
	if lid, ok := s.lidByPN[pn.ToNonAD()]; ok {
		return lid, nil
	}
	return types.EmptyJID, errors.New("no LID for PN")
}

func (s *quoteTestLIDs) GetManyLIDsForPNs(_ context.Context, pns []types.JID) (map[types.JID]types.JID, error) {
	out := make(map[types.JID]types.JID)
	for _, pn := range pns {
		if lid, ok := s.lidByPN[pn.ToNonAD()]; ok {
			out[pn.ToNonAD()] = lid
		}
	}
	return out, nil
}

// TestQuotedParticipantAddressing pins 9c82046: the quoted sender is named in
// the form the chat addresses members by, and any lookup failure keeps the
// stored form instead of dropping the participant.
func TestQuotedParticipantAddressing(t *testing.T) {
	pn := types.NewJID("15550100", types.DefaultUserServer)
	lid := types.NewJID("99887766", types.HiddenUserServer)
	group := types.NewJID("120363000000000001", types.GroupServer)
	dm := types.NewJID("15550100", types.DefaultUserServer)

	oldInfo := quotedGroupInfo
	t.Cleanup(func() { quotedGroupInfo = oldInfo })

	tests := []struct {
		name      string
		chat      types.JID
		sender    types.JID
		mode      types.AddressingMode
		rosterErr error
		lids      *quoteTestLIDs
		want      types.JID
		wantCalls int
	}{
		{
			name: "LID-addressed group resolves the sender's LID", chat: group, sender: pn,
			mode: types.AddressingModeLID,
			lids: &quoteTestLIDs{lidByPN: map[types.JID]types.JID{pn.ToNonAD(): lid}},
			want: lid, wantCalls: 1,
		},
		{
			name: "PN-addressed group keeps the PN", chat: group, sender: pn,
			mode: types.AddressingModePN,
			lids: &quoteTestLIDs{lidByPN: map[types.JID]types.JID{pn.ToNonAD(): lid}},
			want: pn, wantCalls: 1,
		},
		{
			name: "DM keeps the PN without a roster query", chat: dm, sender: pn,
			mode: types.AddressingModeLID,
			lids: &quoteTestLIDs{lidByPN: map[types.JID]types.JID{pn.ToNonAD(): lid}},
			want: pn, wantCalls: 0,
		},
		{
			name: "roster failure falls back unchanged", chat: group, sender: pn,
			mode: types.AddressingModeLID, rosterErr: errors.New("no roster"),
			lids: &quoteTestLIDs{lidByPN: map[types.JID]types.JID{pn.ToNonAD(): lid}},
			want: pn, wantCalls: 1,
		},
		{
			name: "LID lookup failure falls back unchanged", chat: group, sender: pn,
			mode: types.AddressingModeLID,
			lids: &quoteTestLIDs{err: errors.New("no mapping")},
			want: pn, wantCalls: 1,
		},
		{
			name: "already-LID sender kept", chat: group, sender: lid,
			mode: types.AddressingModeLID,
			lids: &quoteTestLIDs{},
			want: lid, wantCalls: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			quotedGroupInfo = func(_ *Api, _ context.Context, _ types.JID) (*types.GroupInfo, error) {
				calls++
				if tt.rosterErr != nil {
					return nil, tt.rosterErr
				}
				return &types.GroupInfo{AddressingMode: tt.mode}, nil
			}
			a := &Api{ctx: context.Background(), waClient: whatsmeow.NewClient(&wastore.Device{LIDs: tt.lids}, nil)}
			if got := a.quotedParticipant(tt.chat, tt.sender); got != tt.want {
				t.Fatalf("quotedParticipant = %s, want %s", got, tt.want)
			}
			if calls != tt.wantCalls {
				t.Fatalf("roster calls = %d, want %d", calls, tt.wantCalls)
			}
		})
	}
}
