package engine_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The tests here open two turns at once, which admission does not allow
// until CT-16: each sets engine.max_open_turns in its own roster and admits
// by it through AdmitRosterTurns, and scripts each turn's requests
// separately, so none depends on which turn's request the engine sends
// first.

// twoTurnRoster is reviewRoster for author and r1 with the engine admitting
// two open turns, stop_grace set to stopGrace, the author's pool wide enough
// for both turns' requests and an earlier turn's delivery at once, and the
// reviewers' pool of the given width.
func twoTurnRoster(reviewerSlots string) string {
	toml := reviewRoster("author", "r1")
	toml = strings.Replace(toml, "[pools.reviewers]\nconcurrency = 10\n", "[pools.reviewers]\nconcurrency = "+reviewerSlots+"\n", 1)
	return toml + "\n[pools.default]\nconcurrency = 10\n\n[engine]\nmax_open_turns = 2\nstop_grace = \"" + stopGrace.String() + "\"\n"
}

// twoTurnScripts answers the author of the turns named mark-A and mark-B and
// approves each in its review.
func twoTurnScripts() []enginetest.Option {
	return []enginetest.Option{
		enginetest.WithTurnScript("author", "mark-A", enginetest.Reply(authorText)),
		enginetest.WithTurnScript("author", "mark-B", enginetest.Reply(authorText)),
		enginetest.WithTurnScript("r1", "mark-A", approveStep()),
		enginetest.WithTurnScript("r1", "mark-B", approveStep()),
	}
}

// submitNamed submits the turn named name in a conversation of its own.
func submitNamed(t *testing.T, h *enginetest.Harness, id, name string) string {
	t.Helper()
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: "question " + name})
	if err != nil {
		t.Fatal(err)
	}
	return reply.TurnID
}

// twoHeldTurns opens mark-A and then mark-B, each with its review held in
// flight at r1, and returns their ids and their review attempts.
func twoHeldTurns(t *testing.T, h *enginetest.Harness) (a, b, reviewA, reviewB string) {
	t.Helper()
	h.HoldTurn("r1", "mark-A")
	h.HoldTurn("r1", "mark-B")
	a = submitNamed(t, h, "a", "mark-A")
	waitFor(t, "A's review in flight", func() bool { return len(attemptsOf(h, a, "r1")) == 1 })
	b = submitNamed(t, h, "b", "mark-B")
	waitFor(t, "B's review in flight", func() bool { return len(attemptsOf(h, b, "r1")) == 1 })
	return a, b, attemptsOf(h, a, "r1")[0], attemptsOf(h, b, "r1")[0]
}

// terminalOrder is the turns whose turn_state events report the given
// terminal state, in journal order.
func terminalOrder(h *enginetest.Harness, state string) []string {
	var ids []string
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvTurnState); ok && p.State == state {
			ids = append(ids, p.TurnID)
		}
	}
	return ids
}

// lastParticipantStateBefore is the last participant_state of the
// participant journaled before the first event of the kind.
func lastParticipantStateBefore(h *enginetest.Harness, participant, kind string) string {
	last := ""
	for _, ev := range h.Events() {
		if ev.Kind == kind {
			return last
		}
		if p, ok := ev.Payload.(*wire.EvParticipantState); ok && p.Participant == participant {
			last = p.State
		}
	}
	return last
}

// failTerminalOfWhen makes the terminal transaction of the turn whose id
// turnID holds fail once, the next time on is set.
func failTerminalOfWhen(h *enginetest.Harness, turnID *atomic.Value, on *atomic.Bool) {
	h.Engine.SetBeforeTerminalEmit(func(_ *journal.Tx, id, _ string) error {
		if want, _ := turnID.Load().(string); id == want && on.CompareAndSwap(true, false) {
			return errors.New("injected terminal failure")
		}
		return nil
	})
}

// failHoldWhen makes the next transaction that opens a capacity hold once on
// is set fail, by giving its capacity event a payload that cannot be
// marshalled. The fault is spent by that one transaction, so a silent retry
// of it would commit.
func failHoldWhen(h *enginetest.Harness, on *atomic.Bool) {
	h.Engine.SetPayloadHook(func(kind string, payload any) any {
		if p, ok := payload.(wire.EvCapacity); ok && p.State == "uncertain" && on.CompareAndSwap(true, false) {
			return unmarshalable{C: make(chan int)}
		}
		return payload
	})
}

// status lists every open turn in submission order, and Stop ends every
// open turn, in submission order, as incomplete with engine_stop: both
// terminals precede engine_stopping, both reviews in flight are cancelled
// and held, and the registry is empty afterwards.
func TestStopEndsEveryOpenTurnInSubmissionOrder(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	h := enginetest.New(t, twoTurnRoster("10"), nil, twoTurnScripts()...)
	a, b, reviewA, reviewB := twoHeldTurns(t, h)

	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st.TurnsOpen, []string{a, b}) {
		t.Fatalf("turns_open = %v, want [%s %s]", st.TurnsOpen, a, b)
	}

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantStopEnd(t, h, a, "engine_stop")
	wantStopEnd(t, h, b, "engine_stop")
	if got := terminalOrder(h, engine.StateIncomplete); !reflect.DeepEqual(got, []string{a, b}) {
		t.Fatalf("turns ended in order %v, want [%s %s]", got, a, b)
	}
	stopping := false
	for _, ev := range h.Events() {
		if ev.Kind == wire.EventKindEngineStopping {
			stopping = true
		}
		if p, ok := ev.Payload.(*wire.EvTurnState); ok && stopping && p.State == engine.StateIncomplete {
			t.Fatalf("turn %s ended after engine_stopping", p.TurnID)
		}
	}
	cancels := h.Adapters["r1"].CancelCalls()
	if !slices.Contains(cancels, reviewA) || !slices.Contains(cancels, reviewB) {
		t.Fatalf("Cancel calls %v, want both %s and %s", cancels, reviewA, reviewB)
	}
	for _, id := range []string{reviewA, reviewB} {
		if _, found := getHold(t, h, id); !found {
			t.Fatalf("no hold for the cancelled review %s", id)
		}
	}
	if ids := h.Engine.OpenRegistry(); len(ids) != 0 {
		t.Fatalf("registry after the stop = %v, want it empty", ids)
	}
}

// A Stop whose transaction fails at the second turn's terminal has ended
// nothing and changed nothing: neither turn nor the earlier turn's delivery
// in flight is ended, held or cancelled, and both turns stay in the
// registry. The retry ends both turns and cancels all three attempts.
func TestStopWhoseLaterTerminalFailsEndsNothing(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), {Kind: fake.StepKindHang}},
		"r1":     {approveStep(), ack()},
	}
	opts := append(twoTurnScripts(), enginetest.ClockStart(farFuture))
	h := enginetest.New(t, twoTurnRoster("10"), scripts, opts...)
	var failB atomic.Bool
	var turnB atomic.Value
	failTerminalOfWhen(h, &turnB, &failB)

	turn1 := submitReview(t, h, "s1")
	wantEnd(t, h, turn1, engine.StateApproved, "all_approved")
	waitFor(t, "author delivery in flight", func() bool { return len(deliveryCalls(h, "author")) == 1 })
	deliveryID := deliveryCalls(h, "author")[0].Envelope.AttemptID
	a, b, reviewA, reviewB := twoHeldTurns(t, h)
	turnB.Store(b)

	failB.Store(true)
	if err := h.Engine.Stop(context.Background()); !errors.Is(err, engine.ErrStopTerminal) {
		t.Fatalf("Stop = %v, want the terminal failure", err)
	}
	if failB.Load() {
		t.Fatal("the second turn's terminal was never written")
	}
	for _, id := range []string{a, b} {
		if row, err := h.Store.GetTurn(id); err != nil || row.TerminalState != "" {
			t.Fatalf("turn %s = %+v, %v; want it open", id, row, err)
		}
	}
	for _, id := range []string{reviewA, reviewB, deliveryID} {
		if _, found := getHold(t, h, id); found {
			t.Fatalf("attempt %s is held though the transaction failed", id)
		}
	}
	if calls := h.Adapters["r1"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("r1 Cancel called: %v", calls)
	}
	if calls := h.Adapters["author"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("author Cancel called: %v", calls)
	}
	if ids := h.Engine.OpenRegistry(); !reflect.DeepEqual(ids, []string{a, b}) {
		t.Fatalf("registry after the failed stop = %v, want [%s %s]", ids, a, b)
	}

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	wantStopEnd(t, h, a, "engine_stop")
	wantStopEnd(t, h, b, "engine_stop")
	if got := terminalOrder(h, engine.StateIncomplete); !reflect.DeepEqual(got, []string{a, b}) {
		t.Fatalf("turns ended in order %v, want [%s %s]", got, a, b)
	}
	cancels := h.Adapters["r1"].CancelCalls()
	if !slices.Contains(cancels, reviewA) || !slices.Contains(cancels, reviewB) {
		t.Fatalf("r1 Cancel calls %v, want both %s and %s", cancels, reviewA, reviewB)
	}
	if calls := h.Adapters["author"].CancelCalls(); !slices.Contains(calls, deliveryID) {
		t.Fatalf("author Cancel calls %v, want the delivery %s", calls, deliveryID)
	}
	for _, id := range []string{reviewA, reviewB, deliveryID} {
		if _, found := getHold(t, h, id); !found {
			t.Fatalf("no hold for the cancelled attempt %s", id)
		}
	}
	if row, err := h.Store.GetTurn(turn1); err != nil || row.TerminalState != engine.StateApproved {
		t.Fatalf("the earlier turn changed: %+v, %v", row, err)
	}
}

// With one reviewer slot, A's review is in flight and B's is queued behind
// it. Stop ends both: B's queued review never starts, and r1, whose
// cancellation the same transaction requested for A's review, is reported
// cancelling when B's queued dispatch is dropped, so the last state the
// journal gives it before engine_stopping is cancelling.
func TestStopReportsAQueuedReviewerCancellingForItsOtherTurn(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	h := enginetest.New(t, twoTurnRoster("1"), nil, twoTurnScripts()...)
	var launches atomic.Int32
	h.Engine.SetBeforeStartHook(func(participant string) {
		if participant == "r1" {
			launches.Add(1)
		}
	})
	h.HoldTurn("r1", "mark-A")
	a := submitNamed(t, h, "a", "mark-A")
	waitFor(t, "A's review in flight", func() bool { return len(attemptsOf(h, a, "r1")) == 1 })
	reviewA := attemptsOf(h, a, "r1")[0]
	queuedBefore := countParticipantState(h, "r1", engine.ParticipantQueued)
	b := submitNamed(t, h, "b", "mark-B")
	waitFor(t, "B's review queued behind A's", func() bool {
		return countParticipantState(h, "r1", engine.ParticipantQueued) > queuedBefore
	})
	if n := launches.Load(); n != 1 {
		t.Fatalf("r1 launches = %d before the stop, want A's alone", n)
	}

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantStopEnd(t, h, a, "engine_stop")
	wantStopEnd(t, h, b, "engine_stop")
	if n := launches.Load(); n != 1 {
		t.Fatalf("r1 launches = %d after the stop: B's queued review started", n)
	}
	if ids := attemptsOf(h, b, "r1"); len(ids) != 0 {
		t.Fatalf("B's review attempts %v, want none", ids)
	}
	if got := lastParticipantStateBefore(h, "r1", wire.EventKindEngineStopping); got != engine.ParticipantCancelling {
		t.Fatalf("r1's last state before engine_stopping = %q, want cancelling", got)
	}
	if calls := h.Adapters["r1"].CancelCalls(); !reflect.DeepEqual(calls, []string{reviewA}) {
		t.Fatalf("r1 Cancel calls %v, want [%s]", calls, reviewA)
	}
}

// A Stop with no turn open and a delivery in flight, whose transaction
// stopping the delivery does not commit, reports the failure and retries
// nothing on its own; an explicit retry stops the delivery.
func TestStopWhoseDeliveryStopFailsReportsIt(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	var fail atomic.Bool
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), {Kind: fake.StepKindHang}},
		"r1":     {approveStep(), ack()},
	}
	h := enginetest.New(t, reviewRoster("author", "r1"), scripts, enginetest.ClockStart(farFuture))
	failHoldWhen(h, &fail)
	turn1 := submitReview(t, h, "s1")
	wantEnd(t, h, turn1, engine.StateApproved, "all_approved")
	waitFor(t, "author delivery in flight", func() bool { return len(deliveryCalls(h, "author")) == 1 })
	deliveryID := deliveryCalls(h, "author")[0].Envelope.AttemptID

	fail.Store(true)
	if err := h.Engine.Stop(context.Background()); !errors.Is(err, engine.ErrStopTerminal) {
		t.Fatalf("Stop = %v, want the terminal failure", err)
	}
	if _, found := getHold(t, h, deliveryID); found {
		t.Fatal("the delivery is held though its transaction failed")
	}
	if calls := h.Adapters["author"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("Cancel called: %v", calls)
	}

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if calls := h.Adapters["author"].CancelCalls(); !slices.Contains(calls, deliveryID) {
		t.Fatalf("delivery %s got no Cancel: %v", deliveryID, calls)
	}
	if _, found := getHold(t, h, deliveryID); !found {
		t.Fatal("no hold for the cancelled delivery")
	}
}

// A Stop or forced reload that finds a turn the journal already has ended,
// as a later engine would have recovered it, takes it out of the registry
// and ends the rest without it. Turn A's review owns the trial of r1's row
// and turn B's review queues behind it. B's terminal write fails, so the
// first stop ends nothing; A is then recorded ended and its trial owner
// cleared. The second stop cleans A up and fails B's write again: after a
// Stop the engine is stopping, and A's cleanup starts nothing B queued;
// after a forced reload the engine keeps running, and B's queued review
// starts now that the trial is free. The third stop ends B.
func TestStopCleansUpARecoveredTurn(t *testing.T) {
	t.Run("stop", func(t *testing.T) {
		stopAfterARecoveredTurn(t, false, func(h *enginetest.Harness) error {
			return h.Engine.Stop(context.Background())
		})
	})
	t.Run("forced reload", func(t *testing.T) {
		stopAfterARecoveredTurn(t, true, func(h *enginetest.Harness) error {
			_, err := h.Engine.Reload(context.Background(), true)
			return err
		})
	})
}

// trialQueuedTurns puts r1's row in trial, opens mark-A, whose review owns
// the trial and is held in flight, then mark-B, whose review queues behind
// the trial, and returns the turns' ids. launches counts r1's launches, one
// so far. The terminal transaction of the turn whose id turnB holds fails
// once each time failB is set.
func trialQueuedTurns(t *testing.T, h *enginetest.Harness, launches *atomic.Int32, turnB *atomic.Value, failB *atomic.Bool) (a, b string) {
	t.Helper()
	h.Engine.SetBeforeStartHook(func(participant string) {
		if participant == "r1" {
			launches.Add(1)
		}
	})
	failTerminalOfWhen(h, turnB, failB)
	checkOK(t, h)
	setTrial(t, h, "local", "llama3", "", 0)
	h.HoldTurn("r1", "mark-A")
	h.HoldTurn("r1", "mark-B")

	a = submitNamed(t, h, "a", "mark-A")
	waitFor(t, "A's review to own the trial", func() bool {
		ids := attemptsOf(h, a, "r1")
		return len(ids) == 1 && healthRow(t, h, "local", "llama3").TrialOwner == ids[0]
	})
	queuedBefore := countParticipantState(h, "r1", engine.ParticipantQueued)
	b = submitNamed(t, h, "b", "mark-B")
	turnB.Store(b)
	waitFor(t, "B's review to queue behind the trial", func() bool {
		return countParticipantState(h, "r1", engine.ParticipantQueued) > queuedBefore
	})
	if n := launches.Load(); n != 1 {
		t.Fatalf("r1 launches = %d before the stop, want A's alone", n)
	}
	return a, b
}

// Ending the turn whose review owns a trial frees the trial. Stop ends that
// turn and the one whose review is queued behind the trial together, and the
// queued review never starts: every queue the transaction reported is
// dropped before any turn's cleanup moves a pool. r1 is reported cancelling
// for A's review when B's queued dispatch is dropped.
func TestStopStartsNoQueuedReviewWhenItFreesATrial(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	h := enginetest.New(t, twoTurnRoster("10"), nil, twoTurnScripts()...)
	var launches atomic.Int32
	var failB atomic.Bool
	var turnB atomic.Value
	a, b := trialQueuedTurns(t, h, &launches, &turnB, &failB)
	reviewA := attemptsOf(h, a, "r1")[0]

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantStopEnd(t, h, a, "engine_stop")
	wantStopEnd(t, h, b, "engine_stop")
	if n := launches.Load(); n != 1 {
		t.Fatalf("r1 launches = %d after the stop: B's queued review started", n)
	}
	if ids := attemptsOf(h, b, "r1"); len(ids) != 0 {
		t.Fatalf("B's review attempts %v, want none", ids)
	}
	if got := lastParticipantStateBefore(h, "r1", wire.EventKindEngineStopping); got != engine.ParticipantCancelling {
		t.Fatalf("r1's last state before engine_stopping = %q, want cancelling", got)
	}
	if calls := h.Adapters["r1"].CancelCalls(); !reflect.DeepEqual(calls, []string{reviewA}) {
		t.Fatalf("r1 Cancel calls %v, want [%s]", calls, reviewA)
	}
	if row := healthRow(t, h, "local", "llama3"); row.TrialOwner != "" {
		t.Fatalf("trial owner after the stop = %q, want none", row.TrialOwner)
	}
}

func stopAfterARecoveredTurn(t *testing.T, keepsRunning bool, stop func(h *enginetest.Harness) error) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	h := enginetest.New(t, twoTurnRoster("10"), nil, twoTurnScripts()...)
	var launches atomic.Int32
	var failB atomic.Bool
	var turnB atomic.Value
	a, b := trialQueuedTurns(t, h, &launches, &turnB, &failB)

	// Nothing is stale yet: the failure changes nothing.
	failB.Store(true)
	if err := stop(h); !errors.Is(err, engine.ErrStopTerminal) {
		t.Fatalf("first stop = %v, want the terminal failure", err)
	}
	if ids := h.Engine.OpenRegistry(); !reflect.DeepEqual(ids, []string{a, b}) {
		t.Fatalf("registry after the first stop = %v, want [%s %s]", ids, a, b)
	}
	err := h.Store.Tx(func(tx *journal.Tx) error {
		if err := tx.SetTurnTerminal(a, engine.StateIncomplete); err != nil {
			return err
		}
		return tx.SetHealthTrialOwner("local", "llama3", "")
	})
	if err != nil {
		t.Fatal(err)
	}

	// The retry takes A out of the registry and fails B's terminal write
	// again.
	failB.Store(true)
	if err := stop(h); !errors.Is(err, engine.ErrStopTerminal) {
		t.Fatalf("failed retry = %v, want the terminal failure", err)
	}
	if ids := h.Engine.OpenRegistry(); !reflect.DeepEqual(ids, []string{b}) {
		t.Fatalf("registry after the failed retry = %v, want [%s]", ids, b)
	}
	if keepsRunning {
		wantNotStopped(t, h)
		waitFor(t, "B's queued review to start", func() bool { return launches.Load() == 2 })
	} else if n := launches.Load(); n != 1 {
		t.Fatalf("r1 launches = %d after the failed retry: B's queued review started", n)
	}

	if err := stop(h); err != nil {
		t.Fatalf("retry: %v", err)
	}
	wantStopEnd(t, h, b, "engine_stop")
	if keepsRunning {
		wantStopped(t, h)
		reviewB := attemptsOf(h, b, "r1")
		if len(reviewB) != 1 {
			t.Fatalf("B's review attempts %v, want one", reviewB)
		}
		if calls := h.Adapters["r1"].CancelCalls(); !slices.Contains(calls, reviewB[0]) {
			t.Fatalf("r1 Cancel calls %v, want B's review %s", calls, reviewB[0])
		}
	} else {
		if n := launches.Load(); n != 1 {
			t.Fatalf("r1 launches = %d after the stop: B's queued review started", n)
		}
		if ids := attemptsOf(h, b, "r1"); len(ids) != 0 {
			t.Fatalf("B's review attempts %v, want none", ids)
		}
	}
	if ids := h.Engine.OpenRegistry(); len(ids) != 0 {
		t.Fatalf("registry after the stop = %v, want it empty", ids)
	}
}

// countParticipantState counts the participant_state events that put the
// participant in the state.
func countParticipantState(h *enginetest.Harness, participant, state string) int {
	n := 0
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvParticipantState); ok && p.Participant == participant && p.State == state {
			n++
		}
	}
	return n
}

// Each turn's cancellations are launched on their own: with both turns'
// reviews in flight at r1, whose Cancel never returns, B's review is asked
// to cancel while A's Cancel still blocks, and the one grace period bounds
// them all. Both turns ended before engine_stopping, and both holds stay
// unreleased once the grace period has run out.
func TestStopAsksEveryTurnToCancelWhileOneCancelBlocks(t *testing.T) {
	t.Run("stop", func(t *testing.T) {
		stopWithABlockedCancel(t, func(h *enginetest.Harness) (running, returned func()) {
			done := stopAsync(h, context.Background())
			return func() { wantStopStillRunning(t, done) }, func() {
				if err := wantStopReturns(t, done); err != nil {
					t.Fatal(err)
				}
			}
		})
	})
	t.Run("forced reload", func(t *testing.T) {
		stopWithABlockedCancel(t, func(h *enginetest.Harness) (running, returned func()) {
			if _, err := h.Engine.Reload(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			return func() { wantNotStopped(t, h) }, func() { wantStopped(t, h) }
		})
	})
}

// stopWithABlockedCancel opens mark-A and mark-B with their reviews held in
// flight at r1, whose Cancel blocks, and begins the stop. running asserts
// the stop has not finished; returned waits for it to.
func stopWithABlockedCancel(t *testing.T, begin func(h *enginetest.Harness) (running, returned func())) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	opts := append(twoTurnScripts(), enginetest.BlockingCancel())
	h := enginetest.New(t, twoTurnRoster("10"), nil, opts...)
	t.Cleanup(h.ReleaseBlockingCancel)
	checkOK(t, h)
	a, b, reviewA, reviewB := twoHeldTurns(t, h)

	running, returned := begin(h)
	select {
	case <-h.Engine.Stopping():
	case <-time.After(10 * time.Second):
		t.Fatal("Stopping() never closed")
	}
	// A's Cancel blocks and never returns; B's must be asked for all the
	// same, before the grace period ends.
	waitFor(t, "both reviews' Cancel calls", func() bool {
		calls := h.Adapters["r1"].CancelCalls()
		return slices.Contains(calls, reviewA) && slices.Contains(calls, reviewB)
	})
	running()

	h.Clock.Advance(stopGrace)
	returned()
	wantStopEnd(t, h, a, "engine_stop")
	wantStopEnd(t, h, b, "engine_stop")
	if got := terminalOrder(h, engine.StateIncomplete); !reflect.DeepEqual(got, []string{a, b}) {
		t.Fatalf("turns ended in order %v, want [%s %s]", got, a, b)
	}
	for _, id := range []string{reviewA, reviewB} {
		if hold, found := getHold(t, h, id); !found || hold.ReleasedAt != nil {
			t.Fatalf("hold for %s = %+v, found %v; want unreleased after the grace period", id, hold, found)
		}
	}
	if ids := h.Engine.OpenRegistry(); len(ids) != 0 {
		t.Fatalf("registry after the stop = %v, want it empty", ids)
	}
}
