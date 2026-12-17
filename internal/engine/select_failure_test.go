package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// selectorWaiting submits a selected turn whose selector is throttled on its
// first send with a wait that ends inside its deadline, and returns once the
// attempt is waiting. The later steps are the selector's.
func selectorWaiting(t *testing.T, opts []enginetest.Option, steps ...fake.Step) (*enginetest.Harness, string) {
	t.Helper()
	scripts := withSelectorSteps(reviewScripts(approveStep()), append([]fake.Step{throttledAfter(2000)}, steps...)...)
	opts = append([]enginetest.Option{enginetest.WithRand(constReader(0))}, opts...)
	h := enginetest.New(t, selectorRoster("", ""), scripts, opts...)
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	if a := selectorAttempt(t, h, reply.TurnID); a.State != "waiting" {
		t.Fatalf("selector attempt state = %q, want waiting", a.State)
	}
	return h, reply.TurnID
}

// A selector throttled on its first send, with a server-stated wait inside its
// deadline, is sent again and its answer is used, with two reservations settled
// in the turn's totals.
func TestSelectorThrottledThenAnsweredIsSentAgain(t *testing.T) {
	h, turnID := selectorWaiting(t, nil, selectorAnswer("solo", "easy"))
	a := selectorAttempt(t, h, turnID)
	if n := dispatchRows(t, h, a.ID); n != 1 {
		t.Fatalf("%d dispatch rows while waiting, want 1", n)
	}
	if got := budgetOf(t, h, turnID); got.Reserved != 0 || got.Charged != 0 {
		t.Fatalf("budget while waiting = %+v, want the first send settled at its reported usage", got)
	}
	h.Clock.Advance(2 * time.Second)
	wantEnd(t, h, turnID, engine.StateSoloComplete, "solo_ok")
	sel := selectionOf(t, h, turnID)
	if sel.Preset != "solo" || sel.By != "selector" {
		t.Fatalf("selection = %+v", sel)
	}
	if n := len(selectorRequests(h)); n != 2 {
		t.Fatalf("%d selector requests, want 2", n)
	}
	a = selectorAttempt(t, h, turnID)
	if n := dispatchRows(t, h, a.ID); n != 2 {
		t.Fatalf("%d dispatch rows, want 2", n)
	}
	// Each send reserved its own tokens and was settled: the throttled one
	// credited back in full, the answered one charged its reservation.
	d0, d1 := dispatchOf(t, h, a.ID, 0), dispatchOf(t, h, a.ID, 1)
	if d0.ReservedTokens == nil || *d0.ReservedTokens <= 0 || d1.ReservedTokens == nil || *d1.ReservedTokens <= 0 {
		t.Fatalf("reservations = %v, %v, want one per send", d0.ReservedTokens, d1.ReservedTokens)
	}
	if i(d0.Settlement) != 0 || d0.SettledAt == nil {
		t.Fatalf("throttled send = %+v, want credited back in full", d0)
	}
	if i(d1.Settlement) != *d1.ReservedTokens || d1.SettledAt == nil {
		t.Fatalf("answered send = %+v, want charged its reservation", d1)
	}
	got := budgetOf(t, h, turnID)
	if got.Reserved != 0 {
		t.Fatalf("budget = %+v, want every reservation settled", got)
	}
	// The turn's charge is the selector's two settlements and the author's.
	if want := settledIn(t, h, turnID); want != int64(got.Charged) || want <= *d1.ReservedTokens {
		t.Fatalf("charged = %d, settled across the turn's sends = %d, selector's = %d", got.Charged, want, *d1.ReservedTokens)
	}
}

// settledIn sums the settlements of every send of a turn's attempts.
func settledIn(t *testing.T, h *enginetest.Harness, turnID string) int64 {
	t.Helper()
	var sum int64
	for _, a := range turnAttempts(t, h, turnID) {
		for n := range dispatchRows(t, h, a.ID) {
			d := dispatchOf(t, h, a.ID, n)
			if d.Settlement == nil {
				t.Fatalf("send %s/%d is not settled", a.ID, n)
			}
			sum += *d.Settlement
		}
	}
	return sum
}

// A selector whose retries are spent yields the fallback with the class as the
// cause, and only then.
func TestSelectorWithRetriesSpentChoosesTheFallbackNamingTheClass(t *testing.T) {
	scripts := withSelectorSteps(reviewScripts(approveStep()),
		throttledAfter(1000), throttledAfter(1000), throttledAfter(1000), throttledAfter(1000))
	h := enginetest.New(t, selectorRoster("", ""), scripts, enginetest.WithRand(constReader(0)))
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		awaitWaits(t, h, i)
		if got := len(selectorRequests(h)); got != i {
			t.Fatalf("%d requests before wait %d ended, want %d", got, i, i)
		}
		if sel := hasSelection(t, h, reply.TurnID); sel {
			t.Fatalf("the fallback was chosen after %d sends, with retries left", i)
		}
		h.Clock.Advance(time.Second)
	}
	waitFor(t, "the fallback", func() bool { return hasSelection(t, h, reply.TurnID) })
	sel := selectionOf(t, h, reply.TurnID)
	if sel.Preset != "review" || sel.By != "fallback" || sel.Cause != "transport:throttled" {
		t.Fatalf("selection = %+v", sel)
	}
	if n := len(selectorRequests(h)); n != 4 {
		t.Fatalf("%d selector requests, want 4", n)
	}
	// The fallback's author shares the selector's scope, so its dispatch is
	// queued behind the last send's cooldown. The cooldown is read under the
	// engine's lock once the author is queued, so the queue's wake is armed by
	// then; advancing to the cooldown's end alone stays inside the turn's
	// deadline.
	waitFor(t, "the fallback's author queued", func() bool {
		for _, ev := range h.Events() {
			if p, ok := ev.Payload.(*wire.EvParticipantState); ok && p.Participant == "author" && p.State == engine.ParticipantQueued {
				return true
			}
		}
		return false
	})
	cd, cooling, err := h.Engine.CoolingUntil("local", "llama3")
	if err != nil || !cooling || cd.Unbounded {
		t.Fatalf("cooldown = %+v, %v, %v; want a bounded one", cd, cooling, err)
	}
	h.Clock.Advance(cd.NotBefore.Sub(h.Clock.Now()))
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
}

// A cancel while the selector attempt is waiting leaves no hold and no
// unknown mark, keeps what was settled, chooses no fallback and dispatches no
// participant; the turn is cancelled in the phase selecting.
func TestCancelWhileSelectorIsWaitingLeavesNoHold(t *testing.T) {
	h, turnID := selectorWaiting(t, nil, selectorAnswer("solo", "never asked"))
	before := budgetOf(t, h, turnID)
	if err := h.Engine.Cancel(turnID); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, turnID, engine.StateCancelled, "cancelled")
	row, err := h.Store.GetTurn(turnID)
	if err != nil || row.PhaseAtCancel != "selecting" {
		t.Fatalf("turn = %+v, %v; want phase_at_cancel selecting", row, err)
	}
	a := selectorAttempt(t, h, turnID)
	if a.State == "unknown" || a.State == "waiting" || a.State == "pending" {
		t.Fatalf("attempt state = %q after the cancel", a.State)
	}
	if holds := holdsOf(t, h); len(holds) != 0 {
		t.Fatalf("holds = %v, want none", holds)
	}
	h.Clock.Advance(time.Minute)
	if n := len(selectorRequests(h)); n != 1 {
		t.Fatalf("%d selector requests after the cancel, want 1", n)
	}
	if hasSelection(t, h, turnID) || participantCalls(h, "author")+participantCalls(h, "reviewer") != 0 {
		t.Fatal("a fallback was chosen or a participant dispatched")
	}
	if got := budgetOf(t, h, turnID); got != before {
		t.Fatalf("budget = %+v, want %+v", got, before)
	}
}

// A selector attempt that is waiting when its deadline passes ends with no
// hold, and the fallback is chosen at once, with nothing left behind to wait
// for.
func TestSelectorDeadlineWhileWaitingChoosesTheFallbackWithoutAHold(t *testing.T) {
	scripts := withSelectorSteps(reviewScripts(approveStep()), throttledAfter(2000), selectorAnswer("solo", "never asked"))
	h := enginetest.New(t, selectorRoster("", ""), scripts, enginetest.WithRand(constReader(0)))
	// The send goroutine, if it wakes at all, is parked before its checks until
	// the deadline's timer has chosen, however the clock is stepped.
	release := make(chan struct{})
	h.Engine.SetBeforeSendHook(func(string) { <-release })
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	turnID := reply.TurnID
	awaitWaits(t, h, 1)
	h.Clock.Advance(9 * time.Second)
	waitFor(t, "the fallback", func() bool { return hasSelection(t, h, turnID) })
	close(release)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	sel := selectionOf(t, h, turnID)
	if sel.Preset != "review" || sel.By != "fallback" || sel.Cause != "deadline" {
		t.Fatalf("selection = %+v", sel)
	}
	if holds := holdsOf(t, h); len(holds) != 0 {
		t.Fatalf("holds = %v, want none for a waiting attempt", holds)
	}
}

// A cancel while the selector's request is in flight leaves a hold on its pool
// and the turn ends cancelled in the phase selecting.
func TestCancelWhileSelectorIsInFlightLeavesAHold(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts(), enginetest.CancelUnconfirmed())
	release := h.Hold("author")
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil || row.TerminalState != engine.StateCancelled || row.PhaseAtCancel != "selecting" {
		t.Fatalf("turn = %+v, %v", row, err)
	}
	a := selectorAttempt(t, h, reply.TurnID)
	if holds := holdsOf(t, h); len(holds) != 1 || holds[a.ID] != "" {
		t.Fatalf("holds = %v, want the in-flight selector held", holds)
	}
}

// An engine start that finds the selector attempt waiting ends it with no hold
// and no unknown mark, and its settled charge stands; the turn is incomplete
// with engine_restart and is never selected again.
func TestRestartWhileSelectorIsWaitingLeavesNoHold(t *testing.T) {
	h, turnID := selectorWaiting(t, nil, selectorAnswer("solo", "never asked"))
	before := budgetOf(t, h, turnID)
	h.Crash()
	s := restart(t, h, selectorRoster("", ""), reviewedScripts())
	s.noCalls(t)
	wantEnd(t, h, turnID, engine.StateIncomplete, "engine_restart")
	a := selectorAttempt(t, h, turnID)
	if a.State == "unknown" || a.State == "waiting" {
		t.Fatalf("attempt state = %q after the restart", a.State)
	}
	if holds := holdsOf(t, h); len(holds) != 0 {
		t.Fatalf("holds = %v, want none", holds)
	}
	if got := budgetOf(t, h, turnID); got != before {
		t.Fatalf("budget = %+v, want %+v", got, before)
	}
	if hasSelection(t, h, turnID) {
		t.Fatal("a restarted selecting turn was selected")
	}
}

// An engine start that finds the selector attempt in flight leaves a hold and
// marks the attempt unknown.
func TestRestartWhileSelectorIsInFlightMarksItUnknown(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	release := h.Hold("author")
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	h.Crash()
	s := restart(t, h, selectorRoster("", ""), reviewedScripts())
	s.noCalls(t)
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "engine_restart")
	a := selectorAttempt(t, h, reply.TurnID)
	if a.State != "unknown" {
		t.Fatalf("attempt state = %q, want unknown", a.State)
	}
	if holds := holdsOf(t, h); len(holds) != 1 || holds[a.ID] != "" {
		t.Fatalf("holds = %v, want the selector's attempt held", holds)
	}
}

// An engine stop ends a selecting turn as it ends any open turn.
func TestEngineStopEndsASelectingTurn(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts(), enginetest.CancelUnconfirmed())
	release := h.Hold("author")
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil || row.TerminalState != engine.StateIncomplete || row.TerminalReason != "engine_stop" {
		t.Fatalf("turn = %+v, %v", row, err)
	}
	if hasSelection(t, h, reply.TurnID) {
		t.Fatal("a stopped selecting turn was selected")
	}
}

// A selector whose first send is charged as a server_fault, leaving the turn's
// budget record unable to hold the next send's reservation, ends the turn
// budget:turn with no further send and no fallback.
func TestSelectorServerFaultThatLeavesNoRoomEndsTheTurn(t *testing.T) {
	scripts := withSelectorSteps(reviewScripts(approveStep()), httpStep(500), selectorAnswer("solo", "never asked"))
	h := enginetest.New(t, selectorRoster("", ""), scripts, enginetest.WithRand(constReader(0)))
	release := holdSelection(h)
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	release()
	awaitWaits(t, h, 1)
	a := selectorAttempt(t, h, reply.TurnID)
	// The record is cut to the first reservation and a little more, not two.
	first := budgetOf(t, h, reply.TurnID).Charged
	if first == 0 {
		t.Fatal("the server_fault send was not charged its reservation")
	}
	if _, err := h.DB.Conn().Exec(`UPDATE turns SET budget_json = json_set(budget_json, '$.limit', ?) WHERE id = ?`, first+first/2, reply.TurnID); err != nil {
		t.Fatal(err)
	}
	h.Clock.Advance(time.Second)
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "budget:turn")
	if n := len(selectorRequests(h)); n != 1 {
		t.Fatalf("%d selector requests, want 1", n)
	}
	if hasSelection(t, h, reply.TurnID) {
		t.Fatal("a fallback was chosen")
	}
	if holds := holdsOf(t, h); len(holds) != 0 {
		t.Fatalf("holds = %v, want none", holds)
	}
	if n := dispatchRows(t, h, a.ID); n != 1 {
		t.Fatalf("%d dispatch rows, want 1", n)
	}
}

// A cancel before the selector is dispatched leaves the turn's input in the
// transcript and in the next turn's history, with the label not selected, and
// the budget record intact.
func TestCancelBeforeTheSelectorIsDispatchedKeepsTheInput(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	release := holdSelection(h)
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "the first question"))
	if err != nil {
		t.Fatal(err)
	}
	before := budgetOf(t, h, reply.TurnID)
	if err := h.Engine.Cancel(reply.TurnID); err != nil {
		t.Fatal(err)
	}
	release()
	wantEnd(t, h, reply.TurnID, engine.StateCancelled, "cancelled")
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil || row.PhaseAtCancel != "selecting" {
		t.Fatalf("turn = %+v, %v", row, err)
	}
	if got := budgetOf(t, h, reply.TurnID); got != before {
		t.Fatalf("budget = %+v, want %+v", got, before)
	}
	if n := len(selectorRequests(h)); n != 0 {
		t.Fatalf("%d selector requests after a cancel before dispatch", n)
	}
	wantInputKept(t, h, h.Engine, h.Adapters, reply, "the first question", "no approved answer (cancelled)")
}

// An engine restart before the selector is dispatched leaves the turn's input
// with the turn and in the next turn's history, with the label not
// selected, and the budget record intact.
func TestRestartBeforeTheSelectorIsDispatchedKeepsTheInput(t *testing.T) {
	h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
	release := holdSelection(h)
	defer release()
	reply, err := h.Engine.Submit(selectReq("s1", "the first question"))
	if err != nil {
		t.Fatal(err)
	}
	before := budgetOf(t, h, reply.TurnID)
	h.Crash()
	s := restart(t, h, selectorRoster("", ""), reviewedScripts())
	s.noCalls(t)
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "engine_restart")
	if got := budgetOf(t, h, reply.TurnID); got != before {
		t.Fatalf("budget = %+v, want %+v", got, before)
	}
	if hasSelection(t, h, reply.TurnID) {
		t.Fatal("a restarted selecting turn was selected")
	}
	wantInputKept(t, h, s.Engine, s.Adapters, reply, "the first question", "no approved answer (incomplete)")
}

// wantInputKept checks the ended turn keeps its input and that
// the next turn's history carries it with the missing-answer line and the label not selected.
func wantInputKept(t *testing.T, h *enginetest.Harness, eng *engine.Engine, adapters map[string]*fake.Adapter, reply wire.SubmitReply, input, missing string) {
	t.Helper()
	// The input is stored with the turn at its creation, which is where a
	// turn that ended before any dispatch keeps it; no message is appended.
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil || row.Input == nil || *row.Input != input {
		t.Fatalf("turn input = %v, %v; want %q", row.Input, err, input)
	}
	conv := reply.ConversationID
	next, err := eng.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "the second question", ConversationID: &conv})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, next.TurnID, engine.StateApproved, "all_approved")
	var found bool
	for _, c := range adapters["author"].Calls() {
		var history []string
		for _, m := range c.Request.Messages {
			history = append(history, m.Content)
		}
		if containsAll(strings.Join(history, "\n"), input, "not selected", missing) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the next turn's history does not carry the input, the missing-answer line and the label not selected: %q", adapters["author"].Calls()[0].Request.Messages)
	}
}

// The selector's send goroutine reaches its deadline before the deadline's
// timer does: the attempt still ends as a waiting one, with no hold.
func TestSelectorDeadlineReachedByTheWaitingSendLeavesNoHold(t *testing.T) {
	scripts := withSelectorSteps(reviewScripts(approveStep()), throttledAfter(2000), selectorAnswer("solo", "never asked"))
	h := enginetest.New(t, selectorRoster("", ""), scripts, enginetest.WithRand(constReader(0)))
	advanced := make(chan struct{})
	h.Engine.SetBeforeSendHook(func(string) {
		// The wait has ended and Advance has returned; the clock passes the
		// selector's deadline without running its timer, so the send goroutine
		// reaches the deadline first.
		<-advanced
		h.Clock.Jump(10 * time.Second)
	})
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	turnID := reply.TurnID
	awaitWaits(t, h, 1)
	h.Clock.Advance(2 * time.Second)
	close(advanced)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	sel := selectionOf(t, h, turnID)
	if sel.By != "fallback" || sel.Cause != "deadline" {
		t.Fatalf("selection = %+v", sel)
	}
	if holds := holdsOf(t, h); len(holds) != 0 {
		t.Fatalf("holds = %v, want none for a waiting attempt", holds)
	}
	if n := len(selectorRequests(h)); n != 1 {
		t.Fatalf("%d selector requests, want 1", n)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// Reported usage above the estimate, and the charge for a late answer, are in
// the turn's totals after selection and after a restart.
func TestSelectorChargesStandAfterARestart(t *testing.T) {
	t.Run("usage above the estimate", func(t *testing.T) {
		answer := selectorAnswer("review", "because")
		answer.Usage = &transport.Usage{Prompt: 4000, Completion: 5}
		h := enginetest.New(t, selectorRoster("", ""), withSelectorSteps(reviewScripts(approveStep()), answer))
		reply, err := h.Engine.Submit(selectReq("s1", "q"))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		before := budgetOf(t, h, reply.TurnID)
		if before.Charged < 4005 || before.Reserved != 0 {
			t.Fatalf("budget after selection = %+v, want the reported usage charged", before)
		}
		h.Crash()
		restart(t, h, selectorRoster("", ""), reviewedScripts())
		if got := budgetOf(t, h, reply.TurnID); got != before {
			t.Fatalf("budget after the restart = %+v, want %+v", got, before)
		}
	})
	t.Run("a late answer", func(t *testing.T) {
		scripts := withSelectorSteps(reviewScripts(approveStep()), selectorAnswer("solo", "late but valid"))
		h := enginetest.New(t, selectorRoster("", ""), scripts, enginetest.CancelUnconfirmed())
		release := h.Hold("author")
		reply, err := h.Engine.Submit(selectReq("s1", "q"))
		if err != nil {
			t.Fatal(err)
		}
		waitCount(t, h, wire.EventKindAttemptBegun, 1)
		att := selectorAttempt(t, h, reply.TurnID)
		h.Clock.Advance(9 * time.Second)
		waitFor(t, "the fallback", func() bool { return hasSelection(t, h, reply.TurnID) })
		release()
		waitFor(t, "the late answer", func() bool { return selectorAttempt(t, h, reply.TurnID).Quarantined })
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		before := budgetOf(t, h, reply.TurnID)
		if before.Charged < *att.EstimatedPromptTokens+*att.MaxOutputTokens {
			t.Fatalf("budget after the late answer = %+v", before)
		}
		h.Crash()
		restart(t, h, selectorRoster("", ""), reviewedScripts())
		if got := budgetOf(t, h, reply.TurnID); got != before {
			t.Fatalf("budget after the restart = %+v, want %+v", got, before)
		}
	})
}
