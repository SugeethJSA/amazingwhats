package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"sync"

	"github.com/lugvitc/amazingwhats/internal/wa"
	"github.com/nyaruka/phonenumbers"
	"github.com/polymorfa/hypermeow"
	"github.com/polymorfa/hypermeow/types"
)

type Group struct {
	GroupName        string             `json:"group_name"`
	GroupTopic       string             `json:"group_topic,omitempty"`
	IsGroupLock      bool               `json:"is_group_lock"`
	IsGroupAnnounce  bool               `json:"is_group_announce"`
	MemberAddMode    string             `json:"member_add_mode"`
	JoinApproval     bool               `json:"join_approval"`
	ParentJID        string             `json:"parent_jid,omitempty"`
	GroupOwner       Contact            `json:"group_owner"`
	GroupCreatedAt   string             `json:"group_created_at"`
	ParticipantCount int                `json:"participant_count"`
	Participants     []GroupParticipant `json:"group_participants"`

	// SelfMembership records what this response proves about our own account:
	// "member", "not_member", or "unknown" when a partial participant list
	// omitted us and no earlier observation confirmed membership. Only a
	// roster that lists us, a complete roster, the joined-groups list or an
	// explicit not-in-group/leave result ever changes it. SelfIsMember and
	// SelfIsAdmin are conveniences for callers; admin is only ever set from a
	// roster that actually lists us as an admin.
	SelfMembership string `json:"self_membership"`
	SelfIsMember   bool   `json:"self_is_member"`
	SelfIsAdmin    bool   `json:"self_is_admin"`
}

type GroupParticipant struct {
	Contact Contact `json:"contact"`
	IsAdmin bool    `json:"is_admin"`
	// ActionJID is the participant's stable canonical identity: the LID when
	// HyperMeow/WhatsApp knows one, otherwise the PN. Group
	// promote/demote/remove actions must use this exact identifier;
	// Contact.JID stays the PN-canonical form for display/lookup.
	ActionJID string `json:"action_jid,omitempty"`
}

// isLIDIdentityJID reports whether jid is an LID-form user identity (the lid
// or hosted-lid server). LIDs are the stable Signal identity and are preferred
// over phone numbers for participant addressing.
func isLIDIdentityJID(jid types.JID) bool {
	if jid.IsEmpty() {
		return false
	}
	agent := jid.ActualAgent()
	return agent == types.LIDDomain || agent == types.HostedLIDDomain
}

// canonicalGroupParticipantJID is the pure selection policy for group
// participants. It takes the two already-resolved forms of one identity and
// returns:
//
//   - canonical: the stable identity used for participant keys, admin actions,
//     mute/reaction addressing and de-duplication. A valid LID always wins;
//     the PN is only a fallback when no LID is known.
//   - display: the PN used for contact-name lookup and phone formatting. When
//     no PN is known the LID is returned so the caller still has something to
//     show.
//
// Keeping the policy pure makes it unit-testable without a live client;
// groupParticipantIdentities resolves the two inputs via the device LID map
// and delegates the choice here.
func canonicalGroupParticipantJID(lid, pn types.JID) (canonical, display types.JID) {
	hasLID := isLIDIdentityJID(lid)
	hasPN := !pn.IsEmpty() && !isLIDIdentityJID(pn)
	switch {
	case hasLID && hasPN:
		return lid.ToNonAD(), pn.ToNonAD()
	case hasLID:
		return lid.ToNonAD(), lid.ToNonAD()
	case hasPN:
		return pn.ToNonAD(), pn.ToNonAD()
	default:
		return types.EmptyJID, types.EmptyJID
	}
}

// groupParticipantIdentities resolves a participant's reported JID into its
// stable canonical identity and its display PN using the device LID/PN map.
// HyperMeow reports group participants with a primary JID that is often
// already an LID, but it can be a PN. Device.GetAltJID returns the opposite
// form (LID->PN or PN->LID); resolving both here is what stops a PN report
// from silently discarding the stable LID (D-AUD-008f). When no alternate is
// known we keep the reported form instead of inventing or dropping an
// identity. It deliberately does NOT call canonicalUserJID: that helper is
// the display-name policy used by contacts/chat-list call sites and must keep
// resolving LID->PN unchanged.
func groupParticipantIdentities(ctx context.Context, client *whatsmeow.Client, reported types.JID) (canonical, display types.JID) {
	reported = reported.ToNonAD()
	// canonicalGroupParticipantJID takes (lid, pn) in that order. A reported
	// JID can be either form, so route it into the correct slot before the
	// pure selector sees it — otherwise a PN fallback lands in the lid slot
	// and is discarded as empty.
	fallback := func() (types.JID, types.JID) {
		if isLIDIdentityJID(reported) {
			return canonicalGroupParticipantJID(reported, types.EmptyJID)
		}
		return canonicalGroupParticipantJID(types.EmptyJID, reported)
	}
	if client == nil || client.Store == nil {
		return fallback()
	}
	alt, err := client.Store.GetAltJID(ctx, reported)
	if err != nil || alt.IsEmpty() {
		return fallback()
	}
	if isLIDIdentityJID(reported) {
		return canonicalGroupParticipantJID(reported, alt)
	}
	return canonicalGroupParticipantJID(alt, reported)
}

// groupMembership is the tri-state record of our own relation to a group.
// "unknown" is an honest answer, not a leave: a partial participant list that
// omits our account proves nothing, and callers must not treat it as "left".
type groupMembership string

const (
	groupMembershipUnknown groupMembership = "unknown"
	groupMembershipMember  groupMembership = "member"
	groupMembershipLeft    groupMembership = "not_member"
)

// groupSelfState is the self-membership part of a Group response.
type groupSelfState struct {
	Membership groupMembership
	IsAdmin    bool
}

// fields flattens the state into the Group response fields. SelfIsMember is
// derived from the tri-state and admin only survives for a member, so the
// fields can never disagree with each other.
func (s groupSelfState) fields() (membership string, isMember, isAdmin bool) {
	isMember = s.Membership == groupMembershipMember
	return string(s.Membership), isMember, isMember && s.IsAdmin
}

// maxGroupMembershipEntries bounds the ledger like the client's group cache.
// Dropping entries only loses an optimization: the next authoritative roster,
// joined list or explicit leave re-derives them.
const maxGroupMembershipEntries = 4096

type groupMembershipEntry struct {
	member bool
	seq    uint64
}

// groupMembershipRecord is the outcome of one ledger observation.
type groupMembershipRecord struct {
	Current bool // the state stored after the call
	Known   bool // some state is known
	Applied bool // this observation is the one that is stored
	Changed bool // a known state flipped
}

// groupMembershipLedger remembers the last confirmed membership per group JID
// for this process. It is the counterpart of the joined-groups state the
// upstream client keeps per session: a participant list that merely omits us
// is reconciled against what was already confirmed instead of being read as a
// leave (upstream 6ecccd5, D-GROUPMEMBER-001).
//
// Observations are ordered by a sequence number taken before the network call
// (begin), so a slow response cannot overwrite a newer leave or join. Only
// definitive sources write here: a roster that lists us, a complete roster,
// the joined-groups list, an explicit not-in-group error or a successful
// leave. A stale entry is corrected by the next such observation.
type groupMembershipLedger struct {
	mu    sync.Mutex
	seq   uint64
	known map[string]groupMembershipEntry
}

func newGroupMembershipLedger() *groupMembershipLedger {
	return &groupMembershipLedger{known: make(map[string]groupMembershipEntry)}
}

// groupMembershipState is the process-wide ledger shared by the group API.
// Entries are keyed by account identity AND group JID, so after a logout or an
// account switch the previous account's state can never be returned: a lookup
// under a different account simply misses and stays "unknown" until an
// authoritative observation. The ledger is bounded and never persisted.
var groupMembershipState = newGroupMembershipLedger()

// groupMembershipKey normalizes a group JID to its stable key (no device).
func groupMembershipKey(jid types.JID) string {
	if jid.IsEmpty() {
		return ""
	}
	return jid.ToNonAD().String()
}

// groupMembershipAccountKey identifies the account a ledger entry belongs to.
// The PN is preferred because it is the stable phone-number identity; when no
// PN is known the LID is used instead. An empty result means "account unknown"
// and is kept distinct from every real account, so it can never read a real
// account's entry. If the same account yields a different key later (a mapping
// appeared or disappeared) only continuity is lost - the answer stays
// "unknown" - never another account's state.
func groupMembershipAccountKey(self []types.JID) string {
	pn, lid := "", ""
	for _, jid := range self {
		jid = jid.ToNonAD()
		if jid.IsEmpty() {
			continue
		}
		switch jid.Server {
		case types.DefaultUserServer, types.LegacyUserServer:
			if pn == "" || jid.String() < pn {
				pn = jid.String()
			}
		default:
			if lid == "" || jid.String() < lid {
				lid = jid.String()
			}
		}
	}
	if pn != "" {
		return pn
	}
	return lid
}

// groupMembershipEntryKey scopes one group entry to one account. The NUL
// separator keeps account and group JIDs from running together.
func groupMembershipEntryKey(account string, group types.JID) string {
	groupKey := groupMembershipKey(group)
	if groupKey == "" {
		return ""
	}
	return account + "\x00" + groupKey
}

// begin returns a sequence for an observation that will be recorded later.
func (l *groupMembershipLedger) begin() uint64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	return l.seq
}

// record stores member for groupJID unless a newer observation is already
// stored. It reports the state that is current afterwards, not the state the
// caller wanted to store.
func (l *groupMembershipLedger) record(groupJID string, member bool, seq uint64) groupMembershipRecord {
	if l == nil || groupJID == "" {
		return groupMembershipRecord{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.known == nil {
		l.known = make(map[string]groupMembershipEntry)
	}
	entry, known := l.known[groupJID]
	if known && seq < entry.seq {
		return groupMembershipRecord{Current: entry.member, Known: true}
	}
	if !known && len(l.known) >= maxGroupMembershipEntries {
		l.known = make(map[string]groupMembershipEntry)
	}
	l.known[groupJID] = groupMembershipEntry{member: member, seq: seq}
	return groupMembershipRecord{Current: member, Known: true, Applied: true, Changed: known && entry.member != member}
}

// lookup returns the confirmed state without changing it.
func (l *groupMembershipLedger) lookup(groupJID string) (member, known bool) {
	if l == nil || groupJID == "" {
		return false, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, known := l.known[groupJID]
	return entry.member, known
}

// groupParticipantIdentityForms returns every identity a participant row
// carries, normalized: the primary JID plus the optional phone number (PN) and
// LID. ToNonAD strips device suffixes, so an AD form matches its bare form.
func groupParticipantIdentityForms(p types.GroupParticipant) []types.JID {
	forms := make([]types.JID, 0, 3)
	for _, jid := range []types.JID{p.JID, p.PhoneNumber, p.LID} {
		if jid.IsEmpty() {
			continue
		}
		forms = append(forms, jid.ToNonAD())
	}
	return forms
}

// matchSelfInRoster reports whether participants list our account and whether
// any listing of us is an admin. self must carry every addressing form of our
// account (PN and LID); each row is checked on all of its identity fields, so a
// roster that reports us only as an LID (or only as a PN) still matches. Exact
// normalized JID equality is used: we never guess that two different users are
// the same person.
func matchSelfInRoster(self []types.JID, participants []types.GroupParticipant) (listed, admin bool) {
	selfSet := make(map[types.JID]struct{}, len(self))
	for _, jid := range self {
		if jid = jid.ToNonAD(); !jid.IsEmpty() {
			selfSet[jid] = struct{}{}
		}
	}
	if len(selfSet) == 0 {
		return false, false
	}
	for _, p := range participants {
		for _, form := range groupParticipantIdentityForms(p) {
			if _, ok := selfSet[form]; !ok {
				continue
			}
			listed = true
			admin = admin || p.IsAdmin || p.IsSuperAdmin
			break
		}
	}
	return listed, admin
}

// uniqueGroupParticipants counts distinct people in a roster. A roster may
// repeat one account as a LID row and a PN row, so rows that share any
// normalized identity form are merged (union-find over full JIDs: the server is
// kept in the key, so a PN and a LID with the same numeric user never collapse).
// Rows carrying no identity at all count for nothing - an unidentifiable row
// must not help a roster look complete.
func uniqueGroupParticipants(participants []types.GroupParticipant) int {
	parent := make(map[types.JID]types.JID)
	var find func(types.JID) types.JID
	find = func(jid types.JID) types.JID {
		p, ok := parent[jid]
		if !ok || p == jid {
			parent[jid] = jid
			return jid
		}
		root := find(p)
		parent[jid] = root
		return root
	}
	union := func(a, b types.JID) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	for _, participant := range participants {
		forms := groupParticipantIdentityForms(participant)
		if len(forms) == 0 {
			continue
		}
		// Register the row's first form even when it is the only one: find is
		// what inserts an identity into the union-find, and a single-identity
		// row would otherwise never enter it (and never be counted).
		find(forms[0])
		for i := 1; i < len(forms); i++ {
			union(forms[0], forms[i])
		}
	}
	roots := make(map[types.JID]struct{}, len(parent))
	for form := range parent {
		roots[find(form)] = struct{}{}
	}
	return len(roots)
}

// rosterCoversAllMembers reports whether a participant slice can be treated as
// the group's full roster, i.e. whether absence from it proves anything.
// ParticipantCount is the server's member count for the query. Raw rows cannot
// be compared to it directly: a roster may repeat one account as a LID row and
// a PN row, so the count is only trusted when the de-duplicated identities also
// reach it. A zero or unknown count, or a list whose unique identities fall
// short, is partial - an omitted account then proves nothing. Even a reached
// count is a signal, not a proof when duplicate rows carry no shared identity;
// an explicit not-in-group error or a leave result stays the authoritative
// removal signal.
func rosterCoversAllMembers(participantCount int, participants []types.GroupParticipant) bool {
	if participantCount <= 0 || len(participants) < participantCount {
		return false
	}
	return uniqueGroupParticipants(participants) >= participantCount
}

// resolveGroupSelf reconciles one participant roster with the ledger and
// returns what the response may claim about our account:
//
//   - the roster lists us: member, with admin taken from our row(s);
//   - the roster is complete but omits us: not a member;
//   - the roster is partial and omits us: the last confirmed state when one
//     exists, otherwise unknown. It is never turned into "left" here.
//
// A lookup that finishes before the joined-groups list arrives, or a truncated
// participant list, therefore cannot overwrite a confirmed membership. Admin
// is only ever inferred from a row that actually lists us.
func (l *groupMembershipLedger) resolveGroupSelf(groupJID types.JID, self []types.JID, gi *types.GroupInfo, seq uint64) groupSelfState {
	if gi == nil {
		return groupSelfState{Membership: groupMembershipUnknown}
	}
	key := groupMembershipEntryKey(groupMembershipAccountKey(self), groupJID)
	listed, admin := matchSelfInRoster(self, gi.Participants)
	if listed {
		rec := l.record(key, true, seq)
		if rec.Known && !rec.Current {
			// A newer observation (an explicit leave) superseded this roster.
			return groupSelfState{Membership: groupMembershipLeft}
		}
		return groupSelfState{Membership: groupMembershipMember, IsAdmin: admin && rec.Applied}
	}
	if rosterCoversAllMembers(gi.ParticipantCount, gi.Participants) {
		rec := l.record(key, false, seq)
		if rec.Known && rec.Current {
			// A newer positive observation won over this complete roster.
			return groupSelfState{Membership: groupMembershipMember}
		}
		return groupSelfState{Membership: groupMembershipLeft}
	}
	if member, known := l.lookup(key); known {
		if member {
			return groupSelfState{Membership: groupMembershipMember}
		}
		return groupSelfState{Membership: groupMembershipLeft}
	}
	return groupSelfState{Membership: groupMembershipUnknown}
}

// reconcileJoinedMembership records the joined-groups list as confirmed
// membership for one account. GetJoinedGroups only returns groups we
// participate in, so it confirms membership even when a group's participant
// list is partial. It returns the groups that were previously known to be left
// and are now confirmed again, so an open chat can be refreshed. Groups absent
// from the list are NOT marked left: this list is a positive confirmation
// source, and a leave has its own explicit signal (not-in-group error or leave
// result).
func reconcileJoinedMembership(l *groupMembershipLedger, account string, groups []types.JID, seq uint64) []string {
	var rejoined []string
	for _, jid := range groups {
		key := groupMembershipEntryKey(account, jid)
		if key == "" {
			continue
		}
		if rec := l.record(key, true, seq); rec.Applied && rec.Changed && rec.Current {
			rejoined = append(rejoined, groupMembershipKey(jid))
		}
	}
	return rejoined
}

// appendGroupIdentity adds jid to ids once, normalized: device suffixes are
// stripped, empty identities are skipped and duplicates are not repeated.
func appendGroupIdentity(ids []types.JID, jid types.JID) []types.JID {
	jid = jid.ToNonAD()
	if jid.IsEmpty() {
		return ids
	}
	for _, existing := range ids {
		if existing == jid {
			return ids
		}
	}
	return append(ids, jid)
}

// selfGroupIdentities returns every addressing form of our account a group
// roster may use: always the reported JID, plus its counterpart (PN<->LID)
// when alt resolves one. alt may fail when the device store has no mapping;
// the reported form is still returned. Device suffixes are stripped so an AD
// Store.ID matches a bare roster entry.
func selfGroupIdentities(own types.JID, alt func(types.JID) (types.JID, error)) []types.JID {
	ids := appendGroupIdentity(nil, own)
	if len(ids) == 0 || alt == nil {
		return ids
	}
	other, err := alt(ids[0])
	if err != nil {
		return ids
	}
	return appendGroupIdentity(ids, other)
}

// groupSelfIdentities resolves both addressing forms of our account from the
// device store, so self matching does not depend on which form WhatsApp
// reported for us in a roster. The device's own LID is included even when the
// LID store cannot map it.
func (a *Api) groupSelfIdentities(ctx context.Context) []types.JID {
	if a.waClient == nil || a.waClient.Store == nil || a.waClient.Store.ID == nil {
		return nil
	}
	ids := selfGroupIdentities(*a.waClient.Store.ID, func(jid types.JID) (types.JID, error) {
		if a.waClient.Store.LIDs == nil {
			return types.EmptyJID, errors.New("no LID store")
		}
		if isLIDIdentityJID(jid) {
			return a.waClient.Store.LIDs.GetPNForLID(ctx, jid)
		}
		return a.waClient.Store.LIDs.GetLIDForPN(ctx, jid)
	})
	return appendGroupIdentity(ids, a.waClient.Store.LID)
}

// groupMembershipChanged is the seam that tells an open group UI that a
// previous "left" answer was superseded by confirmed membership. Tests replace
// it; production refreshes the chat list, which re-reads group info.
var groupMembershipChanged = func(a *Api, groupJID string) {
	if a == nil || a.app == nil {
		return
	}
	a.app.Event.Emit("wa:chat_list_refresh")
}

func (a *Api) FetchGroups() ([]wa.Group, error) {
	if a.cw != nil {
		if err := a.cw.FetchAndStoreGroups(a.waClient); err != nil {
			log.Println("FetchGroups: cache refresh failed:", err)
		}
	}

	account := groupMembershipAccountKey(a.groupSelfIdentities(a.ctx))
	seq := groupMembershipState.begin()
	groups, err := a.waClient.GetJoinedGroups(a.ctx)
	if err != nil {
		return nil, err
	}
	// GetJoinedGroups is the authoritative "we participate" list: it confirms
	// membership even when a group's participant list is partial. Absence from
	// it never marks a group left; explicit leave signals do that instead.
	joinedJIDs := make([]types.JID, 0, len(groups))
	for _, g := range groups {
		if g != nil {
			joinedJIDs = append(joinedJIDs, g.JID)
		}
	}
	for _, groupJID := range reconcileJoinedMembership(groupMembershipState, account, joinedJIDs, seq) {
		groupMembershipChanged(a, groupJID)
	}

	var result []wa.Group
	for _, g := range groups {
		parentJID := ""
		if !g.LinkedParentJID.IsEmpty() {
			parentJID = g.LinkedParentJID.String()
		}
		result = append(result, wa.Group{
			JID:              g.JID.String(),
			Name:             g.Name,
			Topic:            g.Topic,
			OwnerJID:         g.OwnerJID.String(),
			ParticipantCount: len(g.Participants),
			ParentJID:        parentJID,
			IsParent:         g.IsParent,
			IsDefaultSub:     g.IsDefaultSubGroup,
		})
	}
	return result, nil
}

func (a *Api) GetGroupInfo(jidStr string) (Group, error) {
	if !strings.HasSuffix(jidStr, "@g.us") {
		return Group{}, fmt.Errorf("JID is not a group JID")
	}
	jid, err := types.ParseJID(jidStr)
	if err != nil {
		return Group{}, fmt.Errorf("invalid JID: %w", err)
	}

	self := a.groupSelfIdentities(a.ctx)
	account := groupMembershipAccountKey(self)
	seq := groupMembershipState.begin()
	GroupInfo, err := a.waClient.GetGroupInfo(a.ctx, jid)

	if err != nil {
		if errors.Is(err, whatsmeow.ErrNotInGroup) {
			// The server explicitly said we are not in the group. This is the
			// authoritative removal signal; a roster omission is not.
			groupMembershipState.record(groupMembershipEntryKey(account, jid), false, seq)
		}
		return Group{}, err
	}

	// Batch-load the contact store once instead of querying it once per
	// participant (large groups previously cost O(n) individual lookups).
	allContacts, err := a.waClient.Store.Contacts.GetAllContacts(a.ctx)
	if err != nil {
		return Group{}, err
	}

	// buildContact uses the PN-canonical JID only for the contact-name lookup
	// and phone-number display (same policy as the chat list / contact lookups).
	// A participant's stable identity is carried separately in
	// GroupParticipant.ActionJID, resolved by groupParticipantIdentities so
	// a LID is never silently replaced by its PN.
	buildContact := func(jid types.JID) Contact {
		displayJID := canonicalUserJID(a.ctx, a.waClient, jid)
		c, found := allContacts[displayJID]
		fullName, firstName, pushName, businessName := "", "", "", ""
		if found {
			fullName = c.FullName
			firstName = c.FirstName
			pushName = c.PushName
			businessName = c.BusinessName
		}
		// Unnamed participants (and LIDs with no PN mapping) still get a
		// phone-formatted row so the group panel always has something to show.
		phno := ""
		if num, perr := phonenumbers.Parse("+"+displayJID.User, ""); perr == nil {
			phno = phonenumbers.Format(num, phonenumbers.INTERNATIONAL)
		}
		return Contact{
			Phno:       phno,
			JID:        displayJID.String(),
			FullName:   fullName,
			Short:      firstName,
			PushName:   pushName,
			IsBusiness: businessName != "",
		}
	}

	participants := make([]GroupParticipant, 0, len(GroupInfo.Participants))
	for _, p := range GroupInfo.Participants {
		// Display/contact lookup stays PN-canonical via buildContact; the
		// action identity is resolved to the stable LID when one is known.
		canonical, _ := groupParticipantIdentities(a.ctx, a.waClient, p.JID)
		actionJID := canonical.String()
		if actionJID == "" {
			actionJID = p.JID.String()
		}
		participants = append(participants, GroupParticipant{
			Contact:   buildContact(p.JID),
			IsAdmin:   p.IsAdmin,
			ActionJID: actionJID,
		})
	}
	parentJID := ""
	if !GroupInfo.LinkedParentJID.IsEmpty() {
		parentJID = GroupInfo.LinkedParentJID.String()
	}
	owner := buildContact(GroupInfo.OwnerJID)
	selfState := groupMembershipState.resolveGroupSelf(jid, self, GroupInfo, seq)
	selfMembership, selfIsMember, selfIsAdmin := selfState.fields()
	return Group{
		GroupName:        GroupInfo.GroupName.Name,
		GroupTopic:       GroupInfo.GroupTopic.Topic,
		IsGroupLock:      GroupInfo.GroupLocked.IsLocked,
		IsGroupAnnounce:  GroupInfo.GroupAnnounce.IsAnnounce,
		MemberAddMode:    string(GroupInfo.MemberAddMode),
		JoinApproval:     GroupInfo.GroupMembershipApprovalMode.IsJoinApprovalRequired,
		ParentJID:        parentJID,
		GroupOwner:       owner,
		GroupCreatedAt:   GroupInfo.GroupCreated.Format("2006-01-02 15:04:05"),
		ParticipantCount: GroupInfo.ParticipantCount,
		Participants:     participants,
		SelfMembership:   selfMembership,
		SelfIsMember:     selfIsMember,
		SelfIsAdmin:      selfIsAdmin,
	}, nil
}

func (a *Api) CreateGroup(name string, participantJIDs []string) (string, error) {
	if a.waClient.Store.ID == nil {
		return "", fmt.Errorf("not logged in")
	}
	participants := make([]types.JID, len(participantJIDs))
	for i, jidStr := range participantJIDs {
		jid, err := types.ParseJID(jidStr)
		if err != nil {
			return "", fmt.Errorf("invalid participant JID %s: %w", jidStr, err)
		}
		participants[i] = jid.ToNonAD()
	}
	groupInfo, err := a.waClient.CreateGroup(a.ctx, whatsmeow.ReqCreateGroup{
		Name:         name,
		Participants: participants,
	})
	if err != nil {
		return "", err
	}
	slog.Info(fmt.Sprintf("Created group %s (%s)", groupInfo.GroupName.Name, groupInfo.JID), "source", "groups")
	return groupInfo.JID.String(), nil
}

func (a *Api) AddGroupParticipants(groupJID string, participantJIDs []string) error {
	return a.updateParticipants(groupJID, participantJIDs, whatsmeow.ParticipantChangeAdd)
}

func (a *Api) RemoveGroupParticipants(groupJID string, participantJIDs []string) error {
	return a.updateParticipants(groupJID, participantJIDs, whatsmeow.ParticipantChangeRemove)
}

func (a *Api) PromoteGroupParticipants(groupJID string, participantJIDs []string) error {
	return a.updateParticipants(groupJID, participantJIDs, whatsmeow.ParticipantChangePromote)
}

func (a *Api) DemoteGroupParticipants(groupJID string, participantJIDs []string) error {
	return a.updateParticipants(groupJID, participantJIDs, whatsmeow.ParticipantChangeDemote)
}

func (a *Api) updateParticipants(groupJID string, participantJIDs []string, action whatsmeow.ParticipantChange) error {
	jid, err := types.ParseJID(groupJID)
	if err != nil {
		return err
	}
	// Use the participant JIDs verbatim. Do NOT canonicalize them to PN here:
	// the UI passes back GroupParticipant.action_jid (the primary JID, which
	// may be an LID), and whatsmeow needs that exact identifier for the action.
	jids := make([]types.JID, len(participantJIDs))
	for i, p := range participantJIDs {
		jids[i], err = types.ParseJID(p)
		if err != nil {
			return fmt.Errorf("invalid JID %s: %w", p, err)
		}
	}
	_, err = a.waClient.UpdateGroupParticipants(a.ctx, jid, jids, action)
	if err != nil {
		return err
	}
	slog.Info(fmt.Sprintf("%s %d participants in %s", action, len(jids), groupJID), "source", "groups")
	return nil
}

func (a *Api) SetGroupName(groupJID, name string) error {
	jid, err := types.ParseJID(groupJID)
	if err != nil {
		return err
	}
	return a.waClient.SetGroupName(a.ctx, jid, name)
}

func (a *Api) SetGroupPhoto(groupJID, base64Data string) error {
	jid, err := types.ParseJID(groupJID)
	if err != nil {
		return err
	}
	// The frontend reads uploads with FileReader.readAsDataURL, which prefixes
	// the payload with a data: URL. Accept both that form and raw base64.
	if strings.HasPrefix(base64Data, "data:") {
		if comma := strings.IndexByte(base64Data, ','); comma >= 0 {
			base64Data = base64Data[comma+1:]
		}
	}
	data, err := base64.StdEncoding.DecodeString(base64Data)
	if err != nil {
		return fmt.Errorf("decode base64: %w", err)
	}
	_, err = a.waClient.SetGroupPhoto(a.ctx, jid, data)
	if err != nil {
		return err
	}
	slog.Info(fmt.Sprintf("Set group photo for %s", groupJID), "source", "groups")
	return nil
}

func (a *Api) LeaveGroup(groupJID string) error {
	jid, err := types.ParseJID(groupJID)
	if err != nil {
		return err
	}
	account := groupMembershipAccountKey(a.groupSelfIdentities(a.ctx))
	seq := groupMembershipState.begin()
	err = a.waClient.LeaveGroup(a.ctx, jid)
	if err != nil {
		return err
	}
	// A successful leave is definitive, and its newer sequence wins over any
	// in-flight roster lookup that started earlier.
	groupMembershipState.record(groupMembershipEntryKey(account, jid), false, seq)
	slog.Info(fmt.Sprintf("Left group %s", groupJID), "source", "groups")
	return nil
}

func (a *Api) AcceptGroupInviteLink(inviteCode string) (string, error) {
	info, err := a.waClient.GetGroupInfoFromLink(a.ctx, inviteCode)
	if err != nil {
		return "", fmt.Errorf("get group info from link: %w", err)
	}
	jid, err := a.waClient.JoinGroupWithLink(a.ctx, inviteCode)
	if err != nil {
		return "", fmt.Errorf("join group with link: %w", err)
	}
	slog.Info(fmt.Sprintf("Joined group %s (%s)", info.GroupName.Name, jid), "source", "groups")
	return jid.String(), nil
}

func (a *Api) GetGroupInviteLink(groupJID string) (string, error) {
	jid, err := types.ParseJID(groupJID)
	if err != nil {
		return "", err
	}
	link, err := a.waClient.GetGroupInviteLink(a.ctx, jid, false)
	if err != nil {
		return "", err
	}
	return link, nil
}

func (a *Api) SetGroupAnnounce(groupJID string, announce bool) error {
	jid, err := types.ParseJID(groupJID)
	if err != nil {
		return err
	}
	return a.waClient.SetGroupAnnounce(a.ctx, jid, announce)
}

func (a *Api) SetGroupLocked(groupJID string, locked bool) error {
	jid, err := types.ParseJID(groupJID)
	if err != nil {
		return err
	}
	return a.waClient.SetGroupLocked(a.ctx, jid, locked)
}

func (a *Api) CreateCommunity(name, description string) (string, error) {
	if a.waClient.Store.ID == nil {
		return "", fmt.Errorf("not logged in")
	}
	groupInfo, err := a.waClient.CreateGroup(a.ctx, whatsmeow.ReqCreateGroup{
		Name:        name,
		GroupParent: types.GroupParent{IsParent: true},
	})
	if err != nil {
		return "", err
	}
	if description != "" {
		jid, parseErr := types.ParseJID(groupInfo.JID.String())
		if parseErr == nil {
			if descErr := a.waClient.SetGroupTopic(a.ctx, jid, "", "", description); descErr != nil {
				slog.Warn(fmt.Sprintf("Failed to set community description: %v", descErr), "source", "communities")
			}
		}
	}
	slog.Info(fmt.Sprintf("Created community %s (%s)", name, groupInfo.JID), "source", "communities")
	return groupInfo.JID.String(), nil
}

func (a *Api) CreateCommunitySubGroup(parentJID, name string, participantJIDs []string) (string, error) {
	if a.waClient.Store.ID == nil {
		return "", fmt.Errorf("not logged in")
	}
	parent, err := types.ParseJID(parentJID)
	if err != nil {
		return "", fmt.Errorf("invalid parent JID: %w", err)
	}
	participants := make([]types.JID, len(participantJIDs))
	for i, jidStr := range participantJIDs {
		jid, err := types.ParseJID(jidStr)
		if err != nil {
			return "", fmt.Errorf("invalid participant JID %s: %w", jidStr, err)
		}
		participants[i] = jid.ToNonAD()
	}
	groupInfo, err := a.waClient.CreateGroup(a.ctx, whatsmeow.ReqCreateGroup{
		Name:              name,
		Participants:      participants,
		GroupLinkedParent: types.GroupLinkedParent{LinkedParentJID: parent},
	})
	if err != nil {
		return "", err
	}
	slog.Info(fmt.Sprintf("Created subgroup %s (%s) in %s", name, groupInfo.JID, parentJID), "source", "communities")
	return groupInfo.JID.String(), nil
}
