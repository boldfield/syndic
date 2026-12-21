package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// The refusals of a reload that the tests of reload_accept_test.go do not
// show against a real daemon: the check child's failures, start-time
// probing, and a delivery or an apply in flight. In each the run is shown
// unchanged afterwards.

// reloadResult is what a reload sent in the background returned.
type reloadResult struct {
	reply wire.ReloadAcceptedReply
	err   error
}

// reloadAsync sends a reload in the background.
func (p *procDaemon) reloadAsync(force bool) <-chan reloadResult {
	done := make(chan reloadResult, 1)
	go func() {
		reply, err := p.reload(force)
		done <- reloadResult{reply, err}
	}()
	return done
}

// wantRunUnchanged asserts that the run first is still the one running,
// under the same roster and manifest, with no reload, and that the journal's
// last event is seq: the refusal journaled nothing.
func wantRunUnchanged(t *testing.T, e *procEnv, p *procDaemon, first wire.HelloReply, seq int64, what string) {
	t.Helper()
	h, up := p.hello()
	if !up || h.State != "started" || h.RunID != first.RunID || h.RosterHash != first.RosterHash || !sameManifest(h.ManifestHash, first.ManifestHash) || h.ReloadID != "" {
		t.Fatalf("after %s: hello %+v (up %v), want the run %s unchanged", what, h, up, first.RunID)
	}
	if got := e.maxSeq(); got != seq {
		var since []string
		for _, ev := range e.events() {
			if ev.Seq > seq {
				since = append(since, ev.Kind)
			}
		}
		t.Fatalf("after %s: the journal's last event is %d, was %d: %v", what, got, seq, since)
	}
	if n := len(e.eventsOf(wire.EventKindEngineStopping)); n != 0 {
		t.Fatalf("after %s: %d engine_stopping events", what, n)
	}
}

// TestReloadCheckChildFailuresLeaveTheRunUnchanged: with a real daemon, each
// way the check child fails is refused reload_unavailable with its detail
// word: the trampoline cannot replace itself with the check
// (check_not_started); the check exits 0 with output that is not a check's
// (check_output); it exits 2 (check_error); it does not return by its
// deadline, a grandchild holding its pipes open (check_timeout), and its
// whole group is gone. Nothing of the child's output is in the reply, and
// the run, its manifest and the journal are as they were.
func TestReloadCheckChildFailuresLeaveTheRunUnchanged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ mode, detail string }{
		{"not_started", wire.ReloadDetailCheckNotStarted},
		{"output", wire.ReloadDetailCheckOutput},
		{"error", wire.ReloadDetailCheckError},
		{"hang", wire.ReloadDetailCheckTimeout},
	} {
		t.Run(tc.detail, func(t *testing.T) {
			t.Parallel()
			e := newProcEnv(t, procRoster())
			p := e.start(procOpts{env: []string{procCheckEnv + "=" + tc.mode}})
			first := p.waitStarted()
			seq := e.maxSeq()
			done := p.reloadAsync(false)
			var waiting []procRecord
			if tc.mode == "hang" {
				waiting = p.waitRole("check-waiting", 1)
				armed := p.waitRole("check-deadline-armed", 1)
				if armed[0].Args[0] != "10s" {
					t.Fatalf("the check's deadline is %s, want 10s", armed[0].Args[0])
				}
				e.touch("check-deadline")
			}
			var r reloadResult
			select {
			case r = <-done:
			case <-time.After(procBudget):
				t.Fatal("no answer to the reload")
			}
			werr := wantRefused(t, r.err, wire.ErrorCodeReloadUnavailable, tc.detail)
			if len(werr.Refusals) != 0 || strings.Contains(fmt.Sprintf("%+v %v", werr, werr), checkOutputMarker) {
				t.Fatalf("the reply %+v carries the check's output", werr)
			}
			checks := e.recorded("check")
			if tc.mode == "not_started" {
				if len(checks) != 0 {
					t.Fatalf("a check ran: %+v", checks)
				}
			} else if len(checks) != 1 {
				t.Fatalf("%d checks ran, want 1", len(checks))
			}
			if tc.mode == "hang" {
				// The child and the grandchild that held its pipes are gone
				// with their group.
				if len(waiting[0].Args) != 1 {
					t.Fatalf("the check started no grandchild: %+v", waiting[0])
				}
				grandchild, err := strconv.Atoi(waiting[0].Args[0])
				if err != nil {
					t.Fatal(err)
				}
				waitFor(t, func() bool { return errors.Is(syscall.Kill(-checks[0].PGID, 0), syscall.ESRCH) })
				waitFor(t, func() bool { return errors.Is(syscall.Kill(grandchild, 0), syscall.ESRCH) })
			}
			wantRunUnchanged(t, e, p, first, seq, tc.detail)
			p.stop()
		})
	}
}

// TestReloadDuringStartTimeProbingIsRefusedProbingByARealDaemon: a reload
// sent while the daemon's start probes its endpoints is refused probing;
// the start then completes, and the run is the one that start opened, with
// no reload and no stop.
func TestReloadDuringStartTimeProbingIsRefusedProbingByARealDaemon(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	// A journal with no probe record: the start probes every participant.
	if err := os.Remove(e.journalPath); err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(e.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	p := e.start(procOpts{env: []string{procScenarioEnv + "=probe"}})
	p.waitRole("probing", 1)
	h := p.waitHello(func(h wire.HelloReply) bool { return h.State == "probing" })
	seq := e.maxSeq()
	_, err = p.reload(false)
	_ = wantRefused(t, err, wire.ErrorCodeProbing, "")
	if got := e.maxSeq(); got != seq {
		t.Fatalf("the refusal journaled: last event %d, was %d", got, seq)
	}
	e.touch("probe-gate")
	started := p.waitStarted()
	if started.RunID != h.RunID || started.ReloadID != "" {
		t.Fatalf("hello %+v after probing, want the run %s with no reload", started, h.RunID)
	}
	if n := len(e.eventsOf(wire.EventKindEngineStopping)); n != 0 {
		t.Fatalf("%d engine_stopping events", n)
	}
	if n := len(e.eventsOf(wire.EventKindEngineStarted)); n != 1 {
		t.Fatalf("%d engine_started events, want 1", n)
	}
	if n := len(e.recorded("check")); n != 0 {
		t.Fatalf("%d checks ran", n)
	}
	p.stop()
}

// TestReloadBusyWithADeliveryLeavesTheRunUnchanged: with a real daemon, an
// unforced reload while the terminal delivery of an ended review turn is in
// flight is refused busy with delivery, naming no turn, and the run and the
// journal are unchanged; a forced one is accepted, ends the delivery as a stop ends
// it, and the new run starts.
func TestReloadBusyWithADeliveryLeavesTheRunUnchanged(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{procScenarioEnv + "=deliver"}})
	first := p.waitStarted()
	turn := submitTo(t, p, "d1", "review", "")
	c := p.dial()
	if got := waitProcTurnState(t, c, turn, "approved", "rejected", "incomplete", "failed"); got.State != "approved" {
		t.Fatalf("the turn ended %s", got.State)
	}
	_ = c.Close()
	// The second request to the author is its delivery, which hangs; the
	// delivery's attempt and the author's state were journaled in one
	// transaction before it was sent, and nothing is journaled until it ends.
	p.waitRole("complete", 2)
	seq := e.maxSeq()
	_, err := p.reload(false)
	werr := wantRefused(t, err, wire.ErrorCodeBusy, wire.BusyDetailDelivery)
	if werr.TurnID != nil {
		t.Fatalf("busy with delivery names the turn %s", *werr.TurnID)
	}
	wantRunUnchanged(t, e, p, first, seq, "busy with delivery")

	reply, err := p.reload(true)
	if err != nil {
		t.Fatalf("the forced reload: %v", err)
	}
	second := p.waitReloaded(reply.ReloadID)
	if second.RunID == first.RunID {
		t.Fatalf("the new run is the old one %s", second.RunID)
	}
	if n := len(e.recorded("complete")); n != 2 {
		t.Fatalf("%d requests to the author, want the answer and the delivery only", n)
	}
	p.stop()
}

// applyRoster is procRoster with a review preset whose author may write
// files.
func applyRoster() string {
	return procRoster() + `
[presets.writereview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write"]

[tools]
max_calls_per_turn = 5
`
}

// TestReloadBusyWithAnApplyLeavesTheRunUnchanged: with a real daemon, a
// reload while an apply is writing its files is refused busy with apply,
// with and without force, and the run and the journal are unchanged; the
// apply then completes, and a reload afterwards is accepted.
func TestReloadBusyWithAnApplyLeavesTheRunUnchanged(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, applyRoster())
	p := e.start(procOpts{env: []string{procScenarioEnv + "=apply", procApplyEnv + "=gate"}})
	first := p.waitStarted()
	workspace := t.TempDir()
	turn := submitTo(t, p, "w1", "writereview", workspace)
	c := p.dial()
	defer func() { _ = c.Close() }()
	if got := waitProcTurnState(t, c, turn, "approved", "rejected", "incomplete", "failed"); got.State != "approved" {
		t.Fatalf("the turn ended %s", got.State)
	}
	// The turn's terminal deliveries end before the apply, so that the
	// journal is quiet while the apply is held.
	waitFor(t, func() bool {
		recipients, completed := -1, 0
		for _, ev := range e.events() {
			switch {
			case ev.Kind == wire.EventKindVerdictsDelivered:
				var body wire.EvVerdictsDelivered
				if err := json.Unmarshal(ev.Data, &body); err != nil {
					t.Fatal(err)
				}
				recipients = len(body.Recipients)
			case recipients >= 0 && ev.Kind == wire.EventKindAttemptCompleted:
				completed++
			}
		}
		return recipients > 0 && completed == recipients
	})
	type applied struct {
		reply wire.ApplyReply
		err   error
	}
	done := make(chan applied, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), procBudget)
		defer cancel()
		reply, err := c.Apply(ctx, turn)
		done <- applied{reply, err}
	}()
	p.waitRole("applying", 1)
	seq := e.maxSeq()
	for _, force := range []bool{false, true} {
		_, err := p.reload(force)
		werr := wantRefused(t, err, wire.ErrorCodeBusy, wire.BusyDetailApply)
		if werr.TurnID == nil || *werr.TurnID != turn {
			t.Fatalf("busy with apply names turn %v, want %s", werr.TurnID, turn)
		}
		wantRunUnchanged(t, e, p, first, seq, fmt.Sprintf("busy with apply (force %v)", force))
	}
	if _, err := os.Stat(filepath.Join(workspace, "n1.txt")); !os.IsNotExist(err) {
		t.Fatalf("the held apply wrote its file: %v", err)
	}
	e.touch("apply-gate")
	var a applied
	select {
	case a = <-done:
	case <-time.After(procBudget):
		t.Fatal("the apply did not complete")
	}
	if a.err != nil || a.reply.State != journal.ChangeSetApplied {
		t.Fatalf("apply %+v, %v", a.reply, a.err)
	}
	if got, err := os.ReadFile(filepath.Join(workspace, "n1.txt")); err != nil || string(got) != "one\n" {
		t.Fatalf("n1.txt %q, %v", got, err)
	}
	reply := p.mustReload(false)
	p.waitReloaded(reply.ReloadID)
	p.stop()
}
