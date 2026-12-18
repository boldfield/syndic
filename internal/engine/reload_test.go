package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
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

func TestReloadBusyWithOpenTurnUnforcedAndCompletes(t *testing.T) {
	_, id := fakeExecutable(t)
	h, turnID, _ := inReview(t, enginetest.WithReloadCheck(reloadOKCheck(id)))
	_, err := h.Engine.Reload(context.Background(), false)
	we := wantRefusal(t, err, wire.ErrorCodeBusy)
	if we.TurnID == nil || *we.TurnID != turnID {
		t.Fatalf("busy names %v, want %s", we.TurnID, turnID)
	}
	if err := h.Engine.RefuseIfStopping(); err != nil {
		t.Fatal(err)
	}
	if h.Engine.StopReport().Reload {
		t.Fatal("a reload is pending")
	}
}

func TestReloadForceEndsOpenTurnIncompleteEngineStop(t *testing.T) {
	_, id := fakeExecutable(t)
	h, turnID, _ := inReview(t, enginetest.WithReloadCheck(reloadOKCheck(id)))
	r := wantReload(t, reloadAsync(h, true))
	if r.err != nil {
		t.Fatal(r.err)
	}
	rep := wantStopped(t, h)
	if !rep.Reload || rep.ReloadID != r.reply.ReloadID {
		t.Fatalf("report = %+v", rep)
	}
	wantStopEnd(t, h, turnID, "engine_stop")
	wantStoppingEventReload(t, h, r.reply.ReloadID)
	// A repeated submission still receives its stored reply.
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: sp("readreview")})
	if err == nil && reply.TurnID != turnID {
		t.Fatalf("replay returned turn %q", reply.TurnID)
	}
}

func TestReloadBusyWithApplyWhateverForce(t *testing.T) {
	_, id := fakeExecutable(t)
	for _, force := range []bool{false, true} {
		entered, release := make(chan string), make(chan struct{})
		h, _, reply := stagedTurn(t, approveStep(),
			enginetest.WithReloadCheck(reloadOKCheck(id)),
			enginetest.WithBeforeApply(func(turnID string) {
				entered <- turnID
				<-release
			}))
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		done := make(chan error, 1)
		go func() { _, err := h.Engine.Apply(reply.TurnID); done <- err }()
		<-entered
		_, err := h.Engine.Reload(context.Background(), force)
		we := wantRefusalDetail(t, err, wire.ErrorCodeBusy, "apply")
		if we.TurnID == nil || *we.TurnID != reply.TurnID {
			t.Fatalf("force=%v: busy names %v", force, we.TurnID)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("force=%v: the apply failed: %v", force, err)
		}
		// With the apply over the reload is admitted, and then no apply is.
		r := wantReload(t, reloadAsync(h, force))
		if r.err != nil {
			t.Fatal(r.err)
		}
		_, err = h.Engine.Apply(reply.TurnID)
		_ = wantRefusal(t, err, wire.ErrorCodeStopping)
	}
}

func TestReloadBusyWithDeliveryUnforcedAndForcedEndsIt(t *testing.T) {
	t.Cleanup(engine.EnableDelivery())
	_, id := fakeExecutable(t)
	scripts := map[string][]fake.Step{
		"author": {enginetest.Reply(authorText), ack()},
		"r1":     {approveStep(), ack()},
	}
	h := enginetest.New(t, reviewRosterWithStopGrace("author", "5s", "r1"), scripts, enginetest.WithReloadCheck(reloadOKCheck(id)))
	turnID := submitReview(t, h, "s1")
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	h.Hold("r1")
	h.Hold("author")
	waitFor(t, "a delivery in flight", func() bool {
		return h.HoldPending("r1") || h.HoldPending("author")
	})
	_, err := h.Engine.Reload(context.Background(), false)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBusy, "delivery")
	r := wantReload(t, reloadAsync(h, true))
	if r.err != nil {
		t.Fatal(r.err)
	}
	if rep := wantStopped(t, h); !rep.Reload {
		t.Fatalf("report = %+v", rep)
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

func TestReloadBeforeStartIsRefused(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.NoStart())
	if _, err := h.Engine.Reload(context.Background(), false); err == nil {
		t.Fatal("a reload of an engine that has not started was accepted")
	}
}
