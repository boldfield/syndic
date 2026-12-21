package local

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
)

// bridgeBackend runs the fake backend and joins each server process's own
// ends to a fixture server on an in-memory pipe pair. With no fixture server
// the process reads and answers nothing: a write to its standard input is
// held until the instance ends.
type bridgeBackend struct {
	*sandbox.Fake
	srv *mcptest.Server
	// peer, when set and srv is nil, serves each process's own ends itself,
	// in a goroutine of its own: a peer the test scripts message by message
	// in place of the fixture server. It returns when in ends.
	peer func(call int, in io.Reader, out io.WriteCloser)
	t    *testing.T
	n    int
	// started, when set, is told of each process once it has started.
	started func(call int)
}

func (b *bridgeBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	call := b.n
	b.n++
	p, err := b.Fake.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	if spec.Lock != "" {
		// The supervisor creates its lock file and leaves it on a clean exit.
		if err := os.WriteFile(spec.Lock, nil, 0o600); err != nil {
			return nil, err
		}
	}
	if b.srv != nil {
		conn := b.srv.Stdio(b.t)
		sp := b.Server(call)
		go func() { _, _ = io.Copy(conn.W, sp.ServerIn()) }()
		go func() { _, _ = io.Copy(sp.ServerOut(), conn.R) }()
	} else if b.peer != nil {
		sp := b.Server(call)
		go b.peer(call, sp.ServerIn(), sp.ServerOut())
	}
	if b.started != nil {
		b.started(call)
	}
	return p, nil
}

type mapSecrets map[string]string

func (m mapSecrets) Resolve(ref config.SecretRef) (string, error) {
	v, ok := m[ref.Name]
	if !ok {
		return "", fmt.Errorf("secret %s not found", ref)
	}
	return v, nil
}

func listerFixture(t *testing.T, srv *mcptest.Server, servers map[string]config.MCPServer, secrets config.SecretResolver, off func() string) (*Lister, *bridgeBackend, *journal.Store, *sandbox.Gate, *mcp.ScrubList) {
	t.Helper()
	return listerFixtureScripts(t, srv, servers, secrets, off, longRunning, longRunning, longRunning)
}

func listerFixtureScripts(t *testing.T, srv *mcptest.Server, servers map[string]config.MCPServer, secrets config.SecretResolver, off func() string, scripts ...sandbox.FakeScript) (*Lister, *bridgeBackend, *journal.Store, *sandbox.Gate, *mcp.ScrubList) {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := journal.NewStore(db)
	b := &bridgeBackend{Fake: sandbox.NewFake(sandbox.Required(false), scripts...), srv: srv, t: t}
	gate := &sandbox.Gate{}
	scrub := mcp.NewScrubList()
	l := NewLister(RunConfig{
		Launcher:  &Launcher{Servers: servers, Path: "/usr/bin", System: sandbox.SystemLocations{Path: []string{"/usr/bin"}}, Secrets: secrets, Scrub: scrub},
		Backend:   b,
		Sequence:  sandbox.Sequence{KillGrace: 20 * time.Millisecond, CleanupDeadline: 100 * time.Millisecond},
		Gate:      gate,
		Journal:   store,
		StateRoot: t.TempDir(),
		TempRoot:  t.TempDir(),
		Off:       off,
	})
	return l, b, store, gate, scrub
}

func stdioServer() config.MCPServer {
	return config.MCPServer{Transport: "stdio", Command: "srv", Args: []string{"--a", "b"}}
}

func TestListerListsUnderEachRevision(t *testing.T) {
	for _, rev := range []string{mcptest.Current, mcptest.Legacy} {
		t.Run(rev, func(t *testing.T) {
			srv := mcptest.New(mcptest.Config{Revisions: []string{rev}, Tools: []json.RawMessage{mcptest.NewTool("a", "d"), mcptest.NewTool("b", "d")}, PageSize: 1})
			l, b, store, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": stdioServer()}, nil, nil)
			got, err := l.List(t.Context(), "srv", stdioServer(), mcp.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Revision != rev || len(got.Listing.Tools) != 2 {
				t.Fatalf("got %q with %d tools", got.Revision, len(got.Listing.Tools))
			}
			if srv.Called("tools/call") {
				t.Fatal("a listing instance received a tool call")
			}
			kinds := eventKinds(t, store)
			if len(kinds) != 2 || kinds[0] != "mcp_instance_started" || kinds[1] != "mcp_instance_ended" {
				t.Fatalf("events = %v", kinds)
			}
			if u := unresolved(t, store); len(u) != 0 {
				t.Fatalf("unresolved = %+v", u)
			}
			spec := b.Starts()[0]
			if strings.Join(spec.Argv, " ") != "srv --a b" || !spec.ServerPipes || spec.Proxy != nil {
				t.Fatalf("spec = %+v", spec)
			}
		})
	}
}

// A listing instance that ended cleanly leaves nothing in the temporary root,
// its supervisor lock included.
func TestListerEndedInstanceLeavesNoLock(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Current}, Tools: []json.RawMessage{mcptest.NewTool("a", "d")}})
	l, _, _, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": stdioServer()}, nil, nil)
	if _, err := l.List(t.Context(), "srv", stdioServer(), mcp.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(l.run.TempRoot)
	if err != nil || len(left) != 0 {
		t.Fatalf("temporary root holds %v (err %v)", left, err)
	}
}

func TestLauncherEnvironmentAndScrub(t *testing.T) {
	cfg := stdioServer()
	cfg.Env = map[string]config.SecretRef{"API_KEY": {Source: "env", Name: "k"}}
	scrub := mcp.NewScrubList()
	ln := &Launcher{Servers: map[string]config.MCPServer{"srv": cfg}, Path: "/usr/bin", Secrets: mapSecrets{"k": "s3cret-value"}, Scrub: scrub}
	got, err := ln.Launch(mcp.InstanceRequest{InstanceRecord: mcp.InstanceRecord{Server: "srv", Kind: mcp.ListingInstance, StateDir: "/st", TempDir: "/tmp/x"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"API_KEY=s3cret-value", "HOME=/st", "LANG=C.UTF-8", "PATH=/usr/bin", "TERM=dumb", "TMPDIR=/tmp/x"}
	if strings.Join(got.Spec.Env, "\n") != strings.Join(want, "\n") {
		t.Fatalf("env = %v", got.Spec.Env)
	}
	if out, n := scrub.Scrub("x s3cret-value y"); n != 1 || strings.Contains(out, "s3cret") {
		t.Fatalf("scrub = %q, %d", out, n)
	}
	if got.Spec.ScratchDir != "/st" || got.Spec.Proxy != nil || got.End != nil {
		t.Fatalf("spec = %+v", got.Spec)
	}
}

func TestLauncherNetworkNeedsProxy(t *testing.T) {
	cfg := stdioServer()
	cfg.NetworkAllow = []string{"example.com"}
	ln := &Launcher{Servers: map[string]config.MCPServer{"srv": cfg}, Path: "/usr/bin"}
	req := mcp.InstanceRequest{InstanceRecord: mcp.InstanceRecord{Server: "srv", Kind: mcp.ListingInstance, StateDir: "/st", TempDir: "/t"}}
	if _, err := ln.Launch(req); err == nil {
		t.Fatal("a network list with no proxy was launched")
	}
	ended := false
	ln.Proxy = func(r mcp.InstanceRequest, p []string) (ProxyListener, error) {
		return ProxyListener{Listener: sandbox.Listener{Network: "tcp", Address: "127.0.0.1:9"}, URL: "http://u:p@127.0.0.1:9", End: func() { ended = true }}, nil
	}
	got, err := ln.Launch(req)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got.Spec.Env, "\n")
	if got.Spec.Proxy == nil || !strings.Contains(joined, "HTTPS_PROXY=http://u:p@127.0.0.1:9") {
		t.Fatalf("spec = %+v", got.Spec)
	}
	got.End()
	if !ended {
		t.Fatal("End did not reach the proxy")
	}
}

func TestListerOffReasonsStartNothing(t *testing.T) {
	srv := mcptest.New(mcptest.Config{})
	t.Run("off", func(t *testing.T) {
		l, b, store, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": stdioServer()}, nil, func() string { return "sandbox_unsupported:x" })
		_, err := l.List(t.Context(), "srv", stdioServer(), mcp.ListOptions{})
		if !errors.Is(err, mcp.ErrNotOffered) || !strings.Contains(err.Error(), "sandbox_unsupported:x") {
			t.Fatalf("err = %v", err)
		}
		if len(b.Starts()) != 0 || len(eventKinds(t, store)) != 0 {
			t.Fatal("something started")
		}
	})
	t.Run("gate", func(t *testing.T) {
		l, b, store, gate, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": stdioServer()}, nil, nil)
		gate.Close("test")
		_, err := l.List(t.Context(), "srv", stdioServer(), mcp.ListOptions{})
		if !errors.Is(err, sandbox.ErrGateClosed) || !errors.Is(err, mcp.ErrNotOffered) {
			t.Fatalf("err = %v", err)
		}
		if len(b.Starts()) != 0 || len(eventKinds(t, store)) != 0 {
			t.Fatal("something started")
		}
	})
}

func TestListerTimeoutEndsInstance(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Discover: &mcptest.Reply{Silent: true}, Initialize: &mcptest.Reply{Silent: true}})
	l, _, store, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": stdioServer()}, nil, nil)
	one := 1
	cfg := stdioServer()
	cfg.TimeoutS = &one
	start := time.Now()
	_, err := l.List(t.Context(), "srv", cfg, mcp.ListOptions{})
	if !errors.Is(err, mcp.ErrNotOffered) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not stop at the timeout")
	}
	kinds := eventKinds(t, store)
	if len(kinds) != 2 || kinds[1] != "mcp_instance_ended" {
		t.Fatalf("events = %v", kinds)
	}
}

// A legacy server that does not answer server/discover is sent initialize
// and listed within its timeout (v9 delta, section 3).
func TestListerSilentDiscoveryIsLegacy(t *testing.T) {
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}, Discover: &mcptest.Reply{Silent: true}, Tools: []json.RawMessage{mcptest.NewTool("a", "d")}})
	l, _, _, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": stdioServer()}, nil, nil)
	two := 2
	cfg := stdioServer()
	cfg.TimeoutS = &two
	got, err := l.List(t.Context(), "srv", cfg, mcp.ListOptions{})
	if err != nil {
		t.Fatalf("err = %v; methods = %v", err, srv.Methods())
	}
	if got.Revision != mcptest.Legacy || len(got.Listing.Tools) != 1 {
		t.Fatalf("got %q with %d tools", got.Revision, len(got.Listing.Tools))
	}
	if !slices.Contains(srv.Methods(), "initialize") {
		t.Fatalf("methods = %v", srv.Methods())
	}
}

func TestLauncherWorkspaceIsReadOnlyAndBaseUntouched(t *testing.T) {
	base := sandbox.SystemLocations{Path: []string{"/usr/bin"}, ReadOnlyPaths: []string{"/usr", "/lib"}}
	ln := &Launcher{Servers: map[string]config.MCPServer{"srv": stdioServer()}, Path: "/usr/bin", System: base}
	got, err := ln.Launch(mcp.InstanceRequest{InstanceRecord: mcp.InstanceRecord{Server: "srv", Kind: mcp.ListingInstance, StateDir: "/st", TempDir: "/tmp/x", WorkspaceDir: "/ws"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Spec.System.ReadOnlyPaths, "/ws") || !slices.Contains(got.Spec.System.ReadOnlyPaths, "/usr") {
		t.Fatalf("read-only = %v", got.Spec.System.ReadOnlyPaths)
	}
	if len(base.ReadOnlyPaths) != 2 || slices.Contains(ln.System.ReadOnlyPaths, "/ws") {
		t.Fatalf("base mutated: %v", ln.System.ReadOnlyPaths)
	}
}

func TestListerScrubsListingError(t *testing.T) {
	const secret = "reviewer-secret-value"
	cfg := stdioServer()
	cfg.Env = map[string]config.SecretRef{"API_KEY": {Source: "env", Name: "k"}}
	for name, script := range map[string]sandbox.FakeScript{
		"ended":       longRunning,
		"unconfirmed": {Runtime: time.Hour, NeverConfirm: true},
	} {
		t.Run(name, func(t *testing.T) {
			rep := mcptest.ErrorReply(-32000, secret)
			srv := mcptest.New(mcptest.Config{List: &rep})
			l, _, store, _, _ := listerFixtureScripts(t, srv, map[string]config.MCPServer{"srv": cfg}, mapSecrets{"k": secret}, nil, script)
			_, err := l.List(t.Context(), "srv", cfg, mcp.ListOptions{})
			if err == nil || strings.Contains(err.Error(), secret) || !errors.Is(err, mcp.ErrNotOffered) {
				t.Fatalf("err = %v", err)
			}
			if name == "unconfirmed" && !errors.Is(err, mcp.ErrContainmentUnverified) {
				t.Fatalf("err = %v, want containment unverified", err)
			}
			evs, err := store.EventsSince(0, 1000)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range evs {
				if strings.Contains(string(e.Data), secret) {
					t.Fatalf("journal row %s carries the secret: %s", e.Kind, e.Data)
				}
			}
		})
	}
}

// Discovery is given half the listing budget. A server whose discovery
// answer arrives after that is taken for legacy and sent initialize; its late
// answer, carrying discovery's id, is discarded and never mistaken for the
// initialize result, and the listing completes under the legacy revision.
func TestListerLateDiscoveryReplyIsNotMistakenForInitialize(t *testing.T) {
	// With timeout_s = 2 discovery waits one second; this answer, a complete
	// discovery result naming the current revision, arrives after that.
	late := mcptest.Reply{Delay: 1300 * time.Millisecond, Result: map[string]any{
		"supportedVersions": []string{mcptest.Current},
		"capabilities":      map[string]any{"tools": map[string]any{}},
		"serverInfo":        map[string]any{"name": "late", "version": "1"},
		"resultType":        "complete",
		"ttlMs":             0,
		"cacheScope":        "none",
	}}
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}, Discover: &late, Tools: []json.RawMessage{mcptest.NewTool("a", "d")}})
	l, _, _, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": stdioServer()}, nil, nil)
	cfg := stdioServer()
	two := 2
	cfg.TimeoutS = &two
	got, err := l.List(t.Context(), "srv", cfg, mcp.ListOptions{})
	if err != nil {
		t.Fatalf("err = %v; methods = %v", err, srv.Methods())
	}
	if got.Revision != mcptest.Legacy || len(got.Listing.Tools) != 1 {
		t.Fatalf("got %q with %d tools", got.Revision, len(got.Listing.Tools))
	}
	if !slices.Contains(srv.Methods(), "initialize") {
		t.Fatalf("methods = %v", srv.Methods())
	}
}

// The proxy credential reaches the server through the proxy variables. A
// server that echoes it, as the password the URL carries or as the Basic
// token a client derives from it, has every form scrubbed from the listing
// error and from the journal: the forms are listed before the server starts.
func TestListerScrubsProxyCredentialFromListingError(t *testing.T) {
	const password = "proxy-password-value"
	basic := base64.StdEncoding.EncodeToString([]byte("syndic:" + password))
	cfg := stdioServer()
	cfg.NetworkAllow = []string{"example.com"}
	for name, named := range map[string]bool{"named forms": true, "url only": false} {
		t.Run(name, func(t *testing.T) {
			echo := "proxy said " + password
			if named {
				echo += " and " + basic
			}
			rep := mcptest.ErrorReply(-32000, echo)
			srv := mcptest.New(mcptest.Config{List: &rep})
			l, b, store, _, scrub := listerFixture(t, srv, map[string]config.MCPServer{"srv": cfg}, nil, nil)
			px := ProxyListener{Listener: sandbox.Listener{Network: "tcp", Address: "127.0.0.1:9"}, URL: "http://syndic:" + password + "@127.0.0.1:9", End: func() {}}
			if named {
				px.Secrets = []string{password, basic}
			}
			l.run.Launcher.Proxy = func(mcp.InstanceRequest, []string) (ProxyListener, error) { return px, nil }
			_, err := l.List(t.Context(), "srv", cfg, mcp.ListOptions{})
			if err == nil || !errors.Is(err, mcp.ErrNotOffered) {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), password) || strings.Contains(err.Error(), basic) {
				t.Fatalf("listing error carries the proxy credential: %v", err)
			}
			if _, n := scrub.Scrub(password); n != 1 {
				t.Fatal("the proxy password is not on the scrub list")
			}
			if _, n := scrub.Scrub(basic); named && n != 1 {
				t.Fatal("the Basic token is not on the scrub list")
			}
			starts := b.Starts()
			if len(starts) != 1 || !strings.Contains(strings.Join(starts[0].Env, "\n"), "HTTPS_PROXY=http://syndic:"+password+"@127.0.0.1:9") {
				t.Fatalf("starts = %+v", starts)
			}
			evs, err := store.EventsSince(0, 1000)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range evs {
				if strings.Contains(string(e.Data), password) || strings.Contains(string(e.Data), basic) {
					t.Fatalf("journal row %s carries the proxy credential: %s", e.Kind, e.Data)
				}
			}
		})
	}
}

// proxySecrets lists the password a proxy URL carries in both the decoded
// form and the escaped form that stands in the URL, with whatever the proxy
// names.
func TestProxySecretsFromURL(t *testing.T) {
	got := proxySecrets(ProxyListener{URL: "http://syndic:p%40ss%2Fword@127.0.0.1:9", Secrets: []string{"named"}})
	for _, want := range []string{"named", "p@ss/word", "p%40ss%2Fword"} {
		if !slices.Contains(got, want) {
			t.Fatalf("secrets = %q, want %q", got, want)
		}
	}
	if got := proxySecrets(ProxyListener{URL: "http://127.0.0.1:9"}); len(got) != 0 {
		t.Fatalf("secrets of a URL with no credential = %q", got)
	}
}

// namedBackend reports a backend name other than the fake's.
type namedBackend struct {
	sandbox.Backend
	name string
}

func (b namedBackend) Name() string { return b.name }

// v26 delta, section 10, line 19 and M9: under the unsandboxed backend the
// policy hash is the unconfined document's; under a confined one it is the
// confined document's, which is unchanged.
func TestListerPolicyHashByBackend(t *testing.T) {
	l, _, _, _, _ := listerFixture(t, mcptest.New(mcptest.Config{}), map[string]config.MCPServer{"srv": stdioServer()}, nil, nil)
	confined, err := l.PolicyHash(stdioServer())
	if err != nil {
		t.Fatal(err)
	}
	want := func(confined bool) string {
		_, h, err := sandbox.ServerPolicyDocument(sandbox.ServerConfig{
			System: l.run.Launcher.System, StateDir: "state", TempDir: "tmp",
		}, confined)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if confined != want(true) {
		t.Errorf("confined hash %s", confined)
	}
	l.run.Backend = namedBackend{Backend: l.run.Backend, name: sandbox.NoneName}
	unconfined, err := l.PolicyHash(stdioServer())
	if err != nil {
		t.Fatal(err)
	}
	if unconfined != want(false) || unconfined == confined {
		t.Errorf("unconfined hash %s, confined %s", unconfined, confined)
	}
}
