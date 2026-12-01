package contracttest

// The clauses on the journal order of instances, on an engine start after an
// unclean stop, on containment that a backend does not confirm and on the
// run's gate (v9 delta, section 6, "Instances" and "Containment unverified";
// section 11, "Local servers"). They run on the backend under test, with
// wrappers that watch it or that never confirm what it did.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
)

// runContainment runs the subtests of these clauses.
func (h *harness) runContainment(t *testing.T) {
	t.Run("instance_journal_order", h.journalOrder)
	t.Run("unclean_stop_resolved_confirmed", func(t *testing.T) { h.uncleanStop(t, false) })
	t.Run("unclean_stop_resolved_unverified", func(t *testing.T) { h.uncleanStop(t, true) })
	t.Run("containment_never_confirmed", h.neverConfirmed)
	t.Run("gate_closed_by_command_stops_server_starts", h.gateClosedByCommand)
}

// probeBackend watches what the journal holds when each process starts, and
// when its containment is asked to confirm, and whether its proxy listener
// is still there when it is first signalled.
type probeBackend struct {
	sandbox.Backend
	store *journal.Store

	mu    sync.Mutex
	procs []*processProbe
}

// processProbe is what was seen of one process.
type processProbe struct {
	tempDir string
	proxy   *sandbox.Listener
	// startedJournaled: the instance had its start journaled, and no end,
	// when the backend was asked to start the process.
	startedJournaled bool
	// terminated: the process was signalled; listenerOpenAtSignal: its proxy
	// listener still accepted at the first signal.
	terminated, listenerOpenAtSignal bool
	// confirms counts the confirmations asked for; endedBeforeConfirm is set
	// when the end was journaled before one was asked for.
	confirms           int
	endedBeforeConfirm bool
}

// unresolved reports whether the instance whose temporary directory is
// tempDir has a start in the journal and no end.
func (b *probeBackend) unresolved(tempDir string) bool {
	var open []journal.MCPInstance
	if err := b.store.Tx(func(tx *journal.Tx) (err error) {
		open, err = tx.UnresolvedMCPInstances("")
		return err
	}); err != nil {
		return false
	}
	return slices.ContainsFunc(open, func(i journal.MCPInstance) bool { return i.TempDir == tempDir })
}

func (b *probeBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	probe := &processProbe{tempDir: spec.TempDir, proxy: spec.Proxy, startedJournaled: b.unresolved(spec.TempDir)}
	p, err := b.Backend.Start(ctx, spec)
	if err != nil {
		return p, err
	}
	b.mu.Lock()
	b.procs = append(b.procs, probe)
	b.mu.Unlock()
	lp, ok := p.(local.Process)
	if !ok {
		return p, nil
	}
	return &probedProcess{Process: lp, b: b, probe: probe}, nil
}

// processes is what was seen of every process started so far.
func (b *probeBackend) processes() []processProbe {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]processProbe, len(b.procs))
	for i, p := range b.procs {
		out[i] = *p
	}
	return out
}

type probedProcess struct {
	local.Process
	b     *probeBackend
	probe *processProbe
}

func (p *probedProcess) Terminate(sig syscall.Signal) error {
	p.b.mu.Lock()
	first := !p.probe.terminated
	p.probe.terminated = true
	p.b.mu.Unlock()
	if first && p.probe.proxy != nil {
		open := dials(*p.probe.proxy)
		p.b.mu.Lock()
		p.probe.listenerOpenAtSignal = open
		p.b.mu.Unlock()
	}
	return p.Process.Terminate(sig)
}

func (p *probedProcess) ConfirmEmpty(ctx context.Context) error {
	ended := !p.b.unresolved(p.probe.tempDir)
	p.b.mu.Lock()
	p.probe.confirms++
	p.probe.endedBeforeConfirm = p.probe.endedBeforeConfirm || ended
	p.b.mu.Unlock()
	return p.Process.ConfirmEmpty(ctx)
}

// journalOrder: every instance has mcp_instance_started in the journal
// before its process starts, and mcp_instance_ended only after the backend
// has confirmed that nothing of it remains. It runs one instance of each
// kind: a turn's, an apply's, a listing's and the run's.
func (h *harness) journalOrder(t *testing.T) {
	probe := &probeBackend{Backend: h.backend, store: h.store}
	r := h.newRigWith(t, rigOptions{backend: probe})
	root := filepath.Join(h.root, "workspace-order")

	turn := h.server
	turn.Instance = config.MCPInstanceTurn
	echo := map[string]string{"text": "x"}
	if got := r.call(t, request(turn, "t1", "author", root, "echo", echo)); got != "x" {
		t.Fatalf("the turn's call: %q", got)
	}
	apply := request(turn, "t1", "apply", root, "echo", echo)
	apply.Owner, apply.Author = local.ApplyOwner("t1"), "author"
	if got := r.call(t, apply); got != "x" {
		t.Fatalf("the apply's call: %q", got)
	}
	run := h.server
	run.Instance = config.MCPInstanceRun
	if got := r.call(t, request(run, "t2", "author", root, "echo", echo)); got != "x" {
		t.Fatalf("the run instance's call: %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	if _, err := r.lister.List(ctx, serverName, h.server, mcp.ListOptions{}); err != nil {
		t.Fatalf("the listing: %v", err)
	}
	r.caller.EndTurn("t1")
	r.caller.EndApply("t1")
	if err := r.caller.Stop(); err != nil {
		t.Fatalf("stopping the run: %v", err)
	}

	recs := r.instances(t)
	kinds := map[string]bool{}
	started := map[string]instanceEvent{}
	for _, e := range recs {
		switch e.Event {
		case "mcp_instance_started":
			started[e.InstanceID] = e
			kinds[e.Kind] = true
		case "mcp_instance_ended":
			s, ok := started[e.InstanceID]
			if !ok || s.Seq > e.Seq {
				t.Errorf("instance %s ended at %d without a start before it", e.InstanceID, e.Seq)
			}
			delete(started, e.InstanceID)
		}
	}
	if len(started) != 0 {
		t.Errorf("instances started and not ended: %+v", started)
	}
	for _, k := range []string{mcp.TurnInstance, mcp.ApplyInstance, mcp.ListingInstance, mcp.RunInstance} {
		if !kinds[k] {
			t.Errorf("no %s instance was started: %+v", k, recs)
		}
	}
	procs := probe.processes()
	if len(procs) != 4 {
		t.Fatalf("%d processes started, want 4", len(procs))
	}
	for _, p := range procs {
		if !p.startedJournaled {
			t.Errorf("the process with temporary directory %s started before its instance's start was journaled", p.tempDir)
		}
		if p.confirms == 0 || p.endedBeforeConfirm {
			t.Errorf("the process with temporary directory %s: %d confirmations asked for, end journaled before one: %v", p.tempDir, p.confirms, p.endedBeforeConfirm)
		}
	}
}

// engineRoster is a roster with the fixture as a local server that an
// author preset holds, and a short termination sequence.
func (h *harness) engineRoster() string {
	// An endpoint that serves a participant with MCP tools has a referee.
	base := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
	return base + fmt.Sprintf(`
[tools.exec]
kill_grace_s = 1
cleanup_deadline_s = 1

[mcp.%[1]s]
transport = "stdio"
command = %[2]q
args = [%[3]q]
[mcp.%[1]s.tools]
echo = "read"

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:%[1]s"]
`, serverName, h.bin, fixtureFlag)
}

// engine builds an engine, not started, on a journal of its own, over
// backend.
func (h *harness) engine(t *testing.T, backend sandbox.Backend) *enginetest.Harness {
	t.Helper()
	return enginetest.New(t, h.engineRoster(), nil, enginetest.NoStart(),
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithExec(engine.ExecOptions{Backend: backend, TempDir: t.TempDir()}))
}

// gateOff begins the reason a tool is not offered once the gate is closed.
const gateOff = "containment_unverified"

// offReason is the reason the author's tool of the fixture is not offered, empty
// when it is.
func offReason(t *testing.T, eh *enginetest.Harness) string {
	t.Helper()
	st, err := eh.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Participants {
		if p.ID != "author" {
			continue
		}
		for _, o := range p.MCPOff {
			if o.Server == serverName && o.Tool == "echo" {
				return o.Reason
			}
		}
	}
	return ""
}

// unresolvedIn returns the unresolved instances in eh's journal.
func unresolvedIn(t *testing.T, store *journal.Store) []journal.MCPInstance {
	t.Helper()
	var open []journal.MCPInstance
	if err := store.Tx(func(tx *journal.Tx) (err error) {
		open, err = tx.UnresolvedMCPInstances("")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return open
}

// recoverBackend is a backend whose recovery finds the containment of an
// earlier run as the real backend does and never confirms that it is empty,
// whatever is found.
type recoverBackend struct {
	sandbox.Backend
}

func (b recoverBackend) Recover(ctx context.Context, spec sandbox.Spec) (sandbox.Terminable, error) {
	rec, ok := b.Backend.(sandbox.Recoverer)
	if !ok {
		return nil, errors.New("the backend cannot recover an earlier run's containment")
	}
	term, err := rec.Recover(ctx, spec)
	if err != nil {
		return nil, err
	}
	return stuck{term}, nil
}

// stuck signals what is contained, if anything is, and never says it is
// empty.
type stuck struct{ sandbox.Terminable }

func (s stuck) Terminate(sig syscall.Signal) error {
	if s.Terminable == nil {
		return nil
	}
	return s.Terminable.Terminate(sig)
}

func (stuck) ConfirmEmpty(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// uncleanStop: an engine start after an unclean stop resolves each
// unresolved instance to one or the other, and keeps its directories until
// then. The first engine is killed outright with its instance running and
// its start journaled, as a crash leaves it; the next engine's start finds
// the instance through the backend. With never set the backend does not
// confirm what it finds: the instance is journaled as containment
// unverified, its directories stay, the gate closes, the tool is not offered
// and no server starts under the gate.
func (h *harness) uncleanStop(t *testing.T, never bool) {
	backend := h.backend
	if never {
		backend = recoverBackend{h.backend}
	}
	if _, ok := h.backend.(sandbox.Recoverer); !ok {
		t.Fatalf("backend %s cannot recover an earlier run's instances", h.backend.Name())
	}
	eh := h.engine(t, backend)
	left := h.firstEngine(t)
	// The next engine's journal holds what the first one's did: the start.
	var id string
	if err := eh.Store.Tx(func(tx *journal.Tx) error {
		in, err := tx.RecordMCPInstanceStarted(journal.MCPInstanceInput{
			Server: left.Server, Kind: left.Kind, Owner: left.Owner,
			StateDir: left.StateDir, TempDir: left.TempDir, WorkspaceDir: left.WorkspaceDir,
		})
		id = in.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	beat := filepath.Join(left.StateDir, "beat")
	waitFor(t, "the detached child's beat", func() bool { _, err := os.Stat(beat); return err == nil })
	// Before the next start: unresolved, its directories in place.
	if open := unresolvedIn(t, eh.Store); len(open) != 1 || open[0].ID != id {
		t.Fatalf("unresolved instances before the start: %+v", open)
	}
	for _, d := range []string{left.StateDir, left.TempDir} {
		if _, err := os.Stat(d); err != nil {
			t.Fatalf("directory %s before the start: %v", d, err)
		}
	}

	if err := eh.Engine.Start(); err != nil {
		t.Fatal(err)
	}

	open := unresolvedIn(t, eh.Store)
	reason, closed := eh.Engine.ExecGate().Closed()
	if never {
		if len(open) != 1 || open[0].ID != id || !open[0].ContainmentUnverified() {
			t.Errorf("unresolved instances after the start: %+v, want the instance journaled as containment unverified", open)
		}
		for _, d := range []string{left.StateDir, left.TempDir} {
			if _, err := os.Stat(d); err != nil {
				t.Errorf("directory %s of an unverified instance: %v", d, err)
			}
		}
		if !closed || !strings.Contains(reason, serverName) {
			t.Errorf("the gate is closed: %v, reason %q, want it closed naming the server", closed, reason)
		}
		if got := offReason(t, eh); !strings.HasPrefix(got, gateOff) {
			t.Errorf("the participants reply says %q for the local tool, want containment_unverified", got)
		}
		// No continuation at recovery: a server start in the engine that
		// follows is refused by the gate and starts nothing.
		cfg := h.server
		cfg.Instance = config.MCPInstanceTurn
		next := h.newRigWith(t, rigOptions{store: eh.Store, gate: eh.Engine.ExecGate()})
		reply := next.caller.Call(context.Background(), request(cfg, "t2", "author", filepath.Join(h.root, "workspace-crash"), "echo", map[string]string{"text": "x"}))
		var gerr *sandbox.GateClosedError
		if reply.Kind != mcp.CallNotSent || !errors.As(reply.Err, &gerr) || next.backend.starts.Load() != 0 {
			t.Errorf("a call after recovery: %+v, %d processes started; want nothing sent and nothing started", reply, next.backend.starts.Load())
		}
		return
	}
	if len(open) != 0 {
		t.Errorf("unresolved instances after the start: %+v, want the instance ended", open)
	}
	if closed {
		t.Errorf("the gate is closed after a confirmed recovery: %q", reason)
	}
	for _, p := range []string{left.TempDir, mcp.InstanceLock(left.TempDir)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s of an ended instance is left: %v", p, err)
		}
	}
	// What it started is gone: its beat stops.
	a, _ := os.ReadFile(beat)
	time.Sleep(10 * beatEvery)
	if b, _ := os.ReadFile(beat); string(a) != string(b) {
		t.Errorf("the instance's detached child still ran after the start resolved it (%s, then %s)", a, b)
	}
	if got := offReason(t, eh); strings.HasPrefix(got, gateOff) {
		t.Errorf("the participants reply says %q for the local tool after a confirmed recovery", got)
	}
}

// waitFor waits for cond.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// neverConfirmBackend starts processes on the backend under test and never
// confirms that anything of one is gone. It does signal them, so what the
// test starts does not outlive it.
type neverConfirmBackend struct {
	sandbox.Backend
	t *testing.T
}

func (b *neverConfirmBackend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Process, error) {
	p, err := b.Backend.Start(ctx, spec)
	if err != nil {
		return p, err
	}
	lp, ok := p.(local.Process)
	if !ok {
		return p, nil
	}
	b.t.Cleanup(func() {
		_ = lp.Terminate(syscall.SIGKILL)
		cctx, cancel := context.WithTimeout(context.Background(), sequence.CleanupDeadline)
		defer cancel()
		_ = lp.ConfirmEmpty(cctx)
	})
	return stuckProcess{lp}, nil
}

type stuckProcess struct{ local.Process }

func (stuckProcess) ConfirmEmpty(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// closeGateOn is what the engine does with a call's reply: a server that is
// not confirmed gone closes the run's one gate
// (internal/engine/mcp_lifecycle.go, noteMCPContainment).
func closeGateOn(gate *sandbox.Gate, server string, reply mcp.CallReply) {
	if errors.Is(reply.Err, mcp.ErrContainmentUnverified) || errors.Is(reply.CancelErr, mcp.ErrContainmentUnverified) {
		gate.Close(fmt.Sprintf("mcp server %s: containment not confirmed empty", server))
	}
}

// neverConfirmed: a backend that never confirms a server's termination
// yields the journaled failure, retained directories, a closed gate that
// stops later commands and later server starts, no local MCP tool offered,
// and no continuation after a terminal transition. The failed instance is a
// turn instance with a state directory, a temporary directory and a
// workspace copy, ended by the call that is cancelled in it. The next call
// of the turn is a tool error while the turn is open, and closes the gate as
// the engine closes it.
func (h *harness) neverConfirmed(t *testing.T) {
	eh := h.engine(t, h.backend)
	if err := eh.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	gate := eh.Engine.ExecGate()
	be := &neverConfirmBackend{Backend: h.backend, t: t}
	r := h.newRigWith(t, rigOptions{
		store: eh.Store, backend: be, gate: gate,
		sequence: sandbox.Sequence{KillGrace: 200 * time.Millisecond, CleanupDeadline: 500 * time.Millisecond},
	})
	cfg := h.server
	cfg.Instance, cfg.State, cfg.Workspace = config.MCPInstanceTurn, config.MCPStateFresh, config.MCPWorkspaceScratch
	req := request(cfg, "t1", "author", filepath.Join(h.root, "workspace-never"), "", nil)
	req.Workspace = (&workspaceSource{overlay: "overlay"}).source()
	if got := r.call(t, store(req, "kept")); got != "ok" {
		t.Fatalf("store: %q", got)
	}
	if reason, closed := gate.Closed(); closed || strings.HasPrefix(offReason(t, eh), gateOff) {
		t.Fatalf("the gate is closed before the failure: %q", reason)
	}
	recs := r.started(t)
	if len(recs) != 1 {
		t.Fatalf("instances started: %+v", recs)
	}
	in := recs[0]

	// The cancelled call ends the instance, and the end is not confirmed.
	slow := req
	slow.Tool, slow.Args = "sleep", mustJSON(map[string]string{"ms": "3000"})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	reply := r.caller.Call(ctx, slow)
	cancel()
	if reply.Kind != mcp.CallCancelled {
		t.Fatalf("the slow call: %+v, want cancelled", reply)
	}
	open := unresolvedIn(t, eh.Store)
	if len(open) != 1 || open[0].ID != in.InstanceID || !open[0].ContainmentUnverified() {
		t.Errorf("unresolved instances: %+v, want the instance with its containment failure journaled", open)
	}
	if r.ended(t, in.InstanceID) {
		t.Error("mcp_instance_ended is journaled for an instance the backend did not confirm")
	}
	for _, d := range []string{in.StateDir, in.TempDir, in.WorkspaceDir} {
		if d == "" {
			t.Fatalf("instance %+v has a directory the test expected", in)
		}
		if _, err := os.Stat(d); err != nil {
			t.Errorf("directory %s of the unconfirmed instance was not retained: %v", d, err)
		}
	}

	// A tool error while the turn is open.
	reply = r.caller.Call(context.Background(), fetch(req))
	if reply.Kind != mcp.CallNotSent || reply.Sent || !errors.Is(reply.Err, mcp.ErrContainmentUnverified) {
		t.Fatalf("the turn's next call: %+v, want nothing sent and the containment failure", reply)
	}
	closeGateOn(gate, serverName, reply)
	reason, closed := gate.Closed()
	if !closed || !strings.Contains(reason, serverName) {
		t.Fatalf("the gate is closed: %v, reason %q", closed, reason)
	}

	// The closed gate stops a later command and a later server start.
	ran := false
	var gerr *sandbox.GateClosedError
	if err := gate.Start(func() error { ran = true; return nil }); !errors.As(err, &gerr) || ran {
		t.Errorf("a command start on the closed gate: %v, ran %v", err, ran)
	}
	starts, records := r.backend.starts.Load(), len(r.instances(t))
	reply = r.caller.Call(context.Background(), request(cfg, "t2", "reviewer", filepath.Join(h.root, "workspace-never"), "echo", map[string]string{"text": "x"}))
	if reply.Kind != mcp.CallNotSent || !errors.As(reply.Err, &gerr) {
		t.Errorf("a later server start: %+v, want nothing sent and a closed gate", reply)
	}
	ctx, cancel = context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	if _, err := r.lister.List(ctx, serverName, h.server, mcp.ListOptions{}); !errors.Is(err, mcp.ErrNotOffered) || !errors.As(err, &gerr) {
		t.Errorf("a later listing: %v, want not offered by a closed gate", err)
	}
	if n := r.backend.starts.Load(); n != starts {
		t.Errorf("%d processes started after the gate closed", n-starts)
	}
	if n := len(r.instances(t)); n != records {
		t.Errorf("%d instances journaled after the gate closed", n-records)
	}

	// No local tool is offered to anyone, and the reply says why.
	if got := offReason(t, eh); !strings.HasPrefix(got, gateOff) {
		t.Errorf("the participants reply says %q for the local tool, want containment_unverified", got)
	}

	// No continuation after a terminal transition: the turn's owners start
	// nothing more, and the failed instance's directories stay.
	r.caller.EndTurn("t1")
	reply = r.caller.Call(context.Background(), fetch(req))
	if reply.Kind != mcp.CallNotSent || reply.Sent || !errors.Is(reply.Err, local.ErrTurnEnded) {
		t.Errorf("a call after the turn ended: %+v, want nothing sent", reply)
	}
	if n := r.backend.starts.Load(); n != starts {
		t.Errorf("%d processes started after the turn ended", n-starts)
	}
	if _, err := os.Stat(in.TempDir); err != nil {
		t.Errorf("the failed instance's temporary directory after the turn ended: %v", err)
	}
}

// gateClosedByCommand: a gate closed by a command stops server starts, and
// a call to an instance that is already running: the gate is checked before
// anything is sent to it.
func (h *harness) gateClosedByCommand(t *testing.T) {
	gate := &sandbox.Gate{}
	r := h.newRigWith(t, rigOptions{gate: gate})
	cfg := h.server
	cfg.Instance = config.MCPInstanceTurn
	root := filepath.Join(h.root, "workspace-gate")
	live := request(cfg, "t1", "author", root, "echo", map[string]string{"text": "x"})
	if got := r.call(t, live); got != "x" {
		t.Fatalf("the call before the gate closed: %q", got)
	}
	starts, records, sent := r.backend.starts.Load(), len(r.instances(t)), len(r.backend.written())

	// What a command's containment failure does (internal/engine/exec.go).
	gate.Close("call c1: containment not confirmed empty")

	var gerr *sandbox.GateClosedError
	reply := r.caller.Call(context.Background(), live)
	if reply.Kind != mcp.CallNotSent || reply.Sent || !errors.As(reply.Err, &gerr) {
		t.Errorf("a call to the running instance: %+v, want nothing sent and a closed gate", reply)
	}
	other := request(cfg, "t1", "reviewer", root, "echo", map[string]string{"text": "x"})
	reply = r.caller.Call(context.Background(), other)
	if reply.Kind != mcp.CallNotSent || reply.Sent || !errors.As(reply.Err, &gerr) {
		t.Errorf("a call that needs a new instance: %+v, want nothing sent and a closed gate", reply)
	}
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	if _, err := r.lister.List(ctx, serverName, h.server, mcp.ListOptions{}); !errors.Is(err, mcp.ErrNotOffered) || !errors.As(err, &gerr) {
		t.Errorf("a listing: %v, want not offered by a closed gate", err)
	}
	if n := r.backend.starts.Load(); n != starts {
		t.Errorf("%d processes started after the gate closed", n-starts)
	}
	if n := len(r.instances(t)); n != records {
		t.Errorf("%d instances journaled after the gate closed", n-records)
	}
	if n := len(r.backend.written()); n != sent {
		t.Errorf("%d bytes sent to a server after the gate closed", n-sent)
	}
}
