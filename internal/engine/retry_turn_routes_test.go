package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

func retryInputsOf(t *testing.T, h *enginetest.Harness, turn string) (string, prompt.RetryNoteInput) {
	t.Helper()
	answer, note, err := engine.RetryContextInputs(h.Store, turn)
	if err != nil {
		t.Fatal(err)
	}
	return answer, note
}

// A malformed original that a repair replaced is not shown; the repair is.
func TestRetryFeedbackRouteRepairedVerdict(t *testing.T) {
	bad := enginetest.Reply("a malformed original")
	h := enginetest.New(t, excusalRoster(""), roundScripts([]fake.Step{bad, approveStep()}))
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	answer, note := retryInputsOf(t, h, turn)
	if answer != authorText || len(note.Reviewers) != 2 {
		t.Fatalf("answer %q, reviewers %+v", answer, note.Reviewers)
	}
	r1 := note.Reviewers[0]
	if r1.NotReviewed != "" || !strings.Contains(r1.Output, "verdict: approve") || strings.Contains(r1.Output, "malformed original") {
		t.Fatalf("reviewer 1 = %+v, want the repair's output", r1)
	}
}

// A verdict malformed twice, and a failure that is not excused, are the
// reviewer's did-not-review line, in their words and with no participant id.
func TestRetryFeedbackRouteMalformedTwiceAndFailed(t *testing.T) {
	bad := enginetest.Reply("not a verdict")
	h := enginetest.New(t, excusalRoster(""), roundScripts([]fake.Step{bad, bad}))
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateIncomplete, "malformed_twice:r1")
	_, note := retryInputsOf(t, h, turn)
	if r1 := note.Reviewers[0]; r1.NotReviewed != "malformed twice" || r1.Output != "" {
		t.Fatalf("reviewer 1 = %+v", r1)
	}

	h = enginetest.New(t, excusalRoster(""), roundScripts([]fake.Step{excusalClassStep(transport.FailureClassLocal)}))
	turn = submitExcusal(t, h)
	row := waitEnded(t, h, turn)
	if !strings.HasPrefix(row.TerminalReason, "reviewer_failed:r1:") {
		t.Fatalf("ended %q %q", row.TerminalState, row.TerminalReason)
	}
	_, note = retryInputsOf(t, h, turn)
	r1 := note.Reviewers[0]
	if !strings.HasPrefix(r1.NotReviewed, "failed: ") || strings.Contains(r1.NotReviewed, "r1") || r1.Output != "" {
		t.Fatalf("reviewer 1 = %+v", r1)
	}
}

// An excused reviewer's line is the excusal's cause; the other reviewer's
// output is shown.
func TestRetryFeedbackRouteExcused(t *testing.T) {
	h := enginetest.New(t, excusalRoster("1")+"\n[retry]\nmax = 0\n", roundScripts([]fake.Step{failStep(402)}))
	turn := submitExcusal(t, h)
	wantEnd(t, h, turn, engine.StateApproved, "approved_reduced:r1")
	_, note := retryInputsOf(t, h, turn)
	if len(note.Reviewers) != 2 || note.Reviewers[0].NotReviewed != "failed:quota:http_402" ||
		!strings.Contains(note.Reviewers[1].Output, "verdict: approve") {
		t.Fatalf("reviewers = %+v", note.Reviewers)
	}
}

// A turn that ends on a block shows the blocking reviewer's output, and the
// block is not repeated after it.
func TestRetryFeedbackRouteBlockStands(t *testing.T) {
	scripts := approvers("r2")
	scripts["r1"] = []fake.Step{blockStep("b1")}
	h := enginetest.New(t, reviewRoster("author", "r1", "r2"), scripts)
	turn := submitReview(t, h, "s1")
	row := waitEnded(t, h, turn)
	if row.TerminalState != engine.StateIncomplete || !strings.HasPrefix(row.TerminalReason, "block:") {
		t.Fatalf("ended %q %q", row.TerminalState, row.TerminalReason)
	}
	_, note := retryInputsOf(t, h, turn)
	r1 := note.Reviewers[0]
	if !strings.Contains(r1.Output, "verdict: block") || r1.NotReviewed != "" || len(r1.OpenBlocks) != 0 {
		t.Fatalf("reviewer 1 = %+v", r1)
	}
}

// A source cancelled during an author revision, before a new candidate froze,
// and retried after the roster changed: the entries are of the last frozen
// candidate and of the source's own reviewers, in the source's roster order,
// not of the roster now in force.
func TestRetryFeedbackRouteCancelledRevisionAfterRosterChange(t *testing.T) {
	roster := strings.Replace(reviewRoster("author", "r1", "r2"), "max_rounds = 0", "max_rounds = 1", 1)
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), {Kind: fake.StepKindHang}},
		"r1":     {blockStep("b1")},
		"r2":     {approveStep()},
	}
	h := enginetest.New(t, roster, scripts, enginetest.ClockStart(farFuture))
	turn := submitReview(t, h, "s1")
	waitFor(t, "the revision dispatch", func() bool { return len(h.Adapters["author"].Calls()) == 2 })
	if err := h.Engine.Cancel(turn); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, turn, engine.StateCancelled, "cancelled")

	// The roster now in force drops r1, reorders and adds r3.
	h.Crash()
	h2 := enginetest.New(t, reviewRoster("author", "r3", "r2"), approvers("r3", "r2"), enginetest.OnJournalOf(h))
	answer, note := retryInputsOf(t, h2, turn)
	if answer != authorText {
		t.Fatalf("answer = %q, want the last frozen candidate", answer)
	}
	if len(note.Reviewers) != 2 {
		t.Fatalf("reviewers = %+v, want the source's two", note.Reviewers)
	}
	if r := note.Reviewers[0]; !strings.Contains(r.Output, "verdict: block") || !strings.Contains(r.Output, "b1") {
		t.Fatalf("reviewer 1 = %+v, want r1's block", r)
	}
	if r := note.Reviewers[1]; !strings.Contains(r.Output, "verdict: approve") {
		t.Fatalf("reviewer 2 = %+v, want r2's approval", r)
	}
}

func twoRoundRoster() string {
	return strings.Replace(reviewRoster("author", "r1", "r2"), "max_rounds = 0", "max_rounds = 1", 1)
}

// retryLookupStep records a call of the reviewer's own under its attempt, as a tool
// loop would, then returns what reply builds from the id of its result.
func retryLookupStep(h **enginetest.Harness, body string, ids *[]string, reply func(req transport.CompleteRequest, resultID string) string) fake.Step {
	return enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		var rid string
		err := (*h).Store.Tx(func(tx *journal.Tx) error {
			call, err := tx.RecordToolCall(req.Envelope.AttemptID, 0, "prov_r", "reviewer_lookup", "read", []byte(`{"q":"x"}`))
			if err != nil {
				return err
			}
			res, err := tx.RecordToolResult(call.ID, journal.ToolCallExecuted, []byte(body), "")
			if err != nil {
				return err
			}
			rid = res.ID
			return nil
		})
		if err != nil {
			panic(err)
		}
		*ids = append(*ids, rid)
		return reply(req, rid)
	})
}

// A reviewer that fails in the final round and still has a block open from an
// earlier round: the did-not-review line, then that block.
func TestRetryFeedbackRouteFailedWithEarlierOpenBlock(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"r1":     {blockStep("b1"), excusalClassStep(transport.FailureClassLocal)},
		"r2":     {approveStep(), v2Verdict("1", "approve", "")},
	}
	h := enginetest.New(t, twoRoundRoster(), scripts)
	turn := submitReview(t, h, "s1")
	row := waitEnded(t, h, turn)
	if !strings.HasPrefix(row.TerminalReason, "reviewer_failed:r1:") {
		t.Fatalf("ended %q %q", row.TerminalState, row.TerminalReason)
	}
	_, note := retryInputsOf(t, h, turn)
	r1 := note.Reviewers[0]
	if !strings.HasPrefix(r1.NotReviewed, "failed: ") || r1.Output != "" || len(r1.OpenBlocks) != 1 {
		t.Fatalf("reviewer 1 = %+v, want the failure line and the open block", r1)
	}
}

// A verdict of a later round that maintains an earlier block whose evidence
// cites a result the new verdict does not repeat: the results that follow the
// output are those the revision dispatch would place, and no others.
func TestRetryFeedbackRouteMaintainedBlockCitedResults(t *testing.T) {
	var h *enginetest.Harness
	var ids []string
	r1 := []fake.Step{
		retryLookupStep(&h, "first lookup", &ids, func(req transport.CompleteRequest, rid string) string {
			return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "see "+rid, "fix it", "r")
		}),
		retryLookupStep(&h, "second lookup", &ids, func(req transport.CompleteRequest, rid string) string {
			return strings.Join([]string{"VERDICT v2", "candidate: " + req.Envelope.CandidateHash, "attempt: " + req.Envelope.AttemptID,
				"round: 1", "block-state: b1 maintained", "verdict: block", "severity: high", "block_id: b2", "evidence: see " + rid,
				"remedy: fix it too", "reason: r", "END VERDICT"}, "\n")
		}),
	}
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"r1":     r1,
		"r2":     {approveStep(), v2Verdict("1", "approve", "")},
	}
	h = enginetest.New(t, twoRoundRoster(), scripts)
	turn := submitReview(t, h, "s1")
	wantEnd(t, h, turn, engine.StateIncomplete, "rounds_exhausted")
	if len(ids) != 2 {
		t.Fatalf("lookups = %v", ids)
	}
	_, note := retryInputsOf(t, h, turn)
	got := note.Reviewers[0].CitedResults
	if len(got) != 2 {
		t.Fatalf("cited = %+v, want the results of both lookups (%v)", got, ids)
	}
	for _, c := range got {
		if c.ID != ids[0] && c.ID != ids[1] {
			t.Fatalf("cited %+v is not one of %v", c, ids)
		}
	}
	if len(note.Reviewers[1].CitedResults) != 0 {
		t.Fatalf("reviewer 2 cited %+v", note.Reviewers[1].CitedResults)
	}
}
