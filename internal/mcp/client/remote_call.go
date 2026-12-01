package client

// The call of a remote server's tool (v9 delta, section 3, "One send", and
// section 7). A RemoteCaller reaches a server through the same credential,
// transport and address rules as the RemoteLister it is made from, and sends
// each tools/call once.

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

// errTurnEnded is why a call is not sent under an owner whose turn has ended.
var errTurnEnded = errors.New("mcp: the turn has ended")

// RemoteCaller sends tool calls to remote servers.
type RemoteCaller struct {
	// Lister gives the credential and transport of each server, as it does
	// for a listing.
	Lister *RemoteLister

	ids atomic.Int64

	mu       sync.Mutex
	sessions map[sessionKey]*ownedSession
	ended    map[string]bool // turns whose owners may open no session
	// afterSession, when set, runs between opening a session and sending on it.
	afterSession func()
	// beforeOpen, when set, runs after a session is registered and before it
	// is opened.
	beforeOpen func()
	endedLog   []string // order of ended, oldest first, bounded by maxEndedTurns
}

// maxEndedTurns bounds how many ended turns are remembered.
const maxEndedTurns = 4096

type sessionKey struct{ server, owner string }

// ownedSession is the legacy session of one owner with one server. Its lock
// holds the owner's calls one at a time.
type ownedSession struct {
	mu   sync.Mutex
	sess *LegacyHTTP
}

// Call sends one tools/call for tool with args to the server name configured
// by cfg, under revision, once. Under the legacy revision the call runs in
// the session of owner, opened on the owner's first call and used by no
// other owner. A login's access token is refreshed before the send, never
// after it; nothing is sent again.
func (c *RemoteCaller) Call(ctx context.Context, name string, cfg config.MCPServer, revision, tool string, args json.RawMessage, owner string) mcp.CallReply {
	notSent := func(err error) mcp.CallReply { return mcp.CallReply{Kind: mcp.CallNotSent, Err: err} }
	tr, ts, err := c.Lister.connect(ctx, name, cfg)
	if err != nil {
		return notSent(err)
	}
	rt := tr
	var opts mcp.CallOptions
	if ts != nil {
		rt = ts.Transport(tr)
		opts.Refresh = ts.Refresh
	}
	info := DefaultClientInfo()
	switch revision {
	case mcp.CurrentRevision:
		cur := &CurrentHTTP{URL: cfg.URL, Transport: rt, Info: info}
		return mcp.Call(ctx, CurrentHTTPCall(cur, c.ids.Add(1)), tool, args, opts)
	case mcp.LegacyRevision:
		os, err := c.session(ctx, name, owner, LegacyHTTPConfig{URL: cfg.URL, Transport: rt, Info: info})
		if err != nil {
			return notSent(err)
		}
		if c.afterSession != nil {
			c.afterSession()
		}
		os.mu.Lock()
		defer os.mu.Unlock()
		if os.sess == nil {
			// EndTurn or a drop closed the session after it was opened.
			return notSent(errTurnEnded)
		}
		reply := mcp.Call(ctx, LegacyHTTPCall(os.sess), tool, args, opts)
		switch reply.Kind {
		case mcp.CallResult, mcp.CallServerError, mcp.CallProtocolError, mcp.CallInputRequired, mcp.CallTask:
		default:
			// The session's state is unknown; the owner's next call opens
			// another.
			c.drop(name, owner, os)
		}
		return reply
	}
	return notSent(fmt.Errorf("mcp: no call under revision %q", revision))
}

// session returns the owner's session with the server, opening it first.
func (c *RemoteCaller) session(ctx context.Context, name, owner string, cfg LegacyHTTPConfig) (*ownedSession, error) {
	key := sessionKey{name, owner}
	c.mu.Lock()
	if c.ended[turnOf(owner)] {
		c.mu.Unlock()
		return nil, errTurnEnded
	}
	os := c.sessions[key]
	if os == nil {
		os = &ownedSession{}
		if c.sessions == nil {
			c.sessions = map[sessionKey]*ownedSession{}
		}
		c.sessions[key] = os
	}
	c.mu.Unlock()
	if c.beforeOpen != nil {
		c.beforeOpen()
	}

	os.mu.Lock()
	defer os.mu.Unlock()
	if os.sess != nil {
		return os, nil
	}
	// EndTurn may have run since the check above and dropped os from the map;
	// a session opened on it would be reachable by nothing that closes it.
	c.mu.Lock()
	live := !c.ended[turnOf(owner)] && c.sessions[key] == os
	c.mu.Unlock()
	if !live {
		return nil, errTurnEnded
	}
	sess, err := OpenLegacyHTTP(ctx, cfg)
	if err != nil {
		c.drop(name, owner, os)
		return nil, err
	}
	os.sess = sess
	return os, nil
}

// drop forgets and closes the session os, if it is still the owner's.
func (c *RemoteCaller) drop(name, owner string, os *ownedSession) {
	c.mu.Lock()
	if c.sessions[sessionKey{name, owner}] == os {
		delete(c.sessions, sessionKey{name, owner})
	}
	c.mu.Unlock()
	if os.sess != nil {
		os.sess.Close(context.Background())
		os.sess = nil
	}
}

// turnOf is the turn an owner named "turn:<id>/<participant>" belongs to, or
// "" for any other owner.
func turnOf(owner string) string {
	rest, ok := strings.CutPrefix(owner, "turn:")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return id
}

// EndTurn closes every session held for the turn's participants and opens no
// other for it.
func (c *RemoteCaller) EndTurn(turnID string) {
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
	var mine []*ownedSession
	for k, os := range c.sessions {
		if turnOf(k.owner) == turnID {
			mine = append(mine, os)
			delete(c.sessions, k)
		}
	}
	c.mu.Unlock()
	for _, os := range mine {
		// A call in flight is bounded by its own context; the session is
		// closed when it returns.
		os.mu.Lock()
		if os.sess != nil {
			os.sess.Close(context.Background())
			os.sess = nil
		}
		os.mu.Unlock()
	}
}

// EndApply closes every session held for the apply operation of turnID. It
// does not mark the turn ended: a later apply of the same turn opens its own
// sessions.
func (c *RemoteCaller) EndApply(turnID string) {
	owner := "apply:" + turnID
	c.mu.Lock()
	var mine []*ownedSession
	for k, os := range c.sessions {
		if k.owner == owner {
			mine = append(mine, os)
			delete(c.sessions, k)
		}
	}
	c.mu.Unlock()
	for _, os := range mine {
		os.mu.Lock()
		if os.sess != nil {
			os.sess.Close(context.Background())
			os.sess = nil
		}
		os.mu.Unlock()
	}
}
