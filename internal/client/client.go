package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/wire"
)

var ErrClosed = errors.New("client: connection closed")

type Client struct {
	conn   net.Conn
	reader *wire.Reader
	hello  wire.HelloReply

	// writeSem serialises frame writes. It is never held while waiting for
	// anything but the write itself, so Close can always unblock it.
	// It is a one-slot semaphore so waiting for it can honour a context.
	writeSem chan struct{}

	// afterWrite, when set by a test, runs once a request's write has completed.
	afterWrite func()
	writer     *wire.Writer

	// mu guards closed, closeErr and pending. A pending request is completed
	// by whoever removes it from the map, so each is completed exactly once.
	mu       sync.Mutex
	closed   bool
	closeErr error
	pending  map[string]chan result

	// eventMu guards the event stream state. readLoop is the only producer of
	// events; it appends in arrival order, so NextEvent order is wire order.
	eventMu    sync.Mutex
	accepting  bool
	events     []wire.Frame
	lastSeq    int64
	eventWake  chan struct{}
	eventsDone error
	// done is closed by shutdown so every blocked NextEvent wakes.
	done chan struct{}

	idCounter uint64
}

type result struct {
	body []byte
	err  error
}

func Dial(ctx context.Context, socketPath, clientName, clientVersion string) (*Client, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}

	c := &Client{
		conn:      conn,
		reader:    wire.NewReader(conn),
		writer:    wire.NewWriter(conn),
		writeSem:  make(chan struct{}, 1),
		pending:   make(map[string]chan result),
		eventWake: make(chan struct{}, 1),
		done:      make(chan struct{}),
	}

	req, err := wire.NewRequest("", wire.RequestHello, wire.HelloRequest{
		Client:        clientName,
		ClientVersion: clientVersion,
		Protocol:      wire.ProtocolVersion,
		Features:      []string{wire.FeatureTurns},
	})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("hello request: %w", err)
	}

	// Cancelling ctx (or hitting its deadline) interrupts the handshake I/O.
	// The watcher is stopped, and waited for, before Dial returns so it can
	// never touch the live connection afterwards.
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = conn.SetDeadline(time.Now())
	})
	fail := func(what string, err error) (*Client, error) {
		if !stop() {
			<-interrupted
		}
		_ = conn.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("%s: %w", what, ctxErr)
		}
		return nil, fmt.Errorf("%s: %w", what, err)
	}

	if err := c.writer.Write(req); err != nil {
		return fail("write hello", err)
	}
	frame, err := c.reader.Read()
	if err != nil {
		return fail("read hello reply", err)
	}
	if !stop() {
		<-interrupted
		_ = conn.Close()
		return nil, fmt.Errorf("hello: %w", ctx.Err())
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("clear deadline: %w", err)
	}

	switch frame.Type {
	case "error":
		_ = conn.Close()
		var errBody wire.Error
		if err := json.Unmarshal(frame.Body, &errBody); err != nil {
			return nil, fmt.Errorf("unmarshal error: %w", err)
		}
		return nil, &errBody
	case "reply":
	default:
		_ = conn.Close()
		return nil, fmt.Errorf("expected reply, got %s", frame.Type)
	}

	if err := json.Unmarshal(frame.Body, &c.hello); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("unmarshal hello reply: %w", err)
	}
	if c.hello.Protocol != wire.ProtocolVersion {
		_ = conn.Close()
		return nil, fmt.Errorf("hello: unexpected reply (protocol %d, want %d)", c.hello.Protocol, wire.ProtocolVersion)
	}

	if !slices.Contains(c.hello.Features, wire.FeatureTurns) {
		_ = conn.Close()
		return nil, &engineOlderError{feature: wire.FeatureTurns}
	}

	go c.readLoop()

	return c, nil
}

// HelloHasFeature reports whether this connection's hello carried the feature.
func (c *Client) HelloHasFeature(name string) bool {
	return slices.Contains(c.hello.Features, name)
}

func (c *Client) Hello() wire.HelloReply {
	return c.hello
}

func (c *Client) Close() error {
	c.shutdown(ErrClosed)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeErr
}

// shutdown marks the client closed (once), closes the connection, fails every
// pending request with err and wakes event readers.
func (c *Client) shutdown(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = c.conn.Close()
	pending := c.pending
	c.pending = make(map[string]chan result)
	c.mu.Unlock()

	for _, ch := range pending {
		ch <- result{err: &noReplyError{cause: err}}
	}

	c.eventMu.Lock()
	c.eventsDone = err
	c.eventMu.Unlock()
	close(c.done)
	c.wakeEvents()
}

func (c *Client) wakeEvents() {
	select {
	case c.eventWake <- struct{}{}:
	default:
	}
}

func (c *Client) Status(ctx context.Context) (wire.StatusReply, error) {
	var reply wire.StatusReply
	body, err := c.doRequest(ctx, wire.RequestStatus, wire.StatusRequest{})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal status reply: %w", err)
	}
	return reply, nil
}

// Submit submits req. A req that carries RequireManifestHash is refused
// before anything is sent when the engine's hello lacks presets.
func (c *Client) Submit(ctx context.Context, req wire.SubmitRequest) (wire.SubmitReply, error) {
	var reply wire.SubmitReply
	body, err := c.doRequest(ctx, wire.RequestSubmit, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal submit reply: %w", err)
	}
	return reply, nil
}

func (c *Client) Cancel(ctx context.Context, turnID string) error {
	_, err := c.doRequest(ctx, wire.RequestCancel, wire.CancelRequest{TurnID: turnID})
	return err
}

func (c *Client) Override(ctx context.Context, turnID, reason string) error {
	_, err := c.doRequest(ctx, wire.RequestOverride, wire.OverrideRequest{TurnID: turnID, Reason: reason})
	return err
}

func (c *Client) Release(ctx context.Context, req wire.ReleaseRequest) (wire.ReleaseReply, error) {
	var reply wire.ReleaseReply
	body, err := c.doRequest(ctx, wire.RequestRelease, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal release reply: %w", err)
	}
	return reply, nil
}

// Resume asks the engine to resume suspended rows, and to clear cooldowns when
// req says so.
func (c *Client) Resume(ctx context.Context, req wire.ResumeRequest) (wire.ResumeReply, error) {
	var reply wire.ResumeReply
	body, err := c.doRequest(ctx, wire.RequestResume, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal resume reply: %w", err)
	}
	return reply, nil
}

// Suspend asks the engine to suspend a participant's, a member's or an
// endpoint's rows.
func (c *Client) Suspend(ctx context.Context, req wire.SuspendRequest) (wire.SuspendReply, error) {
	var reply wire.SuspendReply
	body, err := c.doRequest(ctx, wire.RequestSuspend, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal suspend reply: %w", err)
	}
	return reply, nil
}

func (c *Client) Turn(ctx context.Context, turnID string) (wire.TurnReply, error) {
	var reply wire.TurnReply
	body, err := c.doRequest(ctx, wire.RequestTurn, wire.TurnRequest{TurnID: turnID})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal turn reply: %w", err)
	}
	return reply, nil
}

func (c *Client) Transcript(ctx context.Context, turnID, cursor string, limit int) (wire.TranscriptReply, error) {
	var reply wire.TranscriptReply
	req := wire.TranscriptRequest{TurnID: turnID}
	if cursor != "" {
		req.Cursor = &cursor
	}
	if limit > 0 {
		req.Limit = &limit
	}
	body, err := c.doRequest(ctx, wire.RequestTranscript, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal transcript reply: %w", err)
	}
	return reply, nil
}

// Apply applies the turn's change set. It is idempotent: when the reply is
// lost, asking again returns the journaled state (an applied set writes
// nothing) or the same refusal.
func (c *Client) Apply(ctx context.Context, turnID string) (wire.ApplyReply, error) {
	return c.ApplyAfter(ctx, turnID, "")
}

// ApplyAfter applies the turn's change set and effect set. continueAfter
// names the stopping effect of a stopped effect set that the human
// acknowledges before the apply goes on; empty for a plain apply.
func (c *Client) ApplyAfter(ctx context.Context, turnID, continueAfter string) (wire.ApplyReply, error) {
	var reply wire.ApplyReply
	body, err := c.doRequest(ctx, wire.RequestApply, wire.ApplyRequest{TurnID: turnID, ContinueAfter: continueAfter})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal apply reply: %w", err)
	}
	return reply, nil
}

// Discard discards the turn's change set and effect set; it changes no path
// or effect outcome.
func (c *Client) Discard(ctx context.Context, turnID string) (wire.DiscardReply, error) {
	var reply wire.DiscardReply
	body, err := c.doRequest(ctx, wire.RequestDiscard, wire.DiscardRequest{TurnID: turnID})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal discard reply: %w", err)
	}
	return reply, nil
}

// Evidence returns one page of the turn's tool, referee, evidence and
// change-set events in journal order. cursor is the previous page's
// NextCursor, or empty for the first page.
func (c *Client) Evidence(ctx context.Context, turnID, cursor string, limit int) (wire.EvidenceReply, error) {
	var reply wire.EvidenceReply
	req := wire.EvidenceRequest{TurnID: turnID}
	if cursor != "" {
		req.Cursor = &cursor
	}
	if limit > 0 {
		req.Limit = &limit
	}
	body, err := c.doRequest(ctx, wire.RequestEvidence, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal evidence reply: %w", err)
	}
	return reply, nil
}

func (c *Client) Content(ctx context.Context, ref string) ([]byte, error) {
	var result []byte
	var totalSize int64
	var expectedSHA256 string
	offset := int64(0)

	for {
		var reply wire.ContentReply
		body, err := c.doRequest(ctx, wire.RequestContent, wire.ContentRequest{
			Ref:    ref,
			Offset: offset,
			Limit:  wire.MaxContentPageBytes,
		})
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &reply); err != nil {
			return nil, fmt.Errorf("unmarshal content reply: %w", err)
		}

		if totalSize == 0 {
			totalSize = reply.Total
			expectedSHA256 = reply.SHA256
		} else {
			if reply.Total != totalSize || reply.SHA256 != expectedSHA256 {
				return nil, fmt.Errorf("content: total or sha256 changed between pages")
			}
		}

		if reply.Total == 0 {
			break
		}

		decoded, err := wire.DecodePage(reply.Data)
		if err != nil {
			return nil, fmt.Errorf("decode content page: %w", err)
		}

		if len(decoded) == 0 && offset < totalSize {
			return nil, fmt.Errorf("content: received zero-length page before reaching total")
		}

		result = append(result, decoded...)
		offset += int64(len(decoded))

		if offset >= totalSize {
			break
		}
	}

	if len(result) != int(totalSize) {
		return nil, fmt.Errorf("content: expected %d bytes, got %d", totalSize, len(result))
	}

	hash := sha256.Sum256(result)
	if hex.EncodeToString(hash[:]) != expectedSHA256 {
		return nil, fmt.Errorf("content: sha256 mismatch")
	}

	return result, nil
}

// Conversations asks for a page of conversations. includeHidden is the kind of
// listing, and a walk sends the same kind on every page: a cursor belongs to
// the kind it was given in.
func (c *Client) Conversations(ctx context.Context, workspace *string, cursor string, limit int, includeHidden bool) (wire.ConversationsReply, error) {
	var reply wire.ConversationsReply
	var cursorPtr *string
	if cursor != "" {
		cursorPtr = &cursor
	}
	body, err := c.doRequest(ctx, wire.RequestConversations, wire.ConversationsRequest{
		Workspace: workspace,
		Cursor:    cursorPtr,
		Limit:     &limit,

		IncludeHidden: includeHidden,
	})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal conversations reply: %w", err)
	}
	return reply, nil
}

// Workspaces asks for a page of the workspaces that have a conversation;
// includeHidden asks for the inclusive listing, whose cursors are its own.
func (c *Client) Workspaces(ctx context.Context, cursor string, limit int, includeHidden bool) (wire.WorkspacesReply, error) {
	var reply wire.WorkspacesReply
	var cursorPtr *string
	if cursor != "" {
		cursorPtr = &cursor
	}
	body, err := c.doRequest(ctx, wire.RequestWorkspaces, wire.WorkspacesRequest{Cursor: cursorPtr, Limit: &limit, IncludeHidden: includeHidden})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal workspaces reply: %w", err)
	}
	return reply, nil
}

func (c *Client) Conversation(ctx context.Context, idPrefix string) (wire.ConversationReply, error) {
	var reply wire.ConversationReply
	body, err := c.doRequest(ctx, wire.RequestConversation, wire.ConversationRequest{
		ID: idPrefix,
	})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal conversation reply: %w", err)
	}
	return reply, nil
}

// ConversationName reads the name of the conversation whose whole id is id.
func (c *Client) ConversationName(ctx context.Context, id string) (wire.ConversationNameReply, error) {
	return c.conversationName(ctx, wire.ConversationNameRequest{ID: id})
}

// SetConversationName sets the name of the conversation whose whole id is id
// to name exactly as given, or removes it when name is empty after the
// engine's rules; the engine judges the text.
func (c *Client) SetConversationName(ctx context.Context, id, name string) (wire.ConversationNameReply, error) {
	return c.conversationName(ctx, wire.ConversationNameRequest{ID: id, Name: &name})
}

func (c *Client) conversationName(ctx context.Context, req wire.ConversationNameRequest) (wire.ConversationNameReply, error) {
	var reply wire.ConversationNameReply
	body, err := c.doRequest(ctx, wire.RequestConversationName, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal conversation_name reply: %w", err)
	}
	return reply, nil
}

// ConversationHidden reads whether the conversation whose whole id is id is
// hidden.
func (c *Client) ConversationHidden(ctx context.Context, id string) (wire.ConversationHiddenReply, error) {
	return c.conversationHidden(ctx, wire.ConversationHiddenRequest{ID: id})
}

// SetConversationHidden hides or shows the conversation whose whole id is id.
// A set that gets no reply of its own has an unknown outcome and is never
// sent again by the client; the caller reads the state to learn it.
func (c *Client) SetConversationHidden(ctx context.Context, id string, hidden bool) (wire.ConversationHiddenReply, error) {
	return c.conversationHidden(ctx, wire.ConversationHiddenRequest{ID: id, Hidden: &hidden})
}

func (c *Client) conversationHidden(ctx context.Context, req wire.ConversationHiddenRequest) (wire.ConversationHiddenReply, error) {
	var reply wire.ConversationHiddenReply
	body, err := c.doRequest(ctx, wire.RequestConversationHidden, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal conversation_hidden reply: %w", err)
	}
	return reply, nil
}

// SetWorkspaceHidden hides or shows every conversation whose recorded workspace
// is now workspace, or that has none when workspace is nil. The text is sent
// unchanged: one that is not valid UTF-8 is refused before anything is sent. A
// set that gets no reply of its own has an unknown outcome and is never sent
// again by the client.
func (c *Client) SetWorkspaceHidden(ctx context.Context, workspace *string, hidden bool) (wire.WorkspaceHiddenReply, error) {
	var reply wire.WorkspaceHiddenReply
	if workspace != nil && !utf8.ValidString(*workspace) {
		return reply, &givenUpError{cause: errors.New("workspace is not valid UTF-8")}
	}
	body, err := c.doRequest(ctx, wire.RequestWorkspaceHidden, wire.WorkspaceHiddenRequest{Workspace: workspace, Hidden: hidden})
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal workspace_hidden reply: %w", err)
	}
	return reply, nil
}

// PrepareConversationSelect makes the conversation_select request for selector,
// looked up from workspace, ready to send, so that a caller can size it first
// with Fits. Send returns the body of the reply; DecodeConversationSelect reads
// the id from it.
func (c *Client) PrepareConversationSelect(selector, workspace string) (*PreparedRequest, error) {
	return c.Prepare(wire.RequestConversationSelect, wire.ConversationSelectRequest{Selector: selector, Workspace: workspace})
}

// DecodeConversationSelect reads the reply body of a conversation_select request.
func DecodeConversationSelect(body []byte) (wire.ConversationSelectReply, error) {
	var reply wire.ConversationSelectReply
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal conversation_select reply: %w", err)
	}
	return reply, nil
}

func (c *Client) Reviews(ctx context.Context, turnID string, cursor *string, limit *int) (*wire.ReviewsReply, error) {
	var reply wire.ReviewsReply
	req := wire.ReviewsRequest{TurnID: turnID}
	if cursor != nil {
		req.Cursor = cursor
	}
	if limit != nil {
		req.Limit = limit
	}
	body, err := c.doRequest(ctx, wire.RequestReviews, req)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("unmarshal reviews reply: %w", err)
	}
	return &reply, nil
}

// Deliberation returns one page of a deliberate turn's proposals, critiques
// and dispositions.
func (c *Client) Deliberation(ctx context.Context, turnID string, cursor *string, limit *int) (*wire.DeliberationReply, error) {
	var reply wire.DeliberationReply
	body, err := c.doRequest(ctx, wire.RequestDeliberation, wire.DeliberationRequest{TurnID: turnID, Cursor: cursor, Limit: limit})
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("unmarshal deliberation reply: %w", err)
	}
	return &reply, nil
}

// SubmitToConversation resolves prefix, any unique prefix of a conversation
// id, and submits req to the conversation it names. An unknown or ambiguous
// prefix is returned before anything is sent: no submit frame is written. A
// workspace that differs from the conversation's is refused by the engine as
// workspace_mismatch, which journals nothing.
func (c *Client) SubmitToConversation(ctx context.Context, prefix string, req wire.SubmitRequest) (wire.SubmitReply, error) {
	// The engine's features are checked before the lookup, so a submit the
	// engine cannot honour sends nothing, not even the lookup.
	encoded, err := json.Marshal(req)
	if err != nil {
		return wire.SubmitReply{}, fmt.Errorf("create request: %w", err)
	}
	if err := c.requireFeatures(wire.RequestSubmit, encoded); err != nil {
		return wire.SubmitReply{}, err
	}
	conv, err := c.Conversation(ctx, prefix)
	if err != nil {
		return wire.SubmitReply{}, err
	}
	req.ConversationID = &conv.ID
	return c.Submit(ctx, req)
}

func (c *Client) Subscribe(ctx context.Context, sinceSeq int64) (int64, error) {
	c.eventMu.Lock()
	if c.accepting {
		c.eventMu.Unlock()
		return 0, errors.New("already subscribed")
	}
	// Events may follow the reply immediately; start collecting before the
	// request goes out so none are dropped.
	c.accepting = true
	c.events = nil
	c.lastSeq = sinceSeq
	c.eventMu.Unlock()

	var reply wire.SubscribeReply
	body, err := c.doRequest(ctx, wire.RequestSubscribe, wire.SubscribeRequest{SinceSeq: sinceSeq})
	if err == nil {
		if err = json.Unmarshal(body, &reply); err != nil {
			err = fmt.Errorf("unmarshal subscribe reply: %w", err)
		}
	}
	if err != nil {
		c.stopEvents()
		return 0, err
	}
	return reply.LiveFromSeq, nil
}

func (c *Client) stopEvents() {
	c.eventMu.Lock()
	c.accepting = false
	c.events = nil
	c.eventMu.Unlock()
	c.wakeEvents()
}

func (c *Client) Unsubscribe(ctx context.Context) error {
	c.eventMu.Lock()
	subscribed := c.accepting
	c.eventMu.Unlock()
	if !subscribed {
		return errors.New("not subscribed")
	}

	if _, err := c.doRequest(ctx, wire.RequestUnsubscribe, wire.UnsubscribeRequest{}); err != nil {
		return err
	}
	c.stopEvents()
	return nil
}

func (c *Client) NextEvent(ctx context.Context) (wire.Frame, error) {
	for {
		c.eventMu.Lock()
		if len(c.events) > 0 {
			frame := c.events[0]
			c.events[0] = wire.Frame{}
			c.events = c.events[1:]
			more := len(c.events) > 0
			if frame.Type != "error" {
				c.lastSeq = frame.Seq
			}
			c.eventMu.Unlock()
			if more {
				c.wakeEvents()
			}
			if frame.Type == "error" {
				var errBody wire.Error
				if err := json.Unmarshal(frame.Body, &errBody); err != nil {
					return wire.Frame{}, fmt.Errorf("unmarshal error frame: %w", err)
				}
				return wire.Frame{}, &errBody
			}
			return frame, nil
		}
		done := c.eventsDone
		accepting := c.accepting
		c.eventMu.Unlock()

		if done != nil {
			return wire.Frame{}, done
		}
		if !accepting {
			// Pass the wake on so other waiters also see the stopped stream.
			c.wakeEvents()
			return wire.Frame{}, errors.New("not subscribed")
		}

		select {
		case <-c.done:
		case <-c.eventWake:
		case <-ctx.Done():
			return wire.Frame{}, ctx.Err()
		}
	}
}

func (c *Client) LastSeq() int64 {
	c.eventMu.Lock()
	defer c.eventMu.Unlock()
	return c.lastSeq
}

func (c *Client) nextID() string {
	return fmt.Sprintf("%d", atomic.AddUint64(&c.idCounter, 1))
}

func (c *Client) doRequest(ctx context.Context, typ string, body any) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, &givenUpError{cause: err}
	}

	id := c.nextID()
	req, err := c.newRequest(id, typ, body)
	if err != nil {
		return nil, err
	}
	return c.send(ctx, id, req)
}

// send registers the request, takes the write slot, writes the frame and
// waits for its outcome; the error says which of the outcomes in outcome.go's
// sense it was. A request the caller gives up while it waits for the slot is
// never written afterwards.
func (c *Client) send(ctx context.Context, id string, req wire.Frame) ([]byte, error) {
	ch := make(chan result, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, &noReplyError{cause: ErrClosed}
	}
	c.pending[id] = ch
	c.mu.Unlock()

	// Take the write slot, honouring ctx.
	select {
	case c.writeSem <- struct{}{}:
	case <-ctx.Done():
		return c.giveUp(ctx, id, ch, false)
	case res := <-ch:
		// A notice to the whole connection ended the wait; nothing is sent.
		return res.body, res.err
	case <-c.done:
		// shutdown has completed, or is completing, our entry.
		res := <-ch
		return res.body, res.err
	}
	if ctx.Err() != nil {
		<-c.writeSem
		return c.giveUp(ctx, id, ch, false)
	}
	// A notice to the whole connection may have ended this request's wait
	// while it waited for the slot; its outcome is decided and nothing is sent.
	c.mu.Lock()
	_, still := c.pending[id]
	c.mu.Unlock()
	if !still {
		<-c.writeSem
		res := <-ch
		return res.body, res.err
	}
	// The write runs in its own goroutine, which keeps the slot until it ends,
	// so frames stay serialised even when this call gives up on a blocked write.
	// From here the frame may reach the engine.
	werr := make(chan error, 1)
	go func() {
		err := c.writer.Write(req)
		<-c.writeSem
		werr <- err
	}()
	select {
	case err := <-werr:
		if err != nil {
			wrapped := fmt.Errorf("%w: write request: %v", ErrClosed, err)
			c.shutdown(wrapped)
			// shutdown completed our entry (or readLoop did); take its result.
			return nil, (<-ch).err
		}
		if c.afterWrite != nil {
			c.afterWrite()
		}
	case <-ctx.Done():
		return c.giveUp(ctx, id, ch, true)
	case res := <-ch:
		// The outcome was decided while the write was blocked; the write
		// goroutine still releases the slot when it ends.
		return res.body, res.err
	}

	select {
	case res := <-ch:
		return res.body, res.err
	case <-ctx.Done():
		return c.giveUp(ctx, id, ch, true)
	}
}

// giveUp ends the wait of a request whose caller gave up. A result already
// matched to the request is handed over: giving up does not discard it.
// Otherwise the entry is dropped, so a late reply reaches nobody, and the
// error says whether the frame may have been sent.
func (c *Client) giveUp(ctx context.Context, id string, ch chan result, mayHaveBeenSent bool) ([]byte, error) {
	c.mu.Lock()
	_, still := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if !still {
		res := <-ch
		return res.body, res.err
	}
	return nil, &givenUpError{sent: mayHaveBeenSent, cause: ctx.Err()}
}

// complete hands res to the request registered under id, if any.
func (c *Client) complete(id string, res result) {
	c.mu.Lock()
	ch, ok := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if ok {
		ch <- res
	}
}

func (c *Client) readLoop() {
	for {
		frame, err := c.reader.Read()
		if err != nil {
			c.shutdown(fmt.Errorf("%w: %v", ErrClosed, err))
			return
		}

		switch frame.Type {
		case "event":
			c.pushEvent(frame)
		case "reply":
			c.complete(frame.ID, result{body: frame.Body})
		case "error":
			var errBody wire.Error
			uerr := json.Unmarshal(frame.Body, &errBody)
			if frame.ID != "" {
				if uerr != nil {
					c.complete(frame.ID, result{err: uerr})
				} else {
					c.complete(frame.ID, result{err: &errBody})
				}
				continue
			}
			// Connection-level notice: every waiting request and NextEvent.
			c.mu.Lock()
			pending := c.pending
			c.pending = make(map[string]chan result)
			c.mu.Unlock()
			for _, ch := range pending {
				ch <- result{err: &noticeError{notice: &errBody}}
			}
			c.pushEvent(frame)
		}
	}
}

func (c *Client) pushEvent(frame wire.Frame) {
	c.eventMu.Lock()
	if c.accepting {
		c.events = append(c.events, frame)
	}
	c.eventMu.Unlock()
	c.wakeEvents()
}

// ConversationSandbox reads the sandbox opt-out of the conversation whose
// whole id is id, with what a turn submitted now would run under.
func (c *Client) ConversationSandbox(ctx context.Context, id string) (wire.ConversationSandboxReply, error) {
	return c.conversationSandbox(ctx, wire.ConversationSandboxRequest{ID: id})
}

// SetConversationSandbox sets (optOut true) or removes (false) the sandbox
// opt-out of the conversation whose whole id is id.
func (c *Client) SetConversationSandbox(ctx context.Context, id string, optOut bool) (wire.ConversationSandboxReply, error) {
	return c.conversationSandbox(ctx, wire.ConversationSandboxRequest{ID: id, OptOut: &optOut})
}

func (c *Client) conversationSandbox(ctx context.Context, req wire.ConversationSandboxRequest) (wire.ConversationSandboxReply, error) {
	var reply wire.ConversationSandboxReply
	body, err := c.doRequest(ctx, wire.RequestConversationSandbox, req)
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return reply, fmt.Errorf("unmarshal conversation_sandbox reply: %w", err)
	}
	return reply, nil
}
