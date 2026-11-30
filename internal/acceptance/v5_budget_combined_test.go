package acceptance

import (
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Revision rounds, tool attempts and referee decisions share the one turn
// budget (v5 delta, section 7, Budget). One turn here does all three: the
// author's tool step reads a file and puts a search to the referee, a reviewer
// blocks, and the author revises. Sweeping the limit upward from the first
// projection, a turn that ends budget:turn has by then spent the budget on a
// tool step, a referee decision and a revision dispatch together, and the
// dispatch that did not fit was not sent: every request the adapters received
// has an attempt in the journal, and the budget never holds more than the limit.
func TestBudget_RevisionToolAndRefereeShareOneTurnBudget(t *testing.T) {
	t.Parallel()
	heavy := func(step fake.Step) fake.Step {
		step.Usage = &transport.Usage{Prompt: 4000, Completion: 100}
		return step
	}
	scripts := func() map[string][]fake.Step {
		return map[string][]fake.Step{
			"author": tlAcks(
				heavy(tlStep("", tlRead("r1", "notes.txt"), refSearch("c1", "go testing"))),
				refAllow(),
				heavy(enginetest.Reply(revAnswer)),
				heavy(enginetest.Reply(revRevised)),
			),
			"reviewer": revAcks(heavy(revBlock0("b1", "the answer is wrong")), revV2(1, "approve", "", "", "b1 withdrawn")),
		}
	}
	roster := func(limit int) string {
		r := strings.Replace(refRoster(""), "max_rounds = 0", "max_rounds = 2\nmax_rounds_ceiling = 3", 1)
		return refBudgets(r, "turn_max_estimated_tokens = "+strconv.Itoa(limit))
	}

	roomy := newRefRig(t, roster(1000000), scripts())
	roomyTurn := roomy.refSubmit(t, "refreview", refWorkspace(t))
	state, reason := roomy.refEnd(t, roomyTurn)
	refWantEnd(t, state, reason, engine.StateApproved, "all_approved")
	full := len(roomy.refRequests())
	if full != 1 || len(refDecisions(t, roomy.suite)) != 1 {
		t.Fatalf("roomy turn: %d referee requests, %d decisions, want one of each", full, len(refDecisions(t, roomy.suite)))
	}
	fullAuthor := len(roomy.Adapters["author"].Calls())
	if fullAuthor < 3 {
		t.Fatalf("roomy turn: %d author requests, want the tool step, the draft and the revision", fullAuthor)
	}
	first := refBudgetOf(t, roomy.suite, roomyTurn).Projected

	step := 500
	if testing.Short() {
		step = 2000
	}
	var together int
	for limit := first; ; limit += step {
		if limit > first+60000 {
			t.Fatal("no limit in the sweep let the whole turn through")
		}
		r := newRefRig(t, roster(limit), scripts())
		turnID := r.refSubmit(t, "refreview", refWorkspace(t))
		state, reason := r.refEnd(t, turnID)
		b := refBudgetOf(t, r.suite, turnID)
		if b.Reserved+b.Charged > limit {
			t.Fatalf("limit %d: budget holds %d reserved and %d charged", limit, b.Reserved, b.Charged)
		}
		if reason == "all_approved" {
			break
		}
		if state != engine.StateIncomplete || reason != "budget:turn" {
			t.Fatalf("limit %d: turn ended %q %q, want incomplete budget:turn", limit, state, reason)
		}
		// Terminal deliveries still run: count requests first, then list attempts,
		// which are journaled before their request and never removed.
		sent := len(r.Adapters["author"].Calls()) + len(r.Adapters["reviewer"].Calls())
		attempts, err := r.Store.ListAttempts(turnID)
		if err != nil {
			t.Fatal(err)
		}
		if sent > len(attempts) {
			t.Fatalf("limit %d: %d requests sent for %d attempts, a dispatch that did not fit was sent", limit, sent, len(attempts))
		}
		var referee, review, author int
		for _, a := range attempts {
			switch a.Phase {
			case "referee":
				referee++
			case "review":
				review++
			case "author":
				author++
			}
		}
		// The tool step and the draft are two author attempts; a third is the
		// revision, which did not fit alongside them, the decision and the review.
		if referee == 1 && review == 1 && author == 2 && len(refDecisions(t, r.suite)) == 1 {
			together++
		}
	}
	if together == 0 {
		t.Fatal("no limit ended the turn at the revision after a tool step, a referee decision and a review had drawn on the budget")
	}
}
