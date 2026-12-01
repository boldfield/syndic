package contracttest

// The clauses on instances, state directories and the workspace copy (v9
// delta, section 6, "Instances", "State directories", "The workspace copy"
// and "Cancelling a call"; section 11, "Local servers"). Each drives the run's
// real caller of local servers, local.Caller, over the backend under test, so
// the instance a call is served by is the one the engine's seam would choose,
// start and end for the same request. Which process served a call, and on
// which directories, is read from the journal's instance records and from
// what the fixture itself sees.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
)

// runInstances runs the subtests of the instance and state clauses, one per
// acceptance line, with the lines that name two settings split in two.
func (h *harness) runInstances(t *testing.T) {
	t.Run("turn_instance_isolated_fresh", func(t *testing.T) { h.turnIsolated(t, config.MCPStateFresh) })
	t.Run("turn_instance_isolated_persistent", func(t *testing.T) { h.turnIsolated(t, config.MCPStatePersistent) })
	t.Run("two_workspaces_two_directories", func(t *testing.T) { h.twoWorkspaces(t, config.MCPWorkspaceNone) })
	t.Run("two_workspaces_two_directories_scratch", func(t *testing.T) { h.twoWorkspaces(t, config.MCPWorkspaceScratch) })
	t.Run("run_instance_shared", h.runShared)
	t.Run("locked_state_dir_not_started", h.lockedState)
	t.Run("listing_instance_no_call_no_state", h.listingInstance)
	t.Run("apply_instance", h.applyInstance)
	t.Run("overlay_change_restarts", h.overlayRestart)
	t.Run("cancelled_call_ends_turn_instance", func(t *testing.T) { h.cancelledCall(t, config.MCPInstanceTurn) })
	t.Run("cancelled_call_leaves_run_instance", func(t *testing.T) { h.cancelledCall(t, config.MCPInstanceRun) })
}

// recordingBackend counts the processes started through it and keeps what
// the engine wrote to each one's standard input, so a test can tell which
// requests a process was sent.
type recordingBackend struct {
	sandbox.Backend
	starts atomic.Int32

	mu    sync.Mutex
	input []*strings.Builder
}

func (b *recordingBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	b.starts.Add(1)
	p, err := b.Backend.Start(ctx, spec)
	if err != nil {
		return p, err
	}
	sp, ok := p.(local.Process)
	if !ok {
		return p, nil
	}
	in := &strings.Builder{}
	b.mu.Lock()
	b.input = append(b.input, in)
	b.mu.Unlock()
	return &recordedProcess{Process: sp, stdin: &teeWriteCloser{WriteCloser: sp.Stdin(), b: b, to: in}}, nil
}

// written is what the engine wrote to the standard input of every process
// started through b, joined.
func (b *recordingBackend) written() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var all []string
	for _, in := range b.input {
		all = append(all, in.String())
	}
	return strings.Join(all, "")
}

type recordedProcess struct {
	local.Process
	stdin io.WriteCloser
}

func (p *recordedProcess) Stdin() io.WriteCloser { return p.stdin }

type teeWriteCloser struct {
	io.WriteCloser
	b  *recordingBackend
	to *strings.Builder
}

func (w *teeWriteCloser) Write(p []byte) (int, error) {
	n, err := w.WriteCloser.Write(p)
	w.b.mu.Lock()
	w.to.Write(p[:n])
	w.b.mu.Unlock()
	return n, err
}

// rig is one run's caller of the fixture server over the harness's backend,
// with state and temporary roots of its own: what one engine would hold.
type rig struct {
	h         *harness
	store     *journal.Store
	backend   *recordingBackend
	lister    *local.Lister
	caller    *local.Caller
	stateRoot string
	tempRoot  string
	since     int64
}

// rigOptions say what differs in a rig from the plain one: every field's zero
// value is the plain rig's.
type rigOptions struct {
	// stateRoot is where state directories lie; empty is a root of the rig's
	// own.
	stateRoot string
	// store is the journal; nil is the harness's.
	store *journal.Store
	// backend is what servers are started on; nil is the harness's.
	backend sandbox.Backend
	// gate is the run's execution gate; nil is one that stays open.
	gate *sandbox.Gate
	// sequence is the termination sequence; zero is the suite's.
	sequence sandbox.Sequence
	// server is the roster entry the launcher builds servers from; zero is
	// the harness's.
	server *config.MCPServer
	// proxy opens an instance's proxy under a network list; nil is none.
	proxy func(req mcp.InstanceRequest, patterns []string) (local.ProxyListener, error)
}

// newRig returns a run's caller whose state directories lie under
// stateRoot, or under a root of its own when stateRoot is empty.
func (h *harness) newRig(t *testing.T, stateRoot string) *rig {
	t.Helper()
	return h.newRigWith(t, rigOptions{stateRoot: stateRoot})
}

func (h *harness) newRigWith(t *testing.T, o rigOptions) *rig {
	t.Helper()
	base, err := os.MkdirTemp(h.root, "run-")
	if err != nil {
		t.Fatal(err)
	}
	stateRoot := o.stateRoot
	if stateRoot == "" {
		stateRoot = filepath.Join(base, "state")
	}
	tempRoot := filepath.Join(base, "tmp")
	if err := os.MkdirAll(tempRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	store, backend, seq, server := o.store, o.backend, o.sequence, h.server
	if store == nil {
		store = h.store
	}
	if backend == nil {
		backend = h.backend
	}
	if seq == (sandbox.Sequence{}) {
		seq = sequence
	}
	if o.server != nil {
		server = *o.server
	}
	r := &rig{h: h, store: store, backend: &recordingBackend{Backend: backend}, stateRoot: stateRoot, tempRoot: tempRoot}
	r.since = h.lastSeq(t, store)
	r.lister = local.NewLister(local.RunConfig{
		Launcher: &local.Launcher{
			Servers: map[string]config.MCPServer{serverName: server},
			Path:    h.roster.ExecSettings().Path,
			System:  h.system,
			Secrets: resolver("listed-value"),
			Scrub:   mcp.NewScrubList(),
			Proxy:   o.proxy,
		},
		Backend: r.backend, Sequence: seq, Gate: o.gate, Journal: store, Notice: func(string) {},
		StateRoot: stateRoot, TempRoot: tempRoot,
	})
	r.caller = local.NewCaller(r.lister)
	t.Cleanup(func() { _ = r.caller.Stop() })
	return r
}

// lastSeq is the sequence number of the journal's last event.
func (h *harness) lastSeq(t *testing.T, store *journal.Store) int64 {
	t.Helper()
	var last int64
	for {
		evs, err := store.EventsSince(last, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) == 0 {
			return last
		}
		last = evs[len(evs)-1].Seq
	}
}

// instanceEvent is an mcp_instance_started or mcp_instance_ended record.
type instanceEvent struct {
	Event        string `json:"-"`
	Seq          int64  `json:"-"`
	InstanceID   string `json:"instance_id"`
	Kind         string `json:"kind"`
	Owner        string `json:"owner"`
	StateDir     string `json:"state_dir"`
	TempDir      string `json:"temp_dir"`
	WorkspaceDir string `json:"workspace_dir"`
}

// instances returns the instance records journaled since the rig was made,
// in journal order.
func (r *rig) instances(t *testing.T) []instanceEvent {
	t.Helper()
	var out []instanceEvent
	last := r.since
	for {
		evs, err := r.store.EventsSince(last, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) == 0 {
			return out
		}
		for _, e := range evs {
			last = e.Seq
			if e.Kind != "mcp_instance_started" && e.Kind != "mcp_instance_ended" {
				continue
			}
			var ie instanceEvent
			if err := json.Unmarshal(e.Data, &ie); err != nil {
				t.Fatal(err)
			}
			ie.Event, ie.Seq = e.Kind, e.Seq
			out = append(out, ie)
		}
	}
}

// started returns the rig's mcp_instance_started records.
func (r *rig) started(t *testing.T) []instanceEvent {
	t.Helper()
	var out []instanceEvent
	for _, e := range r.instances(t) {
		if e.Event == "mcp_instance_started" {
			out = append(out, e)
		}
	}
	return out
}

// ended reports whether the instance's end is journaled.
func (r *rig) ended(t *testing.T, id string) bool {
	t.Helper()
	for _, e := range r.instances(t) {
		if e.Event == "mcp_instance_ended" && e.InstanceID == id {
			return true
		}
	}
	return false
}

// request is a call of tool with args by participant in turn, from a
// conversation in workspace root, as the engine's seam hands it to the
// caller for a read call.
func request(cfg config.MCPServer, turn, participant, root, tool string, args map[string]string) local.CallRequest {
	raw := json.RawMessage("{}")
	if args != nil {
		raw = mustJSON(args)
	}
	return local.CallRequest{
		Server: serverName, Config: cfg, Tool: tool, Args: raw, Revision: mcp.LegacyRevision,
		TurnID: turn, Participant: participant, Owner: "turn:" + turn + "/" + participant, WorkspaceRoot: root,
	}
}

// call sends req and returns the text of its result.
func (r *rig) call(t *testing.T, req local.CallRequest) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	return replyText(t, req.Tool, r.caller.Call(ctx, req))
}

func replyText(t *testing.T, tool string, reply mcp.CallReply) string {
	t.Helper()
	if reply.Kind != mcp.CallResult {
		t.Fatalf("tools/call %s: %+v", tool, reply)
	}
	var res struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(reply.Result, &res); err != nil || len(res.Content) != 1 {
		t.Fatalf("tools/call %s: result %s", tool, reply.Result)
	}
	return res.Content[0].Text
}

// home is the state directory of the instance serving req, as the server
// sees it in HOME.
func (r *rig) home(t *testing.T, req local.CallRequest) string {
	t.Helper()
	req.Tool, req.Args = "print_env", json.RawMessage("{}")
	for _, kv := range strings.Split(r.call(t, req), "\n") {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			return v
		}
	}
	t.Fatal("the server has no HOME")
	return ""
}

// store is req as a call of the store tool, which writes value into the
// instance's state directory.
func store(req local.CallRequest, value string) local.CallRequest {
	req.Tool, req.Args = "store", mustJSON(map[string]string{"value": value})
	return req
}

// fetch is req as a call of the fetch tool, which reads what store wrote in
// the instance's state directory.
func fetch(req local.CallRequest) local.CallRequest {
	req.Tool, req.Args = "fetch", json.RawMessage("{}")
	return req
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// wantAbsent fails unless the fetch text says the value is not there, or
// shows the value.
func wantAbsent(t *testing.T, what, text, value string) {
	t.Helper()
	if strings.Contains(text, value) || !strings.HasPrefix(text, "denied") {
		t.Errorf("%s: %q", what, text)
	}
}

// workspaceSource is the workspace copy of a conversation: each build
// writes the present overlay's name into the copy, so a process can be asked
// which overlay its copy was built from.
type workspaceSource struct {
	mu      sync.Mutex
	overlay string
	builds  int
}

func (w *workspaceSource) set(overlay string) {
	w.mu.Lock()
	w.overlay = overlay
	w.mu.Unlock()
}

func (w *workspaceSource) source() *mcp.WorkspaceSource {
	return &mcp.WorkspaceSource{
		Overlay: func() (string, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.overlay, nil
		},
		Build: func(dir string) (mcp.WorkspaceView, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.builds++
			if err := os.WriteFile(filepath.Join(dir, "view.txt"), []byte(w.overlay), 0o644); err != nil {
				return mcp.WorkspaceView{}, err
			}
			return mcp.WorkspaceView{SnapshotVersion: w.builds, OverlaySHA256: w.overlay, ModesSHA256: "modes"}, nil
		},
	}
}

// turnIsolated: with instance = "turn" a value an author's call stored in
// the server is absent from a reviewer's instance. The author's own later
// call in the turn reads it back, so the absence is not a store that failed;
// the two are two processes on two state directories.
func (h *harness) turnIsolated(t *testing.T, state string) {
	r := h.newRig(t, "")
	cfg := h.server
	cfg.Instance, cfg.State = config.MCPInstanceTurn, state
	root := filepath.Join(h.root, "workspace-isolated")
	author := request(cfg, "t1", "author", root, "", nil)
	reviewer := request(cfg, "t1", "reviewer", root, "", nil)

	if got := r.call(t, store(author, "author-secret")); got != "ok" {
		t.Fatalf("the author's store: %q", got)
	}
	if got := r.call(t, fetch(author)); got != "ok author-secret" {
		t.Fatalf("the author's own fetch: %q", got)
	}
	wantAbsent(t, "the reviewer's instance holds the author's value", r.call(t, fetch(reviewer)), "author-secret")
	if ah, rh := r.home(t, author), r.home(t, reviewer); ah == rh {
		t.Errorf("the author and the reviewer share the state directory %s", ah)
	}
	got := r.started(t)
	if len(got) != 2 || got[0].Kind != mcp.TurnInstance || got[1].Kind != mcp.TurnInstance ||
		got[0].Owner != "author" || got[1].Owner != "reviewer" || got[0].StateDir == got[1].StateDir {
		t.Errorf("instances started: %+v, want one turn instance each for the author and the reviewer", got)
	}
	if n := r.backend.starts.Load(); n != 2 {
		t.Errorf("%d processes started, want 2", n)
	}
}

// twoWorkspaces: conversations in two workspaces use two persistent
// directories for a turn instance, with and without the workspace grant. A
// later turn in the first workspace finds its value again, so the directory
// is persistent, and the second workspace's never held it.
func (h *harness) twoWorkspaces(t *testing.T, workspace string) {
	r := h.newRig(t, "")
	cfg := h.server
	cfg.Instance, cfg.State, cfg.Workspace = config.MCPInstanceTurn, config.MCPStatePersistent, workspace
	rootA, rootB := filepath.Join(h.root, "workspace-a"), filepath.Join(h.root, "workspace-b")
	granted := workspace == config.MCPWorkspaceScratch
	in := func(turn, root, overlay string) local.CallRequest {
		req := request(cfg, turn, "author", root, "", nil)
		if granted {
			req.Workspace = (&workspaceSource{overlay: overlay}).source()
		}
		return req
	}
	reqA, reqB := in("t1", rootA, "overlay-a"), in("t2", rootB, "overlay-b")

	if got := r.call(t, store(reqA, "value-a")); got != "ok" {
		t.Fatalf("store in workspace a: %q", got)
	}
	homeA := r.home(t, reqA)
	r.caller.EndTurn("t1")
	wantAbsent(t, "a conversation in workspace b reads workspace a's value", r.call(t, fetch(reqB)), "value-a")
	homeB := r.home(t, reqB)
	r.caller.EndTurn("t2")
	if homeA == homeB {
		t.Errorf("both workspaces use the state directory %s", homeA)
	}
	again := in("t3", rootA, "overlay-a")
	if got := r.call(t, fetch(again)); got != "ok value-a" {
		t.Errorf("a later turn in workspace a does not find its value: %q", got)
	}
	if home := r.home(t, again); home != homeA {
		t.Errorf("a later turn in workspace a uses %s, not %s", home, homeA)
	}
	recs := r.started(t)
	if len(recs) != 3 {
		t.Fatalf("instances started: %+v, want one per turn", recs)
	}
	if recs[0].StateDir == recs[1].StateDir || recs[0].StateDir != recs[2].StateDir {
		t.Errorf("state directories %s, %s, %s: want workspace a's twice and workspace b's once", recs[0].StateDir, recs[1].StateDir, recs[2].StateDir)
	}
	for _, e := range recs {
		if e.Kind != mcp.TurnInstance {
			t.Errorf("instance %+v is not a turn instance", e)
		}
		if granted != (e.WorkspaceDir != "") {
			t.Errorf("instance %+v: workspace copy does not match workspace = %q", e, workspace)
		}
	}
}

// runShared: the run instance uses one state directory and one process
// across participants and workspaces, and the participants reply of an
// engine on that roster says it is shared across workspaces.
func (h *harness) runShared(t *testing.T) {
	cfg := h.sharedRoster(t)
	if cfg.Instance != config.MCPInstanceRun || cfg.State != config.MCPStatePersistent {
		t.Fatalf("the roster's server is %+v, want instance = run, state = persistent", cfg)
	}
	r := h.newRig(t, "")
	reqA := request(cfg, "t1", "author", filepath.Join(h.root, "shared-a"), "", nil)
	reqB := request(cfg, "t2", "reviewer", filepath.Join(h.root, "shared-b"), "", nil)

	if got := r.call(t, store(reqA, "shared-value")); got != "ok" {
		t.Fatalf("store: %q", got)
	}
	r.caller.EndTurn("t1")
	if got := r.call(t, fetch(reqB)); got != "ok shared-value" {
		t.Errorf("another participant in another workspace does not see the run instance's value: %q", got)
	}
	if homeA, homeB := r.home(t, reqA), r.home(t, reqB); homeA != homeB {
		t.Errorf("the run instance has two state directories: %s and %s", homeA, homeB)
	}
	got := r.started(t)
	if len(got) != 1 || got[0].Kind != mcp.RunInstance || got[0].Owner != "" {
		t.Errorf("instances started: %+v, want one run instance", got)
	}
	if n := r.backend.starts.Load(); n != 1 {
		t.Errorf("%d processes started, want the one run instance", n)
	}
}

// sharedRoster starts an engine on a roster whose fixture server has
// instance = "run" and state = "persistent", checks that its participants
// reply says the server is shared across workspaces, and returns the
// server's configuration as the roster loaded it, so the caller is driven
// under the configuration the reply describes.
func (h *harness) sharedRoster(t *testing.T) config.MCPServer {
	t.Helper()
	roster := enginetest.RosterTOML + fmt.Sprintf(`
[mcp.%[1]s]
transport = "stdio"
command = %[2]q
args = [%[3]q]
instance = "run"
state = "persistent"
[mcp.%[1]s.tools]
echo = "read"
`, serverName, h.bin, fixtureFlag)
	eh := enginetest.New(t, roster, nil)
	st, err := eh.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	var line string
	found := false
	for _, s := range st.MCPServers {
		if s.Name == serverName {
			line, found = s.SharedLine, true
		}
	}
	if !found {
		t.Fatalf("the participants reply lists no server %q: %+v", serverName, st.MCPServers)
	}
	if !strings.Contains(line, "shared by every participant") || !strings.Contains(line, "shared across workspaces") {
		t.Errorf("the participants reply does not say the server is shared across workspaces: %q", line)
	}
	loaded, err := config.Load(eh.RosterPath)
	if err != nil {
		t.Fatal(err)
	}
	return loaded.MCP.Servers[serverName]
}

// lockedState: a second instance on a locked persistent directory is not
// started. The first holds the directory; a call that needs a second
// instance on the same key, from the same engine or from another engine on
// the same state root, is refused by the lock, starts no process and journals
// no instance.
func (h *harness) lockedState(t *testing.T) {
	r := h.newRig(t, "")
	cfg := h.server
	cfg.Instance, cfg.State = config.MCPInstanceTurn, config.MCPStatePersistent
	root := filepath.Join(h.root, "workspace-locked")
	first := request(cfg, "t1", "author", root, "", nil)
	if got := r.call(t, store(first, "held")); got != "ok" {
		t.Fatalf("store: %q", got)
	}
	starts, records := r.backend.starts.Load(), len(r.instances(t))

	// The same participant in another turn of the same workspace: the same
	// key, while the first turn's instance still holds it.
	second := request(cfg, "t2", "author", root, "echo", map[string]string{"text": "x"})
	reply := r.caller.Call(context.Background(), second)
	if reply.Sent || reply.Kind != mcp.CallNotSent || !errors.Is(reply.Err, mcp.ErrStateLocked) {
		t.Errorf("a second instance on the locked directory: %+v", reply)
	}
	// Another engine on the same state root.
	other := h.newRig(t, r.stateRoot)
	reply = other.caller.Call(context.Background(), request(cfg, "t3", "author", root, "echo", map[string]string{"text": "x"}))
	if reply.Sent || reply.Kind != mcp.CallNotSent || !errors.Is(reply.Err, mcp.ErrStateLocked) {
		t.Errorf("another engine's instance on the locked directory: %+v", reply)
	}
	if n := r.backend.starts.Load(); n != starts {
		t.Errorf("%d processes started, want %d", n, starts)
	}
	if n := other.backend.starts.Load(); n != 0 {
		t.Errorf("the other engine started %d processes", n)
	}
	if n := len(r.instances(t)); n != records {
		t.Errorf("%d instance records journaled, want %d: a refused instance is not journaled", n, records)
	}

	// Once the first instance has ended the directory is free, and holds
	// the value.
	r.caller.EndTurn("t1")
	if got := r.call(t, fetch(request(cfg, "t4", "author", root, "", nil))); got != "ok held" {
		t.Errorf("after the first instance ended: %q", got)
	}
}

// listingInstance: a listing instance receives no call and leaves no state,
// with state = "persistent" set for the server.
func (h *harness) listingInstance(t *testing.T) {
	r := h.newRig(t, "")
	cfg := h.server
	cfg.State = config.MCPStatePersistent
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	got, err := r.lister.List(ctx, serverName, cfg, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Listing.Tools) != len(toolNames) {
		t.Errorf("listed %d tools, want %d", len(got.Listing.Tools), len(toolNames))
	}
	sent := r.backend.written()
	if !strings.Contains(sent, `"tools/list"`) {
		t.Fatalf("the listing sent no tools/list: %q", sent)
	}
	if strings.Contains(sent, `"tools/call"`) {
		t.Errorf("the listing instance received a call: %q", sent)
	}
	recs := r.started(t)
	if len(recs) != 1 || recs[0].Kind != mcp.ListingInstance || recs[0].WorkspaceDir != "" {
		t.Fatalf("instances started: %+v, want one listing instance with no workspace", recs)
	}
	if !r.ended(t, recs[0].InstanceID) {
		t.Errorf("the listing instance's end is not journaled")
	}
	for _, d := range []string{recs[0].StateDir, recs[0].TempDir} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("the listing instance's directory %s is left: %v", d, err)
		}
	}
	if left := files(t, r.stateRoot); len(left) != 0 {
		t.Errorf("the listing left state: %v", left)
	}
	if _, err := os.Stat(filepath.Join(r.stateRoot, "persistent")); !os.IsNotExist(err) {
		t.Errorf("the listing made a persistent state directory: %v", err)
	}
	if left := files(t, r.tempRoot); len(left) != 0 {
		t.Errorf("the listing left temporary files: %v", left)
	}
}

// files lists every path under dir that is not a directory; dir may not
// exist.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// applyInstance: an apply instance is created for an apply under
// instance = "turn", has no workspace, and ends with the apply. The effect's
// call is the one the engine sends at apply (internal/engine/mcp_apply.go):
// participant "apply", the apply's owner and the staging author. The turn's
// own instance is another process, and the apply's end leaves it.
func (h *harness) applyInstance(t *testing.T) {
	r := h.newRig(t, "")
	cfg := h.server
	cfg.Instance = config.MCPInstanceTurn
	root, live := h.liveWorkspace("apply-workspace")
	turn := request(cfg, "t1", "author", root, "echo", map[string]string{"text": "turn"})
	if got := r.call(t, turn); got != "turn" {
		t.Fatalf("the turn's call: %q", got)
	}
	apply := request(cfg, "t1", "apply", root, "echo", map[string]string{"text": "applied"})
	apply.Owner, apply.Author = local.ApplyOwner("t1"), "author"
	if got := r.call(t, apply); got != "applied" {
		t.Fatalf("the effect's call: %q", got)
	}
	readLive := apply
	readLive.Tool, readLive.Args = "read_path", mustJSON(map[string]string{"path": live})
	wantDenied(t, "the apply instance's read of the workspace", r.call(t, readLive))

	recs := r.started(t)
	if len(recs) != 2 || recs[0].Kind != mcp.TurnInstance || recs[1].Kind != mcp.ApplyInstance {
		t.Fatalf("instances started: %+v, want the turn's and then an apply instance", recs)
	}
	ap := recs[1]
	if ap.Owner != local.ApplyOwner("t1") || ap.WorkspaceDir != "" {
		t.Errorf("the apply instance %+v: want owner %q and no workspace", ap, local.ApplyOwner("t1"))
	}
	if n := r.backend.starts.Load(); n != 2 {
		t.Errorf("%d processes started, want the turn's and the apply's", n)
	}
	if r.ended(t, ap.InstanceID) {
		t.Fatal("the apply instance ended before the apply did")
	}
	r.caller.EndApply("t1")
	if !r.ended(t, ap.InstanceID) {
		t.Error("the apply instance did not end with the apply")
	}
	for _, d := range []string{ap.StateDir, ap.TempDir} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("the apply instance's directory %s is left: %v", d, err)
		}
	}
	if r.ended(t, recs[0].InstanceID) {
		t.Error("the apply's end ended the turn's instance")
	}
	if got := r.call(t, turn); got != "turn" || r.backend.starts.Load() != 2 {
		t.Errorf("the turn's instance after the apply: %q, %d starts (want the same 2)", got, r.backend.starts.Load())
	}
}

// overlayRestart: after the author stages a change, the next call to a
// workspace server is served by a new process whose recorded overlay_sha256
// is the new one, on a copy built from it; with state = "fresh" what the
// first process stored is gone with it.
func (h *harness) overlayRestart(t *testing.T) {
	r := h.newRig(t, "")
	cfg := h.server
	cfg.Instance, cfg.State, cfg.Workspace = config.MCPInstanceTurn, config.MCPStateFresh, config.MCPWorkspaceScratch
	ws := &workspaceSource{overlay: "overlay-before"}
	req := request(cfg, "t1", "author", filepath.Join(h.root, "workspace-overlay"), "", nil)
	req.Workspace = ws.source()

	// open chooses the instance as the engine does before it journals the
	// call, sends the call on it, and returns the view recorded for the
	// call, the instance's record and what the process reads from its copy.
	open := func() (*mcp.WorkspaceView, instanceEvent, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), callLimit)
		defer cancel()
		echo := req
		echo.Tool, echo.Args = "echo", mustJSON(map[string]string{"text": "x"})
		o, err := r.caller.Open(ctx, echo)
		if err != nil {
			t.Fatal(err)
		}
		view := o.View()
		if got := replyText(t, "echo", o.Call(ctx)); got != "x" {
			t.Fatalf("echo: %q", got)
		}
		recs := r.started(t)
		if len(recs) == 0 {
			t.Fatal("no instance started")
		}
		last := recs[len(recs)-1]
		read := req
		read.Tool, read.Args = "read_path", mustJSON(map[string]string{"path": filepath.Join(last.WorkspaceDir, "view.txt")})
		return view, last, r.call(t, read)
	}

	v1, inst1, copy1 := open()
	if v1 == nil || v1.OverlaySHA256 != "overlay-before" || copy1 != "ok overlay-before" {
		t.Fatalf("first view %+v, copy %q", v1, copy1)
	}
	if got := r.call(t, store(req, "before")); got != "ok" {
		t.Fatalf("store: %q", got)
	}
	if first := r.started(t); len(first) != 1 || r.backend.starts.Load() != 1 {
		t.Fatalf("instances %+v, %d starts; want one", first, r.backend.starts.Load())
	}

	ws.set("overlay-after")
	v2, inst2, copy2 := open()
	if v2 == nil || v2.OverlaySHA256 != "overlay-after" {
		t.Errorf("the view recorded after the change is %+v, want overlay_sha256 overlay-after", v2)
	}
	if copy2 != "ok overlay-after" {
		t.Errorf("the new process reads %q from its copy", copy2)
	}
	if recs := r.started(t); len(recs) != 2 || r.backend.starts.Load() != 2 || inst2.InstanceID == inst1.InstanceID {
		t.Fatalf("instances %+v, %d starts; want a second process", recs, r.backend.starts.Load())
	}
	if !r.ended(t, inst1.InstanceID) {
		t.Error("the first process was not ended before the second served")
	}
	if inst2.WorkspaceDir == inst1.WorkspaceDir {
		t.Errorf("the new process uses the old copy %s", inst1.WorkspaceDir)
	}
	wantAbsent(t, "with state = fresh the new process reads the old one's value", r.call(t, fetch(req)), "before")
}

// cancelledCall: a cancelled call ends a turn instance and leaves the run
// instance. The next call is served by a new process for the turn instance,
// and by the same one, its stored value intact, for the run instance.
func (h *harness) cancelledCall(t *testing.T, instance string) {
	r := h.newRig(t, "")
	cfg := h.server
	cfg.Instance = instance
	req := request(cfg, "t1", "author", filepath.Join(h.root, "workspace-cancel"), "", nil)
	if got := r.call(t, store(req, "kept")); got != "ok" {
		t.Fatalf("store: %q", got)
	}
	// The instance is live and initialized, so the bound covers the call
	// alone: it is cancelled while the server is still in the sleep.
	slow := req
	slow.Tool, slow.Args = "sleep", mustJSON(map[string]string{"ms": "3000"})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	reply := r.caller.Call(ctx, slow)
	cancel()
	if reply.Kind != mcp.CallCancelled {
		t.Fatalf("the slow call: %+v, want cancelled", reply)
	}
	recs := r.started(t)
	if len(recs) != 1 {
		t.Fatalf("instances started: %+v", recs)
	}
	got := r.call(t, fetch(req))
	switch instance {
	case config.MCPInstanceTurn:
		if recs[0].Kind != mcp.TurnInstance {
			t.Errorf("instance %+v is not a turn instance", recs[0])
		}
		if !r.ended(t, recs[0].InstanceID) {
			t.Error("the turn instance did not end after the cancelled call")
		}
		if n := r.backend.starts.Load(); n != 2 {
			t.Errorf("%d processes started, want a new one after the cancel", n)
		}
		wantAbsent(t, "the new turn instance reads the ended one's value", got, "kept")
	case config.MCPInstanceRun:
		if recs[0].Kind != mcp.RunInstance {
			t.Errorf("instance %+v is not the run instance", recs[0])
		}
		if r.ended(t, recs[0].InstanceID) {
			t.Error("the run instance ended after the cancelled call")
		}
		if n := r.backend.starts.Load(); n != 1 {
			t.Errorf("%d processes started, want the run instance alone", n)
		}
		if got != "ok kept" {
			t.Errorf("the run instance after the cancel: %q", got)
		}
	}
}
