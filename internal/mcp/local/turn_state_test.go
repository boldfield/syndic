package local

// Tests of v26 delta, section 6, "Which process serves", "After a failed
// self-test" and "Server identity", and of section 10, lines 18, 18a and 19,
// at the level of the run's lister and caller: a confined and an unconfined
// fake backend, each bridged to a fixture server, record for each instance
// whether it was started confined.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/mcp/wire"
	"github.com/boldfield/syndic/internal/sandbox"
)

// stateFixture is a run built by NewRun over a confined and an unconfined
// fake, with its self-tests and the proxies its confined instances would get
// counted.
type stateFixture struct {
	t       *testing.T
	l       *Lister
	c       *Caller
	conf    *sandbox.Fake
	unconf  *sandbox.Fake
	srv     *mcptest.Server
	store   *journal.Store
	gate    *sandbox.Gate
	servers map[string]config.MCPServer

	startTests, turnTests, proxies atomic.Int32

	mu      sync.Mutex
	notices []string
}

// stateConfig says what the fixture's run is: the roster's sandbox setting,
// its local servers, the fixture server they all reach, and whether the
// start self-test and the turn self-test fail.
type stateConfig struct {
	setting string
	servers map[string]config.MCPServer
	srv     *mcptest.Server
	// peer, when set and srv is nil, serves each process's own ends in
	// place of the fixture server (bridgeBackend.peer).
	peer                 func(call int, in io.Reader, out io.WriteCloser)
	startFails, turnFail bool
	// stateDir, when set, is the engine's state directory, so that two
	// fixtures share their persistent directories.
	stateDir string
}

func alphaFixture(rev string) *mcptest.Server {
	return mcptest.New(mcptest.Config{
		Revisions: []string{rev},
		Tools:     []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls:     map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("ok")}},
	})
}

// turnServer is a local server with a turn instance and a network list.
func turnServer() config.MCPServer {
	return config.MCPServer{Transport: "stdio", Command: "srv", NetworkAllow: []string{"example.com"}}
}

// runServer is a local server with a run instance.
func runServer() config.MCPServer {
	return config.MCPServer{Transport: "stdio", Command: "srv", Instance: config.MCPInstanceRun}
}

func newStateFixture(t *testing.T, sc stateConfig) *stateFixture {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if sc.stateDir == "" {
		sc.stateDir = t.TempDir()
	}
	f := &stateFixture{t: t, srv: sc.srv, store: journal.NewStore(db), gate: &sandbox.Gate{}, servers: sc.servers}
	hold := sandbox.FakeScript{Runtime: time.Hour}
	var scripts []sandbox.FakeScript
	for range 8 {
		scripts = append(scripts, hold)
	}
	f.conf = sandbox.NewFake(sandbox.Required(true), scripts...)
	f.unconf = sandbox.NewFakeUnconfined(scripts...)
	failed := sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "x"}}}
	roster := &config.Roster{
		MCP:   &config.MCPConfig{Servers: sc.servers},
		Tools: &config.ToolsConfig{Exec: &config.ExecConfig{Sandbox: sc.setting}},
	}
	l, err := NewRun(t.Context(), RunOptions{
		Roster:     roster,
		Backend:    &bridgeBackend{Fake: f.conf, srv: sc.srv, peer: sc.peer, t: t},
		Unconfined: &bridgeBackend{Fake: f.unconf, srv: sc.srv, peer: sc.peer, t: t},
		RunSelfTest: func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
			f.startTests.Add(1)
			if sc.startFails {
				return failed
			}
			return sandbox.SelfTestResult{}
		},
		RunTurnSelfTest: func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
			f.turnTests.Add(1)
			if sc.turnFail {
				return failed
			}
			return sandbox.SelfTestResult{}
		},
		Gate:     f.gate,
		Journal:  f.store,
		StateDir: sc.stateDir,
		TempRoot: t.TempDir(),
		Notice: func(line string) {
			f.mu.Lock()
			f.notices = append(f.notices, line)
			f.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A proxy that opens no listener: it counts the proxies confined
	// instances of a server with a network list are given.
	l.run.Launcher.Proxy = func(mcp.InstanceRequest, []string) (ProxyListener, error) {
		f.proxies.Add(1)
		return ProxyListener{Listener: sandbox.Listener{Network: "tcp", Address: "127.0.0.1:9"}, URL: "http://u:p@127.0.0.1:9", End: func() {}}, nil
	}
	f.l, f.c = l, NewCaller(l)
	t.Cleanup(func() { _ = f.c.Stop() })
	return f
}

// list lists server for the engine, as the turn req names.
func (f *stateFixture) list(server string, req ListRequest) (client.Listed, error) {
	return f.l.ListFor(f.t.Context(), server, f.servers[server], mcp.ListOptions{}, req)
}

// call sends one call to server from alice in turn, recorded none when none.
func (f *stateFixture) call(server, turn string, none bool, revision string) mcp.CallReply {
	return f.c.Call(f.t.Context(), CallRequest{
		Server: server, Config: f.servers[server], Tool: "alpha", Args: json.RawMessage(`{"q":"a"}`),
		Revision: revision, TurnID: turn, Participant: "alice", Owner: "turn:" + turn + "/alice",
		Unconfined: none, WorkspaceRoot: "/ws",
	})
}

// starts are the starts of both fakes, in order, with whether each was
// confined.
func (f *stateFixture) starts() []sandbox.FakeStart { return sandbox.StartsConfined(f.conf, f.unconf) }

// noticed reports whether the line for server running unconfined was shown.
func (f *stateFixture) noticed(server string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.notices {
		if l == mcp.UnconfinedLine(server, sandbox.NoneNotice) {
			return true
		}
	}
	return false
}

// distinctTerminated is how many distinct processes of the fake were
// signalled.
func distinctTerminated(f *sandbox.Fake) int {
	seen := map[int]bool{}
	for _, tm := range f.Terminations() {
		seen[tm.Call] = true
	}
	return len(seen)
}

func hasProxy(s sandbox.FakeStart) bool {
	return s.Spec.Proxy != nil || strings.Contains(strings.Join(s.Spec.Env, "\n"), "HTTPS_PROXY=")
}

// Line 18, first part, and deliverables 1 and 2: under a roster whose sandbox
// is "required", the listing instance and the turn instance of an
// instance = "turn" server for a turn recorded none are started unconfined,
// by the run's unconfined backend, with no server self-test, no proxy
// listener and no credential, and v9's displayed line names the server; the
// same server's instances for a sandboxed turn of the same run are started
// confined, after the turn's self-test, each with its proxy.
func TestTurnNoneOwnInstancesRunUnconfinedUnderRequired(t *testing.T) {
	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"docs": turnServer()}, srv: alphaFixture(mcptest.Current)})
	if n := f.startTests.Load(); n != 1 {
		t.Fatalf("start self-test ran %d times", n)
	}

	// The none turn's listing.
	listed, err := f.list("docs", ListRequest{TurnID: "t1", Unconfined: true})
	if err != nil || len(listed.Listing.Tools) != 1 {
		t.Fatalf("listing for the none turn: %+v, %v", listed, err)
	}
	starts := f.starts()
	if len(starts) != 1 || starts[0].Confined || hasProxy(starts[0]) || !starts[0].Spec.ServerPipes {
		t.Fatalf("the none turn's listing instance started as %+v, want unconfined with no proxy", starts)
	}
	if f.turnTests.Load() != 0 || f.proxies.Load() != 0 {
		t.Fatalf("self-tests %d, proxies %d for an unconfined listing, want none", f.turnTests.Load(), f.proxies.Load())
	}
	if !f.noticed("docs") {
		t.Fatalf("v9's line naming the server was not shown; notices %q", f.notices)
	}

	// The none turn's own instance.
	if r := f.call("docs", "t1", true, listed.Revision); !r.Sent || r.Kind != mcp.CallResult {
		t.Fatalf("the none turn's call = %+v", r)
	}
	starts = f.starts()
	if len(starts) != 2 || starts[1].Confined || hasProxy(starts[1]) {
		t.Fatalf("the none turn's instance started as %+v, want unconfined with no proxy", starts[1])
	}
	if f.turnTests.Load() != 0 || f.proxies.Load() != 0 {
		t.Fatalf("self-tests %d, proxies %d for an unconfined turn instance, want none", f.turnTests.Load(), f.proxies.Load())
	}

	// A sandboxed turn of the same run: confined, tested once, a proxy each.
	if _, err := f.list("docs", ListRequest{TurnID: "t2"}); err != nil {
		t.Fatal(err)
	}
	if r := f.call("docs", "t2", false, listed.Revision); !r.Sent || r.Kind != mcp.CallResult {
		t.Fatalf("the sandboxed turn's call = %+v", r)
	}
	starts = f.starts()
	if len(starts) != 4 || !starts[2].Confined || !starts[3].Confined || !hasProxy(starts[2]) || !hasProxy(starts[3]) {
		t.Fatalf("the sandboxed turn's instances started as %+v, want confined with proxies", starts[2:])
	}
	if f.turnTests.Load() != 1 || f.proxies.Load() != 2 {
		t.Fatalf("self-tests %d, proxies %d for the sandboxed turn, want 1 and 2", f.turnTests.Load(), f.proxies.Load())
	}
	if n := f.srv.Count("tools/call"); n != 2 {
		t.Fatalf("fixture received %d tools/call, want 2", n)
	}
}

// Line 18, second part, and deliverable 3: the run instance of an
// instance = "run" server is one confined process, started once, for the
// listings and the calls of a turn recorded none and of a sandboxed turn and
// for the listing that belongs to no turn, with fresh and with persistent
// state, under each revision: it is discovered once, initialized once under
// the legacy revision, and ends at stop. Each turn that reaches it runs the
// turn's self-test, the process being confined.
func TestRunInstanceIsOneConfinedProcessForBothStates(t *testing.T) {
	for _, state := range []string{config.MCPStateFresh, config.MCPStatePersistent} {
		for _, rev := range []string{mcptest.Current, mcptest.Legacy} {
			t.Run(state+"/"+rev, func(t *testing.T) {
				cfg := runServer()
				cfg.State = state
				f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": cfg}, srv: alphaFixture(rev)})
				none, err := f.list("shared", ListRequest{TurnID: "t1", Unconfined: true})
				if err != nil {
					t.Fatalf("listing for the none turn: %v", err)
				}
				required, err := f.list("shared", ListRequest{TurnID: "t2"})
				if err != nil {
					t.Fatalf("listing for the sandboxed turn: %v", err)
				}
				if _, err := f.list("shared", ListRequest{}); err != nil {
					t.Fatalf("listing for no turn: %v", err)
				}
				if none.Revision != rev || required.Revision != rev {
					t.Fatalf("revisions %q and %q, want %q", none.Revision, required.Revision, rev)
				}
				if r := f.call("shared", "t1", true, none.Revision); !r.Sent || r.Kind != mcp.CallResult {
					t.Fatalf("the none turn's call = %+v", r)
				}
				if r := f.call("shared", "t2", false, required.Revision); !r.Sent || r.Kind != mcp.CallResult {
					t.Fatalf("the sandboxed turn's call = %+v", r)
				}
				starts := f.starts()
				if len(starts) != 1 || !starts[0].Confined {
					t.Fatalf("run instance starts = %+v, want one confined", starts)
				}
				if n := f.srv.Count("tools/call"); n != 2 {
					t.Fatalf("fixture received %d tools/call, want 2", n)
				}
				if n := f.srv.Count("server/discover"); n != 1 {
					t.Fatalf("fixture received %d server/discover, want 1: the revision is kept for the process", n)
				}
				if want := map[bool]int{true: 1, false: 0}[rev == mcptest.Legacy]; f.srv.Count("initialize") != want {
					t.Fatalf("fixture received %d initialize, want %d", f.srv.Count("initialize"), want)
				}
				if n := f.turnTests.Load(); n != 2 {
					t.Fatalf("turn self-tests ran %d times, want once for each turn that reached the confined run instance", n)
				}
				if distinctTerminated(f.conf) != 0 {
					t.Fatal("the run instance ended before stop")
				}
				if err := f.c.Stop(); err != nil {
					t.Fatal(err)
				}
				if distinctTerminated(f.conf) != 1 {
					t.Fatal("the run instance did not end at stop")
				}
				if u := unresolved(t, f.store); len(u) != 0 {
					t.Fatalf("unresolved = %+v", u)
				}
			})
		}
	}
}

// A listing the run instance answered whole, which the client then refuses
// (too many tools, a JSON-RPC error), keeps the process and its stream: the
// next listing or call reaches the same process. One that times out leaves
// the stream's state unknown: the process ends and the next use starts
// another.
func TestSharedRunInstanceKeptOnRefusedListing(t *testing.T) {
	t.Run("tool limit", func(t *testing.T) {
		srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("a", "d"), mcptest.NewTool("b", "d")}})
		f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}, srv: srv})
		if _, err := f.list("shared", ListRequest{}); err != nil {
			t.Fatal(err)
		}
		_, err := f.l.ListFor(t.Context(), "shared", f.servers["shared"], mcp.ListOptions{MaxTools: 1}, ListRequest{TurnID: "t1", Unconfined: true})
		if !errors.Is(err, mcp.ErrNotOffered) || !errors.Is(err, mcp.ErrListing) {
			t.Fatalf("err = %v, want the listing refused", err)
		}
		if got, err := f.list("shared", ListRequest{TurnID: "t2"}); err != nil || len(got.Listing.Tools) != 2 {
			t.Fatalf("listing after the refused one: %+v, %v", got, err)
		}
		if starts := f.starts(); len(starts) != 1 {
			t.Fatalf("%d processes started, want the one run instance kept", len(starts))
		}
		if n := srv.Count("server/discover"); n != 1 {
			t.Fatalf("server/discover sent %d times, want once: a listing limit contradicts no revision", n)
		}
	})
	t.Run("server error", func(t *testing.T) {
		rpcErr := mcptest.ErrorReply(-32000, "no listing today")
		srv := mcptest.New(mcptest.Config{
			Tools: []json.RawMessage{mcptest.NewTool("alpha", "d")},
			List:  &rpcErr,
			Calls: map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("ok")}},
		})
		f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}, srv: srv})
		_, err := f.list("shared", ListRequest{TurnID: "t1", Unconfined: true})
		if !errors.Is(err, mcp.ErrNotOffered) || !strings.Contains(err.Error(), "no listing today") {
			t.Fatalf("err = %v, want the server's error", err)
		}
		if r := f.call("shared", "t1", true, mcp.CurrentRevision); !r.Sent || r.Kind != mcp.CallResult {
			t.Fatalf("call after the refused listing = %+v", r)
		}
		if _, err := f.list("shared", ListRequest{TurnID: "t2"}); !errors.Is(err, mcp.ErrNotOffered) {
			t.Fatalf("second listing err = %v, want the server's error again", err)
		}
		if starts := f.starts(); len(starts) != 1 {
			t.Fatalf("%d processes started, want the one run instance kept", len(starts))
		}
		if n := srv.Count("server/discover"); n != 1 {
			t.Fatalf("server/discover sent %d times, want once: an application error contradicts no revision", n)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		silent := mcptest.Reply{Silent: true}
		srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("alpha", "d")}, List: &silent})
		f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}, srv: srv})
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		_, err := f.l.ListFor(ctx, "shared", f.servers["shared"], mcp.ListOptions{}, ListRequest{TurnID: "t1"})
		if !errors.Is(err, mcp.ErrNotOffered) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want the timeout", err)
		}
		if distinctTerminated(f.conf) != 1 {
			t.Fatal("a run instance that did not answer was not ended")
		}
		srv2 := alphaFixture(mcptest.Current)
		f.l.run.Backend.(*bridgeBackend).srv = srv2
		if _, err := f.list("shared", ListRequest{TurnID: "t2"}); err != nil {
			t.Fatalf("listing after the timeout: %v", err)
		}
		if starts := f.starts(); len(starts) != 2 || !starts[1].Confined {
			t.Fatalf("starts = %+v, want a second confined run instance", starts)
		}
	})
}

// v9 delta, section 3, "Choosing the revision", as v26 sections 1 and 6 keep
// it: the decision is kept for the life of the process, but a listing that
// fails in a way that contradicts it leaves the server unoffered for that
// turn and detected again before the next. The shared run instance is kept
// across the contradiction: one process, one server/discover per decision,
// and the one legacy session opened only once the server is found legacy.
func TestSharedRunInstanceRedetectsAContradictedRevision(t *testing.T) {
	t.Run("unsupported version under current", func(t *testing.T) {
		srv := alphaFixture(mcptest.Current)
		f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}, srv: srv})
		if got, err := f.list("shared", ListRequest{TurnID: "t1"}); err != nil || got.Revision != mcp.CurrentRevision {
			t.Fatalf("first listing = %+v, %v, want the current revision", got, err)
		}
		// The server now speaks the legacy revision only: tools/list under
		// the current revision is answered with the unsupported-version
		// error, a complete reply that contradicts the decision.
		srv.SetRevisions(mcptest.Legacy)
		_, err := f.list("shared", ListRequest{TurnID: "t2", Unconfined: true})
		var rpc *wire.Error
		if !errors.Is(err, mcp.ErrNotOffered) || !errors.As(err, &rpc) || rpc.Code != mcp.CodeUnsupportedVersion {
			t.Fatalf("second listing err = %v, want not offered with the unsupported-version error", err)
		}
		if n := srv.Count("server/discover"); n != 1 {
			t.Fatalf("server/discover sent %d times after the contradiction, want once: detection is before the next listing", n)
		}
		got, err := f.list("shared", ListRequest{TurnID: "t3"})
		if err != nil || got.Revision != mcp.LegacyRevision || len(got.Listing.Tools) != 1 {
			t.Fatalf("third listing = %+v, %v, want the legacy revision detected", got, err)
		}
		if n := srv.Count("server/discover"); n != 2 {
			t.Fatalf("server/discover sent %d times, want twice: once per decision", n)
		}
		if n := srv.Count("initialize"); n != 1 {
			t.Fatalf("initialize sent %d times, want the one legacy session", n)
		}
		if r := f.call("shared", "t3", false, mcp.LegacyRevision); !r.Sent || r.Kind != mcp.CallResult {
			t.Fatalf("call under the detected revision = %+v", r)
		}
		if n := srv.Count("initialize"); n != 1 {
			t.Fatalf("initialize sent %d times after the call, want the one legacy session still", n)
		}
		if starts := f.starts(); len(starts) != 1 || !starts[0].Confined {
			t.Fatalf("starts = %+v, want the one confined run instance kept across the contradiction", starts)
		}
		if distinctTerminated(f.conf) != 0 {
			t.Fatal("the run instance was ended on a contradiction the stream survived")
		}
	})
	t.Run("initialize refused under legacy", func(t *testing.T) {
		refused := mcptest.ErrorReply(mcptest.CodeMethodNotFound, "no initialize")
		srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}, Tools: []json.RawMessage{mcptest.NewTool("alpha", "d")}, Initialize: &refused})
		f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}, srv: srv})
		for _, turn := range []string{"t1", "t2"} {
			_, err := f.list("shared", ListRequest{TurnID: turn})
			if !errors.Is(err, mcp.ErrNotOffered) || !errors.Is(err, client.ErrLegacyInitialize) {
				t.Fatalf("listing for %s err = %v, want not offered with initialize refused", turn, err)
			}
		}
		if n := srv.Count("server/discover"); n != 2 {
			t.Fatalf("server/discover sent %d times, want twice: a refused initialize contradicts the legacy decision", n)
		}
		if starts := f.starts(); len(starts) != 1 {
			t.Fatalf("%d processes started, want the one run instance kept", len(starts))
		}
	})
}

// Deliverable 3, and v9 delta sections 3 and 6 as v26 section 6 keeps them:
// a listing on the shared run instance is bounded by its context during
// discovery as it is during tools/list, as mcp.Offer bounds a listing
// instance's. The process here never reads its standard input, so the
// client's server/discover is held in the write, which no bound of the
// protocol clients' own covers. A listing cancelled, or past its deadline,
// while the process holds it returns with the context's error; the process,
// whose stream's state is unknown, is ended and its directories removed
// before the slot is released; and the next listing starts another, confined.
func TestSharedRunInstanceListingBoundedDuringDiscovery(t *testing.T) {
	held := func(t *testing.T) (*stateFixture, *bridgeBackend) {
		t.Helper()
		f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}})
		return f, f.l.run.Backend.(*bridgeBackend)
	}
	// released checks what the bound left: the one process ended, nothing
	// of it on disk, and the slot free for a listing that starts another.
	released := func(t *testing.T, f *stateFixture, bb *bridgeBackend) {
		t.Helper()
		if distinctTerminated(f.conf) != 1 {
			t.Fatal("a run instance whose listing was abandoned was not ended")
		}
		if dirs := instanceDirs(t, f.l.run.TempRoot); len(dirs) != 0 {
			t.Fatalf("temporary directories after the abandoned listing = %v, want none", dirs)
		}
		bb.srv = alphaFixture(mcptest.Current)
		if got, err := f.list("shared", ListRequest{TurnID: "t2"}); err != nil || len(got.Listing.Tools) != 1 {
			t.Fatalf("listing after the abandoned one: %+v, %v", got, err)
		}
		if starts := f.starts(); len(starts) != 2 || !starts[0].Confined || !starts[1].Confined {
			t.Fatalf("starts = %+v, want a second confined run instance", starts)
		}
	}
	t.Run("cancelled", func(t *testing.T) {
		f, bb := held(t)
		started := make(chan struct{}, 1)
		bb.started = func(int) {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		errs := make(chan error, 1)
		go func() {
			_, err := f.l.ListFor(ctx, "shared", f.servers["shared"], mcp.ListOptions{}, ListRequest{TurnID: "t1"})
			errs <- err
		}()
		// The process has started and the listing's discovery is on its
		// pipes, held, when the listing is cancelled.
		<-started
		cancel()
		if err := <-errs; !errors.Is(err, mcp.ErrNotOffered) || !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want the cancellation", err)
		}
		released(t, f, bb)
	})
	t.Run("deadline", func(t *testing.T) {
		f, bb := held(t)
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		_, err := f.l.ListFor(ctx, "shared", f.servers["shared"], mcp.ListOptions{}, ListRequest{TurnID: "t1"})
		if !errors.Is(err, mcp.ErrNotOffered) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want the deadline", err)
		}
		released(t, f, bb)
	})
}

// Caller.Stop interrupts a turn's server self-test in progress before it
// waits for the turn's slots: the self-test holds the slot of the call that
// asked for it, so a Stop that waited for the slot first would wait out the
// self-test's bound, SelfTestTimeout. The self-test here returns only when
// its context ends. Stop returns; the context the self-test saw end was
// cancelled by Stop, not by its bound; the call is refused as the engine's
// stop; and no process was started.
func TestCallerStopInterruptsTheTurnSelfTestBeforeWaitingForSlots(t *testing.T) {
	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"docs": turnServer()}, srv: alphaFixture(mcptest.Current)})
	began := make(chan struct{})
	saw := make(chan error, 1)
	f.l.run.TurnSelfTest = func(ctx context.Context) string {
		close(began)
		<-ctx.Done()
		saw <- ctx.Err()
		return ""
	}
	replies := make(chan mcp.CallReply, 1)
	go func() { replies <- f.call("docs", "t1", false, mcp.CurrentRevision) }()
	<-began
	if err := f.c.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := <-saw; !errors.Is(err, context.Canceled) {
		t.Fatalf("the self-test's context ended with %v, want it cancelled by Stop", err)
	}
	if r := <-replies; r.Sent || !errors.Is(r.Err, ErrStopped) {
		t.Fatalf("reply after Stop = %+v, want the call refused as stopped", r)
	}
	if starts := f.starts(); len(starts) != 0 {
		t.Fatalf("starts = %+v, want none", starts)
	}
}

// Line 18a and deliverable 4: with the server self-test failed at start, or
// for the turn, a turn recorded none is offered an instance = "turn" server,
// which it runs unconfined, and not an instance = "run" server, whose one
// process would be confined; a sandboxed turn is offered neither. The off
// reason is decided per turn and per server kind, and nothing confined
// starts.
func TestOfferAfterFailedSelfTest(t *testing.T) {
	for _, tc := range []struct {
		name       string
		startFails bool
		turnFail   bool
	}{{"at start", true, false}, {"for the turn", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStateFixture(t, stateConfig{
				setting: config.ExecSandboxRequired, srv: alphaFixture(mcptest.Current),
				servers:    map[string]config.MCPServer{"docs": turnServer(), "shared": runServer()},
				startFails: tc.startFails, turnFail: tc.turnFail,
			})
			notOffered := func(server string, err error) {
				t.Helper()
				if !errors.Is(err, mcp.ErrNotOffered) || !strings.Contains(err.Error(), OffSelfTest) {
					t.Fatalf("%s: err = %v, want not offered for the self-test", server, err)
				}
			}
			// The none turn.
			listed, err := f.list("docs", ListRequest{TurnID: "t1", Unconfined: true})
			if err != nil {
				t.Fatalf("the none turn is not offered the turn server: %v", err)
			}
			if r := f.call("docs", "t1", true, listed.Revision); !r.Sent {
				t.Fatalf("the none turn's call to the turn server = %+v", r)
			}
			_, err = f.list("shared", ListRequest{TurnID: "t1", Unconfined: true})
			notOffered("shared, none turn", err)
			if r := f.call("shared", "t1", true, mcp.CurrentRevision); r.Sent || !errors.Is(r.Err, mcp.ErrNotOffered) {
				t.Fatalf("the none turn's call to the run server = %+v", r)
			}
			if tc.startFails {
				// The run's reason holds a confined instance and not an
				// unconfined one; the turn's reason is the listing's.
				if got := f.l.OffFor(f.servers["docs"], true); got != "" {
					t.Fatalf("OffFor(docs, none) = %q", got)
				}
				if got := f.l.OffFor(f.servers["shared"], true); !strings.HasPrefix(got, OffSelfTest) {
					t.Fatalf("OffFor(shared, none) = %q", got)
				}
				if got := f.l.OffFor(f.servers["docs"], false); !strings.HasPrefix(got, OffSelfTest) {
					t.Fatalf("OffFor(docs, required) = %q", got)
				}
			}
			// The sandboxed turn.
			_, err = f.list("docs", ListRequest{TurnID: "t2"})
			notOffered("docs, sandboxed turn", err)
			_, err = f.list("shared", ListRequest{TurnID: "t2"})
			notOffered("shared, sandboxed turn", err)
			if r := f.call("docs", "t2", false, mcp.CurrentRevision); r.Sent || !errors.Is(r.Err, mcp.ErrNotOffered) {
				t.Fatalf("the sandboxed turn's call to the turn server = %+v", r)
			}
			for _, s := range f.starts() {
				if s.Confined {
					t.Fatalf("a confined instance started with the self-test failed: %+v", s)
				}
			}
			if n := len(f.starts()); n != 2 {
				t.Fatalf("%d processes started, want the none turn's listing and turn instances", n)
			}
			if tc.startFails && f.turnTests.Load() != 0 {
				t.Fatal("a turn self-test ran with the start self-test failed")
			}
		})
	}
}

// Line 19 and deliverable 5: the policy hash the lister gives is that of the
// process that serves. For an instance = "turn" server it differs between a
// turn recorded none and a sandboxed turn and is the same across turns of
// one state; for an instance = "run" server it is the confined policy's for
// turns of either state. Under a roster with sandbox = "none" every hash is
// the unconfined one.
func TestPolicyHashFollowsTheProcessThatServes(t *testing.T) {
	servers := map[string]config.MCPServer{"docs": turnServer(), "shared": runServer()}
	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: servers, srv: alphaFixture(mcptest.Current)})
	policy := func(cfg config.MCPServer, confined bool) string {
		t.Helper()
		_, h, err := sandbox.ServerPolicyDocument(sandbox.ServerConfig{
			System: f.l.run.Launcher.System, StateDir: "state", TempDir: "tmp", NetworkAllow: cfg.NetworkAllow,
		}, confined)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	hash := func(l *Lister, server string, none bool) string {
		t.Helper()
		h, err := l.PolicyHashFor(servers[server], none)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	docsNone, docsRequired := hash(f.l, "docs", true), hash(f.l, "docs", false)
	if docsNone != policy(servers["docs"], false) || docsRequired != policy(servers["docs"], true) || docsNone == docsRequired {
		t.Fatalf("turn server: none %s, required %s", docsNone, docsRequired)
	}
	if again := hash(f.l, "docs", true); again != docsNone {
		t.Fatalf("two turns recorded none: %s and %s", docsNone, again)
	}
	if h, err := f.l.PolicyHash(servers["docs"]); err != nil || h != docsRequired {
		t.Fatalf("PolicyHash = %s, %v, want the confined one %s", h, err, docsRequired)
	}
	sharedNone, sharedRequired := hash(f.l, "shared", true), hash(f.l, "shared", false)
	if sharedNone != sharedRequired || sharedNone != policy(servers["shared"], true) {
		t.Fatalf("run server: none %s, required %s, want the confined policy's for both", sharedNone, sharedRequired)
	}

	g := newStateFixture(t, stateConfig{setting: config.ExecSandboxNone, servers: servers, srv: alphaFixture(mcptest.Current)})
	for _, server := range []string{"docs", "shared"} {
		for _, none := range []bool{true, false} {
			if h := hash(g.l, server, none); h != policy(servers[server], false) {
				t.Fatalf("under sandbox = none, %s (turn none %v) = %s, want the unconfined policy's", server, none, h)
			}
		}
	}
}

// Deliverable 7: the run's execution gate stops an unconfined instance as it
// stops any: a closed gate refuses the none turn's listing and call and
// starts nothing.
func TestGateHoldsAnUnconfinedInstance(t *testing.T) {
	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"docs": turnServer()}, srv: alphaFixture(mcptest.Current)})
	f.gate.Close("containment unverified")
	_, err := f.list("docs", ListRequest{TurnID: "t1", Unconfined: true})
	if !errors.Is(err, sandbox.ErrGateClosed) || !errors.Is(err, mcp.ErrNotOffered) {
		t.Fatalf("listing past a closed gate: %v", err)
	}
	if r := f.call("docs", "t1", true, mcp.CurrentRevision); r.Sent || !errors.Is(r.Err, sandbox.ErrGateClosed) {
		t.Fatalf("call past a closed gate = %+v", r)
	}
	if n := len(f.starts()); n != 0 {
		t.Fatalf("%d processes started past a closed gate", n)
	}
}

// Deliverable 7, on the shared run instance: a listing meets the gate where
// it uses the protocol, not only where it was admitted. The run instance is
// running from an earlier listing, so nothing has to start and the gate of a
// start is never asked. In one case the slot is held by a call another turn
// has opened and the gate closes while the listing waits for it; in the
// other the listing holds the slot and the gate closes while its turn's
// self-test runs. Each listing is refused with the gate's refusal, nothing
// more reaches the server, no self-test runs on the closed gate, nothing
// starts, and the slot is released.
func TestSharedRunInstanceListingMeetsTheGateAfterWaiting(t *testing.T) {
	// running is a fixture whose run instance was started by a listing of
	// the engine's at start, and what the server has been sent so far.
	running := func(t *testing.T) (*stateFixture, int) {
		t.Helper()
		f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}, srv: alphaFixture(mcptest.Current)})
		if got, err := f.list("shared", ListRequest{}); err != nil || len(got.Listing.Tools) != 1 {
			t.Fatalf("listing at start: %+v, %v", got, err)
		}
		return f, len(f.srv.Requests())
	}
	// refused checks what the closed gate left: the listing refused as the
	// gate's, nothing more sent, the one process neither ended nor joined
	// by another, and the slot free.
	refused := func(t *testing.T, f *stateFixture, err error, sent int, selfTests int32) {
		t.Helper()
		if !errors.Is(err, sandbox.ErrGateClosed) || !errors.Is(err, mcp.ErrNotOffered) {
			t.Fatalf("listing past a closed gate: %v", err)
		}
		if n := len(f.srv.Requests()); n != sent {
			t.Fatalf("the server was sent %d messages past a closed gate", n-sent)
		}
		if n := f.turnTests.Load(); n != selfTests {
			t.Fatalf("turn self-tests = %d, want %d", n, selfTests)
		}
		if starts := f.starts(); len(starts) != 1 {
			t.Fatalf("starts = %+v, want the one run instance", starts)
		}
		if distinctTerminated(f.conf) != 0 {
			t.Fatal("a refused listing ended the run instance")
		}
		s, err := f.l.runSlot("shared")
		if err != nil {
			t.Fatal(err)
		}
		select {
		case s.sem <- struct{}{}:
			<-s.sem
		default:
			t.Fatal("the refused listing did not release the slot")
		}
	}
	t.Run("waiting for the slot", func(t *testing.T) {
		f, sent := running(t)
		// A call of turn t1 holds the slot, as an opened call does until it
		// is sent or released; its self-test is the one that has run.
		opened, err := f.c.Open(t.Context(), CallRequest{
			Server: "shared", Config: f.servers["shared"], Tool: "alpha", Args: json.RawMessage(`{}`),
			Revision: mcp.CurrentRevision, TurnID: "t1", Participant: "alice", Owner: "turn:t1/alice", WorkspaceRoot: "/ws",
		})
		if err != nil {
			t.Fatal(err)
		}
		waiting := make(chan struct{})
		f.l.beforeSlotWait = func(string) { close(waiting) }
		errs := make(chan error, 1)
		go func() {
			_, err := f.list("shared", ListRequest{TurnID: "t2"})
			errs <- err
		}()
		// The listing is admitted and about to wait for the slot the call
		// holds when the gate closes; the call then releases the slot.
		<-waiting
		f.gate.Close("containment unverified")
		opened.Release()
		refused(t, f, <-errs, sent, 1)
	})
	t.Run("waiting for the self-test", func(t *testing.T) {
		f, sent := running(t)
		began, release := make(chan struct{}), make(chan struct{})
		f.l.run.TurnSelfTest = func(context.Context) string {
			close(began)
			<-release
			return ""
		}
		errs := make(chan error, 1)
		go func() {
			_, err := f.list("shared", ListRequest{TurnID: "t1"})
			errs <- err
		}()
		// The listing holds the slot and its turn's self-test is running
		// when the gate closes; the self-test then passes.
		<-began
		f.gate.Close("containment unverified")
		close(release)
		refused(t, f, <-errs, sent, 0)
	})
}

// Deliverable 6: a listing that belongs to no turn, `syndic mcp inspect` and
// `pin`, lists under the roster's sandbox through a listing instance that
// ends with the listing, for an instance = "run" server as for any: the run
// instance is not started.
func TestStandaloneListOfARunServerUsesAListingInstance(t *testing.T) {
	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}, srv: alphaFixture(mcptest.Current)})
	got, err := f.l.List(t.Context(), "shared", f.servers["shared"], mcp.ListOptions{})
	if err != nil || len(got.Listing.Tools) != 1 {
		t.Fatalf("listing = %+v, %v", got, err)
	}
	starts := f.starts()
	if len(starts) != 1 || !starts[0].Confined {
		t.Fatalf("starts = %+v, want one confined listing instance", starts)
	}
	if distinctTerminated(f.conf) != 1 {
		t.Fatal("the listing instance did not end with the listing")
	}
	if kinds := eventKinds(t, f.store); strings.Join(kinds, ",") != "mcp_instance_started,mcp_instance_ended" {
		t.Fatalf("journal = %v", kinds)
	}
	f.l.mu.Lock()
	shared := len(f.l.shared)
	f.l.mu.Unlock()
	if shared != 0 {
		t.Fatal("a standalone listing took the run instance's slot")
	}
}

// idPeer is a stdio peer scripted for TestSharedRunInstanceNeverRepeatsAnID:
// it speaks the current revision until the test turns it legacy-only, holds
// the reply to the one current-revision call it receives, and answers the
// one legacy call it receives with that held reply first, under the held
// call's id, and its own reply second. It handles each message in order on
// one goroutine, so the two replies are written in that order.
type idPeer struct {
	t *testing.T

	legacyOnly atomic.Bool
	// heldCall receives the id of the current-revision call once the peer
	// has read it, so the test cancels the call only once it is in flight.
	heldCall chan int64
	// legacyCall receives the id of the legacy call once the peer has read
	// it, before either reply to it is written: a write to the process's
	// standard output waits for a read, and nothing reads once a reply has
	// been taken, so a test that waited for the writes would hang instead
	// of failing when the wrong reply is taken.
	legacyCall chan int64
}

func newIDPeer(t *testing.T) *idPeer {
	return &idPeer{t: t, heldCall: make(chan int64, 1), legacyCall: make(chan int64, 1)}
}

// serve serves one process's ends until its standard input ends.
func (p *idPeer) serve(_ int, in io.Reader, out io.WriteCloser) {
	defer func() { _ = out.Close() }()
	write := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			p.t.Error(err)
			return
		}
		_, _ = out.Write(append(b, '\n'))
	}
	result := func(id json.RawMessage, res any) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": id, "result": res}
	}
	rpcError := func(id json.RawMessage, code int, msg string) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}}
	}
	text := func(s string) map[string]any {
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}}
	}
	var held json.RawMessage
	initialized := false
	br := bufio.NewReader(in)
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var m struct {
				Method string          `json:"method"`
				ID     json.RawMessage `json:"id"`
			}
			if json.Unmarshal(line, &m) != nil || m.ID == nil {
				// A notification: notifications/cancelled or
				// notifications/initialized. Nothing is answered.
				if err != nil {
					return
				}
				continue
			}
			var id int64
			_ = json.Unmarshal(m.ID, &id)
			switch {
			case m.Method == "server/discover" && !p.legacyOnly.Load():
				write(result(m.ID, map[string]any{
					"supportedVersions": []string{mcp.CurrentRevision},
					"capabilities":      map[string]any{},
					"resultType":        "complete",
					"ttlMs":             0,
					"cacheScope":        "none",
				}))
			case m.Method == "server/discover":
				// A legacy server does not know the method.
				write(rpcError(m.ID, mcptest.CodeMethodNotFound, "unknown method"))
			case m.Method == "initialize":
				initialized = true
				write(result(m.ID, map[string]any{
					"protocolVersion": mcp.LegacyRevision,
					"capabilities":    map[string]any{},
					"serverInfo":      map[string]any{"name": "peer", "version": "0"},
				}))
			case m.Method == "tools/list" && p.legacyOnly.Load() && !initialized:
				// tools/list under the current revision, once the server
				// speaks the legacy revision only: the complete reply
				// that contradicts the decision.
				write(rpcError(m.ID, mcptest.CodeUnsupportedVersion, "unsupported protocol version"))
			case m.Method == "tools/list":
				write(result(m.ID, map[string]any{"tools": []json.RawMessage{mcptest.NewTool("alpha", "searches")}}))
			case m.Method == "tools/call" && !initialized:
				// The current-revision call: its reply is held, to arrive
				// late, after the call has been cancelled.
				held = append(json.RawMessage(nil), m.ID...)
				p.heldCall <- id
			case m.Method == "tools/call":
				// The legacy call: the held reply arrives first, then
				// this call's own.
				p.legacyCall <- id
				if held != nil {
					write(result(held, text("the cancelled call's late reply")))
				}
				write(result(m.ID, text("the legacy call's reply")))
			default:
				write(rpcError(m.ID, mcptest.CodeMethodNotFound, "unknown method "+m.Method))
			}
		}
		if err != nil {
			return
		}
	}
}

// Deliverable 3, and v9 delta sections 3 and 6 as v26 section 6 keeps them:
// the run instance's one stream never carries a request id twice, across
// revisions and across the sessions opened on it. A call cancelled on the
// run instance leaves the process running (Opened.Call), so its reply may
// still arrive; a reply is matched to its request by id alone
// (wire.Stream.Await); and a contradicted revision keeps the process and
// stream (listShared). The legacy session detection then opens on the stream
// must therefore number its requests from the stream's one source, not from
// 1 again, or the cancelled call's late reply is taken for a later legacy
// request's, and a call's result goes to the wrong turn.
//
// Two listings under the current revision; a current call cancelled while
// its reply is outstanding; the revision contradicted; legacy detected and
// listed; a legacy call sent; the earlier reply arrives first and then the
// new one: the caller gets the new call's result, and the two calls' ids
// differ.
func TestSharedRunInstanceNeverRepeatsAnID(t *testing.T) {
	peer := newIDPeer(t)
	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"shared": runServer()}, peer: peer.serve})
	for _, turn := range []string{"t1", "t2"} {
		if got, err := f.list("shared", ListRequest{TurnID: turn}); err != nil || got.Revision != mcp.CurrentRevision {
			t.Fatalf("listing for %s = %+v, %v, want the current revision", turn, got, err)
		}
	}
	// A current-revision call from t2, cancelled once the peer holds it.
	ctx, cancel := context.WithCancel(t.Context())
	req := CallRequest{
		Server: "shared", Config: f.servers["shared"], Tool: "alpha", Args: json.RawMessage(`{"q":"a"}`),
		Revision: mcp.CurrentRevision, TurnID: "t2", Participant: "alice", Owner: "turn:t2/alice", WorkspaceRoot: "/ws",
	}
	type outcome struct{ reply mcp.CallReply }
	done := make(chan outcome, 1)
	go func() { done <- outcome{f.c.Call(ctx, req)} }()
	var heldID int64
	select {
	case heldID = <-peer.heldCall:
	case o := <-done:
		t.Fatalf("the call returned before the peer read it: %+v", o.reply)
	}
	cancel()
	if o := <-done; o.reply.Kind != mcp.CallCancelled {
		t.Fatalf("cancelled call = %+v, want cancelled", o.reply)
	}
	if starts := f.starts(); len(starts) != 1 || distinctTerminated(f.conf) != 0 {
		t.Fatalf("starts = %+v, terminated = %d: the run instance is left running by a cancelled call", starts, distinctTerminated(f.conf))
	}
	// The server now speaks the legacy revision only. The next listing is
	// refused with the error that contradicts the decision; the one after
	// detects legacy on the same process and opens its one session there.
	peer.legacyOnly.Store(true)
	_, err := f.list("shared", ListRequest{TurnID: "t3"})
	var rpc *wire.Error
	if !errors.Is(err, mcp.ErrNotOffered) || !errors.As(err, &rpc) || rpc.Code != mcp.CodeUnsupportedVersion {
		t.Fatalf("listing after the change err = %v, want not offered with the unsupported-version error", err)
	}
	if got, err := f.list("shared", ListRequest{TurnID: "t4"}); err != nil || got.Revision != mcp.LegacyRevision || len(got.Listing.Tools) != 1 {
		t.Fatalf("listing for t4 = %+v, %v, want the legacy revision detected", got, err)
	}
	// A legacy call from t4. The peer answers it with the cancelled call's
	// late reply first, under the cancelled call's id, then with its own.
	reply := f.call("shared", "t4", false, mcp.LegacyRevision)
	legacyID := <-peer.legacyCall
	if reply.Kind != mcp.CallResult || reply.Rendered.Text != "the legacy call's reply" {
		t.Fatalf("legacy call = %+v, want its own result, not the cancelled call's late reply", reply)
	}
	if legacyID == heldID {
		t.Fatalf("the legacy call was sent under id %d, the cancelled call's: the stream gave an id twice", heldID)
	}
	if legacyID <= heldID {
		t.Fatalf("legacy call id %d is not after the cancelled call's %d: the stream has one source of ids", legacyID, heldID)
	}
	if starts := f.starts(); len(starts) != 1 || !starts[0].Confined || distinctTerminated(f.conf) != 0 {
		t.Fatalf("starts = %+v, terminated = %d: want the one confined run instance kept throughout", starts, distinctTerminated(f.conf))
	}
}

// persistentKeys lists the directories kept under the fixture's persistent
// root, without their lock files.
func (f *stateFixture) persistentKeys() []string {
	f.t.Helper()
	ents, err := os.ReadDir(filepath.Join(f.l.dirs.Root, "persistent"))
	if err != nil {
		f.t.Fatal(err)
	}
	var keys []string
	for _, e := range ents {
		if e.IsDir() {
			keys = append(keys, e.Name())
		}
	}
	return keys
}

// v26 delta, section 6, "Persistent state directories" and section 10, line
// 20: under "required" a turn recorded none gets the directory under the
// unconfined key and a sandboxed turn the one under v9's; under "none" every
// instance has v9's, and it is the one a confined instance has after the
// roster is set to "required".
func TestPersistentDirectoryOfAnUnconfinedInstanceUnderRequired(t *testing.T) {
	sum := sha256.Sum256([]byte("/ws"))
	req := mcp.StateRequest{Server: "docs", Kind: mcp.TurnInstance, State: mcp.StatePersistent, Participant: "alice", WorkspaceHash: hex.EncodeToString(sum[:])}
	v9Key, err := mcp.StateKey(req)
	if err != nil {
		t.Fatal(err)
	}
	req.UnconfinedUnderRequired = true
	unconfinedKey, err := mcp.StateKey(req)
	if err != nil {
		t.Fatal(err)
	}
	srvCfg := turnServer()
	srvCfg.State = config.MCPStatePersistent
	servers := map[string]config.MCPServer{"docs": srvCfg}

	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: servers, srv: alphaFixture(mcptest.Current)})
	listed, err := f.list("docs", ListRequest{TurnID: "t1", Unconfined: true})
	if err != nil {
		t.Fatal(err)
	}
	if r := f.call("docs", "t1", true, listed.Revision); !r.Sent {
		t.Fatalf("none turn's call = %+v", r)
	}
	if got := f.persistentKeys(); len(got) != 1 || got[0] != unconfinedKey {
		t.Fatalf("directories after the none turn = %v, want [%s]", got, unconfinedKey)
	}
	if r := f.call("docs", "t2", false, listed.Revision); !r.Sent {
		t.Fatalf("sandboxed turn's call = %+v", r)
	}
	got := f.persistentKeys()
	sort.Strings(got)
	want := []string{v9Key, unconfinedKey}
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("directories after both turns = %v, want %v", got, want)
	}

	// Under "none" the unconfined instance has v9's key: the directory a
	// confined instance gets once the roster is "required".
	g := newStateFixture(t, stateConfig{setting: config.ExecSandboxNone, servers: map[string]config.MCPServer{"docs": func() config.MCPServer { c := srvCfg; c.NetworkAllow = nil; return c }()}, srv: alphaFixture(mcptest.Current)})
	listed, err = g.list("docs", ListRequest{TurnID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if r := g.call("docs", "t1", false, listed.Revision); !r.Sent {
		t.Fatalf("call under none = %+v", r)
	}
	if got := g.persistentKeys(); len(got) != 1 || got[0] != v9Key {
		t.Fatalf("directories under none = %v, want [%s]", got, v9Key)
	}
}

// scratchOfLastStart is the state directory the latest start was given.
func (f *stateFixture) scratchOfLastStart() string {
	f.t.Helper()
	starts := f.starts()
	if len(starts) == 0 {
		f.t.Fatal("no instance was started")
	}
	return starts[len(starts)-1].Spec.ScratchDir
}

// v26 delta, section 6 and section 10, line 20: each of the two directories
// is reused by a later turn of its own state, and holds what the earlier
// turn left in it.
func TestPersistentDirectoriesAreReusedByALaterTurnOfTheSameState(t *testing.T) {
	srvCfg := turnServer()
	srvCfg.State = config.MCPStatePersistent
	servers := map[string]config.MCPServer{"docs": srvCfg}
	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: servers, srv: alphaFixture(mcptest.Current)})
	listed, err := f.list("docs", ListRequest{TurnID: "t1", Unconfined: true})
	if err != nil {
		t.Fatal(err)
	}
	served := map[bool]string{}
	for _, none := range []bool{true, false} {
		turn := "first-confined"
		if none {
			turn = "first-none"
		}
		if r := f.call("docs", turn, none, listed.Revision); !r.Sent {
			t.Fatalf("call of %s = %+v", turn, r)
		}
		dir := f.scratchOfLastStart()
		if err := os.WriteFile(filepath.Join(dir, "kept"), []byte(turn), 0o600); err != nil {
			t.Fatal(err)
		}
		served[none] = dir
		f.c.EndTurn(turn)
	}
	if served[true] == served[false] {
		t.Fatalf("both states were served from %s", served[true])
	}
	for _, none := range []bool{true, false} {
		turn, want := "later-confined", "first-confined"
		if none {
			turn, want = "later-none", "first-none"
		}
		if r := f.call("docs", turn, none, listed.Revision); !r.Sent {
			t.Fatalf("call of %s = %+v", turn, r)
		}
		if dir := f.scratchOfLastStart(); dir != served[none] {
			t.Fatalf("%s served from %s, want the earlier turn's %s", turn, dir, served[none])
		}
		got, err := os.ReadFile(filepath.Join(served[none], "kept"))
		if err != nil || string(got) != want {
			t.Fatalf("%s: retained state = %q, %v, want %q", turn, got, err, want)
		}
		f.c.EndTurn(turn)
	}
}

// Deliverable 6: the directory a server used unconfined under sandbox =
// "none" is the one a confined instance gets in a later run whose roster is
// "required", with what it held; a directory made before this delta is that
// directory.
func TestStateDirectoryKeptAcrossARosterChangeFromNoneToRequired(t *testing.T) {
	srvCfg := turnServer()
	srvCfg.State = config.MCPStatePersistent
	srvCfg.NetworkAllow = nil
	servers := map[string]config.MCPServer{"docs": srvCfg}
	root := t.TempDir()

	g := newStateFixture(t, stateConfig{setting: config.ExecSandboxNone, servers: servers, srv: alphaFixture(mcptest.Current), stateDir: root})
	listed, err := g.list("docs", ListRequest{TurnID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if r := g.call("docs", "t1", false, listed.Revision); !r.Sent {
		t.Fatalf("call under none = %+v", r)
	}
	before := g.scratchOfLastStart()
	if err := os.WriteFile(filepath.Join(before, "kept"), []byte("from none"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.c.EndTurn("t1")
	if err := g.c.Stop(); err != nil {
		t.Fatal(err)
	}

	f := newStateFixture(t, stateConfig{setting: config.ExecSandboxRequired, servers: servers, srv: alphaFixture(mcptest.Current), stateDir: root})
	listed, err = f.list("docs", ListRequest{TurnID: "t2"})
	if err != nil {
		t.Fatal(err)
	}
	if r := f.call("docs", "t2", false, listed.Revision); !r.Sent {
		t.Fatalf("confined call under required = %+v", r)
	}
	if starts := f.starts(); len(starts) == 0 || !starts[len(starts)-1].Confined {
		t.Fatalf("starts = %+v, want the last confined", starts)
	}
	if after := f.scratchOfLastStart(); after != before {
		t.Fatalf("confined instance served from %s, want the directory %s used under none", after, before)
	}
	got, err := os.ReadFile(filepath.Join(before, "kept"))
	if err != nil || string(got) != "from none" {
		t.Fatalf("retained state = %q, %v", got, err)
	}
}

// An apply's listing names no turn: it runs no turn self-test, though one
// would fail for a turn, and its listing of a turn server is confined and of
// a run server reaches the one run instance, started once, confined.
func TestApplyListingNamesNoTurnAndRunsNoTurnSelfTest(t *testing.T) {
	f := newStateFixture(t, stateConfig{
		setting: config.ExecSandboxRequired, srv: alphaFixture(mcptest.Current),
		servers:  map[string]config.MCPServer{"docs": turnServer(), "shared": runServer()},
		turnFail: true,
	})
	for range 2 {
		for _, server := range []string{"docs", "shared"} {
			if _, err := f.list(server, ListRequest{}); err != nil {
				t.Fatalf("apply listing of %s: %v", server, err)
			}
		}
	}
	if n := f.turnTests.Load(); n != 0 {
		t.Fatalf("turn self-tests = %d, want none", n)
	}
	var shared int
	for _, st := range f.starts() {
		if !st.Confined {
			t.Fatalf("an apply listing started an unconfined process: %+v", st)
		}
		shared++
	}
	// Two turn-server listings, one run instance shared by both run listings.
	if shared != 3 {
		t.Fatalf("%d processes started, want 3", shared)
	}
}

// Line 21 and deliverable 6, at the caller: under "required", the apply of a
// turn recorded none lists and starts its apply instance unconfined, under
// the key with the unconfined component, and runs no turn self-test, which
// would fail here; the apply of a sandboxed turn of the same server starts
// its apply instance confined under v9's key, again with no turn self-test.
func TestApplyInstanceOfATurnRecordedNoneIsUnconfinedUnderItsOwnKey(t *testing.T) {
	sum := sha256.Sum256([]byte("/ws"))
	req := mcp.StateRequest{Server: "docs", Kind: mcp.ApplyInstance, State: mcp.StatePersistent, Participant: "alice", WorkspaceHash: hex.EncodeToString(sum[:])}
	v9Key, err := mcp.StateKey(req)
	if err != nil {
		t.Fatal(err)
	}
	req.UnconfinedUnderRequired = true
	unconfinedKey, err := mcp.StateKey(req)
	if err != nil {
		t.Fatal(err)
	}
	srvCfg := turnServer()
	srvCfg.State = config.MCPStatePersistent
	f := newStateFixture(t, stateConfig{
		setting: config.ExecSandboxRequired, servers: map[string]config.MCPServer{"docs": srvCfg},
		srv: alphaFixture(mcptest.Current), turnFail: true,
	})
	apply := func(turn string, none bool) sandbox.FakeStart {
		t.Helper()
		before := len(f.starts())
		listed, err := f.list("docs", ListRequest{Unconfined: none})
		if err != nil {
			t.Fatalf("apply listing of %s: %v", turn, err)
		}
		r := f.c.Call(t.Context(), CallRequest{
			Server: "docs", Config: srvCfg, Tool: "alpha", Args: json.RawMessage(`{"q":"a"}`),
			Revision: listed.Revision, TurnID: turn, Participant: "apply", Owner: ApplyOwner(turn),
			Unconfined: none, WorkspaceRoot: "/ws", Author: "alice",
		})
		if !r.Sent {
			t.Fatalf("apply call of %s = %+v", turn, r)
		}
		starts := f.starts()[before:]
		if len(starts) != 2 {
			t.Fatalf("apply of %s started %d processes, want a listing instance and an apply instance", turn, len(starts))
		}
		for _, s := range starts {
			if s.Confined == none {
				t.Fatalf("apply of %s (recorded none: %v) started %+v", turn, none, s)
			}
		}
		return starts[1]
	}
	apply("t1", true)
	if got := f.persistentKeys(); len(got) != 1 || got[0] != unconfinedKey {
		t.Fatalf("directories after the apply of the turn recorded none = %v, want [%s]", got, unconfinedKey)
	}
	apply("t2", false)
	got := f.persistentKeys()
	sort.Strings(got)
	want := []string{v9Key, unconfinedKey}
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("directories after both applies = %v, want %v", got, want)
	}
	if n := f.turnTests.Load(); n != 0 {
		t.Fatalf("turn self-tests = %d, want none", n)
	}
}
