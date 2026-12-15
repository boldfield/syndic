package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/boldfield/syndic/internal/wire"
)

// What became of a request is told by its error, and by Outcome:
//
//   - a reply to that request: nil, or a *wire.Error, which answers the
//     request itself (an error that carries its id);
//   - the end of the connection with no reply: ErrNoReply, which also holds
//     ErrClosed where the connection ended or was closed, or a notice sent to
//     the whole connection, which wraps that *wire.Error;
//   - given up, never sent and now cannot be: ErrNeverSent;
//   - given up, and may have been sent: ErrPossiblySent.
//
// A given-up error also wraps the context's error. A request that may have
// been sent and has no reply of its own is not known to have changed or not
// changed anything, and the library never sends it again by itself.
var (
	ErrNoReply         = errors.New("client: the connection ended with no reply")
	ErrNeverSent       = errors.New("client: the request was given up before it was sent and now cannot be")
	ErrPossiblySent    = errors.New("client: the request was given up and may have been sent")
	ErrRequestTooLarge = errors.New("client: the request does not fit a frame")
)

// Outcome classifies what became of a request.
type Outcome int

const (
	// OutcomeReply: the request was answered, with a success or an error that
	// carries its id. Also the outcome of any other error that is not one of
	// the three below.
	OutcomeReply Outcome = iota
	// OutcomeNoReply: the connection ended, or a notice to the whole
	// connection arrived, with no reply to the request.
	OutcomeNoReply
	// OutcomeNeverSent: given up, never sent, and now cannot be.
	OutcomeNeverSent
	// OutcomePossiblySent: given up, and may have been sent.
	OutcomePossiblySent
)

// OutcomeOf says what became of a request from the error its call returned.
func OutcomeOf(err error) Outcome {
	switch {
	case errors.Is(err, ErrNeverSent):
		return OutcomeNeverSent
	case errors.Is(err, ErrPossiblySent):
		return OutcomePossiblySent
	case errors.Is(err, ErrNoReply):
		return OutcomeNoReply
	}
	return OutcomeReply
}

type noReplyError struct{ cause error }

func (e *noReplyError) Error() string        { return fmt.Sprintf("%v: %v", ErrNoReply, e.cause) }
func (e *noReplyError) Is(target error) bool { return target == ErrNoReply }
func (e *noReplyError) Unwrap() error        { return e.cause }

// noticeError is a notice sent to the whole connection, which is never handed
// over as the reply to any request. It wraps the notice.
type noticeError struct{ notice *wire.Error }

func (e *noticeError) Error() string {
	return fmt.Sprintf("%v: notice %v", ErrNoReply, e.notice)
}
func (e *noticeError) Is(target error) bool { return target == ErrNoReply }
func (e *noticeError) Unwrap() error        { return e.notice }

type givenUpError struct {
	sent  bool
	cause error
}

func (e *givenUpError) Error() string {
	if e.sent {
		return fmt.Sprintf("%v: %v", ErrPossiblySent, e.cause)
	}
	return fmt.Sprintf("%v: %v", ErrNeverSent, e.cause)
}

func (e *givenUpError) Is(target error) bool {
	if e.sent {
		return target == ErrPossiblySent
	}
	return target == ErrNeverSent
}
func (e *givenUpError) Unwrap() error { return e.cause }

type tooLargeError struct{ size int }

func (e *tooLargeError) Error() string {
	return fmt.Sprintf("%v: %d bytes, bound %d", ErrRequestTooLarge, e.size, wire.MaxFrameBytes)
}
func (e *tooLargeError) Is(target error) bool {
	return target == ErrRequestTooLarge || target == ErrNeverSent || target == wire.ErrFrameTooLarge
}

// PreparedRequest is a request made ready to send, whose size on the wire is
// known before it is sent. It holds the request id it will carry; dropping it
// may use that id up.
type PreparedRequest struct {
	c     *Client
	id    string
	frame wire.Frame
	size  int

	mu    sync.Mutex
	spent bool
}

// Prepare makes the request of type typ ready to send. Nothing is written.
func (c *Client) Prepare(typ string, body any) (*PreparedRequest, error) {
	if err := c.requireFeatureForRequest(typ, body); err != nil {
		return nil, err
	}
	id := c.nextID()
	frame, err := wire.NewRequest(id, typ, body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	// Sized as the writer writes it: envelope, escapes, the id, the line end.
	sized := frame
	sized.V = wire.ProtocolVersion
	data, err := json.Marshal(sized)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	return &PreparedRequest{c: c, id: id, frame: frame, size: len(data) + 1}, nil
}

// ID is the request id the request carries.
func (p *PreparedRequest) ID() string { return p.id }

// Size is the request's length as it will be written, line end included.
func (p *PreparedRequest) Size() int { return p.size }

// Fits reports whether the request is within the frame bound.
func (p *PreparedRequest) Fits() bool { return p.size <= wire.MaxFrameBytes }

// Drop discards the request without sending it; the connection is left open
// and usable.
func (p *PreparedRequest) Drop() {
	p.mu.Lock()
	p.spent = true
	p.mu.Unlock()
}

// Send sends the request and waits for its outcome, as the client's own calls
// do. A request over the frame bound is not sent, and the connection is left
// open: the error is ErrRequestTooLarge. A request is sent at most once.
func (p *PreparedRequest) Send(ctx context.Context) ([]byte, error) {
	p.mu.Lock()
	spent := p.spent
	p.spent = true
	p.mu.Unlock()
	if spent {
		return nil, errors.New("client: prepared request already sent or dropped")
	}
	if !p.Fits() {
		return nil, &tooLargeError{size: p.size}
	}
	if err := ctx.Err(); err != nil {
		return nil, &givenUpError{cause: err}
	}
	return p.c.send(ctx, p.id, p.frame)
}

// ErrEngineOlder is reported, and nothing is sent, when a request needs a
// feature the engine's hello did not carry (v24 delta, section 5).
var ErrEngineOlder = errors.New("the engine is older and does not support")

type engineOlderError struct{ what string }

func (e *engineOlderError) Error() string {
	return fmt.Sprintf("%v: %v %s", ErrNeverSent, ErrEngineOlder, e.what)
}
func (e *engineOlderError) Is(target error) bool {
	return target == ErrEngineOlder || target == ErrNeverSent
}
