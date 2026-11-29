package wa

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"

	"github.com/lugvitc/amazingwhats/internal/misc"
	"github.com/lugvitc/amazingwhats/internal/query"

	"github.com/polymorfa/hypermeow"
)

type AppDatabase struct {
	db  *sql.DB
	mu  sync.Mutex
	ctx context.Context
}

func NewAppDatabase(ctx context.Context) (*AppDatabase, error) {
	db, err := sql.Open("sqlite3", misc.GetSQLiteAddress("app.db"))
	if err != nil {
		return nil, err
	}
	return &AppDatabase{
		db:  db,
		ctx: ctx,
	}, nil
}

func (cw *AppDatabase) Initialise(client *whatsmeow.Client) error {
	// Rename the legacy table before any statement references the new name.
	// Running CreateGroupsTable first would create a new empty table and
	// orphan the existing rows, so this must stay ahead of it.
	if err := cw.migrateGroupsTableName(); err != nil {
		return err
	}

	_, err := cw.db.Exec(query.CreateGroupsTable)
	if err != nil {
		return fmt.Errorf("failed to create amazingwhats_groups table: %w", err)
	}

	// Best-effort migrations for existing installs.
	for _, stmt := range []string{
		query.AlterGroupsAddParentJID,
		query.AlterGroupsAddParentName,
		query.AlterGroupsAddIsParent,
		query.AlterGroupsAddIsDefaultSub,
	} {
		if _, err := cw.db.Exec(stmt); err != nil {
			// "duplicate column name" is expected after the first run.
			if !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
				log.Println("groups schema migrate:", err)
			}
		}
	}

	err = cw.FetchAndStoreGroups(client)
	if err != nil {
		return fmt.Errorf("failed to fetch and store groups: %w", err)
	}
	return nil
}

// tableExists reports whether a table of the given name is present in the
// main SQLite schema.
func (cw *AppDatabase) tableExists(name string) (bool, error) {
	var count int
	err := cw.db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`,
		name,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// migrateGroupsTableName renames the legacy groups table to its new name
// without losing any rows. It is deliberately idempotent:
//   - new table already present (including when both exist): no-op, so no
//     data is deleted and a partially migrated DB is left as-is;
//   - neither table present: no-op, CreateGroupsTable will create the new one;
//   - only the legacy table present: rename it in place, preserving rows,
//     columns and any associated indexes/triggers (SQLite rewrites their
//     references on ALTER TABLE ... RENAME TO).
func (cw *AppDatabase) migrateGroupsTableName() error {
	const (
		newName    = "amazingwhats_groups"
		legacyName = "whats4linux_groups"
	)

	newExists, err := cw.tableExists(newName)
	if err != nil {
		return fmt.Errorf("check %s table: %w", newName, err)
	}
	if newExists {
		return nil
	}

	legacyExists, err := cw.tableExists(legacyName)
	if err != nil {
		return fmt.Errorf("check %s table: %w", legacyName, err)
	}
	if !legacyExists {
		return nil
	}

	if _, err := cw.db.Exec(`ALTER TABLE ` + legacyName + ` RENAME TO ` + newName); err != nil {
		return fmt.Errorf("rename %s to %s: %w", legacyName, newName, err)
	}
	return nil
}

func (cw *AppDatabase) FetchAndStoreGroups(client *whatsmeow.Client) error {
	cw.mu.Lock()
	defer cw.mu.Unlock()

	groups, err := client.GetJoinedGroups(cw.ctx)
	if err != nil {
		return fmt.Errorf("failed to fetch joined groups: %w", err)
	}

	// parentJID -> display name
	parentNames := make(map[string]string)
	for _, group := range groups {
		if group.IsParent {
			parentNames[group.JID.String()] = group.Name
		}
	}

	// Resolve parent names for linked subgroups whose parent wasn't in the list.
	for _, group := range groups {
		if group.LinkedParentJID.IsEmpty() {
			continue
		}
		key := group.LinkedParentJID.String()
		if _, ok := parentNames[key]; ok {
			continue
		}
		info, err := client.GetGroupInfo(cw.ctx, group.LinkedParentJID)
		if err != nil {
			log.Println("FetchAndStoreGroups: parent info failed:", key, err)
			// Fall back later to a placeholder; still record the link.
			parentNames[key] = ""
			continue
		}
		// Keep an empty server name empty: groupNameForUpsert may then prefer
		// a locally repaired name instead of overwriting it with a fabricated
		// "Community" placeholder. The placeholder is applied only as the
		// final fallback when no real name exists anywhere.
		parentNames[key] = info.Name

		// Ensure the parent itself is stored so communities list can find it.
		// Parent groups often have no participants in the list response.
	}

	// Convert the wire response into storage rows. Every field except the
	// name is copied verbatim; name resolution against locally cached names
	// happens in storeGroups so a re-fetch never blanks a known name.
	rows := make([]Group, 0, len(groups))
	for _, group := range groups {
		parentJID := ""
		parentName := ""
		if !group.LinkedParentJID.IsEmpty() {
			parentJID = group.LinkedParentJID.String()
			parentName = parentNames[parentJID]
		}
		rows = append(rows, Group{
			JID:              group.JID.String(),
			Name:             group.Name,
			Topic:            group.Topic,
			OwnerJID:         group.OwnerJID.String(),
			ParticipantCount: len(group.Participants),
			ParentJID:        parentJID,
			ParentName:       parentName,
			IsParent:         group.IsParent,
			IsDefaultSub:     group.IsDefaultSubGroup,
		})
	}

	if err := cw.storeGroups(rows, parentNames); err != nil {
		return fmt.Errorf("failed to store groups: %w", err)
	}
	return nil
}

// groupNameForUpsert resolves the name to persist for a group row. A non-empty
// server name is authoritative and always wins, so a real rename is never
// pinned to a stale local value. When the server returns an empty name we
// reuse a previously stored non-empty name, if any, so a re-fetch never blanks
// a name we already know. If both are empty the row stays empty and the
// background repair path may fill it in later.
func groupNameForUpsert(serverName, localName string) string {
	if serverName != "" {
		return serverName
	}
	return localName
}

// captureGroupNames returns the non-empty display names currently stored,
// keyed by JID. Empty/NULL names are deliberately omitted: presence in the
// map means "we already know a real name for this group".
func captureGroupNames(tx *sql.Tx) (map[string]string, error) {
	rows, err := tx.Query(
		`SELECT jid, name FROM amazingwhats_groups WHERE name IS NOT NULL AND name != ''`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	names := make(map[string]string)
	for rows.Next() {
		var jid, name string
		if err := rows.Scan(&jid, &name); err != nil {
			return nil, err
		}
		names[jid] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return names, nil
}

// storeGroups atomically replaces all group rows with the supplied rows.
//
// It snapshots the non-empty names already in the table inside the same
// transaction as the delete, then uses them as a fallback whenever a server
// row arrives with an empty name. Without this, each connect's
// GetJoinedGroups re-fetch would wipe names healed by repairGroupNames and
// force those network lookups to run all over again.
//
// All fields other than the name come straight from the supplied rows, so
// participants, topic, parent links and flags are never cross-contaminated.
// The caller must hold cw.mu (FetchAndStoreGroups does).
func (cw *AppDatabase) storeGroups(rows []Group, parentNames map[string]string) error {
	tx, err := cw.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	localNames, err := captureGroupNames(tx)
	if err != nil {
		return fmt.Errorf("failed to capture cached group names: %w", err)
	}

	// Clear stale rows so left groups / unlinked parents disappear.
	if _, err := tx.Exec(`DELETE FROM amazingwhats_groups`); err != nil {
		return fmt.Errorf("failed to clear groups: %w", err)
	}

	stmt, err := tx.Prepare(query.InsertOrReplaceGroup)
	if err != nil {
		return fmt.Errorf("failed to prepare statement: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	storedParents := make(map[string]bool)

	for _, row := range rows {
		if row.IsParent {
			storedParents[row.JID] = true
		}
		isParent, isDefaultSub := 0, 0
		if row.IsParent {
			isParent = 1
		}
		if row.IsDefaultSub {
			isDefaultSub = 1
		}

		_, err := stmt.Exec(
			row.JID,
			groupNameForUpsert(row.Name, localNames[row.JID]),
			row.Topic,
			row.OwnerJID,
			row.ParticipantCount,
			row.ParentJID,
			row.ParentName,
			isParent,
			isDefaultSub,
		)
		if err != nil {
			return fmt.Errorf("failed to insert group %s: %w", row.JID, err)
		}
	}

	// Store parent community rows that only appeared as LinkedParentJID.
	for parentJID, parentName := range parentNames {
		if storedParents[parentJID] {
			continue
		}
		serverName := parentName
		// "Community" is a placeholder, not evidence of a real server name.
		// Never let it overwrite a locally repaired name; still use it as the
		// final fallback below when nothing real is known.
		if serverName == "Community" && localNames[parentJID] != "" {
			serverName = ""
		}
		name := groupNameForUpsert(serverName, localNames[parentJID])
		if name == "" {
			name = "Community" // pre-existing placeholder for unknown parents
		}
		_, err := stmt.Exec(
			parentJID,
			name,
			"",
			"",
			0,
			"",
			"",
			1, // is_parent
			0,
		)
		if err != nil {
			return fmt.Errorf("failed to insert parent community %s: %w", parentJID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

type Group struct {
	JID              string
	Name             string
	Topic            string
	OwnerJID         string
	ParticipantCount int
	ParentJID        string
	ParentName       string
	IsParent         bool
	IsDefaultSub     bool
}

func scanGroup(scanner interface{ Scan(dest ...any) error }) (*Group, error) {
	var g Group
	var isParent, isDefaultSub int
	err := scanner.Scan(
		&g.JID, &g.Name, &g.Topic, &g.OwnerJID, &g.ParticipantCount,
		&g.ParentJID, &g.ParentName, &isParent, &isDefaultSub,
	)
	if err != nil {
		return nil, err
	}
	g.IsParent = isParent != 0
	g.IsDefaultSub = isDefaultSub != 0
	return &g, nil
}

func (cw *AppDatabase) FetchGroups() ([]Group, error) {
	rows, err := cw.db.Query(query.SelectAllGroups)
	if err != nil {
		return nil, fmt.Errorf("failed to query groups: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var groups []Group
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan group row: %w", err)
		}
		groups = append(groups, *g)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("row iteration error: %w", err)
	}

	return groups, nil
}

// StoreGroup upserts a single group row. Used to repair rows that were
// stored with an empty name during early history sync.
func (cw *AppDatabase) StoreGroup(g Group) error {
	cw.mu.Lock()
	defer cw.mu.Unlock()

	isParent, isDefaultSub := 0, 0
	if g.IsParent {
		isParent = 1
	}
	if g.IsDefaultSub {
		isDefaultSub = 1
	}
	_, err := cw.db.Exec(query.InsertOrReplaceGroup,
		g.JID, g.Name, g.Topic, g.OwnerJID, g.ParticipantCount,
		g.ParentJID, g.ParentName, isParent, isDefaultSub)
	if err != nil {
		return fmt.Errorf("failed to upsert group %s: %w", g.JID, err)
	}
	return nil
}

func (cw *AppDatabase) FetchGroup(jid string) (*Group, error) {
	row := cw.db.QueryRow(query.SelectGroupByJID, jid)
	g, err := scanGroup(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("group with JID %s not found", jid)
		}
		return nil, fmt.Errorf("failed to scan group row: %w", err)
	}
	return g, nil
}

// FetchCommunities returns stored parent communities (is_parent=1).
func (cw *AppDatabase) FetchCommunities() ([]Group, error) {
	rows, err := cw.db.Query(query.SelectCommunities)
	if err != nil {
		return nil, fmt.Errorf("failed to query communities: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var groups []Group
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan community row: %w", err)
		}
		groups = append(groups, *g)
	}
	return groups, rows.Err()
}

// CountLinkedGroups returns how many stored groups link to parentJID.
func (cw *AppDatabase) CountLinkedGroups(parentJID string) (int, error) {
	var n int
	err := cw.db.QueryRow(query.CountGroupsByParent, parentJID).Scan(&n)
	return n, err
}

// ParentCommunityName looks up a stored parent display name.
func (cw *AppDatabase) ParentCommunityName(parentJID string) string {
	if parentJID == "" {
		return ""
	}
	g, err := cw.FetchGroup(parentJID)
	if err == nil && g.Name != "" {
		return g.Name
	}
	// Fall back to any child row that cached parent_name.
	var name string
	_ = cw.db.QueryRow(
		`SELECT parent_name FROM amazingwhats_groups WHERE parent_jid = ? AND parent_name != '' LIMIT 1`,
		parentJID,
	).Scan(&name)
	return name
}

func (cw *AppDatabase) Close() error {
	return cw.db.Close()
}
