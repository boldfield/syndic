package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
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
