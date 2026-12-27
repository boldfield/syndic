package journal_test

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func newConversationIn(t *testing.T, store *journal.Store, workspace *string) string {
	t.Helper()
	var id string
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateConversation(workspace)
		return err
	}); err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return id
}

func mustHide(t *testing.T, store *journal.Store, id string, hidden bool) journal.ConversationHiddenChange {
	t.Helper()
	c, err := store.ChangeConversationHidden(id, hidden, nil)
	if err != nil {
		t.Fatalf("change hidden: %v", err)
	}
	return c
}

func hiddenRows(t *testing.T, db *journal.DB) int {
	t.Helper()
	var n int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM conversation_hidden`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestConversationHiddenReadAndChange(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)

	if got, err := store.ConversationHidden(id); err != nil || got.Hidden || got.Seq != 0 {
		t.Fatalf("read with no row = %+v, %v; want not hidden, seq 0", got, err)
	}
	// Setting what is already so, for a conversation with no row, stores nothing.
	if c := mustHide(t, store, id, false); c.Written || c.Seq != 0 || hiddenRows(t, db) != 0 {
		t.Fatalf("show with no row = %+v, rows %d", c, hiddenRows(t, db))
	}
	hide := mustHide(t, store, id, true)
	if !hide.Written || hide.Seq == 0 {
		t.Fatalf("hide = %+v", hide)
	}
	if got, err := store.ConversationHidden(id); err != nil || !got.Hidden || got.Seq != hide.Seq {
		t.Fatalf("read after hide = %+v, %v", got, err)
	}
	if c := mustHide(t, store, id, true); c.Written || c.Seq != hide.Seq || hiddenRows(t, db) != 1 {
		t.Fatalf("hide again = %+v, rows %d", c, hiddenRows(t, db))
	}
	show := mustHide(t, store, id, false)
	if !show.Written || show.Seq <= hide.Seq {
		t.Fatalf("show = %+v; want a seq above %d", show, hide.Seq)
	}
	if got, err := store.ConversationHidden(id); err != nil || got.Hidden || got.Seq != show.Seq {
		t.Fatalf("read after show = %+v, %v", got, err)
	}
	if c := mustHide(t, store, id, false); c.Written || c.Seq != show.Seq || hiddenRows(t, db) != 2 {
		t.Fatalf("show again = %+v, rows %d", c, hiddenRows(t, db))
	}
}

func TestConversationHiddenDecline(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)

	var offered int64
	c, err := store.ChangeConversationHidden(id, true, func(seq int64) bool { offered = seq; return false })
	if err != nil || c.Written || !c.Declined || c.Seq != 0 || hiddenRows(t, db) != 0 {
		t.Fatalf("declined change = %+v, %v", c, err)
	}
	c, err = store.ChangeConversationHidden(id, true, func(seq int64) bool { return seq == offered })
	if err != nil || !c.Written || c.Seq != offered {
		t.Fatalf("accepted change = %+v, %v; want seq %d", c, err, offered)
	}
	// A change that stores nothing is still offered the current seq.
	var current int64
	c, err = store.ChangeConversationHidden(id, true, func(seq int64) bool { current = seq; return true })
	if err != nil || c.Written || c.Declined || c.Seq != offered || current != offered {
		t.Fatalf("no-op change = %+v, %v, offered %d", c, err, current)
	}
	c, err = store.ChangeConversationHidden(id, true, func(int64) bool { return false })
	if err != nil || c.Written || !c.Declined || c.Seq != offered || hiddenRows(t, db) != 1 {
		t.Fatalf("declined no-op change = %+v, %v", c, err)
	}
}

func TestConversationHiddenUnknownID(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)

	if _, err := store.ConversationHidden(id[:4]); !errors.Is(err, journal.ErrNoSuchContent) {
		t.Fatalf("prefix read err = %v; want ErrNoSuchContent", err)
	}
	if _, err := store.ChangeConversationHidden("nope", true, nil); !errors.Is(err, journal.ErrNoSuchContent) {
		t.Fatalf("unknown change err = %v; want ErrNoSuchContent", err)
	}
}

// Order is by seq, not set_at, and survives closing and opening the journal.
func TestConversationHiddenOrderIgnoresSetAtAndSurvivesReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "hidden.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)
	mustHide(t, store, id, true)
	mustHide(t, store, id, false)
	if _, err := db.Conn().Exec(`DROP TRIGGER conversation_hidden_update_prevented`); err != nil {
		t.Fatal(err)
	}
	// Equal set_at on every row, then the newest row with an earlier time.
	if _, err := db.Conn().Exec(`UPDATE conversation_hidden SET set_at = '2026-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	last := mustHide(t, store, id, true)
	if _, err := db.Conn().Exec(`UPDATE conversation_hidden SET set_at = '2020-01-01T00:00:00Z' WHERE seq = ?`, last.Seq); err != nil {
		t.Fatal(err)
	}
	check := func(s *journal.Store) {
		t.Helper()
		got, err := s.ConversationHidden(id)
		if err != nil || !got.Hidden || got.Seq != last.Seq {
			t.Fatalf("read = %+v, %v; want hidden at %d", got, err, last.Seq)
		}
	}
	check(store)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store = journal.NewStore(db)
	check(store)
	// seq is never reused after reopening.
	if next := mustHide(t, store, id, false); next.Seq <= last.Seq {
		t.Fatalf("seq after reopen = %d; want above %d", next.Seq, last.Seq)
	}
}

func TestConversationHiddenIdenticalChangesAtOnceStoreOneRow(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)

	const n = 8
	var wg sync.WaitGroup
	written := make(chan bool, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := store.ChangeConversationHidden(id, true, nil)
			if err != nil {
				t.Errorf("change: %v", err)
			}
			written <- c.Written
		}()
	}
	wg.Wait()
	close(written)
	count := 0
	for w := range written {
		if w {
			count++
		}
	}
	if count != 1 || hiddenRows(t, db) != 1 {
		t.Fatalf("%d changes wrote a row, %d rows; want 1 and 1", count, hiddenRows(t, db))
	}
}

func TestConversationHiddenTableIsAppendOnly(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)
	mustHide(t, store, id, true)
	if _, err := db.Conn().Exec(`UPDATE conversation_hidden SET hidden = 0`); err == nil {
		t.Error("update of conversation_hidden succeeded")
	}
	if _, err := db.Conn().Exec(`DELETE FROM conversation_hidden`); err == nil {
		t.Error("delete from conversation_hidden succeeded")
	}
	if hiddenRows(t, db) != 1 {
		t.Error("row count changed")
	}
}

func TestConversationHiddenReadInsideTransaction(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)
	mustHide(t, store, id, true)
	if err := store.Tx(func(tx *journal.Tx) error {
		got, err := tx.ConversationHidden(id)
		if err != nil || !got.Hidden {
			t.Errorf("tx read = %+v, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceHiddenCountsAndNoWorkspace(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	ws := "/work/a"
	a1 := newConversationIn(t, store, &ws)
	a2 := newConversationIn(t, store, &ws)
	a3 := newConversationIn(t, store, &ws)
	other := "/work/a/"
	b := newConversationIn(t, store, &other)
	none := newConversationIn(t, store, nil)
	mustHide(t, store, a1, true)

	c, err := store.ChangeWorkspaceHidden(&ws, true, nil)
	if err != nil || c.Changed != 2 || c.Declined {
		t.Fatalf("hide workspace = %+v, %v; want 2", c, err)
	}
	c, err = store.ChangeWorkspaceHidden(&ws, true, nil)
	if err != nil || c.Changed != 0 {
		t.Fatalf("hide workspace again = %+v, %v; want 0", c, err)
	}
	for _, id := range []string{a1, a2, a3} {
		if got, _ := store.ConversationHidden(id); !got.Hidden {
			t.Errorf("%s not hidden", id)
		}
	}
	for _, id := range []string{b, none} {
		if got, _ := store.ConversationHidden(id); got.Hidden || got.Seq != 0 {
			t.Errorf("%s changed: %+v", id, got)
		}
	}

	c, err = store.ChangeWorkspaceHidden(nil, true, nil)
	if err != nil || c.Changed != 1 {
		t.Fatalf("hide no workspace = %+v, %v; want 1", c, err)
	}
	if got, _ := store.ConversationHidden(none); !got.Hidden {
		t.Error("no-workspace conversation not hidden")
	}
	if got, _ := store.ConversationHidden(b); got.Hidden {
		t.Error("other workspace conversation hidden")
	}
	// A workspace no conversation has is a success with nothing changed.
	missing := "/nowhere"
	if c, err := store.ChangeWorkspaceHidden(&missing, false, nil); err != nil || c.Changed != 0 {
		t.Fatalf("missing workspace = %+v, %v", c, err)
	}
	// Showing counts only those hidden.
	if c, err := store.ChangeWorkspaceHidden(&ws, false, nil); err != nil || c.Changed != 3 {
		t.Fatalf("show workspace = %+v, %v; want 3", c, err)
	}
}

func TestWorkspaceHiddenDecline(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	ws := "/work/a"
	newConversationIn(t, store, &ws)
	newConversationIn(t, store, &ws)

	var offered int
	c, err := store.ChangeWorkspaceHidden(&ws, true, func(n int) bool { offered = n; return false })
	if err != nil || !c.Declined || offered != 2 || c.Changed != 2 || hiddenRows(t, db) != 0 {
		t.Fatalf("declined = %+v, %v, offered %d", c, err, offered)
	}
}

func TestWorkspaceHiddenFaultAfterFirstRowChangesNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	ws := "/work/a"
	ids := []string{newConversationIn(t, store, &ws), newConversationIn(t, store, &ws), newConversationIn(t, store, &ws)}
	if _, err := db.Conn().Exec(`CREATE TRIGGER fail_second_hidden BEFORE INSERT ON conversation_hidden
		WHEN (SELECT COUNT(*) FROM conversation_hidden) >= 1
		BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ChangeWorkspaceHidden(&ws, true, nil); err == nil {
		t.Fatal("change succeeded despite the fault")
	}
	if n := hiddenRows(t, db); n != 0 {
		t.Fatalf("%d rows kept; want none", n)
	}
	for _, id := range ids {
		if got, _ := store.ConversationHidden(id); got.Hidden || got.Seq != 0 {
			t.Errorf("%s changed: %+v", id, got)
		}
	}
}

// dumpExistingTables returns the schema text and every row of each named
// table, in a form that compares byte for byte.
func dumpExistingTables(t *testing.T, conn *sql.DB, tables []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range tables {
		var schema string
		if err := conn.QueryRow(`SELECT COALESCE(sql, '') FROM sqlite_master WHERE name = ?`, name).Scan(&schema); err != nil {
			t.Fatalf("schema of %s: %v", name, err)
		}
		cols := "*"
		if name == "tool_results" {
			// Migration 043 adds canary_public to this table in place: the
			// table is read as it was before, schema text and columns.
			schema = strings.Replace(schema, ", canary_public INTEGER CHECK (canary_public IS NULL OR canary_public = 1)", "", 1)
			cols = "id, tool_call_id, status, result_sha256, result_byte_len, error_code, journal_seq, recorded_at, entered, result_limit, limit_source"
		}
		if name == "mcp_provider_names" {
			// Migration 045 adds by_index to this table in place: the
			// table is read as it was before, schema text and columns.
			schema = strings.Replace(schema, " by_index INTEGER NOT NULL DEFAULT 0 CHECK (by_index IN (0, 1)),", "", 1)
			cols = "turn_id, participant, index_k, provider_name, server, tool, recorded_at"
		}
		if name == "author_tool_figures" {
			// Migration 046 adds allowance to this table in place: the
			// table is read as it was before, schema text and columns.
			schema = strings.Replace(schema, ", allowance TEXT CHECK (allowance IS NULL OR allowance IN ('exhausted', 'not-exhausted'))", "", 1)
			cols = "turn_id, round, calls, bound, call_limit, recorded_at"
		}
		rows, err := conn.Query(`SELECT ` + cols + ` FROM "` + name + `" ORDER BY 1, 2`)
		if err != nil {
			t.Fatalf("rows of %s: %v", name, err)
		}
		colNames, _ := rows.Columns()
		var b strings.Builder
		b.WriteString(schema)
		for rows.Next() {
			vals := make([]any, len(colNames))
			ptrs := make([]any, len(colNames))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "\n%#v", vals)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		out[name] = b.String()
	}
	return out
}

// A database at version 34 with rows in the existing tables is upgraded
// through journal.Open: the new table exists and is empty, and every existing
// table's schema and rows read back byte for byte as they were.
func TestConversationHiddenMigrationLeavesExistingTablesAsTheyWere(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 34)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c2', NULL)`,
		`INSERT INTO conversation_names (conversation_id, name, set_at) VALUES ('c1', 'first', '2026-01-01T00:00:00Z')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t1', 'r1', 'review', 'c1')`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	var tables []string
	rows, err := conn.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	_ = rows.Close()
	before := dumpExistingTables(t, conn, tables)
	turnsBefore := turnsWithoutRetryOf(t, conn)
	conversationsBefore := originalConversationRows(t, conn)
	attemptsBefore := tableWithoutCacheColumns(t, conn, "attempts")
	dispatchesBefore := tableWithoutCacheColumns(t, conn, "attempt_dispatches")
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer func() { _ = db.Close() }()
	c := db.Conn()
	var version int
	if err := c.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&version); err != nil || version < 35 {
		t.Fatalf("version = %d, %v; want at least 35", version, err)
	}
	var n int
	if err := c.QueryRow(`SELECT COUNT(*) FROM conversation_hidden`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("conversation_hidden rows = %d, %v; want 0", n, err)
	}
	after := dumpExistingTables(t, c, tables)
	for _, name := range tables {
		if name == "schema_version" {
			continue // gains the row for this migration
		}
		if name == "conversations" {
			// gains the creation columns from the later migration 038: compare the rest
			if a := originalConversationRows(t, c); conversationsBefore != a {
				t.Errorf("table conversations changed:\nbefore: %s\nafter:  %s", conversationsBefore, a)
			}
			continue
		}
		if name == "attempts" || name == "attempt_dispatches" {
			// gain the cache columns from the later migration 039: compare the rest
			before := map[string]string{"attempts": attemptsBefore, "attempt_dispatches": dispatchesBefore}[name]
			if a := tableWithoutCacheColumns(t, c, name); before != a {
				t.Errorf("table %s changed:\nbefore: %s\nafter:  %s", name, before, a)
			}
			continue
		}
		if name == "turns" {
			// gains retry_of from the later migration 036 and the selecting columns from 040: compare the rest
			if a := turnsWithoutRetryOf(t, c); turnsBefore != a {
				t.Errorf("table turns changed:\nbefore: %s\nafter:  %s", turnsBefore, a)
			}
			continue
		}
		if before[name] != after[name] {
			t.Errorf("table %s changed:\nbefore: %s\nafter:  %s", name, before[name], after[name])
		}
	}
}

// A workspace change and a conversation change for one of its conversations,
// the first held in its transaction while the second waits, leave the state
// the later transaction set, and no conversation half changed.
func TestWorkspaceHiddenAndConversationHiddenEitherOrder(t *testing.T) {
	t.Parallel()
	for _, workspaceFirst := range []bool{true, false} {
		db, cleanup := openTestDB(t)
		store := journal.NewStore(db)
		ws := "/work/a"
		ids := []string{newConversationIn(t, store, &ws), newConversationIn(t, store, &ws), newConversationIn(t, store, &ws)}

		held := make(chan struct{})
		release := make(chan struct{})
		firstDone := make(chan error, 1)
		secondDone := make(chan error, 1)
		workspaceChange := func() error {
			_, err := store.ChangeWorkspaceHidden(&ws, true, nil)
			return err
		}
		conversationChange := func() error {
			_, err := store.ChangeConversationHidden(ids[0], false, nil)
			return err
		}
		second := workspaceChange
		if workspaceFirst {
			second = conversationChange
		}
		if !workspaceFirst {
			// The conversation is hidden first so that showing it is a change.
			mustHide(t, store, ids[0], true)
		}
		go func() {
			firstDone <- store.Tx(func(tx *journal.Tx) error {
				var err error
				if workspaceFirst {
					_, err = tx.ChangeWorkspaceHidden(&ws, true, nil)
				} else {
					_, err = tx.ChangeConversationHidden(ids[0], false, nil)
				}
				close(held)
				<-release
				return err
			})
		}()
		<-held
		go func() { secondDone <- second() }()
		close(release)
		if err := <-firstDone; err != nil {
			t.Fatal(err)
		}
		if err := <-secondDone; err != nil {
			t.Fatal(err)
		}
		// Workspace first, then the conversation shown: it alone is shown.
		// Conversation first, then the workspace hidden: all are hidden.
		want := []bool{false, true, true}
		if !workspaceFirst {
			want = []bool{true, true, true}
		}
		for i, id := range ids {
			if got, err := store.ConversationHidden(id); err != nil || got.Hidden != want[i] {
				t.Errorf("workspaceFirst=%v: %s hidden = %+v, %v; want %v", workspaceFirst, id, got, err, want[i])
			}
		}
		cleanup()
	}
}
