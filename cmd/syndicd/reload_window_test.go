package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// The window between the check and the start, and starts that fail after
// admission (v12 delta, sections 3 and 5): the old run has ended, so a new
// start that fails leaves no engine running, and nothing falls back.

// withStore runs f on the journal, as a process of its own would, while an
// engine may hold it.
func (e *procEnv) withStore(f func(*journal.Store) error) {
	e.t.Helper()
	err := retryBusy(func() error {
		db, err := journal.Open(e.journalPath)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		return f(journal.NewStore(db))
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

// holdKeys names the unreleased holds, sorted: the attempt and the pool of each.
func (e *procEnv) holdKeys() []string {
	e.t.Helper()
	var keys []string
	e.withStore(func(s *journal.Store) error {
		holds, err := s.UnreleasedHolds()
		keys = nil
		for _, h := range holds {
			keys = append(keys, h.AttemptID+"@"+h.Pool)
		}
		return err
	})
	slices.Sort(keys)
	return keys
}

// unreleasedHolds counts the capacity holds not released.
func (e *procEnv) unreleasedHolds() int {
	e.t.Helper()
	var n int
	e.withStore(func(s *journal.Store) error {
		holds, err := s.UnreleasedHolds()
		n = len(holds)
		return err
	})
	return n
}

// journalCounts is what a start that fails, or a later start, must not add
// to: the attempts sent, the turns ended and the effects dispatched.
type journalCounts struct {
	attempts, ended, dispatched int
}

func (e *procEnv) counts() journalCounts {
	e.t.Helper()
	var c journalCounts
	for _, ev := range e.events() {
		switch ev.Kind {
		case wire.EventKindAttemptBegun:
			c.attempts++
		case wire.EventKindTurnState:
			if strings.Contains(string(ev.Data), `"incomplete"`) {
				c.ended++
			}
		case wire.EventKindEffectDispatch:
			c.dispatched++
		}
	}
	return c
}

// failedStart is a reload whose new start fails: a turn was open, so the
// forced reload's stop recorded holds for it; the old image is held at the
// gate once its stop is complete.
type failedStart struct {
	e        *procEnv
	p        *procDaemon
	reply    wire.ReloadAcceptedReply
	turn     string
	effects  []journal.Effect // as seeded
	holds    int
	holdKeys []string
	counts   journalCounts
	cli      func() (int, string) // the CLI's result, when it made the request
}

// seedEffects stages, on the turn, the effects of an apply that was cut
// short: the first sent and done with its reply, the second dispatched with
// no outcome, as a crash during its call leaves it, and the third pending.
func (f *failedStart) seedEffects(t *testing.T) {
	t.Helper()
	in := make([]journal.EffectInput, 3)
	for i := range in {
		in[i] = journal.EffectInput{Server: "docs", ServerIdentity: "stub", Tool: "alpha", PinSHA256: strings.Repeat("ab", 32), Args: fmt.Appendf(nil, `{"q":%d}`, i)}
	}
	f.e.withStore(func(s *journal.Store) error {
		return s.Tx(func(tx *journal.Tx) error {
			set, err := tx.CreateEffectSet(f.turn, []byte("[]"), in)
			if err != nil {
				return err
			}
			if err := tx.DispatchEffect(set.Effects[0].ID); err != nil {
				return err
			}
			if _, err := tx.RecordEffectOutcome(set.Effects[0].ID, journal.EffectDone, []byte("ok")); err != nil {
				return err
			}
			return tx.DispatchEffect(set.Effects[1].ID)
		})
	})
	f.effects = f.effectRows(t)
}

// effectRows reads the turn's effects.
func (f *failedStart) effectRows(t *testing.T) []journal.Effect {
	t.Helper()
	var set journal.EffectSet
	f.e.withStore(func(s *journal.Store) error {
		return s.Tx(func(tx *journal.Tx) (err error) {
			set, err = tx.EffectSet(f.turn)
			return err
		})
	})
	return set.Effects
}

// wantNoEffectRepeated asserts that the seeded effects were recovered as
// recovery recovers them and nothing more: none was dispatched again, the
// one done keeps its reply, the one cut short has its one outcome,
// uncertain, and the pending one is still pending.
func (f *failedStart) wantNoEffectRepeated(t *testing.T) {
	t.Helper()
	got := f.effectRows(t)
	if len(got) != 3 {
		t.Fatalf("%d effects, want 3", len(got))
	}
	if got[0].State != journal.EffectDone || got[0].ReplySHA256 != f.effects[0].ReplySHA256 ||
		got[1].State != journal.EffectUncertain || got[2].State != journal.EffectPending {
		t.Fatalf("effects %+v, seeded %+v", got, f.effects)
	}
	outcomes := 0
	for _, ev := range f.e.events() {
		if ev.Kind == wire.EventKindEffectOutcome && strings.Contains(string(ev.Data), got[1].ID) {
			outcomes++
		}
	}
	if outcomes != 1 {
		t.Fatalf("%d outcomes of the effect cut short, want 1", outcomes)
	}
}

// startFailing starts a daemon of roster with env, opens a turn whose author
// attempt is outstanding, and forces a reload, which is admitted. It returns
// with the old image at the gate.
func startFailing(t *testing.T, roster string, env ...string) *failedStart {
	t.Helper()
	return startFailingVia(t, "", roster, env...)
}

// startFailingVia is startFailing with the request made by the CLI at
// syndic, when it is not empty; the CLI's result is then f.cli.
func startFailingVia(t *testing.T, syndic, roster string, env ...string) *failedStart {
	t.Helper()
	e := newProcEnv(t, roster)
	p := e.start(procOpts{env: append([]string{gateEnv(e), procScenarioEnv + "=hang"}, env...)})
	p.waitStarted()
	c := p.dial()
	turn := submitSolo(t, c)
	waitProcTurnState(t, c, turn, "author_dispatched")
	_ = c.Close()
	f := &failedStart{e: e, p: p, turn: turn}
	if syndic != "" {
		f.cli = e.runSyndic(syndic, "-force", "-wait", "3s")
	} else {
		f.reply = p.mustReload(true)
	}
	p.waitRole("gated", 1)
	f.seedEffects(t)
	f.holds = e.unreleasedHolds()
	f.holdKeys = e.holdKeys()
	f.counts = e.counts()
	if f.holds == 0 || f.counts.ended != 1 || f.counts.dispatched != 2 {
		t.Fatalf("the forced reload left %+v and %d holds; want some holds, one ended turn and the two seeded dispatches", f.counts, f.holds)
	}
	return f
}

// wantFailed opens the gate and asserts that the new start fails: the
// process exits non-zero with want on standard error, no engine answers, and
// the lock is free.
func (f *failedStart) wantFailed(t *testing.T, want string) {
	t.Helper()
	f.e.touch("gate")
	if code := f.p.exitCode(); code == 0 {
		t.Fatalf("exit 0 from a failed start: %s", f.p.errors())
	}
	if !strings.Contains(f.p.errors(), want) {
		t.Fatalf("stderr %q does not give %q", f.p.errors(), want)
	}
	if _, up := f.p.hello(); up {
		t.Fatal("an engine answers after the failed start")
	}
	if !f.e.lockFree() {
		t.Fatal("the lock is held after the failed start")
	}
}

// wantManualStart asserts that a manual start succeeds, with no effect
// repeated and no hold lost: no attempt is sent again, no turn ended again
// and no effect dispatched again, the seeded effects are as recovery leaves
// them, and every hold the stop recorded is still held.
func (f *failedStart) wantManualStart(t *testing.T) *procDaemon {
	t.Helper()
	manual := f.e.start(procOpts{})
	h := manual.waitStarted()
	if h.ReloadID != "" {
		t.Fatalf("the manual start carries reload_id %q", h.ReloadID)
	}
	if got := f.e.counts(); got != f.counts {
		t.Fatalf("journal counts %+v after the manual start, %+v at the stop: an effect was repeated", got, f.counts)
	}
	if got := f.e.unreleasedHolds(); got != f.holds {
		t.Fatalf("%d holds after the manual start, %d at the stop: a hold was lost", got, f.holds)
	}
	if got := f.e.holdKeys(); !slices.Equal(got, f.holdKeys) {
		t.Fatalf("holds %v after the manual start, %v at the stop", got, f.holdKeys)
	}
	f.wantNoEffectRepeated(t)
	return manual
}

// TestReloadRosterEditedDuringTheStop: the new start reads the file as it is when
// it runs. Edited to another valid roster, it governs the new run, whose
// roster_file_sha256 differs from the one in reload_accepted; edited to an
// invalid one, the process exits non-zero with the refusal, nothing answers,
// and a start after the file is fixed succeeds with no effect repeated and
// no hold lost.
func TestReloadRosterEditedDuringTheStop(t *testing.T) {
	t.Parallel()
	t.Run("valid", func(t *testing.T) {
		t.Parallel()
		e := newProcEnv(t, procRoster())
		p := e.start(procOpts{env: []string{gateEnv(e)}})
		first := p.waitStarted()
		reply := p.mustReload(false)
		p.waitRole("gated", 1)
		e.writeRoster(daemonRoster(unreachableURL, "4s", false))
		edited := fileHash(t, e.rosterPath)
		e.touch("gate")
		second := p.waitReloaded(reply.ReloadID)
		if second.RosterFileSHA256 != edited || reply.RosterFileSHA256 == edited || second.RosterHash == first.RosterHash {
			t.Fatalf("new run %+v, accepted %+v, first %+v: want the run of the edited file", second, reply, first)
		}
		p.stop()
	})
	t.Run("invalid", func(t *testing.T) {
		t.Parallel()
		f := startFailing(t, procRoster())
		good, err := os.ReadFile(f.e.rosterPath)
		if err != nil {
			t.Fatal(err)
		}
		f.e.writeRoster("no_such_key = 1\n" + string(good))
		f.wantFailed(t, "no_such_key")
		if code := f.p.state.ExitCode(); code != 2 {
			t.Fatalf("exit %d, want 2 as a start refusing its roster exits", code)
		}
		f.e.writeRoster(string(good))
		f.wantManualStart(t).stop()
	})
}

// runState is the state of the run with id in the journal.
func (e *procEnv) runState(id string) string {
	e.t.Helper()
	var state string
	err := retryBusy(func() error {
		db, err := journal.Open(e.journalPath)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		return db.Conn().QueryRow(`SELECT state FROM runs WHERE id = ?`, id).Scan(&state)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return state
}

// TestReloadStartFailingAfterRunOpenedIsAbandonedByTheNext: the new start fails
// after run_opened (a test hook). The process exits non-zero with the reason,
// and the next start abandons the run it opened, with no effect repeated and
// no hold lost.
func TestReloadStartFailingAfterRunOpenedIsAbandonedByTheNext(t *testing.T) {
	t.Parallel()
	f := startFailing(t, procRoster(), procFailEnv+"=run_opened")
	f.wantFailed(t, "the start fails after run_opened")
	opened := f.e.eventsOf(wire.EventKindRunOpened)
	if len(opened) != 2 {
		t.Fatalf("%d runs opened, want 2", len(opened))
	}
	failed := runIDOf(t, opened[1])
	if state := f.e.runState(failed); state != "probing" {
		t.Fatalf("the failed start's run is %s, want probing until the next start", state)
	}
	manual := f.wantManualStart(t)
	if state := f.e.runState(failed); state != "abandoned" {
		t.Fatalf("the failed start's run is %s after the next start, want abandoned", state)
	}
	manual.stop()
}

func runIDOf(t *testing.T, ev []byte) string {
	t.Helper()
	var body wire.EvRunOpened
	if err := json.Unmarshal(ev, &body); err != nil {
		t.Fatal(err)
	}
	return body.RunID
}

// TestReloadStartFailingAfterEngineStartedNeverReportsStarted: a new start made to
// fail in hold loading, and one made to fail in apply recovery, after
// engine_started is journaled. A client polls hello throughout, and no hello
// reports the reload's run started. The interleaving at the failure is held:
// the start waits at the failing step, a hello is asked for there, and the
// failed start keeps its server until that hello is answered, so the answer
// given at the failure point is seen, and is not started.
func TestReloadStartFailingAfterEngineStartedNeverReportsStarted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ step, reason string }{
		{"load_holds", "hold loading fails"},
		{"recover_applies", "apply recovery fails"},
	} {
		t.Run(tc.step, func(t *testing.T) {
			t.Parallel()
			e := newProcEnv(t, procRoster())
			p := e.start(procOpts{env: []string{gateEnv(e), procFailEnv + "=" + tc.step, procFailGateEnv + "=1"}})
			p.waitStarted()
			reply := p.mustReload(false)
			p.waitRole("gated", 1)

			var seen sync.Map
			var polls atomic.Int32
			// The poller and the hello at the failure point end before the
			// test's directories are removed, on failure too.
			var clients sync.WaitGroup
			stop := make(chan struct{})
			var stopOnce sync.Once
			endPolling := func() {
				stopOnce.Do(func() { close(stop) })
				clients.Wait()
			}
			t.Cleanup(endPolling)
			clients.Add(1)
			go func() {
				defer clients.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					if h, up := p.hello(); up {
						polls.Add(1)
						seen.Store(h.ReloadID+"/"+h.State, true)
					}
					time.Sleep(time.Millisecond)
				}
			}()
			e.touch("gate")

			// The new start waits at its failing step, engine_started journaled.
			p.waitRole("at-failure", 1)
			journaled := false
			for _, ev := range e.eventsOf(wire.EventKindEngineStarted) {
				journaled = journaled || reloadIDOf(t, ev) == reply.ReloadID
			}
			if !journaled {
				t.Fatal("engine_started of the failing start is not in the journal")
			}
			// A hello asked for at the failure point is answered once the
			// step has failed, while the failed start still serves.
			asked := len(e.recorded("hello-asked"))
			at := make(chan wire.HelloReply, 1)
			clients.Add(1)
			go func() {
				defer clients.Done()
				h, _ := p.hello()
				at <- h
			}()
			p.waitRole("hello-asked", asked+1)
			e.touch("fail-gate")
			p.waitRole("start-failed", 1)
			var h wire.HelloReply
			select {
			case h = <-at:
			case <-time.After(procBudget):
				t.Fatal("the hello asked at the failure point was not answered")
			}
			if h.ReloadID != reply.ReloadID || h.State == "started" || h.State == "" {
				t.Fatalf("hello at the failure point %+v: want the reload's run, not started", h)
			}
			e.touch("exit-gate")

			code := p.exitCode()
			endPolling()
			if code == 0 {
				t.Fatalf("exit 0 from a failed start: %s", p.errors())
			}
			if !strings.Contains(p.errors(), tc.reason) {
				t.Fatalf("stderr %q does not give %q", p.errors(), tc.reason)
			}
			if _, bad := seen.Load(reply.ReloadID + "/started"); bad {
				t.Fatal("hello reported the failed start started")
			}
			// Every answer the engine gave, delivered or not.
			answered := 0
			for _, r := range e.recorded("hello-answered") {
				if r.Args[0] != reply.ReloadID {
					continue
				}
				answered++
				if r.Args[1] == "started" {
					t.Fatalf("the failed start answered a hello %v", r.Args)
				}
			}
			if answered == 0 {
				t.Fatal("the failed start answered no hello")
			}
			t.Logf("%d hellos answered to the poller, %d by the failed start", polls.Load(), answered)
		})
	}
}

// markRoster is a roster whose reviewer is on a remote endpoint, and whose
// local server, the stub, runs unconfined. With scratch, the server's
// instances are given a copy of the workspace, which marks the server, and
// only the author is granted it. Without, the server is file-holding only
// if the journal marks it, and the reviewer is granted it too, without
// file_egress: valid while the server is unmarked, refused once it is (v9
// delta, section 8).
func markRoster(e *procEnv, scratch bool) string {
	r := strings.Replace(markedRoster(), "models = [\"llama3\"]\n", "models = [\"llama3\", \"refmodel\"]\nreferee_model = \"refmodel\"\n", 1)
	r = strings.Replace(r, `models = ["llama2", "llama3"]`, "models = [\"llama2\", \"llama3\", \"refmodel\"]\nreferee_model = \"refmodel\"", 1)
	r = r[:strings.Index(r, "[mcp.docs]")]
	workspace := ""
	if scratch {
		workspace = "workspace = \"scratch\"\n"
	}
	r += fmt.Sprintf(`[tools.exec]
sandbox = "none"

[mcp.stub]
transport = "stdio"
command = %q
args = [%q, %q]
%s[mcp.stub.tools]
alpha = "read"

[presets.mcp]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:stub"]
`, e.exe, mcpStubArg, e.records, workspace)
	if !scratch {
		r += `
[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
reviewer_tools = ["mcp:stub"]
`
	}
	return r
}

// TestReloadMarkCommittedAfterTheCheckRefusesTheNewStart: a mark is committed
// after the check read the marks and before admission, by a turn that ran
// during the check, and the file is unchanged since the check. The new start
// validates against the marks then committed and refuses the roster; the
// process exits non-zero, nothing falls back, and the CLI reports only that
// the restart is not confirmed. Effects of an apply cut short and an
// unreleased capacity hold, staged once the old run's stop is complete and
// before the new image starts, survive the failed start, and a manual start
// after the roster is fixed repeats no effect and loses no hold.
func TestReloadMarkCommittedAfterTheCheckRefusesTheNewStart(t *testing.T) {
	t.Parallel()
	e := newChildrenEnvFor(t, func(e *procEnv) string { return markRoster(e, true) })
	p := e.start(procOpts{env: []string{gateEnv(e), procCheckEnv + "=gate", procScenarioEnv + "=mcp"}})
	p.waitStarted()
	// The file on disk drops workspace from the server. Nothing is marked:
	// the check accepts it.
	e.writeRoster(markRoster(e, false))
	wait := e.runSyndic(buildSyndic(t), "-wait", "3s")
	p.waitRole("check-waiting", 1)
	// A turn gives the server a copy of the workspace, which marks it, and
	// ends before admission.
	turn := submitTo(t, p, "m1", "mcp", t.TempDir())
	c := p.dial()
	got := waitProcTurnState(t, c, turn, "solo_complete", "incomplete", "failed")
	_ = c.Close()
	if got.State != "solo_complete" {
		t.Fatalf("the turn ended %s", got.State)
	}
	if n := len(e.eventsOf("mcp_file_holding")) + len(e.eventsOf("mcp_state_file_holding")); n == 0 {
		t.Fatal("the turn marked nothing")
	}
	e.touch("check-gate")
	// The old run's stop is complete and the new image not yet started:
	// stage what the failed start and a manual start after it must keep,
	// effects of an apply cut short on the turn and an unreleased capacity
	// hold.
	p.waitRole("gated", 1)
	f := &failedStart{e: e, p: p, turn: turn}
	f.seedEffects(t)
	begun := e.eventsOf(wire.EventKindAttemptBegun)
	if len(begun) == 0 {
		t.Fatal("no attempt was begun")
	}
	var body wire.EvAttemptBegun
	if err := json.Unmarshal(begun[0], &body); err != nil || body.AttemptID == "" {
		t.Fatalf("attempt_begun %s: %v", begun[0], err)
	}
	e.withStore(func(s *journal.Store) error {
		return s.OpenHold(journal.Hold{
			AttemptID: body.AttemptID, Pool: "mark-window-pool", EndpointName: "remote", Model: "refmodel",
			Group: []journal.GroupMember{{EndpointName: "remote", Model: "refmodel"}}, HeldSince: time.Now(),
		})
	})
	f.holds, f.holdKeys, f.counts = e.unreleasedHolds(), e.holdKeys(), e.counts()
	if f.holds != 1 || f.counts.dispatched != 2 || len(f.effects) != 3 {
		t.Fatalf("staged %d holds, counts %+v, %d effects", f.holds, f.counts, len(f.effects))
	}
	e.touch("gate")
	code, out := wait()
	if code != reloadExitCode || !strings.Contains(out, "restart not confirmed") || strings.Contains(out, "file egress") {
		t.Fatalf("syndic reload exit %d, want %d with only the restart not confirmed:\n%s", code, reloadExitCode, out)
	}
	if code := p.exitCode(); code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, p.errors())
	}
	if !strings.Contains(p.errors(), "requires file egress") {
		t.Fatalf("stderr %q does not give the refusal", p.errors())
	}
	if _, up := p.hello(); up {
		t.Fatal("an engine answers")
	}
	if n := len(e.eventsOf(wire.EventKindEngineStarted)); n != 1 {
		t.Fatalf("%d runs started, want only the first: nothing falls back", n)
	}
	if !e.lockFree() {
		t.Fatal("the lock is held")
	}
	// The failed start's recovery, which runs before its roster is read,
	// recovered the effects and repeated none of them, and lost no hold.
	if got := e.counts(); got != f.counts {
		t.Fatalf("journal counts %+v after the failed start, %+v staged", got, f.counts)
	}
	if got := e.holdKeys(); !slices.Equal(got, f.holdKeys) {
		t.Fatalf("holds %v after the failed start, %v staged", got, f.holdKeys)
	}
	f.wantNoEffectRepeated(t)
	// The roster that suits the mark, and a manual start: nothing repeated,
	// no hold lost.
	e.writeRoster(markRoster(e, true))
	manual := f.wantManualStart(t)
	manual.stop()
}
