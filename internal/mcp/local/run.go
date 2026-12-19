package local

// The one place a run's local servers are assembled from the roster: the
// daemon builds its listing seam here, and the command line builds its
// listing for `syndic mcp inspect` and `pin` here, with no engine (v9 delta,
// section 6, "Policy" and "Self-test"; section 2, "Pins").

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/execproxy"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
)

// Reasons local servers are not offered for a run; a detail may follow after
// a colon. They are the start of the error of every listing of a local
// server for the run.
const (
	// OffNoBackend: no sandbox backend is available on this host.
	OffNoBackend = "no_sandbox_backend"
	// OffUnsupported: the backend does not enforce the required
	// capabilities; the detail names the backend and what it lacks.
	OffUnsupported = "sandbox_unsupported"
	// OffSelfTest: the server self-test failed; the detail names the
	// failed checks.
	OffSelfTest = "server_self_test_failed"
)

// SelfTestTimeout bounds the run's server self-test.
const SelfTestTimeout = 2 * time.Minute

// StateSubdir is the directory under the engine's state directory that holds
// the instances' state directories.
const StateSubdir = "mcp-state"

// HasServers reports whether the roster configures any local (stdio) server.
// A roster with none needs no backend, no self-test and no lister.
func HasServers(roster *config.Roster) bool {
	if roster == nil || roster.MCP == nil {
		return false
	}
	for _, s := range roster.MCP.Servers {
		if s.Transport == "stdio" {
			return true
		}
	}
	return false
}

// RunOptions is what a run's local servers are built from: the roster and
// what the process provides.
type RunOptions struct {
	// Roster is the run's roster.
	Roster *config.Roster
	// Unconfined, when set, is the backend used under sandbox = "none" in
	// place of sandbox.NewNone(Supervisor).
	Unconfined sandbox.Backend
	// Backend is the sandbox backend under tools.exec.sandbox = "required".
	// Nil means NewBackend builds one, or none is available.
	Backend sandbox.Backend
	// NewBackend builds the backend for the roster's system locations when
	// Backend is nil; a nil result means the platform has none.
	NewBackend func(ctx context.Context, sup sandbox.Supervisor, sys sandbox.SystemLocations) sandbox.Backend
	// Supervisor starts servers under tools.exec.sandbox = "none".
	Supervisor sandbox.Supervisor
	// SelfTest holds the fields of the self-test the roster does not give:
	// StateDir, Dir, Helper and Network. The rest is set here.
	SelfTest sandbox.SelfTestConfig
	// RunSelfTest runs the server self-test; nil is
	// sandbox.RunServersAtStart. Tests replace it.
	RunSelfTest func(ctx context.Context, b sandbox.Backend, cfg sandbox.ServerSelfTestConfig) sandbox.SelfTestResult
	// Gate is the run's execution gate; nil is one that stays open.
	Gate *sandbox.Gate
	// Journal records the instances and the proxy's connections.
	Journal *journal.Store
	// Secrets resolves the references in each server's env, at start.
	Secrets config.SecretResolver
	// Scrub, when set, is the scrub list every value of a server's env is
	// added to, before the server starts; nil makes the run a list of its
	// own.
	Scrub *mcp.ScrubList
	// StateDir is the engine's state directory; the instances' state
	// directories lie under its StateSubdir.
	StateDir string
	// TempRoot is where each instance's temporary directory is made; empty
	// means os.TempDir().
	TempRoot string
	// ProxyNetwork is the network of an instance's proxy listener, "unix" or
	// "tcp"; empty means "tcp".
	ProxyNetwork string
	// ProxyAddr is the address a server reaches its proxy at, when that is
	// not the listener's own; empty means the listener's address.
	ProxyAddr string
	// Notice receives the line for a server that runs unconfined; nil logs
	// it.
	Notice func(line string)
	// BeforeStart journals the file-holding marks before a process starts
	// with a workspace copy (mcp.Instances.BeforeStart).
	BeforeStart func(req mcp.InstanceRequest) error
	// RunTurnSelfTest runs the server self-test before the first local
	// instance of a turn; nil is sandbox.RunServersBeforeTurn. Tests
	// replace it.
	RunTurnSelfTest func(ctx context.Context, b sandbox.Backend, cfg sandbox.ServerSelfTestConfig) sandbox.SelfTestResult
}

// NewRun assembles a run's local servers: it selects the backend, checks
// that it is supported, runs the server self-test under ctx and
// SelfTestTimeout, and returns the lister every local listing of the run
// goes through. An unsupported backend and a failed self-test do not fail
// the build: the lister then offers nothing, with the reason, and starts no
// process. A ctx that ends before the self-test completes returns ctx's
// error, so a build the engine's stop interrupted is never kept as a failed
// self-test. NewRun is for a roster with local servers (HasServers); for one
// with none it would run a self-test whose result nothing uses.
func NewRun(ctx context.Context, o RunOptions) (*Lister, error) {
	if o.Roster == nil {
		return nil, fmt.Errorf("mcp: local servers need a roster")
	}
	if o.Journal == nil {
		return nil, fmt.Errorf("mcp: local servers need a journal")
	}
	ex := o.Roster.ExecSettings()
	system := sandbox.SystemLocations{
		Path:          filepath.SplitList(ex.Path),
		ReadOnlyPaths: slices.Clone(ex.ReadOnlyPaths),
		Devices:       slices.Clone(sandbox.DeviceNodes),
	}
	var servers map[string]config.MCPServer
	if o.Roster.MCP != nil {
		servers = o.Roster.MCP.Servers
	}
	networkList := false
	for _, s := range servers {
		if s.Transport == "stdio" && len(s.NetworkAllow) > 0 {
			networkList = true
		}
	}
	none := ex.Sandbox == config.ExecSandboxNone
	var backend sandbox.Backend
	switch {
	case none:
		backend = o.Unconfined
		if backend == nil {
			backend = sandbox.NewNone(o.Supervisor)
		}
	case o.Backend != nil:
		backend = o.Backend
	case o.NewBackend != nil:
		if b := o.NewBackend(ctx, o.Supervisor, system); b != nil {
			backend = b
		}
	}
	// The backend of an unconfined instance in a run that is confined: a
	// turn recorded "none" runs its turn instances there (v26 delta,
	// section 6). Under sandbox = "none" every instance is unconfined and
	// the run's backend is that one.
	var unconfined sandbox.Backend
	if !none {
		unconfined = o.Unconfined
		if unconfined == nil {
			unconfined = sandbox.NewNone(o.Supervisor)
		}
	}
	seq := sandbox.Sequence{
		KillGrace:       time.Duration(ex.KillGraceS) * time.Second,
		CleanupDeadline: time.Duration(ex.CleanupDeadlineS) * time.Second,
	}
	off := ""
	switch {
	case backend == nil:
		off = OffNoBackend
	case !none:
		enforced, reason := backend.Capabilities()
		if ok, missing := sandbox.Supported(enforced, networkList); !ok {
			detail := "missing " + missing.String()
			if reason != "" {
				detail = reason + "; " + detail
			}
			off = fmt.Sprintf("%s:%s:%s", OffUnsupported, backend.Name(), detail)
		}
	}
	if off == "" && !none {
		cfg := o.SelfTest
		cfg.Path, cfg.System, cfg.NetworkList, cfg.Sequence, cfg.Gate = ex.Path, system, networkList, seq, o.Gate
		run := o.RunSelfTest
		if run == nil {
			run = sandbox.RunServersAtStart
		}
		stCtx, cancel := context.WithTimeout(ctx, SelfTestTimeout)
		res := run(stCtx, backend, sandbox.ServerSelfTestConfig{SelfTestConfig: cfg})
		cancel()
		if err := ctx.Err(); err != nil {
			// The self-test was interrupted, not failed.
			return nil, fmt.Errorf("mcp: local server self-test interrupted: %w", err)
		}
		if !res.Passed() {
			var names []string
			for _, c := range res.Failed() {
				names = append(names, string(c.Check))
			}
			off = OffSelfTest + ":" + strings.Join(names, ",")
		}
	}
	var turnTest func(ctx context.Context) string
	if off == "" && !none {
		cfg := o.SelfTest
		cfg.Path, cfg.System, cfg.NetworkList, cfg.Sequence, cfg.Gate = ex.Path, system, networkList, seq, o.Gate
		run := o.RunTurnSelfTest
		if run == nil {
			run = sandbox.RunServersBeforeTurn
		}
		turnTest = func(ctx context.Context) string {
			res := run(ctx, backend, sandbox.ServerSelfTestConfig{SelfTestConfig: cfg})
			if res.Passed() {
				return ""
			}
			var names []string
			for _, c := range res.Failed() {
				names = append(names, string(c.Check))
			}
			return OffSelfTest + ":" + strings.Join(names, ",")
		}
	}
	stderrLimit := 0
	if o.Roster.MCP != nil && o.Roster.MCP.MaxStderrBytes != nil {
		stderrLimit = *o.Roster.MCP.MaxStderrBytes
	}
	scrub := o.Scrub
	if scrub == nil {
		scrub = mcp.NewScrubList()
	}
	launcher := &Launcher{Servers: servers, Path: ex.Path, System: system, Secrets: o.Secrets, Scrub: scrub}
	if !none {
		launcher.Proxy = (&proxyOpener{store: o.Journal, network: o.ProxyNetwork, addr: o.ProxyAddr}).open
	}
	notice := o.Notice
	if notice == nil {
		notice = func(line string) { log.Print(line) }
	}
	return NewLister(RunConfig{
		Launcher:     launcher,
		Backend:      backend,
		Unconfined:   unconfined,
		Sequence:     seq,
		Gate:         o.Gate,
		Journal:      o.Journal,
		StderrLimit:  stderrLimit,
		Notice:       notice,
		BeforeStart:  o.BeforeStart,
		StateRoot:    filepath.Join(o.StateDir, StateSubdir),
		TempRoot:     o.TempRoot,
		Off:          func() string { return off },
		TurnSelfTest: turnTest,
	}), nil
}

// proxyOpener opens the proxy of one instance (v9 delta, section 6, "The
// proxy"): one listener and credential for the instance, its connections
// journaled with the instance before they open.
type proxyOpener struct {
	store         *journal.Store
	network, addr string
}

// open opens the proxy of the instance req names. A Unix socket lies in a
// directory of its own, outside every directory the server may use.
func (p *proxyOpener) open(req mcp.InstanceRequest, patterns []string) (ProxyListener, error) {
	network := p.network
	if network == "" {
		network = "tcp"
	}
	cfg := execproxy.InstanceConfig{
		Patterns:  patterns,
		Network:   network,
		Journal:   execproxy.MCPStoreJournal{Store: p.store, InstanceID: req.ID},
		OwnerLive: func() error { return nil },
	}
	dir := ""
	if network == "unix" {
		var err error
		if dir, err = os.MkdirTemp("", "mcp-proxy-"); err != nil {
			return ProxyListener{}, err
		}
		cfg.Addr = filepath.Join(dir, "proxy.sock")
	}
	ip, err := execproxy.NewInstance(cfg)
	if err != nil {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
		return ProxyListener{}, err
	}
	addr := p.addr
	if addr == "" {
		addr = ip.Addr()
	}
	return ProxyListener{
		Listener: sandbox.Listener{Network: ip.Network(), Address: ip.Addr()},
		URL:      ip.ProxyURL(addr),
		Secrets:  ip.ScrubValues(),
		End: func() {
			ip.BeginTermination()
			if dir != "" {
				_ = os.RemoveAll(dir)
			}
		},
	}, nil
}
