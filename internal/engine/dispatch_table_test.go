package engine_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// A turn ends while the same participant is queued for another turn: the
// other's queued dispatch is still sent (v17 section 3, "Dispatches own their
// bookkeeping"). The reviewers' pool has one slot. A's review by r1 holds it
// and A's review by r2 queues; B's reviews by r1 and r2 queue behind them.
// Cancelling A drops A's queued r2 dispatch and nothing of B's: r2 is still
// queued, for B, and is sent once the slots come round.
func TestEndedTurnLeavesTheParticipantsOtherQueuedDispatch(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	toml := reviewRoster("author", "r1", "r2")
	toml = strings.Replace(toml, "[pools.reviewers]\nconcurrency = 10\n", "[pools.reviewers]\nconcurrency = 1\n", 1)
	toml += "\n[pools.default]\nconcurrency = 10\n\n[engine]\nmax_open_turns = 2\n"
	h := enginetest.New(t, toml, nil,
		enginetest.WithTurnScript("author", "mark-A", enginetest.Reply(authorText)),
		enginetest.WithTurnScript("author", "mark-B", enginetest.Reply(authorText)),
		enginetest.WithTurnScript("r1", "mark-A", approveStep()),
		enginetest.WithTurnScript("r2", "mark-A", approveStep()),
		enginetest.WithTurnScript("r1", "mark-B", approveStep()),
		enginetest.WithTurnScript("r2", "mark-B", approveStep()),
	)
	release := h.HoldTurn("r1", "mark-A")
	a := submitNamed(t, h, "a", "mark-A")
	waitFor(t, "A's review by r1 in flight", func() bool { return len(attemptsOf(h, a, "r1")) == 1 })
	waitParticipantState(t, h, "r2", engine.ParticipantQueued)
	b := submitNamed(t, h, "b", "mark-B")
	waitFor(t, "B's review by r2 queued", func() bool { return h.Engine.QueuedDispatches("r2") == 2 })

	if err := h.Engine.Cancel(a); err != nil {
		t.Fatal(err)
	}
	if st := participantState(t, h, "r2"); st != engine.ParticipantQueued {
		t.Fatalf("r2 is %s after A ended, want queued for B", st)
	}
	release()
	wantEnd(t, h, b, engine.StateApproved, "all_approved")
	if n := len(attemptsOf(h, a, "r2")); n != 0 {
		t.Fatalf("A's dropped dispatch to r2 began %d attempts", n)
	}
	if n := len(attemptsOf(h, b, "r2")); n != 1 {
		t.Fatalf("B's queued dispatch to r2 began %d attempts, want 1", n)
	}
}

// A participant may have a dispatch running in each of two turns when its pool
// has the slots (v17 section 3, "One participant in several turns").
func TestParticipantRunsInTwoTurnsAtOnce(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	toml := reviewRoster("author", "r1")
	toml += "\n[pools.default]\nconcurrency = 10\n\n[engine]\nmax_open_turns = 2\n"
	h := enginetest.New(t, toml, nil,
		enginetest.WithTurnScript("author", "mark-A", enginetest.Reply(authorText)),
		enginetest.WithTurnScript("author", "mark-B", enginetest.Reply(authorText)),
		enginetest.WithTurnScript("r1", "mark-A", approveStep()),
		enginetest.WithTurnScript("r1", "mark-B", approveStep()),
	)
	releaseA := h.HoldTurn("r1", "mark-A")
	releaseB := h.HoldTurn("r1", "mark-B")
	a := submitNamed(t, h, "a", "mark-A")
	b := submitNamed(t, h, "b", "mark-B")
	waitFor(t, "r1 in flight in both turns", func() bool {
		return len(attemptsOf(h, a, "r1")) == 1 && len(attemptsOf(h, b, "r1")) == 1
	})
	if n := h.Engine.Inflight("r1"); n != 2 {
		t.Fatalf("r1 holds %d slots, want 2", n)
	}
	releaseA()
	releaseB()
	wantEnd(t, h, a, engine.StateApproved, "all_approved")
	wantEnd(t, h, b, engine.StateApproved, "all_approved")
}

// The participant is reported at rest once its last dispatch gives back its
// slot, even when every completion came while another dispatch of it held a
// slot. The author's pool has two slots. B's answer is held in flight while
// A's tool step is accepted, then comes while A's step runs; A is cancelled
// mid-step, and its release is the author's last.
func TestLastSlotReleaseReportsTheRest(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	dir := workspaceDir(t)
	toml := toolRoster("3") + "\n[pools.default]\nconcurrency = 2\n\n[engine]\nmax_open_turns = 2\n"
	entered := make(chan string, 1)
	proceed := make(chan struct{})
	h := enginetest.New(t, toml, nil,
		enginetest.WithTurnScript("author", "mark-A",
			toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
			enginetest.Reply("never sent")),
		enginetest.WithTurnScript("author", "mark-B", enginetest.Reply("the answer")),
		enginetest.WithBeforeToolEffect(func(turnID, _, _ string) {
			entered <- turnID
			<-proceed
		}),
	)
	releaseB := h.HoldTurn("author", "mark-B")
	solo := "solo"
	rb, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "b", Input: "question mark-B", Preset: &solo})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "B's answer in flight", func() bool { return len(attemptsOf(h, rb.TurnID, "author")) == 1 })
	ra, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "a", Input: "question mark-A", Preset: ptrStr("readsolo"), Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("A's tool step never ran")
	}
	releaseB()
	wantEnd(t, h, rb.TurnID, engine.StateSoloComplete, "solo_ok")
	if err := h.Engine.Cancel(ra.TurnID); err != nil {
		t.Fatal(err)
	}
	close(proceed)
	wantEnd(t, h, ra.TurnID, engine.StateCancelled, "cancelled")
	waitFor(t, "the author's slots given back", func() bool { return h.Engine.Inflight("author") == 0 })
	states := stateEvents(h, "author")
	if len(states) == 0 || states[len(states)-1] != engine.ParticipantIdle {
		t.Fatalf("author state events %v, want the last idle", states)
	}
	if st := participantState(t, h, "author"); st != engine.ParticipantIdle {
		t.Fatalf("author is %s, want idle", st)
	}
}

// A stop that drops a participant's queued dispatches in two turns reports
// it at rest: neither turn's dropped dispatch outlives the stop, so neither
// keeps the participant queued. The reviewers' pool has one slot; A's review
// by r1 holds it, and r2 queues for A and for B.
func TestStopDroppingQueuedDispatchesOfTwoTurnsReportsRest(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	toml := reviewRoster("author", "r1", "r2")
	toml = strings.Replace(toml, "[pools.reviewers]\nconcurrency = 10\n", "[pools.reviewers]\nconcurrency = 1\n", 1)
	toml += "\n[pools.default]\nconcurrency = 10\n\n[engine]\nmax_open_turns = 2\n"
	h := enginetest.New(t, toml, nil,
		enginetest.WithTurnScript("author", "mark-A", enginetest.Reply(authorText)),
		enginetest.WithTurnScript("author", "mark-B", enginetest.Reply(authorText)),
		enginetest.WithTurnScript("r1", "mark-A", approveStep()),
		enginetest.WithTurnScript("r2", "mark-A", approveStep()),
		enginetest.WithTurnScript("r1", "mark-B", approveStep()),
		enginetest.WithTurnScript("r2", "mark-B", approveStep()),
	)
	h.HoldTurn("r1", "mark-A")
	a := submitNamed(t, h, "a", "mark-A")
	waitFor(t, "A's review by r1 in flight", func() bool { return len(attemptsOf(h, a, "r1")) == 1 })
	b := submitNamed(t, h, "b", "mark-B")
	waitFor(t, "r2 queued for both turns", func() bool { return h.Engine.QueuedDispatches("r2") == 2 })

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantStopEnd(t, h, a, "engine_stop")
	wantStopEnd(t, h, b, "engine_stop")
	if got := lastParticipantStateBefore(h, "r2", wire.EventKindEngineStopping); got != engine.ParticipantIdle {
		t.Fatalf("r2's last state before engine_stopping = %q, want idle", got)
	}
}

// A selector request dropped at its deadline, while another turn's request to
// the same selector is still queued, leaves the selector queued: the other
// turn's dispatch outlives the drop. A cancelled turn's unconfirmed hold
// keeps the pool full, so both turns' selector requests queue.
func TestSelectorFallbackLeavesTheOtherTurnsQueuedRequest(t *testing.T) {
	t.Cleanup(engine.AdmitRosterTurns())
	scripts := map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}}, "reviewer": {approveStep()}}
	h := enginetest.New(t, selectorRoster("", "\n[engine]\nmax_open_turns = 2\n"), scripts, enginetest.CancelUnconfirmed(), enginetest.ClockStart(farFuture))
	first, err := h.Engine.Submit(soloReq("held"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Cancel(first.TurnID); err != nil {
		t.Fatal(err)
	}
	a, err := h.Engine.Submit(selectReq("a", "question A"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "A's selector request queued", func() bool { return h.Engine.QueuedDispatches(selectorLabel) == 1 })
	h.Clock.Advance(4 * time.Second)
	if _, err := h.Engine.Submit(selectReq("b", "question B")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "B's selector request queued", func() bool { return h.Engine.QueuedDispatches(selectorLabel) == 2 })
	h.Clock.Advance(4 * time.Second)
	waitFor(t, "A's fallback", func() bool { return hasSelection(t, h, a.TurnID) })
	if n := h.Engine.QueuedDispatches(selectorLabel); n != 1 {
		t.Fatalf("%d selector requests queued, want B's", n)
	}
	if states := stateEvents(h, selectorLabel); len(states) == 0 || states[len(states)-1] != engine.ParticipantQueued {
		t.Fatalf("selector state events %v, want the last queued", states)
	}
}

// A selector whose retry is queued for a slot, when its deadline chooses the
// fallback, is reported at rest: the retry is dropped with the turn's queue
// and the selector has no dispatch left. The pool has one slot. A's selector
// request fails with a retryable status and gives its slot back; B's author
// takes it and is held, so A's retry queues behind it.
func TestSelectorFallbackDroppingAQueuedRetryReportsTheRest(t *testing.T) {
	t.Cleanup(engine.AdmitRosterTurns())
	toml := selectorRoster("timeout = \"60s\"\n", "\n[pools.default]\nconcurrency = 1\n\n[engine]\nmax_open_turns = 2\n")
	h := enginetest.New(t, toml, nil,
		enginetest.WithTurnScript("author", "mark-A", httpStep(500)),
		enginetest.WithTurnScript("author", "mark-B", enginetest.Reply(authorText)),
		enginetest.WithRand(constReader(0)),
	)
	h.HoldTurn("author", "mark-B")
	a, err := h.Engine.Submit(selectReq("a", "question mark-A"))
	if err != nil {
		t.Fatal(err)
	}
	waits := awaitWaits(t, h, 1)
	b := submitNamed(t, h, "b", "mark-B")
	waitFor(t, "B's author in flight", func() bool { return len(attemptsOf(h, b, "author")) == 1 })
	h.Clock.Advance(time.Duration(waits[0].DelayMs) * time.Millisecond)
	waitFor(t, "A's selector retry queued", func() bool { return h.Engine.QueuedDispatches(selectorLabel) == 1 })
	h.Clock.Advance(time.Minute)
	waitFor(t, "A's fallback", func() bool { return hasSelection(t, h, a.TurnID) })
	waitFor(t, "the retry's slot given back", func() bool {
		return h.Engine.QueuedDispatches(selectorLabel) == 0 && h.Engine.Inflight(selectorLabel) == 0
	})
	if states := stateEvents(h, selectorLabel); len(states) == 0 || states[len(states)-1] != engine.ParticipantIdle {
		t.Fatalf("selector state events %v, want the last idle", states)
	}
}
