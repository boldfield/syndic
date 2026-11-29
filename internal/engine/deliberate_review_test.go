package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const deliberateEnvelope = "=== SYNDIC ANSWER ===\nthe answer\n=== SYNDIC DISPOSITION ===\nadopted all"

// The integrator receives no final review request; the required reviewer's
// request carries every proposal, every critique and the disposition, and an
// approve on the candidate hash approves the turn.
func TestDeliberateFinalReviewDispatch(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
	})
	turnID := submitDeliberate(t, h)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")

	if got := len(h.Adapters["author"].Calls()); got != 3 {
		t.Fatalf("integrator called %d times; it was sent a review request", got)
	}
	calls := h.Adapters["reviewer"].Calls()
	if len(calls) != 3 {
		t.Fatalf("reviewer called %d times", len(calls))
	}
	u := lastUser(calls[2])
	for _, want := range []string{"p1", "p2", "c1", "c2", "adopted all", "the answer"} {
		if !strings.Contains(u, want) {
			t.Fatalf("review request lacks %q: %s", want, u)
		}
	}
	if len(verdictRows(t, h, turnID)) != 1 {
		t.Fatal("want one accepted verdict")
	}
}

// A block from the required reviewer is not an approval.
func TestDeliberateFinalReviewBlockIsNotApproval(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1")},
	})
	turnID := submitDeliberate(t, h)
	row := waitEnded(t, h, turnID)
	if row.TerminalState == engine.StateApproved {
		t.Fatalf("turn approved over a block: %q", row.TerminalReason)
	}
}

// A malformed verdict is repaired with the deliberate review's user message.
func TestDeliberateFinalReviewRepairKeepsContext(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), enginetest.Reply("not a verdict"), approveStep()},
	})
	turnID := submitDeliberate(t, h)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	calls := h.Adapters["reviewer"].Calls()
	if len(calls) != 4 {
		t.Fatalf("reviewer called %d times", len(calls))
	}
	if a, b := calls[2].Request.Messages[1].Content, calls[3].Request.Messages[1].Content; a != b {
		t.Fatal("repair does not carry the review's user message")
	}
}

// A turn that ended before a candidate was frozen cannot be overridden.
func TestDeliberateOverrideRefusedWithoutCandidate(t *testing.T) {
	good := enginetest.Reply(deliberateEnvelope)
	good.TransportStatus = "refused"
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), good},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2")},
	})
	turnID := submitDeliberate(t, h)
	wantEnd(t, h, turnID, engine.StateIncomplete, "integration_failed:author")
	_ = wantRefusal(t, h.Engine.Override(turnID, "go ahead"), wire.ErrorCodeNotIncomplete)
}

const revisedEnvelope = "=== SYNDIC ANSWER ===\nthe revised answer\n=== SYNDIC DISPOSITION ===\nadopted all, fixed b1"

// A block in final review starts a revision round in which no proposal or
// critique is dispatched again; the integrator's request carries them, the
// re-review carries them with the new disposition, and the revision's
// candidate has its own hash.
func TestDeliberateRevisionAndReReview(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	})
	turnID := submitDeliberateRounds(t, h, 2)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")

	author := h.Adapters["author"].Calls()
	if len(author) != 4 {
		t.Fatalf("integrator called %d times, want 4", len(author))
	}
	if got := len(h.Adapters["reviewer"].Calls()); got != 4 {
		t.Fatalf("reviewer called %d times, want 4 (one proposal, one critique, two reviews)", got)
	}
	var rev strings.Builder
	for _, m := range author[3].Request.Messages {
		rev.WriteString(m.Content)
		rev.WriteString("\n")
	}
	for _, want := range []string{"p1", "p2", "c1", "c2", "the answer", "adopted all", "b1"} {
		if !strings.Contains(rev.String(), want) {
			t.Fatalf("revision request lacks %q", want)
		}
	}
	re := lastUser(h.Adapters["reviewer"].Calls()[3])
	for _, want := range []string{"p1", "p2", "c1", "c2", "the revised answer", "fixed b1", "b1"} {
		if !strings.Contains(re, want) {
			t.Fatalf("re-review request lacks %q: %s", want, re)
		}
	}
	calls := h.Adapters["reviewer"].Calls()
	if calls[2].Request.Envelope.CandidateHash == calls[3].Request.Envelope.CandidateHash {
		t.Fatal("the revision has the first candidate's hash")
	}
}

// A malformed result of a revision gets its own one repair.
func TestDeliberateRevisionGetsOwnRepair(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply("no markers"), enginetest.Reply(revisedEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	})
	turnID := submitDeliberateRounds(t, h, 2)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	author := h.Adapters["author"].Calls()
	if len(author) != 5 {
		t.Fatalf("integrator called %d times, want 5", len(author))
	}
	orig, repair := author[3].Request.Messages, author[4].Request.Messages
	if len(repair) != len(orig)+2 || repair[len(orig)].Content != "no markers" {
		t.Fatalf("repair does not carry the revision's messages and the malformed result")
	}
	if len(author[4].Request.Tools) != 0 {
		t.Fatal("repair offers tools")
	}
}

// A revision whose result is malformed twice ends the turn.
func TestDeliberateRevisionSecondMalformedEnds(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply("bad"), enginetest.Reply("bad")},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1")},
	})
	turnID := submitDeliberateRounds(t, h, 2)
	wantEnd(t, h, turnID, engine.StateIncomplete, "integration_malformed:author")
}

// A revision with the same answer and a new disposition is unchanged, and
// round 1's approval hash does not match round 2's.
func TestDeliberateRevisionUnchanged(t *testing.T) {
	changed := "=== SYNDIC ANSWER ===\nthe answer\n=== SYNDIC DISPOSITION ===\na different disposition"
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply(changed)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1")},
	})
	turnID := submitDeliberateRounds(t, h, 2)
	wantEnd(t, h, turnID, engine.StateIncomplete, "revision_unchanged")
}

// Only the disposition differs between two candidates: their hashes differ.
func TestDeliberateDispositionChangesCandidateHash(t *testing.T) {
	changed := "=== SYNDIC ANSWER ===\nthe answer\n=== SYNDIC DISPOSITION ===\na different disposition"
	hashOf := func(env string) string {
		h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
			"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(env)},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		})
		wantEnd(t, h, submitDeliberateRounds(t, h, 0), engine.StateApproved, "all_approved")
		return h.Adapters["reviewer"].Calls()[2].Request.Envelope.CandidateHash
	}
	if hashOf(deliberateEnvelope) == hashOf(changed) {
		t.Fatal("a changed disposition leaves the candidate hash unchanged")
	}
}

func submitDeliberateRounds(t *testing.T, h *enginetest.Harness, rounds int) string {
	t.Helper()
	name := "deliberate"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, MaxRounds: &rounds})
	if err != nil {
		t.Fatal(err)
	}
	return reply.TurnID
}
