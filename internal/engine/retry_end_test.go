package engine_test

import (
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

// awaitAttemptState waits for the turn's attempt to reach the state.
func awaitAttemptState(t *testing.T, h *enginetest.Harness, turnID, state string) *journal.AttemptRow {
	t.Helper()
	var a *journal.AttemptRow
	waitFor(t, "attempt "+state, func() bool {
		a = attemptRow(t, h, turnID)
		return a.State == state
	})
	return a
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
	a := awaitAttemptState(t, h, reply.TurnID, "completed")
	if a.Status == nil || *a.Status != "error" || a.TransportStatus == nil || *a.TransportStatus != "http_429" {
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
	roster := schedRoster("300s", "900s", []reviewer{{"r1", "p"}, {"r2", "p"}}, map[string]int{"p": 1}, "")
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
