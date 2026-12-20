package mcp

// This file owns the local server process (v9 delta, section 6,
// "Instances", "Cancelling a call" and "Termination"). An instance is one
// server process with one owner. It starts when its owner first needs it and
// ends when its owner does; the start is journaled before the process starts
// and the end only once the backend has confirmed that nothing of the
// instance remains. The protocol is carried by the instance's standard input
// and output; its standard error goes to a bounded sink and to no model.
//
// This package imports no network or process package, so the sandbox, the
// journal and the run's gate arrive as the small interfaces and functions
// below; package local binds them to the real ones. State directories, the
// workspace copy, the proxy and what follows an unverified containment are
// other tasks': the caller hands in the directories and the start.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Instance kinds (section 6); the strings are the journal's.
const (
	TurnInstance    = "turn"
	ApplyInstance   = "apply"
	ListingInstance = "listing"
	RunInstance     = "run"
)

// ServerProcess is a started server: its standard input, standard output and
// standard error are three separate pipes to the engine, and everything it
// started is contained until ConfirmEmpty returns nil.
type ServerProcess interface {
	// Stdin is the pipe to the server's standard input.
	Stdin() io.WriteCloser
	// Stdout is the pipe from the server's standard output.
	Stdout() io.ReadCloser
	// Stderr is the pipe from the server's standard error.
	Stderr() io.ReadCloser
	// Terminate signals everything contained with sig, without waiting.
	Terminate(sig syscall.Signal) error
	// ConfirmEmpty returns nil only once nothing contained remains.
	ConfirmEmpty(ctx context.Context) error
}

// InstanceRecord is what is journaled of an instance when it starts.
type InstanceRecord struct {
	Server string
	// Kind is TurnInstance, ApplyInstance, ListingInstance or RunInstance.
	Kind string
	// Owner is the participant, apply operation or listing that owns the
	// instance; empty for the run instance.
	Owner string
	// StateDir, TempDir and WorkspaceDir are the directories the instance
	// uses; one it has none of is empty.
	StateDir, TempDir, WorkspaceDir string
	// StateKey is the key of the persistent state directory the instance
	// holds; empty when it holds none. StateDir.For sets both.
	StateKey string
}

// InstanceJournal records instances.
type InstanceJournal interface {
	// Started journals mcp_instance_started and returns the instance's id.
	Started(rec InstanceRecord) (id string, err error)
	// Ended journals mcp_instance_ended.
	Ended(id string) error
	// ContainmentFailed journals that the instance was not confirmed gone.
	ContainmentFailed(id, detail string) error
}

// Gate is the run's execution gate (v7, section 3, "Containment
// unverified").
type Gate interface {
	// Enter returns nil while the gate is open.
	Enter() error
	// Start runs start while holding the gate open, and returns an error
	// without calling it on a closed gate: a close cannot return while
	// start runs.
	Start(start func() error) error
}

var (
	// ErrNotOffered is wrapped by the error of a server that is not offered
	// for the turn: it failed to start, or did not answer discovery and
	// listing within its timeout.
	ErrNotOffered = errors.New("mcp: server not offered")
	// ErrInstanceEnded is the error of a call to an instance that has ended.
	ErrInstanceEnded = errors.New("mcp: instance has ended")
	// ErrContainmentUnverified is wrapped by the error of an end that the
	// backend did not confirm within the cleanup deadline. The failure is
	// journaled and the instance stays unresolved.
	ErrContainmentUnverified = errors.New("mcp: instance containment unverified")
)

// Instances starts and ends the instances of one run. It is safe for
// concurrent use. Journal and Start are required.
type Instances struct {
	// Journal records every instance.
	Journal InstanceJournal
	// BeforeStart, when set, is called before an instance's start is
	// journaled, for a request that has a workspace copy: it journals the
	// file-holding marks, which must be in the journal before the copy is
	// opened to a process. A start without a copy is no exposure and calls
	// nothing. An error starts nothing.
	BeforeStart func(req InstanceRequest) error
	// Gate holds every server process start, which runs inside Gate.Start,
	// and is checked immediately before every call sent to one; nil is a
	// gate that stays open.
	Gate Gate
	// Start starts the process of one instance, under the server policy,
	// with standard input, output and error as three pipes. It is called
	// after the instance's start is journaled, inside the gate. When it
	// fails after a process exists it returns that process with the error,
	// and the process is ended like any instance, its pipes unused.
	Start func(ctx context.Context, req InstanceRequest) (ServerProcess, error)
	// Terminate runs v7's one sequence on p (SIGTERM, the grace period,
	// SIGKILL, the cleanup deadline) and reports whether the backend
	// confirmed that nothing remains.
	Terminate func(p ServerProcess) (confirmed bool)
	// Stderr makes the bounded sink the server's standard error is copied
	// to (mcp.max_stderr_bytes); nil discards it.
	Stderr func(server string) io.Writer
	// Unconfined is v7's displayed line when the run is under
	// sandbox = "none", and empty otherwise. A server then runs unconfined
	// and Notice receives that line naming the server, once for each
	// server.
	Unconfined string
	// TurnUnconfined is the same line, for a run whose instances are
	// confined unless their request says otherwise: an instance whose
	// request has Unconfined set runs unconfined and Notice receives it,
	// naming the server (v26 delta, section 6). Empty means no request can
	// be unconfined.
	TurnUnconfined string
	// Notice receives UnconfinedLine; nil drops it.
	Notice func(line string)

	mu      sync.Mutex
	run     map[string]*runSlot
	stopped bool // EndRun has run: no run instance starts after it
	noticed map[string]bool
}

// runSlot holds the run instance of one server.
type runSlot struct {
	mu   sync.Mutex // held while the instance is being started
	inst *Instance
}

// InstanceRequest says what to start.
type InstanceRequest struct {
	InstanceRecord
	// ID is the instance's journal id. Open sets it, after the start is
	// journaled and before Instances.Start is called.
	ID string
	// Unconfined is set for an instance that runs unconfined in a run whose
	// instances are otherwise confined: a turn instance or the turn's
	// listing instance of a turn recorded "none" (v26 delta, section 6).
	// The run instance is never unconfined by a request, and Open clears it.
	Unconfined bool
	// Args is passed through to Instances.Start unchanged, for the caller's
	// spec: the argument vector, environment and system locations.
	Args any
}

// UnconfinedLine is the line shown for a server that runs unconfined: v7's
// line, naming the server.
func UnconfinedLine(server, line string) string {
	return fmt.Sprintf("mcp server %q: %s", server, line)
}

func (m *Instances) enter() error {
	if m.Gate == nil {
		return nil
	}
	return m.Gate.Enter()
}

// start runs fn inside the gate; nil is a gate that stays open.
func (m *Instances) start(fn func() error) error {
	if m.Gate == nil {
		return fn()
	}
	return m.Gate.Start(fn)
}

// Open starts one instance. The gate is entered immediately before the
// process starts; a closed gate starts nothing. The start is journaled
// first. For the run instance Open returns the one already running for the
// server, if there is one.
func (m *Instances) Open(ctx context.Context, req InstanceRequest) (*Instance, error) {
	if req.Kind != RunInstance {
		return m.open(ctx, req)
	}
	// One process for the engine's life, under the roster's setting alone.
	req.Unconfined = false
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil, ErrInstanceEnded
	}
	if m.run == nil {
		m.run = map[string]*runSlot{}
	}
	slot := m.run[req.Server]
	if slot == nil {
		slot = &runSlot{}
		m.run[req.Server] = slot
	}
	m.mu.Unlock()
	slot.mu.Lock()
	defer slot.mu.Unlock()
	// EndRun takes slot.mu after setting stopped, so either it waits for this
	// start and ends the instance, or this sees stopped and starts nothing.
	m.mu.Lock()
	stopped := m.stopped
	m.mu.Unlock()
	if stopped {
		return nil, ErrInstanceEnded
	}
	if slot.inst != nil && !slot.inst.Ended() {
		return slot.inst, nil
	}
	inst, err := m.open(ctx, req)
	if err != nil {
		return nil, err
	}
	slot.inst = inst
	return inst, nil
}

func (m *Instances) open(ctx context.Context, req InstanceRequest) (*Instance, error) {
	if m.Journal == nil || m.Start == nil || m.Terminate == nil {
		return nil, errors.New("mcp: instances need a journal, a start and a termination")
	}
	if err := m.enter(); err != nil {
		return nil, err
	}
	if m.BeforeStart != nil && req.WorkspaceDir != "" {
		if err := m.BeforeStart(req); err != nil {
			return nil, fmt.Errorf("mcp: mark server %q file-holding: %w", req.Server, err)
		}
	}
	// The supervisor lock exists, empty, before the instance is journaled:
	// recovery reads an empty one as nothing started, and a journaled
	// instance with none as one whose start it cannot account for.
	// An instance that runs unconfined in a run whose instances are
	// otherwise confined is marked so, beside its lock and before it is
	// journaled, so that recovery ends it with the backend that started it.
	mark := ""
	if req.TempDir != "" && req.Unconfined && m.Unconfined == "" && m.TurnUnconfined != "" {
		mark = InstanceUnconfined(req.TempDir)
		f, err := os.OpenFile(mark, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("mcp: unconfined mark: %w", err)
		}
		_ = f.Close()
	}
	lock := ""
	if req.TempDir != "" {
		lock = InstanceLock(req.TempDir)
		f, err := os.OpenFile(lock, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if mark != "" {
				_ = os.Remove(mark)
			}
			return nil, fmt.Errorf("mcp: supervisor lock: %w", err)
		}
		_ = f.Close()
	}
	id, err := m.Journal.Started(req.InstanceRecord)
	if err != nil {
		for _, f := range []string{lock, mark} {
			if f != "" {
				_ = os.Remove(f)
			}
		}
		return nil, fmt.Errorf("mcp: journal instance start: %w", err)
	}
	inst := &Instance{mgr: m, id: id, server: req.Server, kind: req.Kind, done: make(chan struct{})}
	// The process starts inside the gate: it may have closed while the
	// start was being recorded, and a close that returns while the process
	// is being started would let it begin after the close.
	req.ID = id
	var proc ServerProcess
	started := false
	err = m.start(func() error {
		started = true
		var err error
		proc, err = m.Start(ctx, req)
		return err
	})
	if !started {
		_ = inst.finish()
		return nil, err
	}
	if err != nil {
		err = fmt.Errorf("mcp: start server %q: %w", req.Server, err)
		if proc != nil {
			// A process exists: the end is journaled only once the backend
			// confirms that nothing remains.
			inst.proc = proc
			return nil, errors.Join(err, inst.End())
		}
		// Nothing started, so nothing remains.
		_ = inst.finish()
		return nil, err
	}
	inst.proc = proc
	inst.stdin, inst.stdout = proc.Stdin(), proc.Stdout()
	if m.Stderr != nil {
		inst.stderr = m.Stderr(req.Server)
	}
	if inst.stderr == nil {
		inst.stderr = io.Discard
	}
	go func(r io.Reader) { _, _ = io.Copy(inst.stderr, r) }(proc.Stderr())
	line := m.Unconfined
	if line == "" && req.Unconfined {
		line = m.TurnUnconfined
	}
	if line != "" {
		inst.unconfined = true
		m.mu.Lock()
		if m.noticed == nil {
			m.noticed = map[string]bool{}
		}
		first := !m.noticed[req.Server]
		m.noticed[req.Server] = true
		m.mu.Unlock()
		if first && m.Notice != nil {
			m.Notice(UnconfinedLine(req.Server, line))
		}
	}
	return inst, nil
}

// Offer lists a server: it opens a listing instance for it, runs list on it,
// and ends it. For a request of kind RunInstance the list runs on the shared
// run instance, which is left running unless the server is not offered.
// A server that fails to start, or does not finish list within timeout
// (zero waits without bound), is not offered: the error wraps ErrNotOffered.
// At the timeout the instance is ended, which ends any read still waiting.
func Offer[T any](ctx context.Context, m *Instances, req InstanceRequest, timeout time.Duration, list func(ctx context.Context, inst *Instance) (T, error)) (T, error) {
	var zero T
	run := req.Kind == RunInstance
	if !run {
		req.Kind = ListingInstance
		if req.Owner == "" {
			req.Owner = "listing"
		}
	}
	inst, err := m.Open(ctx, req)
	if err != nil {
		return zero, fmt.Errorf("%w: %s: %w", ErrNotOffered, req.Server, err)
	}
	lctx, cancel := ctx, context.CancelFunc(func() {})
	if timeout > 0 {
		lctx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := list(lctx, inst)
		ch <- result{v, err}
	}()
	var res result
	select {
	case res = <-ch:
	case <-lctx.Done():
		// A result that raced the bound still counts.
		select {
		case res = <-ch:
		default:
			res.err = lctx.Err()
		}
	}
	var endErr error
	if !run || res.err != nil {
		// A run server that did not answer is in an unknown state: it ends
		// and the next use starts a new one.
		endErr = inst.End()
	}
	if res.err != nil {
		return zero, errors.Join(fmt.Errorf("%w: %s: %w", ErrNotOffered, req.Server, res.err), endErr)
	}
	if endErr != nil {
		return zero, endErr
	}
	return res.v, nil
}

// EndRun ends every run instance, at engine stop.
func (m *Instances) EndRun() error {
	m.mu.Lock()
	m.stopped = true
	slots := make([]*runSlot, 0, len(m.run))
	for _, s := range m.run {
		slots = append(slots, s)
	}
	m.mu.Unlock()
	var all []*Instance
	for _, s := range slots {
		s.mu.Lock() // waits for a start in progress
		if s.inst != nil {
			all = append(all, s.inst)
		}
		s.mu.Unlock()
	}
	var errs []error
	for _, i := range all {
		errs = append(errs, i.End())
	}
	return errors.Join(errs...)
}

// Instance is one server process with one owner.
type Instance struct {
	mgr        *Instances
	id, server string
	kind       string
	proc       ServerProcess
	stdin      io.WriteCloser
	stdout     io.ReadCloser
	stderr     io.Writer
	unconfined bool

	mu     sync.Mutex
	ended  bool
	done   chan struct{}
	endErr error
}

// ID is the instance's journal id.
func (i *Instance) ID() string { return i.id }

// Server is the server's name.
func (i *Instance) Server() string { return i.server }

// Kind is TurnInstance, ApplyInstance, ListingInstance or RunInstance.
func (i *Instance) Kind() string { return i.kind }

// Unconfined reports whether the instance runs unconfined: the run's
// sandbox is "none", or its request was for an unconfined instance.
func (i *Instance) Unconfined() bool { return i.unconfined }

// Stdin is the pipe the engine writes protocol messages to.
func (i *Instance) Stdin() io.Writer { return i.stdin }

// Stdout is the server's standard output, which carries the protocol and
// nothing else.
func (i *Instance) Stdout() io.Reader { return i.stdout }

// Stderr is the sink the server's standard error is copied to. It is for the
// engine's log; no model is given it.
func (i *Instance) Stderr() io.Writer { return i.stderr }

// Ended reports whether the instance has ended, confirmed or not.
func (i *Instance) Ended() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.ended
}

// Call sends one call through send, which carries it over the instance's
// pipes. The run's gate is checked immediately before: a closed gate sends
// nothing and the reply is CallNotSent. A call that times out or is
// abandoned is cancelled by send as section 3 has it; a turn or apply
// instance is then ended, since its state is unknown, and a later call needs
// a new one. The run instance is left running; a listing instance is the
// listing's to end.
func (i *Instance) Call(ctx context.Context, send func(ctx context.Context) CallReply) CallReply {
	if err := i.mgr.enter(); err != nil {
		return CallReply{Kind: CallNotSent, Err: err}
	}
	if i.Ended() {
		return CallReply{Kind: CallNotSent, Err: ErrInstanceEnded}
	}
	reply := send(ctx)
	if reply.Kind == CallCancelled && (i.kind == TurnInstance || i.kind == ApplyInstance) {
		_ = i.End()
	}
	return reply
}

// End ends the instance by v7's one sequence. Only a confirmation is
// journaled as ended; without one the failure is journaled, the instance
// stays unresolved and the error wraps ErrContainmentUnverified. End may be
// called again and returns the first outcome.
func (i *Instance) End() error {
	i.mu.Lock()
	if i.ended {
		i.mu.Unlock()
		<-i.done
		return i.endErr
	}
	i.ended = true
	i.mu.Unlock()
	defer close(i.done)

	if i.stdin != nil {
		_ = i.stdin.Close()
	}
	var err error
	if i.proc != nil {
		if i.mgr.Terminate(i.proc) {
			err = i.finish()
		} else {
			err = errors.Join(
				fmt.Errorf("%w: %s", ErrContainmentUnverified, i.server),
				i.mgr.Journal.ContainmentFailed(i.id, "containment not confirmed within the cleanup deadline"),
			)
		}
	}
	i.endErr = err
	return err
}

// finish journals the end of an instance nothing of which remains.
func (i *Instance) finish() error {
	if err := i.mgr.Journal.Ended(i.id); err != nil {
		return fmt.Errorf("mcp: journal instance end: %w", err)
	}
	return nil
}

// InstanceLock is the supervisor lock file of the instance whose temporary
// directory is tempDir. It sits beside the directory, outside it, so recovery
// finds it from the journaled instance alone.
func InstanceLock(tempDir string) string {
	return filepath.Clean(tempDir) + ".supervisor.lock"
}

// InstanceUnconfined is the mark, beside the lock, of an instance whose
// temporary directory is tempDir and that runs unconfined in a run whose
// instances are otherwise confined: a turn's own instance of a turn recorded
// "none" (v26 delta, section 6). Recovery reads it to end the instance with
// the backend that started it; it is removed with the lock.
func InstanceUnconfined(tempDir string) string {
	return filepath.Clean(tempDir) + ".unconfined"
}
