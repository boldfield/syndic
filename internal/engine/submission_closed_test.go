package engine_test

import (
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func closedHarness(t *testing.T) *enginetest.Harness {
	t.Helper()
	return enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}}}, enginetest.ClockStart(farFuture))
}

func countRows(t *testing.T, h *enginetest.Harness, table string) int {
	t.Helper()
	var n int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Case 3: a closed id is refused submission_closed with closed_at, creates
// nothing and is not recorded; a second close still returns the first time.
func TestSubmitOfAClosedIdIsRefusedAndCreatesNothing(t *testing.T) {
	h := closedHarness(t)
	closed, err := h.Engine.CloseSubmission("gone")
	if err != nil {
		t.Fatal(err)
	}
	turns, convs, events := countRows(t, h, "turns"), countRows(t, h, "conversations"), countRows(t, h, "events")
	_, err = h.Engine.Submit(wire.SubmitRequest{SubmissionID: "gone", Input: "q"})
	we := wantRefusal(t, err, wire.ErrorCodeSubmissionClosed)
	if we.ClosedAt == nil || *we.ClosedAt != closed.ClosedAt.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("closed_at = %v, want %v", we.ClosedAt, closed.ClosedAt)
	}
	if countRows(t, h, "turns") != turns || countRows(t, h, "conversations") != convs || countRows(t, h, "events") != events {
		t.Fatal("a refused submit wrote rows")
	}
	wantNoSubmission(t, h, "gone")
	if again, err := h.Engine.CloseSubmission("gone"); err != nil || !again.ClosedAt.Equal(closed.ClosedAt) {
		t.Fatalf("second close = %+v, %v", again, err)
	}
}

// Of 26: a closed id while a turn is open is submission_closed, not busy,
// whatever its hash; a retry is refused the same way, before its source is
// read; an id that is not closed is still busy.
func TestSubmitOfAClosedIdWhileATurnIsOpen(t *testing.T) {
	h := closedHarness(t)
	open := submitReply(t, h, wire.SubmitRequest{SubmissionID: "o", Input: "q"})
	if _, err := h.Engine.CloseSubmission("c"); err != nil {
		t.Fatal(err)
	}
	for _, req := range []wire.SubmitRequest{
		{SubmissionID: "c", Input: "q"},
		{SubmissionID: "c", Input: "a different request"},
		{SubmissionID: "c", RetryOf: open.TurnID},
		{SubmissionID: "c", RetryOf: "no-such-turn"},
	} {
		_, err := h.Engine.Submit(req)
		_ = wantRefusal(t, err, wire.ErrorCodeSubmissionClosed)
	}
	_, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "other", Input: "q"})
	_ = wantRefusal(t, err, wire.ErrorCodeBusy)
}

// Deduplication comes before the closed test: a replay of an admitted id is
// answered with its turn.
func TestReplayOfAnAdmittedIdIsNotRefusedClosed(t *testing.T) {
	h := closedHarness(t)
	first := submitReply(t, h, wire.SubmitRequest{SubmissionID: "o", Input: "q"})
	if again := submitReply(t, h, wire.SubmitRequest{SubmissionID: "o", Input: "q"}); again.TurnID != first.TurnID {
		t.Fatalf("replay = %+v, want turn %s", again, first.TurnID)
	}
}

// Of 26: a closed id while the engine is probing is probing, whatever its id.
func TestSubmitOfAClosedIdWhileProbingIsProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	if err := env.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.CloseSubmission("x", env.clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	eng := env.newEngine(nil)
	var once sync.Once
	var ran bool
	var errs []error
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			ran = true
			for _, id := range []string{"x", "never-closed"} {
				_, err := eng.Submit(wire.SubmitRequest{SubmissionID: id, Input: "q"})
				errs = append(errs, err)
			}
		})
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("the probe hook never ran")
	}
	for _, err := range errs {
		_ = wantRefusal(t, err, wire.ErrorCodeProbing)
	}
}

// Case 6: a close and a submit of one id from two connections, many times;
// every run ends with exactly one of a turn and a closed row, and the two
// replies agree with which.
func TestCloseAndSubmitOfOneIdExactlyOneWins(t *testing.T) {
	for i := 0; i < 60; i++ {
		h := closedHarness(t)
		var wg sync.WaitGroup
		var reply wire.SubmitReply
		var submitErr, closeErr error
		var closeRes journal.CloseResult
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			reply, submitErr = h.Engine.Submit(wire.SubmitRequest{SubmissionID: "race", Input: "q"})
		}()
		go func() {
			defer wg.Done()
			<-start
			closeRes, closeErr = h.Engine.CloseSubmission("race")
		}()
		close(start)
		wg.Wait()
		if closeErr != nil {
			t.Fatalf("run %d: close: %v", i, closeErr)
		}
		turns, closedRows := countRows(t, h, "turns"), countRows(t, h, "closed_submissions")
		if turns+closedRows != 1 {
			t.Fatalf("run %d: %d turns and %d closed rows", i, turns, closedRows)
		}
		if turns == 1 {
			if submitErr != nil || closeRes.Outcome != journal.CloseAdmitted || closeRes.TurnID != reply.TurnID {
				t.Fatalf("run %d: turn exists but submit = %+v, %v; close = %+v", i, reply, submitErr, closeRes)
			}
			continue
		}
		we := wantRefusal(t, submitErr, wire.ErrorCodeSubmissionClosed)
		if closeRes.Outcome != journal.CloseClosedNow || we.ClosedAt == nil || *we.ClosedAt != closeRes.ClosedAt.UTC().Format(time.RFC3339Nano) {
			t.Fatalf("run %d: closed row but close = %+v, submit refusal %+v", i, closeRes, we)
		}
	}
}
