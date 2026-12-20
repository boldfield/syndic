package local

// The call of a tool of a local server (v9 delta, section 3, "One send", and
// section 6, "Instances", "State directories", "The workspace copy",
// "Cancelling a call" and "Termination"; v26 delta, section 6, "Which
// process serves"). A Caller owns the instances of calls: with
// instance = "turn" each participant's turn has instances of its own, ended
// when the turn is, which run in the turn's recorded state; with
// instance = "run" one instance, the lister's, serves every owner and every
// listing of the engine's under the roster's sandbox, and ends at engine
// stop. The instances are started through the run's mcp.Instances, so the
// gate, the journal and the termination sequence are the ones every instance
// has.
//
// mcp.TurnWorkspace is not used for workspace = "scratch": it starts the
// instance inside the send, so its start would follow the call's record,
// and it rebuilds one fixed directory where each instance here has a fresh
// copy, state directory and temporary directory of its own. Open does the
// same comparison, end and rebuild ahead of the record, so the record names
// the view of the instance that serves the call.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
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
	// Unconfined says the turn is recorded none (v26 delta, section 6): the
	// turn's own instance of a server whose instance is "turn" runs
	// unconfined, with no self-test, no proxy and no credential. A call to
	// a server whose instance is "run" reaches the run instance, which runs
	// under the roster's sandbox whatever the turn records.
	Unconfined bool
	// WorkspaceRoot is the conversation's workspace root.
	WorkspaceRoot string
	// Author is, for an apply (an Owner of ApplyOwner(turn)), the author
	// whose turn staged the effects; the apply instance's state directory is
	// keyed by it.
	Author string
	// Workspace builds the workspace copy of a server with
	// workspace = "scratch".
	Workspace *mcp.WorkspaceSource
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

	mu       sync.Mutex
	slots    map[slotKey]*slot
	ended    map[string]bool // turns whose owners start nothing more
	endedLog []string
	stopped  bool
}

// maxEndedTurns bounds how many ended turns are remembered.
const maxEndedTurns = 4096

type slotKey struct{ server, owner string }

// NewCaller returns the caller of a run's local servers, over its lister.
func NewCaller(l *Lister) *Caller {
	return &Caller{lister: l}
}

func notSent(err error) mcp.CallReply { return mcp.CallReply{Kind: mcp.CallNotSent, Err: err} }

// admit runs the checks every call and every open shares, takes the owner's
// slot and returns the owner's live instance, starting one when it has none.
// The slot's semaphore is held on return and released by the returned func.
func (c *Caller) admit(ctx context.Context, req CallRequest) (*slot, *live, func(), error) {
	if req.Config.Transport != config.MCPTransportStdio {
		return nil, nil, nil, fmt.Errorf("mcp: server %q is not a local server", req.Server)
	}
	if reason := c.lister.OffFor(req.Config, req.Unconfined); reason != "" {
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
	// The self-test runs before the turn's first confined instance, and
	// never for a turn that has ended or a closed gate; the run instance is
	// tested for each turn that reaches it, running or not.
	if err := c.lister.gate(); err != nil {
		release()
		return nil, nil, nil, err
	}
	if reason := c.turnSelfTest(ctx, req); reason != "" {
		release()
		if err := c.live(s.turn); err != nil {
			return nil, nil, nil, err
		}
		return nil, nil, nil, fmt.Errorf("%w: %s: %s", mcp.ErrNotOffered, req.Server, reason)
	}
	if err := c.live(s.turn); err != nil {
		release()
		return nil, nil, nil, err
	}
	l, err := c.lister.serve(ctx, s, req)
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
		ex, err := c.lister.exchange(ctx, req.Server, req.Revision, l)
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
		s.unresolved = c.lister.retire(l)
		s.cur = nil
	}
	if l.inst.Ended() && s.cur == l {
		s.unresolved = c.lister.retire(l)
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

// slot returns the owner's slot for the server: the lister's run slot for
// the run instance, which every owner and the engine's listings share, and
// otherwise the owner's own.
func (c *Caller) slot(req CallRequest) (*slot, error) {
	if req.Owner == RunOwner {
		if err := c.live(""); err != nil {
			return nil, err
		}
		return c.lister.runSlot(req.Server)
	}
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

// turnSelfTest runs the turn's server self-test for a call whose instance
// is confined, and returns why local servers are off for the turn, or empty.
// An apply belongs to no turn that is open and runs none; the one of engine
// start covers it. A turn recorded none runs none for its own instances,
// which are unconfined, and does for the run instance, whose one process is
// confined (v26 delta, section 6). A turn that has ended runs none either,
// and leaves no entry behind: its own instances are refused before this
// (live), and a call of its that still reaches the run instance, which is
// the run's and is left running when the turn ends, is served as an apply's
// is, under the self-test of engine start.
func (c *Caller) turnSelfTest(ctx context.Context, req CallRequest) string {
	if req.Participant == applyParticipant || strings.HasPrefix(req.Owner, applyOwnerPrefix) {
		return ""
	}
	if c.lister.unconfinedFor(req.Config, req.Unconfined) {
		return ""
	}
	c.mu.Lock()
	ended := c.stopped || c.ended[req.TurnID]
	c.mu.Unlock()
	if ended {
		if req.Owner == RunOwner {
			return ""
		}
		return "turn_ended"
	}
	return c.lister.selfTest(ctx, req.TurnID)
}

// EndTurn ends the instances of the turn's participants, removes their
// directories, forgets the turn's self-test and starts no other for the
// turn. A call in flight is bounded by its own context, which ends with the
// turn; its instance ends when it returns. The run instance is not the
// turn's and is left running.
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
	c.mu.Unlock()
	c.lister.endTurn(turnID)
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
		c.lister.endSlot(s)
		c.mu.Lock()
		if c.slots[k] == s {
			delete(c.slots, k)
		}
		c.mu.Unlock()
	}
}

// Stop ends every instance of the run: the turns', the applies' and the run
// instances. No call starts one afterwards. A turn's server self-test in
// progress is interrupted first: it holds the slot of the call that asked
// for it, and Stop waits for the slots, so it would otherwise wait out the
// self-test's bound. A turn instance whose EndTurn is still running is waited
// for: Stop returns only once its termination sequence has.
func (c *Caller) Stop() error {
	c.mu.Lock()
	c.stopped = true
	slots := make([]*slot, 0, len(c.slots))
	for _, s := range c.slots {
		slots = append(slots, s)
	}
	c.mu.Unlock()
	c.lister.interrupt()
	for _, s := range slots {
		c.lister.endSlot(s)
	}
	return c.lister.Stop()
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
