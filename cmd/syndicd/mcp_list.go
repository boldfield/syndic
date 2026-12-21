package main

// The daemon's listing of MCP servers: the remote transport and the local
// sandboxed instances, joined into the engine's seam. Both listings are the
// shared ones of packages client and local, so `syndic mcp inspect` and `pin`
// list a server through the same code without an engine.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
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
	// TurnSelfTest replaces sandbox.RunServersBeforeTurn, which runs before
	// the first local instance of each turn; it is set by tests.
	TurnSelfTest func(ctx context.Context, b sandbox.Backend, cfg sandbox.ServerSelfTestConfig) sandbox.SelfTestResult
}

// newMCPOptions builds the engine's MCP seam from the secret resolver and the
// store of the operator's logins, nil when there is none; a remote server
// with a stored login is listed with its token. The
// revision detected for each HTTP server is kept for the run (v9 delta,
// section 3, "Choosing the revision"). A local server is listed through a
// listing instance; with no deps, or a roster that cannot be read, it stays
// unoffered.
func newMCPOptions(secrets config.SecretResolver, logins *client.LoginStore, deps *localDeps) engine.MCPOptions {
	// One scrub list serves the run: every credential value resolved for any
	// server, issued tokens and a local server's env included.
	scrub := mcp.NewScrubList()
	ids := &identities{secrets: secrets, logins: logins, scrub: scrub}
	remote := &client.RemoteLister{
		Secrets: secrets,
		Tokens:  client.LoginTokens(logins, func(values ...string) { scrub.Add(values...) }),
		Scrub:   scrub,
	}
	caller := &client.RemoteCaller{Lister: remote}
	loc := &localLister{secrets: secrets, deps: deps, scrub: scrub}
	list := func(ctx context.Context, req engine.MCPListRequest) (engine.MCPListed, error) {
		return loc.listed(ctx, remote, ids, req)
	}
	return engine.MCPOptions{
		Prepare: loc.prepare,
		Scrub:   scrub,
		Call: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
			return mcpCall(ctx, caller, loc, req)
		},
		Open: func(ctx context.Context, req engine.MCPCallRequest) (engine.MCPServing, error) {
			if req.Config.Transport != "stdio" {
				return engine.MCPServing{}, nil
			}
			return loc.open(ctx, req)
		},
		EndTurn: func(turnID string) {
			caller.EndTurn(turnID)
			loc.endTurn(turnID)
		},
		EndApply: func(turnID string) {
			caller.EndApply(turnID)
			loc.endApply(turnID)
		},
		Stop: loc.stop,
		List: func(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (engine.MCPListed, error) {
			return list(ctx, engine.MCPListRequest{Server: name, Config: cfg, Options: opts})
		},
		ListFor: list,
	}
}

// listed is a listing of the engine's: of the server req names, for the turn
// req names in that turn's recorded state, or for no turn. A local server's
// identity is that of the process that serves the turn: for a server whose
// instance is "turn" the unconfined policy's hash for a turn recorded none
// and the confined one for a sandboxed turn; for a server whose instance is
// "run" the hash of the policy the roster gives the run instance, for turns
// of either state (v26 delta, section 6, "Server identity").
func (l *localLister) listed(ctx context.Context, remote *client.RemoteLister, ids *identities, req engine.MCPListRequest) (engine.MCPListed, error) {
	name, cfg, opts := req.Server, req.Config, req.Options
	var got client.Listed
	var id string
	var err error
	switch cfg.Transport {
	case "http":
		if got, err = remote.List(ctx, name, cfg, opts); err == nil {
			id, err = ids.remote(cfg)
			err = identityErr(err)
		}
	case "stdio":
		turnNone := req.SandboxState == journal.TurnSandboxNone
		var lister *local.Lister
		if got, err = l.list(ctx, name, cfg, opts, local.ListRequest{TurnID: req.TurnID, Unconfined: turnNone}); err == nil {
			if lister, err = l.get(ctx); err == nil {
				var hash string
				if hash, err = lister.PolicyHashFor(cfg, turnNone); err == nil {
					id, err = ids.local(cfg, hash)
					err = identityErr(err)
				}
			}
		}
	default:
		return engine.MCPListed{}, engine.ErrMCPNoTransport
	}
	if err != nil {
		return engine.MCPListed{}, err
	}
	return engine.MCPListed{Listing: got.Listing, Revision: got.Revision, Identity: id}, nil
}

// localLister holds the run's local lister: built at engine start by
// prepare, or on the first local listing when prepare did not build it.
type localLister struct {
	secrets config.SecretResolver
	deps    *localDeps
	scrub   *mcp.ScrubList

	mu sync.Mutex
	l  *local.Lister
	// c sends the run's calls to local servers; it is built with l.
	c *local.Caller
}

// set keeps lister, and the caller of its calls, as the run's; l.mu is held.
// A caller already holding instances of an earlier lister ends them.
func (l *localLister) set(lister *local.Lister) {
	if l.c != nil {
		_ = l.c.Stop()
	}
	l.l, l.c = lister, nil
	if lister != nil {
		l.c = local.NewCaller(lister)
	}
}

// caller returns the run's caller of local servers, building the lister on
// first use as a listing does.
func (l *localLister) caller(ctx context.Context) (*local.Caller, error) {
	if _, err := l.get(ctx); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.c, nil
}

// callRequest is req as the local caller takes it. A call of a turn recorded
// none asks for the turn's own instances unconfined (v26 delta, section 6).
func callRequest(req engine.MCPCallRequest) local.CallRequest {
	return local.CallRequest{
		Server: req.Server, Config: req.Config, Tool: req.Tool, Args: req.Args, Revision: req.Revision,
		TurnID: req.TurnID, Participant: req.Participant, Owner: req.Owner,
		Unconfined:    req.SandboxState == journal.TurnSandboxNone,
		WorkspaceRoot: req.WorkspaceRoot, Author: req.Author, Workspace: req.Workspace,
	}
}

// notOffered is the error of a call to a server that is not offered for the
// run: the run's local caller could not be built.
func (l *localLister) notOffered(ctx context.Context, server string) (*local.Caller, error) {
	c, err := l.caller(ctx)
	if err != nil || c == nil {
		if err == nil {
			err = engine.ErrMCPNoTransport
		}
		return nil, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, server, err)
	}
	return c, nil
}

// open chooses, starting it if need be, the instance a call to a local server
// will be served by, before the call is journaled. It sends nothing; the
// serving's Send sends the call on that instance.
func (l *localLister) open(ctx context.Context, req engine.MCPCallRequest) (engine.MCPServing, error) {
	c, err := l.notOffered(ctx, req.Server)
	if err != nil {
		return engine.MCPServing{}, err
	}
	o, err := c.Open(ctx, callRequest(req))
	if err != nil {
		return engine.MCPServing{}, err
	}
	return engine.MCPServing{View: o.View(), Send: o.Call, Release: o.Release}, nil
}

// call sends one call to a local server. A server that is not offered for
// the run is a call that sends nothing, with the reason.
func (l *localLister) call(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
	c, err := l.notOffered(ctx, req.Server)
	if err != nil {
		return mcp.CallReply{Kind: mcp.CallNotSent, Err: err}
	}
	return c.Call(ctx, callRequest(req))
}

// endTurn ends the turn's local instances once the turn is terminal.
func (l *localLister) endTurn(turnID string) {
	l.mu.Lock()
	c := l.c
	l.mu.Unlock()
	if c != nil {
		c.EndTurn(turnID)
	}
}

// endApply ends the apply instances of turnID's apply once the apply has
// ended, however it ended.
func (l *localLister) endApply(turnID string) {
	l.mu.Lock()
	c := l.c
	l.mu.Unlock()
	if c != nil {
		c.EndApply(turnID)
	}
}

// stop ends every local instance at engine stop.
func (l *localLister) stop(context.Context) {
	l.mu.Lock()
	c := l.c
	l.mu.Unlock()
	if c != nil {
		if err := c.Stop(); err != nil {
			log.Printf("mcp: ending local instances at stop: %v", err)
		}
	}
}

// list lists a local server for the engine, for the turn req names in its
// recorded state or for no turn.
func (l *localLister) list(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions, req local.ListRequest) (client.Listed, error) {
	lister, err := l.get(ctx)
	if err != nil {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
	}
	return lister.ListFor(ctx, name, cfg, opts, req)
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
	l.set(nil)
	if built, err := l.build(ctx, roster); err == nil {
		l.set(built)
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
	l.set(built)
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
		Roster:          roster,
		Backend:         d.Exec.Backend,
		NewBackend:      d.Exec.NewBackend,
		Supervisor:      d.Exec.Supervisor,
		Unconfined:      d.Exec.Unconfined,
		SelfTest:        d.Exec.SelfTest,
		RunSelfTest:     d.SelfTest,
		RunTurnSelfTest: d.TurnSelfTest,
		Gate:            d.Gate,
		Journal:         d.Store,
		Secrets:         l.secrets,
		Scrub:           l.scrub,
		StateDir:        d.StateDir,
		TempRoot:        d.Exec.TempDir,
		ProxyNetwork:    d.Exec.ProxyNetwork,
		ProxyAddr:       d.Exec.ProxyAddr,
		BeforeStart:     d.BeforeStart,
	})
}
