package enginetest

import (
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// TestOpenJournalSyncIsOptIn checks that OpenJournal keeps the per-commit
// sync of journal.Open until a test binary opts out with UnsyncedJournals,
// so suites that never call it run on journals exactly as production opens
// them.
func TestOpenJournalSyncIsOptIn(t *testing.T) {
	t.Cleanup(func() { unsynced.Store(false) })
	synchronous := func(db *journal.DB) int {
		t.Helper()
		var v int
		if err := db.Conn().QueryRow("PRAGMA synchronous").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	open := func() *journal.DB {
		t.Helper()
		db, err := OpenJournal(filepath.Join(t.TempDir(), "journal.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	if got := synchronous(open()); got != 2 {
		t.Fatalf("synchronous = %d before UnsyncedJournals, want 2 (FULL)", got)
	}
	UnsyncedJournals()
	if got := synchronous(open()); got != 0 {
		t.Fatalf("synchronous = %d after UnsyncedJournals, want 0 (OFF)", got)
	}
}
