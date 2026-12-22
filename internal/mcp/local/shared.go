package local

// The instances the run's listings and calls are served by, and the one the
// run shares (v9 delta, section 6, "Instances"; v26 delta, section 6, "Which
// process serves"). A slot holds the instance of one owner with one server
// and admits one use at a time. The run instance of a server whose instance
// is "run" has one slot for the run, held by the lister: the engine's
// listings and every owner's calls go through it, one at a time, to one
// process with one protocol stream, one revision decision and, under the
// legacy revision, one session, for the life of the process.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/wire"
)

// slot is the instance of one owner with one server. Its semaphore holds the
// owner's uses one at a time: one instance is never sent two requests at
// once, and a listing never shares the stream with a call.
type slot struct {
	turn string
	sem  chan struct{}

	cur        *live
	unresolved error
}

// live is one started instance and what it needs to be served and removed.
type live struct {
	inst   *mcp.Instance
	state  *mcp.StateDir
	tmp    string
	wsDir  string
	view   mcp.WorkspaceView
	stream *wire.Stream
	// revision is the revision decided for the process by its first
	// listing, kept for the process's life unless a later listing fails in
	// a way that contradicts it, when it is cleared and the next listing
	// detects again (v9 delta, section 3, "Choosing the revision"); empty
	// until then. A call is sent under the revision its turn was offered.
	revision string
	// legacy is the process's one legacy session, opened by the first
	// listing or call under that revision and kept for the process's life.
	legacy *client.LegacyStdio
	// ids numbers every request sent on the process's stream for the
	// stream's whole life: the current-revision listings and calls, and
	// the legacy session's requests too (client.OpenLegacyStdioOn). The
	// process is kept across a cancelled call, whose reply may still
	// arrive, and across a change of revision, and a reply is matched to
	// its request by id alone: no id is given twice on the stream, whatever
	// revision or session sends it. Discovery alone has an id of its own,
	// 0, which this source never gives (client.DiscoverStdio).
	ids wire.IDs

	once sync.Once
}

// runSlot returns the slot of the run instance of server, making it on
// first use.
func (l *Lister) runSlot(server string) (*slot, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return nil, ErrStopped
	}
	s := l.shared[server]
	if s == nil {
		s = &slot{sem: make(chan struct{}, 1)}
		if l.shared == nil {
			l.shared = map[string]*slot{}
		}
		l.shared[server] = s
	}
	return s, nil
}

// serve returns the slot's live instance, starting one for req when it has
// none or when the workspace copy is out of date. The slot's semaphore is
// held by the caller. Nothing starts on a closed gate.
func (l *Lister) serve(ctx context.Context, s *slot, req CallRequest) (*live, error) {
	if s.unresolved != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnresolved, s.unresolved)
	}
	if lv := s.cur; lv != nil && !lv.inst.Ended() {
		if req.Workspace == nil {
			return lv, nil
		}
		present, err := req.Workspace.Overlay()
		if err != nil {
			return nil, fmt.Errorf("mcp: overlay of the workspace copy: %w", err)
		}
		if lv.view.OverlaySHA256 == present {
			return lv, nil
		}
	}
	if s.cur != nil {
		// Ended after a cancelled call, or the overlay moved: the old process
		// must be confirmed gone before another reads its directories.
		old := s.cur
		if err := l.retire(old); err != nil {
			s.unresolved = err
			return nil, err
		}
		s.cur = nil
	}
	if err := l.gate(); err != nil {
		return nil, err
	}
	lv, err := l.start(ctx, req)
	if err != nil {
		if errors.Is(err, mcp.ErrContainmentUnverified) {
			// What may still run keeps its directories: nothing more starts
			// for this owner and server.
			s.unresolved = err
		}
		return nil, err
	}
	s.cur = lv
	return lv, nil
}

// start starts an instance for req with its own state directory, temporary
// directory and, for workspace = "scratch", workspace copy. The request
// carries the state the instance runs in: unconfined for a turn recorded
// none's own instance, confined for the run instance under a roster whose
// sandbox is "required" (v26 delta, section 6).
func (l *Lister) start(ctx context.Context, req CallRequest) (*live, error) {
	// A closed gate starts nothing, and must not make a directory either.
	if err := l.gate(); err != nil {
		return nil, err
	}
	kind, owner := mcp.TurnInstance, req.Participant
	sr := mcp.StateRequest{Server: req.Server, Kind: kind, State: req.Config.State, Participant: req.Participant}
	if req.Config.Instance == config.MCPInstanceRun {
		kind, owner = mcp.RunInstance, ""
		sr.Kind, sr.Participant = kind, ""
	} else {
		if strings.HasPrefix(req.Owner, applyOwnerPrefix) {
			// An apply instance has no workspace; its state directory is
			// keyed by the staging author.
			kind, owner = mcp.ApplyInstance, req.Owner
			sr.Kind, sr.Participant = kind, req.Author
			req.Workspace = nil
		}
		sum := sha256.Sum256([]byte(req.WorkspaceRoot))
		sr.WorkspaceHash = hex.EncodeToString(sum[:])
		// Only a roster whose sandbox is "required" gives the unconfined
		// instance a key of its own.
		sr.UnconfinedUnderRequired = !l.none() && l.unconfinedFor(req.Config, req.Unconfined)
	}
	state, err := l.dirs.Acquire(sr)
	if err != nil {
		return nil, fmt.Errorf("mcp: state directory of server %q: %w", req.Server, err)
	}
	lv := &live{state: state}
	fail := func(err error) (*live, error) {
		l.remove(lv)
		return nil, err
	}
	if lv.tmp, err = os.MkdirTemp(l.run.TempRoot, "mcp-instance-"); err != nil {
		return fail(fmt.Errorf("mcp: temporary directory of server %q: %w", req.Server, err))
	}
	lv.tmp = filepath.Clean(lv.tmp)
	rec := mcp.InstanceRecord{Server: req.Server, Kind: kind, Owner: owner, TempDir: lv.tmp}
	if req.Workspace != nil {
		if lv.wsDir, err = os.MkdirTemp(l.run.TempRoot, "mcp-workspace-"); err != nil {
			return fail(fmt.Errorf("mcp: workspace directory of server %q: %w", req.Server, err))
		}
		lv.wsDir = filepath.Clean(lv.wsDir)
		if lv.view, err = req.Workspace.Build(lv.wsDir); err != nil {
			return fail(fmt.Errorf("mcp: build workspace copy of server %q: %w", req.Server, err))
		}
		rec.WorkspaceDir = lv.wsDir
	}
	ireq := mcp.InstanceRequest{InstanceRecord: state.For(rec), Unconfined: l.unconfinedFor(req.Config, req.Unconfined)}
	inst, err := l.instances.Open(ctx, ireq)
	if err != nil {
		if errors.Is(err, mcp.ErrContainmentUnverified) {
			// What may still run keeps its directories until it is confirmed
			// gone.
			return nil, fmt.Errorf("mcp: start server %q: %w", req.Server, err)
		}
		return fail(fmt.Errorf("mcp: start server %q: %w", req.Server, err))
	}
	lv.inst = inst
	lv.stream = &wire.Stream{Messages: wire.NewLineReader(inst.Stdout(), wire.DefaultLimits())}
	return lv, nil
}

// listShared lists the server through its run instance, for the turn turnID
// or for no turn. It takes the run slot, meets the gate, runs the turn's
// self-test when the listing is a turn's, starts the run instance if it is
// not running, meets the gate again, lists on its stream and leaves it
// running. The listing is bounded by ctx and the
// server's timeout_s through discovery as through tools/list (listBounded).
// A listing that the process answered whole but that is refused keeps the
// process; if what it answered contradicts the revision decided for it, the
// decision is dropped and the next listing detects again, on the same
// process unless its one legacy session is open, when the process ends so
// that no second session is opened beside the first. One that is cancelled,
// times out or leaves the stream's state unknown ends the process before
// the slot is released, and the next use starts another.
func (l *Lister) listShared(ctx context.Context, name string, cfg config.MCPServer, opts mcp.ListOptions, turnID string) (client.Listed, error) {
	notOffered := func(err error) (client.Listed, error) {
		return client.Listed{}, fmt.Errorf("%w: %s: %w", mcp.ErrNotOffered, name, err)
	}
	s, err := l.runSlot(name)
	if err != nil {
		return notOffered(err)
	}
	if l.beforeSlotWait != nil {
		l.beforeSlotWait(name)
	}
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return notOffered(ctx.Err())
	}
	defer func() { <-s.sem }()
	// The gate is met where the listing uses it, not only where it was
	// admitted: once it holds the slot, before any self-test runs for it,
	// and again immediately before the stream is used. The gate may have
	// closed while the listing waited for the slot or for a self-test, and
	// a closed gate sends nothing to a running process as it starts none
	// (as Instance.Call has it for a call).
	if err := l.gate(); err != nil {
		return notOffered(err)
	}
	if turnID != "" {
		if reason := l.selfTest(ctx, turnID); reason != "" {
			return client.Listed{}, fmt.Errorf("%w: %s: %s", mcp.ErrNotOffered, name, reason)
		}
	}
	lv, err := l.serve(ctx, s, CallRequest{Server: name, Config: cfg, Owner: RunOwner})
	if err != nil {
		return notOffered(err)
	}
	if err := l.gate(); err != nil {
		return notOffered(err)
	}
	lctx, cancel := context.WithTimeout(ctx, timeout(cfg))
	defer cancel()
	got, abandoned, err := l.listBounded(lctx, lv, cfg, opts)
	if err != nil {
		var endErr error
		// An abandoned listing may still be deciding: only a listing that
		// returned is read for what it decided.
		contradicted := abandoned == nil && contradicts(lv.revision, err)
		if contradicted {
			// The server is not offered for this turn and is detected again
			// before the next (v9 delta, section 3).
			lv.revision = ""
		}
		if !keepsStream(err) || lv.inst.Ended() || (contradicted && lv.legacy != nil) {
			// The stream's state is unknown, or the process's one legacy
			// session is open and detection must not open another beside
			// it: the instance ends and the next use starts another.
			endErr = l.retire(lv)
			s.unresolved = endErr
			s.cur = nil
			if endErr == nil && abandoned != nil {
				// The process is confirmed gone and its pipes closed, so the
				// abandoned listing has returned or is about to: the slot is
				// released only once nothing of it runs.
				<-abandoned
			}
		}
		_, nerr := notOffered(err)
		return client.Listed{}, errors.Join(nerr, endErr)
	}
	if lv.inst.Ended() && s.cur == lv {
		s.unresolved = l.retire(lv)
		s.cur = nil
	}
	return got, nil
}

// listed is the outcome of a listing run by listBounded.
type listed struct {
	v   client.Listed
	err error
}

// listBounded runs listOn under ctx and returns when it returns or when ctx
// ends, whichever is first, as mcp.Offer bounds the listing of a listing
// instance (v9 delta, sections 3 and 6). A write the process does not read,
// or a read of an answer it does not send, is held by no bound of the
// protocol clients' own, so a listing cancelled or past its deadline during
// discovery would otherwise wait on the process. When ctx ends first, the
// listing is abandoned with ctx's error and the returned channel, closed
// when the abandoned listing has returned, is non-nil: it returns once the
// process's pipes close, which retiring the process does. A result that
// raced the bound still counts.
func (l *Lister) listBounded(ctx context.Context, lv *live, cfg config.MCPServer, opts mcp.ListOptions) (client.Listed, <-chan struct{}, error) {
	ch := make(chan listed, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		v, err := l.listOn(ctx, lv, cfg, opts)
		ch <- listed{v, err}
	}()
	select {
	case r := <-ch:
		return r.v, nil, r.err
	case <-ctx.Done():
		select {
		case r := <-ch:
			return r.v, nil, r.err
		default:
		}
		return client.Listed{}, done, ctx.Err()
	}
}

// keepsStream reports whether a listing's error left the process's stream
// usable: the process answered whole and the client refused what it said, a
// JSON-RPC error reply or a listing past the bounds (mcp.ErrListing). A
// timeout, an ended read, a malformed message or a passed message bound
// leaves the stream's state unknown.
func keepsStream(err error) bool {
	var rpc *wire.Error
	return errors.Is(err, mcp.ErrListing) || errors.As(err, &rpc)
}

// contradicts reports whether a listing's error, from a reply the process
// answered whole, contradicts the revision decided for the process (v9
// delta, section 3, "Choosing the revision"): the unsupported-version error
// the current revision defines, in reply to tools/list under either
// revision, or, under the legacy revision, an initialize the server refused
// with a JSON-RPC error. An ordinary application error and a listing past
// its bounds (mcp.ErrListing) contradict nothing: the server answered under
// the revision and refused the request or said more than the client takes.
func contradicts(revision string, err error) bool {
	var rpc *wire.Error
	if !errors.As(err, &rpc) {
		return false
	}
	switch revision {
	case mcp.CurrentRevision:
		return rpc.Code == mcp.CodeUnsupportedVersion
	case mcp.LegacyRevision:
		return rpc.Code == mcp.CodeUnsupportedVersion || errors.Is(err, client.ErrLegacyInitialize)
	}
	return false
}

// listOn lists the server's tools on the live instance lv. The revision is
// decided by the first listing on the process and kept for its life unless
// contradicted (contradicts); a later listing sends no discovery and, under
// the legacy revision, no initialize.
func (l *Lister) listOn(ctx context.Context, lv *live, cfg config.MCPServer, opts mcp.ListOptions) (client.Listed, error) {
	w, s := lv.inst.Stdin(), lv.stream
	if lv.revision == "" {
		protocol := cfg.Protocol
		if protocol == "" {
			protocol = mcp.ProtocolAuto
		}
		// Discovery waits at most half of what remains, so that a legacy
		// server, which does not answer it, still has the other half for
		// initialize and the listing (client.ListStdio).
		var wait time.Duration
		if dl, ok := ctx.Deadline(); ok {
			left := time.Until(dl)
			if left <= 0 {
				return client.Listed{}, context.DeadlineExceeded
			}
			if wait = left / 2; wait <= 0 {
				wait = left
			}
		}
		d := client.DiscoverStdio(protocol, wait, w, s, l.info)
		switch d.Outcome {
		case mcp.OutcomeCurrent, mcp.OutcomeLegacy:
			lv.revision = d.Revision
		default:
			if d.Err != nil {
				return client.Listed{}, d.Err
			}
			return client.Listed{}, errors.New(d.Reason)
		}
	}
	result := func(r wire.Response, err error) (json.RawMessage, error) {
		if err != nil {
			return nil, err
		}
		if r.Error != nil {
			return nil, fmt.Errorf("server error: %w", r.Error)
		}
		return r.Result, nil
	}
	var fetch mcp.Fetch
	switch lv.revision {
	case mcp.CurrentRevision:
		fetch = func(cursor string) (json.RawMessage, error) {
			return result(client.SendCurrentStdioContext(ctx, w, s, lv.ids.Next(), "tools/list", client.ListParams(cursor), l.info))
		}
	case mcp.LegacyRevision:
		if lv.legacy == nil {
			sess, err := client.OpenLegacyStdioOn(ctx, w, s, l.info, &lv.ids)
			if err != nil {
				return client.Listed{}, err
			}
			lv.legacy = sess
		}
		fetch = func(cursor string) (json.RawMessage, error) {
			return result(lv.legacy.SendContext(ctx, lv.legacy.NextID(), "tools/list", client.ListParams(cursor)))
		}
	default:
		return client.Listed{}, fmt.Errorf("mcp: no listing under revision %q", lv.revision)
	}
	ls, err := mcp.ListTools(fetch, opts)
	if err != nil {
		return client.Listed{}, err
	}
	return client.Listed{Listing: ls, Revision: lv.revision}, nil
}

// exchange returns the exchange that carries a call over lv's pipes under
// revision. Under the legacy revision the process has one session, opened by
// its first listing or call and kept for its life.
func (l *Lister) exchange(ctx context.Context, server, revision string, lv *live) (mcp.Exchange, error) {
	switch revision {
	case mcp.CurrentRevision:
		return client.CurrentStdioCall(lv.inst.Stdin(), lv.stream, lv.ids.Next(), l.info), nil
	case mcp.LegacyRevision:
		if lv.legacy == nil {
			sess, err := client.OpenLegacyStdioOn(ctx, lv.inst.Stdin(), lv.stream, l.info, &lv.ids)
			if err != nil {
				// The call was not sent; the session's state is unknown.
				return mcp.Exchange{}, fmt.Errorf("mcp: initialize server %q: %w", server, err)
			}
			lv.legacy = sess
		}
		return client.LegacyStdioCall(lv.legacy), nil
	}
	return mcp.Exchange{}, fmt.Errorf("mcp: no call under revision %q", revision)
}

// retire ends lv's instance through the termination sequence and, once the
// backend has confirmed that nothing of it remains, removes its directories.
// An instance that cannot be confirmed gone keeps them, and the error says so.
func (l *Lister) retire(lv *live) error {
	if lv == nil || lv.inst == nil {
		return nil
	}
	if err := lv.inst.End(); err != nil {
		return err
	}
	lv.once.Do(func() { l.remove(lv) })
	return nil
}

// remove releases the state directory and removes the temporary directory
// and workspace copy of lv, and the supervisor lock beside the former.
func (l *Lister) remove(lv *live) {
	if lv.state != nil {
		_ = lv.state.Release()
	}
	for _, d := range []string{lv.wsDir, lv.tmp} {
		if d != "" {
			_ = os.RemoveAll(d)
		}
	}
	if lv.tmp != "" {
		_ = os.Remove(mcp.InstanceLock(lv.tmp))
	}
}

// endSlot ends the slot's instance once the use in flight, if any, has
// returned: it waits for the slot's semaphore, and a call or listing is
// bounded by its own context.
func (l *Lister) endSlot(s *slot) {
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	if err := l.retire(s.cur); err != nil {
		s.unresolved = err
		return
	}
	s.cur = nil
}
