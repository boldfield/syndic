package local

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
)

// stateFixture is a run built by NewRun under a roster's sandbox setting,
// with a confined and an unconfined fake backend that record each start.
type stateFixture struct {
	l            *Lister
	c            *Caller
	conf, unconf *sandbox.Fake
	turnTests    int
	notices      []string
}

func newStateFixture(t *testing.T, setting string, servers map[string]config.MCPServer, startPasses bool) *stateFixture {
	t.Helper()
	return newStateFixtureWith(t, setting, servers, startPasses, alphaServer())
}

func newStateFixtureWith(t *testing.T, setting string, servers map[string]config.MCPServer, startPasses bool, srv *mcptest.Server) *stateFixture {
	t.Helper()
	f := &stateFixture{}
	var mu sync.Mutex
	f.conf = sandbox.NewFake(sandbox.Required(true), longRunning, longRunning, longRunning, longRunning)
	f.unconf = sandbox.NewFakeUnconfined(longRunning, longRunning, longRunning, longRunning)
	startTest := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		if startPasses {
			return sandbox.SelfTestResult{}
		}
		return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "failed"}}}
	}
	o := runOptions(t, &bridgeBackend{Fake: f.conf, srv: srv, t: t}, startTest)
	o.Unconfined = &bridgeBackend{Fake: f.unconf, srv: srv, t: t}
	o.RunTurnSelfTest = func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		mu.Lock()
		f.turnTests++
		mu.Unlock()
		return sandbox.SelfTestResult{}
	}
	o.Notice = func(line string) {
		mu.Lock()
		f.notices = append(f.notices, line)
		mu.Unlock()
	}
	o.Roster.Tools = &config.ToolsConfig{Exec: &config.ExecConfig{Sandbox: setting}}
	o.Roster.MCP.Servers = servers
	l, err := NewRun(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	f.l, f.c = l, NewCaller(l)
	t.Cleanup(func() { _ = f.c.Stop() })
	return f
}

func (f *stateFixture) starts() []sandbox.FakeStart { return sandbox.StartsConfined(f.conf, f.unconf) }

func turnServer() config.MCPServer {
	s := stdioServer()
	s.Instance = config.MCPInstanceTurn
	return s
}

func runServer() config.MCPServer {
	s := stdioServer()
	s.Instance = config.MCPInstanceRun
	return s
}

// callFrom sends the alpha call of server name from the turn turnID, which is
// recorded "none" when none is set.
func (f *stateFixture) callFrom(t *testing.T, name string, cfg config.MCPServer, turnID string, none bool) mcp.CallReply {
	t.Helper()
	owner := "turn:" + turnID + "/alice"
	if cfg.Instance == config.MCPInstanceRun {
		owner = RunOwner
	}
	req := callerRequest(cfg, owner)
	req.Server, req.TurnID, req.TurnNone = name, turnID, none
	return f.c.Call(t.Context(), req)
}

// CS-11 acceptance line 18: in a turn recorded none, a turn instance and the
// turn's listing instance of an instance = "turn" server start unconfined
// under a roster whose sandbox is "required", no server self-test is run, no
// proxy is made, and the displayed line names the server.
func TestTurnNoneTurnInstancesStartUnconfined(t *testing.T) {
	cfg := turnServer()
	cfg.NetworkAllow = []string{"example.com"}
	f := newStateFixture(t, config.ExecSandboxRequired, map[string]config.MCPServer{"srv": cfg}, true)

	if _, err := f.l.ListFor(t.Context(), "srv", cfg, mcp.ListOptions{}, true); err != nil {
		t.Fatal(err)
	}
	if r := f.callFrom(t, "srv", cfg, "t1", true); r.Kind != mcp.CallResult {
		t.Fatalf("call = %+v", r)
	}
	starts := f.starts()
	if len(starts) != 2 {
		t.Fatalf("starts = %d, want the listing instance and the turn instance", len(starts))
	}
	for i, s := range starts {
		if s.Confined {
			t.Errorf("start %d was confined", i)
		}
		if s.Spec.Proxy != nil {
			t.Errorf("start %d has a proxy listener", i)
		}
		for _, kv := range s.Spec.Env {
			if strings.Contains(strings.ToLower(kv), "proxy") {
				t.Errorf("start %d carries %q", i, kv)
			}
		}
	}
	if f.turnTests != 0 {
		t.Fatalf("a turn self-test ran %d times for a turn recorded none", f.turnTests)
	}
	want := mcp.UnconfinedLine("srv", sandbox.NoneNotice)
	if !slices.Contains(f.notices, want) {
		t.Fatalf("notices = %q, want %q", f.notices, want)
	}

	// A sandboxed turn's instance is confined, under the same roster, with
	// its self-test run and its proxy made.
	if r := f.callFrom(t, "srv", cfg, "t2", false); r.Kind != mcp.CallResult {
		t.Fatalf("sandboxed call = %+v", r)
	}
	last := f.starts()[2]
	if !last.Confined || last.Spec.Proxy == nil || f.turnTests != 1 {
		t.Fatalf("sandboxed start = %+v, turn tests %d", last, f.turnTests)
	}
}

// CS-11 acceptance line 18 and line 13a: the run instance of an
// instance = "run" server is one confined process, started once, for calls
// and listings of turns of both states.
func TestRunInstanceIsOneConfinedProcessForBothStates(t *testing.T) {
	cfg := runServer()
	f := newStateFixture(t, config.ExecSandboxRequired, map[string]config.MCPServer{"srv": cfg}, true)

	for _, none := range []bool{true, false} {
		if _, err := f.l.ListFor(t.Context(), "srv", cfg, mcp.ListOptions{}, none); err != nil {
			t.Fatal(err)
		}
	}
	for i, none := range []bool{true, false, true, false} {
		if r := f.callFrom(t, "srv", cfg, "t"+string(rune('1'+i)), none); r.Kind != mcp.CallResult {
			t.Fatalf("call %d = %+v", i, r)
		}
	}
	var runStarts int
	for _, s := range f.starts() {
		if !s.Confined {
			t.Fatalf("a process of an instance = \"run\" server started unconfined: %+v", s)
		}
		runStarts++
	}
	// One run instance for the four calls and the listing.
	if runStarts != 1 {
		t.Fatalf("%d starts, want the run instance once", runStarts)
	}
	if len(f.unconf.Starts()) != 0 {
		t.Fatal("an unconfined process started")
	}
	if len(f.notices) != 0 {
		t.Fatalf("notices = %q", f.notices)
	}
}

// CS-11 acceptance line 18a: with the server self-test failed at start, a
// turn recorded none is offered an instance = "turn" server and not an
// instance = "run" one; a sandboxed turn is offered neither.
func TestFailedSelfTestOffersTurnNoneOnlyTurnInstanceServers(t *testing.T) {
	servers := map[string]config.MCPServer{"perturn": turnServer(), "perrun": runServer()}
	f := newStateFixture(t, config.ExecSandboxRequired, servers, false)
	if f.l.Off() == "" {
		t.Fatal("the self-test did not fail the run")
	}

	if r := f.callFrom(t, "perturn", servers["perturn"], "t1", true); r.Kind != mcp.CallResult {
		t.Fatalf("turn server, turn none: %+v", r)
	}
	if _, err := f.l.ListFor(t.Context(), "perturn", servers["perturn"], mcp.ListOptions{}, true); err != nil {
		t.Fatalf("listing of a turn server for a turn none: %v", err)
	}
	if r := f.callFrom(t, "perrun", servers["perrun"], "t1", true); r.Sent || !errors.Is(r.Err, mcp.ErrNotOffered) {
		t.Fatalf("run server, turn none: %+v", r)
	}
	if _, err := f.l.ListFor(t.Context(), "perrun", servers["perrun"], mcp.ListOptions{}, true); !errors.Is(err, mcp.ErrNotOffered) {
		t.Fatalf("listing of a run server for a turn none: %v", err)
	}
	for _, name := range []string{"perturn", "perrun"} {
		if r := f.callFrom(t, name, servers[name], "t2", false); r.Sent || !errors.Is(r.Err, mcp.ErrNotOffered) {
			t.Fatalf("%s, sandboxed turn: %+v", name, r)
		}
		if _, err := f.l.List(t.Context(), name, servers[name], mcp.ListOptions{}); !errors.Is(err, mcp.ErrNotOffered) {
			t.Fatalf("%s listed for a sandboxed turn: %v", name, err)
		}
	}
	for _, s := range f.starts() {
		if s.Confined {
			t.Fatalf("a confined process started after a failed self-test: %+v", s)
		}
	}
}

// CS-11 acceptance line 19, identity: the policy hash of a server whose
// instance is "turn" differs between a sandboxed turn and a turn recorded
// none and is the same across two turns of a state; that of a server whose
// instance is "run" is the same for both; under sandbox = "none" every
// identity is the unconfined one and differs from the one under "required".
func TestPolicyHashFollowsTheProcessThatServes(t *testing.T) {
	servers := map[string]config.MCPServer{"perturn": turnServer(), "perrun": runServer()}
	req := newStateFixture(t, config.ExecSandboxRequired, servers, true).l
	hash := func(l *Lister, name string, none bool) string {
		t.Helper()
		h, err := l.PolicyHashFor(servers[name], none)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if hash(req, "perturn", true) == hash(req, "perturn", false) {
		t.Fatal("a turn server has one identity in both states")
	}
	// Two turns of one state: the hash does not depend on the turn.
	again := newStateFixture(t, config.ExecSandboxRequired, servers, true).l
	for _, none := range []bool{true, false} {
		if hash(req, "perturn", none) != hash(again, "perturn", none) {
			t.Fatalf("identity is not stable within a state (turn none %v)", none)
		}
	}
	if hash(req, "perrun", true) != hash(req, "perrun", false) {
		t.Fatal("a run server has two identities")
	}
	if h, _ := req.PolicyHash(servers["perturn"]); h != hash(req, "perturn", false) {
		t.Fatal("PolicyHash is not the sandboxed turn's")
	}

	none := newStateFixture(t, config.ExecSandboxNone, servers, true).l
	for _, name := range []string{"perturn", "perrun"} {
		if hash(none, name, false) != hash(none, name, true) {
			t.Fatalf("%s under none has two identities", name)
		}
		if hash(none, name, false) == hash(req, name, false) {
			t.Fatalf("%s: the identity under none equals the confined one", name)
		}
	}
	if hash(none, "perturn", false) != hash(req, "perturn", true) {
		t.Fatal("the unconfined identity differs between rosters")
	}
}

// CS-11 deliverable 6: a listing that belongs to no turn runs under the
// roster's sandbox: List is confined under "required" for either kind.
func TestListWithoutATurnRunsUnderTheRoster(t *testing.T) {
	servers := map[string]config.MCPServer{"perturn": turnServer(), "perrun": runServer()}
	f := newStateFixture(t, config.ExecSandboxRequired, servers, true)
	for name, cfg := range servers {
		if _, err := f.l.List(t.Context(), name, cfg, mcp.ListOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if s := f.starts(); len(s) != 2 || !s[0].Confined || !s[1].Confined {
		t.Fatalf("starts = %+v, want two confined", s)
	}
}

// CS-11 deliverable 7: a closed execution gate stops an unconfined instance
// as it stops any: nothing is started for a turn recorded none.
func TestClosedGateStopsUnconfinedInstances(t *testing.T) {
	cfg := turnServer()
	f := newStateFixture(t, config.ExecSandboxRequired, map[string]config.MCPServer{"srv": cfg}, true)
	f.l.run.Gate.Close("a command was not confirmed gone")
	if _, err := f.l.ListFor(t.Context(), "srv", cfg, mcp.ListOptions{}, true); !errors.Is(err, mcp.ErrNotOffered) {
		t.Fatalf("listing: %v", err)
	}
	if r := f.callFrom(t, "srv", cfg, "t1", true); r.Sent {
		t.Fatalf("call = %+v", r)
	}
	if n := len(f.starts()); n != 0 {
		t.Fatalf("%d processes started on a closed gate", n)
	}
}

// CS-11 line 18: the run instance's directories have one owner. A persistent
// run server that was listed is then called: the call joins the process the
// listing started, takes no second state directory, and a fresh one's
// directories are the ones the process runs in.
func TestRunServerListedThenCalledSharesOneProcessAndDirectories(t *testing.T) {
	for _, state := range []string{config.MCPStatePersistent, config.MCPStateFresh} {
		t.Run(state, func(t *testing.T) {
			cfg := runServer()
			cfg.State = state
			f := newStateFixture(t, config.ExecSandboxRequired, map[string]config.MCPServer{"srv": cfg}, true)
			if _, err := f.l.ListFor(t.Context(), "srv", cfg, mcp.ListOptions{}, false); err != nil {
				t.Fatal(err)
			}
			for i, none := range []bool{false, true} {
				if r := f.callFrom(t, "srv", cfg, "t"+string(rune('1'+i)), none); r.Kind != mcp.CallResult {
					t.Fatalf("call %d = %+v", i, r)
				}
			}
			if n := len(f.starts()); n != 1 {
				t.Fatalf("%d starts, want the run instance once", n)
			}
		})
	}
}

// CS-11 line 18: a legacy run server is initialized once for the life of its
// process, however many listings and calls reach it, and a listing made while
// a call is in flight does not share the pipes with it.
func TestRunServerLegacySessionIsOneAndSerialized(t *testing.T) {
	srv := mcptest.New(mcptest.Config{
		Revisions: []string{mcptest.Legacy},
		Tools:     []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls:     map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("one")}},
	})
	cfg := runServer()
	cfg.Protocol = "2025-11-25"
	f := newStateFixtureWith(t, config.ExecSandboxRequired, map[string]config.MCPServer{"srv": cfg}, true, srv)

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := f.l.ListFor(t.Context(), "srv", cfg, mcp.ListOptions{}, i%2 == 0); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			req := callerRequest(cfg, RunOwner)
			req.Revision, req.TurnID = mcp.LegacyRevision, "t"+string(rune('1'+i))
			if r := f.c.Call(t.Context(), req); r.Kind != mcp.CallResult && r.Kind != mcp.CallServerError {
				t.Errorf("call = %+v", r)
			}
		}()
	}
	wg.Wait()
	if n := srv.Count("initialize"); n != 1 {
		t.Fatalf("initialize sent %d times, want once", n)
	}
	if n := len(f.starts()); n != 1 {
		t.Fatalf("%d starts, want one", n)
	}
}

// CS-11 line 18a: the turn's self-test governs each turn's calls to the run
// instance, one already running included: a sandboxed turn and then a turn
// recorded none each run it, and a turn whose test fails is refused while the
// other is served.
func TestRunInstanceCallsAreHeldToEachTurnsSelfTest(t *testing.T) {
	cfg := runServer()
	f := newStateFixture(t, config.ExecSandboxRequired, map[string]config.MCPServer{"srv": cfg}, true)
	for i, none := range []bool{false, true, false} {
		if r := f.callFrom(t, "srv", cfg, "t"+string(rune('1'+i)), none); r.Kind != mcp.CallResult {
			t.Fatalf("call %d = %+v", i, r)
		}
	}
	if f.turnTests != 3 {
		t.Fatalf("%d turn self-tests for three turns, want 3", f.turnTests)
	}
	// A second call of a turn does not run its test again.
	if r := f.callFrom(t, "srv", cfg, "t1", false); r.Kind != mcp.CallResult {
		t.Fatalf("repeat call = %+v", r)
	}
	if f.turnTests != 3 {
		t.Fatalf("%d turn self-tests after a repeat call, want 3", f.turnTests)
	}

	// A failed per-turn test refuses that turn only.
	failing := newStateFixture(t, config.ExecSandboxRequired, map[string]config.MCPServer{"srv": cfg}, true)
	failing.l.run.TurnSelfTest = func(context.Context) string { return "turn_self_test_failed" }
	if r := failing.callFrom(t, "srv", cfg, "t1", true); r.Sent || !errors.Is(r.Err, mcp.ErrNotOffered) {
		t.Fatalf("run server, failed turn test: %+v", r)
	}
	turn := turnServer()
	if r := failing.callFrom(t, "srv", turn, "t2", true); r.Kind != mcp.CallResult {
		t.Fatalf("turn none server is held to a self-test: %+v", r)
	}
}

// CS-11 deliverable 6: a listing that belongs to no turn, made by a lister
// that has no caller, ends the run server's process when it is done.
func TestListWithoutACallerEndsTheRunServerProcess(t *testing.T) {
	cfg := runServer()
	f := newStateFixture(t, config.ExecSandboxRequired, map[string]config.MCPServer{"srv": cfg}, true)
	f.l.caller = nil
	if _, err := f.l.List(t.Context(), "srv", cfg, mcp.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if s := f.starts(); len(s) != 1 || !s[0].Confined {
		t.Fatalf("starts = %+v, want one confined", s)
	}
	if len(f.conf.Terminations()) == 0 {
		t.Fatal("the listing's process was left running")
	}
}
