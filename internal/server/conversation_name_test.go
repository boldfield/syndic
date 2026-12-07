package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

// sendRaw writes one request line exactly as given, with the frame's request
// id as the JSON text idJSON (empty: no id member) and body as its bytes.
func (r *rawConn) sendRaw(idJSON, typ, body string) {
	r.t.Helper()
	idPart := ""
	if idJSON != "" {
		idPart = `"id":` + idJSON + ","
	}
	line := fmt.Sprintf(`{"v":%d,%s"type":%q,"body":%s}`+"\n", wire.ProtocolVersion, idPart, typ, body)
	if _, err := r.c.Write([]byte(line)); err != nil {
		r.t.Fatal(err)
	}
}

// nameRequest sends a conversation_name request with the given body bytes,
// the request id being "n".
func (r *rawConn) nameRequest(body string) {
	r.t.Helper()
	r.sendRaw(`"n"`, wire.RequestConversationName, body)
}

func (r *rawConn) wantNameReply(id string, name *string, seq int64) {
	r.t.Helper()
	f := r.read()
	if f.Type != "reply" {
		r.t.Fatalf("frame = %s %s, want a reply", f.Type, f.Body)
	}
	var got wire.ConversationNameReply
	if err := json.Unmarshal(f.Body, &got); err != nil {
		r.t.Fatal(err)
	}
	if got.ID != id || got.Seq != seq || (got.Name == nil) != (name == nil) || (name != nil && *got.Name != *name) {
		r.t.Fatalf("reply = %s, want id %s name %v seq %d", f.Body, id, name, seq)
	}
}

func (r *rawConn) wantRefusal(code, reason string) {
	r.t.Helper()
	f := r.read()
	if f.Type != "error" {
		r.t.Fatalf("frame = %s %s, want error %s", f.Type, f.Body, code)
	}
	var e wire.Error
	if err := json.Unmarshal(f.Body, &e); err != nil {
		r.t.Fatal(err)
	}
	if e.Code != code || (reason != "" && (e.Reason == nil || *e.Reason != reason)) {
		r.t.Fatalf("error = %s, want %s %s", f.Body, code, reason)
	}
}

func str(s string) *string { return &s }

func wantStoredName(t *testing.T, store *journal.Store, id string, want *string, seq int64) {
	t.Helper()
	got, err := store.ConversationName(id)
	if err != nil {
		t.Fatal(err)
	}
	if (got.Name == nil) != (want == nil) || (want != nil && *got.Name != *want) || got.Seq != seq {
		t.Fatalf("stored name = %v seq %d, want %v seq %d", got.Name, got.Seq, want, seq)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestConversationNameSetReplaceRemove(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.ConversationName(ctx, ids[0])
	if err != nil || reply.ID != ids[0] || reply.Name != nil || reply.Seq != 0 {
		t.Fatalf("read of an unnamed conversation = %+v, %v", reply, err)
	}
	reply, err = c.SetConversationName(ctx, ids[0], "  first  ")
	if err != nil || reply.Name == nil || *reply.Name != "first" || reply.Seq != 1 {
		t.Fatalf("set = %+v, %v", reply, err)
	}
	reply, err = c.ConversationName(ctx, ids[0])
	if err != nil || reply.Name == nil || *reply.Name != "first" || reply.Seq != 1 {
		t.Fatalf("read after set = %+v, %v", reply, err)
	}
	reply, err = c.SetConversationName(ctx, ids[0], "second")
	if err != nil || *reply.Name != "second" || reply.Seq != 2 {
		t.Fatalf("replace = %+v, %v", reply, err)
	}
	// The same name stores nothing and returns the current seq.
	reply, err = c.SetConversationName(ctx, ids[0], "second")
	if err != nil || *reply.Name != "second" || reply.Seq != 2 {
		t.Fatalf("same name = %+v, %v", reply, err)
	}
	reply, err = c.SetConversationName(ctx, ids[0], "   ")
	if err != nil || reply.Name != nil || reply.Seq != 3 {
		t.Fatalf("remove = %+v, %v", reply, err)
	}
	reply, err = c.ConversationName(ctx, ids[0])
	if err != nil || reply.Name != nil || reply.Seq != 3 {
		t.Fatalf("read after remove = %+v, %v", reply, err)
	}
	// Removing the name of an unnamed conversation stores nothing.
	reply, err = c.SetConversationName(ctx, ids[0], "")
	if err != nil || reply.Name != nil || reply.Seq != 3 {
		t.Fatalf("remove of none = %+v, %v", reply, err)
	}
	wantStoredName(t, h.Store, ids[0], nil, 3)
}

func TestConversationNameMemberNullIsPresent(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	r.nameRequest(`{"id":` + jsonString(ids[0]) + `}`)
	f := r.read()
	if !strings.Contains(string(f.Body), `"name":null`) {
		t.Fatalf("reply body = %s, want name present and null", f.Body)
	}
}

func TestConversationNamePrefixAndUnknownAreNotFound(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	for _, id := range []string{ids[0][:8], ids[0][:len(ids[0])-1], "no-such-conversation", ""} {
		for _, name := range []string{``, `,"name":"x"`, `,"name":"bad\u0007"`} {
			r.nameRequest(`{"id":` + jsonString(id) + name + `}`)
			r.wantRefusal("not_found", "")
		}
	}
	wantStoredName(t, h.Store, ids[0], nil, 0)
}

func TestConversationNameIDMember(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 2, 1)
	a, b := ids[0], ids[1]
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	// Only the member whose key is exactly id counts; Id is ignored.
	r.nameRequest(`{"Id":` + jsonString(b) + `,"id":` + jsonString(a) + `,"name":"A"}`)
	r.wantNameReply(a, str("A"), 1)
	wantStoredName(t, h.Store, b, nil, 0)

	for _, body := range []string{
		`{"id":` + jsonString(a) + `,"id":` + jsonString(b) + `,"name":"x"}`,
		`{"id":` + jsonString(a) + `,"id":` + jsonString(a) + `,"name":"x"}`,
		`{"Id":` + jsonString(a) + `,"name":"x"}`,
		`{"name":"x"}`,
		`{"id":null,"name":"x"}`,
		`{"id":7,"name":"x"}`,
		`{"id":null}`,
		`{"id":7}`,
		`{"id":["` + a + `"],"name":"x"}`,
		`[]`,
		`"x"`,
		`[{"id":"` + a + `","name":"x"}]`,
		`7`,
		`null`,
		``,
	} {
		if body == "" {
			r.sendRaw(`"n"`, wire.RequestConversationName, `null`)
		} else {
			r.nameRequest(body)
		}
		r.wantRefusal("bad_request", "")
	}
	wantStoredName(t, h.Store, a, str("A"), 1)
	wantStoredName(t, h.Store, b, nil, 0)

	// An id member written with an escape names the conversation.
	r.nameRequest(`{"\u0069d":` + jsonString(b) + `,"name":"B"}`)
	r.wantNameReply(b, str("B"), 2)
	// An id written with an escape of one of its characters is that id.
	r.nameRequest(`{"id":"\u` + fmt.Sprintf("%04x", a[0]) + a[1:] + `"}`)
	r.wantNameReply(a, str("A"), 1)
}

func TestConversationNameText(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	id := ids[0]
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	prefix := `{"id":` + jsonString(id) + `,`

	// Stored first, so that a refusal is seen to leave it as it was.
	r.nameRequest(prefix + `"name":"kept"}`)
	r.wantNameReply(id, str("kept"), 1)

	refused := []struct{ member, reason string }{
		{`"name":null`, "malformed"},
		{`"name":7`, "malformed"},
		{`"name":["x"]`, "malformed"},
		{`"name":{"a":1}`, "malformed"},
		{`"name":true`, "malformed"},
		{`"name":"a","name":"b"`, "malformed"},
		{`"name":"a","\u006eame":"b"`, "malformed"},
		{`"name":"\ud800"`, "malformed"},
		{`"name":"\udc00x"`, "malformed"},
		{`"name":"\ud800\u0041"`, "malformed"},
		{`"name":"a\tb"`, "control_character"},
		{`"name":"a\nb"`, "control_character"},
		{`"name":"a\n"`, "control_character"},
		{`"name":"a\r"`, "control_character"},
		{`"name":"a\u001bb"`, "control_character"},
		{`"name":"a\u007fb"`, "control_character"},
		{`"name":"a\u0000b"`, "control_character"},
		{`"name":"a\u2028b"`, "control_character"},
		{`"name":"a\u2029b"`, "control_character"},
		{`"name":"a\u200eb"`, "control_character"},
		{`"name":"a\u202eb"`, "control_character"},
		{`"name":"a\u2066b"`, "control_character"},
		{`"name":"a\u061cb"`, "control_character"},
		{`"name":"` + strings.Repeat("a", 81) + `"`, "too_long"},
		{`"name":"` + strings.Repeat("字", 41) + `"`, "too_long"},
		{`"name":"a` + strings.Repeat("\u0301", 160) + `"`, "too_long"},
	}
	for _, c := range refused {
		r.nameRequest(prefix + c.member + `}`)
		r.wantRefusal("invalid_name", c.reason)
		wantStoredName(t, h.Store, id, str("kept"), 1)
	}

	// Bytes that are not UTF-8, sent literally.
	r.sendRaw(`"n"`, wire.RequestConversationName, prefix+"\"name\":\"a\xffb\"}")
	r.wantRefusal("invalid_name", "malformed")
	r.sendRaw(`"n"`, wire.RequestConversationName, prefix+"\"name\":\"a\xc3\"}")
	r.wantRefusal("invalid_name", "malformed")
	wantStoredName(t, h.Store, id, str("kept"), 1)

	accepted := []struct{ member, want string }{
		{`"name":"` + strings.Repeat("a", 80) + `"`, strings.Repeat("a", 80)},
		{`"name":"` + strings.Repeat("字", 40) + `"`, strings.Repeat("字", 40)},
		{`"name":"  in  side  "`, "in  side"},
		{`"name":"\u006eame"`, "name"},
		{`"\u006eame":"escaped key"`, "escaped key"},
		{`"Name":"ignored","name":"lower"`, "lower"},
		{`"name":"\ufffd"`, "\ufffd"},
		{"\"name\":\"\xef\xbf\xbdz\"", "\ufffdz"},
		{`"name":"\ud83d\ude00"`, "\U0001F600"},
		{`"name":"a` + strings.Repeat("\u0301", 159) + `"`, "a" + strings.Repeat("\u0301", 159)},
	}
	seq := int64(1)
	for _, c := range accepted {
		r.sendRaw(`"n"`, wire.RequestConversationName, prefix+c.member+`}`)
		seq++
		r.wantNameReply(id, str(c.want), seq)
		wantStoredName(t, h.Store, id, str(c.want), seq)
	}

	// A name empty after trimming removes it.
	r.nameRequest(prefix + `"name":"   "}`)
	seq++
	r.wantNameReply(id, nil, seq)
}

func TestConversationNameBeforeTextJudgements(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	// Unknown id with a name that breaks the rules: not_found; a bad id member
	// first of all.
	r.nameRequest(`{"id":"nope","name":"a\tb"}`)
	r.wantRefusal("not_found", "")
	r.nameRequest(`{"id":3,"name":"a\tb"}`)
	r.wantRefusal("bad_request", "")
	wantStoredName(t, h.Store, ids[0], nil, 0)
}

func TestConversationNameRequestID(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	for _, idJSON := range []string{"", `""`} {
		for _, name := range []string{`"x"`, `null`, `"a\tb"`} {
			r.sendRaw(idJSON, wire.RequestConversationName, `{"id":`+jsonString(ids[0])+`,"name":`+name+`}`)
			f := r.read()
			if f.Type != "error" || f.ID != "" {
				t.Fatalf("frame = %+v, want an error that names no request", f)
			}
			var e wire.Error
			if err := json.Unmarshal(f.Body, &e); err != nil || e.Code != wire.ErrorCodeBadRequest {
				t.Fatalf("error = %s, want bad_request", f.Body)
			}
		}
	}
	wantStoredName(t, h.Store, ids[0], nil, 0)
	// A read needs no request id.
	r.sendRaw("", wire.RequestConversationName, `{"id":`+jsonString(ids[0])+`}`)
	r.wantNameReply(ids[0], nil, 0)
}

func TestConversationNameAcceptedWhileTurnOpenAndProbing(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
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
	reply, err := c.SetConversationName(ctx, ids[0], "while open")
	if err != nil || *reply.Name != "while open" {
		t.Fatalf("set while a turn is open = %+v, %v", reply, err)
	}
	release()

	h2 := newHarness(t)
	ids2 := seedConversations(t, h2.Store, 1, 1)
	s2 := serve(t, probingEngine{h2.Engine}, h2.Store, h2.Hub)
	c2 := s2.dial()
	if hello := c2.Hello(); hello.State != "probing" {
		t.Fatalf("hello state = %q", hello.State)
	}
	reply, err = c2.SetConversationName(ctx, ids2[0], "while probing")
	if err != nil || *reply.Name != "while probing" {
		t.Fatalf("set while probing = %+v, %v", reply, err)
	}
}

// stoppingEngine answers as an engine whose lifecycle state is stopping, with
// its connections still open as they are in the moment before the notice.
type stoppingEngine struct{ server.Engine }

func (stoppingEngine) RefuseIfStopping() error { return &wire.Error{Code: wire.ErrorCodeStopping} }

func TestConversationNameWhileStopping(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	if _, err := h.Store.ChangeConversationName(ids[0], str("before"), nil); err != nil {
		t.Fatal(err)
	}
	s := serve(t, stoppingEngine{h.Engine}, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	// Setting is refused stopping, by a reply to the request, before the id,
	// the conversation or the text is judged; and nothing is stored.
	for _, body := range []string{
		`{"id":` + jsonString(ids[0]) + `,"name":"after"}`,
		`{"id":` + jsonString(ids[0]) + `,"name":"a\tb"}`,
		`{"id":"nope","name":"after"}`,
		`{"id":7,"name":"after"}`,
		`{"name":"after"}`,
		`{"id":` + jsonString(ids[0]) + `,"name":null}`,
	} {
		r.nameRequest(body)
		f := r.read()
		var e wire.Error
		if f.Type != "error" || f.ID != "n" || json.Unmarshal(f.Body, &e) != nil || e.Code != "stopping" {
			t.Fatalf("frame = %+v %s, want stopping for request n", f, f.Body)
		}
	}
	// No request id: the request id is judged first.
	r.sendRaw("", wire.RequestConversationName, `{"id":`+jsonString(ids[0])+`,"name":"after"}`)
	if f := r.read(); f.Type != "error" || f.ID != "" || !strings.Contains(string(f.Body), "bad_request") {
		t.Fatalf("frame = %+v %s", f, f.Body)
	}
	wantStoredName(t, h.Store, ids[0], str("before"), 1)
	// A read is answered.
	r.nameRequest(`{"id":` + jsonString(ids[0]) + `}`)
	r.wantNameReply(ids[0], str("before"), 1)
}

// TestConversationNameHeldChangeIsWrittenAfterStopBegins holds valid changes
// just after they passed the stopping test while the engine stops: the valid
// one writes its row, and one refused by a later rule adds none.
func TestConversationNameHeldChangeIsWrittenAfterStopBegins(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	passed := make(chan string, 4)
	finished := make(chan string, 4)
	release := map[string]chan struct{}{"valid": make(chan struct{}), "bad": make(chan struct{}), "gone": make(chan struct{})}
	s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) {
		o.AfterNameStoppingTest = func(id string) {
			passed <- id
			<-release[id]
		}
		o.WithholdNameReply = func(id string) bool {
			finished <- id
			return true
		}
	})
	r := s.raw()
	r.hello()

	r.sendRaw(`"valid"`, wire.RequestConversationName, `{"id":`+jsonString(ids[0])+`,"name":"held"}`)
	r.sendRaw(`"bad"`, wire.RequestConversationName, `{"id":`+jsonString(ids[0])+`,"name":"a\tb"}`)
	r.sendRaw(`"gone"`, wire.RequestConversationName, `{"id":"nope","name":"x"}`)
	for i := 0; i < 3; i++ {
		<-passed
	}
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"bad", "gone", "valid"} {
		close(release[id])
		if got := <-finished; got != id {
			t.Fatalf("finished %q, want %q", got, id)
		}
		if id != "valid" {
			wantStoredName(t, h.Store, ids[0], nil, 0)
		}
	}
	wantStoredName(t, h.Store, ids[0], str("held"), 1)
}

// replyLen is the length of the reply as the writer writes it, line end
// included.
func replyLen(t *testing.T, requestID string, body any) int {
	t.Helper()
	f, err := wire.NewReply(requestID, body)
	if err != nil {
		t.Fatal(err)
	}
	f.V = wire.ProtocolVersion
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return len(b) + 1
}

func errorLen(t *testing.T, requestID string) int {
	t.Helper()
	f, err := wire.NewError(requestID, &wire.Error{Code: wire.ErrorCodeFrame})
	if err != nil {
		t.Fatal(err)
	}
	f.V = wire.ProtocolVersion
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return len(b) + 1
}

// idForReplyLen builds a request id of "<" characters, which the writer
// expands to six bytes each, and "a"s, whose reply is exactly want bytes.
func idForReplyLen(t *testing.T, want int, size func(id string) int) string {
	t.Helper()
	n := 0
	for lo, hi := 0, want; lo <= hi; {
		mid := (lo + hi) / 2
		if size(strings.Repeat("<", mid)) <= want {
			n, lo = mid, mid+1
		} else {
			hi = mid - 1
		}
	}
	id := strings.Repeat("<", n)
	id += strings.Repeat("a", want-size(id))
	if got := size(id); got != want {
		t.Fatalf("reply length %d, want %d", got, want)
	}
	return id
}

// quoteID writes an id of "<" and "a" characters as a JSON string literally,
// as a client that does not escape "<" sends it.
func quoteID(id string) string { return `"` + id + `"` }

func requestLen(id, body string) int {
	return len(fmt.Sprintf(`{"v":%d,"id":%s,"type":"conversation_name","body":%s}`+"\n", wire.ProtocolVersion, quoteID(id), body))
}

func TestConversationNameReplyFrameBound(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	id := ids[0]
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	body := `{"id":` + jsonString(id) + `,"name":"x"}`
	sizeOf := func(seq int64) func(string) int {
		return func(rid string) int {
			return replyLen(t, rid, wire.ConversationNameReply{ID: id, Name: str("x"), Seq: seq})
		}
	}

	// One byte over: refused frame by a reply to the request, nothing stored.
	over := idForReplyLen(t, wire.MaxFrameBytes+1, sizeOf(1))
	if requestLen(over, body) > wire.MaxFrameBytes {
		t.Fatal("the request does not fit")
	}
	r.sendRaw(quoteID(over), wire.RequestConversationName, body)
	f := r.read()
	if f.Type != "error" || f.ID != over {
		t.Fatalf("frame = %s %.60s, want a frame error for the request", f.Type, f.Body)
	}
	var e wire.Error
	if err := json.Unmarshal(f.Body, &e); err != nil || e.Code != wire.ErrorCodeFrame {
		t.Fatalf("error = %s", f.Body)
	}
	wantStoredName(t, h.Store, id, nil, 0)

	// Exactly at the bound: stored and answered.
	exact := idForReplyLen(t, wire.MaxFrameBytes, sizeOf(1))
	r.sendRaw(quoteID(exact), wire.RequestConversationName, body)
	f = r.read()
	if f.Type != "reply" || f.ID != exact {
		t.Fatalf("frame = %s, want the reply", f.Type)
	}
	wantStoredName(t, h.Store, id, str("x"), 1)

	// A read whose reply does not fit is frame as well.
	readBody := `{"id":` + jsonString(id) + `}`
	readSize := func(rid string) int {
		return replyLen(t, rid, wire.ConversationNameReply{ID: id, Name: str("x"), Seq: 1})
	}
	overRead := idForReplyLen(t, wire.MaxFrameBytes+1, readSize)
	r.sendRaw(quoteID(overRead), wire.RequestConversationName, readBody)
	f = r.read()
	if f.Type != "error" || f.ID != overRead {
		t.Fatalf("read frame = %s", f.Type)
	}

	// Neither the reply nor the frame error fits: closed, nothing stored.
	neither := idForReplyLen(t, wire.MaxFrameBytes+1, func(rid string) int { return errorLen(t, rid) })
	if requestLen(neither, `{"id":`+jsonString(id)+`,"name":"y"}`) > wire.MaxFrameBytes {
		t.Fatal("the request does not fit")
	}
	r.sendRaw(quoteID(neither), wire.RequestConversationName, `{"id":`+jsonString(id)+`,"name":"y"}`)
	r.wantClosed()
	wantStoredName(t, h.Store, id, str("x"), 1)
}

// TestConversationNameRemovalOfNoneFrame: removing the name of an unnamed
// conversation whose newest row (a removal) has a four-digit seq, by a request
// that fits exactly, gets a reply one byte over the bound: frame, and no row.
func TestConversationNameRemovalOfNoneFrame(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	id := ids[0]
	for i := 1; i <= 1000; i++ {
		var name *string
		if i%2 == 1 {
			name = str("n")
		}
		if _, err := h.Store.ChangeConversationName(id, name, nil); err != nil {
			t.Fatal(err)
		}
	}
	wantStoredName(t, h.Store, id, nil, 1000)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	body := `{"id":` + jsonString(id) + `,"name":""}`
	rid := strings.Repeat("a", wire.MaxFrameBytes-requestLen("", body))
	if got := replyLen(t, rid, wire.ConversationNameReply{ID: id, Seq: 1000}); got != wire.MaxFrameBytes+1 {
		t.Fatalf("reply length %d, want one over the bound", got)
	}
	r.sendRaw(quoteID(rid), wire.RequestConversationName, body)
	f := r.read()
	var e wire.Error
	if f.Type != "error" || f.ID != rid || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeFrame {
		t.Fatalf("frame = %s %.80s", f.Type, f.Body)
	}
	wantStoredName(t, h.Store, id, nil, 1000)
}

func TestConversationNameWithheldReply(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	finished := make(chan string, 4)
	s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) {
		o.WithholdNameReply = func(id string) bool {
			finished <- id
			return id == "withheld"
		}
	})
	r := s.raw()
	r.hello()
	r.sendRaw(`"withheld"`, wire.RequestConversationName, `{"id":`+jsonString(ids[0])+`,"name":"kept"}`)
	<-finished
	r.nameRequest(`{"id":` + jsonString(ids[0]) + `}`)
	// The only reply is the one that is not withheld; the withheld change's
	// row was written.
	r.wantNameReply(ids[0], str("kept"), 1)
}

// A change that stores nothing is answered with the name now stored, even
// when another identical change was written after this one read the name.
func TestConversationNameConcurrentIdenticalChanges(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 1, 1)
	read := make(chan string, 2)
	release := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{})}
	s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) {
		o.AfterNameRead = func(id string) {
			read <- id
			<-release[id]
		}
	})
	r := s.raw()
	r.hello()
	body := `{"id":` + jsonString(ids[0]) + `,"name":"same"}`
	r.sendRaw(`"a"`, wire.RequestConversationName, body)
	r.sendRaw(`"b"`, wire.RequestConversationName, body)
	<-read
	<-read
	// Both have read no name. One writes; the other then stores nothing.
	close(release["a"])
	r.wantNameReply(ids[0], str("same"), 1)
	close(release["b"])
	r.wantNameReply(ids[0], str("same"), 1)
	wantStoredName(t, h.Store, ids[0], str("same"), 1)
}
