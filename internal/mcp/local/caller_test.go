package local

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	if _, err := c.Open(t.Context(), callerRequest(cfg, "turn:t1/alice")); !errors.Is(err, ErrUnresolved) {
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
// on a fresh copy, and each opened call names the view of the instance that
// serves it.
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

	call := func() (*mcp.WorkspaceView, mcp.CallReply) {
		t.Helper()
		o, err := c.Open(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return o.View(), o.Call(t.Context())
	}
	v1, r1 := call()
	if !r1.Sent || r1.Kind != mcp.CallResult || v1 == nil || v1.OverlaySHA256 != "overlay-1" || v1.SnapshotVersion != 1 {
		t.Fatalf("first call = %+v, %+v", v1, r1)
	}
	// An unchanged overlay keeps the instance and its copy.
	if v, r := call(); !r.Sent || v == nil || v.OverlaySHA256 != "overlay-1" || len(b.Starts()) != 1 {
		t.Fatalf("unchanged overlay: %+v, %+v, %d starts", v, r, len(b.Starts()))
	}
	overlay = "overlay-2"
	v2, r2 := call()
	if !r2.Sent || v2 == nil || v2.OverlaySHA256 != "overlay-2" || v2.SnapshotVersion != 2 {
		t.Fatalf("second call = %+v, %+v", v2, r2)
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

// The instance Open chose serves the call: an overlay that moves between
// Open and the send restarts nothing, and the view Open named is the one the
// call is served under. The next Open compares again.
func TestCallerOpenedCallIsServedByTheChosenInstance(t *testing.T) {
	srv := alphaServer()
	cfg := stdioServer()
	cfg.Workspace = config.MCPWorkspaceScratch
	l, b, _, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": cfg}, nil, nil)
	c := NewCaller(l)
	t.Cleanup(func() { _ = c.Stop() })

	overlay, builds := "overlay-1", 0
	req := callerRequest(cfg, "turn:t1/alice")
	req.Workspace = &mcp.WorkspaceSource{
		Overlay: func() (string, error) { return overlay, nil },
		Build: func(string) (mcp.WorkspaceView, error) {
			builds++
			return mcp.WorkspaceView{SnapshotVersion: builds, OverlaySHA256: overlay, ModesSHA256: "modes"}, nil
		},
	}
	o, err := c.Open(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	overlay = "overlay-2"
	if r := o.Call(t.Context()); !r.Sent || r.Kind != mcp.CallResult {
		t.Fatalf("reply = %+v", r)
	}
	if v := o.View(); v == nil || v.OverlaySHA256 != "overlay-1" || len(b.Starts()) != 1 || terminated(b) != 0 {
		t.Fatalf("view %+v, %d starts, %d ended; want the first instance's, unrestarted", v, len(b.Starts()), terminated(b))
	}
	o2, err := c.Open(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer o2.Release()
	if v := o2.View(); v == nil || v.OverlaySHA256 != "overlay-2" || len(b.Starts()) != 2 || terminated(b) != 1 {
		t.Fatalf("view %+v, %d starts, %d ended; want a restart on the new overlay", v, len(b.Starts()), terminated(b))
	}
}

// An opened call holds the owner's instance: another Open of the owner waits
// for its release, a released one sends nothing, and a turn that ends
// between Open and the send leaves the call unsent and ends the instance.
func TestCallerOpenedHoldsTheOwnersInstance(t *testing.T) {
	srv := alphaServer()
	cfg := stdioServer()
	l, b, _, _, _ := listerFixture(t, srv, map[string]config.MCPServer{"srv": cfg}, nil, nil)
	c := NewCaller(l)
	t.Cleanup(func() { _ = c.Stop() })
	req := callerRequest(cfg, "turn:t1/alice")

	o, err := c.Open(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	if _, err := c.Open(short, req); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second Open while the first is held = %v", err)
	}
	cancel()
	o.Release()
	if r := o.Call(t.Context()); r.Sent || r.Kind != mcp.CallNotSent {
		t.Fatalf("call after release = %+v", r)
	}

	o, err = c.Open(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { c.EndTurn("t1"); close(ended) }()
	deadline := time.Now().Add(5 * time.Second)
	for c.live("t1") == nil {
		if time.Now().After(deadline) {
			t.Fatal("the turn was never marked ended")
		}
		time.Sleep(time.Millisecond)
	}
	if r := o.Call(t.Context()); r.Sent || !errors.Is(r.Err, ErrTurnEnded) {
		t.Fatalf("call after the turn ended = %+v", r)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("EndTurn did not return")
	}
	if n := srv.Count("tools/call"); n != 0 {
		t.Fatalf("fixture received %d tools/call", n)
	}
	if len(b.Starts()) != 1 || terminated(b) != 1 {
		t.Fatalf("%d starts, %d ended; want the one instance ended with its turn", len(b.Starts()), terminated(b))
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

// A Stop that arrives while EndTurn is still ending a turn instance waits for
// it: the process, which ignores SIGTERM, has been sent SIGKILL and its
// directories removed before Stop returns.
func TestCallerStopWaitsForATurnInstanceBeingEnded(t *testing.T) {
	srv := alphaServer()
	cfg := stdioServer()
	l, b, _, _, _ := listerFixtureScripts(t, srv, map[string]config.MCPServer{"srv": cfg}, nil, nil,
		sandbox.FakeScript{Runtime: time.Hour, IgnoreTerm: true})
	c := NewCaller(l)

	if r := c.Call(t.Context(), callerRequest(cfg, "turn:t1/alice")); !r.Sent || r.Kind != mcp.CallResult {
		t.Fatalf("reply = %+v", r)
	}
	ended := make(chan struct{})
	go func() { c.EndTurn("t1"); close(ended) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(b.Terminations()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("EndTurn never signalled the instance")
		}
		time.Sleep(time.Millisecond)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	killed := false
	for _, tm := range b.Terminations() {
		if tm.Call == 0 && tm.Signal == syscall.SIGKILL {
			killed = true
		}
	}
	if !killed {
		t.Fatalf("Stop returned before the turn instance was killed; terminations %+v", b.Terminations())
	}
	if dirs := instanceDirs(t, l.run.TempRoot); len(dirs) != 0 {
		t.Fatalf("temporary directories after Stop = %v, want none", dirs)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("EndTurn did not return")
	}
}
