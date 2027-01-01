package engine_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/reload"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The engine's side of a reload (v12 delta, section 3, and section 8, "The
// request", up to the commit and the stop): the check runs with no lock
// held, admission refuses in the delta's order, and an admitted reload is the
// graceful stop with a reload pending in the owner's report. The check child
// is stood in for: the real child is the reload package's.

// checkHash is the roster file hash a stood-in check prints.
const checkHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// testIdentity is the identity of an executable that does not change under
// the test: the test binary itself.
func testIdentity(t *testing.T) reload.Identity {
	t.Helper()
	id, err := reload.Identify(nil)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// okOutcome is the outcome of a check that accepted the roster.
func okOutcome(t *testing.T, hash string) reload.Outcome {
	t.Helper()
	return reload.Outcome{OK: true, Hash: hash, Identity: testIdentity(t)}
}

// checkOK stands a check in that accepts the roster at once.
func checkOK(t *testing.T, h *enginetest.Harness) {
	t.Helper()
	out := okOutcome(t, checkHash)
	h.Engine.SetReloadCheck(func(context.Context) reload.Outcome { return out })
}

// gatedCheck stands a check in that reports it has started on entered and
// waits for release before it returns out.
func gatedCheck(h *enginetest.Harness, out reload.Outcome) (entered <-chan struct{}, release func()) {
	in, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.Engine.SetReloadCheck(func(context.Context) reload.Outcome {
		once.Do(func() { close(in) })
		<-gate
		return out
	})
	return in, func() { close(gate) }
}

// cancellableCheck stands a check in that waits to be cancelled, reports the
// cancellation on cancelled, then holds its cleanup until release: the child
// killed, reaped and its files removed only when the test lets it.
func cancellableCheck(h *enginetest.Harness) (entered, cancelled <-chan struct{}, release func()) {
	in, c, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.Engine.SetReloadCheck(func(ctx context.Context) reload.Outcome {
		close(in)
		<-ctx.Done()
		close(c)
		<-gate
		return reload.Outcome{Canceled: true}
	})
	return in, c, func() { once.Do(func() { close(gate) }) }
}

type reloadResult struct {
	reply wire.ReloadAcceptedReply
	err   error
}

func reloadAsync(h *enginetest.Harness, ctx context.Context, force bool) <-chan reloadResult {
	done := make(chan reloadResult, 1)
	go func() {
		reply, err := h.Engine.Reload(ctx, force)
		done <- reloadResult{reply, err}
	}()
	return done
}

func wantReloadReturns(t *testing.T, done <-chan reloadResult) reloadResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("Reload did not return")
		return reloadResult{}
	}
}

func wantStopped(t *testing.T, h *enginetest.Harness) {
	t.Helper()
	select {
	case <-h.Engine.Stopped():
	case <-time.After(10 * time.Second):
		t.Fatal("Stopped() never closed")
	}
}

func wantNotStopped(t *testing.T, h *enginetest.Harness) {
	t.Helper()
	select {
	case <-h.Engine.Stopped():
		t.Fatal("Stopped() is closed")
	case <-time.After(50 * time.Millisecond):
	}
}

var reloadIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// wantAccepted checks the reply of an admitted reload against the run and
// the check's hash and returns its reload_id.
func wantAccepted(t *testing.T, h *enginetest.Harness, reply wire.ReloadAcceptedReply, err error, hash string) string {
	t.Helper()
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if reply.RunID != h.Engine.Hello().RunID || reply.RosterFileSHA256 != hash || !reloadIDPattern.MatchString(reply.ReloadID) {
		t.Fatalf("reload_accepted = %+v", reply)
	}
	return reply.ReloadID
}

// engineStoppingEvents returns the engine_stopping events in order.
func engineStoppingEvents(h *enginetest.Harness) []*wire.EvEngineStopping {
	var out []*wire.EvEngineStopping
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvEngineStopping); ok {
			out = append(out, p)
		}
	}
	return out
}

// wantStoppingCarries checks that exactly one engine_stopping was emitted and
// that it carries the reload_id.
func wantStoppingCarries(t *testing.T, h *enginetest.Harness, reloadID string) {
	t.Helper()
	evs := engineStoppingEvents(h)
	if len(evs) != 1 || evs[0].ReloadID != reloadID || evs[0].RunID != h.Engine.Hello().RunID {
		t.Fatalf("engine_stopping events = %+v, want one carrying reload_id %q", evs, reloadID)
	}
}

func wantReport(t *testing.T, h *enginetest.Harness, want engine.StopReport) {
	t.Helper()
	got := h.Engine.StopReport()
	if !errors.Is(got.Err, want.Err) || (got.Err == nil) != (want.Err == nil) || got.Reload != want.Reload || got.ReloadID != want.ReloadID {
		t.Fatalf("StopReport = %+v, want %+v", got, want)
	}
	// A pending reload names the executable its check ran; no other report
	// names one.
	if want.Executable == "" && want.Reload {
		want.Executable = testIdentity(t).Path
	}
	if got.Executable != want.Executable {
		t.Fatalf("StopReport.Executable = %q, want %q", got.Executable, want.Executable)
	}
}

// wantRunUnchanged checks that a refused reload changed nothing: the run,
// the manifest and the journal's event count are as they were, and the
// engine is not stopping.
func wantRunUnchanged(t *testing.T, h *enginetest.Harness, hello wire.HelloReply, seq int64) {
	t.Helper()
	after := h.Engine.Hello()
	if after.RunID != hello.RunID || *after.ManifestHash != *hello.ManifestHash || after.State != "started" {
		t.Fatalf("hello changed: %+v -> %+v", hello, after)
	}
	if got, _ := h.Store.MaxSeq(); got != seq {
		t.Fatalf("%d events journaled by a refused reload", got-seq)
	}
	if err := h.Engine.RefuseIfStopping(); err != nil {
		t.Fatalf("engine is stopping after a refused reload: %v", err)
	}
}

var soloReplies = map[string][]fake.Step{"author": {enginetest.Reply("fine"), enginetest.Reply("fine again")}}

// Every refusal the check can produce leaves the run unchanged: roster_invalid
// with the lines, and reload_unavailable with the detail word, and a submit
// afterwards runs under the old roster.
func TestReloadRefusedByTheCheckLeavesTheRunUnchanged(t *testing.T) {
	cases := []struct {
		name     string
		out      reload.Outcome
		code     string
		detail   string
		refusals []string
	}{
		{"invalid roster", reload.Outcome{Refusals: []string{"first line", "second line"}}, wire.ErrorCodeRosterInvalid, "", []string{"first line", "second line"}},
		{"no executable", reload.Outcome{Detail: reload.DetailNoExecutable}, wire.ErrorCodeReloadUnavailable, wire.ReloadDetailNoExecutable, nil},
		{"check not started", reload.Outcome{Detail: reload.DetailCheckNotStarted}, wire.ErrorCodeReloadUnavailable, wire.ReloadDetailCheckNotStarted, nil},
		{"check timeout", reload.Outcome{Detail: reload.DetailCheckTimeout}, wire.ErrorCodeReloadUnavailable, wire.ReloadDetailCheckTimeout, nil},
		{"check output", reload.Outcome{Detail: reload.DetailCheckOutput}, wire.ErrorCodeReloadUnavailable, wire.ReloadDetailCheckOutput, nil},
		{"check error", reload.Outcome{Detail: reload.DetailCheckError}, wire.ErrorCodeReloadUnavailable, wire.ReloadDetailCheckError, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, soloReplies)
			h.Engine.SetReloadCheck(func(context.Context) reload.Outcome { return tc.out })
			hello := h.Engine.Hello()
			seq, _ := h.Store.MaxSeq()

			_, err := h.Engine.Reload(context.Background(), false)
			we := wantRefusalDetail(t, err, tc.code, tc.detail)
			if !reflect.DeepEqual(we.Refusals, tc.refusals) {
				t.Fatalf("refusals = %v, want %v", we.Refusals, tc.refusals)
			}
			if tc.detail == "" && we.Detail != nil {
				t.Fatalf("roster_invalid carries detail %q", *we.Detail)
			}
			wantRunUnchanged(t, h, hello, seq)

			// A submit afterwards runs under the old roster.
			reply, err := h.Engine.Submit(soloReq("s1"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
			if got := h.Engine.Hello(); got.RunID != hello.RunID || *got.ManifestHash != *hello.ManifestHash {
				t.Fatalf("run changed under the submit: %+v", got)
			}
		})
	}
}

// With nothing open the reload is accepted: the reply names the run that is
// ending, a fresh reload_id and the hash the check printed; engine_stopping
// carries the reload_id; the stop completes and the owner's report has the
// reload pending. An unchanged file is the same sequence.
func TestReloadAcceptedWhenNothingIsOpen(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	hello := h.Engine.Hello()
	// The file is unchanged: the check prints the hash the manifest holds.
	out := okOutcome(t, hello.RosterFileSHA256)
	h.Engine.SetReloadCheck(func(context.Context) reload.Outcome { return out })

	reply, err := h.Engine.Reload(context.Background(), false)
	reloadID := wantAccepted(t, h, reply, err, hello.RosterFileSHA256)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
	wantStoppingCarries(t, h, reloadID)
	if got := lastEventKind(h); got != wire.EventKindEngineStopping {
		t.Fatalf("last event = %q, want engine_stopping", got)
	}
	select {
	case <-h.Engine.Stopping():
	default:
		t.Fatal("Stopping() is not closed")
	}

	// The engine is in the state a stop signal puts it in.
	_, err = h.Engine.Submit(soloReq("s1"))
	wantRefusedStopping(t, "Submit", err)
	_, err = h.Engine.Reload(context.Background(), false)
	wantRefusedStopping(t, "Reload", err)
	wantRefusedStopping(t, "RefuseIfStopping", h.Engine.RefuseIfStopping())
	if n := turnsOf(t, h); n != 0 {
		t.Fatalf("%d turns created after the commit", n)
	}
}

// After the commit no new turn is created, and a repeated submission still
// receives its stored reply, the same reply as the first time.
func TestReloadAfterTheCommitReplaysAStoredReplyAndAdmitsNoTurn(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloReplies)
	first, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")
	checkOK(t, h)

	reply, err := h.Engine.Reload(context.Background(), false)
	wantAccepted(t, h, reply, err, checkHash)
	wantStopped(t, h)

	again, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatalf("replay after the commit: %v", err)
	}
	if !reflect.DeepEqual(again, first) {
		t.Fatalf("replay = %+v, want the stored reply %+v", again, first)
	}
	_, err = h.Engine.Submit(soloReq("s2"))
	wantRefusedStopping(t, "a new submit", err)
	if n := turnsOf(t, h); n != 1 {
		t.Fatalf("%d turns, want 1", n)
	}
}

// wantBusyTurn checks a busy refusal naming the turn, and that nothing of a
// stop happened.
func wantBusyTurn(t *testing.T, h *enginetest.Harness, err error, turnID string) {
	t.Helper()
	we := wantRefusalDetail(t, err, wire.ErrorCodeBusy, "turn")
	if we.TurnID == nil || *we.TurnID != turnID {
		t.Fatalf("busy names turn %v, want %s", we.TurnID, turnID)
	}
	if n := len(engineStoppingEvents(h)); n != 0 {
		t.Fatalf("%d engine_stopping events after a busy reload", n)
	}
	if err := h.Engine.RefuseIfStopping(); err != nil {
		t.Fatalf("engine stopping after a busy reload: %v", err)
	}
}

// A turn open in each non-terminal state refuses an unforced reload with its
// id, and completes normally afterwards: an author attempt in flight, an
// attempt waiting between retries, and a selecting turn.
func TestReloadBusyWhileATurnIsOpen(t *testing.T) {
	t.Run("author attempt in flight", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, soloReplies)
		checkOK(t, h)
		release := h.Hold("author")
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		waitCount(t, h, wire.EventKindAttemptBegun, 1)
		waitFor(t, "the author's attempt to be in flight", func() bool { return !h.HoldPending("author") })

		_, err = h.Engine.Reload(context.Background(), false)
		wantBusyTurn(t, h, err, reply.TurnID)

		release()
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	})

	t.Run("waiting between retries", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(2000), enginetest.Reply("fine")}},
			enginetest.WithRand(constReader(0)))
		checkOK(t, h)
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		awaitWaits(t, h, 1)
		if a := attemptRow(t, h, reply.TurnID); a.State != "waiting" {
			t.Fatalf("attempt state = %q, want waiting", a.State)
		}

		_, err = h.Engine.Reload(context.Background(), false)
		wantBusyTurn(t, h, err, reply.TurnID)

		h.Clock.Advance(2 * time.Second)
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		if n := authorCalls(h); n != 2 {
			t.Fatalf("author calls = %d, want 2", n)
		}
	})

	t.Run("selecting", func(t *testing.T) {
		h := enginetest.New(t, selectorRoster("", ""), reviewedScripts())
		checkOK(t, h)
		release := holdSelection(h)
		defer release()
		reply, err := h.Engine.Submit(selectReq("s1", "q"))
		if err != nil {
			t.Fatal(err)
		}
		if reply.State != wire.StateSelecting {
			t.Fatalf("submit reply state = %q, want selecting", reply.State)
		}

		_, err = h.Engine.Reload(context.Background(), false)
		wantBusyTurn(t, h, err, reply.TurnID)

		release()
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	})
}

// force with a turn open: the turn ends incomplete engine_stop through the
// terminal path, no terminal delivery is sent though the turn has a candidate
// and delivery is on, and the hold is recorded and released as a graceful
// stop records it.
func TestReloadForceEndsTheOpenTurnAsAStopDoes(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	h, turnID, attemptID := inReview(t)
	checkOK(t, h)

	reply, err := h.Engine.Reload(context.Background(), true)
	reloadID := wantAccepted(t, h, reply, err, checkHash)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})

	wantStopEnd(t, h, turnID, "engine_stop")
	if calls := h.Adapters["reviewer"].CancelCalls(); len(calls) != 1 || calls[0] != attemptID {
		t.Fatalf("reviewer Cancel calls = %v, want [%s]", calls, attemptID)
	}
	if n := len(deliveryAttempts(t, h, turnID)); n != 0 {
		t.Fatalf("%d terminal_delivery attempts for a turn a reload ended", n)
	}
	if n := len(deliveryCalls(h, "author")) + len(deliveryCalls(h, "reviewer")); n != 0 {
		t.Fatalf("%d delivery requests sent", n)
	}
	wantStoppingCarries(t, h, reloadID)
	wantStoppingThenOutcomes(t, h, attemptID, "reviewer")
	hold, found := getHold(t, h, attemptID)
	if !found || hold.ReleasedAt == nil || hold.ReleasedHow != "server_confirmed" {
		t.Fatalf("hold = %+v, found %v", hold, found)
	}
}

// force with a turn waiting between retries: nothing is at the server, so the
// turn ends engine_stop with no hold and no Cancel.
func TestReloadForceWithAWaitingRetryRecordsNoHold(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(2000), enginetest.Reply("fine")}},
		enginetest.WithRand(constReader(0)))
	checkOK(t, h)
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	a := attemptRow(t, h, reply.TurnID)
	if a.State != "waiting" {
		t.Fatalf("attempt state = %q, want waiting", a.State)
	}

	accepted, err := h.Engine.Reload(context.Background(), true)
	reloadID := wantAccepted(t, h, accepted, err, checkHash)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})

	wantStopEnd(t, h, reply.TurnID, "engine_stop")
	if _, found := getHold(t, h, a.ID); found {
		t.Fatal("a hold was recorded for a waiting attempt")
	}
	holds, err := h.Store.UnreleasedHolds()
	if err != nil || len(holds) != 0 {
		t.Fatalf("unreleased holds = %+v, %v", holds, err)
	}
	if calls := h.Adapters["author"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("Cancel called for a waiting attempt: %v", calls)
	}
	if after := getAttempt(t, h, a.ID); after.State == "waiting" || after.State == "pending" {
		t.Fatalf("waiting attempt left %q", after.State)
	}
}

// A delivery of an earlier turn in flight: busy with delivery without force;
// with force it is ended as a stop ends it, cancelled with a hold, and the
// earlier turn's state is not touched.
func TestReloadWithADeliveryInFlight(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), {Kind: fake.StepKindHang}, {Kind: fake.StepKindHang}},
		"r1":     {approveStep(), ack()},
	}
	h := enginetest.New(t, reviewRoster("author", "r1"), scripts, enginetest.ClockStart(farFuture))
	checkOK(t, h)
	turn1 := submitReview(t, h, "s1")
	wantEnd(t, h, turn1, engine.StateApproved, "all_approved")
	before := waitEnded(t, h, turn1)
	waitFor(t, "author delivery in flight", func() bool { return len(deliveryCalls(h, "author")) == 1 })
	deliveryID := deliveryCalls(h, "author")[0].Envelope.AttemptID
	// r1's delivery completes on its own; the journal is quiet only once it
	// has, and r1 is idle again, so that the snapshot below is of a run that
	// writes nothing until the reload does.
	waitFor(t, "r1's delivery to complete", func() bool {
		for _, a := range deliveryAttempts(t, h, turn1) {
			if a.Participant == "r1" && a.State == "completed" {
				return true
			}
		}
		return false
	})
	waitParticipantState(t, h, "r1", "idle")
	hello := h.Engine.Hello()
	seq, _ := h.Store.MaxSeq()

	_, err := h.Engine.Reload(context.Background(), false)
	we := wantRefusalDetail(t, err, wire.ErrorCodeBusy, wire.BusyDetailDelivery)
	if we.TurnID != nil {
		t.Fatalf("busy with delivery names a turn: %q", *we.TurnID)
	}
	wantRunUnchanged(t, h, hello, seq)
	if calls := h.Adapters["author"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("the delivery was cancelled by a refused reload: %v", calls)
	}

	reply, err := h.Engine.Reload(context.Background(), true)
	reloadID := wantAccepted(t, h, reply, err, checkHash)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
	cancelled := false
	for _, id := range h.Adapters["author"].CancelCalls() {
		cancelled = cancelled || id == deliveryID
	}
	if !cancelled {
		t.Fatalf("delivery %s got no Cancel: %v", deliveryID, h.Adapters["author"].CancelCalls())
	}
	if _, found := getHold(t, h, deliveryID); !found {
		t.Fatal("no hold for the cancelled delivery")
	}
	after := waitEnded(t, h, turn1)
	if after.TerminalState != before.TerminalState || after.TerminalReason != before.TerminalReason {
		t.Fatalf("earlier turn changed to %q %q", after.TerminalState, after.TerminalReason)
	}
	wantStoppingCarries(t, h, reloadID)
}

// applyResult is what Apply returned on its goroutine.
type applyResult struct {
	reply wire.ApplyReply
	err   error
}

func applyAsync(h *enginetest.Harness, turnID string) <-chan applyResult {
	done := make(chan applyResult, 1)
	go func() {
		r, err := h.Engine.Apply(turnID)
		done <- applyResult{r, err}
	}()
	return done
}

// wantBusyApply checks a busy refusal naming the apply and its turn.
func wantBusyApply(t *testing.T, h *enginetest.Harness, err error, turnID string) {
	t.Helper()
	we := wantRefusalDetail(t, err, wire.ErrorCodeBusy, wire.BusyDetailApply)
	if we.TurnID == nil || *we.TurnID != turnID {
		t.Fatalf("busy names turn %v, want %s", we.TurnID, turnID)
	}
	if n := len(engineStoppingEvents(h)); n != 0 {
		t.Fatalf("%d engine_stopping events after a busy reload", n)
	}
}

// wantNoApplyAfterAdmission admits a reload once the apply is over and checks
// that no apply is admitted after it.
func wantNoApplyAfterAdmission(t *testing.T, h *enginetest.Harness, turnID string) {
	t.Helper()
	reply, err := h.Engine.Reload(context.Background(), false)
	wantAccepted(t, h, reply, err, checkHash)
	_, err = h.Engine.Apply(turnID)
	wantRefusedStopping(t, "Apply after admission", err)
	wantStopped(t, h)
}

// During an apply, with and without force, at file writing: busy with apply;
// the apply completes; no apply is admitted after admission of a reload.
func TestReloadDuringAnApplyAtFileWriting(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(map[bool]string{false: "unforced", true: "forced"}[force], func(t *testing.T) {
			h, dir, reply := stagedTurn(t, approveStep())
			wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
			checkOK(t, h)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			t.Cleanup(journal.SetApplyHook(func(stage, path string) error {
				if stage == "write" {
					once.Do(func() {
						close(entered)
						<-release
					})
				}
				return nil
			}))

			done := applyAsync(h, reply.TurnID)
			<-entered
			// apply_started is durable and the first file is about to be
			// written.
			fileAbsent(t, dir, "n1.txt")
			_, err := h.Engine.Reload(context.Background(), force)
			wantBusyApply(t, h, err, reply.TurnID)

			close(release)
			r := <-done
			if r.err != nil || r.reply.State != journal.ChangeSetApplied {
				t.Fatalf("apply = %+v, err %v", r.reply, r.err)
			}
			fileIs(t, dir, "n1.txt", "one\n")
			wantNoApplyAfterAdmission(t, h, reply.TurnID)
		})
	}
}

// During an apply at an apply-time listing and at an effect dispatch, with
// and without force: busy with apply; the apply completes; no apply is
// admitted after admission of a reload.
func TestReloadDuringAnApplyAtListingAndEffectDispatch(t *testing.T) {
	for _, stage := range []string{"listing", "dispatch"} {
		for _, force := range []bool{false, true} {
			t.Run(stage+" "+map[bool]string{false: "unforced", true: "forced"}[force], func(t *testing.T) {
				entered, release := make(chan struct{}), make(chan struct{})
				var once sync.Once
				var applying atomic.Bool
				hold := func() {
					if applying.Load() {
						once.Do(func() {
							close(entered)
							<-release
						})
					}
				}
				c := mcpCallHarness{}
				if stage == "listing" {
					c.listErr = func(context.Context, string) error { hold(); return nil }
				} else {
					c.reply = func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply { hold(); return okReply(ctx, req) }
				}
				h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
				checkOK(t, h)
				applying.Store(true)

				done := applyAsync(h, turn)
				<-entered
				_, err := h.Engine.Reload(context.Background(), force)
				wantBusyApply(t, h, err, turn)

				close(release)
				if r := <-done; r.err != nil {
					t.Fatal(r.err)
				}
				if st := effectSet(t, h, turn).State(); st != journal.EffectSetApplied {
					t.Fatalf("effect set = %s after the apply, want done", st)
				}
				wantNoApplyAfterAdmission(t, h, turn)
			})
		}
	}
}

// Two reload requests at once: exactly one stop happens; the other is busy
// with reload while the first checks, and stopping once it has committed.
func TestTwoReloadsAtOnce(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	entered, release := gatedCheck(h, okOutcome(t, checkHash))

	first := reloadAsync(h, context.Background(), false)
	<-entered
	_, err := h.Engine.Reload(context.Background(), false)
	we := wantRefusalDetail(t, err, wire.ErrorCodeBusy, wire.BusyDetailReload)
	if we.TurnID != nil {
		t.Fatalf("busy with reload names a turn: %q", *we.TurnID)
	}

	release()
	r := wantReloadReturns(t, first)
	reloadID := wantAccepted(t, h, r.reply, r.err, checkHash)
	_, err = h.Engine.Reload(context.Background(), false)
	wantRefusedStopping(t, "a third Reload", err)
	wantStopped(t, h)
	wantStoppingCarries(t, h, reloadID)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
}

// During start-time probing: probing, before any executable is looked at.
func TestReloadDuringStartTimeProbingIsRefusedProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.newEngine(nil)
	var reloadErr error
	var hello wire.HelloReply
	once := sync.Once{}
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			hello = eng.Hello()
			_, reloadErr = eng.Reload(context.Background(), false)
		})
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	if hello.State != "probing" {
		t.Fatalf("hello during probing = %+v", hello)
	}
	_ = wantRefusal(t, reloadErr, wire.ErrorCodeProbing)
	if got := eng.Hello(); got.State != "started" {
		t.Fatalf("hello after the start = %+v", got)
	}
}

// A submit sent while the check runs is admitted and its turn runs: the
// lifecycle lock is not held during the check.
func TestSubmitDuringTheCheckIsAdmitted(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloReplies)
	entered, release := gatedCheck(h, okOutcome(t, checkHash))

	done := reloadAsync(h, context.Background(), false)
	<-entered
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatalf("submit during the check: %v", err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")

	release()
	r := wantReloadReturns(t, done)
	wantAccepted(t, h, r.reply, r.err, checkHash)
	wantStopped(t, h)
}

// The executable replaced between the check and admission: executable_changed
// and nothing changes.
func TestReloadRefusedWhenTheExecutableChangedBeforeAdmission(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloReplies)
	path := filepath.Join(t.TempDir(), "syndicd")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil { //nolint:gosec // an executable stand-in
		t.Fatal(err)
	}
	id, err := reload.Identify(func() (string, error) { return path, nil })
	if err != nil {
		t.Fatal(err)
	}
	h.Engine.SetReloadCheck(func(context.Context) reload.Outcome {
		// Rebuilt while the check ran.
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n# rebuilt\n"), 0o755); err != nil { //nolint:gosec // an executable stand-in
			t.Error(err)
		}
		return reload.Outcome{OK: true, Hash: checkHash, Identity: id}
	})
	hello := h.Engine.Hello()
	seq, _ := h.Store.MaxSeq()

	_, err = h.Engine.Reload(context.Background(), false)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeReloadUnavailable, wire.ReloadDetailExecutableChanged)
	wantRunUnchanged(t, h, hello, seq)
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
}

// A stop signal during the check: the check is cancelled, the request is
// answered stopping, and the signal's stop runs; it is reported complete only
// once the cancelled check has returned, so the child is reaped and its files
// removed before the owner exits.
func TestReloadStopSignalDuringTheCheck(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	entered, cancelled, release := cancellableCheck(h)
	defer release()

	reloading := reloadAsync(h, context.Background(), false)
	<-entered
	stopping := stopAsync(h, context.Background())
	<-cancelled
	// The lifecycle state changed with the signal, not with the check's end.
	wantRefusedStopping(t, "RefuseIfStopping", h.Engine.RefuseIfStopping())
	wantStopStillRunning(t, stopping)
	wantNotStopped(t, h)
	select {
	case r := <-reloading:
		t.Fatalf("Reload returned %+v, %v while the check was still cleaning up", r.reply, r.err)
	default:
	}

	release()
	r := wantReloadReturns(t, reloading)
	wantRefusedStopping(t, "Reload", r.err)
	if err := wantStopReturns(t, stopping); err != nil {
		t.Fatal(err)
	}
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{})
	wantStoppingCarries(t, h, "")
}

// A stop signal during the check ends the open turn engine_stop in the same
// hold of the lifecycle lock as the state change, before the cancelled check
// is joined: a result arriving while the check cleans up cannot end the turn
// for another reason.
func TestReloadStopSignalDuringTheCheckEndsTheOpenTurnFirst(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloReplies)
	releaseAuthor := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	waitFor(t, "the author's attempt to be in flight", func() bool { return !h.HoldPending("author") })
	entered, cancelled, releaseCheck := cancellableCheck(h)
	defer releaseCheck()

	reloading := reloadAsync(h, context.Background(), false)
	<-entered
	stopping := stopAsync(h, context.Background())
	<-cancelled
	waitFor(t, "the engine to refuse as stopping", func() bool { return h.Engine.RefuseIfStopping() != nil })
	// The author answers while the check still cleans up.
	releaseAuthor()
	wantStopEnd(t, h, reply.TurnID, "engine_stop")
	wantStopStillRunning(t, stopping)

	releaseCheck()
	r := wantReloadReturns(t, reloading)
	wantRefusedStopping(t, "Reload", r.err)
	if err := wantStopReturns(t, stopping); err != nil {
		t.Fatal(err)
	}
	wantStopEnd(t, h, reply.TurnID, "engine_stop")
	wantReport(t, h, engine.StopReport{})
}

// A stop signal during the check: the grace period bounds the cancellations
// whatever the check's cleanup takes. A Cancel confirmed after the grace
// period, while the check still cleans up, releases nothing.
func TestReloadStopSignalDuringTheCheckKeepsTheGrace(t *testing.T) {
	h, _, attemptID := inReview(t, enginetest.BlockingCancel())
	t.Cleanup(h.ReleaseBlockingCancel)
	entered, cancelled, releaseCheck := cancellableCheck(h)
	defer releaseCheck()

	reloading := reloadAsync(h, context.Background(), false)
	<-entered
	stopping := stopAsync(h, context.Background())
	<-cancelled
	waitFor(t, "adapter Cancel", func() bool { return len(h.Adapters["reviewer"].CancelCalls()) == 1 })
	if hold, found := getHold(t, h, attemptID); !found || hold.ReleasedAt != nil {
		t.Fatalf("hold = %+v, found %v; want unreleased while Cancel blocks", hold, found)
	}

	// The grace period ends while the check cleans up: the journal closes.
	h.Clock.Advance(stopGrace + time.Second)
	waitFor(t, "the journal to close at the grace deadline", h.Engine.JournalClosed)
	wantStopStillRunning(t, stopping)
	h.ReleaseBlockingCancel()

	releaseCheck()
	if err := wantStopReturns(t, stopping); err != nil {
		t.Fatal(err)
	}
	r := wantReloadReturns(t, reloading)
	wantRefusedStopping(t, "Reload", r.err)
	if hold, found := getHold(t, h, attemptID); !found || hold.ReleasedAt != nil {
		t.Fatalf("hold = %+v, found %v; want unreleased after the grace period", hold, found)
	}
	wantReport(t, h, engine.StopReport{})
}

// A stop whose context ends while the cancelled check is being joined is not
// reported complete: Stop returns the context's error and so does the report.
func TestReloadStopCancelledDuringTheCheckJoinIsNotReportedComplete(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	entered, cancelled, releaseCheck := cancellableCheck(h)
	defer releaseCheck()

	reloading := reloadAsync(h, context.Background(), false)
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopping := stopAsync(h, ctx)
	<-cancelled
	waitFor(t, "the journal to close", h.Engine.JournalClosed)
	wantStopStillRunning(t, stopping)
	wantNotStopped(t, h)

	// The second signal.
	cancel()
	if err := wantStopReturns(t, stopping); !errors.Is(err, context.Canceled) {
		t.Fatalf("Stop returned %v, want context.Canceled", err)
	}
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Err: context.Canceled})

	releaseCheck()
	r := wantReloadReturns(t, reloading)
	wantRefusedStopping(t, "Reload", r.err)
}

// A stop signal after admission, during the stop: the pending reload is
// cleared, the stop continues to its end, and the owner is told that no
// replacement follows.
func TestReloadStopSignalAfterAdmissionClearsThePendingReload(t *testing.T) {
	h, turnID, attemptID := inReview(t, enginetest.BlockingCancel())
	t.Cleanup(h.ReleaseBlockingCancel)
	checkOK(t, h)

	reply, err := h.Engine.Reload(context.Background(), true)
	reloadID := wantAccepted(t, h, reply, err, checkHash)
	waitFor(t, "adapter Cancel", func() bool { return len(h.Adapters["reviewer"].CancelCalls()) == 1 })
	wantNotStopped(t, h)

	stopping := stopAsync(h, context.Background())
	wantStopStillRunning(t, stopping)
	h.ReleaseBlockingCancel()
	if err := wantStopReturns(t, stopping); err != nil {
		t.Fatal(err)
	}
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{})
	wantStopEnd(t, h, turnID, "engine_stop")
	// The stop was the reload's: engine_stopping carried its id.
	wantStoppingCarries(t, h, reloadID)
	if hold, found := getHold(t, h, attemptID); !found || hold.ReleasedAt == nil {
		t.Fatalf("hold = %+v, found %v; want released", hold, found)
	}
}

// A stop signal after the stop finished, before the owner has replaced the
// image, still cancels the replacement: the report read after it says so.
func TestStopAfterTheReportClearsThePendingReload(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	checkOK(t, h)
	reply, err := h.Engine.Reload(context.Background(), false)
	reloadID := wantAccepted(t, h, reply, err, checkHash)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
	seq, _ := h.Store.MaxSeq()

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantReport(t, h, engine.StopReport{})
	if after, _ := h.Store.MaxSeq(); after != seq {
		t.Fatalf("the signal wrote %d rows", after-seq)
	}
}

// The requesting client disconnects before reload_accepted is written: the
// reload completes. The caller's context ends after admission while the stop
// is in flight, and the stop still runs to its end with the reload pending.
func TestReloadCompletesWhenTheCallerGoesAfterAdmission(t *testing.T) {
	h, turnID, _ := inReview(t, enginetest.BlockingCancel())
	t.Cleanup(h.ReleaseBlockingCancel)
	checkOK(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reply, err := h.Engine.Reload(ctx, true)
	reloadID := wantAccepted(t, h, reply, err, checkHash)
	waitFor(t, "adapter Cancel", func() bool { return len(h.Adapters["reviewer"].CancelCalls()) == 1 })
	wantNotStopped(t, h)

	// The client is gone while the stop waits for the cancellation.
	cancel()
	wantNotStopped(t, h)
	h.ReleaseBlockingCancel()
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
	wantStopEnd(t, h, turnID, "engine_stop")
	wantStoppingCarries(t, h, reloadID)
}

// failTerminalWhen makes the terminal transaction fail while on is set, by
// giving the incomplete turn_state event a payload that cannot be marshalled.
func failTerminalWhen(h *enginetest.Harness, on *atomic.Bool) {
	h.Engine.SetPayloadHook(func(kind string, payload any) any {
		if p, ok := payload.(wire.EvTurnState); ok && on.Load() && p.State == engine.StateIncomplete {
			return unmarshalable{C: make(chan int)}
		}
		return payload
	})
}

// A forced reload whose terminal transaction does not commit changes
// nothing: the request fails, the state stays running, nothing is journaled,
// and the turn completes normally afterwards.
func TestReloadWhoseTerminalTransactionFailsChangesNothing(t *testing.T) {
	var fail atomic.Bool
	h := enginetest.New(t, reviewRosterWithStopGrace("author", "5s", "reviewer"), reviewScripts(approveStep()))
	failTerminalWhen(h, &fail)
	release := h.Hold("reviewer")
	turnID := submitReview(t, h, "s1")
	waitCount(t, h, wire.EventKindAttemptBegun, 2)
	checkOK(t, h)
	hello := h.Engine.Hello()
	seq, _ := h.Store.MaxSeq()

	fail.Store(true)
	_, err := h.Engine.Reload(context.Background(), true)
	if !errors.Is(err, engine.ErrStopTerminal) {
		t.Fatalf("Reload = %v, want the terminal transaction's failure", err)
	}
	var we *wire.Error
	if errors.As(err, &we) {
		t.Fatalf("the failure is a refusal: %+v", we)
	}
	wantRunUnchanged(t, h, hello, seq)
	wantNotStopped(t, h)
	if row, err := h.Store.GetTurn(turnID); err != nil || row.TerminalState != "" {
		t.Fatalf("turn = %+v, %v; want it open", row, err)
	}
	if calls := h.Adapters["reviewer"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("Cancel called: %v", calls)
	}

	fail.Store(false)
	release()
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	// A later reload is admitted as usual.
	reply, err := h.Engine.Reload(context.Background(), false)
	reloadID := wantAccepted(t, h, reply, err, checkHash)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
}

// A Stop whose terminal transaction does not commit reports the failure, and
// a successful retry replaces that report: the owner reading the report after
// the retry's Stopped() learns the stop completed.
func TestStopRetryAfterAFailedTerminalUpdatesTheReport(t *testing.T) {
	var fail atomic.Bool
	h := enginetest.New(t, reviewRosterWithStopGrace("author", "5s", "reviewer"), stopScripts())
	failTerminalWhen(h, &fail)
	h.Hold("reviewer")
	turnID := submitReview(t, h, "s1")
	waitCount(t, h, wire.EventKindAttemptBegun, 2)

	fail.Store(true)
	first := h.Engine.Stopped()
	if err := h.Engine.Stop(context.Background()); !errors.Is(err, engine.ErrStopTerminal) {
		t.Fatalf("Stop = %v, want the terminal failure", err)
	}
	select {
	case <-first:
	default:
		t.Fatal("Stopped() not closed after the failed attempt")
	}
	wantReport(t, h, engine.StopReport{Err: engine.ErrStopTerminal})
	wantRefusedStopping(t, "Submit", func() error { _, err := h.Engine.Submit(soloReq("s2")); return err }())

	fail.Store(false)
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{})
	wantStopEnd(t, h, turnID, "engine_stop")
	wantStoppingCarries(t, h, "")
}

// A stop started by a signal reports to the owner too: complete, no reload.
func TestStopOnASignalReportsNoReload(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	wantNotStopped(t, h)
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{})
}

// A reload request and a stop signal at the same instant, with no rendezvous
// on the check having started: the check's cancellation is published under
// the lifecycle lock with the check itself, so the signal finds it whole
// whichever of the two took the lock first. The request is answered stopping
// either way, the stop completes, and no replacement follows. Run under the
// race detector it is the regression for the unsynchronized publication.
func TestReloadAndStopSignalAtOnce(t *testing.T) {
	for i := 0; i < 8; i++ {
		h := enginetest.New(t, enginetest.RosterTOML, nil)
		h.Engine.SetReloadCheck(func(ctx context.Context) reload.Outcome {
			<-ctx.Done()
			return reload.Outcome{Canceled: true}
		})

		var barrier sync.WaitGroup
		barrier.Add(1)
		reloading := make(chan reloadResult, 1)
		stopping := make(chan error, 1)
		go func() {
			barrier.Wait()
			reply, err := h.Engine.Reload(context.Background(), false)
			reloading <- reloadResult{reply, err}
		}()
		go func() {
			barrier.Wait()
			stopping <- h.Engine.Stop(context.Background())
		}()
		barrier.Done()

		r := wantReloadReturns(t, reloading)
		wantRefusedStopping(t, "Reload", r.err)
		if err := wantStopReturns(t, stopping); err != nil {
			t.Fatal(err)
		}
		wantStopped(t, h)
		wantReport(t, h, engine.StopReport{})
		wantStoppingCarries(t, h, "")
	}
}

// resultAfterCancel stands a check in whose result has arrived before the
// stop signal reaches it: it reports entry, waits to be cancelled, reports
// the cancellation, and once released returns out as it would have without
// the signal. The real runner can select the child's exit before the
// cancellation and still parse what the child printed.
func resultAfterCancel(h *enginetest.Harness, out reload.Outcome) (entered, cancelled <-chan struct{}, release func()) {
	in, c, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.Engine.SetReloadCheck(func(ctx context.Context) reload.Outcome {
		close(in)
		<-ctx.Done()
		close(c)
		<-gate
		return out
	})
	return in, c, func() { once.Do(func() { close(gate) }) }
}

// A stop signal during the check wins over whatever the check returns: a
// roster the check refused, a check that failed, or a roster it accepted,
// read after the state became stopping, are each answered stopping, and the
// signal's stop is the only one.
func TestReloadStopSignalDuringTheCheckWinsOverItsResult(t *testing.T) {
	cases := []struct {
		name string
		out  func(t *testing.T) reload.Outcome
	}{
		{"roster refused", func(*testing.T) reload.Outcome { return reload.Outcome{Refusals: []string{"a line"}} }},
		{"check failed", func(*testing.T) reload.Outcome { return reload.Outcome{Detail: reload.DetailCheckError} }},
		{"roster accepted", func(t *testing.T) reload.Outcome { return okOutcome(t, checkHash) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, nil)
			entered, cancelled, release := resultAfterCancel(h, tc.out(t))
			defer release()

			reloading := reloadAsync(h, context.Background(), false)
			<-entered
			stopping := stopAsync(h, context.Background())
			<-cancelled
			wantRefusedStopping(t, "RefuseIfStopping", h.Engine.RefuseIfStopping())
			wantStopStillRunning(t, stopping)

			release()
			r := wantReloadReturns(t, reloading)
			wantRefusedStopping(t, "Reload", r.err)
			if err := wantStopReturns(t, stopping); err != nil {
				t.Fatal(err)
			}
			wantStopped(t, h)
			wantReport(t, h, engine.StopReport{})
			wantStoppingCarries(t, h, "")
		})
	}
}

// An apply that completes as the check returns: the refusal is read in the
// same hold of the lifecycle lock as the decision, so it either names the
// apply's turn or, the apply having recorded its last outcome first, the
// reload is admitted. Under the race detector this is the regression for a
// refusal read after the lock was released.
func TestReloadDecidedAsAnApplyCompletes(t *testing.T) {
	h, dir, reply := stagedTurn(t, approveStep())
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	t.Cleanup(journal.SetApplyHook(func(stage, path string) error {
		if stage == "write" {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
		return nil
	}))
	checkEntered, releaseCheck := gatedCheck(h, okOutcome(t, checkHash))

	applying := applyAsync(h, reply.TurnID)
	<-entered
	reloading := reloadAsync(h, context.Background(), false)
	<-checkEntered

	// Both at once: the apply's last outcome and the check's result.
	close(release)
	releaseCheck()
	a := <-applying
	if a.err != nil || a.reply.State != journal.ChangeSetApplied {
		t.Fatalf("apply = %+v, err %v", a.reply, a.err)
	}
	fileIs(t, dir, "n1.txt", "one\n")
	r := wantReloadReturns(t, reloading)
	if r.err != nil {
		wantBusyApply(t, h, r.err, reply.TurnID)
		wantNoApplyAfterAdmission(t, h, reply.TurnID)
		return
	}
	reloadID := wantAccepted(t, h, r.reply, r.err, checkHash)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
}

// A turn that completes as the check returns: the busy refusal names the
// turn's id read under the lifecycle lock, or the turn having ended first,
// the reload is admitted. An unforced reload never commits while a turn is
// open, so the turn ends normally in both cases.
func TestReloadDecidedAsATurnCompletes(t *testing.T) {
	for i := 0; i < 4; i++ {
		h := enginetest.New(t, enginetest.RosterTOML, soloReplies)
		releaseAuthor := h.Hold("author")
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		waitCount(t, h, wire.EventKindAttemptBegun, 1)
		waitFor(t, "the author's attempt to be in flight", func() bool { return !h.HoldPending("author") })
		checkEntered, releaseCheck := gatedCheck(h, okOutcome(t, checkHash))
		reloading := reloadAsync(h, context.Background(), false)
		<-checkEntered

		// Both at once: the author's answer and the check's result.
		releaseAuthor()
		releaseCheck()
		r := wantReloadReturns(t, reloading)
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		if r.err != nil {
			wantBusyTurn(t, h, r.err, reply.TurnID)
			continue
		}
		reloadID := wantAccepted(t, h, r.reply, r.err, checkHash)
		wantStopped(t, h)
		wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
	}
}

// deliveryAfterNotSent ends a review turn whose author is suspended at delivery
// time, so that the author's delivery, the first scheduled, is refused on the
// spot as not_sent:suspended and r1's, scheduled after it, is in flight. It
// returns the turn and r1's delivery attempt once the journal is quiet.
func deliveryAfterNotSent(t *testing.T) (h *enginetest.Harness, turnID, deliveryID string) {
	t.Helper()
	t.Cleanup(engine.EnableDelivery())
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText)},
		"r1":     {approveStep(), {Kind: fake.StepKindHang}},
	}
	h = enginetest.New(t, reviewRoster("author", "r1"), scripts, enginetest.ClockStart(farFuture))
	checkOK(t, h)
	release := h.Hold("r1")
	turnID = submitReview(t, h, "s1")
	waitCount(t, h, wire.EventKindAttemptBegun, 2)
	waitFor(t, "r1's review to be in flight", func() bool { return !h.HoldPending("r1") })
	// The author's member is suspended before the turn ends: its delivery is
	// refused at delivery time, after the turn's terminal has committed.
	suspendRow(t, h, "local", "llama2", "operator")
	release()
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	waitFor(t, "r1's delivery to be in flight", func() bool { return len(deliveryCalls(h, "r1")) == 1 })
	waitFor(t, "verdicts_delivered", func() bool { return len(deliveredEvents(h)) == 1 })
	deliveryID = deliveryCalls(h, "r1")[0].Envelope.AttemptID

	var authorNotSent, r1Pending bool
	for _, a := range deliveryAttempts(t, h, turnID) {
		switch a.Participant {
		case "author":
			authorNotSent = a.State == "completed" && a.TransportStatus != nil && *a.TransportStatus == "not_sent:suspended"
		case "r1":
			r1Pending = a.ID == deliveryID && a.State == "pending"
		}
	}
	if !authorNotSent || !r1Pending {
		t.Fatalf("delivery attempts = %+v; want the author's not_sent:suspended and r1's pending", deliveryAttempts(t, h, turnID))
	}
	if n := len(deliveryCalls(h, "author")); n != 0 {
		t.Fatalf("%d delivery requests sent to the suspended author", n)
	}
	return h, turnID, deliveryID
}

// A delivery still in flight after an earlier recipient's was refused on the
// spot is a delivery in flight: without force the reload is busy with
// delivery and nothing changes.
func TestReloadBusyWithADeliveryAfterARecipientWasNotSent(t *testing.T) {
	h, turnID, deliveryID := deliveryAfterNotSent(t)
	before := waitEnded(t, h, turnID)
	hello := h.Engine.Hello()
	seq, _ := h.Store.MaxSeq()

	_, err := h.Engine.Reload(context.Background(), false)
	we := wantRefusalDetail(t, err, wire.ErrorCodeBusy, wire.BusyDetailDelivery)
	if we.TurnID != nil {
		t.Fatalf("busy with delivery names a turn: %q", *we.TurnID)
	}
	wantRunUnchanged(t, h, hello, seq)
	wantNotStopped(t, h)
	if calls := h.Adapters["r1"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("the delivery was cancelled by a refused reload: %v", calls)
	}
	if _, found := getHold(t, h, deliveryID); found {
		t.Fatal("a refused reload recorded a hold for the delivery")
	}
	after := waitEnded(t, h, turnID)
	if after.TerminalState != before.TerminalState || after.TerminalReason != before.TerminalReason {
		t.Fatalf("earlier turn changed to %q %q", after.TerminalState, after.TerminalReason)
	}
}

// With force, that delivery is ended as a stop ends it: cancelled at the
// adapter with a hold recorded, while the recipient that was not sent gets
// nothing more.
func TestReloadForceEndsADeliveryAfterARecipientWasNotSent(t *testing.T) {
	h, turnID, deliveryID := deliveryAfterNotSent(t)
	before := waitEnded(t, h, turnID)

	reply, err := h.Engine.Reload(context.Background(), true)
	reloadID := wantAccepted(t, h, reply, err, checkHash)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
	if calls := h.Adapters["r1"].CancelCalls(); len(calls) != 1 || calls[0] != deliveryID {
		t.Fatalf("r1 Cancel calls = %v, want [%s]", calls, deliveryID)
	}
	if _, found := getHold(t, h, deliveryID); !found {
		t.Fatal("no hold for the cancelled delivery")
	}
	if calls := h.Adapters["author"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("author Cancel calls = %v for a delivery that was not sent", calls)
	}
	for _, a := range deliveryAttempts(t, h, turnID) {
		if a.Participant == "author" {
			if _, found := getHold(t, h, a.ID); found {
				t.Fatal("a hold was recorded for the delivery that was not sent")
			}
		}
	}
	after := waitEnded(t, h, turnID)
	if after.TerminalState != before.TerminalState || after.TerminalReason != before.TerminalReason {
		t.Fatalf("earlier turn changed to %q %q", after.TerminalState, after.TerminalReason)
	}
	wantStoppingCarries(t, h, reloadID)
}

// A forced reload with no turn open and a delivery in flight, whose
// transaction stopping the delivery does not commit, fails and changes
// nothing: the delivery is neither held nor cancelled, and the state stays
// running.
func TestReloadWhoseDeliveryStopFailsChangesNothing(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	var fail atomic.Bool
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), {Kind: fake.StepKindHang}},
		"r1":     {approveStep(), ack()},
	}
	h := enginetest.New(t, reviewRoster("author", "r1"), scripts, enginetest.ClockStart(farFuture))
	failHoldWhen(h, &fail)
	checkOK(t, h)
	turn1 := submitReview(t, h, "s1")
	wantEnd(t, h, turn1, engine.StateApproved, "all_approved")
	waitFor(t, "author delivery in flight", func() bool { return len(deliveryCalls(h, "author")) == 1 })
	deliveryID := deliveryCalls(h, "author")[0].Envelope.AttemptID

	fail.Store(true)
	_, err := h.Engine.Reload(context.Background(), true)
	if !errors.Is(err, engine.ErrStopTerminal) {
		t.Fatalf("Reload = %v, want the terminal transaction's failure", err)
	}
	wantNotStopped(t, h)
	if _, found := getHold(t, h, deliveryID); found {
		t.Fatal("the delivery is held though its transaction failed")
	}
	if calls := h.Adapters["author"].CancelCalls(); len(calls) != 0 {
		t.Fatalf("Cancel called: %v", calls)
	}
}

// An unforced reload with two turns open is refused busy and names the
// first; a forced one ends both, in submission order, with engine_stop.
func TestReloadWithTwoOpenTurnsRefusesUnforcedAndForcedEndsBoth(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	t.Cleanup(engine.AdmitRosterTurns())
	h := enginetest.New(t, twoTurnRoster("10"), nil, twoTurnScripts()...)
	checkOK(t, h)
	a, b, reviewA, reviewB := twoHeldTurns(t, h)

	_, err := h.Engine.Reload(context.Background(), false)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.ErrorCodeBusy || we.TurnID == nil || *we.TurnID != a {
		t.Fatalf("unforced Reload = %v, want busy naming %s", err, a)
	}
	wantNotStopped(t, h)

	reply, err := h.Engine.Reload(context.Background(), true)
	reloadID := wantAccepted(t, h, reply, err, checkHash)
	wantStopped(t, h)
	wantReport(t, h, engine.StopReport{Reload: true, ReloadID: reloadID})
	wantStopEnd(t, h, a, "engine_stop")
	wantStopEnd(t, h, b, "engine_stop")
	if got := terminalOrder(h, engine.StateIncomplete); !reflect.DeepEqual(got, []string{a, b}) {
		t.Fatalf("turns ended in order %v, want [%s %s]", got, a, b)
	}
	cancels := h.Adapters["r1"].CancelCalls()
	if !slices.Contains(cancels, reviewA) || !slices.Contains(cancels, reviewB) {
		t.Fatalf("Cancel calls %v, want both %s and %s", cancels, reviewA, reviewB)
	}
}
