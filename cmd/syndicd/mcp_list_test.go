package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
)

type noSecrets struct{}

func (noSecrets) Resolve(config.SecretRef) (string, error) { return "", nil }

func TestNewMCPOptionsListsRemoteServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(b, &req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"tools":[{"name":"echo","inputSchema":{"type":"object"}}]}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	opts := newMCPOptions(noSecrets{}, nil, nil)
	cfg := config.MCPServer{Transport: "http", URL: srv.URL, Protocol: mcp.CurrentRevision}
	got, err := opts.List(context.Background(), "s", cfg, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != mcp.CurrentRevision || len(got.Listing.Tools) != 1 || got.Listing.Tools[0].Name != "echo" {
		t.Fatalf("listing = %+v", got)
	}
	if _, err := opts.List(context.Background(), "l", config.MCPServer{Transport: "stdio"}, mcp.ListOptions{}); !errors.Is(err, engine.ErrMCPNoTransport) {
		t.Fatalf("local err = %v", err)
	}
}

// autoServer answers server/discover as a current-era server and tools/list
// with the status fail holds, 200 when zero. It counts discoveries.
type autoServer struct {
	discovers atomic.Int32
	fail      atomic.Int32
}

func (a *autoServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	_ = json.Unmarshal(b, &req)
	w.Header().Set("Content-Type", "application/json")
	switch req.Method {
	case "server/discover":
		a.discovers.Add(1)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"supportedVersions":["` + mcp.CurrentRevision + `"],"capabilities":{},"resultType":"complete","ttlMs":0,"cacheScope":"none"}}`))
	case "tools/list":
		if s := a.fail.Load(); s != 0 {
			w.WriteHeader(int(s))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"tools":[{"name":"echo","inputSchema":{"type":"object"}}]}}`))
	default:
		w.WriteHeader(404)
	}
}

func TestNewMCPOptionsKeepsDetectedRevisionForRun(t *testing.T) {
	a := &autoServer{}
	srv := httptest.NewServer(a)
	defer srv.Close()
	opts := newMCPOptions(noSecrets{}, nil, nil)
	cfg := config.MCPServer{Transport: "http", URL: srv.URL, Protocol: mcp.ProtocolAuto}
	list := func() error {
		got, err := opts.List(context.Background(), "s", cfg, mcp.ListOptions{})
		if err == nil && got.Revision != mcp.CurrentRevision {
			t.Fatalf("revision = %q", got.Revision)
		}
		return err
	}
	for i := 0; i < 3; i++ {
		if err := list(); err != nil {
			t.Fatal(err)
		}
	}
	if n := a.discovers.Load(); n != 1 {
		t.Fatalf("discoveries over three listings = %d, want 1", n)
	}

	// A 5xx is no evidence of era: the server is unoffered, the decision kept.
	a.fail.Store(503)
	if err := list(); err == nil {
		t.Fatal("503 listing succeeded")
	}
	a.fail.Store(0)
	if err := list(); err != nil {
		t.Fatal(err)
	}
	if n := a.discovers.Load(); n != 1 {
		t.Fatalf("discoveries after a 503 = %d, want 1", n)
	}

	// A 404 contradicts the current revision: unoffered for that listing,
	// detected again before the next.
	a.fail.Store(404)
	if err := list(); err == nil {
		t.Fatal("404 listing succeeded")
	}
	if n := a.discovers.Load(); n != 1 {
		t.Fatalf("discoveries during the contradicting listing = %d, want 1", n)
	}
	a.fail.Store(0)
	if err := list(); err != nil {
		t.Fatal(err)
	}
	if err := list(); err != nil {
		t.Fatal(err)
	}
	if n := a.discovers.Load(); n != 2 {
		t.Fatalf("discoveries after a contradiction = %d, want 2", n)
	}

	// Another server is detected on its own.
	if _, err := opts.List(context.Background(), "t", cfg, mcp.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := a.discovers.Load(); n != 3 {
		t.Fatalf("discoveries for a second server = %d, want 3", n)
	}
}

type oneSecret string

func (s oneSecret) Resolve(config.SecretRef) (string, error) { return string(s), nil }

// TestNewMCPOptionsSendsStaticCredential lists through the production path
// with each form of static credential the auth secret may hold: a bearer
// token and a header set. The server answers only a request carrying want.
func TestNewMCPOptionsSendsStaticCredential(t *testing.T) {
	for _, tc := range []struct {
		name, secret string
		want         map[string]string
	}{
		{"bearer", "tok-123", map[string]string{"Authorization": "Bearer tok-123"}},
		{"header set", `{"X-Api-Key":"key-123","X-Team":"team-9"}`, map[string]string{"X-Api-Key": "key-123", "X-Team": "team-9"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.want {
					if r.Header.Get(k) != v {
						w.WriteHeader(401)
						return
					}
				}
				if len(tc.want) > 1 && r.Header.Get("Authorization") != "" {
					w.WriteHeader(401)
					return
				}
				b, _ := io.ReadAll(r.Body)
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				_ = json.Unmarshal(b, &req)
				w.Header().Set("Content-Type", "application/json")
				if req.Method != "tools/list" {
					w.WriteHeader(404)
					return
				}
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"tools":[{"name":"echo","inputSchema":{"type":"object"}}]}}`))
			}))
			defer srv.Close()
			opts := newMCPOptions(oneSecret(tc.secret), client.NewLoginStore(t.TempDir()), nil)
			cfg := config.MCPServer{Transport: "http", URL: srv.URL, Protocol: mcp.CurrentRevision, Auth: &config.SecretRef{Source: "env", Name: "TOK"}}
			got, err := opts.List(context.Background(), "s", cfg, mcp.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Listing.Tools) != 1 || got.Listing.Tools[0].Name != "echo" {
				t.Fatalf("listing = %+v", got)
			}
		})
	}
}

// bridgeBackend joins each server process of the fake backend to a fixture
// server on an in-memory pipe pair.
type bridgeBackend struct {
	*sandbox.Fake
	srv *mcptest.Server
	t   *testing.T
	n   int
}

func (b *bridgeBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	call := b.n
	b.n++
	p, err := b.Fake.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	conn := b.srv.Stdio(b.t)
	sp := b.Server(call)
	go func() { _, _ = io.Copy(conn.W, sp.ServerIn()) }()
	go func() { _, _ = io.Copy(sp.ServerOut(), conn.R) }()
	return p, nil
}

func localDepsFor(t *testing.T, srv *mcptest.Server, caps sandbox.CapSet, selfTest func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult) (*localDeps, *bridgeBackend, *config.Roster) {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	hold := sandbox.FakeScript{Runtime: time.Hour}
	b := &bridgeBackend{Fake: sandbox.NewFake(caps, hold, hold), srv: srv, t: t}
	roster := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{
		"l": {Transport: "stdio", Command: "srv"},
	}}}
	return &localDeps{
		Exec:     engine.ExecOptions{Backend: b},
		Store:    journal.NewStore(db),
		Gate:     &sandbox.Gate{},
		StateDir: t.TempDir(),
		Roster:   roster,
		SelfTest: selfTest,
	}, b, roster
}

func passingSelfTest(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
	return sandbox.SelfTestResult{}
}

func TestNewMCPOptionsListsLocalServerUnderEachRevision(t *testing.T) {
	for _, rev := range []string{mcptest.Current, mcptest.Legacy} {
		t.Run(rev, func(t *testing.T) {
			srv := mcptest.New(mcptest.Config{Revisions: []string{rev}, Tools: []json.RawMessage{mcptest.NewTool("echo", "d")}})
			deps, b, roster := localDepsFor(t, srv, sandbox.Required(false), passingSelfTest)
			opts := newMCPOptions(noSecrets{}, nil, deps)
			got, err := opts.List(t.Context(), "l", roster.MCP.Servers["l"], mcp.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Revision != rev || len(got.Listing.Tools) != 1 || got.Listing.Tools[0].Name != "echo" {
				t.Fatalf("listing = %+v", got)
			}
			if srv.Called("tools/call") || len(b.Starts()) != 1 {
				t.Fatalf("calls=%v starts=%d", srv.Methods(), len(b.Starts()))
			}
			evs, err := deps.Store.EventsSince(0, 100)
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, e := range evs {
				if strings.HasPrefix(e.Kind, "mcp_instance") {
					kinds = append(kinds, e.Kind)
				}
			}
			if strings.Join(kinds, ",") != "mcp_instance_started,mcp_instance_ended" {
				t.Fatalf("journal = %v", kinds)
			}
		})
	}
}

func TestNewMCPOptionsLocalServerUnoffered(t *testing.T) {
	failing := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "x"}}}
	}
	cases := []struct {
		name   string
		caps   sandbox.CapSet
		test   func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult
		gate   bool
		reason string
	}{
		{"unsupported", 0, passingSelfTest, false, local.OffUnsupported},
		{"self-test", sandbox.Required(false), failing, false, local.OffSelfTest},
		{"gate", sandbox.Required(false), passingSelfTest, true, "gate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.New(mcptest.Config{})
			deps, b, roster := localDepsFor(t, srv, tc.caps, tc.test)
			if tc.gate {
				deps.Gate.Close("test")
			}
			opts := newMCPOptions(noSecrets{}, nil, deps)
			_, err := opts.List(t.Context(), "l", roster.MCP.Servers["l"], mcp.ListOptions{})
			if !errors.Is(err, mcp.ErrNotOffered) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("err = %v", err)
			}
			if len(b.Starts()) != 0 {
				t.Fatal("a process started")
			}
		})
	}
}

func TestNewMCPOptionsCancelledFirstListingDoesNotUnofferLaterOnes(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("echo", "d")}})
	ctxAware := func(ctx context.Context, _ sandbox.Backend, _ sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		if ctx.Err() != nil {
			return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "cancelled"}}}
		}
		return sandbox.SelfTestResult{}
	}
	deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), ctxAware)
	opts := newMCPOptions(noSecrets{}, nil, deps)
	dead, cancel := context.WithCancel(t.Context())
	cancel()
	_, _ = opts.List(dead, "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	got, err := opts.List(t.Context(), "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if err != nil || len(got.Listing.Tools) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

// The self-test runs at engine start, in Prepare, so a slow one that passes
// spends none of the first server's listing timeout. A self-test run again
// under the listing outlasts the listing's budget, so the listing fails; the
// budget is otherwise generous, so a loaded machine does not fail the test.
func TestNewMCPOptionsSlowSelfTestDoesNotSpendListingBudget(t *testing.T) {
	const budget = 20 * time.Second
	srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("echo", "d")}})
	var runs atomic.Int32
	slow := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		if runs.Add(1) == 1 {
			time.Sleep(2 * time.Second)
		} else {
			time.Sleep(budget + 5*time.Second)
		}
		return sandbox.SelfTestResult{}
	}
	deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), slow)
	opts := newMCPOptions(noSecrets{}, nil, deps)
	opts.Prepare(t.Context(), roster)
	if n := runs.Load(); n != 1 {
		t.Fatalf("self-test ran %d times in Prepare", n)
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	got, err := opts.List(ctx, "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if err != nil || len(got.Listing.Tools) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("self-test ran %d times", n)
	}
}

type fixedSecrets struct{ v string }

func (f fixedSecrets) Resolve(config.SecretRef) (string, error) { return f.v, nil }

func TestNewMCPOptionsScrubsSecretFromListingError(t *testing.T) {
	const secret = "reviewer-secret-value"
	rep := mcptest.ErrorReply(-32000, secret)
	srv := mcptest.New(mcptest.Config{List: &rep})
	deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), passingSelfTest)
	cfg := roster.MCP.Servers["l"]
	cfg.Env = map[string]config.SecretRef{"API_KEY": {Source: "env", Name: "API_KEY"}}
	roster.MCP.Servers["l"] = cfg
	opts := newMCPOptions(fixedSecrets{secret}, nil, deps)
	_, err := opts.List(t.Context(), "l", cfg, mcp.ListOptions{})
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("err = %v", err)
	}
}

func TestNewMCPOptionsNoBackendLeavesLocalUnoffered(t *testing.T) {
	srv := mcptest.New(mcptest.Config{})
	deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), passingSelfTest)
	deps.Exec.Backend = nil
	opts := newMCPOptions(noSecrets{}, nil, deps)
	_, err := opts.List(t.Context(), "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if !errors.Is(err, mcp.ErrNotOffered) || !strings.Contains(err.Error(), local.OffNoBackend) {
		t.Fatalf("err = %v", err)
	}
}

// Prepare runs the server self-test for local servers only: a roster whose
// servers are all remote runs none and starts nothing (v9 delta, section 6,
// "Self-test").
func TestNewMCPOptionsPrepareSkipsSelfTestWithoutLocalServers(t *testing.T) {
	srv := mcptest.New(mcptest.Config{})
	runs := 0
	counting := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		runs++
		return sandbox.SelfTestResult{}
	}
	deps, b, roster := localDepsFor(t, srv, sandbox.Required(false), counting)
	roster.MCP.Servers = map[string]config.MCPServer{"h": {Transport: "http", URL: "http://127.0.0.1:9/"}}
	opts := newMCPOptions(noSecrets{}, nil, deps)
	opts.Prepare(t.Context(), roster)
	if runs != 0 {
		t.Fatalf("local self-test ran %d times for an HTTP-only roster", runs)
	}
	if len(b.Starts()) != 0 {
		t.Fatal("a process started")
	}
}

// A Prepare the engine's stop interrupts keeps nothing: a later listing
// builds again, and local servers are not left unoffered as a failed
// self-test.
func TestNewMCPOptionsInterruptedPrepareIsNotKept(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("echo", "d")}})
	runs := 0
	ctxAware := func(ctx context.Context, _ sandbox.Backend, _ sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		runs++
		if ctx.Err() != nil {
			return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "cancelled"}}}
		}
		return sandbox.SelfTestResult{}
	}
	deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), ctxAware)
	opts := newMCPOptions(noSecrets{}, nil, deps)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	opts.Prepare(stopped, roster)
	if runs != 1 {
		t.Fatalf("self-test ran %d times in Prepare", runs)
	}
	got, err := opts.List(t.Context(), "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if err != nil || len(got.Listing.Tools) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if runs != 2 {
		t.Fatalf("self-test ran %d times in all; want a second, completed run", runs)
	}
}

// A listing whose context is already done, after a Prepare the same stop
// interrupted, builds nothing: the self-test does not run again under a
// context that cannot use its result, and no process starts. A later listing
// with a live context builds and lists.
func TestNewMCPOptionsDoneListingDoesNotRebuildAfterInterruptedPrepare(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("echo", "d")}})
	runs := 0
	ctxAware := func(ctx context.Context, _ sandbox.Backend, _ sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		runs++
		if ctx.Err() != nil {
			return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "cancelled"}}}
		}
		return sandbox.SelfTestResult{}
	}
	deps, b, roster := localDepsFor(t, srv, sandbox.Required(false), ctxAware)
	opts := newMCPOptions(noSecrets{}, nil, deps)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	opts.Prepare(stopped, roster)
	if runs != 1 {
		t.Fatalf("self-test ran %d times in Prepare", runs)
	}
	_, err := opts.List(stopped, "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), local.OffSelfTest) {
		t.Fatalf("err = %v", err)
	}
	if runs != 1 {
		t.Fatalf("self-test ran %d times: the done listing built again", runs)
	}
	if len(b.Starts()) != 0 {
		t.Fatal("a process started")
	}
	got, err := opts.List(t.Context(), "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if err != nil || len(got.Listing.Tools) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if runs != 2 {
		t.Fatalf("self-test ran %d times in all; want a second, completed run", runs)
	}
}

// A stop that arrives while a listing builds the lister itself interrupts
// the self-test rather than leaving the stop waiting on it. The interrupted
// build is not kept as a failed self-test, and a later listing builds again.
func TestNewMCPOptionsStopDuringListingBuildInterruptsIt(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("echo", "d")}})
	var runs atomic.Int32
	blocking := func(ctx context.Context, _ sandbox.Backend, _ sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		if runs.Add(1) == 1 {
			// The first run ends only when it is interrupted.
			<-ctx.Done()
			return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "cancelled"}}}
		}
		return sandbox.SelfTestResult{}
	}
	deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), blocking)
	opts := newMCPOptions(noSecrets{}, nil, deps)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := opts.List(ctx, "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if err == nil || strings.Contains(err.Error(), local.OffSelfTest) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the stop waited %v on the self-test", d)
	}
	got, err := opts.List(t.Context(), "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if err != nil || len(got.Listing.Tools) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if n := runs.Load(); n != 2 {
		t.Fatalf("self-test ran %d times in all; want a second, completed run", n)
	}
}

// A listing's deadline does not interrupt the build it started: the
// self-test completes, the build is kept, and the next listing uses it
// without another self-test. Only a cancel interrupts it.
func TestNewMCPOptionsListingDeadlineDoesNotInterruptBuild(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("echo", "d")}})
	var runs atomic.Int32
	slow := func(ctx context.Context, _ sandbox.Backend, _ sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		runs.Add(1)
		select {
		case <-ctx.Done():
			return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "cancelled"}}}
		case <-time.After(300 * time.Millisecond):
			return sandbox.SelfTestResult{}
		}
	}
	deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), slow)
	opts := newMCPOptions(noSecrets{}, nil, deps)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := opts.List(ctx, "l", roster.MCP.Servers["l"], mcp.ListOptions{}); err == nil || strings.Contains(err.Error(), local.OffSelfTest) {
		t.Fatalf("err = %v", err)
	}
	got, err := opts.List(t.Context(), "l", roster.MCP.Servers["l"], mcp.ListOptions{})
	if err != nil || len(got.Listing.Tools) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("self-test ran %d times; the completed build was not kept", n)
	}
}

// v26 delta, section 10, line 19 and M9: a local server's identity under a
// roster with sandbox = "none" is built from the unconfined policy document
// and differs from the identity the same server has under "required".
func TestLocalServerIdentityByRosterSandbox(t *testing.T) {
	srv := mcptest.New(mcptest.Config{})
	cfg := config.MCPServer{Transport: "stdio", Command: "srv"}
	identity := func(sandboxSetting string) (string, string, sandbox.SystemLocations) {
		deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), passingSelfTest)
		roster.Tools = &config.ToolsConfig{Exec: &config.ExecConfig{Sandbox: sandboxSetting}}
		loc := &localLister{secrets: noSecrets{}, deps: deps, scrub: mcp.NewScrubList()}
		lister, err := loc.build(t.Context(), roster)
		if err != nil {
			t.Fatal(err)
		}
		hash, err := lister.PolicyHash(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ids := &identities{secrets: noSecrets{}, scrub: mcp.NewScrubList()}
		id, err := ids.local(cfg, hash)
		if err != nil {
			t.Fatal(err)
		}
		ex := roster.ExecSettings()
		return id, hash, sandbox.SystemLocations{
			Path:          filepath.SplitList(ex.Path),
			ReadOnlyPaths: append([]string(nil), ex.ReadOnlyPaths...),
			Devices:       append([]string(nil), sandbox.DeviceNodes...),
		}
	}
	noneID, noneHash, system := identity(config.ExecSandboxNone)
	reqID, reqHash, _ := identity(config.ExecSandboxRequired)
	policy := func(confined bool) string {
		_, h, err := sandbox.ServerPolicyDocument(sandbox.ServerConfig{System: system, StateDir: "state", TempDir: "tmp"}, confined)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if noneHash != policy(false) || reqHash != policy(true) {
		t.Fatalf("hashes none=%s required=%s", noneHash, reqHash)
	}
	ids := &identities{secrets: noSecrets{}, scrub: mcp.NewScrubList()}
	wantNone, err := ids.local(cfg, policy(false))
	if err != nil {
		t.Fatal(err)
	}
	if noneID != wantNone || noneID == reqID {
		t.Errorf("identity none=%s required=%s want none=%s", noneID, reqID, wantNone)
	}
}

// localSeam is the engine's MCP seam over a local server on fakes: a
// confined backend and an unconfined one that record each start.
func localSeam(t *testing.T, instance string, startPasses bool) (engine.MCPOptions, *sandbox.Fake, *sandbox.Fake, config.MCPServer) {
	t.Helper()
	return localSeamTurnTest(t, instance, startPasses, passingSelfTest)
}

// localSeamTurnTest is localSeam with turnTest as the turn's server
// self-test.
func localSeamTurnTest(t *testing.T, instance string, startPasses bool, turnTest func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult) (engine.MCPOptions, *sandbox.Fake, *sandbox.Fake, config.MCPServer) {
	t.Helper()
	srv := mcptest.New(mcptest.Config{
		Revisions: []string{mcptest.Current},
		Tools:     []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls:     map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("1"), mcptest.TextResult("2"), mcptest.TextResult("3"), mcptest.TextResult("4")}},
	})
	selfTest := passingSelfTest
	if !startPasses {
		selfTest = func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
			return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "failed"}}}
		}
	}
	deps, _, roster := localDepsFor(t, srv, sandbox.Required(false), selfTest)
	hold := sandbox.FakeScript{Runtime: time.Hour}
	b := &bridgeBackend{Fake: sandbox.NewFake(sandbox.Required(false), hold, hold, hold, hold, hold), srv: srv, t: t}
	deps.Exec.Backend = b
	unconf := &bridgeBackend{Fake: sandbox.NewFakeUnconfined(hold, hold, hold, hold, hold), srv: srv, t: t}
	deps.Exec.Unconfined = unconf
	deps.TurnSelfTest = turnTest
	cfg := config.MCPServer{Transport: "stdio", Command: "srv", Instance: instance}
	roster.MCP.Servers["l"] = cfg
	roster.Tools = &config.ToolsConfig{Exec: &config.ExecConfig{Sandbox: config.ExecSandboxRequired}}
	opts := newMCPOptions(noSecrets{}, nil, deps)
	t.Cleanup(func() { opts.Stop(context.Background()) })
	opts.Prepare(t.Context(), roster)
	return opts, b.Fake, unconf.Fake, cfg
}

// CS-11 lines 18 and 19 through the daemon's seam: the listing of a turn
// recorded none runs unconfined and gives the unconfined identity for an
// instance = "turn" server, the one identity of the sandboxed turn
// otherwise; the call it makes is served by an unconfined instance.
func TestSeamTurnNoneListingAndCallRunUnconfined(t *testing.T) {
	opts, conf, unconf, cfg := localSeam(t, config.MCPInstanceTurn, true)
	list := func(none bool) engine.MCPListed {
		t.Helper()
		ctx := t.Context()
		if none {
			ctx = engine.WithMCPListTurn(ctx, engine.MCPListTurn{None: true})
		}
		got, err := opts.List(ctx, "l", cfg, mcp.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	sandboxed1, sandboxed2, none1, none2 := list(false), list(false), list(true), list(true)
	if sandboxed1.Identity == "" || sandboxed1.Identity != sandboxed2.Identity || none1.Identity != none2.Identity || none1.Identity == sandboxed1.Identity {
		t.Fatalf("identities: sandboxed %q %q, none %q %q", sandboxed1.Identity, sandboxed2.Identity, none1.Identity, none2.Identity)
	}
	if len(conf.Starts()) != 2 || len(unconf.Starts()) != 2 {
		t.Fatalf("listing starts: %d confined, %d unconfined", len(conf.Starts()), len(unconf.Starts()))
	}
	reply := opts.Call(t.Context(), engine.MCPCallRequest{
		Server: "l", Config: cfg, Tool: "alpha", Revision: mcp.CurrentRevision,
		TurnID: "t1", Participant: "alice", Owner: "turn:t1/alice", TurnNone: true,
	})
	if reply.Kind != mcp.CallResult {
		t.Fatalf("call = %+v", reply)
	}
	if len(conf.Starts()) != 2 || len(unconf.Starts()) != 3 {
		t.Fatalf("after the call: %d confined, %d unconfined", len(conf.Starts()), len(unconf.Starts()))
	}
}

// CS-11 lines 13a, 18 and 19 through the daemon's seam: for an
// instance = "run" server the identity is the same for a listing of either
// state, and the calls of turns of both states reach one process, started
// confined, with nothing started unconfined.
func TestSeamRunInstanceServesBothStatesConfined(t *testing.T) {
	opts, conf, unconf, cfg := localSeam(t, config.MCPInstanceRun, true)
	a, err := opts.List(t.Context(), "l", cfg, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := opts.List(engine.WithMCPListTurn(t.Context(), engine.MCPListTurn{None: true}), "l", cfg, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Identity == "" || a.Identity != b.Identity {
		t.Fatalf("identities %q, %q", a.Identity, b.Identity)
	}
	before := 0
	if n := len(conf.Starts()); n != 1 {
		t.Fatalf("the listings started %d processes, want the run instance once", n)
	}
	for i, none := range []bool{true, false, true} {
		reply := opts.Call(t.Context(), engine.MCPCallRequest{
			Server: "l", Config: cfg, Tool: "alpha", Revision: mcp.CurrentRevision,
			TurnID: "t" + string(rune('1'+i)), Participant: "alice", Owner: "run", TurnNone: none,
		})
		if reply.Kind != mcp.CallResult {
			t.Fatalf("call %d = %+v", i, reply)
		}
	}
	if n := len(conf.Starts()) - before; n != 1 || len(unconf.Starts()) != 0 {
		t.Fatalf("the run instance: %d starts in all, %d unconfined", n, len(unconf.Starts()))
	}
}

// CS-11 line 18a through the daemon's seam: after a failed self-test at
// start a turn recorded none lists and calls an instance = "turn" server and
// is refused an instance = "run" one.
func TestSeamFailedSelfTestOffersTurnNoneTurnServersOnly(t *testing.T) {
	opts, conf, unconf, cfg := localSeam(t, config.MCPInstanceTurn, false)
	ctx := engine.WithMCPListTurn(t.Context(), engine.MCPListTurn{None: true})
	if _, err := opts.List(ctx, "l", cfg, mcp.ListOptions{}); err != nil {
		t.Fatalf("turn none: %v", err)
	}
	if _, err := opts.List(t.Context(), "l", cfg, mcp.ListOptions{}); !errors.Is(err, mcp.ErrNotOffered) {
		t.Fatalf("sandboxed turn: %v", err)
	}
	if len(conf.Starts()) != 0 || len(unconf.Starts()) != 1 {
		t.Fatalf("starts: %d confined, %d unconfined", len(conf.Starts()), len(unconf.Starts()))
	}
	opts, _, _, cfg = localSeam(t, config.MCPInstanceRun, false)
	if _, err := opts.List(ctx, "l", cfg, mcp.ListOptions{}); !errors.Is(err, mcp.ErrNotOffered) {
		t.Fatalf("run server, turn none: %v", err)
	}
}

// CS-11 line 18a through the daemon's seam: with the turn's own server
// self-test failed, BeginTurn runs it before the turn's listings, which it
// then governs: a sandboxed turn lists neither kind of server, and a turn
// recorded none lists an instance = "turn" server, unconfined and with no
// self-test of its own, and not an instance = "run" one.
func TestSeamTurnSelfTestGovernsTheTurnsListings(t *testing.T) {
	for _, instance := range []string{config.MCPInstanceTurn, config.MCPInstanceRun} {
		t.Run(instance, func(t *testing.T) {
			var tests atomic.Int32
			failing := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
				tests.Add(1)
				return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "failed"}}}
			}
			opts, conf, unconf, cfg := localSeamTurnTest(t, instance, true, failing)
			// The run's own listing at start belongs to no turn.
			startConf := len(conf.Starts())
			for _, turn := range []engine.MCPListTurn{{ID: "sandboxed"}, {ID: "none", None: true}} {
				before := tests.Load()
				opts.BeginTurn(t.Context(), turn, []config.MCPServer{cfg})
				ran := tests.Load() - before
				_, err := opts.List(engine.WithMCPListTurn(t.Context(), turn), "l", cfg, mcp.ListOptions{})
				offered := turn.None && instance == config.MCPInstanceTurn
				if offered != (err == nil) || (!offered && !errors.Is(err, mcp.ErrNotOffered)) {
					t.Fatalf("turn %+v: listing error %v, want offered %v", turn, err, offered)
				}
				if wantRan := !offered; (ran == 1) != wantRan || tests.Load()-before != ran {
					t.Fatalf("turn %+v: %d self-tests at BeginTurn, %d in all", turn, ran, tests.Load()-before)
				}
			}
			wantUnconf := 0
			if instance == config.MCPInstanceTurn {
				wantUnconf = 1
			}
			if len(conf.Starts()) != startConf || len(unconf.Starts()) != wantUnconf {
				t.Fatalf("starts: %d confined after the start's %d, %d unconfined", len(conf.Starts()), startConf, len(unconf.Starts()))
			}
		})
	}
}
