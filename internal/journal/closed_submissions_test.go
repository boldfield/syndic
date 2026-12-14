package journal_test

import (
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
)

func closedSubmissionsRows(t *testing.T, db *journal.DB) int {
	t.Helper()
	var n int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM closed_submissions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func closeSubmission(t *testing.T, store *journal.Store, id string, at time.Time) journal.CloseResult {
	t.Helper()
	var res journal.CloseResult
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		res, err = tx.CloseSubmission(id, at)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return res
}

func lookupSubmission(t *testing.T, store *journal.Store, id string) journal.SubmissionLookup {
	t.Helper()
	var res journal.SubmissionLookup
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		res, err = tx.LookupSubmission(id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return res
}

// TestSecondCloseReturnsFirstClosedAtAndTableHoldsOneRow: acceptance of 3.
func TestSecondCloseReturnsFirstClosedAtAndTableHoldsOneRow(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	first := time.Date(2026, 12, 14, 1, 2, 3, 456, time.UTC)
	later := first.Add(time.Hour)

	if r := closeSubmission(t, store, "sub-1", first); r.Outcome != journal.CloseClosedNow || !r.ClosedAt.Equal(first) {
		t.Fatalf("first close = %+v; want closed now at %v", r, first)
	}
	if r := closeSubmission(t, store, "sub-1", later); r.Outcome != journal.CloseAlreadyClosed || !r.ClosedAt.Equal(first) {
		t.Fatalf("second close = %+v; want already closed at %v", r, first)
	}
	if n := closedSubmissionsRows(t, db); n != 1 {
		t.Fatalf("closed_submissions rows = %d; want 1", n)
	}
	if l := lookupSubmission(t, store, "sub-1"); l.Status != journal.SubmissionClosed || !l.ClosedAt.Equal(first) {
		t.Fatalf("lookup = %+v; want closed at %v", l, first)
	}
}

// TestCloseOfSubmissionWithTurnWritesNothing: acceptance of 4.
func TestCloseOfSubmissionWithTurnWritesNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	conn := db.Conn()
	mustExec(t, conn, `INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'h')`)
	insertTurnFor(t, conn, "t1", "r1", "solo")
	mustExec(t, conn, `UPDATE turns SET submission_id = 'sub-2' WHERE id = 't1'`)

	r := closeSubmission(t, store, "sub-2", time.Now())
	if r.Outcome != journal.CloseAdmitted || r.TurnID != "t1" || r.ConversationID != "conv-t1" {
		t.Fatalf("close = %+v; want admitted with t1 and conv-t1", r)
	}
	if n := closedSubmissionsRows(t, db); n != 0 {
		t.Fatalf("closed_submissions rows = %d; want 0", n)
	}
	l := lookupSubmission(t, store, "sub-2")
	if l.Status != journal.SubmissionAdmitted || l.TurnID != "t1" || l.ConversationID != "conv-t1" {
		t.Fatalf("lookup = %+v; want admitted with t1 and conv-t1", l)
	}
}

func TestLookupOfUnknownSubmissionWritesNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	if l := lookupSubmission(t, store, "nope"); l.Status != journal.SubmissionUnknown {
		t.Fatalf("lookup = %+v; want unknown", l)
	}
	if n := closedSubmissionsRows(t, db); n != 0 {
		t.Fatalf("closed_submissions rows = %d; want 0", n)
	}
}

// TestClosedSubmissionsRowCannotBeUpdatedOrDeleted: the triggers.
func TestClosedSubmissionsRowCannotBeUpdatedOrDeleted(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	closeSubmission(t, store, "sub-3", time.Now())
	conn := db.Conn()
	if _, err := conn.Exec(`UPDATE closed_submissions SET closed_at = 'x' WHERE submission_id = 'sub-3'`); err == nil {
		t.Error("update of a closed_submissions row succeeded; want failure")
	}
	if _, err := conn.Exec(`DELETE FROM closed_submissions WHERE submission_id = 'sub-3'`); err == nil {
		t.Error("delete of a closed_submissions row succeeded; want failure")
	}
	if n := closedSubmissionsRows(t, db); n != 1 {
		t.Fatalf("closed_submissions rows = %d; want 1", n)
	}
}
