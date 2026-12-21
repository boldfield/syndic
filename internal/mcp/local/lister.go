package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/wire"
	"github.com/boldfield/syndic/internal/sandbox"
)

// RunConfig is what the lister of a run is built from. NewRun fills it from
// the roster; the daemon and the command line both reach it that way.
type RunConfig struct {
	// Launcher builds each instance's spec.
	Launcher *Launcher
	// Backend, Sequence and Gate are the run's sandbox backend, termination
	// sequence and execution gate.
	Backend  sandbox.Backend
	Sequence sandbox.Sequence
	Gate     *sandbox.Gate
	// Unconfined is the run's unconfined backend: under a roster whose
	// sandbox is "required" it starts the instances a turn recorded none
	// owns (v26 delta, section 6). Nil leaves them to Backend.
	Unconfined sandbox.Backend
	// Journal records the instances.
	Journal *journal.Store
	// StderrLimit is mcp.max_stderr_bytes; zero takes the design's value.
	StderrLimit int
	// Notice receives the line for a server that runs unconfined.
	Notice func(line string)
	// BeforeStart is Config.BeforeStart.
	BeforeStart func(req mcp.InstanceRequest) error
	// StateRoot holds the instances' state directories.
	StateRoot string
	// TempRoot is where each instance's temporary directory is made; empty
	// means os.TempDir().
	TempRoot string
	// Off returns why local servers are not offered for the run: an
	// unsupported backend or a failed self-test. Empty means they are. It is
	// asked before anything confined is started; an instance that runs
	// unconfined is not held by it (OffFor).
	Off func() string
	// TurnSelfTest runs the server self-test before the first confined
	// local instance of a turn and returns why local servers are unoffered
	// for that turn, or empty. Nil runs none.
	TurnSelfTest func(ctx context.Context) string
}

// NewConfig assembles Config, the instances' binding, from a run's
// configuration.
func NewConfig(c RunConfig) Config {
	return Config{
		Backend:     c.Backend,
		Unconfined:  c.Unconfined,
		Sequence:    c.Sequence,
		Gate:        c.Gate,
		Journal:     c.Journal,
		StderrLimit: c.StderrLimit,
		Launch:      c.Launcher.Launch,
		Scrub:       c.Launcher.Scrub,
		Notice:      c.Notice,
		BeforeStart: c.BeforeStart,
	}
}

// ListRequest says whose a listing of the engine's is and the state it runs
// in (v26 delta, section 6, "Which process serves").
type ListRequest struct {
	// TurnID is the turn the listing is made for, the engine's listing
	// before the turn; empty for a listing that belongs to no turn, the
	// engine's at start.
	TurnID string
	// Unconfined says the turn is recorded none. The turn's listing of a
	// server whose instance is "turn" then runs unconfined, by the run's
	// unconfined backend, under a roster whose sandbox is "required" as
	// under "none". The run instance of a server whose instance is "run"
	// is not affected: it runs under the roster's sandbox for turns of
	// either state.
	Unconfined bool
}

// PolicyHash is the hash of the sandbox policy an instance of the local
// server cfg runs under for a turn recorded required, or for no turn (v9
// delta, section 6, "Policy"), as its identity binds it. It names the
// per-instance directories by role, so it is the same for every instance of
// the server in that state. Under the unsandboxed backend every instance is
// unconfined and the hash is that of the unconfined document (v26 delta,
// section 6).
func (l *Lister) PolicyHash(cfg config.MCPServer) (string, error) {
	return l.PolicyHashFor(cfg, false)
}

// PolicyHashFor is the hash of the sandbox policy of the process that serves
// a turn whose recorded state is given by turnNone (v26 delta, section 6,
// "Server identity"): for a server whose instance is "turn", the unconfined
// policy's hash for a turn recorded none and the confined one for a
// sandboxed turn; for a server whose instance is "run", the hash of the
// policy the roster gives the run instance, the same for turns of either
// state. The identity is that of the process, never of the turn that asked.
func (l *Lister) PolicyHashFor(cfg config.MCPServer, turnNone bool) (string, error) {
	var ws string
	if cfg.Workspace == config.MCPWorkspaceScratch {
		ws = "workspace"
	}
	names := make([]string, 0, len(cfg.Env))
	for n := range cfg.Env {
		names = append(names, n)
	}
	confined := !l.unconfinedFor(cfg, turnNone)
	_, hash, err := sandbox.ServerPolicyDocument(sandbox.ServerConfig{
		System: l.run.Launcher.System, StateDir: "state", TempDir: "tmp", WorkspaceDir: ws,
		NetworkAllow: cfg.NetworkAllow, EnvNames: names,
	}, confined)
	return hash, err
}

// Lister lists local servers and holds what the run shares among its
// listings and calls: for a server whose instance is "turn" each listing
// opens a listing instance, lists the tools and ends it; for a server whose
// instance is "run" every listing of the engine's goes to the one run
// instance, which the run's calls share (v9 delta, section 6; v26 delta,
// section 6, "Which process serves"). It also holds each turn's server
// self-test, run once before the turn's first confined instance.
type Lister struct {
	run       RunConfig
	instances *mcp.Instances
	dirs      *mcp.StateDirs
	info      client.ClientInfo

	// base ends at Stop; a turn's self-test runs under it, not under the
	// listing or call that asked for it.
	base   context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	shared  map[string]*slot // the run instance of each server, by name
	tests   map[string]*turnTest
	stopped bool

	// beforeSlotWait, when set, is told which server's run slot a listing
	// is about to wait for. It is nil in the daemon and exists for tests of
	// what a listing meets once it has the slot: a gate that closed while
	// it waited.
	beforeSlotWait func(server string)
}

// NewLister returns the lister of a run.
func NewLister(c RunConfig) *Lister {
	base, cancel := context.WithCancel(context.Background())
	return &Lister{
		run: c, instances: New(NewConfig(c)), dirs: &mcp.StateDirs{Root: c.StateRoot},
		info: client.DefaultClientInfo(), base: base, cancel: cancel,
	}
}

// none reports whether the run is under sandbox = "none", where every
// instance runs unconfined.
func (l *Lister) none() bool {
	return l.run.Backend != nil && l.run.Backend.Name() == sandbox.NoneName
}

// unconfinedFor reports whether an instance of cfg runs unconfined when the
// turn that owns it, or asks for it, is recorded none (turnNone). Under
// sandbox = "none" every instance does. Under "required" the turn's own
// instances of a server whose instance is "turn" do, and the run instance of
// a server whose instance is "run" does not (v26 delta, section 6, "Which
// process serves").
func (l *Lister) unconfinedFor(cfg config.MCPServer, turnNone bool) bool {
	if l.none() {
		return true
	}
	return turnNone && cfg.Instance != config.MCPInstanceRun
}

// Off returns why local servers are not offered for the run, or empty: no
// backend, an unsupported one, or a failed start self-test, each a failure
// of confinement.
func (l *Lister) Off() string {
	if l.run.Off == nil {
		return ""
	}
	return l.run.Off()
}

// OffFor returns why the server cfg is not offered to a turn whose recorded
// state is given by turnNone, or empty. An instance that would be confined
// is held by the run's reason. One that runs unconfined has no confinement
// to fail: a turn recorded none is offered a server whose instance is "turn"
// whatever the run's reason, and is not offered a server whose instance is
// "run", whose one process would be confined and whose confinement the test
// failed (v26 delta, section 6, "After a failed self-test").
func (l *Lister) OffFor(cfg config.MCPServer, turnNone bool) string {
	if l.unconfinedFor(cfg, turnNone) {
		return ""
	}
	return l.Off()
}

// gate returns why nothing may start or be sent: the run's execution gate
// is closed. It holds an unconfined instance as it holds any.
func (l *Lister) gate() error {
	if l.run.Gate == nil {
		return nil
	}
	return l.run.Gate.Enter()
}

// Instances is the lister's instances, for the owner that ends the run.
func (l *Lister) Instances() *mcp.Instances { return l.instances }

// timeout is the server's bound on a listing: timeout_s, or
// config.DefaultMCPTimeoutS when unset.
func timeout(cfg config.MCPServer) time.Duration {
	if cfg.TimeoutS != nil {
		return time.Duration(*cfg.TimeoutS) * time.Second
	}
	return time.Duration(config.DefaultMCPTimeoutS) * time.Second
}

// List lists the tools of the stdio server name for no turn, under the
// roster's sandbox: `syndic mcp inspect` and `pin` list this way (v26 delta,
// section 6). It opens a listing instance, whatever the server's instance
// setting, and ends it: a listing instance receives no tool call and keeps no
// state, and its directories are removed once it has ended. It is bound by
// the server's timeout_s (config.DefaultMCPTimeoutS when unset) and by opts.
// A server that is off for the run, whose gate is closed, that fails to
// start or does not answer in time is not offered, and the error says why.
func (l *Lister) List(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (client.Listed, error) {
	if cfg.Transport != "stdio" {
		return client.Listed{}, fmt.Errorf("mcp: server %q is not a local server", name)
	}
	if reason := l.Off(); reason != "" {
		return client.Listed{}, fmt.Errorf("%w: %s: %s", mcp.ErrNotOffered, name, reason)
	}
	if err := l.gate(); err != nil {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
	}
	return l.listing(ctx, name, cfg, opts, l.none())
}

// ListFor lists the tools of the stdio server name for the engine: for the
// turn req names, in that turn's recorded state, or for no turn at engine
// start (v26 delta, section 6, "Which process serves"). For a server whose
// instance is "turn" it opens a listing instance that runs confined or
// unconfined as the turn does, and ends it. For a server whose instance is
// "run" the listing goes to the run instance, one confined process for the
// life of the engine that the run's calls share, started here if it is not
// running and left running. A turn's first confined instance is preceded by
// the turn's server self-test; a turn recorded none runs none for its own
// unconfined instances. A server that is off for the turn, whose gate is
// closed, that fails to start or does not answer in time is not offered, and
// the error says why.
func (l *Lister) ListFor(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions, req ListRequest) (client.Listed, error) {
	if cfg.Transport != "stdio" {
		return client.Listed{}, fmt.Errorf("mcp: server %q is not a local server", name)
	}
	if reason := l.OffFor(cfg, req.Unconfined); reason != "" {
		return client.Listed{}, fmt.Errorf("%w: %s: %s", mcp.ErrNotOffered, name, reason)
	}
	if err := l.gate(); err != nil {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
	}
	if cfg.Instance == config.MCPInstanceRun {
		got, err := l.listShared(ctx, name, cfg, opts, req.TurnID)
		return got, l.scrubErr(err)
	}
	unconfined := l.unconfinedFor(cfg, req.Unconfined)
	if req.TurnID != "" && !unconfined {
		if reason := l.selfTest(ctx, req.TurnID); reason != "" {
			return client.Listed{}, fmt.Errorf("%w: %s: %s", mcp.ErrNotOffered, name, reason)
		}
	}
	return l.listing(ctx, name, cfg, opts, unconfined)
}

// listing opens a listing instance for the server, confined or not as
// unconfined says, lists its tools and ends it.
func (l *Lister) listing(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions, unconfined bool) (client.Listed, error) {
	state, err := l.dirs.Acquire(mcp.StateRequest{Server: name, Kind: mcp.ListingInstance})
	if err != nil {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
	}
	tmp, err := os.MkdirTemp(l.run.TempRoot, "mcp-listing-")
	if err != nil {
		_ = state.Release()
		return client.Listed{}, fmt.Errorf("%w: %s: temporary directory: %w", mcp.ErrNotOffered, name, err)
	}
	req := mcp.InstanceRequest{InstanceRecord: state.For(mcp.InstanceRecord{
		Server: name, Kind: mcp.ListingInstance, Owner: "listing", TempDir: filepath.Clean(tmp),
	}), Unconfined: unconfined}
	got, err := mcp.Offer(ctx, l.instances, req, timeout(cfg), func(ctx context.Context, inst *mcp.Instance) (client.Listed, error) {
		s := &wire.Stream{Messages: wire.NewLineReader(inst.Stdout(), wire.DefaultLimits())}
		return client.ListStdio(ctx, cfg.Protocol, inst.Stdin(), s, opts)
	})
	if errors.Is(err, mcp.ErrContainmentUnverified) {
		// What may still run keeps its directories until it is confirmed gone.
		return got, l.scrubErr(err)
	}
	_ = state.Release()
	_ = os.RemoveAll(tmp)
	_ = os.Remove(mcp.InstanceLock(tmp))
	return got, l.scrubErr(err)
}

// turnTest is the self-test of one turn, run once however many ask.
type turnTest struct {
	done   chan struct{}
	reason string
}

// selfTest runs the server self-test before the first confined local
// instance of the turn and returns why local servers are off for the turn,
// or empty. The test is the turn's, not the listing's or the call's: it runs
// under the lister's own context and bound, so a listing or call that times
// out does not fail it, and the engine's stop interrupts it.
func (l *Lister) selfTest(ctx context.Context, turn string) string {
	run := l.run.TurnSelfTest
	if run == nil {
		return ""
	}
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		return "engine_stopped"
	}
	t := l.tests[turn]
	first := t == nil
	if first {
		t = &turnTest{done: make(chan struct{})}
		if l.tests == nil {
			l.tests = map[string]*turnTest{}
		}
		l.tests[turn] = t
	}
	l.mu.Unlock()
	if first {
		sctx, cancel := context.WithTimeout(l.base, SelfTestTimeout)
		t.reason = run(sctx)
		cancel()
		if t.reason == "" && l.base.Err() != nil {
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

// endTurn forgets the turn's self-test once the turn has ended.
func (l *Lister) endTurn(turn string) {
	l.mu.Lock()
	delete(l.tests, turn)
	l.mu.Unlock()
}

// interrupt stops the lister's self-tests: one in progress is cancelled and
// returns interrupted, and none starts afterwards. It takes no slot, so it
// returns while a self-test still holds the slot of the listing or call that
// asked for it; that slot is released when the self-test returns.
func (l *Lister) interrupt() {
	l.mu.Lock()
	l.stopped = true
	l.mu.Unlock()
	l.cancel()
}

// Stop ends every run instance, forgets every turn's self-test and
// interrupts one in progress; no listing or call starts an instance
// afterwards. Caller.Stop calls it after interrupting the self-tests and
// ending the turns' instances.
func (l *Lister) Stop() error {
	l.interrupt()
	l.mu.Lock()
	slots := make([]*slot, 0, len(l.shared))
	for _, s := range l.shared {
		slots = append(slots, s)
	}
	l.mu.Unlock()
	for _, s := range slots {
		l.endSlot(s)
	}
	return l.instances.EndRun()
}

// scrubbedError carries the message with secret values removed and keeps the
// original for errors.Is and errors.As.
type scrubbedError struct {
	msg string
	err error
}

func (e *scrubbedError) Error() string { return e.msg }
func (e *scrubbedError) Unwrap() error { return e.err }

// scrubErr removes the values that reached the server's environment from an
// error that may quote what the server sent.
func (l *Lister) scrubErr(err error) error {
	if err == nil || l.run.Launcher == nil || l.run.Launcher.Scrub == nil {
		return err
	}
	msg, n := l.run.Launcher.Scrub.Scrub(err.Error())
	if n == 0 {
		return err
	}
	return &scrubbedError{msg: msg, err: err}
}
