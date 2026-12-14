package acceptance

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Acceptance of the lines of section 6 of
// docs/design/v24-delta-forks-and-submissions.md that FS-06 owns, against the
// real engine behind its control socket and the fake adapter.
//
//	Case  Clause                                                          Test
//	8     turn returns turn_id, conversation_id and submission_id;        TestV24ReplyCarriesSubmissionAndAnswerRef
//	      conversation returns submission_id on each turn; answer_ref
//	      reads, through content, the bytes the next turn's history
//	      carries, for an approved, an overridden and a solo turn
//	8     answer_ref is absent for an incomplete and a cancelled turn     TestV24ReplyCarriesSubmissionAndAnswerRef,
//	      with a candidate, for an open turn with no candidate and for    TestV24AnswerRefAbsentForCancelledTurn
//	      an open turn whose candidate is frozen and under review
//	      a turn row from before migration 004, with no submission_id,    TestV24ReplyOmitsSubmissionIDOfALegacyTurn
//	      has no member in either reply
func TestV24ReplyCarriesSubmissionAndAnswerRef(t *testing.T) {
	t.Parallel()
	steps := make([]fake.Step, 24)
	for i := range steps {
		steps[i] = unapprovedStep("NOT-APPROVED")
	}
	s := newSuite(t, enginetest.RosterTOML, map[string][]fake.Step{"author": convSteps(24), "reviewer": steps})
	c := s.Dial(t)

	approved, turn := convSubmit(t, s, c, convReq("a1", "reviewed question", convWorkspaceA, nil))
	wantTurn(t, turn, engine.StateApproved, "all_approved")
	conv := approved.ConversationID
	solo, turn := convSubmit(t, s, c, soloReq("a2", "solo question", convWorkspaceA, &conv))
	if turn.State != engine.StateSoloComplete {
		t.Fatalf("solo turn is %q", turn.State)
	}
	incomplete, turn := convSubmit(t, s, c, convReq("a3", "NOT-APPROVED stays", convWorkspaceA, &conv))
	if turn.State != engine.StateIncomplete || turn.CandidateID == nil {
		t.Fatalf("turn 3 is %+v, want incomplete with a candidate", turn)
	}
	overridden, turn := convSubmit(t, s, c, convReq("a4", "NOT-APPROVED but accepted", convWorkspaceA, &conv))
	if turn.State != engine.StateIncomplete {
		t.Fatalf("turn 4 is %q, want incomplete", turn.State)
	}
	if err := c.Override(s.ctx(), overridden.TurnID, "the operator accepts it"); err != nil {
		t.Fatalf("override: %v", err)
	}
	next, turn := convSubmit(t, s, c, convReq("a5", "last question", convWorkspaceA, &conv))
	wantTurn(t, turn, engine.StateApproved, "all_approved")

	included := map[string]history.Turn{}
	parsed, err := history.Parse(frozenDoc(t, s, next.ContextHash))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range parsed.Included() {
		included[h.ID] = h
	}

	submissions := map[string]string{
		approved.TurnID: "a1", solo.TurnID: "a2", incomplete.TurnID: "a3", overridden.TurnID: "a4", next.TurnID: "a5",
	}
	for id, want := range submissions {
		got := s.Turn(t, c, id)
		if got.TurnID != id || got.ConversationID != conv || got.SubmissionID != want {
			t.Fatalf("turn %s reports turn_id %q, conversation_id %q, submission_id %q; want %s, %s, %s", id, got.TurnID, got.ConversationID, got.SubmissionID, id, conv, want)
		}
	}
	for _, it := range convTurns(t, s, c, conv) {
		if it.SubmissionID != submissions[it.ID] {
			t.Fatalf("conversation turn %s reports submission_id %q, want %q", it.ID, it.SubmissionID, submissions[it.ID])
		}
	}

	for name, id := range map[string]string{"approved": approved.TurnID, "solo": solo.TurnID, "overridden": overridden.TurnID} {
		reply := s.Turn(t, c, id)
		if reply.AnswerRef == nil {
			t.Fatalf("%s turn has no answer_ref", name)
		}
		got, err := c.Content(s.ctx(), *reply.AnswerRef)
		if err != nil {
			t.Fatalf("%s turn: content %s: %v", name, *reply.AnswerRef, err)
		}
		if want := included[id].Answer; len(want) == 0 || string(got) != string(want) {
			t.Fatalf("%s turn: answer_ref bytes %q, history answer %q", name, got, want)
		}
	}
	if got := s.Turn(t, c, incomplete.TurnID); got.AnswerRef != nil || got.CandidateID == nil {
		t.Fatalf("incomplete turn with a candidate: answer_ref %v, candidate_id %v", got.AnswerRef, got.CandidateID)
	}

	// An open turn with no candidate, then the same turn with its candidate
	// frozen and under review.
	release := s.h.Hold("author")
	open := s.Submit(t, c, "a6")
	s.WaitTurnState(open, engine.StateAuthorDispatched)
	if got := s.Turn(t, c, open); got.AnswerRef != nil || got.CandidateID != nil {
		t.Fatalf("open turn with no candidate: answer_ref %v, candidate_id %v", got.AnswerRef, got.CandidateID)
	}
	releaseReview := s.h.Hold("reviewer")
	release()
	s.WaitTurnState(open, engine.StateReviewersDispatched)
	if got := s.Turn(t, c, open); got.AnswerRef != nil || got.CandidateID == nil {
		t.Fatalf("open turn with a frozen candidate: answer_ref %v, candidate_id %v", got.AnswerRef, got.CandidateID)
	}
	releaseReview()
	s.WaitTerminal(open)
}

// An incomplete turn is the case above; a cancelled turn with a candidate has
// no answer_ref either, and its candidate_id is still reported.
func TestV24AnswerRefAbsentForCancelledTurn(t *testing.T) {
	t.Parallel()
	s := newSuite(t, enginetest.RosterTOML, map[string][]fake.Step{"author": convSteps(8), "reviewer": convSteps(8)})
	c := s.Dial(t)
	releaseReview := s.h.Hold("reviewer")
	turnID := s.Submit(t, c, "c1")
	s.WaitTurnState(turnID, engine.StateReviewersDispatched)
	if err := c.Cancel(s.ctx(), turnID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	releaseReview()
	s.WaitTerminal(turnID)
	got := s.Turn(t, c, turnID)
	if got.State != engine.StateCancelled || got.CandidateID == nil || got.AnswerRef != nil {
		t.Fatalf("cancelled turn: state %q, candidate_id %v, answer_ref %v", got.State, got.CandidateID, got.AnswerRef)
	}
}

func TestV24ReplyOmitsSubmissionIDOfALegacyTurn(t *testing.T) {
	t.Parallel()
	s := newSuite(t, enginetest.RosterTOML, map[string][]fake.Step{"author": convSteps(8), "reviewer": convSteps(8)})
	c := s.Dial(t)
	reply, turn := convSubmit(t, s, c, convReq("legacy-1", "an old question", convWorkspaceA, nil))
	if turn.SubmissionID != "legacy-1" {
		t.Fatalf("submission_id = %q before the row is made legacy", turn.SubmissionID)
	}
	s.budgetsSettled(t, c, reply.TurnID)
	if _, err := s.DB.Conn().Exec(`UPDATE turns SET submission_id = NULL WHERE id = ?`, reply.TurnID); err != nil {
		t.Fatal(err)
	}
	got := s.Turn(t, c, reply.TurnID)
	if got.SubmissionID != "" || got.TurnID != reply.TurnID || got.ConversationID != reply.ConversationID {
		t.Fatalf("legacy turn reply: %+v", got)
	}
	for _, it := range convTurns(t, s, c, reply.ConversationID) {
		if it.SubmissionID != "" {
			t.Fatalf("legacy turn in the conversation reply has submission_id %q", it.SubmissionID)
		}
	}
}
