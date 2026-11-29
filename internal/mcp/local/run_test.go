package local

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
)

func TestHasServers(t *testing.T) {
	if HasServers(nil) || HasServers(&config.Roster{}) {
		t.Fatal("a roster with no mcp table has local servers")
	}
	remote := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{"h": {Transport: "http"}}}}
	if HasServers(remote) {
		t.Fatal("an http-only roster has local servers")
	}
	mixed := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{"h": {Transport: "http"}, "l": {Transport: "stdio", Command: "srv"}}}}
	if !HasServers(mixed) {
		t.Fatal("a roster with a stdio server has none")
	}
}

func runOptions(t *testing.T, backend sandbox.Backend, selfTest func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult) RunOptions {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	roster := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{"l": {Transport: "stdio", Command: "srv"}}}}
	return RunOptions{
		Roster:      roster,
		Backend:     backend,
		RunSelfTest: selfTest,
		Gate:        &sandbox.Gate{},
		Journal:     journal.NewStore(db),
		StateDir:    t.TempDir(),
		TempRoot:    t.TempDir(),
		Notice:      func(string) {},
	}
}

// A context that ends during the self-test interrupts the build: the error
// is the context's, not a failed self-test, so the caller keeps nothing.
func TestNewRunInterruptedSelfTestIsAnError(t *testing.T) {
	ctxAware := func(ctx context.Context, _ sandbox.Backend, _ sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		if ctx.Err() != nil {
			return sandbox.SelfTestResult{Checks: []sandbox.CheckResult{{Check: sandbox.CheckReadState, Ran: true, Detail: "cancelled"}}}
		}
		return sandbox.SelfTestResult{}
	}
	o := runOptions(t, sandbox.NewFake(sandbox.Required(false)), ctxAware)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	l, err := NewRun(stopped, o)
	if l != nil || !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), OffSelfTest) {
		t.Fatalf("lister %v, err %v", l, err)
	}
}

// An unsupported backend leaves local servers unoffered with the named
// reason, and the self-test does not run against it.
func TestNewRunUnsupportedBackendRunsNoSelfTest(t *testing.T) {
	runs := 0
	counting := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		runs++
		return sandbox.SelfTestResult{}
	}
	fake := sandbox.NewFake(0)
	fake.SetCapabilities(0, "kernel too old")
	l, err := NewRun(t.Context(), runOptions(t, fake, counting))
	if err != nil {
		t.Fatal(err)
	}
	if runs != 0 {
		t.Fatalf("self-test ran %d times", runs)
	}
	_, err = l.List(t.Context(), "l", config.MCPServer{Transport: "stdio", Command: "srv"}, mcp.ListOptions{})
	if !errors.Is(err, mcp.ErrNotOffered) || !strings.Contains(err.Error(), OffUnsupported+":fake:kernel too old") {
		t.Fatalf("err = %v", err)
	}
	if len(fake.Starts()) != 0 {
		t.Fatal("a process started")
	}
}

// With no backend and none to build, local servers are unoffered with the
// named reason and nothing panics.
func TestNewRunNoBackend(t *testing.T) {
	o := runOptions(t, nil, nil)
	o.NewBackend = func(context.Context, sandbox.Supervisor, sandbox.SystemLocations) sandbox.Backend { return nil }
	l, err := NewRun(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.List(t.Context(), "l", config.MCPServer{Transport: "stdio", Command: "srv"}, mcp.ListOptions{})
	if !errors.Is(err, mcp.ErrNotOffered) || !strings.Contains(err.Error(), OffNoBackend) {
		t.Fatalf("err = %v", err)
	}
}

// The proxy NewRun opens for an instance puts its credential on the run's
// scrub list before the instance starts: the password the proxy variables
// carry and the Basic token a client derives from it.
func TestNewRunProxyCredentialIsScrubbed(t *testing.T) {
	passing := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		return sandbox.SelfTestResult{}
	}
	o := runOptions(t, sandbox.NewFake(sandbox.Required(true), sandbox.FakeScript{Runtime: time.Hour}), passing)
	o.Roster.MCP.Servers["l"] = config.MCPServer{Transport: "stdio", Command: "srv", NetworkAllow: []string{"example.com"}}
	l, err := NewRun(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	launcher := l.run.Launcher
	req := mcp.InstanceRequest{ID: "i1", InstanceRecord: mcp.InstanceRecord{Server: "l", Kind: mcp.ListingInstance, StateDir: t.TempDir(), TempDir: t.TempDir()}}
	got, err := launcher.Launch(req)
	if err != nil {
		t.Fatal(err)
	}
	defer got.End()
	var proxyURL string
	for _, kv := range got.Spec.Env {
		if v, ok := strings.CutPrefix(kv, "HTTPS_PROXY="); ok {
			proxyURL = v
		}
	}
	u, err := url.Parse(proxyURL)
	if err != nil || u.User == nil {
		t.Fatalf("HTTPS_PROXY = %q (%v)", proxyURL, err)
	}
	password, ok := u.User.Password()
	if !ok || password == "" {
		t.Fatalf("proxy URL %q carries no password", proxyURL)
	}
	basic := base64.StdEncoding.EncodeToString([]byte(u.User.Username() + ":" + password))
	for _, form := range []string{password, basic} {
		if _, n := launcher.Scrub.Scrub("echo " + form); n != 1 {
			t.Fatalf("credential form %q is not on the scrub list", form)
		}
	}
}
