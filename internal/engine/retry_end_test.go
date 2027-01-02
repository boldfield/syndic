package engine_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// hasUnknown reports whether an attempt_unknown event names the attempt.
func hasUnknown(h *enginetest.Harness, attemptID string) bool {
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvAttemptUnknown); ok && p.AttemptID == attemptID {
			return true
		}
	}
	return false
}

// Cancelling a turn while an attempt is waiting ends the attempt at once with
// its last transport status: no hold, no dispatch row for a retry, and the
// retry is never sent.
func TestCancelWhileWaitingOpensNoHold(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(5000), enginetest.Reply("never asked")}},
		enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateCancelled, "cancelled")
	// Ended in the cancelling Tx itself, not eventually.
	a := attemptRow(t, h, reply.TurnID)
	if a.State != "completed" || a.Status == nil || *a.Status != "error" || a.TransportStatus == nil || *a.TransportStatus != "http_429" {
		t.Fatalf("attempt status %v transport_status %v", a.Status, a.TransportStatus)
	}
	if _, found := getHold(t, h, a.ID); found {
		t.Fatal("a waiting attempt opened a hold")
	}
	if hasUnknown(h, a.ID) {
		t.Fatal("a waiting attempt was marked unknown")
	}
	if n := dispatchRows(t, h, a.ID); n != 1 {
		t.Fatalf("%d dispatch rows, want 1", n)
	}
	h.Clock.Advance(10 * time.Second)
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d, want 1", n)
	}
}

// Cancelling a turn while an attempt is in flight opens a hold for it.
func TestCancelInFlightOpensAHold(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("late")}})
	h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateCancelled, "cancelled")
	a := attemptRow(t, h, reply.TurnID)
	if _, found := getHold(t, h, a.ID); !found {
		t.Fatal("an in-flight attempt opened no hold")
	}
}

// A retry queued for a pool slot when its attempt's deadline passes ends the
// turn with v4's deadline reason, is never sent and opens no hold.
func TestRetryQueuedDeadlinePassed(t *testing.T) {
	roster := twoScopeReviewers()
	scripts := approvers("r1", "r2")
	scripts["r1"] = []fake.Step{throttledAfter(5000), approveStep()}
	h := enginetest.New(t, roster, scripts, enginetest.WithRand(constReader(0)))
	h.Hold("r2")
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	awaitEvents(t, h, wire.EventKindAttemptBegun, 3) // the author, r1 and r2
	id := attemptsOf(h, reply.TurnID, "r1")[0]
	h.Clock.Advance(5 * time.Second) // the retry queues behind r2, which holds the slot
	h.Clock.Advance(296 * time.Second)
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "deadline:attempt:"+id)
	if n := len(h.Adapters["r1"].Calls()); n != 1 {
		t.Fatalf("r1 calls = %d, want 1", n)
	}
	if n := dispatchRows(t, h, id); n != 1 {
		t.Fatalf("%d dispatch rows, want 1", n)
	}
	if _, found := getHold(t, h, id); found {
		t.Fatal("a waiting attempt opened a hold")
	}
}

// An engine stopped while an attempt waits restarts with the attempt ended,
// no hold and no unknown mark; one stopped while an attempt is in flight
// restarts as v4 has it.
func TestRestartWaitingAndInFlight(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(60000), enginetest.Reply("never asked")}},
			enginetest.WithRand(constReader(0)))
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		awaitWaits(t, h, 1)
		a := attemptRow(t, h, reply.TurnID)
		s := restart(t, h, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("never asked")}})
		wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "engine_restart")
		got := getAttempt(t, h, a.ID)
		if got.State != "completed" || got.Status == nil || *got.Status != "error" || got.TransportStatus == nil || *got.TransportStatus != "http_429" {
			t.Fatalf("attempt = state %q status %v transport_status %v", got.State, got.Status, got.TransportStatus)
		}
		if _, found := getHold(t, h, a.ID); found {
			t.Fatal("a waiting attempt opened a hold at restart")
		}
		if hasUnknown(h, a.ID) {
			t.Fatal("a waiting attempt was marked unknown at restart")
		}
		s.noCalls(t)
		if started := lastStarted(t, h); started.RecoveredAttempts != 0 || len(started.UncertainCapacity) != 0 {
			t.Fatalf("engine_started = %+v", started)
		}
	})
	t.Run("in flight", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}}}, enginetest.ClockStart(farFuture))
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		awaitEvents(t, h, wire.EventKindAttemptBegun, 1)
		a := attemptRow(t, h, reply.TurnID)
		restart(t, h, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("never asked")}})
		wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "engine_restart")
		if got := getAttempt(t, h, a.ID); got.State != "unknown" {
			t.Fatalf("attempt state = %q", got.State)
		}
		if _, found := getHold(t, h, a.ID); !found {
			t.Fatal("an in-flight attempt opened no hold at restart")
		}
		if !hasUnknown(h, a.ID) {
			t.Fatal("an in-flight attempt was not marked unknown")
		}
	})
}

// presendRun submits a solo turn whose author is throttled for 5 s, runs act
// in the hook between the retry's slot grant and its send, then advances the
// clock past the wait. The hook acts only once that advance has returned, so
// a clock move made in act is not overwritten by it. It returns the turn and
// its attempt.
func presendRun(t *testing.T, act func(h *enginetest.Harness, turnID, attemptID string)) (*enginetest.Harness, string, *journal.AttemptRow) {
	t.Helper()
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(5000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	var turnID string
	advanced := make(chan struct{})
	h.Engine.SetBeforeSendHook(func(id string) {
		<-advanced
		act(h, turnID, id)
	})
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	turnID = reply.TurnID
	awaitWaits(t, h, 1)
	h.Clock.Advance(5 * time.Second)
	close(advanced)
	return h, turnID, attemptRow(t, h, turnID)
}

// wantNotSent checks the attempt ended with its last transport status, no
// retry dispatch row and no hold, and was never sent again.
func wantNotSent(t *testing.T, h *enginetest.Harness, a *journal.AttemptRow) {
	t.Helper()
	got := getAttempt(t, h, a.ID)
	if got.State != "completed" || got.Status == nil || *got.Status != "error" || got.TransportStatus == nil || *got.TransportStatus != "http_429" {
		t.Fatalf("attempt = state %q status %v transport_status %v", got.State, got.Status, got.TransportStatus)
	}
	if n := dispatchRows(t, h, a.ID); n != 1 {
		t.Fatalf("%d dispatch rows, want 1", n)
	}
	if _, found := getHold(t, h, a.ID); found {
		t.Fatal("a waiting attempt opened a hold")
	}
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d, want 1", n)
	}
}

// A turn that closed between the slot grant and the send: the pre-send checks
// find it closed, the attempt ends, nothing is sent and no hold opens.
func TestPresendTurnClosed(t *testing.T) {
	h, turnID, a := presendRun(t, func(h *enginetest.Harness, turnID, _ string) {
		if err := h.Engine.Cancel(turnID); err != nil {
			t.Error(err)
		}
	})
	wantEnd(t, h, turnID, engine.StateCancelled, "cancelled")
	wantNotSent(t, h, a)
}

// An attempt cancelled while its turn is still open ends in the pre-send
// check's own Tx, and its turn stays open.
func TestPresendAttemptCancelled(t *testing.T) {
	h, turnID, a := presendRun(t, func(h *enginetest.Harness, _, id string) { h.Engine.MarkCancelled(id) })
	wantEndedTurnOpen(t, h, turnID, a)
}

// wantEndedTurnOpen checks an attempt the pre-send checks ended while its
// turn stayed open: once its result is handled and its slot given back, it
// was not sent and the turn is still open. It then cancels the turn, which
// still ends as a cancel.
func wantEndedTurnOpen(t *testing.T, h *enginetest.Harness, turnID string, a *journal.AttemptRow) {
	t.Helper()
	waitFor(t, "attempt ended", func() bool { return getAttempt(t, h, a.ID).State == "completed" })
	waitFor(t, "slot given back", func() bool { return h.Engine.Inflight("author") == 0 })
	wantNotSent(t, h, a)
	row, err := h.Store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.TerminalState != "" {
		t.Fatalf("turn ended %q %q, want open", row.TerminalState, row.TerminalReason)
	}
	if err := h.Engine.Cancel(turnID); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, turnID, engine.StateCancelled, "cancelled")
}

// A passed turn deadline ends the turn deadline:turn; a passed attempt
// deadline ends it deadline:attempt:<id>. The clock jumps without firing the
// scheduler's timers, so it is the pre-send check that decides.
func TestPresendDeadlines(t *testing.T) {
	for _, tc := range []struct {
		name string
		jump time.Duration
		want func(id string) string
	}{
		{"turn", 1000 * time.Second, func(string) string { return "deadline:turn" }},
		{"attempt", 301 * time.Second, func(id string) string { return "deadline:attempt:" + id }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, turnID, a := presendRun(t, func(h *enginetest.Harness, _, _ string) { h.Clock.Jump(tc.jump) })
			wantEnd(t, h, turnID, engine.StateIncomplete, tc.want(a.ID))
			wantNotSent(t, h, a)
		})
	}
}

// A slot the pool does not admit leaves the attempt queued with its slot
// given back; it is sent once a slot frees.
func TestPresendPoolRefusalRequeues(t *testing.T) {
	var once sync.Once
	h, turnID, a := presendRun(t, func(h *enginetest.Harness, _, _ string) {
		once.Do(func() { h.Engine.TakeSlot("author") })
	})
	waitFor(t, "author queued", func() bool {
		n := 0
		for _, ev := range h.Events() {
			if p, ok := ev.Payload.(*wire.EvParticipantState); ok && p.Participant == "author" && p.State == "queued" {
				n++
			}
		}
		return n >= 1
	})
	if n := authorCalls(h); n != 1 {
		t.Fatalf("calls = %d, want 1 while refused", n)
	}
	h.Engine.ReleaseSlot("author")
	wantEnd(t, h, turnID, engine.StateSoloComplete, "solo_ok")
	if n := dispatchRows(t, h, a.ID); n != 2 {
		t.Fatalf("%d dispatch rows, want 2", n)
	}
}

// A turn whose budget was exhausted by another attempt's settlement while the
// retry waited ends incomplete budget:turn in the pre-send Tx, with the budget
// event, no retry dispatch row and no hold. The context refusal of that check
// cannot be reached here: the retry carries the messages and the output bound
// of the first send, which the dispatch already admitted.
func TestPresendBudgetExhausted(t *testing.T) {
	h, turnID, a := presendRun(t, func(h *enginetest.Harness, turnID, _ string) {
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
			t.Error(err)
		}
	})
	wantEnd(t, h, turnID, engine.StateIncomplete, "budget:turn")
	wantNotSent(t, h, a)
	found := false
	for _, ev := range h.Events() {
		if ev.TurnID == turnID && ev.Kind == wire.EventKindBudget {
			found = true
		}
	}
	if !found {
		t.Fatal("no budget event")
	}
}

// An orderly Stop while an attempt waits ends it before Stop returns, with its
// last transport status, no hold, no unknown mark and no retry.
func TestStopWhileWaiting(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(60000), enginetest.Reply("never asked")}},
		enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	a := attemptRow(t, h, reply.TurnID)
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantNotSent(t, h, a)
	if hasUnknown(h, a.ID) {
		t.Fatal("a waiting attempt was marked unknown")
	}
}

// A turn closed by its own deadline timer, not by Cancel, between the slot
// grant and the send: the pre-send checks find it closed and nothing is sent.
func TestPresendTurnClosedByTimer(t *testing.T) {
	h, turnID, a := presendRun(t, func(h *enginetest.Harness, _, _ string) { h.Clock.Advance(1000 * time.Second) })
	wantEnd(t, h, turnID, engine.StateIncomplete, "deadline:attempt:"+a.ID)
	wantNotSent(t, h, a)
}

// An attempt whose epoch was superseded between the slot grant and the send
// ends in the pre-send Tx with no dispatch row and no hold, as a superseded
// attempt: the turn of the current epoch stays open.
func TestPresendEpochSuperseded(t *testing.T) {
	h, turnID, a := presendRun(t, func(h *enginetest.Harness, turnID, _ string) {
		err := h.Store.Tx(func(tx *journal.Tx) error {
			_, err := tx.BumpEpoch(turnID)
			return err
		})
		if err != nil {
			t.Error(err)
		}
	})
	wantEndedTurnOpen(t, h, turnID, a)
}

// A retry queued behind a held slot keeps its dispatch record when the queue
// grants it, so a pre-send check that ends it gives the slot back and leaves
// no record of it in the table.
func TestRetryGrantedThenEndedLeavesNoDispatch(t *testing.T) {
	roster := twoScopeReviewers()
	scripts := approvers("r1", "r2")
	scripts["r1"] = []fake.Step{throttledAfter(5000), approveStep()}
	h := enginetest.New(t, roster, scripts, enginetest.WithRand(constReader(0)))
	release := h.Hold("r2")
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"})
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	awaitEvents(t, h, wire.EventKindAttemptBegun, 3) // the author, r1 and r2
	h.Clock.Advance(5 * time.Second)                 // the retry queues behind r2
	waitFor(t, "retry queued", func() bool { return h.Engine.QueuedAny("r1") })
	err = h.Store.Tx(func(tx *journal.Tx) error {
		return tx.SetTurnBudget(reply.TurnID, []byte(`{"limit":100,"charged":200,"exhausted":true}`))
	})
	if err != nil {
		t.Fatal(err)
	}
	release()
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "budget:turn")
	waitFor(t, "slots given back", func() bool { return h.Engine.Inflight("r1") == 0 && h.Engine.Inflight("r2") == 0 })
	// The retry left its slot without a send: r1, reported queued for it,
	// is reported at rest.
	if states := stateEvents(h, "r1"); len(states) == 0 || states[len(states)-1] != engine.ParticipantIdle {
		t.Fatalf("r1 state events %v, want the last idle", states)
	}
	if st := participantState(t, h, "r1"); st != engine.ParticipantIdle {
		t.Fatalf("r1 is %s, want idle", st)
	}
}
