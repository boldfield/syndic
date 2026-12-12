package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
)

// A source whose last candidate has a change set yields the diffs built for a
// reviewer of that candidate; one without yields none.
func TestRetryFeedbackDiffs(t *testing.T) {
	h, turn, seen := evHarness(t, evStaged, "file says: one two three")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	answer, note, err := engine.RetryContextInputs(h.Store, turn)
	if err != nil {
		t.Fatal(err)
	}
	if answer != authorText {
		t.Fatalf("answer = %q, want %q", answer, authorText)
	}
	if !strings.Contains(note.Diffs, "--- a/a.txt\n+++ b/a.txt\n@@ -1,3 +1,3 @@\n one\n-two\n+2\n three\n") {
		t.Fatalf("diffs = %q", note.Diffs)
	}
	if len(*seen) != 1 || !strings.Contains((*seen)[0], note.Diffs) {
		t.Fatalf("the diffs are not the bytes the reviewer was sent:\n%q\n%q", note.Diffs, *seen)
	}
	if len(note.Reviewers) != 1 || !strings.Contains(note.Reviewers[0].Output, "verdict: approve") {
		t.Fatalf("reviewers = %+v", note.Reviewers)
	}

	h = enginetest.New(t, enginetest.RosterTOML, reviewScripts(approveStep()))
	turn = submitReview(t, h, "s1")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	if _, note, err = engine.RetryContextInputs(h.Store, turn); err != nil || note.Diffs != "" {
		t.Fatalf("a candidate with no change set: diffs = %q, %v", note.Diffs, err)
	}
}
