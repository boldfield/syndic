package contracttest

// The clauses on instances, state directories and the workspace copy (v9
// delta, section 6, "Instances", "State directories" and "The workspace
// copy"; section 11, "Local servers"), each under the real backend.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/mcp/wire"
)

// instanceClauses registers one subtest per clause.
func (h *harness) instanceClauses(t *testing.T) {
	t.Run("turn_instance_fresh_state_isolated", h.turnIsolation(mcp.StateFresh))
	t.Run("turn_instance_persistent_state_isolated", h.turnIsolation(mcp.StatePersistent))
	t.Run("persistent_dirs_per_workspace", h.workspaceDirs(false))
	t.Run("persistent_dirs_per_workspace_with_grant", h.workspaceDirs(true))
	t.Run("run_instance_shared", h.runShared)
	t.Run("locked_state_dir_not_started", h.lockedState)
	t.Run("listing_no_call_no_state", h.listingClause)
	t.Run("apply_instance", h.applyInstance)
	t.Run("workspace_overlay_restart", h.overlayRestart)
	t.Run("cancelled_call", h.cancelledCall)
}

// unresolved returns the journal's instances that have started and not
// ended.
func (h *harness) unresolved() []journal.MCPInstance {
	h.t.Helper()
	var got []journal.MCPInstance
	err := h.store.Tx(func(tx *journal.Tx) error {
		var err error
		got, err = tx.UnresolvedMCPInstances(serverName)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

// unresolvedByID returns the unresolved instance with the id, if any.
func (h *harness) unresolvedByID(id string) (journal.MCPInstance, bool) {
	h.t.Helper()
	for _, i := range h.unresolved() {
		if i.ID == id {
			return i, true
		}
	}
	return journal.MCPInstance{}, false
}

func (s *session) mustCall(tool string, args map[string]string, want string) {
	s.h.t.Helper()
	if got := s.call(tool, args); got != want {
		s.h.t.Fatalf("%s returned %q, want %q", tool, got, want)
	}
}

func (s *session) mustEnd() {
	s.h.t.Helper()
	if err := s.end(); err != nil {
		s.h.t.Fatal(err)
	}
}

// turnIsolation: with instance = "turn" a value the author's call stored in
// the server is absent from a reviewer's instance, whatever the state
// setting. The author's own next instance has it only under persistent
// state, which is the control: the value was stored.
func (h *harness) turnIsolation(state string) func(*testing.T) {
	return func(t *testing.T) {
		value := "author-value-" + state
		author := h.open(openOpts{state: state, participant: "author"})
		author.mustCall("store", map[string]string{"value": value}, "ok")
		author.mustCall("fetch", nil, "ok "+value)
		author.mustEnd()

		reviewer := h.open(openOpts{state: state, participant: "reviewer"})
		got := reviewer.call("fetch", nil)
		if strings.Contains(got, value) {
			t.Errorf("the author's value is in the reviewer's instance: %q", got)
		}
		wantDenied(t, "the reviewer's fetch", got)
		reviewer.mustEnd()

		again := h.open(openOpts{state: state, participant: "author"})
		got = again.call("fetch", nil)
		if state == mcp.StatePersistent {
			if got != "ok "+value {
				t.Errorf("the author's next instance lost its persistent state: %q", got)
			}
		} else {
			wantDenied(t, "the author's fetch from a fresh directory", got)
		}
		again.mustEnd()
	}
}

// workspaceDirs: conversations in two workspaces use two persistent
// directories for a turn instance, with and without the workspace grant.
func (h *harness) workspaceDirs(grant bool) func(*testing.T) {
	return func(t *testing.T) {
		copyDir := ""
		if grant {
			copyDir, _ = h.liveWorkspace("grant")
		}
		value := "workspace-a-value"
		a := h.open(openOpts{state: mcp.StatePersistent, wsHash: "ws-a", workspace: copyDir})
		a.mustCall("store", map[string]string{"value": value}, "ok")
		pathA, keyA := a.state.Path, a.state.Key
		a.mustEnd()

		b := h.open(openOpts{state: mcp.StatePersistent, wsHash: "ws-b", workspace: copyDir})
		if b.state.Path == pathA || b.state.Key == keyA {
			t.Errorf("two workspaces share the directory %s (keys %s, %s)", pathA, keyA, b.state.Key)
		}
		got := b.call("fetch", nil)
		if strings.Contains(got, value) {
			t.Errorf("workspace A's value is in workspace B's instance: %q", got)
		}
		wantDenied(t, "workspace B's fetch", got)
		b.mustEnd()

		a2 := h.open(openOpts{state: mcp.StatePersistent, wsHash: "ws-a", workspace: copyDir})
		if a2.state.Path != pathA {
			t.Errorf("workspace A's directory changed from %s to %s", pathA, a2.state.Path)
		}
		a2.mustCall("fetch", nil, "ok "+value)
		a2.mustEnd()
	}
}

// runShared: the run instance uses one directory and one process, shared
// across participants and workspaces, and the participants reply says the
// state directory is shared across workspaces.
func (h *harness) runShared(t *testing.T) {
	h.participantsReplySaysShared(t)
	instances := h.newInstances(nil)
	first := h.open(openOpts{kind: mcp.RunInstance, state: mcp.StatePersistent, participant: "author", wsHash: "ws-a", instances: instances})
	first.mustCall("store", map[string]string{"value": "run-value"}, "ok")

	// Another participant in another workspace reaches the same key, and so
	// the same directory, which the first instance holds.
	other := mcp.StateRequest{Server: serverName, Kind: mcp.RunInstance, State: mcp.StatePersistent, Participant: "reviewer", WorkspaceHash: "ws-b"}
	keyA, _ := mcp.StateKey(mcp.StateRequest{Server: serverName, Kind: mcp.RunInstance, Participant: "author", WorkspaceHash: "ws-a"})
	keyB, _ := mcp.StateKey(other)
	if keyA == "" || keyA != keyB {
		t.Errorf("run keys differ across participants and workspaces: %q, %q", keyA, keyB)
	}
	if _, err := h.dirs.Acquire(other); !errors.Is(err, mcp.ErrStateLocked) {
		t.Errorf("another participant's run directory is not the held one: %v", err)
	}

	// A second open for the server is served by the same process.
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	second, err := instances.Open(ctx, mcp.InstanceRequest{InstanceRecord: first.state.For(mcp.InstanceRecord{
		Server: serverName, Kind: mcp.RunInstance, TempDir: filepath.Clean(first.tmp),
	})})
	if err != nil {
		t.Fatal(err)
	}
	if second != first.inst {
		t.Error("a second open of the run instance started another process")
	}
	first.mustCall("fetch", nil, "ok run-value")
	path := first.state.Path
	first.mustEnd()

	// Released, the directory is the one every other key of the run reaches.
	d, err := h.dirs.Acquire(other)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Release() }()
	if d.Path != path {
		t.Errorf("the run directory is %s for one participant and %s for another", path, d.Path)
	}
}

// lockedState: a second instance on a locked persistent directory is not
// started. The second start is attempted through the caller that starts the
// instances of a run.
func (h *harness) lockedState(t *testing.T) {
	counting := &countingBackend{Backend: h.backend}
	c := newHarness(t, counting)
	first := c.open(openOpts{state: mcp.StatePersistent, participant: "author", wsHash: workspaceHash(callRoot)})
	req := mcp.StateRequest{Server: serverName, Kind: mcp.TurnInstance, State: mcp.StatePersistent, Participant: "author", WorkspaceHash: workspaceHash(callRoot)}
	// Another holder, as another engine process is, is excluded by the lock
	// on the directory itself.
	foreign := &mcp.StateDirs{Root: c.dirs.Root}
	if d, err := foreign.Acquire(req); !errors.Is(err, mcp.ErrStateLocked) {
		if err == nil {
			_ = d.Release()
		}
		t.Errorf("another holder took the lock: %v", err)
	}

	caller := local.NewCaller(c.lister(nil))
	defer func() { _ = caller.Stop() }()
	reply := caller.Call(context.Background(), c.callRequest("fetch", nil, "turn:t2/author", "author", mcp.StatePersistent))
	if reply.Kind != mcp.CallNotSent || !errors.Is(reply.Err, mcp.ErrStateLocked) {
		t.Errorf("a second instance on the locked directory: kind %v, error %v; want not sent, state locked", reply.Kind, reply.Err)
	}
	if n := counting.starts.Load(); n != 1 {
		t.Errorf("%d process(es) started, want only the first", n)
	}
	if got := c.unresolved(); len(got) != 1 || got[0].ID != first.inst.ID() {
		t.Errorf("unresolved instances %v, want only the first", got)
	}
	first.mustEnd()
	d, err := c.dirs.Acquire(req)
	if err != nil {
		t.Fatalf("the lock was not released with the instance: %v", err)
	}
	_ = d.Release()
}

// listingClause: a listing instance receives no call and leaves no state.
func (h *harness) listingClause(t *testing.T) {
	c := newHarness(t, h.backend)
	// What the server was sent, read from its standard error before the
	// instance ends.
	state, err := c.dirs.Acquire(mcp.StateRequest{Server: serverName, Kind: mcp.ListingInstance, State: mcp.StatePersistent})
	if err != nil {
		t.Fatal(err)
	}
	if state.Key != "" || strings.Contains(state.Path, string(filepath.Separator)+"persistent"+string(filepath.Separator)) {
		t.Errorf("a listing instance has the persistent directory %s", state.Path)
	}
	tmp := t.TempDir()
	req := mcp.InstanceRequest{InstanceRecord: state.For(mcp.InstanceRecord{
		Server: serverName, Kind: mcp.ListingInstance, Owner: "listing", TempDir: tmp,
	})}
	var id string
	saw, err := mcp.Offer(context.Background(), c.newInstances(nil), req, callLimit, func(ctx context.Context, inst *mcp.Instance) (string, error) {
		id = inst.ID()
		s := &wire.Stream{Messages: wire.NewLineReader(inst.Stdout(), wire.DefaultLimits())}
		if _, err := client.ListStdio(ctx, c.server.Protocol, inst.Stdin(), s, mcp.ListOptions{}); err != nil {
			return "", err
		}
		sink, ok := inst.Stderr().(*wire.StderrSink)
		if !ok {
			return "", errors.New("the instance's standard error is not the log sink")
		}
		for !strings.Contains(string(sink.Bytes()), sawPrefix+"tools/list") {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			time.Sleep(20 * time.Millisecond)
		}
		return string(sink.Bytes()), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(saw, sawPrefix+"tools/call") {
		t.Errorf("the listing instance was sent a call: %q", saw)
	}
	if _, open := c.unresolvedByID(id); open {
		t.Error("the listing instance is unresolved after the listing")
	}
	if err := state.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(state.Path); err == nil {
		t.Error("the listing instance's state directory remains")
	}

	// The lister of a run, end to end: nothing stays behind.
	if _, err := c.lister(nil).List(context.Background(), serverName, c.server, mcp.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"fresh", "persistent"} {
		if entries, _ := os.ReadDir(filepath.Join(c.root, "state", sub)); len(entries) != 0 {
			t.Errorf("a listing left %d entries in the %s state directories", len(entries), sub)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(c.root, "mcp-listing-*")); len(left) != 0 {
		t.Errorf("a listing left %v", left)
	}
	if got := c.unresolved(); len(got) != 0 {
		t.Errorf("unresolved instances after the listings: %v", got)
	}
}

// applyInstance: an apply instance is created for an apply under
// instance = "turn", has no workspace, and ends with the apply. It shares
// its author's persistent directory. The calls go through the caller the
// daemon sends them with.
func (h *harness) applyInstance(t *testing.T) {
	caller := local.NewCaller(h.lister(nil))
	defer func() { _ = caller.Stop() }()
	_, live := h.liveWorkspace("live-apply")
	source := &mcp.WorkspaceSource{
		Overlay: func() (string, error) { return "overlay", nil },
		Build: func(d string) (mcp.WorkspaceView, error) {
			return mcp.WorkspaceView{SnapshotVersion: 1, OverlaySHA256: "overlay"}, os.WriteFile(filepath.Join(d, "staged.txt"), []byte("staged"), 0o644)
		},
	}

	// The author's turn stages a value; its turn instance ends with the turn.
	turn := h.callRequest("store", map[string]string{"value": "staged-by-author"}, "turn:t1/author", "author", mcp.StatePersistent)
	turn.Config.Workspace = config.MCPWorkspaceScratch
	turn.Workspace = source
	if reply := caller.Call(context.Background(), turn); reply.Kind != mcp.CallResult {
		t.Fatalf("the author's call: %v %v", reply.Kind, reply.Err)
	}
	caller.EndTurn("t1")
	if got := h.unresolved(); len(got) != 0 {
		t.Fatalf("unresolved instances after the turn: %v", got)
	}

	apply := h.callRequest("fetch", nil, local.ApplyOwner("t1"), "apply", mcp.StatePersistent)
	apply.TurnID, apply.Author = "t1", "author"
	apply.Config.Workspace = config.MCPWorkspaceScratch
	apply.Workspace = source // an apply starts no workspace copy, whatever is given
	reply := caller.Call(context.Background(), apply)
	if reply.Kind != mcp.CallResult || reply.Rendered.Text != "ok staged-by-author" {
		t.Fatalf("the apply's call: %v %v %q", reply.Kind, reply.Err, reply.Rendered.Text)
	}
	running := h.unresolved()
	if len(running) != 1 {
		t.Fatalf("running instances during the apply: %v, want one", running)
	}
	if rec := running[0]; rec.Kind != mcp.ApplyInstance || rec.WorkspaceDir != "" {
		t.Errorf("apply instance journaled as kind %q with workspace %q", rec.Kind, rec.WorkspaceDir)
	}
	read := h.callRequest("read_path", map[string]string{"path": live}, local.ApplyOwner("t1"), "apply", mcp.StatePersistent)
	read.TurnID, read.Author = "t1", "author"
	wantDenied(t, "read of the live workspace", caller.Call(context.Background(), read).Rendered.Text)

	caller.EndApply("t1")
	if got := h.unresolved(); len(got) != 0 {
		t.Errorf("instances unresolved after the apply ended: %v", got)
	}
}

// callRoot is the workspace root the caller's requests are made for.
const callRoot = "/workspaces/a"

func workspaceHash(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:])
}

// callRequest is a call of tool to the fixture server with instance = "turn",
// as the daemon sends it.
func (h *harness) callRequest(tool string, args map[string]string, owner, participant, state string) local.CallRequest {
	h.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		h.t.Fatal(err)
	}
	if args == nil {
		raw = []byte("{}")
	}
	cfg := h.server
	cfg.Instance, cfg.State = config.MCPInstanceTurn, state
	return local.CallRequest{
		Server: serverName, Config: cfg, Tool: tool, Args: raw, Revision: client.LegacyRevision,
		TurnID: local.TurnOf(owner), Participant: participant, Owner: owner,
		WorkspaceRoot: callRoot,
	}
}

// participantsReplySaysShared reads the participants reply of an engine whose
// roster has the fixture as an instance = "run" server with persistent state.
func (h *harness) participantsReplySaysShared(t *testing.T) {
	t.Helper()
	roster := enginetest.RosterTOML + `
[mcp.` + serverName + `]
transport = "stdio"
command = "` + h.bin + `"
instance = "run"
state = "persistent"
[mcp.` + serverName + `.tools]
store = "effect"
`
	e := enginetest.New(t, roster, nil)
	st, err := e.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range st.MCPServers {
		if s.Name != serverName {
			continue
		}
		if !strings.Contains(s.SharedLine, "state directory is shared across workspaces") {
			t.Errorf("the participants reply's line is %q", s.SharedLine)
		}
		return
	}
	t.Errorf("the participants reply lists no server %q", serverName)
}

// overlayRestart: after the author stages a change, the next call to a
// workspace server is served by a new process on a new copy, whose recorded
// overlay_sha256 is the new one.
func (h *harness) overlayRestart(t *testing.T) {
	sum := func(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
	overlay := "overlay-one"
	dir := filepath.Join(h.root, "turn-copy")
	state, err := h.dirs.Acquire(mcp.StateRequest{Server: serverName, Kind: mcp.TurnInstance})
	if err != nil {
		t.Fatal(err)
	}
	tmp, err := os.MkdirTemp(h.root, "tmp-")
	if err != nil {
		t.Fatal(err)
	}
	w := &mcp.TurnWorkspace{
		Instances: h.newInstances(nil),
		Dir:       dir,
		Request: mcp.InstanceRequest{InstanceRecord: state.For(mcp.InstanceRecord{
			Server: serverName, Kind: mcp.TurnInstance, Owner: "turn:t1/author", TempDir: filepath.Clean(tmp),
		})},
		Source: mcp.WorkspaceSource{
			Overlay: func() (string, error) { return sum(overlay), nil },
			Build: func(d string) (mcp.WorkspaceView, error) {
				if err := os.RemoveAll(d); err != nil {
					return mcp.WorkspaceView{}, err
				}
				if err := os.MkdirAll(d, 0o755); err != nil {
					return mcp.WorkspaceView{}, err
				}
				err := os.WriteFile(filepath.Join(d, "staged.txt"), []byte(overlay), 0o644)
				return mcp.WorkspaceView{SnapshotVersion: 1, OverlaySHA256: sum(overlay), ModesSHA256: sum("modes")}, err
			},
		},
	}
	defer func() {
		_ = w.End()
		_ = state.Release()
	}()
	sessions := map[*mcp.Instance]*client.LegacyStdio{}
	type served struct {
		id   string
		view mcp.WorkspaceView
		text string
	}
	callOnce := func() served {
		t.Helper()
		var out served
		ctx, cancel := context.WithTimeout(context.Background(), callLimit)
		defer cancel()
		reply := w.Call(ctx, func(ctx context.Context, inst *mcp.Instance, view mcp.WorkspaceView) mcp.CallReply {
			sess := sessions[inst]
			if sess == nil {
				var err error
				if sess, err = h.handshake(ctx, inst); err != nil {
					t.Fatalf("initialize the fixture server: %v", err)
				}
				sessions[inst] = sess
			}
			out.id, out.view = inst.ID(), view
			out.text = (&session{h: h, sess: sess}).call("read_path", map[string]string{"path": filepath.Join(dir, "staged.txt")})
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true}
		})
		if reply.Kind != mcp.CallResult {
			t.Fatalf("the call was not served: %v %v", reply.Kind, reply.Err)
		}
		return out
	}

	one := callOnce()
	if one.view.OverlaySHA256 != sum("overlay-one") || one.text != "ok overlay-one" {
		t.Errorf("first call: view %+v, read %q", one.view, one.text)
	}
	if again := callOnce(); again.id != one.id {
		t.Error("a call on an unchanged overlay was served by another process")
	}

	overlay = "overlay-two" // the author stages a change
	two := callOnce()
	if two.id == one.id {
		t.Fatal("the call after the overlay changed was served by the old process")
	}
	if two.view.OverlaySHA256 != sum("overlay-two") {
		t.Errorf("recorded overlay_sha256 %s, want %s", two.view.OverlaySHA256, sum("overlay-two"))
	}
	if two.text != "ok overlay-two" {
		t.Errorf("the new process read %q from its copy", two.text)
	}
	if _, open := h.unresolvedByID(one.id); open {
		t.Error("the old instance was not ended before the new one started")
	}
	if _, open := h.unresolvedByID(two.id); !open {
		t.Error("the new instance is not in the journal as started")
	}
}

// cancelledCall: a call that is cancelled ends a turn instance, and leaves
// the run instance running.
func (h *harness) cancelledCall(t *testing.T) {
	cancelled := func(s *session) mcp.CallReply {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		reply := s.inst.Call(ctx, func(ctx context.Context) mcp.CallReply {
			return mcp.Call(ctx, client.LegacyStdioCall(s.sess), "sleep", nil, mcp.CallOptions{CancelTimeout: time.Second})
		})
		if reply.Kind != mcp.CallCancelled {
			t.Fatalf("the call was %v, not cancelled: %v", reply.Kind, reply.Err)
		}
		return reply
	}

	turn := h.start("", nil)
	cancelled(turn)
	if !turn.inst.Ended() {
		t.Error("a cancelled call left the turn instance running")
	}
	if _, open := h.unresolvedByID(turn.inst.ID()); open {
		t.Error("the turn instance is unresolved after its cancelled call")
	}
	if reply := turn.inst.Call(context.Background(), func(context.Context) mcp.CallReply { return mcp.CallReply{Kind: mcp.CallResult} }); reply.Kind != mcp.CallNotSent {
		t.Errorf("a later call on the ended instance was %v", reply.Kind)
	}
	turn.mustEnd()

	instances := h.newInstances(nil)
	run := h.open(openOpts{kind: mcp.RunInstance, instances: instances})
	cancelled(run)
	if run.inst.Ended() {
		t.Fatal("a cancelled call ended the run instance")
	}
	if _, open := h.unresolvedByID(run.inst.ID()); !open {
		t.Error("the run instance is not running after the cancelled call")
	}
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	next, err := instances.Open(ctx, mcp.InstanceRequest{InstanceRecord: run.state.For(mcp.InstanceRecord{
		Server: serverName, Kind: mcp.RunInstance, TempDir: filepath.Clean(run.tmp),
	})})
	if err != nil || next != run.inst {
		t.Errorf("the next open of the run instance: %v, same process %v", err, next == run.inst)
	}
	run.mustEnd()
}
