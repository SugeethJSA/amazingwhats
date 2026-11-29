package api

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/lugvitc/amazingwhats/internal/misc"
	"github.com/lugvitc/amazingwhats/internal/query"
	messagestore "github.com/lugvitc/amazingwhats/internal/store"
	_ "github.com/mattn/go-sqlite3"
	wastore "github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
)

// TestSelectAllMessagesJIDsNarrowsToLIDDomain verifies the migration scan only
// returns rows that updateCanonicalJID could actually change (LID-domain JIDs,
// server "lid" / types.HiddenUserServer). Hosted-LID ("hosted.lid") resolves to
// HostedLIDDomain and must stay out of the scan.
func TestSelectAllMessagesJIDsNarrowsToLIDDomain(t *testing.T) {
	sqlText := query.SelectAllMessagesJIDs
	if !strings.Contains(sqlText, "WHERE chat_jid LIKE '%@lid'") ||
		!strings.Contains(sqlText, "sender_jid LIKE '%@lid'") {
		t.Fatalf("SelectAllMessagesJIDs is not narrowed to LID rows: %q", sqlText)
	}

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "migration-query.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(query.CreateMessagesTable); err != nil {
		t.Fatal(err)
	}

	insert := `INSERT INTO messages (message_id, chat_jid, sender_jid, timestamp, is_from_me) VALUES (?, ?, ?, 1, 0)`
	for _, row := range []struct{ id, chat, sender string }{
		{"plain", "111@s.whatsapp.net", "222@s.whatsapp.net"},
		{"lid-chat", "333@lid", "222@s.whatsapp.net"},
		{"lid-sender", "111@s.whatsapp.net", "444@lid"},
		{"lid-ad-form", "555.1:2@lid", "222@s.whatsapp.net"},
		{"hosted-lid", "777@hosted.lid", "222@s.whatsapp.net"},
	} {
		if _, err := db.Exec(insert, row.id, row.chat, row.sender); err != nil {
			t.Fatal(err)
		}
	}

	got := selectedMigrationIDs(t, db)
	want := []string{"lid-ad-form", "lid-chat", "lid-sender"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("migration scan selected %v, want only LID candidates %v", got, want)
	}
}

func selectedMigrationIDs(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(query.SelectAllMessagesJIDs)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id, chat, sender string
		if err := rows.Scan(&id, &chat, &sender); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(ids)
	return ids
}

// TestPurgeEmptyContactStubsPreservesRedactedPhones covers the purge decision:
// the DELETE may remove genuinely empty rows but must never delete a row that
// carries a redacted phone (those are the rows HyperMeow re-inserts on every
// group fetch, so deleting them was pure churn and data loss).
func TestPurgeEmptyContactStubsPreservesRedactedPhones(t *testing.T) {
	if !strings.Contains(purgeEmptyContactStubsSQL, "redacted_phone IS NULL OR redacted_phone = ''") {
		t.Fatalf("purge SQL lacks the redacted_phone guard: %q", purgeEmptyContactStubsSQL)
	}

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "contacts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	_, err = db.Exec(`CREATE TABLE whatsmeow_contacts (
		our_jid TEXT, their_jid TEXT, first_name TEXT, full_name TEXT,
		push_name TEXT, business_name TEXT, redacted_phone TEXT, username TEXT,
		PRIMARY KEY (our_jid, their_jid))`)
	if err != nil {
		t.Fatal(err)
	}

	insert := `INSERT INTO whatsmeow_contacts
		(our_jid, their_jid, first_name, full_name, push_name, business_name, redacted_phone, username)
		VALUES (?, ?, ?, ?, ?, ?, ?, '')`
	type contactRow struct {
		jid                                        string
		first, full, push, business, redactedPhone any
	}
	for _, row := range []contactRow{
		{"empty-null", nil, nil, nil, nil, nil},
		{"empty-string", "", "", "", "", ""},
		{"redacted-stub", nil, nil, nil, nil, "+12025550123"},
		{"redacted-null-names", nil, nil, nil, nil, "+12025550999"},
		{"named", nil, nil, "Alice", nil, nil},
	} {
		if _, err := db.Exec(insert, "me@s.whatsapp.net", row.jid,
			row.first, row.full, row.push, row.business, row.redactedPhone); err != nil {
			t.Fatal(err)
		}
	}

	res, err := db.Exec(purgeEmptyContactStubsSQL)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 2 {
		t.Fatalf("purge removed %d rows (err=%v), want exactly the 2 truly empty stubs", n, err)
	}

	got := remainingContactJIDs(t, db)
	want := "named,redacted-null-names,redacted-stub"
	if strings.Join(got, ",") != want {
		t.Fatalf("remaining contacts = %v, want [%s]", got, want)
	}
}

func remainingContactJIDs(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT their_jid FROM whatsmeow_contacts`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var jids []string
	for rows.Next() {
		var jid string
		if err := rows.Scan(&jid); err != nil {
			t.Fatal(err)
		}
		jids = append(jids, jid)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(jids)
	return jids
}

// startupChurnLIDStore is a self-contained LIDStore seam for the migration
// test; it needs no network or WhatsApp session.
type startupChurnLIDStore struct {
	pnByLID map[types.JID]types.JID
	calls   int
}

func (s *startupChurnLIDStore) PutManyLIDMappings(_ context.Context, mappings []wastore.LIDMapping) error {
	for _, m := range mappings {
		s.pnByLID[m.LID.ToNonAD()] = m.PN.ToNonAD()
	}
	return nil
}

func (s *startupChurnLIDStore) PutLIDMapping(_ context.Context, lid, jid types.JID) error {
	s.pnByLID[lid.ToNonAD()] = jid.ToNonAD()
	return nil
}

func (s *startupChurnLIDStore) GetPNForLID(_ context.Context, lid types.JID) (types.JID, error) {
	s.calls++
	if pn, ok := s.pnByLID[lid.ToNonAD()]; ok {
		return pn, nil
	}
	return types.EmptyJID, fmt.Errorf("no PN for LID %s", lid)
}

func (s *startupChurnLIDStore) GetLIDForPN(_ context.Context, pn types.JID) (types.JID, error) {
	for lid, mapped := range s.pnByLID {
		if mapped == pn.ToNonAD() {
			return lid, nil
		}
	}
	return types.EmptyJID, fmt.Errorf("no LID for PN %s", pn)
}

func (s *startupChurnLIDStore) GetManyLIDsForPNs(ctx context.Context, pns []types.JID) (map[types.JID]types.JID, error) {
	out := make(map[types.JID]types.JID)
	for _, pn := range pns {
		if lid, err := s.GetLIDForPN(ctx, pn); err == nil {
			out[pn.ToNonAD()] = lid
		}
	}
	return out, nil
}

// TestMigrateLIDToPNRunsWhenLIDRowsExist proves narrowing did not skip the
// migration: with LID rows present the store is consulted and rows are rewritten,
// while non-LID and hosted-LID rows are left alone. A second run (no candidates
// left) stays a quiet no-op, confirming idempotency.
func TestMigrateLIDToPNRunsWhenLIDRowsExist(t *testing.T) {
	oldConfigDir := misc.ConfigDir
	misc.ConfigDir = t.TempDir()
	t.Cleanup(func() { misc.ConfigDir = oldConfigDir })

	ms, err := messagestore.NewMessageStore()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ms.Close() }()

	db, err := sql.Open("sqlite3", misc.GetSQLiteAddress("messages.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	insert := `INSERT INTO messages (message_id, chat_jid, sender_jid, timestamp, is_from_me) VALUES (?, ?, ?, 1, 0)`
	for _, row := range []struct{ id, chat, sender string }{
		{"lid-chat", "111@lid", "999@s.whatsapp.net"},
		{"lid-sender", "888@s.whatsapp.net", "222@lid"},
		{"plain", "777@s.whatsapp.net", "666@s.whatsapp.net"},
		{"hosted-lid", "555@hosted.lid", "444@s.whatsapp.net"},
	} {
		if _, err := db.Exec(insert, row.id, row.chat, row.sender); err != nil {
			t.Fatal(err)
		}
	}

	lidStore := &startupChurnLIDStore{pnByLID: map[types.JID]types.JID{
		{User: "111", Server: types.HiddenUserServer}: {User: "12345", Server: types.DefaultUserServer},
		{User: "222", Server: types.HiddenUserServer}: {User: "67890", Server: types.DefaultUserServer},
	}}
	ctx := context.Background()
	changed, err := ms.MigrateLIDToPN(ctx, lidStore)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 2 {
		t.Fatalf("migration changed %d message rows, want 2", changed)
	}
	if lidStore.calls == 0 {
		t.Fatal("migration never consulted the LID store; LID rows were skipped")
	}

	got := readMessageJIDs(t, db)
	assertJIDPair(t, got, "lid-chat", "12345@s.whatsapp.net", "999@s.whatsapp.net")
	assertJIDPair(t, got, "lid-sender", "888@s.whatsapp.net", "67890@s.whatsapp.net")
	assertJIDPair(t, got, "plain", "777@s.whatsapp.net", "666@s.whatsapp.net")
	assertJIDPair(t, got, "hosted-lid", "555@hosted.lid", "444@s.whatsapp.net")

	// No LID rows remain: the second pass must not do any further LID lookups
	// and must not change anything (idempotent, quiet steady-state path).
	before := lidStore.calls
	changed, err = ms.MigrateLIDToPN(ctx, lidStore)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 0 {
		t.Fatalf("second migration changed %d rows, want 0", changed)
	}
	if lidStore.calls != before {
		t.Fatalf("second migration made %d LID lookups, want 0 extra", lidStore.calls-before)
	}
	got = readMessageJIDs(t, db)
	assertJIDPair(t, got, "lid-chat", "12345@s.whatsapp.net", "999@s.whatsapp.net")
	assertJIDPair(t, got, "plain", "777@s.whatsapp.net", "666@s.whatsapp.net")
}

type jidPair struct{ chat, sender string }

func readMessageJIDs(t *testing.T, db *sql.DB) map[string]jidPair {
	t.Helper()
	rows, err := db.Query(`SELECT message_id, chat_jid, sender_jid FROM messages`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]jidPair)
	for rows.Next() {
		var id string
		var pair jidPair
		if err := rows.Scan(&id, &pair.chat, &pair.sender); err != nil {
			t.Fatal(err)
		}
		out[id] = pair
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertJIDPair(t *testing.T, got map[string]jidPair, id, chat, sender string) {
	t.Helper()
	want := jidPair{chat: chat, sender: sender}
	if pair, ok := got[id]; !ok || pair != want {
		t.Errorf("message %s = %+v (present=%v), want %+v", id, pair, ok, want)
	}
}
