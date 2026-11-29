package local

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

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
