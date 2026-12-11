package server_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

func (r *rawConn) workspaceRequest(body string) {
	r.t.Helper()
	r.sendRaw(`"w"`, wire.RequestWorkspaceHidden, body)
}

func (r *rawConn) wantWorkspaceReply(workspace *string, hidden bool, changed int) {
	r.t.Helper()
	f := r.read()
	var got wire.WorkspaceHiddenReply
	if f.Type != "reply" || json.Unmarshal(f.Body, &got) != nil || got.Hidden != hidden || got.Changed != changed ||
		(workspace == nil) != (got.Workspace == nil) || (workspace != nil && *workspace != *got.Workspace) {
		r.t.Fatalf("frame = %s %s, want reply hidden %v changed %d", f.Type, f.Body, hidden, changed)
	}
}

func createIn(t *testing.T, store *journal.Store, workspace *string, n int) []string {
	t.Helper()
	var ids []string
	for i := 0; i < n; i++ {
		var id string
		if err := store.Tx(func(tx *journal.Tx) (err error) {
			id, err = tx.CreateConversation(workspace)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func wantAllHidden(t *testing.T, store *journal.Store, ids []string, hidden bool) {
	t.Helper()
	for _, id := range ids {
		got, err := store.ConversationHidden(id)
		if err != nil || got.Hidden != hidden {
			t.Fatalf("hidden of %s = %+v, %v, want %v", id, got, err, hidden)
		}
	}
}

func strPtr(s string) *string { return &s }

func TestWorkspaceHiddenChangesWorkspaceAtOnce(t *testing.T) {
	h := newHarness(t)
	in := createIn(t, h.Store, strPtr("/w/a"), 3)
	other := createIn(t, h.Store, strPtr("/w/b"), 1)
	none := createIn(t, h.Store, nil, 1)
	if _, err := h.Store.ChangeConversationHidden(in[0], true, nil); err != nil {
		t.Fatal(err)
	}
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	reply, err := c.SetWorkspaceHidden(ctx, strPtr("/w/a"), true)
	if err != nil || reply.Changed != 2 || !reply.Hidden || reply.Workspace == nil || *reply.Workspace != "/w/a" {
		t.Fatalf("hide workspace = %+v, %v", reply, err)
	}
	wantAllHidden(t, h.Store, in, true)
	wantAllHidden(t, h.Store, append(other, none...), false)
	seq := wantNewestSeq(t, h.Store, in)
	reply, err = c.SetWorkspaceHidden(ctx, strPtr("/w/a"), true)
	if err != nil || reply.Changed != 0 {
		t.Fatalf("hide again = %+v, %v", reply, err)
	}
	if got := wantNewestSeq(t, h.Store, in); got != seq {
		t.Fatalf("a row was added: %d != %d", got, seq)
	}

	// Null is the conversations with no workspace and no other.
	reply, err = c.SetWorkspaceHidden(ctx, nil, true)
	if err != nil || reply.Changed != 1 || reply.Workspace != nil {
		t.Fatalf("hide none = %+v, %v", reply, err)
	}
	wantAllHidden(t, h.Store, none, true)
	wantAllHidden(t, h.Store, other, false)
	reply, err = c.SetWorkspaceHidden(ctx, strPtr("/w/nobody"), true)
	if err != nil || reply.Changed != 0 {
		t.Fatalf("unknown workspace = %+v, %v", reply, err)
	}

	// Showing, and a conversation created afterwards is not hidden.
	reply, err = c.SetWorkspaceHidden(ctx, strPtr("/w/a"), false)
	if err != nil || reply.Changed != 3 || reply.Hidden {
		t.Fatalf("show = %+v, %v", reply, err)
	}
	if _, err := c.SetWorkspaceHidden(ctx, strPtr("/w/a"), true); err != nil {
		t.Fatal(err)
	}
	later := createIn(t, h.Store, strPtr("/w/a"), 1)
	wantAllHidden(t, h.Store, later, false)
}

func wantNewestSeq(t *testing.T, store *journal.Store, ids []string) int64 {
	t.Helper()
	var max int64
	for _, id := range ids {
		got, err := store.ConversationHidden(id)
		if err != nil {
			t.Fatal(err)
		}
		max = max64(max, got.Seq)
	}
	return max
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func TestWorkspaceHiddenMembers(t *testing.T) {
	h := newHarness(t)
	ids := createIn(t, h.Store, strPtr("/w/a"), 1)
	none := createIn(t, h.Store, nil, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	for _, body := range []string{
		`{"hidden":true}`, `{"workspace":null}`, `{"workspace":"","hidden":true}`, `{"workspace":7,"hidden":true}`,
		`{"workspace":["/w/a"],"hidden":true}`, `{"workspace":"/w/a"}`,
		`{"workspace":"/w/a","hidden":null}`, `{"workspace":"/w/a","hidden":1}`, `{"workspace":"/w/a","hidden":"true"}`,
		`{"workspace":"/w/a","hidden":[]}`, `{"workspace":"/w/a","hidden":{}}`,
		`{"workspace":"/w/a","workspace":"/w/a","hidden":true}`, `{"workspace":"/w/a","workspace":null,"hidden":true}`,
		`{"workspace":"/w/a","hidden":true,"hidden":true}`,
		`{"Workspace":"/w/a","hidden":true}`,
		// One exact key and one written with an escape are two members.
		`{"workspace":"/w/a","\u0077orkspace":"/w/a","hidden":true}`,
		`{"\u0077orkspace":"/w/a","workspace":"/w/a","hidden":true}`,
		`{"workspace":"/w/a","hidden":true,"\u0068idden":true}`,
		`{"workspace":"/w/a","h\u0069dden":true,"hidden":true}`,
	} {
		r.workspaceRequest(body)
		r.wantRefusal(wire.ErrorCodeBadRequest, "")
	}
	wantAllHidden(t, h.Store, append(ids, none...), false)

	// A key written with an escape is the member; a key of another case is ignored.
	r.workspaceRequest(`{"workspace":"/w/a","hidden":true,"Hidden":false}`)
	r.wantWorkspaceReply(strPtr("/w/a"), true, 1)
	r.workspaceRequest(`{"workspace":null,"hidden":true,"Workspace":"x"}`)
	r.wantWorkspaceReply(nil, true, 1)
	wantAllHidden(t, h.Store, append(ids, none...), true)
	r.workspaceRequest(`{"\u0077orkspace":"/w/a","h\u0069dden":false}`)
	r.wantWorkspaceReply(strPtr("/w/a"), false, 1)
	wantAllHidden(t, h.Store, ids, false)
}

func TestWorkspaceHiddenTextIsExact(t *testing.T) {
	h := newHarness(t)
	fffd := createIn(t, h.Store, strPtr("/tmp/�"), 1)
	spaced := createIn(t, h.Store, strPtr(" /sp "), 1)
	plain := createIn(t, h.Store, strPtr("/sp"), 1)
	control := createIn(t, h.Store, strPtr("/c\x01d"), 1)
	emoji := createIn(t, h.Store, strPtr("/e\U0001F600"), 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	// Half a surrogate pair is refused, and not repaired into U+FFFD.
	for _, body := range []string{
		`{"workspace":"/tmp/\ud800","hidden":true}`,
		`{"workspace":"/tmp/\udc00","hidden":true}`,
		`{"workspace":"/tmp/\ud800x","hidden":true}`,
		`{"workspace":"/tmp/\ud800A","hidden":true}`,
		// A bad workspace is refused before a bad hidden.
		`{"workspace":"/tmp/\ud800","hidden":7}`,
	} {
		r.workspaceRequest(body)
		r.wantRefusal(wire.ErrorCodeBadRequest, "")
	}
	// Bytes that are not UTF-8 inside an otherwise accepted frame.
	r.workspaceRequest("{\"workspace\":\"/tmp/\xff\",\"hidden\":true}")
	r.wantRefusal(wire.ErrorCodeBadRequest, "")
	wantAllHidden(t, h.Store, append(fffd, plain...), false)

	r.workspaceRequest(`{"workspace":"/tmp/�","hidden":true}`)
	r.wantWorkspaceReply(strPtr("/tmp/�"), true, 1)
	r.workspaceRequest("{\"workspace\":\"/tmp/�\",\"hidden\":false}")
	r.wantWorkspaceReply(strPtr("/tmp/�"), false, 1)

	r.workspaceRequest(`{"workspace":"/sp","hidden":true}`)
	r.wantWorkspaceReply(strPtr("/sp"), true, 1)
	wantAllHidden(t, h.Store, spaced, false)
	r.workspaceRequest(`{"workspace":" /sp ","hidden":true}`)
	r.wantWorkspaceReply(strPtr(" /sp "), true, 1)

	r.workspaceRequest(`{"workspace":"/c\u0001d","hidden":true}`)
	r.wantWorkspaceReply(strPtr("/c\x01d"), true, 1)
	wantAllHidden(t, h.Store, control, true)

	r.workspaceRequest(`{"workspace":"/e😀","hidden":true}`)
	r.wantWorkspaceReply(strPtr("/e\U0001F600"), true, 1)
	wantAllHidden(t, h.Store, emoji, true)
	// The same text as an escaped surrogate pair is matched.
	r.workspaceRequest(`{"workspace":"/e\ud83d\ude00","hidden":false}`)
	r.wantWorkspaceReply(strPtr("/e\U0001F600"), false, 1)
	wantAllHidden(t, h.Store, emoji, false)
	// U+FFFD written as an escape is an ordinary character.
	r.workspaceRequest(`{"workspace":"/tmp/\ufffd","hidden":true}`)
	r.wantWorkspaceReply(strPtr("/tmp/\uFFFD"), true, 1)
	wantAllHidden(t, h.Store, fffd, true)
}

func TestWorkspaceHiddenOrderOfRefusals(t *testing.T) {
	h := newHarness(t)
	ids := createIn(t, h.Store, strPtr("/w/a"), 1)
	s := serve(t, stoppingEngine{h.Engine}, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	// Two workspace members of the exact key while stopping: stopping.
	r.workspaceRequest(`{"workspace":"/w/a","workspace":"/w/a","hidden":true}`)
	r.wantRefusal(wire.ErrorCodeStopping, "")
	// Stopping before a bad workspace and a bad hidden.
	for _, body := range []string{`{"workspace":"","hidden":true}`, `{"workspace":"/w/a","hidden":3}`, `{"workspace":"/w/a","hidden":true}`, `{"workspace":"/\ud800","hidden":3}`} {
		r.workspaceRequest(body)
		r.wantRefusal(wire.ErrorCodeStopping, "")
	}
	// No request id against stopping.
	r.sendRaw("", wire.RequestWorkspaceHidden, `{"workspace":"/w/a","hidden":true}`)
	f := r.read()
	var e wire.Error
	if f.Type != "error" || f.ID != "" || json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
		t.Fatalf("frame = %+v %s, want bad_request naming no request", f, f.Body)
	}
	wantAllHidden(t, h.Store, ids, false)

	// Not stopping: a bad workspace before a bad hidden.
	s2 := serve(t, h.Engine, h.Store, h.Hub)
	r2 := s2.raw()
	r2.hello()
	r2.workspaceRequest(`{"workspace":"","hidden":3}`)
	r2.wantRefusal(wire.ErrorCodeBadRequest, "")
}

func TestWorkspaceHiddenReplyFrameBound(t *testing.T) {
	h := newHarness(t)
	ids := createIn(t, h.Store, strPtr("/w/a"), 2)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	ws := strPtr("/w/a")
	body := `{"workspace":"/w/a","hidden":true}`
	sizeOf := func(changed int) func(string) int {
		return func(rid string) int {
			return replyLen(t, rid, wire.WorkspaceHiddenReply{Workspace: ws, Hidden: true, Changed: changed})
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
	over := idForReplyLen(t, wire.MaxFrameBytes+1, sizeOf(2))
	r.sendRaw(quoteID(over), wire.RequestWorkspaceHidden, body)
	wantFrame(over)
	wantAllHidden(t, h.Store, ids, false)

	exact := idForReplyLen(t, wire.MaxFrameBytes, sizeOf(2))
	r.sendRaw(quoteID(exact), wire.RequestWorkspaceHidden, body)
	if f := r.read(); f.Type != "reply" || f.ID != exact {
		t.Fatalf("frame = %s, want the reply", f.Type)
	}
	wantAllHidden(t, h.Store, ids, true)

	// A request that would store nothing is sized the same.
	overNoop := idForReplyLen(t, wire.MaxFrameBytes+1, sizeOf(0))
	r.sendRaw(quoteID(overNoop), wire.RequestWorkspaceHidden, body)
	wantFrame(overNoop)

	// A bad hidden is judged before the reply's size: bad_request, not frame.
	badHidden := `{"workspace":"/w/a","hidden":3}`
	r.sendRaw(quoteID(over), wire.RequestWorkspaceHidden, badHidden)
	if f := r.read(); f.Type != "error" || f.ID != over {
		t.Fatalf("frame = %s, want an error for the request", f.Type)
	} else {
		var e wire.Error
		if json.Unmarshal(f.Body, &e) != nil || e.Code != wire.ErrorCodeBadRequest {
			t.Fatalf("code = %q, want bad_request", e.Code)
		}
	}
	wantAllHidden(t, h.Store, ids, true)

	// Neither the reply nor the frame error fits: closed, nothing stored.
	neither := idForReplyLen(t, wire.MaxFrameBytes+1, func(rid string) int { return errorLen(t, rid) })
	unbody := `{"workspace":"/w/a","hidden":false}`
	r.sendRaw(quoteID(neither), wire.RequestWorkspaceHidden, unbody)
	r.wantClosed()
	wantAllHidden(t, h.Store, ids, true)
}

func TestWorkspaceHiddenLongWorkspaceEchoed(t *testing.T) {
	h := newHarness(t)
	long := "/w/" + strings.Repeat("x", 1000)
	ids := createIn(t, h.Store, &long, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	reply, err := s.dial().SetWorkspaceHidden(ctxT(t), &long, true)
	if err != nil || reply.Changed != 1 || *reply.Workspace != long {
		t.Fatalf("reply = %+v, %v", reply, err)
	}
	wantAllHidden(t, h.Store, ids, true)
}

func TestWorkspaceHiddenClientRefusesInvalidUTF8(t *testing.T) {
	h := newHarness(t)
	ids := createIn(t, h.Store, strPtr("/tmp/�"), 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	if _, err := c.SetWorkspaceHidden(ctxT(t), strPtr("/tmp/\xff"), true); err == nil {
		t.Fatal("invalid UTF-8 was sent")
	}
	wantAllHidden(t, h.Store, ids, false)
	// The connection is still usable.
	if reply, err := c.SetWorkspaceHidden(ctxT(t), strPtr("/tmp/�"), true); err != nil || reply.Changed != 1 {
		t.Fatalf("reply = %+v, %v", reply, err)
	}
}

func TestWorkspaceHiddenLaterConversationIsNotHidden(t *testing.T) {
	h := newHarness(t)
	createIn(t, h.Store, strPtr("/w/a"), 1)
	adopter := createIn(t, h.Store, nil, 1)
	s := serve(t, h.Engine, h.Store, h.Hub)
	if _, err := s.dial().SetWorkspaceHidden(ctxT(t), strPtr("/w/a"), true); err != nil {
		t.Fatal(err)
	}
	// A conversation with no workspace adopts /w/a after the hide.
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.AdoptConversation(&adopter[0], "/w/a")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	wantAllHidden(t, h.Store, adopter, false)
}

// v22 section 6, "A workspace at once": a workspace_hidden and a
// conversation_hidden for one of its conversations, sent at once over the
// socket in either order, leave the state the later transaction set and no
// conversation half changed.
func TestWorkspaceHiddenAndConversationHiddenAtOnceOverTheSocket(t *testing.T) {
	// The conversation_hidden is held after its read, the workspace_hidden
	// goes through, then the held change is let through: it is the later
	// transaction and shows only its conversation.
	t.Run("workspace_hidden first", func(t *testing.T) {
		h := newHarness(t)
		ids := createIn(t, h.Store, strPtr("/w/a"), 3)
		if _, err := h.Store.ChangeConversationHidden(ids[0], true, nil); err != nil {
			t.Fatal(err)
		}
		read, release := make(chan string, 1), make(chan struct{})
		s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) {
			o.AfterHiddenRead = func(id string) {
				read <- id
				<-release
			}
		})
		r := s.raw()
		r.hello()
		r.sendRaw(`"c"`, wire.RequestConversationHidden, `{"id":`+jsonString(ids[0])+`,"hidden":false}`)
		<-read
		r.sendRaw(`"w"`, wire.RequestWorkspaceHidden, `{"workspace":"/w/a","hidden":true}`)
		if f := r.read(); f.Type != "reply" || f.ID != "w" {
			t.Fatalf("frame = %s %s, want the workspace reply", f.Type, f.Body)
		}
		close(release)
		if f := r.read(); f.Type != "reply" || f.ID != "c" {
			t.Fatalf("frame = %s %s, want the conversation reply", f.Type, f.Body)
		}
		wantAllHidden(t, h.Store, ids[:1], false)
		wantAllHidden(t, h.Store, ids[1:], true)
	})
	// The workspace_hidden is held after its checks, the conversation_hidden
	// goes through, then the held change is let through: the workspace change
	// is the later transaction and every conversation is hidden.
	t.Run("conversation_hidden first", func(t *testing.T) {
		h := newHarness(t)
		ids := createIn(t, h.Store, strPtr("/w/a"), 3)
		if _, err := h.Store.ChangeConversationHidden(ids[0], true, nil); err != nil {
			t.Fatal(err)
		}
		checked, release := make(chan string, 1), make(chan struct{})
		s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) {
			o.AfterWorkspaceHiddenChecks = func(id string) {
				checked <- id
				<-release
			}
		})
		r := s.raw()
		r.hello()
		r.sendRaw(`"w"`, wire.RequestWorkspaceHidden, `{"workspace":"/w/a","hidden":true}`)
		<-checked
		r.sendRaw(`"c"`, wire.RequestConversationHidden, `{"id":`+jsonString(ids[0])+`,"hidden":false}`)
		if f := r.read(); f.Type != "reply" || f.ID != "c" {
			t.Fatalf("frame = %s %s, want the conversation reply", f.Type, f.Body)
		}
		close(release)
		if f := r.read(); f.Type != "reply" || f.ID != "w" {
			t.Fatalf("frame = %s %s, want the workspace reply", f.Type, f.Body)
		}
		wantAllHidden(t, h.Store, ids, true)
	})
}

// v22 section 6: a workspace that is a lone surrogate, while the engine is
// stopping, is refused stopping and nothing changes.
func TestWorkspaceHiddenLoneSurrogateWhileStopping(t *testing.T) {
	h := newHarness(t)
	ids := createIn(t, h.Store, strPtr("/tmp/�"), 1)
	s := serve(t, stoppingEngine{h.Engine}, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	r.workspaceRequest(`{"workspace":"/tmp/\ud800","hidden":true}`)
	r.wantRefusal(wire.ErrorCodeStopping, "")
	wantAllHidden(t, h.Store, ids, false)
}

// v22 section 6: a workspace_hidden that would store nothing, whose reply
// exactly fits, is answered with changed 0 and stores nothing.
func TestWorkspaceHiddenNoChangeReplyThatExactlyFits(t *testing.T) {
	h := newHarness(t)
	ids := createIn(t, h.Store, strPtr("/w/a"), 2)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()
	body := `{"workspace":"/w/a","hidden":false}`
	exact := idForReplyLen(t, wire.MaxFrameBytes, func(rid string) int {
		return replyLen(t, rid, wire.WorkspaceHiddenReply{Workspace: strPtr("/w/a"), Hidden: false, Changed: 0})
	})
	r.sendRaw(quoteID(exact), wire.RequestWorkspaceHidden, body)
	f := r.read()
	var got wire.WorkspaceHiddenReply
	if f.Type != "reply" || f.ID != exact || json.Unmarshal(f.Body, &got) != nil || got.Changed != 0 || got.Hidden {
		t.Fatalf("frame = %s %.80s, want the reply with changed 0", f.Type, f.Body)
	}
	wantAllHidden(t, h.Store, ids, false)
	if seq := wantNewestSeq(t, h.Store, ids); seq != 0 {
		t.Fatalf("a row was stored: seq %d", seq)
	}
}
