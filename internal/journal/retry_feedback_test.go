package journal_test

import (
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func TestQualifyingVerdictOn(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	t.Cleanup(cleanup)
	setupTestData(t, db.Conn(), "run-1", "turn-1")
	store := journal.NewStore(db)

	attempt := func(participant, repairOf, text string) string {
		t.Helper()
		id, err := store.BeginAttempt("turn-1", participant, "review", 1, nil, repairOf)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Tx(func(tx *journal.Tx) error { return tx.SetAttemptText(id, text) }); err != nil {
			t.Fatal(err)
		}
		return id
	}
	verdict := func(attemptID, hash, status string) string {
		t.Helper()
		id, err := store.RecordVerdict(attemptID, hash, "", "", status)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	find := func(participant, hash string) (journal.QualifyingVerdict, bool) {
		t.Helper()
		var q journal.QualifyingVerdict
		var ok bool
		err := store.Tx(func(tx *journal.Tx) (err error) {
			q, ok, err = tx.QualifyingVerdictOn("turn-1", participant, hash)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return q, ok
	}

	// A malformed original, then a repair that succeeded: the repair qualifies.
	orig := attempt("r1", "", "malformed original")
	verdict(orig, "H2", "malformed")
	repair := attempt("r1", orig, "repaired output")
	repairVerdict := verdict(repair, "H2", "valid")
	q, ok := find("r1", "H2")
	if !ok || q.VerdictID != repairVerdict || q.AttemptID != repair || q.Text != "repaired output" || q.Status != "valid" {
		t.Fatalf("repair: got %+v, %v", q, ok)
	}

	// A rejected verdict never qualifies, however recent.
	rej := attempt("r1", "", "rejected output")
	verdict(rej, "H2", "rejected")
	if q, _ = find("r1", "H2"); q.VerdictID != repairVerdict {
		t.Fatalf("a rejected verdict displaced the qualifying one: %+v", q)
	}

	// The newest of two qualifying verdicts on the hash wins; another hash,
	// another participant and a malformed-only reviewer have none.
	rr := attempt("r1", "", "revision request")
	rrVerdict := verdict(rr, "H2", "revision_request")
	if q, ok = find("r1", "H2"); !ok || q.VerdictID != rrVerdict || q.Status != "revision_request" || q.Text != "revision request" {
		t.Fatalf("newest: got %+v, %v", q, ok)
	}
	if _, ok = find("r1", "H1"); ok {
		t.Fatal("a verdict on another hash qualified")
	}
	if _, ok = find("r2", "H2"); ok {
		t.Fatal("another participant's verdict qualified")
	}
	verdict(attempt("r3", "", "bad"), "H2", "malformed")
	if _, ok = find("r3", "H2"); ok {
		t.Fatal("a malformed verdict qualified")
	}
}

func TestCandidateContent(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	t.Cleanup(cleanup)
	setupTestData(t, db.Conn(), "run-1", "turn-1")
	store := journal.NewStore(db)
	const answer = "line one\nline two\n\n  trailing  "
	id, err := store.SetLatestCandidate("turn-1", answer, "H1", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	err = store.Tx(func(tx *journal.Tx) error {
		got, err := tx.CandidateContent(id)
		if err != nil {
			return err
		}
		if got != answer {
			t.Errorf("content = %q, want %q", got, answer)
		}
		if _, err := tx.CandidateContent("missing"); !errors.Is(err, journal.ErrNoSuchContent) {
			t.Errorf("missing candidate: err = %v, want ErrNoSuchContent", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
