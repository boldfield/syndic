package main

// The daemon's listing of MCP servers: the remote transport and the local
// sandboxed instances, joined into the engine's seam. Both listings are the
// shared ones of packages client and local.

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/execproxy"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
)

// Reasons a local server is not offered for the run; a detail may follow
// after a colon.
const (
	mcpLocalNoBackend   = "no_sandbox_backend"
	mcpLocalUnsupported = "sandbox_unsupported"
	mcpLocalSelfTest    = "server_self_test_failed"
)

// mcpSelfTestTimeout bounds the run-wide server self-test.
const mcpSelfTestTimeout = 2 * time.Minute

// localDeps is what the local lister needs that exists only once the engine
// does. The daemon fills it before the engine starts.
type localDeps struct {
	Exec       engine.ExecOptions
	Store      *journal.Store
	Gate       *sandbox.Gate
	RosterPath string
	StateDir   string

	// Roster and SelfTest replace reading RosterPath and running
	// sandbox.RunServersAtStart; they are set by tests.
	Roster   *config.Roster
	SelfTest func(ctx context.Context, b sandbox.Backend, cfg sandbox.ServerSelfTestConfig) sandbox.SelfTestResult
}

// newMCPOptions builds the engine's MCP seam from the secret resolver. The
// revision detected for each HTTP server is kept for the run (v9 delta,
// section 3, "Choosing the revision"). A local server is listed through a
// listing instance; with no deps, or a roster that cannot be read, it stays
// unoffered.
func newMCPOptions(secrets config.SecretResolver, deps *localDeps) engine.MCPOptions {
	remote := &client.RemoteLister{Secrets: secrets}
	loc := &localLister{secrets: secrets, deps: deps}
	return engine.MCPOptions{
		Prepare: loc.prepare,
		List: func(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (engine.MCPListed, error) {
			var got client.Listed
			var err error
			switch cfg.Transport {
			case "http":
				got, err = remote.List(ctx, name, cfg, opts)
			case "stdio":
				got, err = loc.list(ctx, name, cfg, opts)
			default:
				return engine.MCPListed{}, engine.ErrMCPNoTransport
			}
			if err != nil {
				return engine.MCPListed{}, err
			}
			return engine.MCPListed{Listing: got.Listing, Revision: got.Revision}, nil
		},
	}
}

// localLister builds the run's local lister on first use, since it needs the
// roster's execution settings and the backend they select.
type localLister struct {
	secrets config.SecretResolver
	deps    *localDeps

	mu sync.Mutex
	l  *local.Lister
}

func (l *localLister) list(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (client.Listed, error) {
	lister, err := l.get()
	if err != nil {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
	}
	return lister.List(ctx, name, cfg, opts)
}

// prepare builds the run's lister from the run's roster at engine start,
// before the engine bounds any listing by a server's timeout, so the
// self-test spends none of a listing's budget. A build that fails is not
// kept, and the next listing builds again.
func (l *localLister) prepare(roster *config.Roster) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.l = nil
	if built, err := l.build(context.Background(), roster); err == nil {
		l.l = built
	}
}

// get returns the run's lister, building it on first use when prepare has
// not. The build, with its self-test, runs under a context of its own, so a
// listing that is cancelled or times out cannot fail it; only a completed
// build is kept, so a transient error is retried by the next listing.
func (l *localLister) get() (*local.Lister, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.l != nil {
		return l.l, nil
	}
	built, err := l.build(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	l.l = built
	return built, nil
}

// build assembles the lister from roster, or, when it is nil, from the
// deps' roster or the roster file.
func (l *localLister) build(ctx context.Context, roster *config.Roster) (*local.Lister, error) {
	d := l.deps
	if d == nil || d.Store == nil {
		return nil, engine.ErrMCPNoTransport
	}
	if roster == nil {
		roster = d.Roster
	}
	if roster == nil {
		var err error
		if roster, err = config.Load(d.RosterPath); err != nil {
			return nil, fmt.Errorf("roster: %w", err)
		}
	}
	ex := roster.ExecSettings()
	system := sandbox.SystemLocations{
		Path:          filepath.SplitList(ex.Path),
		ReadOnlyPaths: slices.Clone(ex.ReadOnlyPaths),
		Devices:       slices.Clone(sandbox.DeviceNodes),
	}
	networkList := false
	if roster.MCP != nil {
		for _, s := range roster.MCP.Servers {
			if s.Transport == "stdio" && len(s.NetworkAllow) > 0 {
				networkList = true
			}
		}
	}
	none := ex.Sandbox == config.ExecSandboxNone
	var backend sandbox.Backend
	switch {
	case none:
		backend = sandbox.NewNone(d.Exec.Supervisor)
	case d.Exec.Backend != nil:
		backend = d.Exec.Backend
	case d.Exec.NewBackend != nil:
		if b := d.Exec.NewBackend(ctx, d.Exec.Supervisor, system); b != nil {
			backend = b
		}
	}
	seq := sandbox.Sequence{
		KillGrace:       time.Duration(ex.KillGraceS) * time.Second,
		CleanupDeadline: time.Duration(ex.CleanupDeadlineS) * time.Second,
	}
	off := ""
	switch {
	case backend == nil:
		off = mcpLocalNoBackend
	case !none:
		enforced, reason := backend.Capabilities()
		if ok, missing := sandbox.Supported(enforced, networkList); !ok {
			detail := "missing " + missing.String()
			if reason != "" {
				detail = reason + "; " + detail
			}
			off = fmt.Sprintf("%s:%s:%s", mcpLocalUnsupported, backend.Name(), detail)
		}
	}
	if off == "" && !none {
		cfg := d.Exec.SelfTest
		cfg.Path, cfg.System, cfg.NetworkList, cfg.Sequence, cfg.Gate = ex.Path, system, networkList, seq, d.Gate
		run := d.SelfTest
		if run == nil {
			run = sandbox.RunServersAtStart
		}
		stCtx, cancel := context.WithTimeout(ctx, mcpSelfTestTimeout)
		res := run(stCtx, backend, sandbox.ServerSelfTestConfig{SelfTestConfig: cfg})
		cancel()
		if !res.Passed() {
			var names []string
			for _, c := range res.Failed() {
				names = append(names, string(c.Check))
			}
			off = mcpLocalSelfTest + ":" + strings.Join(names, ",")
		}
	}
	scrub := mcp.NewScrubList()
	stderrLimit := 0
	if roster.MCP != nil && roster.MCP.MaxStderrBytes != nil {
		stderrLimit = *roster.MCP.MaxStderrBytes
	}
	var servers map[string]config.MCPServer
	if roster.MCP != nil {
		servers = roster.MCP.Servers
	}
	launcher := &local.Launcher{Servers: servers, Path: ex.Path, System: system, Secrets: l.secrets, Scrub: scrub}
	if !none {
		launcher.Proxy = d.instanceProxy
	}
	return local.NewLister(local.RunConfig{
		Launcher:    launcher,
		Backend:     backend,
		Sequence:    seq,
		Gate:        d.Gate,
		Journal:     d.Store,
		StderrLimit: stderrLimit,
		Notice:      func(line string) { log.Print(line) },
		StateRoot:   filepath.Join(d.StateDir, "mcp-state"),
		Off:         func() string { return off },
	}), nil
}

// instanceProxy opens the proxy of one listing instance. Its Unix socket lies
// in a directory of its own, outside every directory the server may use.
func (d *localDeps) instanceProxy(req mcp.InstanceRequest, patterns []string) (local.ProxyListener, error) {
	cfg := execproxy.InstanceConfig{
		Patterns:  patterns,
		Network:   proxyNetwork(),
		Journal:   execproxy.MCPStoreJournal{Store: d.Store, InstanceID: req.ID},
		OwnerLive: func() error { return nil },
	}
	dir := ""
	if cfg.Network == "unix" {
		var err error
		if dir, err = os.MkdirTemp("", "mcp-proxy-"); err != nil {
			return local.ProxyListener{}, err
		}
		cfg.Addr = filepath.Join(dir, "proxy.sock")
	}
	ip, err := execproxy.NewInstance(cfg)
	if err != nil {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
		return local.ProxyListener{}, err
	}
	addr := d.Exec.ProxyAddr
	if addr == "" {
		addr = ip.Addr()
	}
	return local.ProxyListener{
		Listener: sandbox.Listener{Network: ip.Network(), Address: ip.Addr()},
		URL:      ip.ProxyURL(addr),
		End: func() {
			ip.BeginTermination()
			if dir != "" {
				_ = os.RemoveAll(dir)
			}
		},
	}, nil
}
