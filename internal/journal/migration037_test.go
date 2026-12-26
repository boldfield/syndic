package journal_test

import "testing"

func TestMigration037FreshJournalHasEmptyClosedSubmissions(t *testing.T) {
	t.Parallel()
	db, cleanup := openFreshJournal(t)
	defer cleanup()
	var v int
	if err := db.Conn().QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v); err != nil || v != 45 {
		t.Fatalf("version = %d, %v; want 45", v, err)
	}
	if n := closedSubmissionsRows(t, db); n != 0 {
		t.Fatalf("closed_submissions rows = %d; want 0", n)
	}
}
