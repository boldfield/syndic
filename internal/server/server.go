// Package server serves the control socket protocol.
//
// A subscriber whose socket stops taking frames for stallGrace, or that the
// hub finds lagging, is closed by the server on its own within lagGrace more,
// whether or not it ever reads again. Before closing, the server attempts
// error{code: "lagging", last_seq} under a write deadline. It never writes
// anything after a partly written frame: a frame is either completed or the
// connection is closed.
//
// On Linux the server raises the socket's send buffer and holds every frame
// until the socket has room for it and for the notice besides, so a
// subscriber that stops reading is sent the notice before it is closed.
// Replies still queued when it lags go ahead of the notice only if they fit
// in the room left beside it; the rest are dropped. A
// frame larger than the buffer the kernel allows (net.core.wmem_max) cannot
// be held back that way; a subscriber that stops reading partway through one
// is closed without the notice. On other platforms the server cannot tell how
// full the socket is, and a lagging subscriber may be closed without the
// notice.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/wire"
)

// Engine is the interface the server calls to handle requests.
type Engine interface {
	Hello() wire.HelloReply
	Status() (wire.StatusReply, error)
	Submit(wire.SubmitRequest) (wire.SubmitReply, error)
	Cancel(turnID string) error
	Override(turnID, reason string) error
	Apply(turnID string) (wire.ApplyReply, error)
	ApplyAfter(turnID, continueAfter string) (wire.ApplyReply, error)
	Discard(turnID string) (wire.DiscardReply, error)
	Release(wire.ReleaseRequest) (wire.ReleaseReply, error)
	Resume(wire.ResumeRequest) (wire.ResumeReply, error)
	Suspend(wire.SuspendRequest) (wire.SuspendReply, error)
	EnumerateFiles(req engine.FilesRequest, maxBody int) (engine.FilesPage, error)
	Stopping() <-chan struct{}
	RefuseIfStopping() error
	CloseSubmission(submissionID string) (journal.CloseResult, error)
	CreateConversation(engine.ConversationCreation) (wire.ConversationCreateReply, error)
	DescribePreset(name string) (wire.PresetReply, error)
	ConversationSandbox(engine.ConversationSandboxChange) (wire.ConversationSandboxReply, error)
	EffectCheckRules(turnID string, effects []wire.EffectResult)
	Reload(ctx context.Context, force bool) (wire.ReloadAcceptedReply, error)
}

// Options configures a Server.
type Options struct {
	Paths         lockfile.Paths
	Engine        Engine
	Store         *journal.Store
	Hub           *hub.Hub
	FrameObserver func(encodedLen int) // optional test hook

	// Test seams of conversation_name; both are optional.
	//
	// AfterNameStoppingTest is called with the request id of a change just
	// after it has passed the stopping test, and the change goes on when it
	// returns.
	AfterNameStoppingTest func(requestID string)
	// AfterNameRead is called with the request id of a change just after it
	// has read the conversation's name, before it asks the journal to change it.
	AfterNameRead func(requestID string)
	// AfterHiddenRead is called with the request id of a conversation_hidden
	// change just after it has read the conversation's state, before it asks
	// the journal to change it.
	AfterHiddenRead func(requestID string)
	// AfterWorkspaceHiddenChecks is called with the request id of a
	// workspace_hidden change just after it has passed its checks, before it
	// asks the journal to change the workspace.
	AfterWorkspaceHiddenChecks func(requestID string)
	// WithholdNameReply is asked, with the request id, once a
	// conversation_name request has been carried through and is about to be
	// answered, whether its answer is to be kept from the client. An answer
	// that is withheld is never sent; the connection ends without it.
	WithholdNameReply func(requestID string) bool

	// WithholdFeatures is a test seam that makes the server one of an engine
	// that lacks features, built from the real server and not a second
	// implementation. A feature named here is left out of hello, and what goes
	// with it is not done: without conversation_names the items of
	// conversations carry no name and conversation_name is answered
	// bad_request, as an engine from before it would; without
	// conversation_select that request is answered bad_request, and likewise
	// workspaces for workspaces. Withholding
	// conversation_names withholds conversation_select too, which needs it.
	// Without submissions, forks or presets, the submission,
	// conversation_create or preset request is answered bad_request, as an
	// unknown request is. Their other parts stay: replies still carry their
	// members, and a submit's require_manifest_hash is still enforced rather
	// than ignored, so nothing the seam withholds is ignored silently.
	WithholdFeatures []string

	// StopClients, when set, is what has the server tell its clients the
	// engine is stopping, close them and close its listener, in place of the
	// engine beginning to stop. The daemon's top level sets it, so that the
	// handoff of a reload closes the clients and the listener only once the
	// engine's work has ended (v12 delta, section 4, steps 1 and 2); until
	// then every request is answered as the stopping state answers it.
	StopClients <-chan struct{}
}

// Server serves the control socket protocol.
type Server struct {
	paths                      lockfile.Paths
	engine                     Engine
	store                      *journal.Store
	hub                        *hub.Hub
	frameObserver              func(encodedLen int)
	afterNameStop              func(requestID string)
	afterNameRead              func(requestID string)
	afterHiddenRead            func(requestID string)
	afterWorkspaceHiddenChecks func(requestID string)
	withholdName               func(requestID string) bool
	withheld                   map[string]bool
	stopClients                <-chan struct{}
	turnStates                 turnStates

	mu       sync.Mutex
	listener net.Listener
	conns    map[*connection]bool
	wg       sync.WaitGroup
}

// New creates a new Server.
func New(o Options) *Server {
	return &Server{
		paths:                      o.Paths,
		engine:                     o.Engine,
		store:                      o.Store,
		hub:                        o.Hub,
		frameObserver:              o.FrameObserver,
		afterNameStop:              o.AfterNameStoppingTest,
		afterNameRead:              o.AfterNameRead,
		afterHiddenRead:            o.AfterHiddenRead,
		afterWorkspaceHiddenChecks: o.AfterWorkspaceHiddenChecks,
		withholdName:               o.WithholdNameReply,
		withheld:                   withheldFeatures(o.WithholdFeatures),
		stopClients:                o.StopClients,
		conns:                      make(map[*connection]bool),
	}
}

// Listen removes a stale socket, listens on the socket path, and sets mode 0600.
// It assumes the caller holds the engine lock.
func (s *Server) Listen() error {
	if err := lockfile.RemoveStaleSocket(s.paths); err != nil {
		return fmt.Errorf("remove stale socket: %w", err)
	}

	listener, err := net.Listen("unix", s.paths.Socket)
	if err != nil {
		return fmt.Errorf("listen on socket: %w", err)
	}

	if err := os.Chmod(s.paths.Socket, 0600); err != nil {
		_ = listener.Close()
		return fmt.Errorf("chmod socket: %w", err)
	}

	s.mu.Lock()
	s.listener = listener
	s.mu.Unlock()

	return nil
}

// Serve accepts connections and handles requests until ctx is done or the
// engine is stopping (or, with Options.StopClients, until that is closed).
// Every open connection is sent error{code: "stopping"} when the engine
// stops, and is closed either way before Serve returns.
func (s *Server) Serve(ctx context.Context) error {
	s.mu.Lock()
	listener := s.listener
	s.mu.Unlock()
	if listener == nil {
		return errors.New("server not listening")
	}
	stopClients := s.stopClients
	if stopClients == nil {
		stopClients = s.engine.Stopping()
	}

	stopped := make(chan bool, 1)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		select {
		case <-stopClients:
			stopped <- true
		case <-ctx.Done():
			stopped <- false
		case <-quit:
			return
		}
		_ = listener.Close()
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			select {
			case engineStopped := <-stopped:
				if engineStopped {
					s.notifyStopping()
				}
				s.closeConnections()
				s.wg.Wait()
				return nil
			default:
			}
			s.closeConnections()
			s.wg.Wait()
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("accept connection: %w", err)
		}

		c := s.newConnection(conn)
		s.mu.Lock()
		s.conns[c] = true
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			c.handle()
		}()
	}
}

func (s *Server) snapshotConnections() []*connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	conns := make([]*connection, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	return conns
}

// stoppingGrace bounds each step of shutdown for one client: being queued the
// events the journal holds, being written what is queued, and taking the
// stopping notice.
const stoppingGrace = time.Second

// notifyStopping tells every connection the engine is stopping and waits for
// the notice to be written or given up on. Subscribers are first given the
// events the journal holds (engine_stopping among them); the notice is the
// last frame a connection gets. Connections are handled together so clients
// that are not reading cost one grace in all.
func (s *Server) notifyStopping() {
	maxSeq, err := s.store.MaxSeq()
	if err != nil {
		fmt.Fprintf(os.Stderr, "server: stopping: %v\n", err)
		maxSeq = 0
	}
	var wg sync.WaitGroup
	for _, c := range s.snapshotConnections() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.stop(maxSeq)
		}()
	}
	wg.Wait()
}

func (s *Server) closeConnections() {
	for _, c := range s.snapshotConnections() {
		_ = c.conn.Close()
	}
}

// Close closes the listener and all connections.
func (s *Server) Close() error {
	s.mu.Lock()
	listener := s.listener
	s.listener = nil
	s.mu.Unlock()

	var err error
	if listener != nil {
		if closeErr := listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = closeErr
		}
	}
	s.closeConnections()
	return err
}

// openTurnState returns the state in the most recent turn_state event of an
// open turn.
func (s *Server) openTurnState(turnID string) (string, error) {
	return s.turnStates.latest(s.store, s.engine.Hello().RunFirstSeq, turnID)
}

func (s *Server) removeConnection(c *connection) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

// maxOutbound bounds the events queued for a subscriber. Past it the
// subscription waits for the sender, so a reader that keeps up paces its own
// replay; the hub's live queue decides when it has fallen behind.
const maxOutbound = 256

// stallGrace is how long one frame may wait for a subscriber's socket to take
// it before the subscriber is lagging.
const stallGrace = 2 * time.Second

// lagGrace bounds the writes that end a lagging connection: the rest of a
// frame already partly written, the replies queued, and the notice.
const lagGrace = 2 * time.Second

// roomPoll is how often a frame waiting for socket room looks again.
const roomPoll = 5 * time.Millisecond

// errDropped reports a frame that was given up on before any of it was
// written.
var errDropped = errors.New("frame dropped")

// gate says how a frame being written waits for socket room.
type gate int

const (
	gateNone  gate = iota // the final frame: written at once, into the room kept for it
	gateReply             // waits for room
	gateEvent             // waits for room, or is dropped
)

// connection handles one client connection. Every frame goes through one
// queue, written in order by the sender goroutine alone, which is the only
// writer of the socket.
type connection struct {
	server *Server
	// ctx ends when the client's connection is done being read; set before
	// the first request is handled.
	ctx    context.Context
	conn   net.Conn
	reader *wire.Reader
	writer *wire.Writer
	// room reports whether n more bytes fit in the socket while leaving
	// room for a final notice; nil when the platform cannot tell. strict
	// refuses a frame that fits only by blocking until the peer reads.
	room func(n int, strict bool) bool

	// gate and gateSub describe the frame being written; gateSub is the
	// subscription of an event. Only the sender touches them.
	gate    gate
	gateSub *hub.Subscription

	mu sync.Mutex
	// changed is broadcast whenever a subscription waiting for queue space
	// should look again.
	changed *sync.Cond
	queue   []outFrame
	events  int // events in queue
	// final is the last frame before the connection closes: stopping,
	// lagging, or a handshake or frame error. Nothing is queued once it is
	// set. Queued frames still go first, until dropAt; a zero dropAt drops
	// them at once. A lagging final drops only events.
	final  *finalFrame
	dropAt time.Time
	shut   bool // the connection is going away; the sender quits
	sub    *hub.Subscription
	// queuedSeq and writtenSeq are the last event seq of sub queued and
	// written.
	queuedSeq  int64
	writtenSeq int64
	wake       chan struct{}
	senderDone chan struct{}
	// reloads counts the reload requests whose reply is not yet queued;
	// stopAt is when the stopping notice was asked for. The notice waits
	// for those replies (stop).
	reloads int
	stopAt  time.Time
}

type outFrame struct {
	frame wire.Frame
	sub   *hub.Subscription // set for an event
}

type finalFrame struct {
	id      string
	err     wire.Error
	lagging bool // last_seq is filled in with the last event written
}

// newConnection builds a connection with its reader and writer in place, so
// it is safe to publish to other goroutines (the stop notice) at once.
func (s *Server) newConnection(conn net.Conn) *connection {
	c := &connection{
		server:     s,
		conn:       conn,
		reader:     wire.NewReader(conn),
		room:       socketRoom(conn),
		wake:       make(chan struct{}, 1),
		senderDone: make(chan struct{}),
	}
	c.changed = sync.NewCond(&c.mu)
	c.writer = wire.NewWriter(gateWriter{c})
	if s.frameObserver != nil {
		c.writer.SetObserver(s.frameObserver)
	}
	go c.send()
	return c
}

func (c *connection) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// enqueue queues a reply or error frame, unless the connection is closing.
func (c *connection) enqueue(f wire.Frame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.final != nil || c.shut {
		return
	}
	c.queue = append(c.queue, outFrame{frame: f})
	c.signal()
}

// enqueueEvent queues an event of sub, waiting while the queue holds
// maxOutbound events. It reports false when sub should stop forwarding: it is
// no longer current, or the connection is closing.
func (c *connection) enqueueEvent(sub *hub.Subscription, ev journal.Event) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.sub == sub && c.final == nil && !c.shut && c.events >= maxOutbound {
		c.changed.Wait()
	}
	if c.sub != sub || c.final != nil || c.shut {
		return false
	}
	frame := wire.NewEvent(ev.Seq, ev.Kind, ev.At, ev.Data)
	frame.TurnID = ev.TurnID
	if frame.TurnID != "" && !eventFrameFits(frame) {
		// OQ-28: a row that fit the frame limit before turn_id must still be
		// delivered; the writer would drop it whole.
		frame.TurnID = ""
	}
	c.queue = append(c.queue, outFrame{frame: frame, sub: sub})
	c.events++
	c.queuedSeq = ev.Seq
	c.signal()
	return true
}

// eventFrameFits reports whether f encodes within the frame limit. Only a
// body near the limit is encoded to find out.
func eventFrameFits(f wire.Frame) bool {
	if len(f.Body) < wire.MaxFrameBytes/2 {
		return true
	}
	f.V = wire.ProtocolVersion
	data, err := json.Marshal(f)
	return err == nil && len(data)+1 <= wire.MaxFrameBytes
}

// lagging ends the connection with the lagging notice if sub is current.
func (c *connection) lagging(sub *hub.Subscription) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sub == sub {
		c.lagLocked()
	}
}

// stalled is called when a frame has waited stallGrace for the socket. A
// subscriber that is not reading is lagging.
func (c *connection) stalled() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sub != nil {
		c.lagLocked()
	}
}

// lagLocked drops the queued events and makes lagging, with the last event
// the client was written, the last frame. Queued replies still go first if
// they fit beside it, and are dropped if they do not (gateWriter). A
// frame already partly written is finished first, so whatever the client
// reads ends with the notice; all of it must be written within lagGrace, or
// the connection is closed without the notice.
func (c *connection) lagLocked() {
	if c.final != nil || c.shut {
		return
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(lagGrace))
	c.final = &finalFrame{err: wire.Error{Code: wire.ErrorCodeLagging}, lagging: true}
	c.dropLocked()
	c.signal()
}

// finish makes e the last frame. Frames already queued go first, for at most
// drain; writes are given up on after deadline.
func (c *connection) finish(id string, e wire.Error, drain, deadline time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.final != nil || c.shut {
		return
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(deadline))
	c.final = &finalFrame{id: id, err: e}
	if drain > 0 {
		c.dropAt = time.Now().Add(drain)
	} else {
		c.dropLocked()
	}
	c.changed.Broadcast()
	c.signal()
}

// dropLocked gives up queued frames for the final frame: only events for
// lagging, everything otherwise, or everything once the connection is shut.
func (c *connection) dropLocked() {
	if c.shut || c.final == nil || !c.final.lagging {
		c.queue = nil
	} else if c.events > 0 {
		c.queue = repliesOnly(c.queue)
	}
	c.events = 0
	c.changed.Broadcast()
}

// repliesOnly returns queue without its events, reusing its storage.
func repliesOnly(queue []outFrame) []outFrame {
	kept := queue[:0]
	for _, item := range queue {
		if item.sub == nil {
			kept = append(kept, item)
		}
	}
	clear(queue[len(kept):])
	return kept
}

// droppingLocked reports whether queued frames are being given up for the
// final frame.
func (c *connection) droppingLocked() bool {
	return c.final != nil && (c.dropAt.IsZero() || !time.Now().Before(c.dropAt))
}

// stop sends the stopping notice once the subscriber, if any, has been queued
// every event up to maxSeq, and waits for the sender to finish.
//
// A reload request on the connection is answered first: the engine stops
// on admitting it, and its reload_accepted, or the stopping refusal of one
// whose check a stop signal ended, goes out under the connection's ordinary
// write deadline before the notice (v12 delta, section 3, step 6).
func (c *connection) stop(maxSeq int64) {
	start := time.Now()
	// Set first: it releases a write that is already stuck.
	_ = c.conn.SetWriteDeadline(start.Add(2 * stoppingGrace))
	c.mu.Lock()
	c.stopAt = start
	c.mu.Unlock()
	for time.Since(start) < stoppingGrace {
		c.mu.Lock()
		caughtUp := (c.sub == nil || c.queuedSeq >= maxSeq) && c.reloads == 0 || c.final != nil || c.shut
		c.mu.Unlock()
		if caughtUp {
			break
		}
		time.Sleep(roomPoll)
	}
	c.finish("", wire.Error{Code: wire.ErrorCodeStopping}, stoppingGrace, 2*stoppingGrace)
	<-c.senderDone
}

// shutdown stops the sender and closes the socket.
func (c *connection) shutdown() {
	c.mu.Lock()
	c.shut = true
	c.dropLocked()
	c.signal()
	c.mu.Unlock()
	_ = c.conn.Close()
}

// next returns the next frame to write, or the final frame, or false once the
// connection is shut.
func (c *connection) next() (outFrame, *wire.Frame, bool) {
	for {
		c.mu.Lock()
		if c.shut {
			c.mu.Unlock()
			return outFrame{}, nil, false
		}
		if c.droppingLocked() {
			c.dropLocked()
		}
		if len(c.queue) > 0 {
			item := c.queue[0]
			c.queue[0] = outFrame{}
			c.queue = c.queue[1:]
			if item.sub != nil {
				c.events--
				c.changed.Broadcast()
			}
			c.mu.Unlock()
			return item, nil, true
		}
		if c.final != nil {
			e := c.final.err
			if c.final.lagging {
				last := c.writtenSeq
				e.LastSeq = &last
			}
			id := c.final.id
			c.mu.Unlock()
			frame, err := wire.NewError(id, &e)
			if err != nil {
				fmt.Fprintf(os.Stderr, "server: %v\n", err)
				return outFrame{}, nil, false
			}
			return outFrame{}, &frame, true
		}
		c.mu.Unlock()
		<-c.wake
	}
}

// send writes the queue to the socket until the final frame or the end of
// the connection, then closes the socket.
func (c *connection) send() {
	defer close(c.senderDone)
	defer func() {
		c.mu.Lock()
		c.shut = true
		c.dropLocked()
		c.mu.Unlock()
		_ = c.conn.Close()
	}()
	for {
		item, final, ok := c.next()
		if !ok {
			return
		}
		if final != nil {
			c.gate, c.gateSub = gateNone, nil
			c.logSend(c.writer.Write(*final))
			return
		}
		err := c.write(item)
		switch {
		case err == nil:
			if item.sub != nil {
				c.mu.Lock()
				if c.sub == item.sub {
					c.writtenSeq = item.frame.Seq
				}
				c.mu.Unlock()
			}
		case errors.Is(err, errDropped):
		case errors.Is(err, wire.ErrFrameTooLarge):
			// Nothing was written; the frame was measured first.
			if item.sub != nil {
				fmt.Fprintf(os.Stderr, "server: event %d over the frame limit\n", item.frame.Seq)
				continue
			}
			frame, ferr := wire.NewError(item.frame.ID, &wire.Error{Code: wire.ErrorCodeFrame})
			if ferr == nil {
				ferr = c.write(outFrame{frame: frame})
			}
			if ferr != nil && !errors.Is(ferr, errDropped) {
				c.logSend(ferr)
				return
			}
		default:
			c.logSend(err)
			return
		}
	}
}

// write writes one queued frame. If the socket has not taken it within
// stallGrace, a subscriber is lagging.
func (c *connection) write(item outFrame) error {
	c.gate, c.gateSub = gateReply, item.sub
	if item.sub != nil {
		c.gate = gateEvent
	}
	watchdog := time.AfterFunc(stallGrace, c.stalled)
	err := c.writer.Write(item.frame)
	watchdog.Stop()
	c.gate, c.gateSub = gateNone, nil
	return err
}

// gateWriter writes encoded frames to the socket. A frame is held until the
// socket has room for it and a final notice besides, so a subscriber that
// stops reading can still be told it is lagging. A held event is dropped if
// the connection gives up on its queue meanwhile; a held reply is dropped
// when everything queued is. Once lagging, a reply goes only if it fits in
// the room left beside the notice, and is dropped otherwise: the peer is not
// reading, so waiting would only spend the time the notice has.
type gateWriter struct{ c *connection }

func (g gateWriter) Write(p []byte) (int, error) {
	c := g.c
	if c.gate != gateNone && c.room != nil {
		for {
			c.mu.Lock()
			lagging := c.final != nil && c.final.lagging
			c.mu.Unlock()
			if c.room(len(p), lagging) {
				break
			}
			c.mu.Lock()
			drop := c.shut || c.droppingLocked()
			if c.gate == gateEvent {
				drop = drop || c.sub != c.gateSub
			}
			c.mu.Unlock()
			if drop {
				return 0, errDropped
			}
			select {
			case <-c.wake:
			case <-time.After(roomPoll):
			}
		}
	}
	return c.conn.Write(p)
}

func (c *connection) handle() {
	ctx, cancel := context.WithCancel(context.Background())
	c.ctx = ctx
	var requests sync.WaitGroup
	defer func() {
		cancel()
		c.closeSubscription()
		c.shutdown()
		requests.Wait()
		<-c.senderDone
		c.server.removeConnection(c)
	}()

	if !c.handshake() {
		<-c.senderDone
		return
	}

	for {
		frame, err := c.reader.Read()
		if err != nil {
			var syntaxErr *json.SyntaxError
			var typeErr *json.UnmarshalTypeError
			switch {
			case errors.Is(err, wire.ErrFrameTooLarge):
				c.rejectOversized()
				return
			case errors.As(err, &syntaxErr), errors.As(err, &typeErr):
				c.sendError("", &wire.Error{Code: wire.ErrorCodeBadRequest})
				continue
			}
			return
		}

		// subscribe and unsubscribe touch connection state, so they run in
		// read order; the event stream itself runs on its own goroutine.
		switch frame.Type {
		case wire.RequestSubscribe:
			c.handleSubscribe(ctx, &requests, frame)
		case wire.RequestUnsubscribe:
			c.handleUnsubscribe(frame)
		default:
			requests.Add(1)
			go func() {
				defer requests.Done()
				c.handleRequest(frame)
			}()
		}
	}
}

// handshakeGrace bounds the write of a handshake or frame error.
const handshakeGrace = 2 * time.Second

// handshake reads the first frame and answers it. It reports whether the
// connection may go on; when it may not, the answer is the final frame.
func (c *connection) handshake() bool {
	frame, err := c.reader.Read()
	if err != nil {
		if errors.Is(err, wire.ErrFrameTooLarge) {
			c.rejectOversized()
		} else if errors.Is(err, wire.ErrVersion) {
			c.finish(frame.ID, wire.Error{Code: wire.ErrorCodeProtocol}, 0, handshakeGrace)
		} else {
			c.shutdown()
		}
		return false
	}
	var req wire.HelloRequest
	if frame.Type != wire.RequestHello || json.Unmarshal(frame.Body, &req) != nil || req.Protocol != wire.ProtocolVersion || !slices.Contains(req.Features, wire.FeatureTurns) {
		c.finish(frame.ID, wire.Error{Code: wire.ErrorCodeProtocol}, 0, handshakeGrace)
		return false
	}
	hello := c.server.engine.Hello()
	hello.Features = c.server.offeredFeatures(hello.Features)
	c.sendReply(frame.ID, hello)
	return true
}

// rejectOversized answers a frame over the limit and ends the connection. The
// rest of the oversized line is read and discarded while the answer goes out,
// so the client's write of it is not cut short before it reads the answer.
func (c *connection) rejectOversized() {
	c.finish("", wire.Error{Code: wire.ErrorCodeFrame}, 0, handshakeGrace)
	_ = c.conn.SetReadDeadline(time.Now().Add(handshakeGrace))
	_, _ = io.Copy(io.Discard, io.LimitReader(c.conn, 16<<20))
	<-c.senderDone
}

func (c *connection) handleRequest(frame wire.Frame) {
	switch frame.Type {
	case wire.RequestStatus:
		if !c.decode(frame, &struct{}{}) {
			return
		}
		status, err := c.server.engine.Status()
		c.respond(frame.ID, "status", status, err)
	case wire.RequestSubmit:
		var req wire.SubmitRequest
		required := []string{"submission_id", "input"}
		if hasRetryOf(frame.Body) {
			required = []string{"submission_id"}
		}
		if !c.decode(frame, &req, required...) {
			return
		}
		readRequireTip(frame.Body, &req)
		reply, err := c.server.engine.Submit(req)
		c.respond(frame.ID, "submit", reply, err)
	case wire.RequestCancel:
		var req wire.CancelRequest
		if !c.decode(frame, &req, "turn_id") {
			return
		}
		c.respond(frame.ID, "cancel", wire.CancelReply{Accepted: true}, c.server.engine.Cancel(req.TurnID))
	case wire.RequestOverride:
		var req wire.OverrideRequest
		if !c.decode(frame, &req, "turn_id", "reason") {
			return
		}
		c.respond(frame.ID, "override", wire.OverrideReply{State: "overridden"}, c.server.engine.Override(req.TurnID, req.Reason))
	case wire.RequestApply:
		var req wire.ApplyRequest
		if !c.decode(frame, &req, "turn_id") {
			return
		}
		reply, err := c.server.engine.ApplyAfter(req.TurnID, req.ContinueAfter)
		c.respond(frame.ID, "apply", reply, err)
	case wire.RequestDiscard:
		var req wire.DiscardRequest
		if !c.decode(frame, &req, "turn_id") {
			return
		}
		reply, err := c.server.engine.Discard(req.TurnID)
		c.respond(frame.ID, "discard", reply, err)
	case wire.RequestRelease:
		var req wire.ReleaseRequest
		if !c.decode(frame, &req, "pool", "reason") {
			return
		}
		reply, err := c.server.engine.Release(req)
		c.respond(frame.ID, "release", reply, err)
	case wire.RequestResume:
		var req wire.ResumeRequest
		if !c.decode(frame, &req) {
			return
		}
		reply, err := c.server.engine.Resume(req)
		c.respond(frame.ID, "resume", reply, err)
	case wire.RequestSuspend:
		var req wire.SuspendRequest
		if !c.decode(frame, &req, "reason") {
			return
		}
		reply, err := c.server.engine.Suspend(req)
		c.respond(frame.ID, "suspend", reply, err)
	case wire.RequestTurn:
		var req wire.TurnRequest
		if !c.decode(frame, &req, "turn_id") {
			return
		}
		reply, err := buildTurnRecord(c.server.store, c.server.openTurnState, req.TurnID)
		if err == nil && reply != nil {
			c.server.engine.EffectCheckRules(req.TurnID, reply.Effects)
		}
		c.respond(frame.ID, "turn", reply, err)
	case wire.RequestTranscript:
		var req wire.TranscriptRequest
		if !c.decode(frame, &req, "turn_id") {
			return
		}
		limit := maxTranscriptLimit
		if req.Limit != nil && *req.Limit > 0 && *req.Limit < limit {
			limit = *req.Limit
		}
		reply, err := buildTranscript(c.server.store, req.TurnID, req.Cursor, limit)
		c.respond(frame.ID, "transcript", reply, err)
	case wire.RequestContent:
		var req wire.ContentRequest
		if !c.decode(frame, &req, "ref", "offset", "limit") {
			return
		}
		if req.Offset < 0 || req.Limit <= 0 {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		limit := min(req.Limit, wire.MaxContentPageBytes)
		reply, err := getContent(c.server.store, req.Ref, req.Offset, limit)
		c.respond(frame.ID, "content", reply, err)
	case wire.RequestConversations:
		// Reads go to the journal, not the engine, so they answer in every run state.
		// include_hidden is read from the body's own bytes (v22 section 2), so
		// the request is decoded without that member.
		var req struct {
			Workspace *string `json:"workspace"`
			Cursor    *string `json:"cursor"`
			Limit     *int    `json:"limit"`
		}
		if !c.decode(frame, &req) {
			return
		}
		includeHidden, ok := includeHiddenMember(frame.Body)
		if !ok {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		cursor := ""
		if req.Cursor != nil {
			cursor = *req.Cursor
		}
		reply, err := listConversations(c.server.store, frame.ID, req.Workspace, cursor, wire.ConversationListLimit(req.Limit), c.server.has(wire.FeatureConversationNames), includeHidden)
		c.respond(frame.ID, "conversations", reply, err)
	case wire.RequestWorkspaces:
		if !c.server.has(wire.FeatureWorkspaces) {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		// include_hidden is read from the body's own bytes (v22 section 2).
		var req struct {
			Cursor *string `json:"cursor"`
			Limit  *int    `json:"limit"`
		}
		if !c.decode(frame, &req) {
			return
		}
		includeHidden, ok := includeHiddenMember(frame.Body)
		if !ok {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		cursor := ""
		if req.Cursor != nil {
			cursor = *req.Cursor
		}
		reply, err := listWorkspaces(c.server.store, frame.ID, cursor, wire.ConversationListLimit(req.Limit), includeHidden)
		c.respond(frame.ID, "workspaces", reply, err)
	case wire.RequestConversation:
		var req wire.ConversationRequest
		if !c.decode(frame, &req, "id") {
			return
		}
		reply, err := getConversation(c.server.store, c.server.openTurnState, frame.ID, req.ID)
		c.respond(frame.ID, "conversation", reply, err)
	case wire.RequestSubmission:
		if !c.server.has(wire.FeatureSubmissions) {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		c.handleSubmission(frame)
	case wire.RequestConversationCreate:
		if !c.server.has(wire.FeatureForks) {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		c.handleConversationCreate(frame)
	case wire.RequestConversationSandbox:
		if !c.server.has(wire.FeatureConversationSandbox) {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		c.handleConversationSandbox(frame)
	case wire.RequestPreset:
		if !c.server.has(wire.FeaturePresets) {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		c.handlePreset(frame)
	case wire.RequestReload:
		var req wire.ReloadRequest
		if !c.decode(frame, &req) {
			return
		}
		// The context ends with the connection: a client that goes away
		// during the check ends the reload, and after admission the stop
		// and the start go on without it.
		c.mu.Lock()
		c.reloads++
		c.mu.Unlock()
		reply, err := c.server.engine.Reload(c.ctx, req.Force)
		if err == nil || c.ctx.Err() == nil || !errors.Is(err, context.Canceled) {
			// A client gone during the check has no one to answer.
			c.respond(frame.ID, "reload", reply, err)
		}
		c.mu.Lock()
		c.reloads--
		c.mu.Unlock()
	case wire.RequestConversationName:
		if !c.server.has(wire.FeatureConversationNames) {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		c.handleConversationName(frame)
	case wire.RequestConversationHidden:
		c.handleConversationHidden(frame)
	case wire.RequestWorkspaceHidden:
		c.handleWorkspaceHidden(frame)
	case wire.RequestConversationSelect:
		if !c.server.has(wire.FeatureConversationSelect) {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		var req wire.ConversationSelectRequest
		if !c.decode(frame, &req, "selector", "workspace") {
			return
		}
		if req.Selector == "" || req.Workspace == "" {
			c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
			return
		}
		reply, err := selectConversation(c.server.store, frame.ID, req.Selector, req.Workspace)
		c.respond(frame.ID, "conversation_select", reply, err)
	case wire.RequestReviews:
		var req wire.ReviewsRequest
		if !c.decode(frame, &req, "turn_id") {
			return
		}
		reply, err := buildReviews(c.server.store, frame.ID, req.TurnID, req.Cursor, req.Limit)
		c.respond(frame.ID, "reviews", reply, err)
	case wire.RequestFiles:
		var req wire.FilesRequest
		if !c.decode(frame, &req, "workspace") {
			return
		}
		reply, err := buildFiles(c.server.engine, frame.ID, req)
		c.respond(frame.ID, "files", reply, err)
	case wire.RequestDeliberation:
		var req wire.DeliberationRequest
		if !c.decode(frame, &req, "turn_id") {
			return
		}
		reply, err := buildDeliberation(c.server.store, frame.ID, req.TurnID, req.Cursor, req.Limit)
		c.respond(frame.ID, "deliberation", reply, err)
	case wire.RequestEvidence:
		var req wire.EvidenceRequest
		if !c.decode(frame, &req, "turn_id") {
			return
		}
		limit := maxTranscriptLimit
		if req.Limit != nil && *req.Limit > 0 && *req.Limit < limit {
			limit = *req.Limit
		}
		reply, err := buildEvidence(c.server.store, frame.ID, req.TurnID, req.Cursor, limit)
		c.respond(frame.ID, "evidence", reply, err)
	default:
		c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
	}
}

const maxTranscriptLimit = 200

// decode unmarshals the request body into req and checks that every named
// member is present. A missing member or a body that does not decode is
// answered with bad_request and reported as false.
func (c *connection) decode(frame wire.Frame, req any, required ...string) bool {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(frame.Body, &members); err != nil {
		c.badRequest(frame.ID, errors.New("body is not an object"))
		return false
	}
	for _, name := range required {
		if v, ok := members[name]; !ok || string(v) == "null" {
			c.badRequest(frame.ID, fmt.Errorf("missing %s", name))
			return false
		}
	}
	if err := json.Unmarshal(frame.Body, req); err != nil {
		c.badRequest(frame.ID, err)
		return false
	}
	return true
}

// readRequireTip reads require_tip from the body's own bytes (v28 delta,
// section 2): a form that is wrong (given twice, not a string, not well
// formed, over 256 bytes) sets RequireTipFault, which the engine answers; a
// right one sets RequireTip, the empty string included; an absent member
// leaves both. A body ReadMembers cannot read otherwise was accepted by the
// decode, and is left as that decode read it.
func readRequireTip(body []byte, req *wire.SubmitRequest) {
	members, err := wire.ReadMembers(body, false, "require_tip")
	if err != nil {
		req.RequireTipFault = errors.Is(err, wire.ErrMemberRepeated)
		return
	}
	m := members["require_tip"]
	if !m.Present {
		return
	}
	tip, err := wire.WellFormedString(m.Raw)
	if err != nil || len(tip) > wire.MaxRequireTipBytes {
		req.RequireTipFault = true
		return
	}
	req.RequireTip = &tip
}

// hasRetryOf reports whether a submit body carries a non-empty retry_of, which
// lets it omit input; the engine judges the rest. An empty retry_of does not,
// so it is refused as a submit without input, as the engine's guard agrees.
func hasRetryOf(body json.RawMessage) bool {
	var members map[string]json.RawMessage
	if json.Unmarshal(body, &members) != nil {
		return false
	}
	var id string
	if json.Unmarshal(members["retry_of"], &id) != nil {
		return false
	}
	return id != ""
}

func (c *connection) badRequest(id string, cause error) {
	detail := cause.Error()
	c.sendError(id, &wire.Error{Code: wire.ErrorCodeBadRequest, Detail: &detail})
}

// respond sends body as the reply to id, or the error err maps to.
func (c *connection) respond(id, op string, body any, err error) {
	if err != nil {
		var wireErr *wire.Error
		switch {
		case errors.As(err, &wireErr):
			c.sendError(id, wireErr)
		case errors.Is(err, journal.ErrTurnNotFound), errors.Is(err, journal.ErrNoSuchContent):
			c.sendError(id, &wire.Error{Code: "not_found"})
		case errors.Is(err, journal.ErrAmbiguousConversationID):
			c.sendError(id, &wire.Error{Code: wire.ErrorCodeAmbiguous})
		case errors.Is(err, errReplyTooLarge):
			c.sendError(id, &wire.Error{Code: wire.ErrorCodeFrame})
		case errors.Is(err, journal.ErrOutOfRange), errors.Is(err, journal.ErrMalformedCursor):
			c.sendError(id, &wire.Error{Code: wire.ErrorCodeBadRequest})
		default:
			fmt.Fprintf(os.Stderr, "%s: %v\n", op, err)
			c.sendError(id, &wire.Error{Code: wire.ErrorCodeInternal, Detail: ptrStr(err.Error())})
		}
		return
	}
	c.sendReply(id, body)
}

func (c *connection) handleSubscribe(ctx context.Context, requests *sync.WaitGroup, frame wire.Frame) {
	var req wire.SubscribeRequest
	if !c.decode(frame, &req, "since_seq") {
		return
	}

	// A second subscribe replaces the first.
	c.closeSubscription()

	sub, liveFromSeq, err := c.server.hub.Subscribe(req.SinceSeq)
	if err != nil {
		c.respond(frame.ID, "subscribe", nil, err)
		return
	}
	reply, err := wire.NewReply(frame.ID, wire.SubscribeReply{OK: true, LiveFromSeq: liveFromSeq})
	if err != nil {
		sub.Close()
		c.respond(frame.ID, "subscribe", nil, err)
		return
	}

	// The reply is queued as the subscription becomes current, so every
	// event of it follows the reply.
	c.mu.Lock()
	if c.final != nil || c.shut {
		c.mu.Unlock()
		sub.Close()
		return
	}
	c.sub = sub
	c.queuedSeq = req.SinceSeq
	c.writtenSeq = req.SinceSeq
	c.queue = append(c.queue, outFrame{frame: reply})
	c.signal()
	c.mu.Unlock()

	requests.Add(1)
	go func() {
		defer requests.Done()
		c.forward(ctx, sub)
	}()
}

// forward queues the events of sub until it is closed or replaced, the
// connection closes, or the subscriber lags.
func (c *connection) forward(ctx context.Context, sub *hub.Subscription) {
	defer sub.Close()
	for {
		event, err := sub.Next(ctx)
		if err != nil {
			if errors.Is(err, hub.ErrLagging) {
				c.lagging(sub)
			} else if !errors.Is(err, hub.ErrClosed) && ctx.Err() == nil {
				fmt.Fprintf(os.Stderr, "subscription: %v\n", err)
			}
			return
		}
		if !c.enqueueEvent(sub, event) {
			return
		}
	}
}

// closeSubscription ends the current subscription, if any, and drops its
// queued events, so none of them follows a reply queued after this.
func (c *connection) closeSubscription() {
	c.mu.Lock()
	sub := c.sub
	c.sub = nil
	if c.events > 0 {
		c.queue = repliesOnly(c.queue)
		c.events = 0
	}
	c.changed.Broadcast()
	c.mu.Unlock()
	if sub != nil {
		sub.Close()
	}
}

func (c *connection) handleUnsubscribe(frame wire.Frame) {
	if !c.decode(frame, &struct{}{}) {
		return
	}
	c.closeSubscription()
	c.sendReply(frame.ID, wire.UnsubscribeReply{OK: true})
}

// sendReply queues body as the reply to id. A reply over the frame limit is
// answered with error{code: "frame"} when it is written.
func (c *connection) sendReply(id string, body any) {
	frame, err := wire.NewReply(id, body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "server: reply %s: %v\n", id, err)
		c.sendError(id, &wire.Error{Code: wire.ErrorCodeInternal, Detail: ptrStr(err.Error())})
		return
	}
	c.enqueue(frame)
}

func (c *connection) sendError(id string, e *wire.Error) {
	frame, err := wire.NewError(id, e)
	if err != nil {
		fmt.Fprintf(os.Stderr, "server: error reply %s: %v\n", id, err)
		return
	}
	c.enqueue(frame)
}

// logSend reports a failed write. A closed connection is the client leaving
// and is not worth a line.
func (c *connection) logSend(err error) {
	if err == nil || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, os.ErrDeadlineExceeded) {
		return
	}
	fmt.Fprintf(os.Stderr, "server: send: %v\n", err)
}

func ptrStr(s string) *string {
	return &s
}
