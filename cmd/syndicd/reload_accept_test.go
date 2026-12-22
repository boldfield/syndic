package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// End to end, as real processes, the parts of the v12 delta's acceptance
// (section 8) that the tests of the earlier tasks prove only in pieces: the
// refusals with the run shown unchanged, the capacity holds a forced reload
// leaves, the window seen by the CLI, and what section 7 says is not added.

// maxSeq is the highest sequence number in the journal.
func (e *procEnv) maxSeq() int64 {
	e.t.Helper()
	var n int64
	for _, ev := range e.events() {
		n = max(n, ev.Seq)
	}
	return n
}

// wantRefused asserts that err is the refusal code, with detail when it is
// not empty.
func wantRefused(t *testing.T, err error, code, detail string) *wire.Error {
	t.Helper()
	var werr *wire.Error
	if !errors.As(err, &werr) || werr.Code != code {
		t.Fatalf("reload answered %v, want %s", err, code)
	}
	if detail != "" && (werr.Detail == nil || *werr.Detail != detail) {
		t.Fatalf("reload answered %+v, want detail %s", werr, detail)
	}
	return werr
}

func sameManifest(a, b *string) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// TestReloadRefusalsLeaveTheRunUnchanged: with a real daemon and the real
// check child, a roster that fails the check and an executable that is gone
// are each refused, and the run identifier, the manifest hash and the
// journal's event count are what they were; a submit afterwards runs under
// the old roster.
func TestReloadRefusalsLeaveTheRunUnchanged(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{})
	first := p.waitStarted()
	seq := e.maxSeq()
	unchanged := func(what string) {
		t.Helper()
		h, up := p.hello()
		if !up || h.State != "started" || h.RunID != first.RunID || h.RosterHash != first.RosterHash || !sameManifest(h.ManifestHash, first.ManifestHash) || h.ReloadID != "" {
			t.Fatalf("after %s: hello %+v (up %v), want the run %s unchanged", what, h, up, first.RunID)
		}
		if got := e.maxSeq(); got != seq {
			t.Fatalf("after %s: the journal's last event is %d, was %d", what, got, seq)
		}
	}

	good, err := os.ReadFile(e.rosterPath)
	if err != nil {
		t.Fatal(err)
	}
	e.writeRoster("no_such_key = 1\n" + string(good))
	_, err = p.reload(false)
	werr := wantRefused(t, err, wire.ErrorCodeRosterInvalid, "")
	if len(werr.Refusals) == 0 || !strings.Contains(strings.Join(werr.Refusals, "\n"), "no_such_key") {
		t.Fatalf("roster_invalid carries %q, want the line naming the key", werr.Refusals)
	}
	unchanged("an invalid roster")

	// A submit afterwards runs, under the old roster, while the invalid file
	// is still on disk.
	c := p.dial()
	turn := submitSolo(t, c)
	got := waitProcTurnState(t, c, turn, "solo_complete", "incomplete", "failed")
	_ = c.Close()
	if got.State != "solo_complete" {
		t.Fatalf("the turn after a refused reload is %s", got.State)
	}
	e.writeRoster(string(good))
	seq = e.maxSeq()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.exe); err != nil {
		t.Fatal(err)
	}
	_, err = p.reload(false)
	_ = wantRefused(t, err, wire.ErrorCodeReloadUnavailable, wire.ReloadDetailNoExecutable)
	unchanged("an executable removed")
	if err := os.Link(self, e.exe); err != nil {
		copyFile(t, self, e.exe)
	}
	p.stop()
}

// TestReloadBusyWithAnOpenTurnLeavesTheRunUnchanged: an unforced reload with a
// turn open is refused busy with the turn's identifier, as a real process
// answers it, and nothing is stopped.
func TestReloadBusyWithAnOpenTurnLeavesTheRunUnchanged(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{procScenarioEnv + "=hang"}})
	first := p.waitStarted()
	c := p.dial()
	turn := submitSolo(t, c)
	waitProcTurnState(t, c, turn, "author_dispatched")
	_ = c.Close()
	seq := e.maxSeq()
	_, err := p.reload(false)
	werr := wantRefused(t, err, wire.ErrorCodeBusy, "")
	if werr.TurnID == nil || *werr.TurnID != turn {
		t.Fatalf("busy names turn %v, want %s", werr.TurnID, turn)
	}
	// The turn stays open, hung: the refusal added no event of any kind, and
	// the run is the one that was running.
	if h, up := p.hello(); !up || h.RunID != first.RunID || h.State != "started" || e.maxSeq() != seq {
		t.Fatalf("hello %+v (up %v) after the refusal; last event %d, was %d", h, up, e.maxSeq(), seq)
	}
	for _, ev := range e.events() {
		if ev.Kind == wire.EventKindEngineStopping {
			t.Fatal("an engine_stopping was journaled by a refused reload")
		}
	}
}

// TestReloadForcedHoldsAreListedByTheNewRun: a forced reload with a turn open
// records the holds a graceful stop records, and the capacity they hold
// survives the reload: the same holds are unreleased after it, and the new
// run lists their pool as uncertain capacity.
func TestReloadForcedHoldsAreListedByTheNewRun(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{gateEnv(e), procScenarioEnv + "=hang"}})
	p.waitStarted()
	c := p.dial()
	turn := submitSolo(t, c)
	waitProcTurnState(t, c, turn, "author_dispatched")
	_ = c.Close()
	reply := p.mustReload(true)
	p.waitRole("gated", 1)
	held := e.holdKeys()
	if len(held) == 0 {
		t.Fatal("the forced reload recorded no hold")
	}
	e.touch("gate")
	p.waitReloaded(reply.ReloadID)
	if got := e.holdKeys(); !slices.Equal(got, held) {
		t.Fatalf("holds %v unreleased after the reload, %v at the stop", got, held)
	}
	started := startedBody(t, e, 1)
	var pools []string
	for _, k := range held {
		_, pool, _ := strings.Cut(k, "@")
		if !slices.Contains(pools, pool) {
			pools = append(pools, pool)
		}
	}
	slices.Sort(pools)
	uncertain := slices.Sorted(slices.Values(started.UncertainCapacity))
	if started.ReloadID != reply.ReloadID || !slices.Equal(uncertain, pools) || len(started.OrphanedHolds) != 0 {
		t.Fatalf("the new run's engine_started lists uncertain capacity %v and orphaned holds %v (reload_id %q): want exactly the pools %v of the holds %v", started.UncertainCapacity, started.OrphanedHolds, started.ReloadID, pools, held)
	}
	p.stop()
}

// TestNoReloadOnASignalAndNoFileWatcher (section 7): an edited roster with no
// request changes nothing, and a signal ends the engine without a new run.
func TestNoReloadOnASignalAndNoFileWatcher(t *testing.T) {
	t.Parallel()
	t.Run("an edited roster changes nothing and SIGTERM starts no run", func(t *testing.T) {
		t.Parallel()
		e := newProcEnv(t, procRoster())
		p := e.start(procOpts{})
		first := p.waitStarted()
		seq := e.maxSeq()
		e.writeRoster(daemonRoster(unreachableURL, "3s", false))
		c := p.dial()
		st, err := c.Status(t.Context())
		_ = c.Close()
		if err != nil {
			t.Fatal(err)
		}
		h, up := p.hello()
		if !st.RosterFileChanged || !up || h.RunID != first.RunID || h.RosterHash != first.RosterHash || !sameManifest(h.ManifestHash, first.ManifestHash) || h.ReloadID != "" || e.maxSeq() != seq {
			t.Fatalf("after the edit: file changed %v, hello %+v (up %v), last event %d was %d", st.RosterFileChanged, h, up, e.maxSeq(), seq)
		}
		p.stop()
		if n := len(e.recorded("start")); n != 1 {
			t.Fatalf("%d images started, want 1", n)
		}
		if n := len(e.eventsOf(wire.EventKindEngineStarted)); n != 1 {
			t.Fatalf("%d engine_started events, want 1", n)
		}
		stopping := e.eventsOf(wire.EventKindEngineStopping)
		if len(stopping) != 1 || reloadIDOf(t, stopping[0]) != "" {
			t.Fatalf("engine_stopping events %s, want one with no reload_id", stopping)
		}
		if !e.lockFree() {
			t.Fatal("the lock is held after the daemon exited")
		}
	})
	t.Run("SIGHUP ends the process and starts no run", func(t *testing.T) {
		t.Parallel()
		e := newProcEnv(t, procRoster())
		p := e.start(procOpts{})
		p.waitStarted()
		p.signal(syscall.SIGHUP)
		p.waitExit()
		if n := len(e.recorded("start")); n != 1 {
			t.Fatalf("%d images started after SIGHUP, want 1", n)
		}
		if n := len(e.eventsOf(wire.EventKindEngineStarted)); n != 1 {
			t.Fatalf("%d engine_started events, want 1", n)
		}
		if _, up := p.hello(); up {
			t.Fatal("an engine answers after SIGHUP")
		}
	})
}

// runSyndic runs the CLI's reload against the daemon of e, in the
// background, within procBudget; the result is read from the returned
// function. When the test ends first, as when it fails, the CLI's group is
// killed and the CLI waited for.
func (e *procEnv) runSyndic(syndic string, args ...string) func() (int, string) {
	e.t.Helper()
	var (
		wg   sync.WaitGroup
		code int
		out  string
	)
	env := []string{"XDG_RUNTIME_DIR=" + e.runtimeDir, "HOME=" + e.dir, "PATH=" + os.Getenv("PATH")}
	ctx, cancel := context.WithTimeout(context.Background(), procBudget)
	wg.Add(1)
	go func() {
		defer wg.Done()
		code, out = runUntil(ctx, syndic, append([]string{"reload"}, args...), env)
	}()
	e.t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return func() (int, string) {
		wg.Wait()
		return code, out
	}
}

// TestReloadCLIAgainstTheWindow: the CLI as a real process, against a daemon
// whose roster is edited during the stop. To another valid roster it prints
// the line that the file changed after the check and exits 0; to an invalid
// one it exits 3 with restart not confirmed and nothing of the refusal; with
// a start failing after engine_started it exits 3 too. After each failure a
// manual start succeeds once the file is fixed.
func TestReloadCLIAgainstTheWindow(t *testing.T) {
	t.Parallel()
	syndic := buildSyndic(t)
	t.Run("valid", func(t *testing.T) {
		t.Parallel()
		e := newProcEnv(t, procRoster())
		p := e.start(procOpts{env: []string{gateEnv(e)}})
		p.waitStarted()
		wait := e.runSyndic(syndic)
		p.waitRole("gated", 1)
		e.writeRoster(daemonRoster(unreachableURL, "4s", false))
		e.touch("gate")
		code, out := wait()
		if code != 0 || !strings.Contains(out, "the roster file changed after the check") || !strings.Contains(out, "reloaded: run_id") {
			t.Fatalf("syndic reload exit %d:\n%s", code, out)
		}
		p.stop()
	})
	t.Run("not confirmed", func(t *testing.T) {
		t.Parallel()
		f := startFailingVia(t, syndic, procRoster())
		good, err := os.ReadFile(f.e.rosterPath)
		if err != nil {
			t.Fatal(err)
		}
		f.e.writeRoster("no_such_key = 1\n" + string(good))
		f.e.touch("gate")
		if code := f.p.exitCode(); code != 2 {
			t.Fatalf("daemon exit %d, want 2", code)
		}
		code, out := f.cli()
		if code != reloadExitCode || !strings.Contains(out, "restart not confirmed") || !strings.Contains(out, "no engine answering") || strings.Contains(out, "no_such_key") {
			t.Fatalf("syndic reload exit %d:\n%s", code, out)
		}
		f.e.writeRoster(string(good))
		f.wantManualStart(t).stop()
	})
	for _, step := range []string{"run_opened", "load_holds", "recover_applies"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			f := startFailingVia(t, syndic, procRoster(), procFailEnv+"="+step)
			f.e.touch("gate")
			code, out := f.cli()
			if code != reloadExitCode || strings.Contains(out, "reloaded: run_id") ||
				!strings.Contains(out, "restart not confirmed") || !strings.Contains(out, "no engine answering") ||
				strings.Contains(out, "fails after") || strings.Contains(out, "the start fails") {
				t.Fatalf("syndic reload exit %d after a start that fails in %s, want %d:\n%s", code, step, reloadExitCode, out)
			}
			if code := f.p.exitCode(); code == 0 {
				t.Fatal("the daemon exited 0 after a failed start")
			}
			f.wantManualStart(t).stop()
		})
	}
}

// reloadExitCode is the exit status of syndic reload when the restart is not
// confirmed.
const reloadExitCode = 3

// TestReloadTwoRequestsAtOnceStopAndStartOnce: with a real daemon, a second
// reload sent while the first is in its check is refused busy with reload,
// and the run, its manifest and the journal are then as they were; the first
// is accepted, and exactly one engine_stopping and one new engine_started
// follow, both carrying its reload_id, the new run confirmed by hello with
// it.
func TestReloadTwoRequestsAtOnceStopAndStartOnce(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{procCheckEnv + "=gate"}})
	first := p.waitStarted()
	seq := e.maxSeq()
	done := p.reloadAsync(false)
	p.waitRole("check-waiting", 1)
	_, err := p.reload(false)
	_ = wantRefused(t, err, wire.ErrorCodeBusy, wire.BusyDetailReload)
	// The first request is still in its check: nothing of it, or of the
	// refusal, has changed the run.
	wantRunUnchanged(t, e, p, first, seq, "busy with reload")
	e.touch("check-gate")
	var r reloadResult
	select {
	case r = <-done:
	case <-time.After(procBudget):
		t.Fatal("no answer to the first reload")
	}
	if r.err != nil {
		t.Fatalf("the first reload: %v", r.err)
	}
	second := p.waitReloaded(r.reply.ReloadID)
	if second.RunID == first.RunID {
		t.Fatalf("the new run is the old one %s", second.RunID)
	}
	stopping := e.eventsOf(wire.EventKindEngineStopping)
	if len(stopping) != 1 || reloadIDOf(t, stopping[0]) != r.reply.ReloadID {
		t.Fatalf("engine_stopping events %s, want one with reload_id %s", stopping, r.reply.ReloadID)
	}
	started := e.eventsOf(wire.EventKindEngineStarted)
	if len(started) != 2 || reloadIDOf(t, started[0]) != "" || reloadIDOf(t, started[1]) != r.reply.ReloadID {
		t.Fatalf("engine_started events %s, want the first run's and one with reload_id %s", started, r.reply.ReloadID)
	}
	p.stop()
}

// TestReloadExecutableChangedDuringTheCheckLeavesTheRunUnchanged: the
// executable is replaced while the check child runs; the reload is refused
// executable_changed by a real daemon, and the run, its manifest and the
// journal are as they were.
func TestReloadExecutableChangedDuringTheCheckLeavesTheRunUnchanged(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{procCheckEnv + "=gate"}})
	first := p.waitStarted()
	seq := e.maxSeq()
	done := p.reloadAsync(false)
	p.waitRole("check-waiting", 1)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.exe); err != nil {
		t.Fatal(err)
	}
	copyFile(t, self, e.exe)
	e.touch("check-gate")
	r := <-done
	_ = wantRefused(t, r.err, wire.ErrorCodeReloadUnavailable, wire.ReloadDetailExecutableChanged)
	h, up := p.hello()
	if !up || h.State != "started" || h.RunID != first.RunID || h.RosterHash != first.RosterHash || !sameManifest(h.ManifestHash, first.ManifestHash) || h.ReloadID != "" {
		t.Fatalf("hello %+v (up %v), want the run %s unchanged", h, up, first.RunID)
	}
	if got := e.maxSeq(); got != seq {
		t.Fatalf("the journal's last event is %d, was %d", got, seq)
	}
	p.stop()
}
