package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// excusalRoster is two required reviewers, r1 on local and r2 on local2, with
// min_reviewers set to min (not set when zero).
func excusalRoster(min string) string {
	roster := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "default"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "default"}}, nil)
	if min == "" {
		return roster
	}
	return strings.Replace(roster, "required_reviewers = [\"r1\", \"r2\"]\n", "required_reviewers = [\"r1\", \"r2\"]\nmin_reviewers = "+min+"\n", 1)
}

func excusalReq() wire.SubmitRequest {
	return wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"}
}

func excusals(t *testing.T, h *enginetest.Harness, turnID string) []journal.Excusal {
	t.Helper()
	var out []journal.Excusal
	err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		out, err = tx.TurnExcusals(turnID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func reviewerCooldown(t *testing.T, h *enginetest.Harness, at time.Time, unbounded bool) {
	t.Helper()
	const key = "origin:http://localhost:11435|cred:"
	err := h.Store.Tx(func(tx *journal.Tx) error {
		return tx.RecordCooldown(journal.Cooldown{
			ScopeKey: key, Identity: key, Model: journal.WholeScopeModel,
			NotBefore: at, Unbounded: unbounded, Cause: "throttled", ObservedAt: h.Clock.Now().UTC(),
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// With min_reviewers absent a suspended reviewer ends the turn as v4 does.
func TestExcusalAbsentMinReviewersChangesNothing(t *testing.T) {
	h := enginetest.New(t, excusalRoster(""), approvers("r1", "r2"))
	suspendRow(t, h, "local2", "llama3", "quota")
	reply, err := h.Engine.Submit(excusalReq())
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "reviewer_failed:r1:suspended")
	if n := len(excusals(t, h, reply.TurnID)); n != 0 {
		t.Fatalf("%d excusals, want none", n)
	}
}

// A reviewer suspended before dispatch is excused, whatever the cause; the
// other approves and the turn is a reduced approval.
func TestExcusalSuspendedReviewerIsExcusedWhateverTheCause(t *testing.T) {
	for _, cause := range []string{"quota", "operator", "bad_response"} {
		h := enginetest.New(t, excusalRoster("1"), approvers("r1", "r2"))
		suspendRow(t, h, "local2", "llama3", cause)
		reply, err := h.Engine.Submit(excusalReq())
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "approved_reduced:r1")
		xs := excusals(t, h, reply.TurnID)
		if len(xs) != 1 || xs[0].Participant != "r1" || xs[0].Cause != "suspended:"+cause || xs[0].AttemptID != nil || xs[0].Round != 0 {
			t.Fatalf("excusals = %+v", xs)
		}
		if n := len(h.Adapters["r1"].Calls()); n != 0 {
			t.Fatalf("excused reviewer was called %d times", n)
		}
		if n := len(h.Adapters["r2"].Calls()); n != 1 {
			t.Fatalf("r2 calls = %d, want 1", n)
		}
		var found bool
		for _, ev := range h.Events() {
			if p, ok := ev.Payload.(*wire.EvReviewerExcused); ok && p.Participant == "r1" && p.Cause == "suspended:"+cause {
				found = true
			}
		}
		if !found {
			t.Fatal("no reviewer_excused event")
		}
	}
}

// A block from the remaining reviewer is a block.
func TestExcusalBlockFromTheRemainingReviewerStands(t *testing.T) {
	scripts := approvers("r1")
	scripts["r2"] = []fake.Step{blockStep("b1")}
	h := enginetest.New(t, excusalRoster("1"), scripts)
	suspendRow(t, h, "local2", "llama3", "operator")
	reply, err := h.Engine.Submit(excusalReq())
	if err != nil {
		t.Fatal(err)
	}
	row := waitEnded(t, h, reply.TurnID)
	if row.TerminalState == engine.StateApproved {
		t.Fatalf("turn ended %q %q past a block", row.TerminalState, row.TerminalReason)
	}
	if n := len(h.Adapters["r1"].Calls()); n != 0 {
		t.Fatalf("excused reviewer was called %d times", n)
	}
	if len(verdictRows(t, h, reply.TurnID)) == 0 || !strings.Contains(verdictRows(t, h, reply.TurnID)[0].Parsed, "block") {
		t.Fatal("the remaining reviewer's block was not recorded")
	}
}

// The floor ends the turn before any reviewer is dispatched.
func TestExcusalFloor(t *testing.T) {
	h := enginetest.New(t, excusalRoster("2"), approvers("r1", "r2"))
	// min_reviewers equal to the full set permits no excusal: v4's outcome.
	suspendRow(t, h, "local2", "llama3", "quota")
	reply, err := h.Engine.Submit(excusalReq())
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "reviewer_failed:r1:suspended")

	h = enginetest.New(t, excusalRoster("1"), approvers("r1", "r2"))
	suspendRow(t, h, "local2", "llama3", "quota")
	suspendRow(t, h, "local", "llama3", "quota")
	reply, err = h.Engine.Submit(excusalReq())
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "reviewers_unavailable:0/1")
	if len(h.Adapters["r1"].Calls())+len(h.Adapters["r2"].Calls()) != 0 {
		t.Fatal("a reviewer was dispatched")
	}
	if n := len(excusals(t, h, reply.TurnID)); n != 2 {
		t.Fatalf("%d excusals, want 2", n)
	}
}

// A cooldown that ends after the turn's deadline, or is unbounded, excuses;
// one that ends before it does not, and the attempt waits.
func TestExcusalCooldown(t *testing.T) {
	cases := []struct {
		name      string
		after     time.Duration
		unbounded bool
		excused   bool
	}{
		{"unbounded", time.Hour, true, true},
		{"after the deadline", 2 * time.Hour, false, true},
		{"before the deadline", 10 * time.Second, false, false},
	}
	for _, c := range cases {
		h := enginetest.New(t, excusalRoster("1"), approvers("r1", "r2"))
		reviewerCooldown(t, h, h.Clock.Now().UTC().Add(c.after), c.unbounded)
		reply, err := h.Engine.Submit(excusalReq())
		if err != nil {
			t.Fatal(err)
		}
		if !c.excused {
			waitFor(t, c.name+": r2 sent", func() bool { return len(h.Adapters["r2"].Calls()) == 1 })
			if n := len(h.Adapters["r1"].Calls()); n != 0 {
				t.Fatalf("%s: r1 sent %d before its cooldown ended", c.name, n)
			}
			if n := len(excusals(t, h, reply.TurnID)); n != 0 {
				t.Fatalf("%s: %d excusals", c.name, n)
			}
			h.Clock.Advance(c.after + time.Second)
			waitFor(t, c.name+": r1 sent after its cooldown", func() bool { return len(h.Adapters["r1"].Calls()) == 1 })
			wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
			continue
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "approved_reduced:r1")
		xs := excusals(t, h, reply.TurnID)
		if len(xs) != 1 || xs[0].Cause != "cooldown" {
			t.Fatalf("%s: excusals = %+v", c.name, xs)
		}
	}
}

// A60, engine half: turn_state and the reply's source carry excused, read from
// turn_excusals, in round and then roster order.
func TestExcusalTurnStateCarriesExcused(t *testing.T) {
	h := enginetest.New(t, excusalRoster("1"), approvers("r1", "r2"))
	suspendRow(t, h, "local2", "llama3", "quota")
	reply, err := h.Engine.Submit(excusalReq())
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "approved_reduced:r1")
	want := wire.Excusal{Participant: "r1", Cause: "suspended:quota", Round: 0}
	var got []wire.Excusal
	err = h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		got, err = engine.ExcusalsWire(tx, reply.TurnID)
		return err
	})
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("excused = %+v, %v", got, err)
	}
	var final *wire.EvTurnState
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvTurnState); ok && p.TurnID == reply.TurnID && p.State == engine.StateApproved {
			final = p
		}
	}
	if final == nil || len(final.Excused) != 1 || final.Excused[0] != want {
		t.Fatalf("approved turn_state = %+v", final)
	}
}

// A member in trial is not excused, even with a cooldown that would excuse it.
func TestExcusalTrialBeatsCooldown(t *testing.T) {
	for _, unbounded := range []bool{true, false} {
		h := enginetest.New(t, excusalRoster("1"), approvers("r1", "r2"))
		err := h.Store.Tx(func(tx *journal.Tx) error {
			now := h.Clock.Now().UTC()
			_, err := tx.SetHealthState("local2", "llama3", journal.HealthTrial, "throttled", now, 30*time.Second, now)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		reviewerCooldown(t, h, h.Clock.Now().UTC().Add(2*time.Hour), unbounded)
		reply, err := h.Engine.Submit(excusalReq())
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "r2 sent", func() bool { return len(h.Adapters["r2"].Calls()) == 1 })
		if n := len(excusals(t, h, reply.TurnID)); n != 0 {
			t.Fatalf("unbounded=%v: %d excusals, want none", unbounded, n)
		}
	}
}

// A human override of a reduced turn still shows who was excused.
func TestExcusalOverriddenTurnStateCarriesExcused(t *testing.T) {
	scripts := approvers("r1")
	scripts["r2"] = []fake.Step{blockStep("b1")}
	h := enginetest.New(t, excusalRoster("1"), scripts)
	suspendRow(t, h, "local2", "llama3", "quota")
	reply, err := h.Engine.Submit(excusalReq())
	if err != nil {
		t.Fatal(err)
	}
	row := waitEnded(t, h, reply.TurnID)
	if row.TerminalState != engine.StateIncomplete {
		t.Fatalf("turn ended %q, want incomplete", row.TerminalState)
	}
	if err := h.Engine.Override(reply.TurnID, "go ahead"); err != nil {
		t.Fatal(err)
	}
	want := wire.Excusal{Participant: "r1", Cause: "suspended:quota", Round: 0}
	var last *wire.EvTurnState
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvTurnState); ok && p.TurnID == reply.TurnID && p.State == engine.StateOverridden {
			last = p
		}
	}
	if last == nil || len(last.Excused) != 1 || last.Excused[0] != want {
		t.Fatalf("overridden turn_state = %+v", last)
	}
}
