package journal_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// AfterCommit runs its functions, in order, once the transaction has
// committed, and not at all when fn fails or the commit itself fails.
func TestTxAfterCommit(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	var ran []int
	if err := store.Tx(func(tx *journal.Tx) error {
		tx.AfterCommit(func() { ran = append(ran, 1) })
		tx.AfterCommit(func() { ran = append(ran, 2) })
		if len(ran) != 0 {
			t.Fatal("a queued function ran before the commit")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 2 || ran[0] != 1 || ran[1] != 2 {
		t.Fatalf("after a commit ran %v, want [1 2]", ran)
	}

	ran = nil
	failed := errors.New("fn failed")
	if err := store.Tx(func(tx *journal.Tx) error {
		tx.AfterCommit(func() { ran = append(ran, 3) })
		return failed
	}); !errors.Is(err, failed) {
		t.Fatalf("err %v, want %v", err, failed)
	}
	if len(ran) != 0 {
		t.Fatalf("after a rollback ran %v", ran)
	}

	// A deferred foreign key is checked, and violated, only at the commit.
	for _, q := range []string{
		`CREATE TABLE after_commit_parent (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE after_commit_child (ref INTEGER REFERENCES after_commit_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TRIGGER after_commit_fail AFTER INSERT ON runs BEGIN INSERT INTO after_commit_child (ref) VALUES (-1); END`,
	} {
		if _, err := db.Conn().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	err := store.Tx(func(tx *journal.Tx) error {
		if _, _, err := tx.CreateRun([]byte(`{}`)); err != nil {
			return err
		}
		tx.AfterCommit(func() { ran = append(ran, 4) })
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "commit transaction") {
		t.Fatalf("err %v, want the commit to fail", err)
	}
	if len(ran) != 0 {
		t.Fatalf("after a failed commit ran %v", ran)
	}
}
