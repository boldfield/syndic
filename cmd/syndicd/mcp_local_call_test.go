package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Daemon-level tests of a call to a local server: the daemon's real
// newMCPOptions under the engine, the fake adapter, the fake sandbox backend
// and a fixture stdio server.

func localCallRoster(timeoutS int, extra string) string {
	r := callRoster("http://unused.invalid", "")
	i := strings.Index(r, "[mcp.docs]")
	j := strings.Index(r, "[presets.mcpsolo]")
	r = r[:i] + r[j:]
	r = strings.ReplaceAll(r, `mcp:docs`, `mcp:docs`)
	return r + `
[mcp.docs]
transport = "stdio"
command = "srv"
timeout_s = ` + strconv.Itoa(timeoutS) + `
` + extra + `
[mcp.docs.tools]
alpha = "read"
`
}

// startLocal starts an engine whose MCP seam is the daemon's, over deps.
func startLocal(t *testing.T, srv *mcptest.Server, deps *localDeps, roster string, scripts map[string][]fake.Step, extra ...enginetest.Option) *enginetest.Harness {
	t.Helper()
	return startLocalWrapped(t, srv, deps, roster, scripts, nil, extra...)
}

// startLocalWrapped is startLocal with wrap applied to the seam's options.
func startLocalWrapped(t *testing.T, srv *mcptest.Server, deps *localDeps, roster string, scripts map[string][]fake.Step, wrap func(*engine.MCPOptions), extra ...enginetest.Option) *enginetest.Harness {
	t.Helper()
	opts := newMCPOptions(noSecrets{}, nil, deps)
	if wrap != nil {
		wrap(&opts)
	}
	options := append([]enginetest.Option{enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithMCP(opts), enginetest.NoStart()}, extra...)
	h := enginetest.New(t, roster, scripts, options...)
	deps.Store = h.Store
	deps.Gate = h.Engine.ExecGate()
	deps.BeforeStart = func(req mcp.InstanceRequest) error {
		return h.Engine.MarkMCPWorkspaceStart(req.Server, req.StateKey)
	}
	path := filepath.Join(filepath.Dir(h.RosterPath), mcp.PinFileName)
	snap, _, err := mcp.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	def, err := mcp.BuildDefinition(mcptest.NewTool("alpha", "searches"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if snap, err = snap.Set("docs", def); err != nil {
		t.Fatal(err)
	}
	if err := snap.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return h
}

// localDeps returns deps over the fixture server, with the journal and the
// gate of the engine set by startLocal.
func newLocalDeps(t *testing.T, srv *mcptest.Server, caps sandbox.CapSet, selfTest func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult) (*localDeps, *bridgeBackend) {
	t.Helper()
	hold := sandbox.FakeScript{Runtime: time.Hour}
	b := &bridgeBackend{Fake: sandbox.NewFake(caps, hold, hold, hold, hold, hold, hold), srv: srv, t: t}
	return &localDeps{
		Exec:         engine.ExecOptions{Backend: b},
		StateDir:     t.TempDir(),
		SelfTest:     selfTest,
		TurnSelfTest: selfTest,
	}, b
}

func mcpEventKinds(t *testing.T, h *enginetest.Harness) []string {
	t.Helper()
	evs, err := h.Store.EventsSince(0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range evs {
		if strings.HasPrefix(e.Kind, "mcp_") && e.Kind != "mcp_connection" {
			kinds = append(kinds, e.Kind)
		}
	}
	return kinds
}

// listings is how many listing instances a turn's start takes: one for the
// pin file and one for the turn's offer.
const listings = 2

func indexOf(kinds []string, kind string, from int) int {
	for i := from; i < len(kinds); i++ {
		if kinds[i] == kind {
			return i
		}
	}
	return -1
}

func authorCallsAlpha(args string) map[string][]fake.Step {
	return map[string][]fake.Step{
		"author": {callStep(toolCall("c1", "mcp_0_alpha", args)), allowStep(), enginetest.Reply(callAuthorText)},
	}
}

func localReadServer(rev string) *mcptest.Server {
	return mcptest.New(mcptest.Config{
		Revisions: []string{rev},
		Tools:     []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls:     map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("found it")}},
	})
}

func TestDaemonLocalCallSendsOnceUnderEachRevision(t *testing.T) {
	for _, rev := range []string{mcptest.Current, mcptest.Legacy} {
		t.Run(rev, func(t *testing.T) {
			srv := localReadServer(rev)
			deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
			h := startLocal(t, srv, deps, localCallRoster(5, protocolLine(rev)), authorCallsAlpha(`{"q":"a"}`))
			turn := submitPreset(t, h, "mcpsolo")
			if row := waitTerminal(t, h, turn); row.TerminalState != engine.StateSoloComplete {
				t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
			}
			if n := srv.Count("tools/call"); n != 1 {
				t.Fatalf("fixture received %d tools/call, want 1", n)
			}
			rows := journaledMCPCalls(t, h, turn)
			if len(rows) != 1 || rows[0].State != journal.MCPStateResult {
				t.Fatalf("journaled %+v", rows)
			}
			if got := resultOf(t, h, rows[0]); !strings.Contains(got, "found it") {
				t.Fatalf("result %q", got)
			}
			// The listing instance, then the turn's: started before the
			// result, ended after it.
			deadline := time.Now().Add(5 * time.Second)
			var kinds []string
			for time.Now().Before(deadline) {
				if kinds = mcpEventKinds(t, h); indexOf(kinds, "mcp_instance_ended", indexOf(kinds, "mcp_result", 0)+1) >= 0 {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			// The turn's instance starts before the call is journaled, which
			// is before the result and the instance's end.
			call := indexOf(kinds, "mcp_call", 0)
			started := -1
			for i := 0; i < call; i++ {
				if kinds[i] == "mcp_instance_started" {
					started = i
				}
			}
			result := indexOf(kinds, "mcp_result", call)
			ended := indexOf(kinds, "mcp_instance_ended", result)
			if started < 0 || call < started || result < call || ended < result {
				t.Fatalf("journal = %v", kinds)
			}
			calls := authorCalls(t, h, turn)
			if len(calls) != 1 || calls[0].Result == nil || calls[0].Result.ErrorCode != "" {
				t.Fatalf("author's calls %+v", calls)
			}
			if len(b.Starts()) != listings+1 {
				t.Fatalf("backend started %d processes, want the listings' and the turn's", len(b.Starts()))
			}
		})
	}
}

func TestDaemonLocalInstancesByOwner(t *testing.T) {
	for _, tc := range []struct {
		instance  string
		listings  int // listing instances; a run server's listings use the run instance
		processes int // beyond the listing instances
	}{{config.MCPInstanceTurn, listings, 2}, {config.MCPInstanceRun, 0, 1}} {
		t.Run(tc.instance, func(t *testing.T) {
			srv := localReadServer(mcptest.Current)
			deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
			roster := localCallRoster(5, `instance = "`+tc.instance+`"`)
			h := startLocal(t, srv, deps, roster, map[string][]fake.Step{
				"author":   {callStep(toolCall("a1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), enginetest.Reply(callAuthorText), allowStep()},
				"reviewer": {callStep(toolCall("r1", "mcp_0_alpha", `{"q":"c"}`)), approveVerdict()},
			})
			turn := submitPreset(t, h, "mcpreview")
			if row := waitTerminal(t, h, turn); row.TerminalState != engine.StateApproved {
				t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
			}
			if n := srv.Count("tools/call"); n != 2 {
				t.Fatalf("fixture received %d tools/call, want 2", n)
			}
			if n := len(b.Starts()) - tc.listings; n != tc.processes {
				t.Fatalf("%d call instances, want %d", n, tc.processes)
			}
			waitTerminations := func(want int) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for terminatedCalls(b) < want && time.Now().Before(deadline) {
					time.Sleep(5 * time.Millisecond)
				}
			}
			if tc.instance == config.MCPInstanceTurn {
				// Both are ended when the turn ends, with no stop.
				waitTerminations(tc.listings + tc.processes)
				if got := terminatedCalls(b); got != listings+tc.processes {
					t.Fatalf("%d instances ended at the turn's end, want %d", got, listings+tc.processes)
				}
				return
			}
			// The run instance outlives the turn and ends at stop.
			time.Sleep(50 * time.Millisecond)
			if got := terminatedCalls(b); got != tc.listings {
				t.Fatalf("%d instances ended before stop, want only the listings'", got)
			}
			if err := h.Engine.Stop(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := terminatedCalls(b); got != tc.listings+1 {
				t.Fatalf("%d instances ended after stop, want %d", got, tc.listings+1)
			}
		})
	}
}

// terminatedCalls is how many distinct processes were signalled.
func terminatedCalls(b *bridgeBackend) int {
	seen := map[int]bool{}
	for _, tm := range b.Terminations() {
		seen[tm.Call] = true
	}
	return len(seen)
}

// failingBackend refuses to start a process once fail is set.
type failingBackend struct {
	*bridgeBackend
	fail atomic.Bool
}

func (f *failingBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	if f.fail.Load() {
		return nil, errors.New("backend refused to start")
	}
	return f.bridgeBackend.Start(ctx, spec)
}

func TestDaemonLocalCallRefusalsSendNothing(t *testing.T) {
	failing := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "x"}}}
	}
	for _, name := range []string{"self-test", "gate", "start"} {
		t.Run(name, func(t *testing.T) {
			srv := localReadServer(mcptest.Current)
			deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
			fb := &failingBackend{bridgeBackend: b}
			deps.Exec.Backend = fb
			reason := ""
			var h *enginetest.Harness
			var before enginetest.Option
			switch name {
			case "self-test":
				deps.TurnSelfTest = failing
				reason = local.OffSelfTest
			case "gate":
				reason = "containment_unverified"
				before = enginetest.WithBeforeToolEffect(func(string, string, string) { h.Engine.ExecGate().Close("test") })
			case "start":
				reason = "start server"
				before = enginetest.WithBeforeToolEffect(func(string, string, string) { fb.fail.Store(true) })
			}
			var extra []enginetest.Option
			if before != nil {
				extra = append(extra, before)
			}
			h = startLocal(t, srv, deps, localCallRoster(5, ""), authorCallsAlpha(`{"q":"a"}`), extra...)
			turn := submitPreset(t, h, "mcpsolo")
			waitTerminal(t, h, turn)
			if n := srv.Count("tools/call"); n != 0 {
				t.Fatalf("fixture received %d tools/call", n)
			}
			calls := authorCalls(t, h, turn)
			if name == "self-test" {
				// The turn's self-test runs before its listing, and its failure
				// leaves the server unoffered for the turn: the turn's listing
				// starts nothing and no call is recorded (v9 delta, section 6,
				// "Self-test"; v26 delta, section 6).
				if len(calls) != 0 || len(b.Starts()) != listings-1 {
					t.Fatalf("author's calls %+v, %d starts; want none and only the start listing's", calls, len(b.Starts()))
				}
				return
			}
			if len(calls) != 1 || calls[0].Result == nil || calls[0].Result.ErrorCode != "mcp_not_sent" {
				t.Fatalf("author's calls %+v", calls)
			}
			got, err := h.Store.Content(calls[0].Result.ResultSHA256)
			if err != nil || !strings.Contains(string(got), reason) {
				t.Fatalf("the model was given %q, %v; want the reason %q", got, err, reason)
			}
			if len(b.Starts()) != listings {
				t.Fatalf("backend started %d processes, want only the listings'", len(b.Starts()))
			}
		})
	}
}

// A call that outlives its bound is cancelled, the turn instance is ended and
// no process outlives the engine's stop.
func TestDaemonLocalCallOutlivingItsBoundIsCancelled(t *testing.T) {
	srv := mcptest.New(mcptest.Config{
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls: map[string][]mcptest.Reply{"alpha": {{Delay: time.Hour}}},
	})
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	// The server's timeout also bounds the open of the turn's instance before
	// the call is sent; it is long enough for that under a loaded test run, so
	// only the call that never answers reaches it and the result is a timeout.
	h := startLocal(t, srv, deps, localCallRoster(5, ""), authorCallsAlpha(`{"q":"a"}`))
	turn := submitPreset(t, h, "mcpsolo")
	waitTerminal(t, h, turn)
	rows := journaledMCPCalls(t, h, turn)
	if len(rows) != 1 || rows[0].State == journal.MCPStateResult {
		t.Fatalf("journaled %+v", rows)
	}
	calls := authorCalls(t, h, turn)
	if len(calls) != 1 || calls[0].Result == nil || calls[0].Result.ErrorCode != "mcp_timeout" {
		t.Fatalf("author's calls %+v", calls)
	}
	if n := srv.Count("tools/call"); n != 1 {
		t.Fatalf("fixture received %d tools/call, want 1", n)
	}
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := terminatedCalls(b); got != len(b.Starts()) {
		t.Fatalf("%d of %d processes ended at stop", got, len(b.Starts()))
	}
}

func waitTerminated(b *bridgeBackend, want int) {
	deadline := time.Now().Add(5 * time.Second)
	for terminatedCalls(b) < want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}

// Two calls of one turn share its instance, and the legacy initialize is
// sent once, on the first call.
func TestDaemonLocalLegacyInitializesOncePerInstance(t *testing.T) {
	srv := mcptest.New(mcptest.Config{
		Revisions: []string{mcptest.Legacy},
		Tools:     []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls:     map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("one"), mcptest.TextResult("two")}},
	})
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	h := startLocal(t, srv, deps, localCallRoster(5, protocolLine(mcptest.Legacy)), map[string][]fake.Step{
		"author": {
			callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(),
			callStep(toolCall("c2", "mcp_0_alpha", `{"q":"b"}`)), allowStep(), enginetest.Reply(callAuthorText),
		},
	})
	turn := submitPreset(t, h, "mcpsolo")
	waitTerminal(t, h, turn)
	if n := srv.Count("tools/call"); n != 2 {
		t.Fatalf("fixture received %d tools/call, want 2", n)
	}
	if n := len(b.Starts()) - listings; n != 1 {
		t.Fatalf("%d call instances, want 1", n)
	}
	// The listing instance initializes once too; the call instance once more.
	if n := srv.Count("initialize"); n != listings+1 {
		t.Fatalf("fixture received %d initialize, want %d", n, listings+1)
	}
}

// A cancelled call ends the turn's instance at once, and the next call of the
// turn starts another.
func TestDaemonLocalCancelledCallEndsTheTurnInstance(t *testing.T) {
	srv := mcptest.New(mcptest.Config{
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls: map[string][]mcptest.Reply{"alpha": {{Delay: time.Hour}, mcptest.TextResult("two")}},
	})
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	// As above: the bound must outlast the open of each instance under load.
	h := startLocal(t, srv, deps, localCallRoster(5, ""), map[string][]fake.Step{
		"author": {
			callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(),
			callStep(toolCall("c2", "mcp_0_alpha", `{"q":"b"}`)), allowStep(), enginetest.Reply(callAuthorText),
		},
	})
	turn := submitPreset(t, h, "mcpsolo")
	waitTerminal(t, h, turn)
	if n := srv.Count("tools/call"); n != 2 {
		t.Fatalf("fixture received %d tools/call, want 2", n)
	}
	if n := len(b.Starts()) - listings; n != 2 {
		t.Fatalf("%d call instances, want 2", n)
	}
	waitTerminated(b, listings+2)
	if got := terminatedCalls(b); got != listings+2 {
		t.Fatalf("%d instances ended, want %d", got, listings+2)
	}
}

// A call that arrives after its turn has ended runs no self-test and starts
// nothing.
func TestDaemonLocalCallAfterTurnEndedStartsNothing(t *testing.T) {
	srv := localReadServer(mcptest.Current)
	var tests atomic.Int32
	counting := func(ctx context.Context, bk sandbox.Backend, c sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		tests.Add(1)
		return passingSelfTest(ctx, bk, c)
	}
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), counting)
	var mu sync.Mutex
	var last engine.MCPCallRequest
	var inner func(context.Context, engine.MCPCallRequest) mcp.CallReply
	h := startLocalWrapped(t, srv, deps, localCallRoster(5, ""), authorCallsAlpha(`{"q":"a"}`), func(o *engine.MCPOptions) {
		inner = o.Call
		open := o.Open
		o.Open = func(ctx context.Context, req engine.MCPCallRequest) (engine.MCPServing, error) {
			mu.Lock()
			last = req
			mu.Unlock()
			return open(ctx, req)
		}
	})
	turn := submitPreset(t, h, "mcpsolo")
	waitTerminal(t, h, turn)
	waitTerminated(b, listings+1)
	starts, ran := len(b.Starts()), tests.Load()
	mu.Lock()
	req := last
	mu.Unlock()
	reply := inner(context.Background(), req)
	if reply.Kind != mcp.CallNotSent || !errors.Is(reply.Err, local.ErrTurnEnded) {
		t.Fatalf("reply %+v, want not sent: turn ended", reply)
	}
	if len(b.Starts()) != starts || tests.Load() != ran || srv.Count("tools/call") != 1 {
		t.Fatalf("a call after the turn ended started a process, ran a self-test or sent")
	}
}

// A call to a server with workspace = "scratch" runs in an instance given a
// workspace copy built through the engine's source, and the copy is removed
// when the turn ends.
func TestDaemonLocalScratchServerGetsWorkspaceCopy(t *testing.T) {
	srv := localReadServer(mcptest.Current)
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	h := startLocal(t, srv, deps, localCallRoster(5, `workspace = "scratch"`), authorCallsAlpha(`{"q":"a"}`))
	turn := submitPreset(t, h, "mcpsolo")
	if row := waitTerminal(t, h, turn); row.TerminalState != engine.StateSoloComplete {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if n := srv.Count("tools/call"); n != 1 {
		t.Fatalf("fixture received %d tools/call, want 1", n)
	}
	var dirs []string
	for _, s := range b.Starts() {
		for _, p := range s.System.ReadOnlyPaths {
			if strings.Contains(p, "mcp-workspace-") {
				dirs = append(dirs, p)
			}
		}
	}
	if len(dirs) == 0 {
		t.Fatalf("no instance was given a workspace copy: %+v", b.Starts())
	}
	waitTerminated(b, listings+1)
	for _, d := range dirs {
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(d); os.IsNotExist(err) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("workspace copy %s was not removed", d)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// A scratch server whose overlay changes between two calls of one turn, the
// author staging a file in between, is served by two instances: the first is
// ended and its copy removed before the second starts on the new overlay, and
// each call's record names the view of the instance that served it.
func TestDaemonLocalScratchOverlayChangeIsRecordedOnTheCall(t *testing.T) {
	srv := mcptest.New(mcptest.Config{
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls: map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("one"), mcptest.TextResult("two")}},
	})
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	roster := localCallRoster(5, `workspace = "scratch"`) + `
[presets.mcpwrite]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "write", "mcp:docs"]
`
	h := startLocal(t, srv, deps, roster, map[string][]fake.Step{
		"author": {
			callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(),
			callStep(toolCall("w1", tools.NameWriteFile, `{"path":"b.txt","content":"staged\n"}`)),
			callStep(toolCall("c2", "mcp_0_alpha", `{"q":"b"}`)), allowStep(),
			enginetest.Reply(callAuthorText),
		},
		"reviewer": {approveVerdict()},
	})
	turn := submitPreset(t, h, "mcpwrite")
	if row := waitTerminal(t, h, turn); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if n := srv.Count("tools/call"); n != 2 {
		t.Fatalf("fixture received %d tools/call, want 2", n)
	}
	if n := len(b.Starts()) - listings; n != 2 {
		t.Fatalf("%d call instances, want 2", n)
	}
	rows := journaledMCPCalls(t, h, turn)
	if len(rows) != 2 || rows[0].View == nil || rows[1].View == nil {
		t.Fatalf("journaled %+v", rows)
	}
	first, second := *rows[0].View, *rows[1].View
	if first.OverlaySHA256 == "" || second.OverlaySHA256 == "" || first.OverlaySHA256 == second.OverlaySHA256 {
		t.Fatalf("recorded views %+v and %+v, want the overlay to have moved", first, second)
	}
	if second.SnapshotVersion < first.SnapshotVersion || first.ModesSHA256 == "" || second.ModesSHA256 == "" {
		t.Fatalf("recorded views %+v and %+v", first, second)
	}
	waitTerminated(b, listings+2)
	// After the listings: the first instance starts, serves its call and
	// ends before the second starts and serves the next.
	var kinds []string
	deadline := time.Now().Add(5 * time.Second)
	for {
		kinds = mcpEventKinds(t, h)
		ended := 0
		for _, k := range kinds {
			if k == "mcp_instance_ended" {
				ended++
			}
		}
		if ended >= listings+2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	at := 0
	for i := 0; i < listings; i++ {
		at = indexOf(kinds, "mcp_instance_ended", at) + 1
	}
	var order []string
	for _, k := range kinds[at:] {
		switch k {
		case "mcp_instance_started", "mcp_call", "mcp_instance_ended":
			order = append(order, k)
		}
	}
	want := []string{"mcp_instance_started", "mcp_call", "mcp_instance_ended", "mcp_instance_started", "mcp_call", "mcp_instance_ended"}
	if strings.Join(order, " ") != strings.Join(want, " ") {
		t.Fatalf("journal after the listings = %v, want %v", order, want)
	}
	// Each instance had a copy of its own, and both are removed.
	var copies []string
	for _, s := range b.Starts() {
		for _, p := range s.System.ReadOnlyPaths {
			if strings.Contains(p, "mcp-workspace-") {
				copies = append(copies, p)
			}
		}
	}
	if len(copies) != 2 || copies[0] == copies[1] {
		t.Fatalf("workspace copies %v, want two distinct", copies)
	}
	for _, d := range copies {
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, err := os.Stat(d)
			if os.IsNotExist(err) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("workspace copy %s was not removed: %v", d, err)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	calls := authorCalls(t, h, turn)
	if len(calls) != 3 {
		t.Fatalf("author's calls %+v", calls)
	}
}

// Stopping the engine during a turn whose instance ignores SIGTERM returns
// only once that instance has been killed: the turn's end, which the stop
// itself starts, is waited for.
func TestDaemonLocalStopDuringATurnKillsItsInstance(t *testing.T) {
	srv := localReadServer(mcptest.Current)
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	hold := sandbox.FakeScript{Runtime: time.Hour}
	b.Fake = sandbox.NewFake(sandbox.Required(false), hold, hold, sandbox.FakeScript{Runtime: time.Hour, IgnoreTerm: true})
	h := startLocal(t, srv, deps, localCallRoster(5, ""), map[string][]fake.Step{
		"author": {callStep(toolCall("c1", "mcp_0_alpha", `{"q":"a"}`)), allowStep(), {Kind: fake.StepKindHang}},
	}, enginetest.ClockStart(time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)))
	submitPreset(t, h, "mcpsolo")
	deadline := time.Now().Add(10 * time.Second)
	for srv.Count("tools/call") == 0 || len(b.Starts()) != listings+1 {
		if time.Now().After(deadline) {
			t.Fatal("the author's call never reached the server")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	killed := false
	for _, tm := range b.Terminations() {
		if tm.Call == listings && tm.Signal == syscall.SIGKILL {
			killed = true
		}
	}
	if !killed {
		t.Fatalf("Engine.Stop returned before the turn instance was killed; terminations %+v", b.Terminations())
	}
}

// CS-11 line 13a, the part of this task, end to end through the daemon's
// seam: under sandbox = "required" with the opt-out permitted, a solo preset
// that grants only a local server whose instance is "run" is accepted for a
// turn recorded none, and the run instance its listing and its call reach is
// one process, started confined; nothing starts unconfined.
func TestDaemonSoloRunServerForATurnRecordedNoneIsConfined(t *testing.T) {
	srv := localReadServer(mcptest.Current)
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	hold := sandbox.FakeScript{Runtime: time.Hour}
	unconf := &bridgeBackend{Fake: sandbox.NewFakeUnconfined(hold, hold), srv: srv, t: t}
	deps.Exec.Unconfined = unconf
	roster := localCallRoster(5, `instance = "run"`) + "\n[tools.exec]\nsandbox = \"required\"\nconversation_opt_out = true\n"
	h := startLocal(t, srv, deps, roster, authorCallsAlpha(`{"q":"a"}`))
	conv, err := h.Engine.CreateConversation(engine.ConversationCreation{CreationID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.ChangeConversationSandbox(conv.ConversationID, true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	preset := "mcpsolo"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: &preset,
		Workspace: t.TempDir(), ConversationID: &conv.ConversationID})
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if reply.Sandbox != "none" {
		t.Fatalf("the turn was admitted %q, want none", reply.Sandbox)
	}
	waitTerminal(t, h, reply.TurnID)
	calls := authorCalls(t, h, reply.TurnID)
	if len(calls) != 1 || calls[0].Result == nil || calls[0].Result.ErrorCode != "" {
		t.Fatalf("author's calls %+v", calls)
	}
	if n := srv.Count("tools/call"); n != 1 {
		t.Fatalf("fixture received %d tools/call", n)
	}
	starts := sandbox.StartsConfined(b.Fake, unconf.Fake)
	if len(starts) != 1 || !starts[0].Confined {
		t.Fatalf("starts = %+v, want the run instance once, confined", starts)
	}
}
