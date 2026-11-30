package main

// The daemon's listing of MCP servers: the remote transport and the local
// sandboxed instances, joined into the engine's seam. Both listings are the
// shared ones of packages client and local, so `syndic mcp inspect` and `pin`
// list a server through the same code without an engine.

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/secretstore"
)

// localDeps is what the local lister needs that exists only once the engine
// does. The daemon fills it before the engine starts.
type localDeps struct {
	Exec       engine.ExecOptions
	Store      *journal.Store
	Gate       *sandbox.Gate
	RosterPath string
	StateDir   string
	// BeforeStart journals the file-holding marks before a server process
	// starts; the daemon binds it to the engine once it exists.
	BeforeStart func(req mcp.InstanceRequest) error

	// Roster and SelfTest replace reading RosterPath and running
	// sandbox.RunServersAtStart; they are set by tests.
	Roster   *config.Roster
	SelfTest func(ctx context.Context, b sandbox.Backend, cfg sandbox.ServerSelfTestConfig) sandbox.SelfTestResult
}

// newMCPOptions builds the engine's MCP seam from the secret resolver and the
// secret store holding the operator's logins, nil when there is none; a
// remote server with a stored login is listed with its token. The
// revision detected for each HTTP server is kept for the run (v9 delta,
// section 3, "Choosing the revision"). A local server is listed through a
// listing instance; with no deps, or a roster that cannot be read, it stays
// unoffered.
func newMCPOptions(secrets config.SecretResolver, logins *secretstore.Store, deps *localDeps) engine.MCPOptions {
	remote := &client.RemoteLister{Secrets: secrets, Tokens: client.LoginTokens(logins, nil)}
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

// localLister holds the run's local lister: built at engine start by
// prepare, or on the first local listing when prepare did not build it.
type localLister struct {
	secrets config.SecretResolver
	deps    *localDeps

	mu sync.Mutex
	l  *local.Lister
}

func (l *localLister) list(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (client.Listed, error) {
	lister, err := l.get(ctx)
	if err != nil {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
	}
	return lister.List(ctx, name, cfg, opts)
}

// prepare builds the run's lister from the run's roster at engine start,
// under the engine's start context, before the engine bounds any listing by
// a server's timeout, so the self-test spends none of a listing's budget. A
// roster with no local server runs no self-test and builds nothing (v9 delta,
// section 6: the self-test is for local servers). A build that fails or is
// interrupted is not kept, and the next local listing builds again.
func (l *localLister) prepare(ctx context.Context, roster *config.Roster) {
	if !local.HasServers(roster) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.l = nil
	if built, err := l.build(ctx, roster); err == nil {
		l.l = built
	}
}

// get returns the run's lister, building it on first use when prepare has
// not. A listing whose ctx is already done builds nothing: the engine's
// stop, or the cancel that interrupted prepare, must not start the self-test
// again under this listing. Otherwise the build runs under a context of its
// own that ends only if the listing is cancelled, never when its deadline
// passes: a timed-out listing cannot fail the self-test, while the engine's
// stop interrupts it. Only a completed build is kept, so an interrupted or
// failed build is retried by the next listing whose context is live.
func (l *localLister) get(ctx context.Context) (*local.Lister, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.l != nil {
		return l.l, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				cancel()
			}
		case <-done:
		}
	}()
	built, err := l.build(bctx, nil)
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
	return local.NewRun(ctx, local.RunOptions{
		Roster:       roster,
		Backend:      d.Exec.Backend,
		NewBackend:   d.Exec.NewBackend,
		Supervisor:   d.Exec.Supervisor,
		SelfTest:     d.Exec.SelfTest,
		RunSelfTest:  d.SelfTest,
		Gate:         d.Gate,
		Journal:      d.Store,
		Secrets:      l.secrets,
		StateDir:     d.StateDir,
		TempRoot:     d.Exec.TempDir,
		ProxyNetwork: d.Exec.ProxyNetwork,
		ProxyAddr:    d.Exec.ProxyAddr,
		BeforeStart:  d.BeforeStart,
	})
}
