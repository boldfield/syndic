package client

// Listing of one server's tools, shared by the daemon and the command line
// (v9 delta, section 3, "Listing"): revision detection, then tools/list
// following cursors to the end within the bounds of mcp.ListOptions. Nothing
// here sends a tool call.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/mcp/remote"
	"github.com/boldfield/syndic/internal/mcp/wire"
)

// Listed is one server's listing and the revision it was read under.
type Listed struct {
	Listing  *mcp.Listing
	Revision string
}

// ListParams are the params of one tools/list request.
func ListParams(cursor string) json.RawMessage {
	if cursor == "" {
		return json.RawMessage(`{}`)
	}
	b, _ := json.Marshal(map[string]string{"cursor": cursor})
	return b
}

// ResultOf returns the result of a reply, or its JSON-RPC error.
func ResultOf(rep HTTPReply) (json.RawMessage, error) {
	return wireResult(rep.Response)
}

func wireResult(r wire.Response) (json.RawMessage, error) {
	if e := r.Error; e != nil {
		return nil, fmt.Errorf("server error: %w", e)
	}
	return r.Result, nil
}

// ListStdio lists the tools of the stdio server whose standard input is w and
// whose output is s, under the revision protocol names, detecting it when it
// is "auto" or empty. Discovery waits at most half of what remains of ctx's
// deadline, so that a legacy server, which does not answer it, still has the
// other half for initialize and the listing (v9 delta, section 3: no answer
// shows a legacy server; section 6: discovery and listing share the server's
// timeout).
func ListStdio(ctx context.Context, protocol string, w io.Writer, s *wire.Stream, opts mcp.ListOptions) (Listed, error) {
	got, kept, err := ListStdioKeep(ctx, protocol, w, s, opts, StdioSession{}, nil)
	if kept.Legacy != nil {
		kept.Legacy.Close()
	}
	return got, err
}

// StdioSession is what a stdio process that serves more than one exchange
// keeps of its revision (v9 delta, section 3: the revision holds for the life
// of the process): the revision decided, and under the legacy revision the
// session initialized on it. The zero value is a process not yet detected.
type StdioSession struct {
	Revision string
	Legacy   *LegacyStdio
}

// ListStdioKeep is ListStdio for a process that also serves calls and later
// listings. A session kept from an earlier exchange is used as it is, with no
// discovery and no second initialize; otherwise the revision is detected, and
// the session returned is what was decided, a legacy session open. next numbers
// the requests under the current revision; nil numbers them from 1.
//
// A listing that fails on a complete reply, a JSON-RPC error or a result the
// listing's bounds refuse, leaves the stream in step: the session is returned
// with the error, and the process can serve the next exchange. A listing that
// fails before a reply was read, or before the revision was decided, returns
// the zero session: the process's state is unknown.
func ListStdioKeep(ctx context.Context, protocol string, w io.Writer, s *wire.Stream, opts mcp.ListOptions, kept StdioSession, next func() int64) (Listed, StdioSession, error) {
	if next == nil {
		var n int64
		next = func() int64 { n++; return n }
	}
	info := DefaultClientInfo()
	switch {
	case kept.Legacy != nil:
		ls, err := listLegacy(ctx, kept.Legacy, opts)
		if err != nil {
			return Listed{}, inStep(kept, err), err
		}
		return Listed{Listing: ls, Revision: mcp.LegacyRevision}, kept, nil
	case kept.Revision == mcp.CurrentRevision:
		ls, err := listCurrent(ctx, w, s, opts, info, next)
		if err != nil {
			return Listed{}, inStep(kept, err), err
		}
		return Listed{Listing: ls, Revision: mcp.CurrentRevision}, kept, nil
	}
	if protocol == "" {
		protocol = mcp.ProtocolAuto
	}
	var wait time.Duration
	if dl, ok := ctx.Deadline(); ok {
		left := time.Until(dl)
		if left <= 0 {
			return Listed{}, StdioSession{}, context.DeadlineExceeded
		}
		if wait = left / 2; wait <= 0 {
			wait = left
		}
	}
	d := DiscoverStdio(protocol, wait, w, s, info)
	switch d.Outcome {
	case mcp.OutcomeCurrent:
		decided := StdioSession{Revision: d.Revision}
		ls, err := listCurrent(ctx, w, s, opts, info, next)
		if err != nil {
			return Listed{}, inStep(decided, err), err
		}
		return Listed{Listing: ls, Revision: d.Revision}, decided, nil
	case mcp.OutcomeLegacy:
		sess, err := OpenLegacyStdioContext(ctx, w, s, info)
		if err != nil {
			return Listed{}, StdioSession{}, err
		}
		decided := StdioSession{Revision: d.Revision, Legacy: sess}
		ls, err := listLegacy(ctx, sess, opts)
		if err != nil {
			kept := inStep(decided, err)
			if kept.Legacy == nil {
				sess.Close()
			}
			return Listed{}, kept, err
		}
		return Listed{Listing: ls, Revision: d.Revision}, decided, nil
	}
	if d.Err != nil {
		return Listed{}, StdioSession{}, d.Err
	}
	return Listed{}, StdioSession{}, errors.New(d.Reason)
}

// unanswered marks a listing that failed before a reply was read: the request
// may be unwritten or its reply still to come, so the stream is not in step.
type unanswered struct{ err error }

func (u unanswered) Error() string { return u.err.Error() }
func (u unanswered) Unwrap() error { return u.err }

// inStep returns sess when err came after a complete reply, and the zero
// session when it came before one.
func inStep(sess StdioSession, err error) StdioSession {
	var u unanswered
	if errors.As(err, &u) {
		return StdioSession{}
	}
	return sess
}

func listCurrent(ctx context.Context, w io.Writer, s *wire.Stream, opts mcp.ListOptions, info ClientInfo, next func() int64) (*mcp.Listing, error) {
	return mcp.ListTools(func(cursor string) (json.RawMessage, error) {
		r, err := SendCurrentStdioContext(ctx, w, s, next(), "tools/list", ListParams(cursor), info)
		if err != nil {
			return nil, unanswered{err}
		}
		return wireResult(r)
	}, opts)
}

func listLegacy(ctx context.Context, sess *LegacyStdio, opts mcp.ListOptions) (*mcp.Listing, error) {
	return mcp.ListTools(func(cursor string) (json.RawMessage, error) {
		r, err := sess.SendContext(ctx, sess.NextID(), "tools/list", ListParams(cursor))
		if err != nil {
			return nil, unanswered{err}
		}
		return wireResult(r)
	}, opts)
}

// RemoteLister lists remote servers and keeps each one's detected revision
// for the run (v9 delta, section 3, "Choosing the revision"); a later
// listing that fails in a way that contradicts it drops it, so the server is
// detected again next time.
type RemoteLister struct {
	Secrets config.SecretResolver
	// Tokens, when set, returns the token source of the stored login of a
	// server with no static credential, or nil for a server that has none
	// (LoginTokens). A server with a source sends the login's access token,
	// refreshed first when it has expired, to its configured origin only. An
	// error, an unusable login or a missing scope fails the listing with an
	// error wrapping auth.ErrLoginUnusable or an *auth.MissingScopeError,
	// before any request of the listing, and opens no login.
	Tokens func(ctx context.Context, name string, cfg config.MCPServer) (*auth.TokenSource, error)
	// Scrub, when set, receives every static credential value this lister
	// resolves, before it is used.
	Scrub *mcp.ScrubList

	mu   sync.Mutex
	kept map[string]mcp.Decision
}

func (l *RemoteLister) decision(ctx context.Context, name, protocol string, cur *CurrentHTTP) mcp.Decision {
	if protocol != mcp.ProtocolAuto {
		// A named revision sends nothing; there is nothing to keep.
		return DiscoverHTTP(ctx, protocol, cur)
	}
	l.mu.Lock()
	d, ok := l.kept[name]
	l.mu.Unlock()
	if ok {
		return d
	}
	d = DiscoverHTTP(ctx, protocol, cur)
	if d.Outcome == mcp.OutcomeCurrent || d.Outcome == mcp.OutcomeLegacy {
		l.mu.Lock()
		if l.kept == nil {
			l.kept = map[string]mcp.Decision{}
		}
		l.kept[name] = d
		l.mu.Unlock()
	}
	return d
}

func (l *RemoteLister) forget(name string) {
	l.mu.Lock()
	delete(l.kept, name)
	l.mu.Unlock()
}

// contradicts reports whether a listing failure is evidence that the server
// does not speak the kept revision: a 400, 404 or 405 that carried no
// JSON-RPC answer, a JSON-RPC error answering the handshake or the listing,
// or an initialize result naming another revision. An authentication
// failure, a 5xx, a transport failure, a malformed success and a listing
// past its bounds are reported as what they are and keep the decision.
func contradicts(err error) bool {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status == 400 || se.Status == 404 || se.Status == 405
	}
	var we *wire.Error
	return errors.As(err, &we) || errors.Is(err, ErrLegacyVersion)
}

// List lists the tools of the remote server name configured by cfg.
func (l *RemoteLister) List(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (Listed, error) {
	got, err := l.listOnce(ctx, name, cfg, opts)
	if err != nil && contradicts(err) {
		l.forget(name)
	}
	return got, err
}

// connect resolves the credential and builds the transport of the remote
// server name, as a listing and a call both send over it: the static
// credential goes through the transport, which attaches it to the configured
// origin only, and a stored login's token source, when there is one,
// wraps it. ts is that source, nil when the server has none. Every credential
// value resolved is added to Scrub before anything is sent with it.
func (l *RemoteLister) connect(ctx context.Context, name string, cfg config.MCPServer) (tr http.RoundTripper, ts *auth.TokenSource, err error) {
	var cred *mcp.Credential
	if cfg.Auth != nil {
		val, err := l.Secrets.Resolve(*cfg.Auth)
		if err != nil {
			return nil, nil, fmt.Errorf("auth secret: %w", err)
		}
		if cred, err = mcp.ParseStaticCredential(cfg.URL, val); err != nil {
			return nil, nil, fmt.Errorf("auth secret: %w", err)
		}
		if l.Scrub != nil {
			l.Scrub.AddCredential(cred)
		}
	}
	t, err := remote.NewTransport(remote.Config{URL: cfg.URL, AddressAllow: cfg.AddressAllow, AuthOrigins: cfg.AuthOrigins, Credential: cred})
	if err != nil {
		return nil, nil, err
	}
	if l.Tokens != nil && cfg.Auth == nil {
		if ts, err = l.Tokens(ctx, name, cfg); err != nil {
			return nil, nil, err
		}
	}
	return t, ts, nil
}

// listOnce lists cfg's tools under the kept or a freshly detected revision.
func (l *RemoteLister) listOnce(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions) (Listed, error) {
	tr, ts, err := l.connect(ctx, name, cfg)
	if err != nil {
		return Listed{}, err
	}
	rt := tr
	if ts != nil {
		// The login is checked, and refreshed, before detection sends
		// anything, so an unusable one fails the listing as itself.
		if rt, err = ts.Ready(ctx, tr); err != nil {
			return Listed{}, err
		}
	}
	protocol := cfg.Protocol
	if protocol == "" {
		protocol = mcp.ProtocolAuto
	}
	info := DefaultClientInfo()
	var n int64
	next := func() int64 { n++; return n }
	cur := &CurrentHTTP{URL: cfg.URL, Transport: rt, Info: info}
	d := l.decision(ctx, name, protocol, cur)
	switch d.Outcome {
	case mcp.OutcomeCurrent:
		ls, err := mcp.ListTools(func(cursor string) (json.RawMessage, error) {
			rep, err := cur.Send(ctx, next(), "tools/list", ListParams(cursor))
			if err != nil {
				return nil, err
			}
			return ResultOf(rep)
		}, opts)
		if err != nil {
			return Listed{}, err
		}
		return Listed{Listing: ls, Revision: d.Revision}, nil
	case mcp.OutcomeLegacy:
		sess, err := OpenLegacyHTTP(ctx, LegacyHTTPConfig{URL: cfg.URL, Transport: rt, Info: info})
		if err != nil {
			return Listed{}, err
		}
		defer sess.Close(context.WithoutCancel(ctx))
		ls, err := mcp.ListTools(func(cursor string) (json.RawMessage, error) {
			rep, err := sess.Call(ctx, "tools/list", ListParams(cursor))
			if err != nil {
				return nil, err
			}
			return ResultOf(rep)
		}, opts)
		if err != nil {
			return Listed{}, err
		}
		return Listed{Listing: ls, Revision: d.Revision}, nil
	}
	if d.Err != nil {
		return Listed{}, d.Err
	}
	return Listed{}, errors.New(d.Reason)
}
