package client

import (
	"context"
	"errors"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// signalConn reports the start of each write, so a test knows a write is
// under way without waiting for time to pass.
type signalConn struct {
	net.Conn
	writing chan struct{}
}

func (s *signalConn) Write(p []byte) (int, error) {
	select {
	case s.writing <- struct{}{}:
	default:
	}
	return s.Conn.Write(p)
}

// newPipeClient makes a client over a pipe nothing reads until the test reads
// srv, so a write blocks until then.
func newPipeClient(t *testing.T) (*Client, *wire.Reader, *wire.Writer, chan struct{}) {
	t.Helper()
	c, srvConn, writing := newPipeClientConn(t)
	return c, wire.NewReader(srvConn), wire.NewWriter(srvConn), writing
}

func newPipeClientConn(t *testing.T) (*Client, net.Conn, chan struct{}) {
	t.Helper()
	cliConn, srvConn := net.Pipe()
	sc := &signalConn{Conn: cliConn, writing: make(chan struct{}, 1)}
	c := &Client{
		conn:      sc,
		reader:    wire.NewReader(sc),
		writer:    wire.NewWriter(sc),
		writeSem:  make(chan struct{}, 1),
		pending:   make(map[string]chan result),
		eventWake: make(chan struct{}, 1),
		done:      make(chan struct{}),
	}
	go c.readLoop()
	t.Cleanup(func() {
		_ = c.Close()
		_ = srvConn.Close()
	})
	return c, srvConn, sc.writing
}

func readFrame(t *testing.T, r *wire.Reader) wire.Frame {
	t.Helper()
	f, err := r.Read()
	if err != nil {
		t.Fatalf("server read: %v", err)
	}
	return f
}

type callResult struct {
	body []byte
	err  error
}

func callAsync(c *Client, ctx context.Context, typ string) chan callResult {
	out := make(chan callResult, 1)
	go func() {
		body, err := c.doRequest(ctx, typ, nil)
		out <- callResult{body, err}
	}()
	return out
}

func TestConcurrentCallsOfDifferentKindsCarryDifferentIDs(t *testing.T) {
	c, srv, w, _ := newPipeClient(t)
	ctx := context.Background()
	a := callAsync(c, ctx, wire.RequestStatus)
	b := callAsync(c, ctx, wire.RequestTurn)
	f1, f2 := readFrame(t, srv), readFrame(t, srv)
	if f1.ID == "" || f2.ID == "" || f1.ID == f2.ID {
		t.Fatalf("ids %q and %q must be non-empty and differ", f1.ID, f2.ID)
	}
	for _, f := range []wire.Frame{f1, f2} {
		reply, _ := wire.NewReply(f.ID, map[string]string{"for": f.Type})
		if err := w.Write(reply); err != nil {
			t.Fatal(err)
		}
	}
	for _, ch := range []chan callResult{a, b} {
		if r := <-ch; r.err != nil {
			t.Fatalf("call: %v", r.err)
		}
	}
}

func TestIDNotReusedAfterGivingUpAndLateReplyNotHandedToNextCall(t *testing.T) {
	c, srv, w, _ := newPipeClient(t)
	ctx1, cancel1 := context.WithCancel(context.Background())
	first := callAsync(c, ctx1, wire.RequestStatus)
	f1 := readFrame(t, srv)
	cancel1()
	if r := <-first; OutcomeOf(r.err) != OutcomePossiblySent {
		t.Fatalf("first: want possibly sent, got %v", r.err)
	}

	second := callAsync(c, context.Background(), wire.RequestStatus)
	f2 := readFrame(t, srv)
	if f2.ID == f1.ID {
		t.Fatalf("id %q reused after the call was given up", f1.ID)
	}
	late, _ := wire.NewReply(f1.ID, map[string]string{"which": "late"})
	own, _ := wire.NewReply(f2.ID, map[string]string{"which": "own"})
	if err := w.Write(late); err != nil {
		t.Fatal(err)
	}
	if err := w.Write(own); err != nil {
		t.Fatal(err)
	}
	r := <-second
	if r.err != nil || !strings.Contains(string(r.body), "own") {
		t.Fatalf("second call got %s, %v; want its own reply", r.body, r.err)
	}
}

func TestGivenUpWhileWaitingForWriteSlotIsNeverSent(t *testing.T) {
	c, srv, _, writing := newPipeClient(t)
	first := callAsync(c, context.Background(), wire.RequestStatus)
	<-writing // the first write is under way and holds the slot

	ctx2, cancel2 := context.WithCancel(context.Background())
	second := callAsync(c, ctx2, wire.RequestTurn)
	// Wait until the second call is registered, so it is waiting for the slot
	// the first write holds, not turned away at the door.
	for {
		c.mu.Lock()
		n := len(c.pending)
		c.mu.Unlock()
		if n == 2 {
			break
		}
		runtime.Gosched()
	}
	cancel2()
	r := <-second
	if !errors.Is(r.err, ErrNeverSent) || OutcomeOf(r.err) != OutcomeNeverSent || !errors.Is(r.err, context.Canceled) {
		t.Fatalf("want never sent wrapping context.Canceled, got %v", r.err)
	}

	f1 := readFrame(t, srv)
	if f1.Type != wire.RequestStatus {
		t.Fatalf("first frame: %s", f1.Type)
	}
	_ = first
	// Nothing of the given-up request follows: the next frame is a new call's.
	third := callAsync(c, context.Background(), wire.RequestOverride)
	f3 := readFrame(t, srv)
	if f3.Type != wire.RequestOverride {
		t.Fatalf("after the first frame came %s, want the third call's", f3.Type)
	}
	_ = third
}

func TestGivenUpWhileWriteUnderWayIsPossiblySentAndNotSentAgain(t *testing.T) {
	c, srv, _, writing := newPipeClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	first := callAsync(c, ctx, wire.RequestStatus)
	<-writing
	cancel()
	r := <-first
	if !errors.Is(r.err, ErrPossiblySent) || !errors.Is(r.err, context.Canceled) {
		t.Fatalf("want possibly sent wrapping context.Canceled, got %v", r.err)
	}
	f1 := readFrame(t, srv) // the write completes
	callAsync(c, context.Background(), wire.RequestTurn)
	f2 := readFrame(t, srv)
	if f2.ID == f1.ID || f2.Type != wire.RequestTurn {
		t.Fatalf("frame after the given-up one: %+v; want the next call's, not a repeat", f2)
	}
}

func TestGivenUpAfterWriteCompletedIsPossiblySentAndNotSentAgain(t *testing.T) {
	c, srv, _, _ := newPipeClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	// The caller gives up at the moment its write has completed.
	c.afterWrite = cancel
	first := callAsync(c, ctx, wire.RequestStatus)
	f1 := readFrame(t, srv)
	r := <-first
	if OutcomeOf(r.err) != OutcomePossiblySent {
		t.Fatalf("want possibly sent, got %v", r.err)
	}
	c.afterWrite = nil
	callAsync(c, context.Background(), wire.RequestTurn)
	f2 := readFrame(t, srv)
	if f2.ID == f1.ID || f2.Type != wire.RequestTurn {
		t.Fatalf("frame after the given-up one: %+v", f2)
	}
}

func TestReplyAlreadyMatchedIsHandedOverWhenCallerGivesUp(t *testing.T) {
	c, _, _, _ := newPipeClient(t)
	ch := make(chan result, 1)
	c.mu.Lock()
	c.pending["7"] = ch
	c.mu.Unlock()
	c.complete("7", result{body: []byte(`{"ok":true}`)})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	body, err := c.giveUp(ctx, "7", ch, true)
	if err != nil || string(body) != `{"ok":true}` {
		t.Fatalf("got %s, %v; want the matched reply", body, err)
	}
}

func TestNoticeToWholeConnectionIsNotAReply(t *testing.T) {
	c, srv, w, _ := newPipeClient(t)
	call := callAsync(c, context.Background(), wire.RequestStatus)
	readFrame(t, srv)
	notice, _ := wire.NewError("", &wire.Error{Code: "stopping"})
	if err := w.Write(notice); err != nil {
		t.Fatal(err)
	}
	r := <-call
	if OutcomeOf(r.err) != OutcomeNoReply || !errors.Is(r.err, ErrNoReply) {
		t.Fatalf("want no reply, got %v", r.err)
	}
	var we *wire.Error
	if !errors.As(r.err, &we) || we.Code != "stopping" {
		t.Fatalf("want the notice wrapped, got %v", r.err)
	}
	if _, direct := r.err.(*wire.Error); direct {
		t.Fatal("a notice must not be handed over as the request's own error")
	}
}

func TestConnectionEndWithNoReplyKeepsErrClosed(t *testing.T) {
	c, srv, _, _ := newPipeClient(t)
	call := callAsync(c, context.Background(), wire.RequestStatus)
	readFrame(t, srv)
	_ = c.Close()
	r := <-call
	if OutcomeOf(r.err) != OutcomeNoReply || !errors.Is(r.err, ErrClosed) {
		t.Fatalf("want no reply wrapping ErrClosed, got %v", r.err)
	}
}

func TestReplyErrorWithIDIsAReply(t *testing.T) {
	c, srv, w, _ := newPipeClient(t)
	call := callAsync(c, context.Background(), wire.RequestStatus)
	f := readFrame(t, srv)
	e, _ := wire.NewError(f.ID, &wire.Error{Code: "invalid_name"})
	if err := w.Write(e); err != nil {
		t.Fatal(err)
	}
	r := <-call
	var we *wire.Error
	if !errors.As(r.err, &we) || OutcomeOf(r.err) != OutcomeReply {
		t.Fatalf("want a reply error, got %v", r.err)
	}
}

// prepareOfSize prepares a request whose size is exactly size, by padding the
// body; each padding byte adds one byte to the frame.
func prepareOfSize(t *testing.T, c *Client, size int) *PreparedRequest {
	t.Helper()
	probe, err := c.Prepare(wire.RequestConversation, wire.ConversationRequest{ID: ""})
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Prepare(wire.RequestConversation, wire.ConversationRequest{ID: strings.Repeat("a", size-probe.Size())})
	if err != nil {
		t.Fatal(err)
	}
	if p.Size() != size {
		t.Fatalf("prepared size %d, want %d", p.Size(), size)
	}
	return p
}

func TestPreparedRequestSizeIsTheBytesWritten(t *testing.T) {
	c, conn, _ := newPipeClientConn(t)
	p, err := c.Prepare(wire.RequestConversation, wire.ConversationRequest{ID: "a\"\\\n<é " + strings.Repeat("\"", 10)})
	if err != nil {
		t.Fatal(err)
	}
	call := make(chan callResult, 1)
	go func() {
		b, err := p.Send(context.Background())
		call <- callResult{b, err}
	}()
	// Count the bytes the pipe carries, line end included.
	n := 0
	buf := make([]byte, 4096)
	for {
		m, err := conn.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		n += m
		if buf[m-1] == '\n' {
			break
		}
	}
	if n != p.Size() {
		t.Fatalf("wrote %d bytes, Size() said %d", n, p.Size())
	}
}

func TestPreparedRequestSizeCountsTheIDItCarries(t *testing.T) {
	c, _, _, _ := newPipeClient(t)
	c.idCounter = 98
	a, _ := c.Prepare(wire.RequestStatus, nil) // id 99
	b, _ := c.Prepare(wire.RequestStatus, nil) // id 100
	if a.ID() != "99" || b.ID() != "100" || b.Size() != a.Size()+1 {
		t.Fatalf("ids %s %s sizes %d %d", a.ID(), b.ID(), a.Size(), b.Size())
	}
}

func TestPreparedRequestOneByteOverIsNotSentAndConnectionStaysUsable(t *testing.T) {
	c, srv, w, _ := newPipeClient(t)
	over := prepareOfSize(t, c, wire.MaxFrameBytes+1)
	if over.Fits() {
		t.Fatal("one byte over must not fit")
	}
	if _, err := over.Send(context.Background()); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("want ErrRequestTooLarge, got %v", err)
	}

	next := callAsync(c, context.Background(), wire.RequestStatus)
	f := readFrame(t, srv) // the first frame the engine sees is the next request
	if f.Type != wire.RequestStatus {
		t.Fatalf("engine saw %s, want the later status request", f.Type)
	}
	reply, _ := wire.NewReply(f.ID, map[string]bool{"ok": true})
	_ = w.Write(reply)
	if r := <-next; r.err != nil {
		t.Fatalf("request after refusal: %v", r.err)
	}

	exact := prepareOfSize(t, c, wire.MaxFrameBytes)
	if !exact.Fits() {
		t.Fatal("exactly at the bound must fit")
	}
	sent := make(chan callResult, 1)
	go func() {
		b, err := exact.Send(context.Background())
		sent <- callResult{b, err}
	}()
	f = readFrame(t, srv)
	if f.ID != exact.ID() {
		t.Fatalf("engine saw id %q, want %q", f.ID, exact.ID())
	}
	reply, _ = wire.NewReply(f.ID, map[string]bool{"ok": true})
	_ = w.Write(reply)
	if r := <-sent; r.err != nil {
		t.Fatalf("exact-fit request: %v", r.err)
	}
}

func TestDroppedPreparedRequestLeavesConnectionUsable(t *testing.T) {
	c, srv, w, _ := newPipeClient(t)
	p, _ := c.Prepare(wire.RequestStatus, nil)
	p.Drop()
	if _, err := p.Send(context.Background()); err == nil {
		t.Fatal("a dropped request must not be sent")
	}
	next := callAsync(c, context.Background(), wire.RequestStatus)
	f := readFrame(t, srv)
	if f.ID == p.ID() {
		t.Fatalf("dropped request's id %q reused", f.ID)
	}
	reply, _ := wire.NewReply(f.ID, map[string]bool{"ok": true})
	_ = w.Write(reply)
	if r := <-next; r.err != nil {
		t.Fatal(r.err)
	}
}

func TestOldWayRequestOverTheBoundClosesConnection(t *testing.T) {
	c, _, _, _ := newPipeClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := c.doRequest(ctx, wire.RequestConversation, wire.ConversationRequest{ID: strings.Repeat("a", wire.MaxFrameBytes)})
	if !errors.Is(err, ErrClosed) || !errors.Is(err, wire.ErrFrameTooLarge) && !strings.Contains(err.Error(), "frame exceeds") {
		t.Fatalf("want the write refused and ErrClosed, got %v", err)
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if !closed {
		t.Fatal("connection must be closed")
	}
}

func TestNoticeEndsWaitsOfBlockedWriteAndWriteSlot(t *testing.T) {
	c, _, w, writing := newPipeClient(t)
	// Nothing reads the pipe, so the first write blocks and holds the slot.
	first := callAsync(c, context.Background(), wire.RequestStatus)
	<-writing
	second := callAsync(c, context.Background(), wire.RequestTurn)
	for {
		c.mu.Lock()
		n := len(c.pending)
		c.mu.Unlock()
		if n == 2 {
			break
		}
		runtime.Gosched()
	}
	notice, _ := wire.NewError("", &wire.Error{Code: "stopping"})
	if err := w.Write(notice); err != nil {
		t.Fatal(err)
	}
	for name, ch := range map[string]chan callResult{"blocked write": first, "slot wait": second} {
		r := <-ch
		var we *wire.Error
		if !errors.Is(r.err, ErrNoReply) || !errors.As(r.err, &we) || we.Code != "stopping" {
			t.Fatalf("%s: want no reply wrapping the notice, got %v", name, r.err)
		}
	}
}
