package server_test

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// A page of the list, one item alone on it, that fits the frame bound with a
// request id of two digits is refused frame with the id one digit longer, as
// section 2, "One request more on the connection", says of a later page when
// a further page gives the request an id one higher. The engine has
// conversation_names; the item is sent without the member in both.
func TestConversationListLaterPageFailsWithAnIdOneDigitLonger(t *testing.T) {
	// answer lists one conversation of a workspace of pad bytes, as request
	// idJSON, on a fresh engine that has conversation_names, and returns the
	// reply's type and body.
	answer := func(pad int, idJSON string) wire.Frame {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		seedConversations(t, h.Store, 1, pad)
		r := s.raw()
		r.hello()
		r.sendRaw(idJSON, wire.RequestConversations, `{}`)
		return r.read()
	}
	// The longest workspace for which the page is answered with the id "99":
	// the page then weighs the bound exactly, and one byte more fails.
	lo, hi := 1000, wire.MaxFrameBytes
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if answer(mid, `"99"`).Type == "reply" {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	f := answer(lo, `"99"`)
	if f.Type != "reply" {
		t.Fatalf("with the two-digit id: %s %s, want a reply", f.Type, f.Body)
	}
	if strings.Contains(string(f.Body), `"name"`) {
		t.Fatalf("the page that just fits carries the name member")
	}
	if g := answer(lo, `"100"`); g.Type != "error" || !strings.Contains(string(g.Body), "frame") {
		t.Fatalf("with the three-digit id: %s %.200s, want the error frame", g.Type, g.Body)
	}
}

// A reply that is not paged and just fits the frame bound with a request id of
// two digits is refused frame with the id one digit longer, which is what a
// further page ahead of a read by id does to it (section 2, "One request more
// on the connection").
func TestConversationReplyMovedAcrossTheBoundByAnIdOneDigitLonger(t *testing.T) {
	// build makes a conversation of the workspace pad and turns, and returns
	// the connection, the id, and the weight of its reply with the id "99".
	build := func(idJSON string, turns int) (*rawConn, string, int) {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		r := s.raw()
		r.hello()
		id := seedConversations(t, h.Store, 1, 1)[0]
		err := h.Store.Tx(func(tx *journal.Tx) error {
			run, _, err := tx.CreateRun([]byte(`{}`))
			if err != nil {
				return err
			}
			for i := 0; i < turns; i++ {
				turn, err := tx.CreateTurnWithConversation(run, "solo", nil, id)
				if err != nil {
					return err
				}
				if err := tx.EndTurn(turn, engine.StateIncomplete, "cancelled"); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		s.resetFrames()
		r.sendRaw(idJSON, wire.RequestConversation, `{"id":`+jsonString(id)+`}`)
		if err := r.c.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			t.Fatal(err)
		}
		f, err := r.r.Read()
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		if f.Type != "reply" {
			t.Fatalf("frame = %s %s, want a reply", f.Type, f.Body)
		}
		return r, id, int(s.maxFrame())
	}

	_, _, one := build(`"99"`, 1)
	_, _, two := build(`"99"`, 2)
	each := two - one
	turns := 2 + (wire.MaxFrameBytes-two)/each
	_, _, size := build(`"99"`, turns)
	if size > wire.MaxFrameBytes || size+each <= wire.MaxFrameBytes {
		t.Fatalf("the reply of %d turns weighs %d bytes, want it just within %d", turns, size, wire.MaxFrameBytes)
	}
	// An id longer by the slack makes the reply weigh the bound exactly; one
	// more byte of id, the digit a further page gives, is over it.
	exactID := `"` + strings.Repeat("9", 2+wire.MaxFrameBytes-size) + `"`
	r, id, exact := build(exactID, turns)
	if exact != wire.MaxFrameBytes {
		t.Fatalf("the reply weighs %d bytes, want exactly %d", exact, wire.MaxFrameBytes)
	}
	r.sendRaw(`"`+strings.Repeat("9", 3+wire.MaxFrameBytes-size)+`"`, wire.RequestConversation, `{"id":`+jsonString(id)+`}`)
	if err := r.c.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	r.wantError("frame")
}
