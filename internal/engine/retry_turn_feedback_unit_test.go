package engine

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
)

const retryTestManifest = `{"roster":{"default_preset":"review","presets":{
	"review":{"mode":"review","author":"author","required_reviewers":["r1","r2","r3"]},
	"delib":{"mode":"deliberate","author":"i1","proposers":["p1","p2"],"integrator":"i1","required_reviewers":["r2","r1"]},
	"implied":{"mode":"deliberate","proposers":["i1","r2","r1"],"integrator":"i1"}}}}`

// retryFixture seeds a source turn's journal by hand, so every route to an
// entry of the retry note is reached deterministically.
type retryFixture struct {
	t     *testing.T
	store *journal.Store
	run   string
	n     int
}

func newRetryFixture(t *testing.T) *retryFixture {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := journal.NewStore(db)
	run, _, err := store.CreateRun([]byte(retryTestManifest))
	if err != nil {
		t.Fatal(err)
	}
	return &retryFixture{t: t, store: store, run: run}
}

func (f *retryFixture) do(fn func(tx *journal.Tx) error) {
	f.t.Helper()
	if err := f.store.Tx(fn); err != nil {
		f.t.Fatal(err)
	}
}

// turn creates a source turn under the named preset whose first candidate is
// the answer, and returns its id; candidate adds the later ones.
func (f *retryFixture) turn(preset, answer string) string {
	f.t.Helper()
	f.n++
	var id string
	f.do(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateEngineTurn(journal.TurnParams{
			RunID: f.run, Mode: "review", Preset: preset, SubmissionID: fmt.Sprintf("s%d", f.n), SubmissionHash: "h", Input: "in",
		})
		if err != nil {
			return err
		}
		if _, err = tx.BeginAttempt(id, "author", phaseAuthor, 0, nil, ""); err != nil {
			return err
		}
		_, err = tx.SetLatestCandidate(id, answer, "H0", 0, "")
		return err
	})
	return id
}

// candidate freezes the next round's candidate, as a revision does, and
// returns its hash.
func (f *retryFixture) candidate(turn string, round int, answer string) string {
	f.t.Helper()
	hash := fmt.Sprintf("H%d", round)
	f.do(func(tx *journal.Tx) error {
		cur, _, err := tx.LatestCandidate(turn)
		if err != nil {
			return err
		}
		if _, err = tx.BeginAttempt(turn, "author", phaseAuthor, round, nil, ""); err != nil {
			return err
		}
		_, err = tx.SetLatestCandidate(turn, answer, hash, round, cur)
		return err
	})
	return hash
}

// attempt records a review attempt with its reply text; repairOf is the
// original's attempt id for a repair.
func (f *retryFixture) attempt(turn, participant string, epoch int, repairOf, text string) string {
	f.t.Helper()
	var id string
	f.do(func(tx *journal.Tx) error {
		var err error
		if id, err = tx.BeginAttempt(turn, participant, phaseReview, epoch, nil, repairOf); err != nil {
			return err
		}
		return tx.SetAttemptText(id, text)
	})
	return id
}

// verdict records a review attempt, the tool results its reviewer received
// before answering, and its verdict, in that order. It returns the ids.
func (f *retryFixture) verdict(turn, participant string, epoch int, hash, status, text string, bodies ...string) (attemptID, verdictID string, results []string) {
	f.t.Helper()
	attemptID = f.attempt(turn, participant, epoch, "", text)
	for i, b := range bodies {
		results = append(results, f.result(attemptID, i, b))
	}
	parsed := ""
	if status == "valid" && strings.Contains(text, "block") {
		parsed = "block"
	}
	f.do(func(tx *journal.Tx) error {
		var err error
		verdictID, err = tx.RecordVerdict(attemptID, hash, parsed, "r", status)
		return err
	})
	return attemptID, verdictID, results
}

// block opens a block of the verdict and returns its engine id.
func (f *retryFixture) block(verdictID, short, hash, evidence, remedy string) string {
	f.t.Helper()
	var id string
	f.do(func(tx *journal.Tx) error {
		var err error
		id, err = tx.OpenBlockFor(verdictID, short, hash, "high", evidence, remedy)
		return err
	})
	return id
}

// result records a tool call of the attempt with the body as its result and
// returns the result's id.
func (f *retryFixture) result(attemptID string, index int, body string) string {
	f.t.Helper()
	var id string
	f.do(func(tx *journal.Tx) error {
		call, err := tx.RecordToolCall(attemptID, index, fmt.Sprintf("prov_%d", index), "lookup", "read", []byte(`{}`))
		if err != nil {
			return err
		}
		res, err := tx.RecordToolResult(call.ID, journal.ToolCallExecuted, []byte(body), "")
		id = res.ID
		return err
	})
	return id
}

// evidence journals what the verdict rested on.
func (f *retryFixture) evidence(verdictID string, resultIDs ...string) {
	f.t.Helper()
	f.do(func(tx *journal.Tx) error { return tx.RecordVerdictEvidence(verdictID, 0, resultIDs, nil) })
}

func (f *retryFixture) end(turn, state, reason string) {
	f.t.Helper()
	f.do(func(tx *journal.Tx) error { return tx.EndTurn(turn, state, reason) })
}

func (f *retryFixture) inputs(turn string) retryContextInputs {
	f.t.Helper()
	var in retryContextInputs
	f.do(func(tx *journal.Tx) error {
		var err error
		in, err = retryContextInputsFor(tx, turn)
		return err
	})
	return in
}

func wantNotReviewed(t *testing.T, r prompt.RetryReviewer, why string) {
	t.Helper()
	if r.NotReviewed != why || r.Output != "" || len(r.CitedResults) != 0 {
		t.Fatalf("entry = %+v, want did-not-review %q", r, why)
	}
}

// The five reasons of section 3, each in its own words, for a reviewer with no
// qualifying output; no participant id and no engine block id occurs in one.
func TestRetryFeedbackReasons(t *testing.T) {
	f := newRetryFixture(t)
	none := func(string, string, string) string { return "" }
	reason := func(s string) func(string) string { return func(string) string { return s } }
	excuse := func(round int, cause string) func(turn, h0, h1 string) string {
		return func(turn, h0, h1 string) string {
			f.do(func(tx *journal.Tx) error {
				return tx.RecordExcusal(journal.Excusal{TurnID: turn, Round: round, Participant: "r2", Cause: cause, Position: 1})
			})
			return ""
		}
	}

	// r1 reviewed the last candidate; r2 is the reviewer a reason names.
	cases := []struct {
		name    string
		r2      func(turn, h0, h1 string) string
		reason  func(blockID string) string
		state   string
		r2Why   string
		r3Why   string
		r2Block bool
	}{
		{"excused in the final round", excuse(1, "failed:throttled:http_429"), reason("rounds_exhausted"), "incomplete", "failed:throttled:http_429", "not finished", false},
		{"excused in an earlier round only", excuse(0, "cooldown"), reason("rounds_exhausted"), "incomplete", "not finished", "not finished", false},
		{"suspended", excuse(1, "suspended:quota"), reason("rounds_exhausted"), "incomplete", "suspended:quota", "not finished", false},
		{"failed", none, reason("reviewer_failed:r2:http_500"), "incomplete", "failed: http_500", "not finished", false},
		{"failed, a detail with colons", none, reason("reviewer_failed:r2:a:b"), "incomplete", "failed: a:b", "not finished", false},
		{"malformed twice", none, reason("malformed_twice:r2"), "incomplete", "malformed twice", "not finished", false},
		{"a revision request that still stands", func(turn, h0, h1 string) string {
			f.verdict(turn, "r2", 0, h0, "revision_request", "r2 asks for changes")
			return ""
		}, reason("revision_request:r2"), "incomplete", "unavailable, with an objection still open", "not finished", false},
		{"a block that still stands", func(turn, h0, h1 string) string {
			_, v, _ := f.verdict(turn, "r2", 0, h0, "valid", "block r2")
			return f.block(v, "bb", h0, "ev", "fix")
		}, func(id string) string { return "block:" + id }, "incomplete", "unavailable, with an objection still open", "not finished", true},
		{"cancelled", none, reason("cancelled"), "cancelled", "not finished", "not finished", false},
		{"a reason naming another reviewer", none, reason("reviewer_failed:r3:http_500"), "incomplete", "not finished", "failed: http_500", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f.t = t
			turn := f.turn("review", "first")
			h1 := f.candidate(turn, 1, "last")
			f.verdict(turn, "r1", 1, h1, "valid", "r1 approves")
			blockID := c.r2(turn, "H0", h1)
			f.end(turn, c.state, c.reason(blockID))
			in := f.inputs(turn)

			if len(in.Note.Reviewers) != 3 {
				t.Fatalf("reviewers = %d, want the 3 required", len(in.Note.Reviewers))
			}
			if got := in.Note.Reviewers[0]; got.Output != "r1 approves" || got.NotReviewed != "" {
				t.Fatalf("reviewer 1 = %+v", got)
			}
			wantNotReviewed(t, in.Note.Reviewers[1], c.r2Why)
			wantNotReviewed(t, in.Note.Reviewers[2], c.r3Why)
			if c.r2Block != (len(in.Note.Reviewers[1].OpenBlocks) == 1) {
				t.Fatalf("r2 open blocks = %+v", in.Note.Reviewers[1].OpenBlocks)
			}
			for _, r := range in.Note.Reviewers {
				for _, id := range []string{"r1", "r2", "r3"} {
					if strings.Contains(r.NotReviewed, id) {
						t.Fatalf("line %q holds participant id %s", r.NotReviewed, id)
					}
				}
				if blockID != "" && strings.Contains(r.NotReviewed, blockID) {
					t.Fatalf("line %q holds the engine block id", r.NotReviewed)
				}
				for _, b := range r.OpenBlocks {
					if b.ID != "bb" {
						t.Fatalf("open block id %q is not the reviewer's own", b.ID)
					}
				}
			}
		})
	}
}

// A malformed original that was repaired shows the repair and not the
// original; a failed repair, a rejected verdict, a tool step and a verdict on
// another candidate qualify for nothing. A source cancelled during a revision,
// before a new candidate froze, yields the last frozen candidate's entries.
func TestRetryFeedbackQualifyingOutput(t *testing.T) {
	f := newRetryFixture(t)
	turn := f.turn("review", "first")
	h1 := f.candidate(turn, 1, "last")

	orig, _, _ := f.verdict(turn, "r1", 1, h1, "malformed", "garbled original")
	repair := f.attempt(turn, "r1", 1, orig, "repaired verdict")
	f.do(func(tx *journal.Tx) error {
		_, err := tx.RecordVerdict(repair, h1, "", "r", "valid")
		return err
	})

	// r2: a malformed original, then a repair that failed with no verdict.
	orig2, _, _ := f.verdict(turn, "r2", 1, h1, "malformed", "garbled two")
	f.attempt(turn, "r2", 1, orig2, "")

	// r3: a rejected verdict on the last candidate, a tool step, and a valid
	// verdict on the earlier candidate.
	f.verdict(turn, "r3", 1, h1, "rejected", "rejected output")
	f.attempt(turn, "r3", 1, "", "I will look something up")
	f.verdict(turn, "r3", 0, "H0", "valid", "approved the first candidate")

	// A revision that was cancelled before it froze a candidate.
	f.do(func(tx *journal.Tx) error {
		_, err := tx.BeginAttempt(turn, "author", phaseAuthor, 2, nil, "")
		return err
	})
	f.end(turn, "cancelled", "cancelled")

	in := f.inputs(turn)
	if in.Answer != "last" {
		t.Fatalf("answer = %q", in.Answer)
	}
	if got := in.Note.Reviewers[0]; got.Output != "repaired verdict" || got.NotReviewed != "" {
		t.Fatalf("repaired reviewer = %+v", got)
	}
	wantNotReviewed(t, in.Note.Reviewers[1], "not finished")
	wantNotReviewed(t, in.Note.Reviewers[2], "not finished")
	if in.Note.Diffs != "" {
		t.Fatalf("diffs = %q for a candidate with no change set", in.Note.Diffs)
	}
}

// A reviewer with no qualifying output lists its open blocks in the order they
// were opened, whatever their short ids sort to; a withdrawn block is absent,
// a maintained block keeps its first place, and a remedy of two lines is kept.
func TestRetryFeedbackOpenBlocksAfterTheLine(t *testing.T) {
	f := newRetryFixture(t)
	turn := f.turn("review", "first")

	_, v0, _ := f.verdict(turn, "r1", 0, "H0", "valid", "block zz")
	f.block(v0, "zz", "H0", "zz evidence\nsecond line", "fix zz\nthen test")
	_, vm, _ := f.verdict(turn, "r1", 0, "H0", "valid", "block mm")
	mm := f.block(vm, "mm", "H0", "mm evidence", "fix mm")

	// Round 1: r1 withdraws mm, opens aa, and maintains zz.
	h1 := f.candidate(turn, 1, "second")
	_, v1, _ := f.verdict(turn, "r1", 1, h1, "valid", "block aa")
	f.do(func(tx *journal.Tx) error { return tx.WithdrawBlock(mm, "r1", h1) })
	f.block(v1, "aa", h1, "aa evidence", "fix aa")

	// Round 2: r1's verdict is malformed twice, though the original passed
	// acceptance; the turn ends.
	h2 := f.candidate(turn, 2, "third")
	orig, _, _ := f.verdict(turn, "r1", 2, h2, "malformed", "garbled")
	f.attempt(turn, "r1", 2, orig, "still garbled")
	f.end(turn, "incomplete", "malformed_twice:r1")

	in := f.inputs(turn)
	r := in.Note.Reviewers[0]
	if r.NotReviewed != "malformed twice" || r.Output != "" {
		t.Fatalf("entry = %+v", r)
	}
	want := []prompt.RetryOpenBlock{
		{ID: "zz", Severity: "high", Evidence: "zz evidence\nsecond line", Remedy: "fix zz\nthen test"},
		{ID: "aa", Severity: "high", Evidence: "aa evidence", Remedy: "fix aa"},
	}
	if len(r.OpenBlocks) != len(want) {
		t.Fatalf("open blocks = %+v, want %+v", r.OpenBlocks, want)
	}
	for i := range want {
		if r.OpenBlocks[i] != want[i] {
			t.Fatalf("open block %d = %+v, want %+v", i, r.OpenBlocks[i], want[i])
		}
	}
	if len(r.CitedResults) != 0 {
		t.Fatalf("a did-not-review line is followed by no tool result: %+v", r.CitedResults)
	}
}

// A qualifying verdict's output is followed by the results its blocks cite and
// those cited by the reviewer's earlier blocks still open, and by no others,
// including an earlier block whose result the new verdict does not repeat.
func TestRetryFeedbackCitedResults(t *testing.T) {
	f := newRetryFixture(t)
	turn := f.turn("review", "first")

	_, v0, r0 := f.verdict(turn, "r1", 0, "H0", "valid", "block zz", "body one", "body two")
	res1, res2 := r0[0], r0[1]
	f.block(v0, "zz", "H0", "see "+res1, "fix")
	f.evidence(v0, res1, res2)

	h1 := f.candidate(turn, 1, "last")
	_, v1, r1 := f.verdict(turn, "r1", 1, h1, "valid", "block aa, zz maintained", "body three\n", "body four")
	res3, res4 := r1[0], r1[1]
	f.block(v1, "aa", h1, "see "+res3, "fix")
	f.evidence(v1, res1, res2, res3, res4)

	// r2 approves on the last candidate, with a lookup it does not cite.
	_, v2, r2 := f.verdict(turn, "r2", 1, h1, "valid", "approve", "body five")
	f.evidence(v2, r2[0])
	f.end(turn, "incomplete", "rounds_exhausted")

	in := f.inputs(turn)
	got := in.Note.Reviewers[0]
	want := []prompt.RetryToolResult{{ID: res1, Content: "body one"}, {ID: res3, Content: "body three\n"}}
	if want[0].ID > want[1].ID {
		want[0], want[1] = want[1], want[0]
	}
	if got.Output != "block aa, zz maintained" || len(got.CitedResults) != 2 || got.CitedResults[0] != want[0] || got.CitedResults[1] != want[1] {
		t.Fatalf("reviewer 1 = %+v, want cited %+v (not %s or %s)", got, want, res2, res4)
	}
	if r := in.Note.Reviewers[1]; r.Output != "approve" || len(r.CitedResults) != 0 {
		t.Fatalf("reviewer 2 = %+v, want no cited result (not %s)", r, r2[0])
	}
}

// A deliberate source yields its integrated answer, with the reviewers of its
// preset in its roster order; no proposal or critique is carried.
func TestRetryFeedbackDeliberateSource(t *testing.T) {
	f := newRetryFixture(t)
	turn := f.turn("delib", "the integrated answer")
	f.do(func(tx *journal.Tx) error {
		for _, p := range []string{"p1", "p2"} {
			id, err := tx.BeginAttempt(turn, p, phaseProposal, 0, nil, "")
			if err != nil {
				return err
			}
			if err := tx.SetAttemptText(id, "proposal of "+p); err != nil {
				return err
			}
		}
		return nil
	})
	f.verdict(turn, "r1", 0, "H0", "valid", "r1 approves")
	f.verdict(turn, "r2", 0, "H0", "valid", "r2 approves")
	f.end(turn, "incomplete", "rounds_exhausted")

	in := f.inputs(turn)
	if in.Answer != "the integrated answer" || len(in.Note.Reviewers) != 2 {
		t.Fatalf("inputs = %+v", in)
	}
	if in.Note.Reviewers[0].Output != "r2 approves" || in.Note.Reviewers[1].Output != "r1 approves" {
		t.Fatalf("reviewers are not in the preset's order: %+v", in.Note.Reviewers)
	}
	for _, r := range in.Note.Reviewers {
		if strings.Contains(r.Output, "proposal") {
			t.Fatalf("a proposal reached the note: %+v", r)
		}
	}
}

// A deliberate source whose preset omits required_reviewers has as its
// reviewers every proposer but the integrator, in proposer order.
func TestRetryFeedbackDeliberateSourceImpliedReviewers(t *testing.T) {
	f := newRetryFixture(t)
	turn := f.turn("implied", "the integrated answer")
	f.verdict(turn, "r1", 0, "H0", "valid", "r1 approves")
	f.verdict(turn, "r2", 0, "H0", "valid", "r2 approves")
	f.end(turn, "incomplete", "rounds_exhausted")

	in := f.inputs(turn)
	if in.Answer != "the integrated answer" || len(in.Note.Reviewers) != 2 {
		t.Fatalf("inputs = %+v", in)
	}
	if in.Note.Reviewers[0].Output != "r2 approves" || in.Note.Reviewers[1].Output != "r1 approves" {
		t.Fatalf("reviewers are not the implied ones in proposer order: %+v", in.Note.Reviewers)
	}
}
