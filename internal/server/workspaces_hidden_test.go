package server_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

func hide(t *testing.T, h *enginetest.Harness, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := h.Store.ChangeConversationHidden(id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func wantBadRequestWorkspaces(t *testing.T, r *rawConn, body string) {
	t.Helper()
	r.sendRaw(`"b"`, wire.RequestWorkspaces, body)
	r.wantError(wire.ErrorCodeBadRequest)
}

// v22 section 6, "Members": include_hidden on workspaces is the member found
// from the request's own bytes.
func TestWorkspacesIncludeHiddenMemberIsFoundFromTheBytes(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	hide(t, h, wsConversation(t, h, strp("/a")))
	wsConversation(t, h, strp("/b"))
	r := s.raw()
	r.hello()

	for _, body := range []string{`{}`, `{"include_hidden":false}`, `{"Include_Hidden":true}`, `{"INCLUDE_HIDDEN":true}`} {
		got := decodeWorkspaces(t, rawWorkspaces(r, "d", body))
		wantNames(t, got.Items, "/b")
		if got.Items[0].HiddenConversations != nil {
			t.Fatalf("%s: a default item carries hidden_conversations", body)
		}
	}
	for _, body := range []string{`{"include_hidden":true}`, `{"i\u006eclude_hidden":true}`, `{"\u0069nclude_hidden":true}`, `{"include_hidden":true,"limit":10}`} {
		got := decodeWorkspaces(t, rawWorkspaces(r, "i", body))
		wantNames(t, got.Items, "/a", "/b")
	}
	for _, body := range []string{
		`{"include_hidden":true,"include_hidden":false}`,
		`{"include_hidden":true,"include_hidden":true}`, `{"include_hidden":false,"include_hidden":true}`,
		`{"include_hidden":true,"i\u006eclude_hidden":true}`, `{"i\u006eclude_hidden":false,"include_hidden":true}`,
		`{"i\u006eclude_hidden":true,"\u0069nclude_hidden":true}`,
		`{"include_hidden":null}`, `{"include_hidden":1}`, `{"include_hidden":"true"}`,
		`{"include_hidden":[]}`, `{"include_hidden":{}}`,
	} {
		wantBadRequestWorkspaces(t, r, body)
	}
}

// v22 section 6, "The lists": default workspaces.
func TestWorkspacesDefaultListingCountsOnlyConversationsNotHidden(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	allHidden := wsConversation(t, h, strp("/all-hidden"))
	hide(t, h, allHidden)
	wsTurn(t, h, allHidden, "2026-03-01T10:00:00Z", false)

	shown := wsConversation(t, h, strp("/some"))
	hiddenOne := wsConversation(t, h, strp("/some"))
	wsTurn(t, h, shown, "2026-03-01T09:00:00Z", false)
	wsTurn(t, h, hiddenOne, "2026-03-01T11:00:00Z", true)
	hide(t, h, hiddenOne)

	reply, err := c.Workspaces(ctxT(t), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, reply.Items, "/some")
	it := reply.Items[0]
	if it.Conversations != 1 || it.Running || it.LastSubmittedAt == nil || *it.LastSubmittedAt != "2026-03-01T09:00:00Z" {
		t.Fatalf("item = %+v, want one conversation, not running, last submitted 09:00", it)
	}
	if it.HiddenConversations != nil {
		t.Fatal("a default item carries hidden_conversations")
	}
}

// v22 section 6, "The lists": inclusive workspaces.
func TestWorkspacesInclusiveListingCountsEveryConversation(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	allHidden := wsConversation(t, h, strp("/all-hidden"))
	hide(t, h, allHidden)
	shown := wsConversation(t, h, strp("/some"))
	hiddenOne := wsConversation(t, h, strp("/some"))
	wsTurn(t, h, shown, "2026-03-01T09:00:00Z", false)
	wsTurn(t, h, hiddenOne, "2026-03-01T11:00:00Z", true)
	hide(t, h, hiddenOne)
	wsConversation(t, h, nil)

	reply, err := c.Workspaces(ctxT(t), "", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, reply.Items, "<null>", "/all-hidden", "/some")
	for i, want := range []struct {
		count, hidden int
		running       bool
	}{{1, 0, false}, {1, 1, false}, {2, 1, true}} {
		it := reply.Items[i]
		if it.Conversations != want.count || it.HiddenConversations == nil || *it.HiddenConversations != want.hidden || it.Running != want.running {
			t.Errorf("%s = %+v, want %d conversations, %d hidden, running %v", wsName(it), it, want.count, want.hidden, want.running)
		}
	}
	if got := *reply.Items[2].LastSubmittedAt; got != "2026-03-01T11:00:00Z" {
		t.Errorf("last_submitted_at = %s, want the hidden conversation's turn counted", got)
	}
}

// v22 section 3, "Cursors": a cursor belongs to its kind.
func TestWorkspacesCursorBelongsToItsKind(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	for _, ws := range []string{"/a", "/b", "/c"} {
		wsConversation(t, h, strp(ws))
	}
	def, err := c.Workspaces(ctxT(t), "", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	inc, err := c.Workspaces(ctxT(t), "", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Workspaces(ctxT(t), *def.NextCursor, 1, true); err == nil {
		t.Fatal("a default cursor sent inclusive was accepted")
	} else {
		wantCode(t, err, wire.ErrorCodeBadRequest)
	}
	_, err = c.Workspaces(ctxT(t), *inc.NextCursor, 1, false)
	wantCode(t, err, wire.ErrorCodeBadRequest)

	// Each continues in its own kind; a cursor from before v22 is a default one.
	rest, err := c.Workspaces(ctxT(t), *inc.NextCursor, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, rest.Items, "/b", "/c")
	rest, err = c.Workspaces(ctxT(t), workspaceCursorFor("/a"), 10, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, rest.Items, "/b", "/c")
	if *def.NextCursor != workspaceCursorFor("/a") {
		t.Fatalf("default cursor = %q, want the form from before v22", *def.NextCursor)
	}
}

// v22 section 6, "The lists": between two pages of a default workspaces, the
// workspace behind the cursor and the one ahead each become an item again by
// a submit.
func TestWorkspacesDefaultBetweenPages(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	conv := map[string]string{}
	for _, ws := range []string{"/a", "/b", "/c", "/d", "/e"} {
		conv[ws] = wsConversation(t, h, strp(ws))
	}
	hide(t, h, conv["/a"], conv["/e"]) // /a behind the cursor, /e ahead: not items
	first, err := c.Workspaces(ctxT(t), "", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, first.Items, "/b")

	hide(t, h, conv["/b"]) // the workspace the cursor names ceases to be an item
	hide(t, h, conv["/d"]) // one ahead ceases to be one
	withTurn(t, h, c, conv["/a"], "show-a")
	withTurn(t, h, c, conv["/e"], "show-e")

	rest, err := c.Workspaces(ctxT(t), *first.NextCursor, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, rest.Items, "/c", "/e")
}

// v22 section 6, "A workspace at once", last line: a conversation created in
// the workspace after the request, and one that adopts it after, is not
// hidden, and the default workspaces lists the workspace with a count of one.
func TestWorkspacesListsWorkspaceForConversationCreatedAfterHiding(t *testing.T) {
	setup := func(t *testing.T) (*enginetest.Harness, *client.Client) {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		c := s.dial()
		hide(t, h, wsConversation(t, h, strp("/w")))
		if _, err := h.Store.ChangeWorkspaceHidden(strp("/w"), true, nil); err != nil {
			t.Fatal(err)
		}
		reply, err := c.Workspaces(ctxT(t), "", 0, false)
		if err != nil || len(reply.Items) != 0 {
			t.Fatalf("items = %v, err %v, want none", reply.Items, err)
		}
		return h, c
	}
	wantOneNotHidden := func(t *testing.T, c *client.Client, conv string) {
		t.Helper()
		got, err := c.ConversationHidden(ctxT(t), conv)
		if err != nil || got.Hidden {
			t.Fatalf("conversation_hidden = %+v, %v; want not hidden", got, err)
		}
		reply, err := c.Workspaces(ctxT(t), "", 0, false)
		if err != nil {
			t.Fatal(err)
		}
		wantNames(t, reply.Items, "/w")
		if reply.Items[0].Conversations != 1 {
			t.Fatalf("conversations = %d, want 1", reply.Items[0].Conversations)
		}
	}
	t.Run("created in it", func(t *testing.T) {
		h, c := setup(t)
		wantOneNotHidden(t, c, wsConversation(t, h, strp("/w")))
	})
	t.Run("adopts it", func(t *testing.T) {
		h, c := setup(t)
		adopter := wsConversation(t, h, nil)
		wsAdopt(t, h, adopter, "/w")
		wantOneNotHidden(t, c, adopter)
	})
}

// padWorkspaces creates one conversation in each of n workspaces, all short
// but the last, whose name is padded so that the default reply holding all of
// them is exactly wire.MaxFrameBytes.
func padWorkspaces(t *testing.T, n int) (*client.Client, *serving) {
	t.Helper()
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	for i := 0; i < n; i++ {
		wsConversation(t, h, strp("/"+string(rune('a'+i))))
	}
	s.resetFrames()
	if _, err := c.Workspaces(ctxT(t), "", 0, false); err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("y", wire.MaxFrameBytes-int(s.maxFrame()))
	if _, err := h.DB.Conn().Exec(`UPDATE conversations SET workspace = workspace || ? WHERE workspace = ?`,
		pad, "/"+string(rune('a'+n-1))); err != nil {
		t.Fatal(err)
	}
	return c, s
}

// v22 section 6, "The lists": the added member can shorten a page by one item,
// and where no run fits, the reply is frame.
func TestWorkspacesInclusiveMemberShortensAPageAndCanMakeFrame(t *testing.T) {
	c, s := padWorkspaces(t, 2)
	s.resetFrames()
	def, err := c.Workspaces(ctxT(t), "", 10, false)
	if err != nil || len(def.Items) != 2 || def.NextCursor != nil || s.maxFrame() != int64(wire.MaxFrameBytes) {
		t.Fatalf("default: %d items, err %v, frame %d", len(def.Items), err, s.maxFrame())
	}
	inc, err := c.Workspaces(ctxT(t), "", 10, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(inc.Items) != 1 || inc.NextCursor == nil {
		t.Fatalf("inclusive page = %d items, cursor %v; want one item and a cursor", len(inc.Items), inc.NextCursor)
	}
	if inc.Items[0].HiddenConversations == nil {
		t.Fatal("an inclusive item lacks hidden_conversations")
	}

	one, _ := padWorkspaces(t, 1)
	if reply, err := one.Workspaces(ctxT(t), "", 10, false); err != nil || len(reply.Items) != 1 {
		t.Fatalf("default: %v, %v", reply, err)
	}
	_, err = one.Workspaces(ctxT(t), "", 10, true)
	wantCode(t, err, wire.ErrorCodeFrame)
}

// v22 section 6, "The lists": inclusive workspaces, at a position where the
// first item with its cursor does not fit and a longer run does, the longer
// run is returned.
func TestWorkspacesInclusiveLongerRunFitsWhereShorterDoesNot(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	long := "/a" + strings.Repeat("x", 650_000)
	wsConversation(t, h, &long)
	hide(t, h, wsConversation(t, h, strp("/b")))

	reply, err := c.Workspaces(ctxT(t), "", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Items) != 2 || reply.NextCursor != nil || *reply.Items[0].Workspace != long {
		t.Fatalf("page = %d items, cursor %v", len(reply.Items), reply.NextCursor)
	}
	for _, it := range reply.Items {
		if it.HiddenConversations == nil {
			t.Fatal("an inclusive item lacks hidden_conversations")
		}
	}
	third := "/c" + strings.Repeat("x", 650_000)
	wsConversation(t, h, &third)
	reply, err = c.Workspaces(ctxT(t), "", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Items) != 2 || reply.NextCursor == nil {
		t.Fatalf("page = %d items, cursor %v", len(reply.Items), reply.NextCursor)
	}
	rest, err := c.Workspaces(ctxT(t), *reply.NextCursor, 0, true)
	if err != nil || len(rest.Items) != 1 || *rest.Items[0].Workspace != third || rest.NextCursor != nil {
		t.Fatalf("next page = %+v, %v", rest, err)
	}
}
