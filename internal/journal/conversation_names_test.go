package journal_test

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func strPtr(s string) *string { return &s }

func newNamedConversation(t *testing.T, store *journal.Store) string {
	t.Helper()
	var id string
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateConversation(nil)
		return err
	}); err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return id
}

func mustChange(t *testing.T, store *journal.Store, id string, name *string) journal.ConversationNameChange {
	t.Helper()
	c, err := store.ChangeConversationName(id, name, nil)
	if err != nil {
		t.Fatalf("change name: %v", err)
	}
	return c
}

func TestConversationNameSetReplaceRemove(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newNamedConversation(t, store)

	got, err := store.ConversationName(id)
	if err != nil || got.Name != nil || got.Seq != 0 {
		t.Fatalf("unnamed read = %+v, %v; want none, seq 0", got, err)
	}

	var seqs []int64
	for _, name := range []*string{strPtr("first"), strPtr("second"), nil} {
		c := mustChange(t, store, id, name)
		if !c.Written {
			t.Fatalf("change to %v wrote nothing", name)
		}
		seqs = append(seqs, c.Seq)
		got, err := store.ConversationName(id)
		if err != nil || got.Seq != c.Seq || (got.Name == nil) != (name == nil) || (name != nil && *got.Name != *name) {
			t.Fatalf("read after %v = %+v, %v", name, got, err)
		}
	}
	if seqs[0] >= seqs[1] || seqs[1] >= seqs[2] {
		t.Fatalf("seq did not rise: %v", seqs)
	}

	var rows int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM conversation_names WHERE conversation_id = ?`, id).Scan(&rows); err != nil || rows != 3 {
		t.Fatalf("rows = %d, %v; want 3", rows, err)
	}
	if _, err := db.Conn().Exec(`UPDATE conversation_names SET name = 'x'`); err == nil {
		t.Fatal("update of a name row succeeded")
	}
	if _, err := db.Conn().Exec(`DELETE FROM conversation_names`); err == nil {
		t.Fatal("delete of a name row succeeded")
	}
}

func TestConversationNameUnchangedWritesNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newNamedConversation(t, store)

	if c := mustChange(t, store, id, nil); c.Written || c.Seq != 0 {
		t.Fatalf("removing the name of an unnamed conversation = %+v", c)
	}
	first := mustChange(t, store, id, strPtr("same"))
	again := mustChange(t, store, id, strPtr("same"))
	if again.Written || again.Seq != first.Seq {
		t.Fatalf("same name again = %+v; want no write at seq %d", again, first.Seq)
	}
	var rows int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM conversation_names`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows = %d, %v; want 1", rows, err)
	}
}

func TestConversationNameIdenticalChangesAtOnceAddOneRow(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newNamedConversation(t, store)

	const n = 8
	var wg sync.WaitGroup
	written := make(chan bool, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := store.ChangeConversationName(id, strPtr("race"), nil)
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
	if count != 1 {
		t.Fatalf("%d changes wrote a row; want 1", count)
	}
}

func TestConversationNameDecline(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newNamedConversation(t, store)

	var offered int64
	c, err := store.ChangeConversationName(id, strPtr("a"), func(seq int64) bool { offered = seq; return false })
	if err != nil || c.Written || !c.Declined || c.Seq != 0 {
		t.Fatalf("declined change = %+v, %v", c, err)
	}
	var rows int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM conversation_names`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows = %d, %v; want 0", rows, err)
	}
	c, err = store.ChangeConversationName(id, strPtr("a"), func(seq int64) bool { return seq == offered })
	if err != nil || !c.Written || c.Seq != offered {
		t.Fatalf("accepted change = %+v, %v; want seq %d", c, err, offered)
	}
	// A change that is no change does not ask.
	c, err = store.ChangeConversationName(id, strPtr("a"), func(int64) bool { t.Fatal("asked"); return false })
	if err != nil || c.Written || c.Seq != offered {
		t.Fatalf("no-op change = %+v, %v", c, err)
	}
}

func TestConversationNameUnknownID(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newNamedConversation(t, store)

	if _, err := store.ConversationName(id[:4]); !errors.Is(err, journal.ErrNoSuchContent) {
		t.Fatalf("prefix read err = %v; want ErrNoSuchContent", err)
	}
	if _, err := store.ChangeConversationName("nope", strPtr("x"), nil); !errors.Is(err, journal.ErrNoSuchContent) {
		t.Fatalf("unknown change err = %v; want ErrNoSuchContent", err)
	}
}

// Order is by seq, not set_at, and survives closing and opening the journal.
func TestConversationNameOrderIgnoresSetAtAndSurvivesReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "names.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := journal.NewStore(db)
	id := newNamedConversation(t, store)
	mustChange(t, store, id, strPtr("older"))
	mustChange(t, store, id, strPtr("newer"))
	// Equal set_at on every row, then the last one written with an earlier time.
	if _, err := db.Conn().Exec(`DROP TRIGGER conversation_names_update_prevented`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Conn().Exec(`UPDATE conversation_names SET set_at = '2026-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	last := mustChange(t, store, id, strPtr("last"))
	if _, err := db.Conn().Exec(`UPDATE conversation_names SET set_at = '2020-01-01T00:00:00Z' WHERE seq = ?`, last.Seq); err != nil {
		t.Fatal(err)
	}
	check := func(s *journal.Store) {
		t.Helper()
		got, err := s.ConversationName(id)
		if err != nil || got.Name == nil || *got.Name != "last" || got.Seq != last.Seq {
			t.Fatalf("read = %+v, %v; want last at %d", got, err, last.Seq)
		}
		row, err := s.GetConversation(id)
		if err != nil || row.Name == nil || *row.Name != "last" {
			t.Fatalf("GetConversation name = %v, %v", row, err)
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
	if next := mustChange(t, store, id, nil); next.Seq <= last.Seq {
		t.Fatalf("seq after reopen = %d; want above %d", next.Seq, last.Seq)
	}
}

func TestConversationRowCarriesName(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	named := newNamedConversation(t, store)
	other := newNamedConversation(t, store)
	mustChange(t, store, named, strPtr("listed"))

	page, err := store.ListConversationsPage(nil, "", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range page.Rows {
		switch {
		case r.ID == named && (r.Name == nil || *r.Name != "listed"):
			t.Fatalf("named row name = %v", r.Name)
		case r.ID == other && r.Name != nil:
			t.Fatalf("unnamed row name = %v", *r.Name)
		}
	}
}
