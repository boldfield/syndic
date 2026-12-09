package journal_test

import (
	"errors"
	"os"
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
	c, err = store.ChangeConversationHidden(id, true, func(int64) bool { t.Fatal("asked"); return false })
	if err != nil || c.Written || c.Seq != offered {
		t.Fatalf("no-op change = %+v, %v", c, err)
	}
}

func TestConversationHiddenUnknownID(t *testing.T) {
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

// The migration adds the table, its index and its guards, and every statement
// in it concerns that table alone: nothing existing is altered, dropped or
// written.
func TestConversationHiddenMigrationTouchesNoExistingTable(t *testing.T) {
	b, err := os.ReadFile("migrations/035_conversation_hidden.sql")
	if err != nil {
		t.Fatal(err)
	}
	var body []string
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "--") {
			body = append(body, line)
		}
	}
	text := strings.Join(body, "\n")
	if !strings.HasPrefix(strings.TrimSpace(text), "CREATE ") {
		t.Errorf("migration does not begin with a CREATE")
	}
	for _, stmt := range strings.Split(text, "CREATE ")[1:] {
		if stmt == "" {
			continue
		}
		for _, bad := range []string{"ALTER ", "DROP ", "INSERT "} {
			if strings.Contains(stmt, bad) {
				t.Errorf("statement contains %q: %.60q", bad, stmt)
			}
		}
		if !strings.Contains(stmt, "conversation_hidden") {
			t.Errorf("statement does not concern conversation_hidden: %.60q", stmt)
		}
	}
}
