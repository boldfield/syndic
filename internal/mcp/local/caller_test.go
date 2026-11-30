package local

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
)

// pipelessBackend starts processes that have no protocol pipes, so a start
// leaves a process with no instance to serve it: the start's error is
// mcp.ErrNoServerPipes and the process is ended by the termination sequence.
type pipelessBackend struct{ *bridgeBackend }

func (s *pipelessBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	p, err := s.bridgeBackend.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	return bareProcess{p}, nil
}

func callerRequest(cfg config.MCPServer, owner string) CallRequest {
	return CallRequest{
		Server: "srv", Config: cfg, Tool: "alpha", Args: json.RawMessage(`{"q":"a"}`),
		Revision: mcp.CurrentRevision, TurnID: "t1", Participant: "alice", Owner: owner,
	}
}

func alphaServer() *mcptest.Server {
	return mcptest.New(mcptest.Config{
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls: map[string][]mcptest.Reply{"alpha": {mcptest.TextResult("one"), mcptest.TextResult("two")}},
	})
}

// A start that leaves a process which cannot be confirmed gone poisons the
// owner's slot: the next call for the same server and owner starts nothing,
// sends nothing, and the first instance's directories stay in place.
func TestCallerUnconfirmedStartBlocksLaterCalls(t *testing.T) {
	srv := alphaServer()
	cfg := stdioServer()
	l, b, store, _, _ := listerFixtureScripts(t, srv, map[string]config.MCPServer{"srv": cfg}, nil, nil,
		sandbox.FakeScript{Runtime: time.Hour, NeverConfirm: true})
	l.run.Backend = &pipelessBackend{b}
	l.instances = New(NewConfig(l.run))
	c := NewCaller(l)
	t.Cleanup(func() { _ = c.Stop() })

	first := c.Call(t.Context(), callerRequest(cfg, "turn:t1/alice"))
	if first.Sent || !errors.Is(first.Err, mcp.ErrContainmentUnverified) {
		t.Fatalf("first call = %+v", first)
	}
	starts := len(b.Starts())
	tmp := instanceDirs(t, l.run.TempRoot)
	if len(tmp) != 1 {
		t.Fatalf("temporary directories after the unconfirmed start = %v, want the instance's kept", tmp)
	}
	events := len(eventKinds(t, store))

	second := c.Call(t.Context(), callerRequest(cfg, "turn:t1/alice"))
	if second.Sent || !errors.Is(second.Err, ErrUnresolved) {
		t.Fatalf("second call = %+v, want ErrUnresolved", second)
	}
	if err := c.Open(t.Context(), callerRequest(cfg, "turn:t1/alice")); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("Open = %v, want ErrUnresolved", err)
	}
	if n := len(b.Starts()); n != starts {
		t.Fatalf("%d processes started, want no more than %d", n, starts)
	}
	if n := len(eventKinds(t, store)); n != events {
		t.Fatalf("the journal grew from %d to %d events", events, n)
	}
	if n := srv.Count("tools/call"); n != 0 {
		t.Fatalf("fixture received %d tools/call", n)
	}
	if kept := instanceDirs(t, l.run.TempRoot); len(kept) != 1 {
		t.Fatalf("temporary directories = %v, want the first instance's still in place", kept)
	}
}

// A scratch server whose overlay changes between two calls is served by two
// instances: the first is ended and its copy removed before the second starts
// on a fresh copy, and each reply carries the view of the instance that
// served it.
func TestCallerScratchOverlayChangeRestartsOnFreshCopy(t *testing.T) {
	srv := alphaServer()
	cfg := stdioServer()
	cfg.Workspace = config.MCPWorkspaceScratch
	l, b, _, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": cfg}, nil, nil)
	c := NewCaller(l)
	t.Cleanup(func() { _ = c.Stop() })

	overlay := "overlay-1"
	var copies []string
	src := &mcp.WorkspaceSource{
		Overlay: func() (string, error) { return overlay, nil },
		Build: func(dir string) (mcp.WorkspaceView, error) {
			copies = append(copies, dir)
			if err := os.WriteFile(filepath.Join(dir, "file"), []byte(overlay), 0o600); err != nil {
				return mcp.WorkspaceView{}, err
			}
			return mcp.WorkspaceView{SnapshotVersion: len(copies), OverlaySHA256: overlay, ModesSHA256: "modes"}, nil
		},
	}
	req := callerRequest(cfg, "turn:t1/alice")
	req.Workspace = src

	r1 := c.Call(t.Context(), req)
	if !r1.Sent || r1.Kind != mcp.CallResult || r1.View == nil || r1.View.OverlaySHA256 != "overlay-1" || r1.View.SnapshotVersion != 1 {
		t.Fatalf("first reply = %+v", r1)
	}
	// An unchanged overlay keeps the instance and its copy.
	if r := c.Call(t.Context(), req); !r.Sent || r.View == nil || r.View.OverlaySHA256 != "overlay-1" || len(b.Starts()) != 1 {
		t.Fatalf("unchanged overlay: reply %+v, %d starts", r, len(b.Starts()))
	}
	overlay = "overlay-2"
	r2 := c.Call(t.Context(), req)
	if !r2.Sent || r2.View == nil || r2.View.OverlaySHA256 != "overlay-2" || r2.View.SnapshotVersion != 2 {
		t.Fatalf("second reply = %+v", r2)
	}
	if len(b.Starts()) != 2 || terminated(b) != 1 {
		t.Fatalf("%d starts, %d ended; want 2 and the first ended", len(b.Starts()), terminated(b))
	}
	if len(copies) != 2 || copies[0] == copies[1] {
		t.Fatalf("copies = %v, want two distinct", copies)
	}
	if _, err := os.Stat(copies[0]); !os.IsNotExist(err) {
		t.Fatalf("the first copy %s was not removed: %v", copies[0], err)
	}
	if _, err := os.Stat(copies[1]); err != nil {
		t.Fatalf("the second copy: %v", err)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copies[1]); !os.IsNotExist(err) {
		t.Fatalf("the second copy was not removed at stop: %v", err)
	}
}

// terminated is how many distinct processes were signalled.
func terminated(b *bridgeBackend) int {
	seen := map[int]bool{}
	for _, tm := range b.Terminations() {
		seen[tm.Call] = true
	}
	return len(seen)
}

// instanceDirs are the instance temporary directories under root, not their
// supervisor locks.
func instanceDirs(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "mcp-instance-") {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs
}
