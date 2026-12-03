package engine_test

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// probeBackend wraps the fake backend. At the start of each command it records
// what the call's directories held, then does what a command would: it writes
// a file in each.
type probeBackend struct {
	*sandbox.Fake
	area string
	mu   sync.Mutex
	runs []probeRun
}

type probeRun struct {
	scratch, tmp string
	tmpEntries   int
	scratchNames []string
	proxy        string
}

func (p *probeBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	if strings.HasPrefix(spec.ScratchDir, p.area) {
		run := probeRun{scratch: spec.ScratchDir, tmp: spec.TempDir}
		if spec.Proxy != nil {
			run.proxy = spec.Proxy.Address
		}
		if es, err := os.ReadDir(spec.TempDir); err == nil {
			run.tmpEntries = len(es)
		}
		if es, err := os.ReadDir(spec.ScratchDir); err == nil {
			for _, e := range es {
				run.scratchNames = append(run.scratchNames, e.Name())
			}
		}
		_ = os.WriteFile(filepath.Join(spec.TempDir, "tmp.txt"), []byte("t"), 0o600)
		_ = os.WriteFile(filepath.Join(spec.ScratchDir, "gen.txt"), []byte("g"), 0o600)
		// A directory left without search or write permission.
		for _, d := range []string{spec.ScratchDir, spec.TempDir} {
			locked := filepath.Join(d, "locked")
			_ = os.MkdirAll(filepath.Join(locked, "inner"), 0o700)
			_ = os.WriteFile(filepath.Join(locked, "inner", "f"), []byte("f"), 0o600)
			_ = os.Chmod(filepath.Join(locked, "inner"), 0)
			_ = os.Chmod(locked, 0)
		}
		p.mu.Lock()
		p.runs = append(p.runs, run)
		p.mu.Unlock()
	}
	return p.Fake.Start(ctx, spec)
}

// waitAreaGone waits for the area of every command the engine started in dir
// to be gone from disk, and fails the test when the bound passes. The engine
// removes a call's area when the call's goroutine returns, which for a call
// abandoned by a cancelled or timed-out turn can be after the turn has ended;
// the directories probeBackend leaves locked make the cleanup of a temporary
// directory fail if it runs first.
func waitAreaGone(t *testing.T, dir string) {
	t.Helper()
	deadline := time.Now().Add(enginetest.WaitTimeout)
	for {
		left, err := filepath.Glob(filepath.Join(dir, "syndic-exec-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("call areas %v still on disk", left)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// waitAreaGoneAtCleanup waits as waitAreaGone does when the test ends. dir
// comes from t.TempDir, so the cleanup registered here runs, and the engine
// the test started is stopped, before the directory is removed.
func waitAreaGoneAtCleanup(t *testing.T, dir string) {
	t.Helper()
	t.Cleanup(func() { waitAreaGone(t, dir) })
}

func (p *probeBackend) seen() []probeRun {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]probeRun(nil), p.runs...)
}

// bashRun is a turn whose author calls bash once for each command in one
// tool step, each allowed by the referee.
type bashRun struct {
	h     *enginetest.Harness
	be    *probeBackend
	turn  string
	ws    string
	area  string
	calls []journal.ToolCall
}

// runBashTurn runs the exec preset. The backend answers the self-test of
// engine start, the self-test of the turn and then one script per allowed
// command. allowed is how many commands the referee answers.
func runBashTurn(t *testing.T, commands []string, allowed int, extra string) *bashRun {
	t.Helper()
	return runBashTurnWith(t, commands, allowed, extra, nil)
}

// runBashTurnWith is runBashTurn with a setup that runs on the harness before
// the first request.
func runBashTurnWith(t *testing.T, commands []string, allowed int, extra string, setup func(*enginetest.Harness)) *bashRun {
	t.Helper()
	var scripts []sandbox.FakeScript
	for i := 0; i < allowed; i++ {
		scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte("out " + strconv.Itoa(i) + "\n")}}})
	}
	return runBashScripts(t, commands, scripts, extra, setup)
}

// runBashScripts is runBashTurnWith with the backend's script for each
// allowed command given.
func runBashScripts(t *testing.T, commands []string, cmdScripts []sandbox.FakeScript, extra string, setup func(*enginetest.Harness)) *bashRun {
	t.Helper()
	run := startBashScripts(t, commands, cmdScripts, extra, setup, nil)
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	run.calls = toolCalls(t, run.h, run.turn)
	return run
}

// startBashScripts submits the turn of runBashScripts and returns without
// waiting for it to end. allow replaces the referee's allow reply when not nil.
func startBashScripts(t *testing.T, commands []string, cmdScripts []sandbox.FakeScript, extra string, setup func(*enginetest.Harness), allow *fake.Step) *bashRun {
	t.Helper()
	network := strings.Contains(extra, "network_allow")
	area := t.TempDir()
	allowed := len(cmdScripts)
	scripts := append(sandbox.FakeSelfTestScripts("", network), sandbox.FakeSelfTestScripts("", network)...)
	scripts = append(scripts, cmdScripts...)
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	waitAreaGoneAtCleanup(t, area)
	var step []transport.ToolCall
	for i, c := range commands {
		args, _ := json.Marshal(map[string]string{"command": c})
		step = append(step, call("b"+strconv.Itoa(i), tools.NameBash, string(args)))
	}
	script := []fake.Step{toolStepWith(step...)}
	for i := 0; i < allowed; i++ {
		if i == 0 && allow != nil {
			script = append(script, *allow)
			continue
		}
		script = append(script, enginetest.Reply(commandAllow))
	}
	script = append(script, enginetest.Reply("final answer"))
	opts := append(refereeOpts(), enginetest.WithExec(engine.ExecOptions{
		Backend:  be,
		Shells:   []string{fakeShell(t, "bash")},
		SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
		TempDir:  area,
	}))
	if network {
		opts = append(opts[:len(opts)-1], enginetest.WithExec(engine.ExecOptions{
			Backend:  be,
			Shells:   []string{fakeShell(t, "bash")},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir(), Network: fixtureNetwork},
			TempDir:  area,
		}))
	}
	ws := workspaceDir(t)
	h := enginetest.New(t, execRoster("\n[tools]\nmax_calls_per_turn = 30\n"+extra), map[string][]fake.Step{"author": script}, opts...)
	if setup != nil {
		setup(h)
	}
	reply, err := h.Engine.Submit(toolReq("s1", "exec", ws))
	if err != nil {
		t.Fatal(err)
	}
	return &bashRun{h: h, be: be, turn: reply.TurnID, ws: ws, area: area}
}

// A command over 4,096 bytes is refused before the scratch build: nothing is
// observed, no referee is asked and nothing starts.
func TestBashOverlongCommandRefusedBeforeScratchBuild(t *testing.T) {
	run := runBashTurn(t, []string{strings.Repeat("x", 4097)}, 0, "")
	wantCalls(t, run.calls, [2]string{journal.ToolCallError, "command_too_long"})
	if got := len(run.be.seen()); got != 0 {
		t.Fatalf("%d commands started", got)
	}
	err := run.h.Store.Tx(func(tx *journal.Tx) error {
		obs, err := tx.Observations(run.turn)
		if err != nil || len(obs) != 0 {
			t.Errorf("observations %d, err %v: the scratch was built", len(obs), err)
		}
		ds, err := tx.RefereeDecisionsByTurn(run.turn)
		if err != nil || len(ds) != 0 {
			t.Errorf("referee decisions %d, err %v", len(ds), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A workspace over tools.exec.max_workspace_bytes refuses the call with a tool
// error, removes the partial directory, runs nothing and asks no referee; the
// observations already made stay in the record.
func TestBashWorkspaceOverBoundRefusesAndRunsNothing(t *testing.T) {
	run := runBashTurn(t, []string{"ls"}, 0, "\n[tools.exec]\nmax_workspace_bytes = 1\n")
	wantCalls(t, run.calls, [2]string{journal.ToolCallError, "workspace_bound"})
	if got := len(run.be.seen()); got != 0 {
		t.Fatalf("%d commands started", got)
	}
	if es, err := os.ReadDir(run.area); err != nil || len(es) != 0 {
		t.Errorf("engine temporary area holds %v after the refused call, err %v", es, err)
	}
	err := run.h.Store.Tx(func(tx *journal.Tx) error {
		obs, err := tx.Observations(run.turn)
		if err != nil || len(obs) == 0 {
			t.Errorf("observations %d, err %v: the record forgot what the build observed", len(obs), err)
		}
		ds, err := tx.RefereeDecisionsByTurn(run.turn)
		if err != nil || len(ds) != 0 {
			t.Errorf("referee decisions %d, err %v", len(ds), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// With v5's bound raised above it, the author's twenty-first bash call is
// refused with a tool error and the attempt continues.
func TestBashAuthorTwentyFirstCallRefused(t *testing.T) {
	commands := make([]string, 21)
	for i := range commands {
		commands[i] = "echo " + strconv.Itoa(i)
	}
	run := runBashTurn(t, commands, 20, "")
	want := make([][2]string, 21)
	for i := range want {
		want[i] = [2]string{journal.ToolCallExecuted, ""}
	}
	want[20] = [2]string{journal.ToolCallError, "exec_call_limit"}
	wantCalls(t, run.calls, want...)
	if got := len(run.be.seen()); got != 20 {
		t.Fatalf("%d commands started, want 20", got)
	}
}

// A reviewer's eleventh bash call is refused with a tool error.
func TestBashReviewerEleventhCallRefused(t *testing.T) {
	var (
		mu    sync.Mutex
		codes []string
		once  sync.Once
		h     *enginetest.Harness
	)
	hook := func(turnID, attemptID, _ string) {
		once.Do(func() {
			for i := 0; i < 11; i++ {
				args, _ := json.Marshal(map[string]string{"command": "true"})
				var id string
				err := h.Store.Tx(func(tx *journal.Tx) error {
					rec, err := tx.RecordToolCall(attemptID, 10+i, "r"+strconv.Itoa(i), tools.NameBash, journal.ToolClassExec, args)
					id = rec.ID
					return err
				})
				if err != nil {
					t.Error(err)
					return
				}
				code, err := h.Engine.RunBashAs(turnID, "reviewer", id, "true")
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				codes = append(codes, code)
				mu.Unlock()
			}
		})
	}
	script := []fake.Step{toolStepWith(call("c1", tools.NameReadFile, `{"path":"a.txt"}`)), enginetest.Reply("final answer")}
	opts := append(refereeOpts(), enginetest.WithBeforeToolEffect(hook))
	h = enginetest.New(t, execRoster("\n[tools]\nmax_calls_per_turn = 30\n"), map[string][]fake.Step{"author": script}, opts...)
	reply, err := h.Engine.Submit(toolReq("s1", "exec", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	mu.Lock()
	defer mu.Unlock()
	if len(codes) != 11 || codes[10] != "exec_call_limit" {
		t.Fatalf("codes %v, want the eleventh refused by the call limit", codes)
	}
	for _, c := range codes[:10] {
		if c == "exec_call_limit" {
			t.Fatalf("codes %v: a call within the bound was refused by it", codes)
		}
	}
}

// What a command writes is absent from the next call, from the staging map,
// the change set and the workspace; each call's temporary directory is empty
// at its start and gone after it.
func TestBashWritesAreDiscarded(t *testing.T) {
	run := runBashTurn(t, []string{"echo a > gen.txt", "ls"}, 2, "")
	wantCalls(t, run.calls, [2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallExecuted, ""})
	runs := run.be.seen()
	if len(runs) != 2 {
		t.Fatalf("%d commands started, want 2", len(runs))
	}
	for i, r := range runs {
		if r.tmpEntries != 0 {
			t.Errorf("call %d: temporary directory held %d entries at its start", i, r.tmpEntries)
		}
		for _, n := range r.scratchNames {
			if n == "gen.txt" {
				t.Errorf("call %d: a file an earlier command wrote is in the scratch directory", i)
			}
		}
		if len(r.scratchNames) != 1 || r.scratchNames[0] != "a.txt" {
			t.Errorf("call %d: scratch directory holds %v, want the workspace's a.txt", i, r.scratchNames)
		}
		for _, d := range []string{r.scratch, r.tmp} {
			if _, err := os.Stat(d); !os.IsNotExist(err) {
				t.Errorf("call %d: %s survives the call (err %v)", i, d, err)
			}
		}
	}
	if es, err := os.ReadDir(run.area); err != nil || len(es) != 0 {
		t.Errorf("engine temporary area holds %v after the turn, err %v", es, err)
	}
	for _, n := range []string{"gen.txt", "tmp.txt", "locked"} {
		if _, err := os.Stat(filepath.Join(run.ws, n)); !os.IsNotExist(err) {
			t.Errorf("%s reached the workspace (err %v)", n, err)
		}
	}
	if es, err := os.ReadDir(run.ws); err != nil || len(es) != 1 || es[0].Name() != "a.txt" {
		t.Errorf("workspace holds %v, err %v, want only a.txt", es, err)
	}
	err := run.h.Store.Tx(func(tx *journal.Tx) error {
		staged, err := tx.Staging(run.turn)
		if err != nil || len(staged) != 0 {
			t.Errorf("staging %d entries, err %v", len(staged), err)
		}
		if _, err := tx.ChangeSetForTurn(run.turn); err == nil {
			t.Error("a change set exists")
		}
		ecs, err := tx.ExecCallsByTurn(run.turn)
		if err != nil || len(ecs) != 2 || ecs[0].RefereeDecisionID == "" || ecs[1].Result == nil {
			t.Errorf("exec calls %+v, err %v", ecs, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Under a preset with a change set, what a command writes is not staged and
// not frozen: the change set holds only the author's own write_file.
func TestBashWritesNeverReachChangeSet(t *testing.T) {
	network := false
	area := t.TempDir()
	scripts := append(sandbox.FakeSelfTestScripts("", network), sandbox.FakeSelfTestScripts("", network)...)
	scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte("out\n")}}})
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	waitAreaGoneAtCleanup(t, area)
	bashArgs, _ := json.Marshal(map[string]string{"command": "echo a > gen.txt"})
	author := []fake.Step{
		toolStepWith(
			call("w1", tools.NameWriteFile, `{"path":"b.txt","content":"new file\n"}`),
			call("b1", tools.NameBash, string(bashArgs)),
		),
		enginetest.Reply(commandAllow),
		enginetest.Reply(authorText),
	}
	reviewer := []fake.Step{enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})}
	roster := refereeRoster(`
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write", "exec"]

[tools]
max_calls_per_turn = 30
`)
	opts := append(refereeOpts(), enginetest.WithExec(engine.ExecOptions{
		Backend:  be,
		Shells:   []string{fakeShell(t, "bash")},
		SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
		TempDir:  area,
	}))
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": author, "reviewer": reviewer}, opts...)
	ws := workspaceDir(t)
	reply, err := h.Engine.Submit(toolReq("s1", "execreview", ws))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	if n := len(be.seen()); n != 1 {
		t.Fatalf("%d commands started, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(ws, "gen.txt")); !os.IsNotExist(err) {
		t.Errorf("gen.txt reached the workspace (err %v)", err)
	}
	cs, err := h.Store.ChangeSetForTurn(reply.TurnID)
	if err != nil || len(cs.Paths) != 1 || cs.Paths[0].Path != "b.txt" {
		t.Fatalf("change set = %+v, %v", cs, err)
	}
	err = h.Store.Tx(func(tx *journal.Tx) error {
		staged, err := tx.Staging(reply.TurnID)
		if err != nil {
			return err
		}
		for _, e := range staged {
			if e.Path != "b.txt" {
				t.Errorf("staging holds %q, want only b.txt", e.Path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// fixtureNetwork is the self-test's proxy fixture, for a fake backend that
// connects to nothing.
func fixtureNetwork() (sandbox.NetworkFixture, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return sandbox.NetworkFixture{}, err
	}
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = ln.Close()
		return sandbox.NetworkFixture{}, err
	}
	return sandbox.NetworkFixture{
		Listener:  sandbox.Listener{Network: "tcp", Address: ln.Addr().String()},
		ProxyURL:  "http://syndic:x@" + ln.Addr().String(),
		OtherAddr: other.Addr().String(),
		Close:     func() { _ = ln.Close(); _ = other.Close() },
	}, nil
}

// A call under a network list has its own proxy listener, revoked when the
// call ends.
func TestBashProxyListenerRevokedWhenCallEnds(t *testing.T) {
	run := runBashTurn(t, []string{"curl example.com"}, 1, "\n[tools.exec]\nnetwork_allow = [\"example.com\"]\n")
	wantCalls(t, run.calls, [2]string{journal.ToolCallExecuted, ""})
	runs := run.be.seen()
	if len(runs) != 1 || runs[0].proxy == "" {
		t.Fatalf("runs %+v: the command had no proxy listener", runs)
	}
	if c, err := net.DialTimeout("tcp", runs[0].proxy, time.Second); err == nil {
		_ = c.Close()
		t.Fatalf("the proxy listener %s still accepts after the call", runs[0].proxy)
	}
}

// A gate that closes after the pre-check, while the call is journaled, ends
// the call with a gate_closed tool error: nothing starts, and no outcome is
// journaled, since nothing was cancelled or abandoned.
func TestBashGateClosedAfterPreCheck(t *testing.T) {
	run := runBashTurnWith(t, []string{"echo hi"}, 1, "", func(h *enginetest.Harness) {
		h.Engine.SetExecBeforeRunHook(func() { h.Engine.ExecGate().Close("call b0 unverified") })
	})
	wantCalls(t, run.calls, [2]string{journal.ToolCallError, "not_offered"})
	if got := len(run.be.seen()); got != 0 {
		t.Fatalf("%d commands started after the gate closed", got)
	}
	err := run.h.Store.Tx(func(tx *journal.Tx) error {
		ecs, err := tx.ExecCallsByTurn(run.turn)
		if err != nil || len(ecs) != 1 || len(ecs[0].Outcomes) != 0 || ecs[0].Result != nil {
			t.Errorf("exec calls %+v, err %v; want one with no outcome or result", ecs, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A call whose containment is unverified keeps its scratch and temporary
// directories past the end of the call and of the turn.
func TestBashContainmentUnverifiedRetainsDirectories(t *testing.T) {
	run := runBashScripts(t, []string{"sleep 100 &"}, []sandbox.FakeScript{{NeverConfirm: true}},
		"\n[tools.exec]\nkill_grace_s = 1\ncleanup_deadline_s = 1\n", nil)
	t.Cleanup(func() {
		if err := engine.RemoveCallArea(run.area); err != nil {
			t.Error(err)
		}
	})
	wantCalls(t, run.calls, [2]string{journal.ToolCallError, "containment_unverified"})
	runs := run.be.seen()
	if len(runs) != 1 {
		t.Fatalf("%d commands started, want 1", len(runs))
	}
	for _, d := range []string{runs[0].scratch, runs[0].tmp} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s was removed: %v", d, err)
		}
	}
}

// A web_fetch whose URL contains 16 bytes of an earlier command's output is
// refused by the canary, whether the command ran in an earlier step or in the
// same tool step before the fetch: the output was added when the result was
// recorded.
func TestBashOutputCanaryRefusesWebFetch(t *testing.T) {
	const output = "zq-output-0123456789abcdef-qz\n"
	bashArgs, _ := json.Marshal(map[string]string{"command": "make-output"})
	leak := "https://" + fetchHost + "/?q=output-0123456789abcdef"
	for name, steps := range map[string][]fake.Step{
		"same step": {
			toolStepWith(call("b1", tools.NameBash, string(bashArgs)), fetchCall("f1", leak)),
			enginetest.Reply(commandAllow),
			enginetest.Reply("final answer"),
		},
		"later step": {
			toolStepWith(call("b1", tools.NameBash, string(bashArgs))),
			enginetest.Reply(commandAllow),
			toolStepWith(fetchCall("f1", leak)),
			enginetest.Reply("final answer"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			area := t.TempDir()
			scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
			scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte(output)}}})
			be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
			waitAreaGoneAtCleanup(t, area)
			roster := searchRoster(`
[presets.execweb]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read", "exec", "web"]
`)
			sh := newFetchHarness(t, roster, map[string][]fake.Step{"author": steps}, okPage, enginetest.WithExec(engine.ExecOptions{
				Backend:  be,
				Shells:   []string{fakeShell(t, "bash")},
				SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
				TempDir:  area,
			}))
			reply, err := sh.Engine.Submit(toolReq("s1", "execweb", workspaceDir(t)))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
			calls := toolCalls(t, sh.Harness, reply.TurnID)
			wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
			if text := resultText(t, sh, calls[1]); !strings.Contains(text, tools.RuleCanary) {
				t.Fatalf("refusal text %q, want the canary rule named", text)
			}
			if lookups, dials := sh.net.counts(); lookups != 0 || dials != 0 {
				t.Fatalf("lookups %d dials %d, want nothing sent", lookups, dials)
			}
		})
	}
}

// A command's output joins the canary inside the transaction that records its
// result, so no web call of another role can pass its re-check after the
// record and be screened before the output is held. One reviewer's web_fetch
// waits until the other reviewer's bash result is visible in the journal. The
// runner is held as its output is about to join the canary until that fetch
// has been answered, or for a second if the fetch never sees the result. With
// the exposure inside the record's transaction the fetch cannot see the result
// while the runner is held, so it is screened after the exposure and refused;
// with the exposure after the commit the fetch would be screened in between
// and let through.
func TestBashOutputCanaryRefusesConcurrentFetchOfOtherRole(t *testing.T) {
	const output = "zq-output-0123456789abcdef-qz\n"
	bashArgs, _ := json.Marshal(map[string]string{"command": "make-output"})
	leak := "https://" + fetchHost + "/?q=output-0123456789abcdef"
	area := t.TempDir()
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte(output)}}})
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	waitAreaGoneAtCleanup(t, area)
	roster := strings.Replace(reviewRoster("author", "runner", "fetcher"), `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1) + `
[presets.raced]
mode = "review"
author = "author"
required_reviewers = ["runner", "fetcher"]
tools = ["read"]
reviewer_tools = ["read", "exec", "web"]
`

	var sh *searchHarness
	seen := make(chan struct{})
	var turnID atomic.Value
	hook := func(turn, _, name string) {
		if name != tools.NameWebFetch {
			return
		}
		turnID.Store(turn)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			calls, err := sh.Store.ToolCallsByTurn(turn, "runner")
			if err == nil && len(calls) == 1 && calls[0].Result != nil {
				close(seen)
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Error("the bash result was never recorded")
	}
	sh = newFetchHarness(t, roster, map[string][]fake.Step{
		// The author answers, then is the referee of the runner's command.
		"author":  {enginetest.Reply(authorText), enginetest.Reply(commandAllow)},
		"runner":  {toolStepWith(call("b1", tools.NameBash, string(bashArgs))), approveStep()},
		"fetcher": {toolStepWith(fetchCall("f1", leak)), approveStep()},
	}, okPage,
		enginetest.WithToolCalls("runner", transport.TriYes),
		enginetest.WithToolCalls("fetcher", transport.TriYes),
		enginetest.WithBeforeToolEffect(hook),
		enginetest.WithExec(engine.ExecOptions{
			Backend:  be,
			Shells:   []string{fakeShell(t, "bash")},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
			TempDir:  area,
		}))
	sh.Engine.SetExecBeforeExposeHook(func() {
		select {
		case <-seen:
		case <-time.After(time.Second):
			return
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			calls, err := sh.Store.ToolCallsByTurn(turnID.Load().(string), "fetcher")
			if err == nil && len(calls) == 1 && calls[0].Result != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Error("the fetch was not answered while the runner was held")
	})
	reply, err := sh.Engine.Submit(toolReq("s1", "raced", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateApproved, "all_approved")
	wantCalls(t, reviewerCallsOf(t, sh.Harness, reply.TurnID, "runner"), [2]string{journal.ToolCallExecuted, ""})
	fcalls := reviewerCallsOf(t, sh.Harness, reply.TurnID, "fetcher")
	wantCalls(t, fcalls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	if text := resultText(t, sh, fcalls[0]); !strings.Contains(text, tools.RuleCanary) {
		t.Fatalf("refusal text %q, want the canary rule named", text)
	}
	if lookups, dials := sh.net.counts(); lookups != 0 || dials != 0 {
		t.Fatalf("lookups %d dials %d, want nothing sent", lookups, dials)
	}
}

// evidenceOf pages the turn's evidence events as the evidence request does,
// resuming after each page's last sequence number (the reconnect path).
func evidenceOf(t *testing.T, h *enginetest.Harness, turn string, limit int) []journal.Event {
	t.Helper()
	var out []journal.Event
	var after int64
	for i := 0; i < 1000; i++ {
		page, err := h.Store.TurnEventsOfKinds(turn, wire.EvidenceEventKinds, after, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			return out
		}
		out = append(out, page...)
		after = page[len(page)-1].Seq
	}
	t.Fatal("evidence did not end")
	return nil
}

func evidenceKinds(evs []journal.Event) []string {
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Kind)
	}
	return out
}

// A bash call's referee decision, command and result are evidence events: the
// command and output by hash, the exit status inline, resumable from a cursor.
func TestEvidenceReturnsBashCallDecisionAndResult(t *testing.T) {
	run := runBashTurn(t, []string{"echo hi"}, 1, "")
	evs := evidenceOf(t, run.h, run.turn, 1)
	kinds := evidenceKinds(evs)
	for _, want := range []string{wire.EventKindRefereeDecision, wire.EventKindExecCall, wire.EventKindExecResult} {
		if !slices.Contains(kinds, want) {
			t.Fatalf("evidence kinds %v lack %s", kinds, want)
		}
	}
	if all := evidenceOf(t, run.h, run.turn, 100); !slices.Equal(evidenceKinds(all), kinds) {
		t.Fatalf("paged by one %v, in one page %v", kinds, evidenceKinds(all))
	}
	for _, ev := range evs {
		var d map[string]any
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			t.Fatal(err)
		}
		switch ev.Kind {
		case wire.EventKindExecCall:
			if d["command_sha256"] != sha256Hex("echo hi") {
				t.Errorf("exec_call %v: command hash", d)
			}
		case wire.EventKindExecResult:
			if d["exit_code"] != float64(0) || d["output_sha256"] != sha256Hex("out 0\n") {
				t.Errorf("exec_result %v: exit status or output hash", d)
			}
		}
	}
}

// An abandoned call is evidence beside its exec_call, with no result.
func TestEvidenceReturnsAbandonedBashCall(t *testing.T) {
	run := startBashScripts(t, []string{"sleep 100"}, []sandbox.FakeScript{longCommand}, "", nil, nil)
	waitCommandStarted(t, run)
	if err := run.h.Engine.Cancel(run.turn); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, run.h, run.turn, engine.StateCancelled, "cancelled")
	wantAbandoned(t, run, journal.ExecCauseCancelled)
	kinds := evidenceKinds(evidenceOf(t, run.h, run.turn, 1))
	if !slices.Contains(kinds, wire.EventKindExecCall) || !slices.Contains(kinds, wire.EventKindExecAbandoned) || slices.Contains(kinds, wire.EventKindExecResult) {
		t.Fatalf("evidence kinds %v", kinds)
	}
}
