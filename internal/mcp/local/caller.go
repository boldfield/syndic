package local

// The call of a tool of a local server (v9 delta, section 3, "One send", and
// section 6, "Instances", "State directories", "The workspace copy",
// "Cancelling a call" and "Termination"). A Caller owns the instances of
// calls: with instance = "turn" each participant's turn has instances of its
// own, ended when the turn is; with instance = "run" one instance serves
// every owner and ends at engine stop. The instances are started through the
// run's mcp.Instances, so the gate, the journal and the termination sequence
// are the ones every instance has.
//
// mcp.TurnWorkspace is not used for workspace = "scratch": it starts the
// instance inside the send, so its start would follow the call's record,
// and it rebuilds one fixed directory where each instance here has a fresh
// copy, state directory and temporary directory of its own. Open does the
// same comparison, end and rebuild ahead of the record, so the record names
// the view of the instance that serves the call.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/wire"
)

var (
	// ErrTurnEnded is why a call is not sent under an owner whose turn has
	// ended.
	ErrTurnEnded = errors.New("mcp: the turn has ended")
	// ErrStopped is why a call is not sent once the engine has stopped.
	ErrStopped = errors.New("mcp: the engine has stopped")
	// ErrUnresolved is why a call is not sent to a server whose previous
	// instance is not confirmed gone.
	ErrUnresolved = errors.New("mcp: the previous instance is not confirmed gone")
)

// CallRequest is one call to a local server.
type CallRequest struct {
	Server string
	Config config.MCPServer
	Tool   string
	// Args are the arguments as canonical JSON.
	Args json.RawMessage
	// Revision is the revision the call is sent under.
	Revision string
	// TurnID and Participant are the turn and the caller.
	TurnID, Participant string
	// Owner is "run" under instance = "run", and otherwise names the turn
	// and the participant; instances are never shared across owners.
	Owner string
	// WorkspaceRoot is the conversation's workspace root.
	WorkspaceRoot string
	// Author is, for an apply (an Owner of ApplyOwner(turn)), the author
	// whose turn staged the effects; the apply instance's state directory is
	// keyed by it.
	Author string
	// Workspace builds the workspace copy of a server with
	// workspace = "scratch".
	Workspace *mcp.WorkspaceSource
	// TurnNone is set when the turn is recorded "none" (v26 delta, section
	// 4): its turn instances run unconfined and no server self-test is run
	// for it. It does not change the run instance, which is confined or not
	// by the roster, and the apply instance is not given it here.
	TurnNone bool
	// listing marks the listing of a run server, which belongs to no turn.
	listing bool
}

// unconfinedTurn is whether the request is for a turn recorded "none" and not
// for an apply, whose instance is not given the turn's state here.
func (r CallRequest) unconfinedTurn() bool {
	return r.TurnNone && r.Participant != applyParticipant && !strings.HasPrefix(r.Owner, applyOwnerPrefix)
}

// RunOwner is the owner of the instance every participant shares.
const RunOwner = "run"

// applyOwnerPrefix begins the owner of an apply instance.
const applyOwnerPrefix = "apply:"

// applyParticipant is the participant of a call at apply.
const applyParticipant = "apply"

// ApplyOwner is the owner of the apply instances of the apply of turnID.
func ApplyOwner(turnID string) string { return applyOwnerPrefix + turnID }

// Caller sends the calls of a run to its local servers.
type Caller struct {
	lister *Lister
	info   client.ClientInfo
	ids    atomic.Int64

	base   context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	slots    map[slotKey]*slot
	tests    map[string]*turnTest
	ended    map[string]bool // turns whose owners start nothing more
	endedLog []string
	stopped  bool
}

// maxEndedTurns bounds how many ended turns are remembered.
const maxEndedTurns = 4096

type slotKey struct{ server, owner string }

// turnTest is the self-test of one turn, run once however many ask.
type turnTest struct {
	done   chan struct{}
	reason string
}

// slot is the instance of one owner with one server. Its semaphore holds the
// owner's calls one at a time: one instance is never sent two requests at
// once.
type slot struct {
	turn string
	sem  chan struct{}

	cur        *live
	unresolved error
}

// live is one started instance and what it needs to be served and removed.
type live struct {
	inst   *mcp.Instance
	state  *mcp.StateDir
	tmp    string
	wsDir  string
	view   mcp.WorkspaceView
	stream *wire.Stream
	// revision is the revision decided for the process by its first listing
	// or call, kept for its life (v9 delta, section 3); legacy is the
	// session under the legacy revision.
	revision string
	legacy   *client.LegacyStdio

	once sync.Once
}

// NewCaller returns the caller of a run's local servers, over its lister.
func NewCaller(l *Lister) *Caller {
	base, cancel := context.WithCancel(context.Background())
	c := &Caller{lister: l, info: client.DefaultClientInfo(), base: base, cancel: cancel}
	// The listing of a server whose instance is "run" goes through the
	// caller's slot, so a call and a listing share one process, one session
	// and one lock.
	l.caller = c
	return c
}

// listRun lists a server whose instance is "run" on its run instance: the one
// confined process of the engine, started here if no call has started it
// (v26 delta, section 6, "Which process serves"). It takes the slot every
// call to that process takes, so the two never share the pipes at once, and
// it keeps the process's directories and its revision, with any legacy
// session, for the calls and later listings: the process is detected once. A
// listing refused on a complete reply, a JSON-RPC error or a result over the
// listing's bounds, leaves the process and its session as they are; a listing
// that fails with no reply ends the process, its state being unknown.
func (c *Caller) listRun(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions, timeout time.Duration) (client.Listed, error) {
	req := CallRequest{Server: name, Config: cfg, Owner: RunOwner, listing: true}
	s, l, release, err := c.admit(ctx, req)
	if err != nil {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, c.lister.scrubErr(err))
	}
	defer release()
	lctx, cancel := ctx, context.CancelFunc(func() {})
	if timeout > 0 {
		lctx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	var got client.Listed
	var listErr error
	inStep := false
	reply := l.inst.Call(lctx, func(ctx context.Context) mcp.CallReply {
		var kept client.StdioSession
		got, kept, listErr = client.ListStdioKeep(ctx, cfg.Protocol, l.inst.Stdin(), l.stream, opts,
			client.StdioSession{Revision: l.revision, Legacy: l.legacy}, func() int64 { return c.ids.Add(1) })
		if kept.Revision != "" {
			l.revision, l.legacy = kept.Revision, kept.Legacy
			inStep = true
		}
		return mcp.CallReply{Kind: mcp.CallResult, Err: listErr}
	})
	if reply.Kind == mcp.CallNotSent {
		listErr, inStep = reply.Err, false
	}
	if listErr != nil && inStep {
		// The server answered: the listing is refused, the process serves on.
		return client.Listed{}, c.lister.scrubErr(fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, listErr))
	}
	if listErr != nil {
		// A run server that did not answer is in an unknown state: it ends and
		// the next use starts a new one.
		s.unresolved = c.retire(l)
		s.cur = nil
		err := fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, listErr)
		if s.unresolved != nil {
			err = errors.Join(err, s.unresolved)
		}
		return client.Listed{}, c.lister.scrubErr(err)
	}
	return got, nil
}

func notSent(err error) mcp.CallReply { return mcp.CallReply{Kind: mcp.CallNotSent, Err: err} }

// admit runs the checks every call and every open shares, takes the owner's
// slot and returns the owner's live instance, starting one when it has none.
// The slot's semaphore is held on return and released by the returned func.
func (c *Caller) admit(ctx context.Context, req CallRequest) (*slot, *live, func(), error) {
	if req.Config.Transport != config.MCPTransportStdio {
		return nil, nil, nil, fmt.Errorf("mcp: server %q is not a local server", req.Server)
	}
	if reason := c.lister.OffFor(req.Config, req.unconfinedTurn()); reason != "" {
		return nil, nil, nil, fmt.Errorf("%w: %s: %s", mcp.ErrNotOffered, req.Server, reason)
	}
	s, err := c.slot(req)
	if err != nil {
		return nil, nil, nil, err
	}
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, nil, ctx.Err()
	}
	release := func() { <-s.sem }
	if err := c.live(s.turn); err != nil {
		release()
		return nil, nil, nil, err
	}
	l, err := c.serve(ctx, req, s)
	if err != nil {
		release()
		return nil, nil, nil, err
	}
	return s, l, release, nil
}

// Opened is the instance Open chose for one call. It holds the owner's slot
// until Call or Release, so no other call of the owner is served, and no
// overlay change restarts the instance, between the call's record and its
// send.
type Opened struct {
	c        *Caller
	req      CallRequest
	s        *slot
	l        *live
	release  func()
	released atomic.Bool
}

// View is the workspace view the instance was started on, recorded on the
// call it serves, or nil for a server without a workspace copy.
func (o *Opened) View() *mcp.WorkspaceView {
	if o.req.Workspace == nil {
		return nil
	}
	view := o.l.view
	return &view
}

// Release gives up the instance without sending anything. It is a no-op
// once Call or Release has run.
func (o *Opened) Release() {
	if o.released.CompareAndSwap(false, true) {
		o.release()
	}
}

// Open chooses, ahead of the call, the instance that will serve it: the
// owner's live one, or one started now when there is none or its workspace
// copy is out of date. The instance's start is therefore journaled before
// the call is. It sends nothing. An error is why the call must not be sent;
// the caller reports it as the call's refusal.
func (c *Caller) Open(ctx context.Context, req CallRequest) (*Opened, error) {
	if req.Config.Instance == config.MCPInstanceRun {
		// Everything shares the run instance, an apply's calls included.
		req.Owner = RunOwner
	}
	s, l, release, err := c.admit(ctx, req)
	if err != nil {
		return nil, c.lister.scrubErr(err)
	}
	return &Opened{c: c, req: req, s: s, l: l, release: release}, nil
}

// Call sends the one tools/call of req to its server and returns the
// classified reply. A closed gate, a server that is off for the run or the
// turn, and an instance that fails to start each leave nothing sent.
func (c *Caller) Call(ctx context.Context, req CallRequest) mcp.CallReply {
	o, err := c.Open(ctx, req)
	if err != nil {
		return notSent(err)
	}
	return o.Call(ctx)
}

// Call sends the one tools/call of the opened request on the instance Open
// chose, compares nothing again, and releases the instance. A turn that ended
// or an engine that stopped since Open leaves nothing sent.
func (o *Opened) Call(ctx context.Context) mcp.CallReply {
	if o.released.Load() {
		return notSent(errors.New("mcp: the opened instance was released"))
	}
	defer o.Release()
	c, req, s, l := o.c, o.req, o.s, o.l
	if err := c.live(s.turn); err != nil {
		return c.scrub(notSent(err))
	}
	initFailed := false
	reply := l.inst.Call(ctx, func(ctx context.Context) mcp.CallReply {
		ex, err := c.exchange(ctx, req, l)
		if err != nil {
			initFailed = true
			return notSent(err)
		}
		return mcp.Call(ctx, ex, req.Tool, req.Args, mcp.CallOptions{})
	})
	switch {
	case reply.Kind == mcp.CallResult, reply.Kind == mcp.CallServerError, reply.Kind == mcp.CallProtocolError,
		reply.Kind == mcp.CallInputRequired, reply.Kind == mcp.CallTask:
	case reply.Kind == mcp.CallCancelled:
		// A turn instance is ended by Call; the run instance is left running.
	case reply.Kind == mcp.CallNotSent && !initFailed:
		// Nothing was sent to the instance: a closed gate, an ended instance.
	default:
		// The stream's state is unknown: the instance ends and the next call
		// starts another.
		s.unresolved = c.retire(l)
		s.cur = nil
	}
	if l.inst.Ended() && s.cur == l {
		s.unresolved = c.retire(l)
		s.cur = nil
	}
	return c.scrub(reply)
}

// scrub removes the values that reached a server's environment from the
// error of a reply.
func (c *Caller) scrub(r mcp.CallReply) mcp.CallReply {
	r.Err = c.lister.scrubErr(r.Err)
	return r
}

// live reports why no call is sent: the engine has stopped or the turn has
// ended.
func (c *Caller) live(turn string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return ErrStopped
	}
	if turn != "" && c.ended[turn] {
		return ErrTurnEnded
	}
	return nil
}

// slot returns the owner's slot for the server.
func (c *Caller) slot(req CallRequest) (*slot, error) {
	key := slotKey{req.Server, req.Owner}
	turn := TurnOf(req.Owner)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return nil, ErrStopped
	}
	if turn != "" && c.ended[turn] {
		return nil, ErrTurnEnded
	}
	s := c.slots[key]
	if s == nil {
		s = &slot{turn: turn, sem: make(chan struct{}, 1)}
		if c.slots == nil {
			c.slots = map[slotKey]*slot{}
		}
		c.slots[key] = s
	}
	return s, nil
}

// selfTest runs the server self-test before the first local instance of the
// turn and returns why local servers are off for the turn, or empty.
func (c *Caller) selfTest(ctx context.Context, turn string) string {
	run := c.lister.run.TurnSelfTest
	if run == nil {
		return ""
	}
	c.mu.Lock()
	if c.stopped || c.ended[turn] {
		// An ended turn runs no self-test and leaves no entry behind.
		c.mu.Unlock()
		return "turn_ended"
	}
	t := c.tests[turn]
	first := t == nil
	if first {
		t = &turnTest{done: make(chan struct{})}
		if c.tests == nil {
			c.tests = map[string]*turnTest{}
		}
		c.tests[turn] = t
	}
	c.mu.Unlock()
	if first {
		// The test is the turn's, not the call's: a call that times out does
		// not fail it, and the engine's stop interrupts it.
		sctx, cancel := context.WithTimeout(c.base, SelfTestTimeout)
		t.reason = run(sctx)
		cancel()
		if t.reason == "" && c.base.Err() != nil {
			t.reason = "turn_self_test_interrupted"
		}
		close(t.done)
	} else {
		select {
		case <-t.done:
		case <-ctx.Done():
			return "turn_self_test_interrupted"
		}
	}
	return t.reason
}

// BeginTurn runs the server self-test of the turn before its first local
// instance, the listing instances included, when a confined process would
// serve it: some server of servers is served confined for a turn recorded
// "none" (turnNone) or not. A turn recorded "none" whose servers all run
// unconfined runs none (v26 delta, section 6). The result is kept for the
// turn's listings and calls, so the test runs once and outside any listing's
// timeout.
func (c *Caller) BeginTurn(ctx context.Context, turnID string, turnNone bool, servers []config.MCPServer) {
	for _, cfg := range servers {
		if cfg.Transport == config.MCPTransportStdio && !c.lister.UnconfinedFor(cfg, turnNone) {
			c.selfTest(ctx, turnID)
			return
		}
	}
}

// turnSelfTest is selfTest for the turn of req, and nothing for an apply.
func (c *Caller) turnSelfTest(ctx context.Context, req CallRequest) string {
	if req.listing || req.Participant == applyParticipant || strings.HasPrefix(req.Owner, applyOwnerPrefix) {
		return ""
	}
	if req.unconfinedTurn() && req.Config.Instance != config.MCPInstanceRun {
		// A turn recorded "none" runs no server self-test for its own
		// unconfined instances (v26 delta, section 6). The run instance is
		// confined, so a call to it is held to the turn's self-test.
		return ""
	}
	return c.selfTest(ctx, req.TurnID)
}

// serve returns the owner's live instance, starting one when it has none or
// when the workspace copy is out of date. Nothing starts on a closed gate.
func (c *Caller) serve(ctx context.Context, req CallRequest, s *slot) (*live, error) {
	if s.unresolved != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnresolved, s.unresolved)
	}
	// The self-test is the turn's and holds for every call of the turn, those
	// served by an instance already running included: the run instance is
	// started once and called by turns of both states, so each turn's own
	// result must govern its calls. It runs once per turn, before the first
	// instance of the turn starts, and never for a turn that has ended or a
	// closed gate.
	if g := c.lister.run.Gate; g != nil {
		if err := g.Enter(); err != nil {
			return nil, err
		}
	}
	// An apply belongs to no turn that is open, so it runs no turn self-test;
	// the one of engine start covers it.
	if reason := c.turnSelfTest(ctx, req); reason != "" {
		if err := c.live(s.turn); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s: %s", mcp.ErrNotOffered, req.Server, reason)
	}
	if l := s.cur; l != nil && !l.inst.Ended() {
		if req.Workspace == nil {
			return l, nil
		}
		present, err := req.Workspace.Overlay()
		if err != nil {
			return nil, fmt.Errorf("mcp: overlay of the workspace copy: %w", err)
		}
		if l.view.OverlaySHA256 == present {
			return l, nil
		}
	}
	if s.cur != nil {
		// Ended after a cancelled call, or the overlay moved: the old process
		// must be confirmed gone before another reads its directories.
		old := s.cur
		if err := c.retire(old); err != nil {
			s.unresolved = err
			return nil, err
		}
		s.cur = nil
	}
	if err := c.live(s.turn); err != nil {
		return nil, err
	}
	l, err := c.start(ctx, req)
	if err != nil {
		if errors.Is(err, mcp.ErrContainmentUnverified) {
			// What may still run keeps its directories: nothing more starts
			// for this owner and server.
			s.unresolved = err
		}
		return nil, err
	}
	s.cur = l
	return l, nil
}

// start starts an instance for req with its own state directory, temporary
// directory and, for workspace = "scratch", workspace copy.
func (c *Caller) start(ctx context.Context, req CallRequest) (*live, error) {
	// A closed gate starts nothing, and must not make a directory either.
	if g := c.lister.run.Gate; g != nil {
		if err := g.Enter(); err != nil {
			return nil, err
		}
	}
	kind, owner := mcp.TurnInstance, req.Participant
	sr := mcp.StateRequest{Server: req.Server, Kind: kind, State: req.Config.State, Participant: req.Participant}
	if req.Config.Instance == config.MCPInstanceRun {
		kind, owner = mcp.RunInstance, ""
		sr.Kind, sr.Participant = kind, ""
	} else {
		if strings.HasPrefix(req.Owner, applyOwnerPrefix) {
			// An apply instance has no workspace; its state directory is
			// keyed by the staging author.
			kind, owner = mcp.ApplyInstance, req.Owner
			sr.Kind, sr.Participant = kind, req.Author
			req.Workspace = nil
		}
		sum := sha256.Sum256([]byte(req.WorkspaceRoot))
		sr.WorkspaceHash = hex.EncodeToString(sum[:])
	}
	state, err := c.lister.dirs.Acquire(sr)
	if err != nil {
		return nil, fmt.Errorf("mcp: state directory of server %q: %w", req.Server, err)
	}
	l := &live{state: state}
	fail := func(err error) (*live, error) {
		c.remove(l)
		return nil, err
	}
	if l.tmp, err = os.MkdirTemp(c.lister.run.TempRoot, "mcp-instance-"); err != nil {
		return fail(fmt.Errorf("mcp: temporary directory of server %q: %w", req.Server, err))
	}
	l.tmp = filepath.Clean(l.tmp)
	rec := mcp.InstanceRecord{Server: req.Server, Kind: kind, Owner: owner, TempDir: l.tmp}
	if req.Workspace != nil {
		if l.wsDir, err = os.MkdirTemp(c.lister.run.TempRoot, "mcp-workspace-"); err != nil {
			return fail(fmt.Errorf("mcp: workspace directory of server %q: %w", req.Server, err))
		}
		l.wsDir = filepath.Clean(l.wsDir)
		if l.view, err = req.Workspace.Build(l.wsDir); err != nil {
			return fail(fmt.Errorf("mcp: build workspace copy of server %q: %w", req.Server, err))
		}
		rec.WorkspaceDir = l.wsDir
	}
	unconfined := kind == mcp.TurnInstance && !c.lister.backendNone() && req.unconfinedTurn()
	inst, err := c.lister.instances.Open(ctx, mcp.InstanceRequest{InstanceRecord: state.For(rec), Unconfined: unconfined})
	if err != nil {
		if errors.Is(err, mcp.ErrContainmentUnverified) {
			// What may still run keeps its directories until it is confirmed
			// gone.
			return nil, fmt.Errorf("mcp: start server %q: %w", req.Server, err)
		}
		return fail(fmt.Errorf("mcp: start server %q: %w", req.Server, err))
	}
	l.inst = inst
	l.stream = &wire.Stream{Messages: wire.NewLineReader(inst.Stdout(), wire.DefaultLimits())}
	return l, nil
}

// exchange returns the exchange that carries the call over l's pipes under
// the revision of req. Under the legacy revision the instance is initialized
// once, on its first call.
func (c *Caller) exchange(ctx context.Context, req CallRequest, l *live) (mcp.Exchange, error) {
	switch req.Revision {
	case mcp.CurrentRevision:
		l.revision = req.Revision
		return client.CurrentStdioCall(l.inst.Stdin(), l.stream, c.ids.Add(1), c.info), nil
	case mcp.LegacyRevision:
		if l.legacy == nil {
			sess, err := client.OpenLegacyStdioContext(ctx, l.inst.Stdin(), l.stream, c.info)
			if err != nil {
				// The call was not sent; the session's state is unknown.
				return mcp.Exchange{}, fmt.Errorf("mcp: initialize server %q: %w", req.Server, err)
			}
			l.revision, l.legacy = req.Revision, sess
		}
		return client.LegacyStdioCall(l.legacy), nil
	}
	return mcp.Exchange{}, fmt.Errorf("mcp: no call under revision %q", req.Revision)
}

// retire ends l's instance through the termination sequence and, once the
// backend has confirmed that nothing of it remains, removes its directories.
// An instance that cannot be confirmed gone keeps them, and the error says so.
func (c *Caller) retire(l *live) error {
	if l == nil || l.inst == nil {
		return nil
	}
	err := l.inst.End()
	if err != nil {
		return err
	}
	l.once.Do(func() { c.remove(l) })
	return nil
}

// remove releases the state directory and removes the temporary directory
// and workspace copy of l, and the supervisor lock beside the former.
func (c *Caller) remove(l *live) {
	if l.state != nil {
		_ = l.state.Release()
	}
	for _, d := range []string{l.wsDir, l.tmp} {
		if d != "" {
			_ = os.RemoveAll(d)
		}
	}
	if l.tmp != "" {
		_ = os.Remove(mcp.InstanceLock(l.tmp))
		_ = os.Remove(mcp.InstanceUnconfined(l.tmp))
	}
}

// EndTurn ends the instances of the turn's participants, removes their
// directories, and starts no other for the turn. A call in flight is bounded
// by its own context, which ends with the turn; its instance ends when it
// returns.
func (c *Caller) EndTurn(turnID string) {
	c.mu.Lock()
	if c.ended == nil {
		c.ended = map[string]bool{}
	}
	if !c.ended[turnID] {
		c.ended[turnID] = true
		c.endedLog = append(c.endedLog, turnID)
		if len(c.endedLog) > maxEndedTurns {
			delete(c.ended, c.endedLog[0])
			c.endedLog = c.endedLog[1:]
		}
	}
	delete(c.tests, turnID)
	c.mu.Unlock()
	c.endSlots(func(_ slotKey, s *slot) bool { return s.turn == turnID })
}

// EndApply ends the apply instances of the apply of turnID, removes their
// directories, and leaves the turn's own instances alone. A later apply of
// the turn starts new ones.
func (c *Caller) EndApply(turnID string) {
	owner := ApplyOwner(turnID)
	c.endSlots(func(k slotKey, _ *slot) bool { return k.owner == owner })
}

// endSlots ends the instances of every slot match accepts.
func (c *Caller) endSlots(match func(slotKey, *slot) bool) {
	c.mu.Lock()
	mine := map[slotKey]*slot{}
	for k, s := range c.slots {
		if match(k, s) {
			mine[k] = s
		}
	}
	c.mu.Unlock()
	// The slots stay in c.slots until their instances have ended, so that a
	// Stop arriving meanwhile sees them and waits for the termination in
	// progress rather than returning while a process is still alive.
	for k, s := range mine {
		c.endSlot(s)
		c.mu.Lock()
		if c.slots[k] == s {
			delete(c.slots, k)
		}
		c.mu.Unlock()
	}
}

// Stop ends every instance of the run: the turns' and the run instance. No
// call starts one afterwards. A turn instance whose EndTurn is still running
// is waited for: Stop returns only once its termination sequence has.
func (c *Caller) Stop() error {
	c.mu.Lock()
	c.stopped = true
	slots := make([]*slot, 0, len(c.slots))
	for _, s := range c.slots {
		slots = append(slots, s)
	}
	c.mu.Unlock()
	c.cancel()
	for _, s := range slots {
		c.endSlot(s)
	}
	return c.lister.instances.EndRun()
}

// endSlot ends the slot's instance once the call in flight, if any, has
// returned: it waits for the slot's semaphore, and a call is bounded by its
// own context.
func (c *Caller) endSlot(s *slot) {
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	if err := c.retire(s.cur); err != nil {
		s.unresolved = err
		return
	}
	s.cur = nil
}

// TurnOf is the turn an owner named "turn:<id>/<participant>" belongs to, or
// "" for any other owner.
func TurnOf(owner string) string {
	rest, ok := strings.CutPrefix(owner, "turn:")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return id
}
