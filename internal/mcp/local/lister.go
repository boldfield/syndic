package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	Backend sandbox.Backend
	// Unconfined starts the instances of a turn recorded "none" in a run
	// whose Backend is confined; nil when the run is unconfined throughout.
	Unconfined sandbox.Backend
	Sequence   sandbox.Sequence
	Gate       *sandbox.Gate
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
	// asked before anything is started.
	Off func() string
	// TurnSelfTest runs the server self-test before the first local
	// instance of a turn and returns why local servers are unoffered for
	// that turn, or empty. Nil runs none.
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

// backendNone reports whether every instance of the run is unconfined: the
// roster's sandbox is "none".
func (l *Lister) backendNone() bool {
	return l.run.Backend != nil && l.run.Backend.Name() == sandbox.NoneName
}

// UnconfinedFor reports whether an instance of the server cfg runs
// unconfined: every one does under sandbox = "none"; under "required" a turn
// instance and the turn's listing instance do when the turn is recorded
// "none", and the run instance never does, whatever the turn (v26 delta,
// section 6, "Which process serves").
func (l *Lister) UnconfinedFor(cfg config.MCPServer, turnNone bool) bool {
	return l.backendNone() || turnNone && cfg.Instance != config.MCPInstanceRun
}

// PolicyHash is the hash of the sandbox policy the local server cfg runs
// under (v9 delta, section 6, "Policy"), as its identity binds it, for a
// turn that is not recorded "none". See PolicyHashFor.
func (l *Lister) PolicyHash(cfg config.MCPServer) (string, error) {
	return l.PolicyHashFor(cfg, false)
}

// PolicyHashFor is the hash of the policy the process that serves a turn
// runs under: the confined document's, or the unconfined one's for an
// unconfined instance (UnconfinedFor). It names the per-instance directories
// by role, so it is the same for every instance of the server in one state.
// turnNone is whether the turn is recorded "none"; a listing that belongs to
// no turn passes false.
func (l *Lister) PolicyHashFor(cfg config.MCPServer, turnNone bool) (string, error) {
	var ws string
	if cfg.Workspace == config.MCPWorkspaceScratch {
		ws = "workspace"
	}
	names := make([]string, 0, len(cfg.Env))
	for n := range cfg.Env {
		names = append(names, n)
	}
	_, hash, err := sandbox.ServerPolicyDocument(sandbox.ServerConfig{
		System: l.run.Launcher.System, StateDir: "state", TempDir: "tmp", WorkspaceDir: ws,
		NetworkAllow: cfg.NetworkAllow, EnvNames: names,
	}, !l.UnconfinedFor(cfg, turnNone))
	return hash, err
}

// Lister lists local servers: for each it opens a listing instance, detects
// the revision, lists the tools and ends the instance.
type Lister struct {
	run       RunConfig
	instances *mcp.Instances
	dirs      *mcp.StateDirs
}

// NewLister returns the lister of a run.
func NewLister(c RunConfig) *Lister {
	return &Lister{run: c, instances: New(NewConfig(c)), dirs: &mcp.StateDirs{Root: c.StateRoot}}
}

// Off returns why local servers are not offered for the run, or empty. It
// is the reason of confined instances: a failed self-test, an unsupported
// backend or none. OffFor is what a server is offered by.
func (l *Lister) Off() string {
	if l.run.Off == nil {
		return ""
	}
	return l.run.Off()
}

// OffFor returns why the server cfg is not offered to a turn recorded
// "none" (turnNone) or not, or empty (v26 delta, section 6, "After a failed
// self-test"). What fails is the confinement, so an unconfined instance is
// not held back by it: a turn recorded "none" is offered a server whose
// instance is "turn", and is not offered one whose instance is "run", whose
// one process is confined.
func (l *Lister) OffFor(cfg config.MCPServer, turnNone bool) string {
	if l.UnconfinedFor(cfg, turnNone) {
		return ""
	}
	return l.Off()
}

// Instances is the lister's instances, for the owner that ends the run.
func (l *Lister) Instances() *mcp.Instances { return l.instances }

// List lists the tools of the stdio server name. It is bound by the server's
// timeout_s (config.DefaultMCPTimeoutS when unset) and by opts. A listing
// instance receives no tool call and keeps no state: its directories are
// removed once the instance has ended. A server that is off for the run, whose
// gate is closed, that fails to start or does not answer in time is not
// offered, and the error says why.
func (l *Lister) List(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (client.Listed, error) {
	return l.ListFor(ctx, name, cfg, opts, false)
}

// ListFor is List for a turn: turnNone says the turn is recorded "none", so
// the listing instance of a server whose instance is "turn" runs unconfined
// (v26 delta, section 6). The listing instance of a server whose instance is
// "run" is confined under the roster's sandbox whatever the turn.
func (l *Lister) ListFor(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions, turnNone bool) (client.Listed, error) {
	if cfg.Transport != "stdio" {
		return client.Listed{}, fmt.Errorf("mcp: server %q is not a local server", name)
	}
	if reason := l.OffFor(cfg, turnNone); reason != "" {
		return client.Listed{}, fmt.Errorf("%w: %s: %s", mcp.ErrNotOffered, name, reason)
	}
	if l.run.Gate != nil {
		if err := l.run.Gate.Enter(); err != nil {
			return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
		}
	}
	timeout := time.Duration(config.DefaultMCPTimeoutS) * time.Second
	if cfg.TimeoutS != nil {
		timeout = time.Duration(*cfg.TimeoutS) * time.Second
	}
	if cfg.Instance == config.MCPInstanceRun {
		return l.listRun(ctx, name, cfg, opts, timeout)
	}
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
	}), Unconfined: !l.backendNone() && l.UnconfinedFor(cfg, turnNone)}
	got, err := mcp.Offer(ctx, l.instances, req, timeout, func(ctx context.Context, inst *mcp.Instance) (client.Listed, error) {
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

// listRun lists a server whose instance is "run" on its run instance: the one
// confined process of the engine, started here if no call or listing has yet
// started it (v26 delta, section 6, "Which process serves"). It is the same
// process for a turn of either state and is left running. Its directories
// belong to it and stay until the engine ends it; a start that fails removes
// them.
func (l *Lister) listRun(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions, timeout time.Duration) (client.Listed, error) {
	list := func(ctx context.Context, inst *mcp.Instance) (client.Listed, error) {
		s := &wire.Stream{Messages: wire.NewLineReader(inst.Stdout(), wire.DefaultLimits())}
		return client.ListStdio(ctx, cfg.Protocol, inst.Stdin(), s, opts)
	}
	if l.instances.RunRunning(name) {
		got, err := mcp.Offer(ctx, l.instances, mcp.InstanceRequest{InstanceRecord: mcp.InstanceRecord{Server: name, Kind: mcp.RunInstance}}, timeout, list)
		return got, l.scrubErr(err)
	}
	state, err := l.dirs.Acquire(mcp.StateRequest{Server: name, Kind: mcp.RunInstance, State: cfg.State})
	if err != nil {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
	}
	tmp, err := os.MkdirTemp(l.run.TempRoot, "mcp-instance-")
	if err != nil {
		_ = state.Release()
		return client.Listed{}, fmt.Errorf("%w: %s: temporary directory: %w", mcp.ErrNotOffered, name, err)
	}
	tmp = filepath.Clean(tmp)
	req := mcp.InstanceRequest{InstanceRecord: state.For(mcp.InstanceRecord{Server: name, Kind: mcp.RunInstance, TempDir: tmp})}
	got, err := mcp.Offer(ctx, l.instances, req, timeout, list)
	if errors.Is(err, mcp.ErrContainmentUnverified) {
		return got, l.scrubErr(err)
	}
	if err != nil || !l.instances.RunRunning(name) {
		_ = state.Release()
		_ = os.RemoveAll(tmp)
		_ = os.Remove(mcp.InstanceLock(tmp))
	}
	return got, l.scrubErr(err)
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
