package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// rawReply is the reply frame to a reload sent on a connection of the
// test's own, as the engine wrote it.
type rawReply struct {
	frame wire.Frame
	err   error
}

// rawReloadAsync sends an unforced reload in the background on a connection
// of its own and returns the frame that answers it, so that a test sees
// every member of the reply's body and not only those wire.Error decodes.
func (p *procDaemon) rawReloadAsync() <-chan rawReply {
	done := make(chan rawReply, 1)
	go func() {
		frame, err := p.rawReload()
		done <- rawReply{frame, err}
	}()
	return done
}

func (p *procDaemon) rawReload() (wire.Frame, error) {
	conn, err := net.DialTimeout("unix", p.e.paths().Socket, 10*time.Second)
	if err != nil {
		return wire.Frame{}, err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(procBudget)); err != nil {
		return wire.Frame{}, err
	}
	w, r := wire.NewWriter(conn), wire.NewReader(conn)
	hello, err := wire.NewRequest("h", wire.RequestHello, wire.HelloRequest{Features: []string{wire.FeatureTurns}, Client: "test", ClientVersion: "1", Protocol: wire.ProtocolVersion})
	if err != nil {
		return wire.Frame{}, err
	}
	req, err := wire.NewRequest("rl", wire.RequestReload, wire.ReloadRequest{})
	if err != nil {
		return wire.Frame{}, err
	}
	for _, f := range []wire.Frame{hello, req} {
		if err := w.Write(f); err != nil {
			return wire.Frame{}, err
		}
	}
	for {
		f, err := r.Read()
		if err != nil || f.ID == "rl" {
			return f, err
		}
	}
}

// wantOnlyCodeAndDetail asserts that the frame is an error whose body has
// exactly the members code and detail, with these values, and carries
// nothing of the check child's output.
func wantOnlyCodeAndDetail(t *testing.T, r rawReply, code, detail string) {
	t.Helper()
	if r.err != nil {
		t.Fatalf("the reload: %v", r.err)
	}
	if r.frame.Type != "error" {
		t.Fatalf("the reload answered %s %s, want an error", r.frame.Type, r.frame.Body)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(r.frame.Body, &body); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(map[string]string{"code": code, "detail": detail})
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) || bytes.Contains(r.frame.Body, []byte(checkOutputMarker)) {
		t.Fatalf("the reply's body is %s, want exactly %s", r.frame.Body, want)
	}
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
			done := p.rawReloadAsync()
			var waiting []procRecord
			if tc.mode == "hang" {
				waiting = p.waitRole("check-waiting", 1)
				armed := p.waitRole("check-deadline-armed", 1)
				if armed[0].Args[0] != "10s" {
					t.Fatalf("the check's deadline is %s, want 10s", armed[0].Args[0])
				}
				e.touch("check-deadline")
			}
			var r rawReply
			select {
			case r = <-done:
			case <-time.After(procBudget):
				t.Fatal("no answer to the reload")
			}
			wantOnlyCodeAndDetail(t, r, wire.ErrorCodeReloadUnavailable, tc.detail)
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

// reloadApplyRoster is procRoster with a review preset whose author may write
// files.
func reloadApplyRoster() string {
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
	e := newProcEnv(t, reloadApplyRoster())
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

// TestReloadEndingTheDaemonEndsTheGroupOfACheckThatRecordedNothing: the end
// of a test whose daemon is still running, as cleanup performs it, ends the
// group of a check child the daemon has started, with the grandchild in it
// that holds the check's pipes, though the check has recorded nothing of
// itself; and then the daemon's own group. Nothing of either is left.
func TestReloadEndingTheDaemonEndsTheGroupOfACheckThatRecordedNothing(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{procCheckEnv + "=silent"}})
	p.waitStarted()
	done := p.rawReloadAsync()
	// No record knows the check: the process table lists it, a child of the
	// daemon leading a group of its own, and the end consults that, not the
	// hold the registry has on it.
	var groups []int
	waitFor(t, func() bool {
		groups = childGroupLeaders(p.pid())
		return len(groups) == 1
	})
	grandchild := p.waitRole("linger", 1)[0]
	if grandchild.PGID != groups[0] || grandchild.PID == groups[0] {
		t.Fatalf("the grandchild %+v is not in the check's group %d", grandchild, groups[0])
	}
	if n := len(e.recorded("check")); n != 0 {
		t.Fatalf("the check recorded itself %d times", n)
	}
	p.end()
	if st := p.waitExit(); st.Success() {
		t.Fatal("the daemon exited 0")
	}
	waitFor(t, func() bool { return errors.Is(syscall.Kill(-groups[0], 0), syscall.ESRCH) })
	waitFor(t, func() bool { return errors.Is(syscall.Kill(grandchild.PID, 0), syscall.ESRCH) })
	if got := childGroupLeaders(p.pid()); len(got) != 0 {
		t.Fatalf("children %v of the daemon remain", got)
	}
	select {
	case r := <-done:
		if r.err == nil {
			t.Fatalf("the reload was answered %s %s by a daemon that was ended", r.frame.Type, r.frame.Body)
		}
	case <-time.After(procBudget):
		t.Fatal("the reload's connection did not end")
	}
	if !e.lockFree() {
		t.Fatal("the lock is held")
	}
}

// TestReloadEndingADaemonAlreadyGoneEndsTheCheckItLeftBehind: a daemon that
// exits unexpectedly while its check child waits, as a crash exits, is
// reaped, and leaves the check running in a group of its own, reparented
// away from it: the process table lists the check as no child of the
// daemon's. The end of the test, as cleanup performs it, ends that check all
// the same, through the hold the test has on it, the connection the check
// keeps to the test's registry and kills its own group on losing; the gate
// the check waits for is never released. Nothing is signalled but the
// check's group, and only by the check.
func TestReloadEndingADaemonAlreadyGoneEndsTheCheckItLeftBehind(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	p := e.start(procOpts{env: []string{procCheckEnv + "=gate"}})
	p.waitStarted()
	done := p.rawReloadAsync()
	check := p.waitRole("check-waiting", 1)[0]
	entry, ok := tableEntry(check.PID)
	if !ok || entry.ppid != p.pid() || entry.pgid != check.PID {
		t.Fatalf("the check %+v (listed %v) is not a child of the daemon %d leading a group of its own", entry, ok, p.pid())
	}
	waitFor(t, func() bool {
		return slices.ContainsFunc(e.children.held(), func(c childEntry) bool { return c.pid == check.PID && c.pgid == check.PID && c.ppid == p.pid() })
	})
	// The daemon dies as a crash dies, its check waiting, and is reaped.
	if sent, err := p.kill(syscall.SIGKILL, true); err != nil || !sent {
		t.Fatalf("kill: sent %v, %v", sent, err)
	}
	if st := p.waitExit(); st.Success() {
		t.Fatal("the daemon exited 0")
	}
	// The check lives on, the daemon no longer its parent, and the table
	// lists no child of the daemon's.
	waitFor(t, func() bool {
		entry, ok = tableEntry(check.PID)
		return ok && entry.ppid != p.pid()
	})
	if entry.zombie || entry.pgid != check.PID {
		t.Fatalf("the check %+v is not alive in its own group", entry)
	}
	if got := childGroupLeaders(p.pid()); len(got) != 0 {
		t.Fatalf("the table lists %v as children of the daemon that exited", got)
	}
	// The end waits for the check's group itself, within endStopLimit, well
	// before the check's own wait for the gate runs out: when it returns, the
	// group is gone.
	p.end()
	if !groupGone(check.PID) {
		t.Fatalf("the check's group %d outlived the end", check.PID)
	}
	if got, ok := tableEntry(check.PID); ok && !got.zombie {
		t.Fatalf("the check %+v is still listed", got)
	}
	if _, err := os.Stat(filepath.Join(e.records, "check-gate")); err == nil {
		t.Fatal("the gate was released")
	}
	if held := e.children.held(); len(held) != 0 {
		t.Fatalf("the registry still holds %+v", held)
	}
	select {
	case r := <-done:
		if r.err == nil {
			t.Fatalf("the reload was answered %s %s by a daemon that died", r.frame.Type, r.frame.Body)
		}
	case <-time.After(procBudget):
		t.Fatal("the reload's connection did not end")
	}
	if !e.lockFree() {
		t.Fatal("the lock is held")
	}
}

// TestReloadACheckWithNoTestToHoldItExitsAtOnce: a check child whose record
// directory holds no registry, the test that started its daemon being over,
// exits at once with childUnheldExit, before it records anything: no check
// a test started outlives the test.
func TestReloadACheckWithNoTestToHoldItExitsAtOnce(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	gone := filepath.Join(e.dir, "rec-gone")
	if err := os.MkdirAll(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	code, out := runBounded(e.exe, append([]string{"-check"}, e.args()...), e.env(procCheckEnv+"=gate", procDirEnv+"="+gone))
	if code != childUnheldExit {
		t.Fatalf("exit %d, want %d; output %q", code, childUnheldExit, out)
	}
	if _, err := os.Stat(filepath.Join(gone, "records.jsonl")); err == nil {
		t.Fatal("the check recorded itself")
	}
}

// TestReloadEndingADaemonGoneWhileItsCheckRegistersEndsTheCheck: a daemon
// that exits unexpectedly, and is reaped, while its check child is still
// registering with the test's registry, accepted but its hello not yet read,
// leaves a check that no record of the daemon's children lists and no
// identifier of the registry's names. The registry owns the connection from
// its acceptance all the same: the end of the test, as cleanup performs it,
// ends the check through it, and after end and close no group the check led
// is live. The registration is held at the registry's seam, which is
// released only by the end.
func TestReloadEndingADaemonGoneWhileItsCheckRegistersEndsTheCheck(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	registering := make(chan *childEntry, 1)
	e.children.setRegistering(func(c *childEntry) {
		registering <- c
		<-c.ended
	})
	p := e.start(procOpts{env: []string{procCheckEnv + "=gate"}})
	p.waitStarted()
	done := p.rawReloadAsync()
	check := p.waitRole("check-waiting", 1)[0]
	var c *childEntry
	select {
	case c = <-registering:
	case <-time.After(procBudget):
		t.Fatal("no check registered")
	}
	// Listed, unidentified: the hello is unread while the seam holds.
	if held := e.children.held(); len(held) != 1 || held[0] != (childEntry{}) {
		t.Fatalf("the registry holds %+v, want one unidentified entry", held)
	}
	entry, ok := tableEntry(check.PID)
	if !ok || entry.ppid != p.pid() || entry.pgid != check.PID {
		t.Fatalf("the check %+v (listed %v) is not a child of the daemon %d leading a group of its own", entry, ok, p.pid())
	}
	// The daemon dies as a crash dies, its check registering, and is reaped.
	if sent, err := p.kill(syscall.SIGKILL, true); err != nil || !sent {
		t.Fatalf("kill: sent %v, %v", sent, err)
	}
	if st := p.waitExit(); st.Success() {
		t.Fatal("the daemon exited 0")
	}
	waitFor(t, func() bool {
		entry, ok = tableEntry(check.PID)
		return ok && entry.ppid != p.pid()
	})
	if entry.zombie || entry.pgid != check.PID {
		t.Fatalf("the check %+v is not alive in its own group", entry)
	}
	if got := childGroupLeaders(p.pid()); len(got) != 0 {
		t.Fatalf("the table lists %v as children of the daemon that exited", got)
	}
	// The end delists the entry as it closes the connection, and releases
	// the seam by that; the check, losing its hold, kills its own group.
	p.end()
	select {
	case <-c.ended:
	default:
		t.Fatal("the end did not end the registering entry")
	}
	if held := e.children.held(); len(held) != 0 {
		t.Fatalf("the registry still holds %+v", held)
	}
	e.children.close()
	waitFor(t, func() bool { return groupGone(check.PID) })
	if got, ok := tableEntry(check.PID); ok && !got.zombie {
		t.Fatalf("the check %+v is still listed", got)
	}
	if _, err := os.Stat(filepath.Join(e.records, "check-gate")); err == nil {
		t.Fatal("the gate was released")
	}
	select {
	case r := <-done:
		if r.err == nil {
			t.Fatalf("the reload was answered %s %s by a daemon that died", r.frame.Type, r.frame.Body)
		}
	case <-time.After(procBudget):
		t.Fatal("the reload's connection did not end")
	}
	if !e.lockFree() {
		t.Fatal("the lock is held")
	}
}

// TestReloadACheckAcceptedAsTheRegistryClosesIsEnded: a connection the
// registry accepted just before it closed, whose hello arrives only after
// the close, is ended by the close and not left listed: the close owns it
// from its acceptance, and a hello after the close registers nothing. The
// test stands in for the check, so no process is started, and the end of
// the connection is what a check's own group-killing wait would see.
func TestReloadACheckAcceptedAsTheRegistryClosesIsEnded(t *testing.T) {
	t.Parallel()
	e := newProcEnv(t, procRoster())
	conn, err := net.DialTimeout("unix", e.children.path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// Accepted and listed before any hello.
	waitFor(t, func() bool {
		held := e.children.held()
		return len(held) == 1 && held[0] == childEntry{}
	})
	e.children.close()
	if held := e.children.held(); len(held) != 0 {
		t.Fatalf("the registry still holds %+v after the close", held)
	}
	// The hello arrives after the close; whether the write is taken or
	// refused, nothing lists it.
	pgid, _ := syscall.Getpgid(0)
	b, _ := json.Marshal(childHello{Role: "check", PID: os.Getpid(), PGID: pgid, PPID: os.Getppid()})
	_, _ = conn.Write(append(b, '\n'))
	if held := e.children.held(); len(held) != 0 {
		t.Fatalf("the registry listed %+v on a hello after the close", held)
	}
	// The connection is ended: the read a check holds returns, within the
	// test's bound, as the check's does before it kills its group.
	_ = conn.SetReadDeadline(time.Now().Add(procBudget))
	if _, err := io.Copy(io.Discard, conn); err != nil && !errors.Is(err, io.EOF) {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Fatal("the connection accepted before the close was not ended by it")
		}
	}
	// A check connecting from now on finds no test.
	if c2, err := net.DialTimeout("unix", e.children.path, time.Second); err == nil {
		_ = c2.Close()
		t.Fatal("the registry still accepts after the close")
	}
}
