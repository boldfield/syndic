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
