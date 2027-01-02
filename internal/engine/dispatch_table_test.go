package engine_test

import (
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The tests here open two turns at once through the registry, as
// stop_turns_test.go does: each sets engine.max_open_turns in its own roster,
// admits by it through AdmitRosterTurns and scripts each turn's requests
// separately, so none depends on which turn's request the engine sends
// first.

// participantStatesAfter is every participant_state of the participant
// journaled after the first event of kind that passes match, in order.
func participantStatesAfter(h *enginetest.Harness, participant, kind string, match func(enginetest.Event) bool) []string {
	var states []string
	after := false
	for _, ev := range h.Events() {
		if !after {
			if ev.Kind == kind && match(ev) {
				after = true
			}
			continue
		}
		if p, ok := ev.Payload.(*wire.EvParticipantState); ok && p.Participant == participant {
			states = append(states, p.State)
		}
	}
	return states
}

// lastParticipantState is the participant's last journaled state.
func lastParticipantState(h *enginetest.Harness, participant string) string {
	last := ""
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvParticipantState); ok && p.Participant == participant {
			last = p.State
		}
	}
	return last
}

// turnStateEvent matches the turn_state event that puts turnID in state.
func turnStateEvent(turnID, state string) func(enginetest.Event) bool {
	return func(ev enginetest.Event) bool {
		p, ok := ev.Payload.(*wire.EvTurnState)
		return ok && p.TurnID == turnID && p.State == state
	}
}

// dispatchesOf is the engine's recorded dispatches of the participant.
func dispatchesOf(h *enginetest.Harness, participant string) []engine.DispatchRecord {
	var out []engine.DispatchRecord
	for _, d := range h.Engine.Dispatches() {
		if d.Participant == participant {
			out = append(out, d)
		}
	}
	return out
}

// A turn ends while the same participant is queued for another turn: the
// other's queued dispatch is still sent (v17 delta, section 9). With one
// reviewer slot, A's review holds it and B's review queues behind it.
// Cancelling A ends A's review, whose cancellation is confirmed while its
// request is still out; B's dispatch stays recorded, queued for B, and r1 is
// reported queued, never idle, until A's request returns and B's review takes
// the slot. B is approved by it.
func TestTurnEndLeavesAnotherTurnsQueuedDispatchToBeSent(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	h := enginetest.New(t, twoTurnRoster("1"), nil, twoTurnScripts()...)
	var launches atomic.Int32
	h.Engine.SetBeforeStartHook(func(participant string) {
		if participant == "r1" {
			launches.Add(1)
		}
	})
	releaseA := h.HoldTurn("r1", "mark-A")
	a := submitNamed(t, h, "a", "mark-A")
	waitFor(t, "A's review in flight", func() bool { return len(attemptsOf(h, a, "r1")) == 1 })
	reviewA := attemptsOf(h, a, "r1")[0]
	queuedBefore := countParticipantState(h, "r1", engine.ParticipantQueued)
	b := submitNamed(t, h, "b", "mark-B")
	waitFor(t, "B's review queued behind A's", func() bool {
		return countParticipantState(h, "r1", engine.ParticipantQueued) > queuedBefore
	})
	waitFor(t, "B's dispatch recorded", func() bool {
		return slices.ContainsFunc(dispatchesOf(h, "r1"), func(d engine.DispatchRecord) bool { return d.TurnID == b && d.Queued })
	})
	recs := dispatchesOf(h, "r1")
	if len(recs) != 2 {
		t.Fatalf("r1 dispatches = %+v, want A's running and B's queued", recs)
	}
	if recs[0].TurnID != a || !recs[0].Running || recs[0].AttemptID != reviewA || recs[0].Phase != "review" {
		t.Fatalf("A's dispatch = %+v, want running review %s", recs[0], reviewA)
	}
	if recs[1].TurnID != b || !recs[1].Queued || recs[1].AttemptID != "" || recs[1].Phase != "review" {
		t.Fatalf("B's dispatch = %+v, want queued review of %s", recs[1], b)
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("r1 launches = %d before the cancel, want A's alone", n)
	}

	if err := h.Engine.Cancel(a); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, a, engine.StateCancelled, "cancelled")
	waitFor(t, "A's review cancelled", func() bool { return slices.Contains(h.Adapters["r1"].CancelCalls(), reviewA) })
	// B's dispatch survives A's end, queued, and r1 is reported by it once
	// the cancellation is confirmed.
	if got := dispatchesOf(h, "r1"); len(got) != 2 || got[1].TurnID != b || !got[1].Queued {
		t.Fatalf("r1 dispatches after A's end = %+v, want B's still queued", got)
	}
	waitParticipantState(t, h, "r1", engine.ParticipantQueued)
	waitFor(t, "r1 reported queued for B", func() bool { return lastParticipantState(h, "r1") == engine.ParticipantQueued })
	if n := launches.Load(); n != 1 {
		t.Fatalf("r1 launches = %d while A's request is out, want 1: the slot is still held", n)
	}

	releaseA()
	wantEnd(t, h, b, engine.StateApproved, "all_approved")
	if ids := attemptsOf(h, b, "r1"); len(ids) != 1 {
		t.Fatalf("B's review attempts = %v, want one", ids)
	}
	if n := launches.Load(); n != 2 {
		t.Fatalf("r1 launches = %d, want B's to follow A's", n)
	}
	states := participantStatesAfter(h, "r1", wire.EventKindTurnState, turnStateEvent(a, engine.StateCancelled))
	if i := slices.Index(states, engine.ParticipantRunning); i < 0 || slices.Contains(states[:i], engine.ParticipantIdle) {
		t.Fatalf("r1 states after A's end = %v, want no idle before B's review runs", states)
	}
	if got := lastParticipantState(h, "r1"); got != engine.ParticipantIdle {
		t.Fatalf("r1's last state = %q, want idle", got)
	}
	if got := dispatchesOf(h, "r1"); len(got) != 0 {
		t.Fatalf("r1 dispatches after both turns = %+v, want none", got)
	}
	if n := h.Engine.Inflight("r1"); n != 0 {
		t.Fatalf("r1 holds %d slots, want 0", n)
	}
}

// A participant may have more than one dispatch running when its pool has
// the slots (deliverable 5): with two reviewer slots, r1 reviews A and B at
// once, each with its own record found by its attempt. Completing A's leaves
// B's running and recorded, and r1 reported running; completing B's takes
// r1 to idle.
func TestOneParticipantRunsInTwoTurnsAtOnce(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	h := enginetest.New(t, twoTurnRoster("2"), nil, twoTurnScripts()...)
	releaseA := h.HoldTurn("r1", "mark-A")
	releaseB := h.HoldTurn("r1", "mark-B")
	a := submitNamed(t, h, "a", "mark-A")
	waitFor(t, "A's review in flight", func() bool { return len(attemptsOf(h, a, "r1")) == 1 })
	b := submitNamed(t, h, "b", "mark-B")
	waitFor(t, "B's review in flight", func() bool { return len(attemptsOf(h, b, "r1")) == 1 })
	reviewA, reviewB := attemptsOf(h, a, "r1")[0], attemptsOf(h, b, "r1")[0]

	if n := h.Engine.Inflight("r1"); n != 2 {
		t.Fatalf("r1 holds %d slots, want 2", n)
	}
	for _, want := range []struct{ turn, attempt string }{{a, reviewA}, {b, reviewB}} {
		d, ok := h.Engine.DispatchOf(want.attempt)
		if !ok || d.TurnID != want.turn || !d.Running || d.Queued || d.Phase != "review" {
			t.Fatalf("dispatch of %s = %+v, %v; want running review of %s", want.attempt, d, ok, want.turn)
		}
	}
	if got := participantState(t, h, "r1"); got != engine.ParticipantRunning {
		t.Fatalf("r1 = %q, want running", got)
	}

	releaseA()
	wantEnd(t, h, a, engine.StateApproved, "all_approved")
	waitFor(t, "A's slot given back", func() bool { return h.Engine.Inflight("r1") == 1 })
	if _, ok := h.Engine.DispatchOf(reviewA); ok {
		t.Fatal("A's dispatch is still recorded after its release")
	}
	if d, ok := h.Engine.DispatchOf(reviewB); !ok || !d.Running || d.TurnID != b {
		t.Fatalf("B's dispatch after A's end = %+v, %v; want it running for %s", d, ok, b)
	}
	if got := participantState(t, h, "r1"); got != engine.ParticipantRunning {
		t.Fatalf("r1 after A's end = %q, want running for B", got)
	}
	if got := lastParticipantState(h, "r1"); got != engine.ParticipantRunning {
		t.Fatalf("r1's last state after A's end = %q, want running", got)
	}
	if got := h.TurnStates(b); slices.Contains(got, engine.StateApproved) {
		t.Fatalf("B ended with A: %v", got)
	}

	releaseB()
	wantEnd(t, h, b, engine.StateApproved, "all_approved")
	waitFor(t, "B's slot given back", func() bool { return h.Engine.Inflight("r1") == 0 })
	waitParticipantState(t, h, "r1", engine.ParticipantIdle)
	if got := lastParticipantState(h, "r1"); got != engine.ParticipantIdle {
		t.Fatalf("r1's last state = %q, want idle", got)
	}
	if got := h.Engine.Dispatches(); len(got) != 0 {
		t.Fatalf("dispatches after both turns = %+v, want none", got)
	}
}

// A retry queued for a slot behind a held one keeps its attempt's record
// through the grant. When a check before its send ends it (here the turn's
// budget, exhausted while it waited), the record is released with the slot:
// the participant holds no slot and is reported idle, not left queued.
func TestRetryGrantedThenEndedLeavesNoDispatch(t *testing.T) {
	roster := twoScopeReviewers()
	scripts := approvers("r1", "r2")
	scripts["r1"] = []fake.Step{throttledAfter(5000), approveStep()}
	h := enginetest.New(t, roster, scripts, enginetest.WithRand(constReader(0)))
	releaseR2 := h.Hold("r2")
	turnID := submitReview(t, h, "s1")
	awaitWaits(t, h, 1)
	awaitEvents(t, h, wire.EventKindAttemptBegun, 3) // the author, r1 and r2
	id := attemptsOf(h, turnID, "r1")[0]
	queuedBefore := countParticipantState(h, "r1", engine.ParticipantQueued)
	h.Clock.Advance(5 * time.Second) // the retry queues behind r2, which holds the slot
	waitFor(t, "the retry to queue", func() bool {
		return countParticipantState(h, "r1", engine.ParticipantQueued) > queuedBefore
	})
	if d, ok := h.Engine.DispatchOf(id); !ok || !d.Queued || d.TurnID != turnID || d.Phase != "review" {
		t.Fatalf("the retry's dispatch = %+v, %v; want it queued for %s with its attempt", d, ok, turnID)
	}

	// The turn's budget is exhausted before the retry is granted its slot.
	err := h.Store.Tx(func(tx *journal.Tx) error {
		turn, err := tx.GetTurn(turnID)
		if err != nil {
			return err
		}
		rec := map[string]any{}
		if len(turn.BudgetJSON) > 0 {
			if err := json.Unmarshal(turn.BudgetJSON, &rec); err != nil {
				return err
			}
		}
		rec["limit"], rec["charged"], rec["exhausted"] = 100, 200, true
		data, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		return tx.SetTurnBudget(turnID, data)
	})
	if err != nil {
		t.Fatal(err)
	}
	releaseR2()
	wantEnd(t, h, turnID, engine.StateIncomplete, "budget:turn")
	if n := len(h.Adapters["r1"].Calls()); n != 1 {
		t.Fatalf("r1 calls = %d, want 1: the retry was never sent", n)
	}
	waitFor(t, "r1's slot given back", func() bool { return h.Engine.Inflight("r1") == 0 })
	waitFor(t, "r1 reported at rest", func() bool { return lastParticipantState(h, "r1") == engine.ParticipantIdle })
	if _, ok := h.Engine.DispatchOf(id); ok {
		t.Fatal("the ended retry's dispatch is still recorded")
	}
	waitFor(t, "every dispatch released", func() bool { return len(h.Engine.Dispatches()) == 0 })
	if got := participantState(t, h, "r1"); got != engine.ParticipantIdle {
		t.Fatalf("r1 = %q, want idle", got)
	}
}
