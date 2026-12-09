package server_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func (r *rawConn) hiddenRequest(body string) {
	r.t.Helper()
	r.sendRaw(`"h"`, wire.RequestConversationHidden, body)
}

func (r *rawConn) wantHiddenReply(id string, hidden bool, seq int64) {
	r.t.Helper()
	f := r.read()
	var got wire.ConversationHiddenReply
	if f.Type != "reply" || json.Unmarshal(f.Body, &got) != nil || got.ID != id || got.Hidden != hidden || got.Seq != seq {
		r.t.Fatalf("frame = %s %s, want reply id %s hidden %v seq %d", f.Type, f.Body, id, hidden, seq)
	}
}

func wantStoredHidden(t *testing.T, store *journal.Store, id string, hidden bool, seq int64) {
	t.Helper()
	got, err := store.ConversationHidden(id)
	if err != nil || got.Hidden != hidden || got.Seq != seq {
		t.Fatalf("stored hidden = %+v, %v, want %v seq %d", got, err, hidden, seq)
	}
}

func TestConversationHiddenReadSetAndNoOp(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.ConversationHidden(ctx, ids[0])
	if err != nil || reply.ID != ids[0] || reply.Hidden || reply.Seq != 0 {
		t.Fatalf("read of a never changed conversation = %+v, %v", reply, err)
	}
	// Setting what is already so, for a conversation with no row, adds none.
	reply, err = c.SetConversationHidden(ctx, ids[0], false)
	if err != nil || reply.Hidden || reply.Seq != 0 {
		t.Fatalf("set false with no row = %+v, %v", reply, err)
	}
	reply, err = c.SetConversationHidden(ctx, ids[0], true)
	if err != nil || !reply.Hidden || reply.Seq == 0 {
		t.Fatalf("hide = %+v, %v", reply, err)
	}
	hideSeq := reply.Seq
	reply, err = c.SetConversationHidden(ctx, ids[0], true)
	if err != nil || !reply.Hidden || reply.Seq != hideSeq {
		t.Fatalf("hide again = %+v, %v", reply, err)
	}
	reply, err = c.ConversationHidden(ctx, ids[0])
	if err != nil || !reply.Hidden || reply.Seq != hideSeq {
		t.Fatalf("read after hide = %+v, %v", reply, err)
	}
	reply, err = c.SetConversationHidden(ctx, ids[0], false)
	if err != nil || reply.Hidden || reply.Seq <= hideSeq {
		t.Fatalf("show = %+v, %v", reply, err)
	}
	showSeq := reply.Seq
	reply, err = c.SetConversationHidden(ctx, ids[0], false)
	if err != nil || reply.Hidden || reply.Seq != showSeq {
		t.Fatalf("show again = %+v, %v", reply, err)
	}
	wantStoredHidden(t, h.Store, ids[0], false, showSeq)
}

func TestConversationHiddenMembers(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	id := jsonString(ids[0])

	// A key written with an escape is the member.
	r.hiddenRequest(`{"id":` + id + `,"hidd\u0065n":true}`)
	r.wantHiddenReply(ids[0], true, 1)
	// A key differing in case is ignored: this reads.
	r.hiddenRequest(`{"id":` + id + `,"Hidden":false}`)
	r.wantHiddenReply(ids[0], true, 1)
	// Two members of the key, one written with an escape.
	r.hiddenRequest(`{"id":` + id + `,"hidden":false,"hidd\u0065n":false}`)
	r.wantRefusal(wire.ErrorCodeBadRequest, "")
	// Two members of "id".
	r.hiddenRequest(`{"id":` + id + `,"id":` + id + `}`)
	r.wantRefusal(wire.ErrorCodeBadRequest, "")
	for _, v := range []string{`null`, `1`, `"true"`, `[]`, `{}`, `[true]`} {
		r.hiddenRequest(`{"id":` + id + `,"hidden":` + v + `}`)
		r.wantRefusal(wire.ErrorCodeBadRequest, "")
	}
	wantStoredHidden(t, h.Store, ids[0], true, 1)
}

func TestConversationHiddenIDForms(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	for _, body := range []string{`{}`, `{"id":null}`, `{"id":7}`, `{"id":null,"hidden":true}`} {
		r.hiddenRequest(body)
		r.wantRefusal(wire.ErrorCodeBadRequest, "")
	}
	for _, body := range []string{
		`{"id":"nope"}`,
		`{"id":` + jsonString(ids[0][:8]) + `,"hidden":true}`,
	} {
		r.hiddenRequest(body)
		r.wantRefusal(wire.ErrorCodeNotFound, "")
	}
	wantStoredHidden(t, h.Store, ids[0], false, 0)
}

func TestConversationHiddenRequestID(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	for _, idJSON := range []string{"", `""`} {
		r.sendRaw(idJSON, wire.RequestConversationHidden, `{"id":`+jsonString(ids[0])+`,"hidden":true}`)
		f := r.read()
		var e wire.Error
		if f.Type != "error" || f.ID != "" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
			t.Fatalf("frame = %+v %s, want bad_request naming no request", f, f.Body)
		}
	}
	wantStoredHidden(t, h.Store, ids[0], false, 0)
	r.sendRaw("", wire.RequestConversationHidden, `{"id":`+jsonString(ids[0])+`}`)
	r.wantHiddenReply(ids[0], false, 0)
}

func TestConversationHiddenOrderOfRefusalsWhileStopping(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, stoppingEngine{h.Engine}, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	id := jsonString(ids[0])

	// Two hidden members while stopping: stopping.
	r.hiddenRequest(`{"id":` + id + `,"hidden":true,"hidden":false}`)
	r.wantRefusal(wire.ErrorCodeStopping, "")
	// Stopping before a bad id, an unknown conversation and a bad hidden.
	for _, body := range []string{`{"id":7,"hidden":true}`, `{"id":"nope","hidden":true}`, `{"id":` + id + `,"hidden":null}`} {
		r.hiddenRequest(body)
		r.wantRefusal(wire.ErrorCodeStopping, "")
	}
	// No request id against stopping.
	r.sendRaw("", wire.RequestConversationHidden, `{"id":`+id+`,"hidden":true}`)
	if f := r.read(); f.Type != "error" || f.ID != "" || !strings.Contains(string(f.Body), "bad_request") {
		t.Fatalf("frame = %+v %s", f, f.Body)
	}
	wantStoredHidden(t, h.Store, ids[0], false, 0)
	// A read is answered.
	r.hiddenRequest(`{"id":` + id + `}`)
	r.wantHiddenReply(ids[0], false, 0)
}

func TestConversationHiddenOrderOfRefusalsOtherwise(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	id := jsonString(ids[0])
	// A bad id form against a bad hidden.
	r.hiddenRequest(`{"id":7,"hidden":null}`)
	r.wantRefusal(wire.ErrorCodeBadRequest, "")
	// An unknown conversation against a bad hidden.
	r.hiddenRequest(`{"id":"nope","hidden":null}`)
	r.wantRefusal(wire.ErrorCodeNotFound, "")
	// A bad hidden against a reply that would not fit.
	body := `{"id":` + id + `,"hidden":null}`
	rid := idForReplyLen(t, wire.MaxFrameBytes+1, func(rid string) int {
		return replyLen(t, rid, wire.ConversationHiddenReply{ID: ids[0], Hidden: true, Seq: 1})
	})
	if requestLen(rid, body) > wire.MaxFrameBytes {
		t.Fatal("the request does not fit")
	}
	r.sendRaw(quoteID(rid), wire.RequestConversationHidden, body)
	f := r.read()
	var e wire.Error
	if f.Type != "error" || f.ID != rid || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
		t.Fatalf("frame = %s %.80s, want bad_request", f.Type, f.Body)
	}
	wantStoredHidden(t, h.Store, ids[0], false, 0)
}

func TestConversationHiddenReplyFrameBound(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	id := ids[0]
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	body := `{"id":` + jsonString(id) + `,"hidden":true}`
	sizeOf := func(seq int64, hidden bool) func(string) int {
		return func(rid string) int {
			return replyLen(t, rid, wire.ConversationHiddenReply{ID: id, Hidden: hidden, Seq: seq})
		}
	}
	wantFrame := func(rid string) {
		t.Helper()
		f := r.read()
		var e wire.Error
		if f.Type != "error" || f.ID != rid || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeFrame {
			t.Fatalf("frame = %s %.80s, want frame for the request", f.Type, f.Body)
		}
	}

	over := idForReplyLen(t, wire.MaxFrameBytes+1, sizeOf(1, true))
	if requestLen(over, body) > wire.MaxFrameBytes {
		t.Fatal("the request does not fit")
	}
	r.sendRaw(quoteID(over), wire.RequestConversationHidden, body)
	wantFrame(over)
	wantStoredHidden(t, h.Store, id, false, 0)

	exact := idForReplyLen(t, wire.MaxFrameBytes, sizeOf(1, true))
	r.sendRaw(quoteID(exact), wire.RequestConversationHidden, body)
	if f := r.read(); f.Type != "reply" || f.ID != exact {
		t.Fatalf("frame = %s, want the reply", f.Type)
	}
	wantStoredHidden(t, h.Store, id, true, 1)

	// A change that would store nothing: one byte over is frame too.
	overNoop := idForReplyLen(t, wire.MaxFrameBytes+1, sizeOf(1, true))
	r.sendRaw(quoteID(overNoop), wire.RequestConversationHidden, body)
	wantFrame(overNoop)
	exactNoop := idForReplyLen(t, wire.MaxFrameBytes, sizeOf(1, true))
	r.sendRaw(quoteID(exactNoop), wire.RequestConversationHidden, body)
	if f := r.read(); f.Type != "reply" || f.ID != exactNoop {
		t.Fatalf("frame = %s, want the reply", f.Type)
	}

	// Neither the reply nor the frame error fits: closed, nothing stored.
	neither := idForReplyLen(t, wire.MaxFrameBytes+1, func(rid string) int { return errorLen(t, rid) })
	unbody := `{"id":` + jsonString(id) + `,"hidden":false}`
	if requestLen(neither, unbody) > wire.MaxFrameBytes {
		t.Fatal("the request does not fit")
	}
	r.sendRaw(quoteID(neither), wire.RequestConversationHidden, unbody)
	r.wantClosed()
	wantStoredHidden(t, h.Store, id, true, 1)
}

func TestConversationHiddenAcceptedWhileTurnOpenAndProbing(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 2, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	release := h.Hold("author")
	req := reviewReq("open-1")
	req.ConversationID = &ids[0]
	turn, err := c.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(turn.TurnID, engine.StateAuthorDispatched)
	// In the conversation of the turn and in another.
	for _, id := range ids {
		reply, err := c.SetConversationHidden(ctx, id, true)
		if err != nil || !reply.Hidden {
			t.Fatalf("set while a turn is open = %+v, %v", reply, err)
		}
	}
	release()
	if row := waitTerminal(t, h, turn.TurnID); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q, want approved", row.TerminalState, row.TerminalReason)
	}

	h2 := newHarness(t)
	ids2 := seedConversations(t, h2.Store, 1, 1)
	s2 := serve(t, probingEngine{h2.Engine}, h2.Store, h2.Hub)
	c2 := s2.dial()
	if hello := c2.Hello(); hello.State != "probing" {
		t.Fatalf("hello state = %q", hello.State)
	}
	reply, err := c2.SetConversationHidden(ctx, ids2[0], true)
	if err != nil || !reply.Hidden {
		t.Fatalf("set while probing = %+v, %v", reply, err)
	}
}

// Two identical changes read the state before either writes: one stores a
// row, the other stores nothing and is answered with the seq now stored.
func TestConversationHiddenConcurrentIdenticalChanges(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	read := make(chan string, 2)
	release := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{})}
	s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) {
		o.AfterHiddenRead = func(id string) {
			read <- id
			<-release[id]
		}
	})
	r := s.raw()
	r.hello()
	body := `{"id":` + jsonString(ids[0]) + `,"hidden":true}`
	r.sendRaw(`"a"`, wire.RequestConversationHidden, body)
	r.sendRaw(`"b"`, wire.RequestConversationHidden, body)
	<-read
	<-read
	close(release["a"])
	r.wantHiddenReply(ids[0], true, 1)
	close(release["b"])
	r.wantHiddenReply(ids[0], true, 1)
	wantStoredHidden(t, h.Store, ids[0], true, 1)
}

// A change is accepted while an apply runs, and the apply's outcome and bytes
// are as without it.
func TestConversationHiddenAcceptedWhileApplyRuns(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	h, s, dir, reply := stagedServer(t, map[string]string{"n1.txt": "one\n", "n2.txt": "two\n"}, nil,
		enginetest.WithBeforeApply(func(string) {
			entered <- struct{}{}
			<-release
		}))
	ids := seedConversations(t, h.Store, 1, 1)
	c := s.dial()
	type result struct {
		reply wire.ApplyReply
		err   error
	}
	done := make(chan result, 1)
	go func() {
		r, err := c.Apply(ctxT(t), reply.TurnID)
		done <- result{r, err}
	}()
	<-entered
	got, err := s.dial().SetConversationHidden(ctxT(t), ids[0], true)
	if err != nil || !got.Hidden {
		t.Fatalf("set while an apply runs = %+v, %v", got, err)
	}
	close(release)
	res := <-done
	if res.err != nil || res.reply.State != journal.ChangeSetApplied {
		t.Fatalf("apply = %+v, %v, want applied", res.reply, res.err)
	}
	for name, want := range map[string]string{"n1.txt": "one\n", "n2.txt": "two\n"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != want {
			t.Fatalf("%s = %q, %v", name, b, err)
		}
	}
}

var randomIdentity = regexp.MustCompile(`[0-9a-f]{32,64}`)

// turnBytes runs one turn held at the author, hides its conversation and
// another while it is held when hide is set, and returns every request the
// adapters received, in order, with the turn's context hash.
func turnBytes(t *testing.T, hide bool) (string, string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	record := func(req transport.CompleteRequest) {
		b, err := json.Marshal([]any{req.Envelope.Participant, req.Envelope.Phase, req.Envelope.Epoch, req.Model, req.Messages, req.MaxOutputTokens})
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		seen = append(seen, string(b))
		mu.Unlock()
	}
	author := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		record(req)
		return authorText
	})
	reviewer := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		record(req)
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {author},
		"reviewer": {reviewer},
	}, enginetest.WithRand(bytes.NewReader(bytes.Repeat([]byte{7}, 1<<16))))
	ids := seedConversations(t, h.Store, 2, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)
	release := h.Hold("author")
	req := reviewReq("open-1")
	req.ConversationID = &ids[0]
	turn, err := c.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(turn.TurnID, engine.StateAuthorDispatched)
	if hide {
		for _, id := range ids {
			if _, err := c.SetConversationHidden(ctx, id, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	release()
	row := waitTerminal(t, h, turn.TurnID)
	if row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	hash := ""
	if row.ContextHash != nil {
		hash = *row.ContextHash
	}
	mu.Lock()
	defer mu.Unlock()
	// Turn, attempt and candidate identities are drawn per run.
	return randomIdentity.ReplaceAllString(strings.Join(seen, "\n"), "ID"), hash
}

// The turn's outcome and bytes are as without the change.
func TestConversationHiddenLeavesTurnBytesAsWithout(t *testing.T) {
	wantReqs, wantHash := turnBytes(t, false)
	gotReqs, gotHash := turnBytes(t, true)
	if wantReqs == "" {
		t.Fatal("no adapter request captured")
	}
	if gotReqs != wantReqs || gotHash != wantHash {
		t.Fatalf("turn bytes differ with the change\nwithout: %s %s\nwith:    %s %s", wantHash, wantReqs, gotHash, gotReqs)
	}
}
