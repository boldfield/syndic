package engine_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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

const reloadHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeExecutable writes an executable file and returns its path and identity.
func fakeExecutable(t *testing.T) (string, reload.Identity) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "syndicd")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	id, err := reload.Identify(func() (string, error) { return path, nil })
	if err != nil {
		t.Fatal(err)
	}
	return path, id
}

func reloadOKCheck(id reload.Identity) func(context.Context) reload.Outcome {
	return func(context.Context) reload.Outcome {
		return reload.Outcome{OK: true, Hash: reloadHash, Identity: id}
	}
}

type reloadResult struct {
	reply wire.ReloadAcceptedReply
	err   error
}

func reloadAsync(h *enginetest.Harness, force bool) <-chan reloadResult {
	done := make(chan reloadResult, 1)
	go func() {
		r, err := h.Engine.Reload(context.Background(), force)
		done <- reloadResult{r, err}
	}()
	return done
}

func wantReload(t *testing.T, done <-chan reloadResult) reloadResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("Reload did not return")
		return reloadResult{}
	}
}

func wantStopped(t *testing.T, h *enginetest.Harness) engine.StopReport {
	t.Helper()
	select {
	case <-h.Engine.Stopped():
	case <-time.After(10 * time.Second):
		t.Fatal("the stop never completed")
	}
	return h.Engine.StopReport()
}

func wantStoppingEventReload(t *testing.T, h *enginetest.Harness, want string) {
	t.Helper()
	for _, ev := range h.Events() {
		if ev.Kind != wire.EventKindEngineStopping {
			continue
		}
		body := ev.Payload.(*wire.EvEngineStopping)
		if body.ReloadID != want {
			t.Fatalf("engine_stopping reload_id = %q, want %q", body.ReloadID, want)
		}
		return
	}
	t.Fatal("no engine_stopping event")
}

func TestReloadAdmittedIdleRunsTheStopAndReportsPending(t *testing.T) {
	_, id := fakeExecutable(t)
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(reloadOKCheck(id)))
	runID := h.Engine.Hello().RunID
	r := wantReload(t, reloadAsync(h, false))
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.reply.RunID != runID || len(r.reply.ReloadID) != 32 || r.reply.RosterFileSHA256 != reloadHash {
		t.Fatalf("reply = %+v", r.reply)
	}
	rep := wantStopped(t, h)
	if rep.Err != nil || !rep.Reload || rep.ReloadID != r.reply.ReloadID {
		t.Fatalf("report = %+v", rep)
	}
	wantStoppingEventReload(t, h, r.reply.ReloadID)
	_, err := h.Engine.Submit(soloReq("s1"))
	_ = wantRefusal(t, err, wire.ErrorCodeStopping)
	_, err = h.Engine.Reload(context.Background(), false)
	_ = wantRefusal(t, err, wire.ErrorCodeStopping)
}

func TestReloadIDsDiffer(t *testing.T) {
	_, id := fakeExecutable(t)
	a := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(reloadOKCheck(id)))
	b := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(reloadOKCheck(id)))
	ra, rb := wantReload(t, reloadAsync(a, false)), wantReload(t, reloadAsync(b, false))
	if ra.err != nil || rb.err != nil || ra.reply.ReloadID == rb.reply.ReloadID {
		t.Fatalf("ids %+v %+v", ra, rb)
	}
}

func TestReloadRefusalsLeaveTheRunUnchanged(t *testing.T) {
	_, id := fakeExecutable(t)
	cases := []struct {
		name   string
		out    reload.Outcome
		code   string
		detail string
	}{
		{"invalid", reload.Outcome{Refusals: []string{"a", "b"}, Identity: id}, wire.ErrorCodeRosterInvalid, ""},
		{"no executable", reload.Outcome{Detail: reload.DetailNoExecutable}, wire.ErrorCodeReloadUnavailable, "no_executable"},
		{"not started", reload.Outcome{Detail: reload.DetailCheckNotStarted}, wire.ErrorCodeReloadUnavailable, "check_not_started"},
		{"timeout", reload.Outcome{Detail: reload.DetailCheckTimeout}, wire.ErrorCodeReloadUnavailable, "check_timeout"},
		{"output", reload.Outcome{Detail: reload.DetailCheckOutput}, wire.ErrorCodeReloadUnavailable, "check_output"},
		{"error", reload.Outcome{Detail: reload.DetailCheckError}, wire.ErrorCodeReloadUnavailable, "check_error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(func(context.Context) reload.Outcome { return c.out }))
			before := h.Engine.Hello()
			events := len(h.Events())
			_, err := h.Engine.Reload(context.Background(), false)
			we := wantRefusal(t, err, c.code)
			if c.detail != "" && (we.Detail == nil || *we.Detail != c.detail) {
				t.Fatalf("detail = %v, want %q", we.Detail, c.detail)
			}
			if c.code == wire.ErrorCodeRosterInvalid && len(we.Refusals) != 2 {
				t.Fatalf("refusals = %v", we.Refusals)
			}
			after := h.Engine.Hello()
			if after.RunID != before.RunID || *after.ManifestHash != *before.ManifestHash || len(h.Events()) != events {
				t.Fatalf("the run changed: %+v -> %+v, %d -> %d events", before, after, events, len(h.Events()))
			}
			if err := h.Engine.RefuseIfStopping(); err != nil {
				t.Fatalf("the engine is stopping: %v", err)
			}
		})
	}
}

func TestReloadExecutableReplacedBeforeAdmission(t *testing.T) {
	path, id := fakeExecutable(t)
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(func(context.Context) reload.Outcome {
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Error(err)
		}
		return reload.Outcome{OK: true, Hash: reloadHash, Identity: id}
	}))
	_, err := h.Engine.Reload(context.Background(), false)
	we := wantRefusal(t, err, wire.ErrorCodeReloadUnavailable)
	if we.Detail == nil || *we.Detail != "executable_changed" {
		t.Fatalf("detail = %v", we.Detail)
	}
	if err := h.Engine.RefuseIfStopping(); err != nil {
		t.Fatalf("the engine is stopping: %v", err)
	}
}

func TestReloadTwoAtOnceOneProceeds(t *testing.T) {
	_, id := fakeExecutable(t)
	entered, release := make(chan struct{}), make(chan struct{})
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(func(context.Context) reload.Outcome {
		entered <- struct{}{}
		<-release
		return reload.Outcome{OK: true, Hash: reloadHash, Identity: id}
	}))
	first := reloadAsync(h, false)
	<-entered
	_, err := h.Engine.Reload(context.Background(), false)
	we := wantRefusal(t, err, wire.ErrorCodeBusy)
	if we.Detail == nil || *we.Detail != "reload" {
		t.Fatalf("detail = %v", we.Detail)
	}
	close(release)
	if r := wantReload(t, first); r.err != nil {
		t.Fatal(r.err)
	}
	_, err = h.Engine.Reload(context.Background(), false)
	_ = wantRefusal(t, err, wire.ErrorCodeStopping)
	wantStopped(t, h)
	if n := countEvents(h, wire.EventKindEngineStopping); n != 1 {
		t.Fatalf("%d engine_stopping events", n)
	}
}

func TestReloadSubmitIsAdmittedDuringTheCheck(t *testing.T) {
	_, id := fakeExecutable(t)
	entered, release := make(chan struct{}), make(chan struct{})
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("the answer")}},
		enginetest.WithReloadCheck(func(context.Context) reload.Outcome {
			entered <- struct{}{}
			<-release
			return reload.Outcome{OK: true, Hash: reloadHash, Identity: id}
		}))
	done := reloadAsync(h, false)
	<-entered
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatalf("submit during the check: %v", err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	close(release)
	if r := wantReload(t, done); r.err != nil {
		t.Fatalf("reload: %v", r.err)
	}
}

func TestReloadStopSignalDuringTheCheck(t *testing.T) {
	_, id := fakeExecutable(t)
	entered := make(chan struct{})
	killed := make(chan struct{})
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(func(ctx context.Context) reload.Outcome {
		close(entered)
		<-ctx.Done()
		close(killed)
		return reload.Outcome{Canceled: true, Identity: id}
	}))
	done := reloadAsync(h, false)
	<-entered
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-killed:
	case <-time.After(10 * time.Second):
		t.Fatal("the check was not cancelled")
	}
	r := wantReload(t, done)
	_ = wantRefusal(t, r.err, wire.ErrorCodeStopping)
	rep := wantStopped(t, h)
	if rep.Reload || rep.ReloadID != "" {
		t.Fatalf("report = %+v, want no reload", rep)
	}
	wantStoppingEventReload(t, h, "")
}

func TestReloadSignalAfterAdmissionClearsPending(t *testing.T) {
	_, id := fakeExecutable(t)
	h, turnID, _ := inReview(t, enginetest.WithReloadCheck(reloadOKCheck(id)), enginetest.BlockingCancel())
	t.Cleanup(h.ReleaseBlockingCancel)
	r := wantReload(t, reloadAsync(h, true))
	if r.err != nil {
		t.Fatal(r.err)
	}
	waitFor(t, "adapter Cancel", func() bool { return len(h.Adapters["reviewer"].CancelCalls()) == 1 })
	select {
	case <-h.Engine.Stopped():
		t.Fatal("the stop is over before the cancel returned")
	default:
	}
	signalled := stopAsync(h, context.Background())
	waitFor(t, "the signal to clear the pending reload", func() bool { return !engine.ReloadPending(h.Engine) })
	h.ReleaseBlockingCancel()
	if err := wantStopReturns(t, signalled); err != nil {
		t.Fatal(err)
	}
	rep := wantStopped(t, h)
	if rep.Err != nil || rep.Reload || rep.ReloadID != "" {
		t.Fatalf("report = %+v, want a stop with no replacement", rep)
	}
	wantStopEnd(t, h, turnID, "engine_stop")
}

// wantBusyTurn asserts a busy refusal that names turnID.
func wantBusyTurn(t *testing.T, err error, turnID string) {
	t.Helper()
	we := wantRefusal(t, err, wire.ErrorCodeBusy)
	if we.TurnID == nil || *we.TurnID != turnID {
		t.Fatalf("busy names %v, want %s", we.TurnID, turnID)
	}
}

// wantNotReloading asserts the engine took no step towards a stop.
func wantNotReloading(t *testing.T, h *enginetest.Harness) {
	t.Helper()
	if err := h.Engine.RefuseIfStopping(); err != nil {
		t.Fatalf("the engine is stopping: %v", err)
	}
	if engine.ReloadPending(h.Engine) {
		t.Fatal("a reload is pending")
	}
}

// A turn open in each of selecting, an author attempt in flight and waiting
// between retries makes an unforced reload busy with the turn's id, and the
// turn completes normally afterwards.
func TestReloadBusyWithOpenTurnInEachStateAndCompletes(t *testing.T) {
	_, id := fakeExecutable(t)
	t.Run("selecting", func(t *testing.T) {
		h := enginetest.New(t, selectorRoster("", ""), reviewedScripts(), enginetest.WithReloadCheck(reloadOKCheck(id)))
		release := holdSelection(h)
		defer release()
		reply, err := h.Engine.Submit(selectReq("s1", "what is the answer?"))
		if err != nil || reply.State != wire.StateSelecting {
			t.Fatalf("submit: %+v, %v", reply, err)
		}
		_, err = h.Engine.Reload(context.Background(), false)
		wantBusyTurn(t, err, reply.TurnID)
		wantNotReloading(t, h)
		release()
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		wantNotReloading(t, h)
	})
	t.Run("author in flight", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("the answer")}},
			enginetest.WithReloadCheck(reloadOKCheck(id)))
		release := h.Hold("author")
		defer release()
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		waitCount(t, h, wire.EventKindAttemptBegun, 1)
		waitFor(t, "the author attempt in flight", func() bool { return !h.HoldPending("author") })
		_, err = h.Engine.Reload(context.Background(), false)
		wantBusyTurn(t, err, reply.TurnID)
		wantNotReloading(t, h)
		release()
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		wantNotReloading(t, h)
	})
	t.Run("waiting between retries", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(60000), enginetest.Reply("the answer")}},
			enginetest.WithRand(constReader(0)), enginetest.WithReloadCheck(reloadOKCheck(id)))
		reply, err := h.Engine.Submit(soloReq("s1"))
		if err != nil {
			t.Fatal(err)
		}
		awaitWaits(t, h, 1)
		_, err = h.Engine.Reload(context.Background(), false)
		wantBusyTurn(t, err, reply.TurnID)
		wantNotReloading(t, h)
		h.Clock.Advance(60 * time.Second)
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		wantNotReloading(t, h)
	})
}

// A forced reload with a turn open ends it incomplete engine_stop through
// the terminal path with no terminal delivery, holds the attempt in flight
// as a stop holds it, and a repeated submission still receives its stored
// reply while a new one is refused stopping.
func TestReloadForceEndsOpenTurnIncompleteEngineStop(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	_, id := fakeExecutable(t)
	h := enginetest.New(t, reviewRosterWithStopGrace("author", "5s", "reviewer"), stopScripts(), enginetest.WithReloadCheck(reloadOKCheck(id)))
	h.Hold("reviewer")
	req := wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?"}
	stored, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	turnID := stored.TurnID
	waitCount(t, h, wire.EventKindAttemptBegun, 2)
	waitFor(t, "the reviewer attempt in flight", func() bool { return !h.HoldPending("reviewer") })
	reviewerAttempt := attemptsOf(h, turnID, "reviewer")[0]

	r := wantReload(t, reloadAsync(h, true))
	if r.err != nil {
		t.Fatal(r.err)
	}
	rep := wantStopped(t, h)
	if rep.Err != nil || !rep.Reload || rep.ReloadID != r.reply.ReloadID {
		t.Fatalf("report = %+v", rep)
	}
	wantStopEnd(t, h, turnID, "engine_stop")
	wantStoppingEventReload(t, h, r.reply.ReloadID)
	// The author's candidate is not delivered: a stop sends no terminal
	// delivery.
	if n := len(deliveryCalls(h, "author")); n != 0 {
		t.Fatalf("%d terminal deliveries sent for the forced turn", n)
	}
	// The reviewer's attempt was in flight: it is cancelled and its hold
	// recorded as a stop records them.
	cancelled := false
	for _, c := range h.Adapters["reviewer"].CancelCalls() {
		cancelled = cancelled || c == reviewerAttempt
	}
	if !cancelled {
		t.Fatalf("attempt %s got no Cancel: %v", reviewerAttempt, h.Adapters["reviewer"].CancelCalls())
	}
	if _, found := getHold(t, h, reviewerAttempt); !found {
		t.Fatal("no hold for the attempt in flight")
	}

	turns := turnsOf(t, h)
	replay, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !reflect.DeepEqual(replay, stored) {
		t.Fatalf("replay = %+v, want the stored reply %+v", replay, stored)
	}
	_, err = h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "another question"})
	_ = wantRefusal(t, err, wire.ErrorCodeStopping)
	if n := turnsOf(t, h); n != turns {
		t.Fatalf("%d turns after the replay and the refusal, want %d", n, turns)
	}
}

// The forced turn's end is decided under the lock of admission: a deadline
// that fires while admission holds the lock finds the turn already ended
// engine_stop and cannot end it for a reason of its own.
func TestReloadForceEndsTheTurnUnderTheAdmissionLock(t *testing.T) {
	_, id := fakeExecutable(t)
	r := &hookReader{}
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("the answer")}},
		enginetest.WithRand(r), enginetest.WithReloadCheck(reloadOKCheck(id)))
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	waitFor(t, "the author attempt in flight", func() bool { return !h.HoldPending("author") })
	// Up to just before the attempt's deadline, every timer runs freely.
	deadline := h.Clock.Now().Add(300 * time.Second)
	h.Clock.Advance(299 * time.Second)
	if row, err := h.Store.GetTurn(reply.TurnID); err != nil || row.TerminalState != "" {
		t.Fatalf("the turn is not open before its attempt's deadline: %+v, %v", row, err)
	}
	advanced := make(chan struct{})
	r.arm(func() {
		// The reload id is drawn under the lock of admission: fire the
		// attempt's deadline now, and wait until the clock has reached it,
		// so its callback is queued on the lock.
		go func() { h.Clock.Advance(2 * time.Second); close(advanced) }()
		waitFor(t, "the attempt deadline to fire", func() bool { return !h.Clock.Now().Before(deadline) })
	})
	res, err := h.Engine.Reload(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	// The turn's end and engine_stopping were committed by admission, before
	// Reload returned and before the deadline's callback could have the lock.
	select {
	case <-h.Engine.Stopping():
	default:
		t.Fatal("engine_stopping is not journaled when Reload returns")
	}
	wantStopEnd(t, h, reply.TurnID, "engine_stop")
	<-advanced
	release()
	if rep := wantStopped(t, h); rep.Err != nil || !rep.Reload || rep.ReloadID != res.ReloadID {
		t.Fatalf("report = %+v", rep)
	}
	wantStopEnd(t, h, reply.TurnID, "engine_stop")
}

// changeSetOf reads the change set of a turn.
func changeSetOf(t *testing.T, h *enginetest.Harness, turnID string) journal.ChangeSet {
	t.Helper()
	cs, err := h.Store.ChangeSetForTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// hookReader is a random source that calls a hook armed by the test on its
// next read.
type hookReader struct {
	hook atomic.Pointer[func()]
}

func (r *hookReader) arm(f func()) { r.hook.Store(&f) }

func (r *hookReader) Read(p []byte) (int, error) {
	if f := r.hook.Swap(nil); f != nil {
		(*f)()
	}
	return rand.Read(p)
}

// A forced reload with a turn waiting between retries ends it as a stop does:
// no hold, no unknown mark, and nothing more is sent.
func TestReloadForceWhileWaitingRecordsNoHold(t *testing.T) {
	_, id := fakeExecutable(t)
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {throttledAfter(60000), enginetest.Reply("never asked")}},
		enginetest.WithRand(constReader(0)), enginetest.WithReloadCheck(reloadOKCheck(id)))
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitWaits(t, h, 1)
	a := attemptRow(t, h, reply.TurnID)
	r := wantReload(t, reloadAsync(h, true))
	if r.err != nil {
		t.Fatal(r.err)
	}
	if rep := wantStopped(t, h); !rep.Reload {
		t.Fatalf("report = %+v", rep)
	}
	wantStopEnd(t, h, reply.TurnID, "engine_stop")
	wantNotSent(t, h, a)
	if hasUnknown(h, a.ID) {
		t.Fatal("a waiting attempt was marked unknown")
	}
	if _, found := getHold(t, h, a.ID); found {
		t.Fatal("a waiting attempt left a hold")
	}
}

// A delivery in flight makes an unforced reload busy with delivery; with
// force it is ended as a stop ends it: cancelled with a hold, the turn the
// engine had open ended engine_stop with no delivery of its own, and the
// delivered turn's own end unchanged.
func TestReloadBusyWithDeliveryUnforcedAndForcedEndsIt(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	_, id := fakeExecutable(t)
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), {Kind: fake.StepKindHang}, {Kind: fake.StepKindHang}},
		"r1":     {approveStep(), ack()},
	}
	h := enginetest.New(t, reviewRoster("author", "r1"), scripts, enginetest.ClockStart(farFuture), enginetest.WithReloadCheck(reloadOKCheck(id)))
	turn1 := submitReview(t, h, "s1")
	wantEnd(t, h, turn1, engine.StateApproved, "all_approved")
	before := waitEnded(t, h, turn1)
	waitFor(t, "author delivery in flight", func() bool { return len(deliveryCalls(h, "author")) == 1 })
	deliveryID := deliveryCalls(h, "author")[0].Envelope.AttemptID

	_, err := h.Engine.Reload(context.Background(), false)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBusy, "delivery")
	wantNotReloading(t, h)

	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "next question"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.Engine.Reload(context.Background(), false)
	wantBusyTurn(t, err, reply.TurnID)

	r := wantReload(t, reloadAsync(h, true))
	if r.err != nil {
		t.Fatal(r.err)
	}
	if rep := wantStopped(t, h); !rep.Reload || rep.ReloadID != r.reply.ReloadID {
		t.Fatalf("report = %+v", rep)
	}
	wantStopEnd(t, h, reply.TurnID, "engine_stop")
	cancelled := false
	for _, c := range h.Adapters["author"].CancelCalls() {
		cancelled = cancelled || c == deliveryID
	}
	if !cancelled {
		t.Fatalf("delivery %s got no Cancel: %v", deliveryID, h.Adapters["author"].CancelCalls())
	}
	if _, found := getHold(t, h, deliveryID); !found {
		t.Fatal("no hold for the cancelled delivery")
	}
	if n := len(deliveryCalls(h, "author")); n != 1 {
		t.Fatalf("%d deliveries sent, want only the one in flight", n)
	}
	after := waitEnded(t, h, turn1)
	if after.TerminalState != before.TerminalState || after.TerminalReason != before.TerminalReason {
		t.Fatalf("delivered turn changed to %q %q", after.TerminalState, after.TerminalReason)
	}
}

// During an apply a reload is busy with apply whatever force is, at the three
// stages of the apply: the file phase (once the apply is open, before the
// workspace is touched), the apply-time listing and an effect dispatch; the
// apply then completes, and a reload after it is admitted.
func TestReloadBusyWithApplyWhateverForce(t *testing.T) {
	_, id := fakeExecutable(t)
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("files force=%v", force), func(t *testing.T) {
			entered, release := make(chan string), make(chan struct{})
			h, dir, reply := stagedTurn(t, approveStep(), enginetest.WithReloadCheck(reloadOKCheck(id)))
			wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
			// Block at a file's write: apply_started is durable and the
			// file's outcome is still to be recorded.
			var armed atomic.Bool
			armed.Store(true)
			t.Cleanup(journal.SetApplyHook(func(stage, path string) error {
				if stage == "write" && armed.CompareAndSwap(true, false) {
					entered <- path
					<-release
				}
				return nil
			}))
			done := make(chan error, 1)
			go func() { _, err := h.Engine.Apply(reply.TurnID); done <- err }()
			<-entered
			if cs := changeSetOf(t, h, reply.TurnID); cs.State == journal.ChangeSetAppliable {
				t.Fatalf("force=%v: the apply has not started: %+v", force, cs)
			}
			_, err := h.Engine.Reload(context.Background(), force)
			we := wantRefusalDetail(t, err, wire.ErrorCodeBusy, "apply")
			if we.TurnID == nil || *we.TurnID != reply.TurnID {
				t.Fatalf("force=%v: busy names %v", force, we.TurnID)
			}
			wantNotReloading(t, h)
			close(release)
			if err := <-done; err != nil {
				t.Fatalf("force=%v: the apply failed: %v", force, err)
			}
			fileIs(t, dir, "n1.txt", "one\n")
			if cs := changeSetOf(t, h, reply.TurnID); cs.State != journal.ChangeSetApplied {
				t.Fatalf("force=%v: change set %s after the apply", force, cs.State)
			}
			r := wantReload(t, reloadAsync(h, force))
			if r.err != nil {
				t.Fatal(r.err)
			}
			_, err = h.Engine.Apply(reply.TurnID)
			_ = wantRefusal(t, err, wire.ErrorCodeStopping)
		})
		for _, stage := range []string{"listing", "dispatch"} {
			t.Run(fmt.Sprintf("%s force=%v", stage, force), func(t *testing.T) {
				var armed atomic.Bool
				entered, release := make(chan struct{}), make(chan struct{})
				block := func() {
					if armed.CompareAndSwap(true, false) {
						entered <- struct{}{}
						<-release
					}
				}
				c := mcpCallHarness{opts: []enginetest.Option{enginetest.WithReloadCheck(reloadOKCheck(id))}}
				if stage == "listing" {
					c.listErr = func(context.Context, string) error { block(); return nil }
				} else {
					c.reply = func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply { block(); return okReply(ctx, req) }
				}
				h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
				armed.Store(true)
				done := make(chan error, 1)
				go func() { _, err := h.Engine.Apply(turn); done <- err }()
				<-entered
				_, err := h.Engine.Reload(context.Background(), force)
				we := wantRefusalDetail(t, err, wire.ErrorCodeBusy, "apply")
				if we.TurnID == nil || *we.TurnID != turn {
					t.Fatalf("%s, force=%v: busy names %v", stage, force, we.TurnID)
				}
				close(release)
				if err := <-done; err != nil {
					t.Fatalf("%s, force=%v: the apply failed: %v", stage, force, err)
				}
				wantStates(t, effectSet(t, h, turn), journal.EffectSetApplied, "done")
				r := wantReload(t, reloadAsync(h, force))
				if r.err != nil {
					t.Fatal(r.err)
				}
			})
		}
	}
}

// A reload that reaches admission while the engine is probing is refused
// probing and changes nothing.
func TestReloadDuringProbingIsRefused(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	e := env.newEngine(nil)
	var err error
	var ran bool
	env.spies["author"].onProbe = func(string) {
		if !ran {
			ran = true
			_, err = e.Reload(context.Background(), true)
		}
	}
	if serr := e.Start(); serr != nil {
		t.Fatal(serr)
	}
	if !ran {
		t.Fatal("the probe hook never ran")
	}
	_ = wantRefusal(t, err, wire.ErrorCodeProbing)
	if e.RefuseIfStopping() != nil || engine.ReloadPending(e) {
		t.Fatal("the refused reload changed the engine")
	}
}

func TestReloadBeforeStartIsRefused(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.NoStart())
	if _, err := h.Engine.Reload(context.Background(), false); err == nil {
		t.Fatal("a reload of an engine that has not started was accepted")
	}
}

// An invalid roster is refused with its lines, journals nothing, and a submit
// afterwards runs under the old roster.
func TestReloadInvalidRosterLeavesTheOldRosterRunning(t *testing.T) {
	_, id := fakeExecutable(t)
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("the answer")}},
		enginetest.WithReloadCheck(func(context.Context) reload.Outcome {
			return reload.Outcome{Refusals: []string{"line one", "line two"}, Identity: id}
		}))
	before := h.Engine.Hello()
	events := len(h.Events())
	_, err := h.Engine.Reload(context.Background(), false)
	we := wantRefusal(t, err, wire.ErrorCodeRosterInvalid)
	if len(we.Refusals) != 2 || we.Refusals[0] != "line one" || we.Refusals[1] != "line two" {
		t.Fatalf("refusals = %q", we.Refusals)
	}
	if n := len(h.Events()); n != events {
		t.Fatalf("%d events, was %d", n, events)
	}
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatalf("submit after the refusal: %v", err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	if h.Engine.Hello().RunID != before.RunID {
		t.Fatal("the run changed")
	}
}

// A requesting client that is gone once the reload is admitted does not stop
// it: with the stop still in flight the caller's context ends, and the stop
// runs to its end with the reload pending.
func TestReloadCompletesWhenTheCallerGoesAfterAdmission(t *testing.T) {
	_, id := fakeExecutable(t)
	h, turnID, _ := inReview(t, enginetest.WithReloadCheck(reloadOKCheck(id)), enginetest.BlockingCancel())
	t.Cleanup(h.ReleaseBlockingCancel)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reply, err := h.Engine.Reload(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "adapter Cancel", func() bool { return len(h.Adapters["reviewer"].CancelCalls()) == 1 })
	select {
	case <-h.Engine.Stopped():
		t.Fatal("the stop is over before the cancel returned")
	default:
	}
	cancel()
	h.ReleaseBlockingCancel()
	rep := wantStopped(t, h)
	if rep.Err != nil || !rep.Reload || rep.ReloadID != reply.ReloadID {
		t.Fatalf("report = %+v", rep)
	}
	wantStopEnd(t, h, turnID, "engine_stop")
}

// A stop whose terminal transaction cannot commit is answered with the
// error and reported to the owner as failed with no reload pending; an
// explicit Stop retries it, and the report then says the stop is complete.
func TestReloadStopThatFailsIsReported(t *testing.T) {
	_, id := fakeExecutable(t)
	h, turnID, _ := inReview(t, enginetest.WithReloadCheck(reloadOKCheck(id)))
	if _, err := h.DB.Conn().Exec(`CREATE TRIGGER no_terminal BEFORE UPDATE OF terminal_state ON turns
		BEGIN SELECT RAISE(ABORT, 'no terminal'); END`); err != nil {
		t.Fatal(err)
	}
	r := wantReload(t, reloadAsync(h, true))
	var we *wire.Error
	if r.err == nil || errors.As(r.err, &we) {
		t.Fatalf("reload = %+v, %v; want the stop's error", r.reply, r.err)
	}
	rep := wantStopped(t, h)
	if rep.Err == nil || rep.Reload || rep.ReloadID != "" {
		t.Fatalf("report = %+v, want a failed stop with no reload", rep)
	}
	_, err := h.Engine.Submit(soloReq("s2"))
	_ = wantRefusal(t, err, wire.ErrorCodeStopping)
	if _, err := h.DB.Conn().Exec(`DROP TRIGGER no_terminal`); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	wantStopEnd(t, h, turnID, "engine_stop")
	if rep := h.Engine.StopReport(); rep.Err != nil || rep.Reload || rep.ReloadID != "" {
		t.Fatalf("report after the retry = %+v, want a complete stop with no reload", rep)
	}
}

// A stop signal during the check does not return before the cancelled check
// has gone: the owner may exit once the stop is reported.
func TestReloadStopSignalJoinsTheCancelledCheck(t *testing.T) {
	_, id := fakeExecutable(t)
	seen, cleanup := make(chan struct{}), make(chan struct{})
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(func(ctx context.Context) reload.Outcome {
		<-ctx.Done()
		close(seen)
		<-cleanup
		return reload.Outcome{Canceled: true, Identity: id}
	}))
	done := reloadAsync(h, false)
	waitFor(t, "the check", func() bool { return h.Engine.RefuseIfStopping() == nil && engine.ReloadChecking(h.Engine) })
	stopped := stopAsync(h, context.Background())
	<-seen
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned (%v) before the cancelled check was over", err)
	case <-h.Engine.Stopped():
		t.Fatal("the stop was reported before the cancelled check was over")
	case <-time.After(100 * time.Millisecond):
	}
	close(cleanup)
	if err := wantStopReturns(t, stopped); err != nil {
		t.Fatal(err)
	}
	_ = wantRefusal(t, wantReload(t, done).err, wire.ErrorCodeStopping)
	wantStopped(t, h)
}

// A stop signal after the stop is reported and before the owner replaces the
// image clears the report's reload.
func TestReloadSignalAfterTheStopClearsTheReport(t *testing.T) {
	_, id := fakeExecutable(t)
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithReloadCheck(reloadOKCheck(id)))
	if r := wantReload(t, reloadAsync(h, false)); r.err != nil {
		t.Fatal(r.err)
	}
	if rep := wantStopped(t, h); !rep.Reload {
		t.Fatalf("report = %+v", rep)
	}
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rep := h.Engine.StopReport(); rep.Reload || rep.ReloadID != "" || rep.Err != nil {
		t.Fatalf("report = %+v, want no replacement", rep)
	}
}

// A stop signal during the check ends the open turn under the same hold of
// the lock that moves the engine to stopping: an author that returns while
// the cancelled check is still being joined cannot end the turn for a reason
// of its own.
func TestReloadStopSignalDuringTheCheckEndsTheTurnAtOnce(t *testing.T) {
	_, id := fakeExecutable(t)
	seen, cleanup := make(chan struct{}), make(chan struct{})
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("the answer")}},
		enginetest.WithReloadCheck(func(ctx context.Context) reload.Outcome {
			<-ctx.Done()
			close(seen)
			<-cleanup
			return reload.Outcome{Canceled: true, Identity: id}
		}))
	// A failure leaves the check free to end before the harness stops.
	var once sync.Once
	closeCleanup := func() { once.Do(func() { close(cleanup) }) }
	t.Cleanup(closeCleanup)
	release := h.Hold("author")
	defer release()
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	waitFor(t, "the author attempt in flight", func() bool { return !h.HoldPending("author") })
	done := reloadAsync(h, false)
	waitFor(t, "the check", func() bool { return engine.ReloadChecking(h.Engine) })
	stopped := stopAsync(h, context.Background())
	<-seen
	// The check is cancelled and not yet over: the turn has already ended
	// engine_stop and engine_stopping is journaled.
	_ = wantRefusal(t, h.Engine.RefuseIfStopping(), wire.ErrorCodeStopping)
	select {
	case <-h.Engine.Stopping():
	case <-time.After(5 * time.Second):
		t.Fatal("engine_stopping is not journaled while the check is joined")
	}
	wantStopEnd(t, h, reply.TurnID, "engine_stop")
	// The author returns while the check is still being joined.
	release()
	closeCleanup()
	if err := wantStopReturns(t, stopped); err != nil {
		t.Fatal(err)
	}
	_ = wantRefusal(t, wantReload(t, done).err, wire.ErrorCodeStopping)
	if rep := wantStopped(t, h); rep.Err != nil || rep.Reload {
		t.Fatalf("report = %+v", rep)
	}
	wantStopEnd(t, h, reply.TurnID, "engine_stop")
}

// A stop signal during the check gives the cancellations stop_grace whatever
// the check does: the grace expires and the journal closes while the
// cancelled check is still being joined, so a Cancel that confirms after the
// grace leaves its hold in place. The stop is still reported only once the
// check is over.
func TestReloadStopSignalDuringTheCheckKeepsTheGrace(t *testing.T) {
	_, id := fakeExecutable(t)
	seen, cleanup := make(chan struct{}), make(chan struct{})
	h, turnID, attemptID := inReview(t, enginetest.BlockingCancel(),
		enginetest.WithReloadCheck(func(ctx context.Context) reload.Outcome {
			<-ctx.Done()
			close(seen)
			<-cleanup
			return reload.Outcome{Canceled: true, Identity: id}
		}))
	t.Cleanup(h.ReleaseBlockingCancel)
	var once sync.Once
	closeCleanup := func() { once.Do(func() { close(cleanup) }) }
	t.Cleanup(closeCleanup)

	done := reloadAsync(h, false)
	waitFor(t, "the check", func() bool { return engine.ReloadChecking(h.Engine) })
	stopped := stopAsync(h, context.Background())
	<-seen
	waitFor(t, "adapter Cancel", func() bool { return len(h.Adapters["reviewer"].CancelCalls()) == 1 })
	if hold, found := getHold(t, h, attemptID); !found || hold.ReleasedAt != nil {
		t.Fatalf("hold = %+v, found %v; want held while Cancel is out", hold, found)
	}

	// The grace expires while the check's cleanup is still blocked.
	h.Clock.Advance(stopGrace + time.Second)
	waitFor(t, "the journal to close at the end of the grace", func() bool { return engine.JournalClosed(h.Engine) })
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned (%v) before the cancelled check was over", err)
	case <-h.Engine.Stopped():
		t.Fatal("the stop was reported before the cancelled check was over")
	default:
	}
	// A Cancel that confirms after the grace writes nothing.
	events := len(h.Events())
	h.ReleaseBlockingCancel()

	closeCleanup()
	if err := wantStopReturns(t, stopped); err != nil {
		t.Fatal(err)
	}
	_ = wantRefusal(t, wantReload(t, done).err, wire.ErrorCodeStopping)
	if rep := wantStopped(t, h); rep.Err != nil || rep.Reload {
		t.Fatalf("report = %+v", rep)
	}
	wantStopEnd(t, h, turnID, "engine_stop")
	if hold, found := getHold(t, h, attemptID); !found || hold.ReleasedAt != nil {
		t.Fatalf("hold = %+v, found %v; want unreleased after the grace", hold, found)
	}
	if n := len(h.Events()); n != events {
		t.Fatalf("%d events after the grace, want %d", n, events)
	}
}
