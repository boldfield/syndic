package engine_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// longCommand is a script for a command that outlasts the test unless it is
// terminated.
var longCommand = sandbox.FakeScript{Runtime: time.Minute}

func execCallOf(t *testing.T, h *enginetest.Harness, turn string) journal.ExecCall {
	t.Helper()
	calls, err := h.Store.ExecCallsByTurn(turn)
	if err != nil || len(calls) != 1 {
		t.Fatalf("exec calls %+v, err %v; want one", calls, err)
	}
	return calls[0]
}

func waitCommandStarted(t *testing.T, run *bashRun) {
	t.Helper()
	waitFor(t, "the command to start", func() bool { return len(run.be.seen()) >= 1 })
}

func wantAbandoned(t *testing.T, run *bashRun, cause string) {
	t.Helper()
	waitFor(t, "the abandoned outcome", func() bool {
		calls, err := run.h.Store.ExecCallsByTurn(run.turn)
		return err == nil && len(calls) == 1 && len(calls[0].Outcomes) > 0
	})
	c := execCallOf(t, run.h, run.turn)
	if c.Result != nil || len(c.Outcomes) != 1 || c.Outcomes[0].Kind != journal.ExecAbandoned || c.Outcomes[0].Cause != cause {
		t.Fatalf("exec call %+v: want abandoned (%s) and no result", c, cause)
	}
	waitFor(t, "the call to be journaled abandoned", func() bool {
		calls := toolCalls(t, run.h, run.turn)
		return len(calls) == 1 && calls[0].Status == journal.ToolCallAbandoned
	})
	sigs := map[syscall.Signal]bool{}
	for _, tm := range run.be.Terminations() {
		sigs[tm.Signal] = true
	}
	if !sigs[syscall.SIGTERM] {
		t.Errorf("terminations %v: the command was not terminated", run.be.Terminations())
	}
	if n := len(run.h.Adapters["author"].Calls()); n != 2 {
		t.Errorf("%d author requests, want the call's and its referee's: no result is delivered", n)
	}
	runs := run.be.seen()
	waitFor(t, "the call's directories to be removed", func() bool {
		_, err := os.Stat(filepath.Dir(runs[0].scratch))
		return os.IsNotExist(err)
	})
}

// A cancelled turn terminates the running command and journals it abandoned,
// with no result delivered.
func TestBashCancelTerminatesRunningCommand(t *testing.T) {
	run := startBashScripts(t, []string{"sleep 100"}, []sandbox.FakeScript{longCommand}, "", nil, nil)
	waitCommandStarted(t, run)
	if err := run.h.Engine.Cancel(run.turn); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, run.h, run.turn, engine.StateCancelled, "cancelled")
	wantAbandoned(t, run, journal.ExecCauseCancelled)
}

// The turn deadline does the same.
func TestBashTurnDeadlineTerminatesRunningCommand(t *testing.T) {
	run := startBashScripts(t, []string{"sleep 100"}, []sandbox.FakeScript{longCommand}, "", nil, nil)
	waitCommandStarted(t, run)
	run.h.Clock.Advance(901 * time.Second)
	wantEnd(t, run.h, run.turn, engine.StateIncomplete, "deadline:turn")
	wantAbandoned(t, run, journal.ExecCauseTurnDeadline)
}

// The calling attempt's own deadline passing during execution does not
// terminate the command: it finishes and its result is delivered.
func TestBashAttemptDeadlineDoesNotTerminateCommand(t *testing.T) {
	script := sandbox.FakeScript{Runtime: 600 * time.Millisecond, Chunks: []sandbox.FakeChunk{{Data: []byte("done\n")}}}
	run := startBashScripts(t, []string{"sleep 1"}, []sandbox.FakeScript{script}, "", nil, nil)
	waitCommandStarted(t, run)
	run.h.Clock.Advance(301 * time.Second)
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	c := execCallOf(t, run.h, run.turn)
	if c.Result == nil || len(c.Outcomes) != 0 {
		t.Fatalf("exec call %+v: want a result and no outcome", c)
	}
	if c.Result.Signal != nil || c.Result.TimedOut {
		t.Errorf("result %+v: the command was terminated", c.Result)
	}
}

// A command running when the budget is exhausted finishes and is journaled,
// and the caller's next reservation failure ends the turn budget:turn with the
// result undelivered.
func TestBashBudgetExhaustionDoesNotTerminateCommand(t *testing.T) {
	script := sandbox.FakeScript{Runtime: 300 * time.Millisecond, Chunks: []sandbox.FakeChunk{{Data: []byte("done\n")}}}
	probe := runBashScripts(t, []string{"true"}, []sandbox.FakeScript{script}, "\n[budgets]\nturn_max_estimated_tokens = 1000000\n", nil)
	limit := budgetOf(t, probe.h, probe.turn).Projected
	first := refereeAttempts(t, probe.h, probe.turn)[0]
	// Room for the referee's attempt and nothing after it: the author's next
	// attempt, which would carry the result, does not fit.
	room := limit + *first.EstimatedPromptTokens + *first.MaxOutputTokens

	run := startBashScripts(t, []string{"true"}, []sandbox.FakeScript{script}, "\n[budgets]\nturn_max_estimated_tokens = "+strconv.Itoa(room)+"\n", nil, nil)
	wantEnd(t, run.h, run.turn, engine.StateIncomplete, "budget:turn")
	c := execCallOf(t, run.h, run.turn)
	if c.Result == nil || len(c.Outcomes) != 0 {
		t.Fatalf("exec call %+v: the command must finish and be journaled", c)
	}
	if c.Result.Signal != nil || c.Result.TimedOut {
		t.Errorf("result %+v: the command was terminated", c.Result)
	}
	if n := len(run.h.Adapters["author"].Calls()); n != 2 {
		t.Errorf("%d author requests, want 2: the result is not delivered", n)
	}
}

const unverifiedExtra = "\n[tools.exec]\nkill_grace_s = 1\ncleanup_deadline_s = 1\n"

// With the turn open the caller's next attempt carries a tool error naming
// the outcome, the call's proxy listener is already revoked, the directories
// stay and exec is offered to nobody for the rest of the run.
func TestBashContainmentUnverifiedTurnOpen(t *testing.T) {
	run := runBashScripts(t, []string{"sleep 100 &"}, []sandbox.FakeScript{{NeverConfirm: true}},
		unverifiedExtra+"network_allow = [\"example.com\"]\n", nil)
	runs := run.be.seen()
	t.Cleanup(func() { _ = engine.RemoveCallArea(run.area) })
	wantCalls(t, run.calls, [2]string{journal.ToolCallError, "containment_unverified"})
	c := execCallOf(t, run.h, run.turn)
	if c.Result != nil || len(c.Outcomes) != 1 || c.Outcomes[0].Kind != journal.ExecContainmentUnverified {
		t.Fatalf("exec call %+v: want containment_unverified and no result", c)
	}
	if _, err := os.Stat(filepath.Dir(runs[0].scratch)); err != nil {
		t.Errorf("directories removed: %v", err)
	}
	if conn, err := net.DialTimeout("tcp", runs[0].proxy, time.Second); err == nil {
		_ = conn.Close()
		t.Errorf("the proxy listener still accepts")
	}
	if r := run.h.Engine.ExecOffReason(); !strings.HasPrefix(r, "containment_unverified") {
		t.Errorf("exec off reason %q", r)
	}
	if r := run.h.Engine.ExecOffered(run.turn, "author"); r == "" {
		t.Errorf("exec is still offered")
	}
	// The caller's next attempt carries the tool error.
	reqs := run.h.Adapters["author"].Calls()
	last := reqs[len(reqs)-1].Request
	if !strings.Contains(messagesText(last), "containment could not be confirmed") {
		t.Errorf("the next attempt does not name the outcome")
	}
}

// With the turn cancelled while the containment is unconfirmed, the call is
// journaled abandoned beside the containment failure and no attempt is
// dispatched; the directories stay.
func TestBashContainmentUnverifiedTurnTerminal(t *testing.T) {
	run := startBashScripts(t, []string{"sleep 100 &"}, []sandbox.FakeScript{{NeverConfirm: true, Runtime: time.Minute}},
		"\n[tools.exec]\nkill_grace_s = 1\ncleanup_deadline_s = 2\n", nil, nil)
	t.Cleanup(func() { _ = engine.RemoveCallArea(run.area) })
	waitCommandStarted(t, run)
	if err := run.h.Engine.Cancel(run.turn); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, run.h, run.turn, engine.StateCancelled, "cancelled")
	waitFor(t, "both outcomes", func() bool {
		calls, err := run.h.Store.ExecCallsByTurn(run.turn)
		return err == nil && len(calls) == 1 && len(calls[0].Outcomes) == 2
	})
	c := execCallOf(t, run.h, run.turn)
	kinds := map[string]bool{}
	for _, o := range c.Outcomes {
		kinds[o.Kind] = true
	}
	if c.Result != nil || !kinds[journal.ExecAbandoned] || !kinds[journal.ExecContainmentUnverified] {
		t.Fatalf("exec call %+v: want abandoned beside containment_unverified", c)
	}
	waitFor(t, "the call to be journaled abandoned", func() bool {
		calls := toolCalls(t, run.h, run.turn)
		return len(calls) == 1 && calls[0].Status == journal.ToolCallAbandoned
	})
	if n := len(run.h.Adapters["author"].Calls()); n != 2 {
		t.Errorf("%d author requests, want 2: nothing is dispatched after the turn ended", n)
	}
	if _, err := os.Stat(filepath.Dir(run.be.seen()[0].scratch)); err != nil {
		t.Errorf("directories removed: %v", err)
	}
	if run.h.Engine.ExecOffered(run.turn, "author") == "" || !strings.HasPrefix(run.h.Engine.ExecOffReason(), "containment_unverified") {
		t.Errorf("exec is still offered")
	}
}

// A call waiting on its referee when the gate closes does not execute when
// its allow arrives, and its caller receives the tool error.
func TestBashGateClosesWhileWaitingOnReferee(t *testing.T) {
	var h *enginetest.Harness
	allow := enginetest.ReplyFunc(func(transport.CompleteRequest) string {
		h.Engine.ExecGate().Close("another call: containment not confirmed empty")
		return commandAllow
	})
	run := startBashScripts(t, []string{"echo hi"}, []sandbox.FakeScript{{}}, "", func(hh *enginetest.Harness) { h = hh }, &allow)
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	run.calls = toolCalls(t, run.h, run.turn)
	wantCalls(t, run.calls, [2]string{journal.ToolCallError, "not_offered"})
	if n := len(run.be.seen()); n != 0 {
		t.Fatalf("%d commands started after the gate closed", n)
	}
	calls, err := run.h.Store.ExecCallsByTurn(run.turn)
	if err != nil || len(calls) != 0 {
		t.Fatalf("exec calls %+v, err %v: the command must not be journaled", calls, err)
	}
}

// restartedWithExec starts a second engine on the journal of a crashed one,
// with be as its sandbox backend, and returns it with the journal's view of
// the first turn.
func restartedWithExec(t *testing.T, run *bashRun, be sandbox.Backend, extra string) *engine.Engine {
	t.Helper()
	run.h.Crash()
	path := filepath.Join(t.TempDir(), "roster.toml")
	roster := execRoster("\n[tools]\nmax_calls_per_turn = 30\n" + extra)
	if err := os.WriteFile(path, []byte(roster), 0o600); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(engine.Options{
		Store:         run.h.Store,
		Hub:           run.h.Hub,
		RosterPath:    path,
		EngineVersion: enginetest.EngineVersion,
		Clock:         run.h.Clock,
		NewAdapter: func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			return fake.New(nil, fake.Options{DefaultReportedModel: enginetest.DefaultReportedModel}), enginetest.AdapterVersion, nil
		},
		Exec: engine.ExecOptions{
			Backend:  be,
			Shells:   []string{fakeShell(t, "bash")},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
			TempDir:  run.area,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	if err := eng.Start(); err != nil {
		t.Fatalf("restart: %v", err)
	}
	return eng
}

func runningCommand(t *testing.T, extra string) *bashRun {
	t.Helper()
	run := startBashScripts(t, []string{"sleep 100"}, []sandbox.FakeScript{longCommand}, extra, nil, nil)
	waitCommandStarted(t, run)
	t.Cleanup(func() { _ = engine.RemoveCallArea(run.area) })
	return run
}

func noCommandStarted(t *testing.T, be *sandbox.Fake, area string) {
	t.Helper()
	for _, s := range be.Starts() {
		if strings.HasPrefix(s.ScratchDir, area) {
			t.Errorf("a command was started in %s after the restart: recovery reruns nothing", s.ScratchDir)
		}
	}
}

// Recovery journals a command that was running abandoned and reruns nothing;
// a surviving contained process is terminated before the scratch directory
// is removed.
func TestBashRecoveryTerminatesSurvivorBeforeRemovingDirectory(t *testing.T) {
	run := runningCommand(t, "")
	scratch := run.be.seen()[0].scratch
	be2 := sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)...)
	left := be2.AddLeftover(scratch, sandbox.FakeScript{})
	presentAtTerminate := false
	left.OnTerminate = func(syscall.Signal) { _, err := os.Stat(scratch); presentAtTerminate = err == nil }
	eng := restartedWithExec(t, run, be2, "")

	c := execCallOf(t, run.h, run.turn)
	if c.Result != nil || len(c.Outcomes) != 1 || c.Outcomes[0].Kind != journal.ExecAbandoned || c.Outcomes[0].Cause != journal.ExecCauseRecovery {
		t.Fatalf("exec call %+v: want abandoned by recovery and no result", c)
	}
	if left.Alive() {
		t.Error("the surviving process still runs")
	}
	if !presentAtTerminate {
		t.Error("the directory was gone before the survivor was found")
	}
	if _, err := os.Stat(filepath.Dir(scratch)); !os.IsNotExist(err) {
		t.Errorf("the scratch directory stays: %v", err)
	}
	noCommandStarted(t, be2, run.area)
	if r := eng.ExecOffReason(); r != "" {
		t.Errorf("exec off after a confirmed recovery: %q", r)
	}
}

// Recovery that cannot establish that nothing is running leaves the
// directory, journals containment unverified, and does not offer exec.
func TestBashRecoveryUnverifiedLeavesDirectory(t *testing.T) {
	extra := unverifiedExtra
	run := runningCommand(t, extra)
	scratch := run.be.seen()[0].scratch
	be2 := sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)...)
	be2.AddLeftover(scratch, sandbox.FakeScript{NeverConfirm: true})
	attemptsBefore, err := run.h.Store.ListAttempts(run.turn)
	if err != nil {
		t.Fatal(err)
	}
	eng := restartedWithExec(t, run, be2, extra)

	c := execCallOf(t, run.h, run.turn)
	kinds := map[string]bool{}
	for _, o := range c.Outcomes {
		kinds[o.Kind] = true
	}
	if c.Result != nil || !kinds[journal.ExecAbandoned] || !kinds[journal.ExecContainmentUnverified] {
		t.Fatalf("exec call %+v: want abandoned beside containment_unverified", c)
	}
	if _, err := os.Stat(filepath.Dir(scratch)); err != nil {
		t.Errorf("the directory was removed: %v", err)
	}
	if r := eng.ExecOffReason(); !strings.HasPrefix(r, "containment_unverified") {
		t.Errorf("exec off reason %q", r)
	}
	noCommandStarted(t, be2, run.area)
	// No continuation is dispatched to any caller: the turn gains no attempt.
	time.Sleep(300 * time.Millisecond)
	attemptsAfter, err := run.h.Store.ListAttempts(run.turn)
	if err != nil {
		t.Fatal(err)
	}
	if len(attemptsAfter) != len(attemptsBefore) {
		t.Errorf("%d attempts after the restart, %d before: a continuation was dispatched", len(attemptsAfter), len(attemptsBefore))
	}
}

// A backend that cannot find what an earlier run left cannot show it empty.
func TestBashRecoveryWithoutRecovererIsUnverified(t *testing.T) {
	run := runningCommand(t, "")
	scratch := run.be.seen()[0].scratch
	be2 := &plainBackend{sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)...)}
	eng := restartedWithExec(t, run, be2, "")
	if _, err := os.Stat(filepath.Dir(scratch)); err != nil {
		t.Errorf("the directory was removed: %v", err)
	}
	if r := eng.ExecOffReason(); !strings.HasPrefix(r, "containment_unverified") {
		t.Errorf("exec off reason %q", r)
	}
}

// plainBackend hides the fake's Recover.
type plainBackend struct{ f *sandbox.Fake }

func (p *plainBackend) Name() string                           { return p.f.Name() }
func (p *plainBackend) Config() map[string]string              { return p.f.Config() }
func (p *plainBackend) Capabilities() (sandbox.CapSet, string) { return p.f.Capabilities() }
func (p *plainBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	return p.f.Start(ctx, spec)
}

// Engine stop terminates a running command, and the command's outcome is
// journaled before Stop returns.
func TestBashEngineStopTerminatesBeforeReturning(t *testing.T) {
	run := runningCommand(t, "")
	if err := run.h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := execCallOf(t, run.h, run.turn)
	if c.Result != nil || len(c.Outcomes) != 1 || c.Outcomes[0].Kind != journal.ExecAbandoned || c.Outcomes[0].Cause != journal.ExecCauseEngineStop {
		t.Fatalf("exec call %+v when Stop returned: want abandoned (engine_stop) and no result", c)
	}
	terminated := false
	for _, tm := range run.be.Terminations() {
		terminated = terminated || tm.Signal == syscall.SIGTERM
	}
	if !terminated {
		t.Errorf("terminations %v: the command was not terminated", run.be.Terminations())
	}
}

// Engine stop waits for a containment that is never confirmed for no longer
// than the sequence, and journals it unverified and abandoned before Stop
// returns.
func TestBashEngineStopUnverifiedBeforeReturning(t *testing.T) {
	run := startBashScripts(t, []string{"sleep 100 &"}, []sandbox.FakeScript{{NeverConfirm: true, Runtime: time.Minute}}, unverifiedExtra, nil, nil)
	t.Cleanup(func() { _ = engine.RemoveCallArea(run.area) })
	waitCommandStarted(t, run)
	if err := run.h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := execCallOf(t, run.h, run.turn)
	kinds := map[string]string{}
	for _, o := range c.Outcomes {
		kinds[o.Kind] = o.Cause
	}
	if c.Result != nil || len(c.Outcomes) != 2 || kinds[journal.ExecAbandoned] != journal.ExecCauseEngineStop {
		t.Fatalf("exec call %+v when Stop returned: want abandoned (engine_stop) beside containment_unverified", c)
	}
	if _, ok := kinds[journal.ExecContainmentUnverified]; !ok {
		t.Fatalf("exec call %+v when Stop returned: want containment_unverified", c)
	}
	if _, err := os.Stat(filepath.Dir(run.be.seen()[0].scratch)); err != nil {
		t.Errorf("directories removed: %v", err)
	}
}

// A call the gate refused after its command was journaled never started:
// recovery adds no outcome to it.
func TestBashRecoveryLeavesGateRefusedCall(t *testing.T) {
	run := runBashTurnWith(t, []string{"echo hi"}, 1, "", func(h *enginetest.Harness) {
		h.Engine.SetExecBeforeRunHook(func() { h.Engine.ExecGate().Close("call b0 unverified") })
	})
	wantCalls(t, run.calls, [2]string{journal.ToolCallError, "not_offered"})
	be2 := sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)...)
	eng := restartedWithExec(t, run, be2, "")
	c := execCallOf(t, run.h, run.turn)
	if c.Result != nil || len(c.Outcomes) != 0 {
		t.Fatalf("exec call %+v after recovery: want no result and no outcome", c)
	}
	if r := eng.ExecOffReason(); r != "" {
		t.Errorf("exec off after recovery: %q", r)
	}
	noCommandStarted(t, be2, run.area)
}
