package server_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/wire"
)

func strp(s string) *string { return &s }

// wsConversation creates a conversation in workspace ws (nil: none).
func wsConversation(t *testing.T, h *enginetest.Harness, ws *string) string {
	t.Helper()
	var id string
	err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		id, err = tx.CreateConversation(ws)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// wsTurn writes a turn of the conversation whose submission time is the text
// at, open or ended, and returns its id.
func wsTurn(t *testing.T, h *enginetest.Harness, conv, at string, open bool) string {
	t.Helper()
	var turn string
	err := h.Store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		if turn, err = tx.CreateTurnWithConversation(run, "solo", nil, conv); err != nil {
			return err
		}
		if !open {
			return tx.EndTurn(turn, engine.StateIncomplete, "cancelled")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Conn().Exec(`UPDATE turns SET submitted_at = ? WHERE id = ?`, at, turn); err != nil {
		t.Fatal(err)
	}
	return turn
}

func wsAdopt(t *testing.T, h *enginetest.Harness, conv, dir string) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.AdoptConversation(&conv, dir)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func wsName(it wire.WorkspaceItem) string {
	if it.Workspace == nil {
		return "<null>"
	}
	return *it.Workspace
}

func wsNames(items []wire.WorkspaceItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = wsName(it)
	}
	return out
}

func wantNames(t *testing.T, items []wire.WorkspaceItem, want ...string) {
	t.Helper()
	got := wsNames(items)
	if strings.Join(got, "|") != strings.Join(want, "|") || len(got) != len(want) {
		t.Fatalf("workspaces = %q, want %q", got, want)
	}
}

func wsTimeText(it wire.WorkspaceItem) string {
	if it.LastSubmittedAt == nil {
		return "<null>"
	}
	return *it.LastSubmittedAt
}

// listAllWorkspaces follows next_cursor to the end and returns every page.
func listAllWorkspaces(t *testing.T, c *client.Client, limit int) [][]wire.WorkspaceItem {
	t.Helper()
	var pages [][]wire.WorkspaceItem
	cursor := ""
	for i := 0; ; i++ {
		if i > 50 {
			t.Fatal("paging does not terminate")
		}
		reply, err := c.Workspaces(ctxT(t), cursor, limit, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(reply.Items) == 0 {
			t.Fatalf("an empty page, cursor %v", reply.NextCursor)
		}
		pages = append(pages, reply.Items)
		if reply.NextCursor == nil {
			return pages
		}
		cursor = *reply.NextCursor
	}
}

func flattenPages(pages [][]wire.WorkspaceItem) []wire.WorkspaceItem {
	var all []wire.WorkspaceItem
	for _, p := range pages {
		all = append(all, p...)
	}
	return all
}

func byName(t *testing.T, items []wire.WorkspaceItem, name string) wire.WorkspaceItem {
	t.Helper()
	for _, it := range items {
		if wsName(it) == name {
			return it
		}
	}
	t.Fatalf("no workspace %q in %q", name, wsNames(items))
	return wire.WorkspaceItem{}
}

func TestWorkspacesCountsAndRunning(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	wsConversation(t, h, nil)
	wsConversation(t, h, nil)
	a := wsConversation(t, h, strp("/a"))
	b := wsConversation(t, h, strp("/b"))
	c1 := wsConversation(t, h, strp("/c"))
	c2 := wsConversation(t, h, strp("/c"))
	wsTurn(t, h, a, "2026-03-01T10:00:00Z", false)
	wsTurn(t, h, b, "2026-03-01T10:00:01Z", true)
	wsTurn(t, h, c1, "2026-03-01T10:00:02Z", true)
	wsTurn(t, h, c2, "2026-03-01T10:00:03Z", true)

	reply, err := c.Workspaces(ctxT(t), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if reply.NextCursor != nil {
		t.Fatalf("next_cursor = %v", *reply.NextCursor)
	}
	wantNames(t, reply.Items, "<null>", "/a", "/b", "/c")
	for i, want := range []struct {
		count   int
		running bool
	}{{2, false}, {1, false}, {1, true}, {2, true}} {
		if it := reply.Items[i]; it.Conversations != want.count || it.Running != want.running {
			t.Errorf("%s = %d conversations, running %v; want %d, %v", wsName(it), it.Conversations, it.Running, want.count, want.running)
		}
	}
	if reply.Items[0].LastSubmittedAt != nil {
		t.Errorf("the null entry has no turn: last_submitted_at = %q", *reply.Items[0].LastSubmittedAt)
	}
}

func TestWorkspacesLastSubmittedIsLatestByTime(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	// Written later with an earlier time.
	early := wsConversation(t, h, strp("/written-later-timed-earlier"))
	wsTurn(t, h, early, "2026-03-01T10:00:09Z", false)
	wsTurn(t, h, early, "2026-03-01T10:00:01Z", false)
	// The same second, /z later than /a within it.
	wsTurn(t, h, wsConversation(t, h, strp("/a")), "2026-03-01T11:00:00.1Z", false)
	wsTurn(t, h, wsConversation(t, h, strp("/z")), "2026-03-01T11:00:00.25Z", false)
	// A whole second and a fraction after it in that second: the text with no
	// fraction sorts after the other as text, and is the earlier.
	whole := wsConversation(t, h, strp("/whole-and-fraction"))
	wsTurn(t, h, whole, "2026-03-01T12:00:00.5Z", false)
	wsTurn(t, h, whole, "2026-03-01T12:00:00Z", false)
	// A fraction that ends in zeros, between two neighbours.
	wsTurn(t, h, wsConversation(t, h, strp("/zeros-before")), "2026-03-01T13:00:00.2Z", false)
	wsTurn(t, h, wsConversation(t, h, strp("/zeros")), "2026-03-01T13:00:00.250000Z", false)
	wsTurn(t, h, wsConversation(t, h, strp("/zeros-after")), "2026-03-01T13:00:00.3Z", false)
	// An instant recorded with an offset is reported in UTC.
	wsTurn(t, h, wsConversation(t, h, strp("/offset")), "2026-03-01T16:00:00+02:00", false)
	// Conversations with no turn.
	wsConversation(t, h, strp("/no-turn"))

	reply, err := c.Workspaces(ctxT(t), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"/written-later-timed-earlier": "2026-03-01T10:00:09Z",
		"/a":                           "2026-03-01T11:00:00.1Z",
		"/z":                           "2026-03-01T11:00:00.25Z",
		"/whole-and-fraction":          "2026-03-01T12:00:00.5Z",
		"/zeros-before":                "2026-03-01T13:00:00.2Z",
		"/zeros":                       "2026-03-01T13:00:00.250000Z",
		"/zeros-after":                 "2026-03-01T13:00:00.3Z",
		"/offset":                      "2026-03-01T14:00:00Z",
		"/no-turn":                     "<null>",
	} {
		if got := wsTimeText(byName(t, reply.Items, name)); got != want {
			t.Errorf("%s: last_submitted_at = %s, want %s", name, got, want)
		}
	}
	// The fraction that ends in zeros stands for exactly the recorded instant
	// and orders between its neighbours.
	parse := func(name string) time.Time {
		t.Helper()
		it := byName(t, reply.Items, name)
		if it.LastSubmittedAt == nil {
			t.Fatalf("%s has no time", name)
		}
		at, err := time.Parse(time.RFC3339Nano, *it.LastSubmittedAt)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return at
	}
	zeros := parse("/zeros")
	if want := time.Date(2026, 3, 1, 13, 0, 0, 250_000_000, time.UTC); !zeros.Equal(want) {
		t.Errorf("/zeros = %v, want the instant %v", zeros, want)
	}
	if !parse("/zeros-before").Before(zeros) || !zeros.Before(parse("/zeros-after")) {
		t.Errorf("/zeros does not order between its neighbours")
	}
	if !strings.HasSuffix(*byName(t, reply.Items, "/zeros").LastSubmittedAt, "Z") {
		t.Errorf("/zeros is not in UTC: %s", *byName(t, reply.Items, "/zeros").LastSubmittedAt)
	}
}

func TestWorkspacesAdoption(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()

	first := wsConversation(t, h, nil)
	second := wsConversation(t, h, nil)
	existing := t.TempDir()
	wsConversation(t, h, strp(existing))
	fresh := t.TempDir()

	list := func() []wire.WorkspaceItem {
		t.Helper()
		reply, err := c.Workspaces(ctxT(t), "", 0, false)
		if err != nil {
			t.Fatal(err)
		}
		return reply.Items
	}
	submit := func(id, conv, dir string) {
		t.Helper()
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: "hi", Workspace: dir, ConversationID: &conv})
		if err != nil {
			t.Fatal(err)
		}
		waitTerminal(t, h, reply.TurnID)
	}
	count := func(items []wire.WorkspaceItem, dir string) int {
		t.Helper()
		return byName(t, items, dir).Conversations
	}
	items := list()
	if len(items) != 2 || items[0].Workspace != nil || items[0].Conversations != 2 {
		t.Fatalf("before adoption: %+v", items)
	}

	submit("adopt-1", first, fresh)
	items = list()
	if len(items) != 3 || items[0].Workspace != nil || items[0].Conversations != 1 {
		t.Fatalf("after one adoption the null entry should count 1: %+v", items)
	}
	if got := count(items, fresh); got != 1 {
		t.Fatalf("%s counts %d, want 1", fresh, got)
	}

	submit("adopt-2", second, existing)
	items = list()
	if len(items) != 2 || items[0].Workspace == nil {
		t.Fatalf("the null entry should be gone: %+v", items)
	}
	if got := count(items, existing); got != 2 {
		t.Fatalf("%s counts %d, want 2", existing, got)
	}
}

func TestWorkspaceWhoseDirectoryIsRemovedIsStillListed(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	dir := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "gone-1", Input: "hi", Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	got, err := c.Workspaces(ctxT(t), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, got.Items, dir)
	if got.Items[0].Conversations != 1 {
		t.Errorf("%s counts %d, want 1", dir, got.Items[0].Conversations)
	}
}

func TestWorkspacesAreByteForByte(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	wsConversation(t, h, strp("/a"))
	wsConversation(t, h, strp("/a/"))
	wsConversation(t, h, strp("/a/"))
	wsConversation(t, h, strp("/B"))
	wsConversation(t, h, strp("/é"))
	wsConversation(t, h, strp("/z"))
	wsConversation(t, h, strp("/does/not/exist/any/more"))

	reply, err := c.Workspaces(ctxT(t), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, reply.Items, "/B", "/a", "/a/", "/does/not/exist/any/more", "/z", "/é")
	if got := byName(t, reply.Items, "/a/").Conversations; got != 2 {
		t.Errorf("/a/ counts %d, want 2", got)
	}
	if got := byName(t, reply.Items, "/a").Conversations; got != 1 {
		t.Errorf("/a counts %d, want 1", got)
	}
}

func TestWorkspacesPagesByLimit(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	wsConversation(t, h, nil)
	want := []string{"<null>", "/B", "/a", "/b", "/b/", "/c", "/d", "/é"}
	for _, w := range want[1:] {
		wsConversation(t, h, strp(w))
	}
	for _, limit := range []int{1, 2, 3, 100} {
		got := wsNames(flattenPages(listAllWorkspaces(t, c, limit)))
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("limit %d: workspaces = %q, want %q", limit, got, want)
		}
	}
	pages := listAllWorkspaces(t, c, 3)
	if len(pages) != 3 || len(pages[0]) != 3 || len(pages[2]) != 2 {
		t.Errorf("limit 3 made %d pages", len(pages))
	}
}

func TestWorkspacesNullEntryGoneBetweenPages(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	only := wsConversation(t, h, nil)
	wsConversation(t, h, strp("/b"))
	wsConversation(t, h, strp("/c"))

	first, err := c.Workspaces(ctxT(t), "", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, first.Items, "<null>")
	if first.NextCursor == nil {
		t.Fatal("no cursor after the null entry")
	}
	second, err := c.Workspaces(ctxT(t), *first.NextCursor, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, second.Items, "/b")

	// The null entry is gone; the same cursor still leads to the same place.
	wsAdopt(t, h, only, "/a")
	again, err := c.Workspaces(ctxT(t), *first.NextCursor, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, again.Items, "/a")
	if again.NextCursor == nil {
		t.Fatal("no cursor")
	}
	// The cursor of a workspace that lost its last conversation continues from
	// its place.
	wsAdopt(t, h, wsConversation(t, h, nil), "/zzz")
	next, err := c.Workspaces(ctxT(t), *second.NextCursor, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, next.Items, "/c", "/zzz")
}

func TestWorkspacesMalformedCursor(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	wsConversation(t, h, strp("/a"))
	for _, cursor := range []string{"x", "n ", "nn", "w*", "wA", "w=", "0,1,abc", " "} {
		_, err := c.Workspaces(ctxT(t), cursor, 10, false)
		if err == nil {
			t.Errorf("cursor %q: no error", cursor)
			continue
		}
		wantCode(t, err, wire.ErrorCodeBadRequest)
	}
}

// frameLine is the bytes of a request as rawConn.sendRaw writes it.
func frameLine(id, typ, body string) int {
	return len(fmt.Sprintf(`{"v":%d,"id":%s,"type":%q,"body":%s}`+"\n", wire.ProtocolVersion, jsonString(id), typ, body))
}

// longestID is the id of the most bytes for which the request still fits.
func longestID(typ, body string) string {
	n := wire.MaxFrameBytes - frameLine("", typ, body)
	return strings.Repeat("i", n)
}

func rawWorkspaces(r *rawConn, id, body string) wire.Frame {
	r.t.Helper()
	r.sendRaw(jsonString(id), wire.RequestWorkspaces, body)
	return r.read()
}

func decodeWorkspaces(t *testing.T, f wire.Frame) wire.WorkspacesReply {
	t.Helper()
	if f.Type != "reply" {
		t.Fatalf("frame %s %s", f.Type, f.Body)
	}
	var reply wire.WorkspacesReply
	if err := json.Unmarshal(f.Body, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestWorkspacesFrameBoundEndsPages(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	var want []string
	for i := 0; i < 6; i++ {
		ws := fmt.Sprintf("/%d%s", i, strings.Repeat("x", 250_000))
		wsConversation(t, h, &ws)
		want = append(want, ws)
	}
	s.resetFrames()
	pages := listAllWorkspaces(t, c, 0)
	if s.maxFrame() > wire.MaxFrameBytes {
		t.Fatalf("a frame of %d bytes", s.maxFrame())
	}
	if len(pages) < 2 {
		t.Fatalf("%d pages: the frame bound did not end one", len(pages))
	}
	for i, p := range pages[:len(pages)-1] {
		if len(p) >= 200 {
			t.Errorf("page %d was ended by the limit", i)
		}
	}
	got := wsNames(flattenPages(pages))
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("workspaces are not each once in order: %d of %d", len(got), len(want))
	}
}

// A first workspace that does not fit alone with its cursor, which is a
// longer text than the workspace, fits with a short second one and no cursor.
func TestWorkspacesLongerRunFitsWhereShorterDoesNot(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	long := "/a" + strings.Repeat("x", 650_000)
	wsConversation(t, h, &long)
	wsConversation(t, h, strp("/b"))

	reply, err := c.Workspaces(ctxT(t), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Items) != 2 || reply.NextCursor != nil || *reply.Items[0].Workspace != long {
		t.Fatalf("page = %d items, cursor %v", len(reply.Items), reply.NextCursor)
	}
	// With a third after them that makes the run of three too long, the run
	// of two is the page, with the cursor of its last item; the first alone
	// would not fit with its own.
	third := "/c" + strings.Repeat("x", 650_000)
	wsConversation(t, h, &third)
	reply, err = c.Workspaces(ctxT(t), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Items) != 2 || reply.NextCursor == nil {
		t.Fatalf("page = %d items, cursor %v", len(reply.Items), reply.NextCursor)
	}
	rest, err := c.Workspaces(ctxT(t), *reply.NextCursor, 0, false)
	if err != nil || len(rest.Items) != 1 || *rest.Items[0].Workspace != third || rest.NextCursor != nil {
		t.Fatalf("next page = %+v, %v", rest, err)
	}
}

func TestWorkspacesFitsInNoRun(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	huge := "/a" + strings.Repeat("x", wire.MaxFrameBytes)
	wsConversation(t, h, &huge)
	wsConversation(t, h, strp("/b"))

	_, err := c.Workspaces(ctxT(t), "", 0, false)
	wantCode(t, err, wire.ErrorCodeFrame)

	r := s.raw()
	r.hello()
	// An error that does not fit either: the connection is closed, no reply.
	id := longestID(wire.RequestWorkspaces, `{}`)
	r.sendRaw(jsonString(id), wire.RequestWorkspaces, `{}`)
	r.wantClosed()
}

func TestWorkspacesOnlyOneThatDoesNotFit(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	huge := "/a" + strings.Repeat("x", wire.MaxFrameBytes)
	wsConversation(t, h, &huge)
	_, err := c.Workspaces(ctxT(t), "", 0, false)
	wantCode(t, err, wire.ErrorCodeFrame)
}

func TestWorkspacesEmptyPages(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	f := rawWorkspaces(r, "1", `{}`)
	if string(f.Body) != `{"items":[]}` {
		t.Fatalf("no conversation: %s", f.Body)
	}
	wsConversation(t, h, strp("/a"))
	f = rawWorkspaces(r, "2", `{"cursor":"`+workspaceCursorFor("/a")+`"}`)
	if string(f.Body) != `{"items":[]}` {
		t.Fatalf("past the last: %s", f.Body)
	}
	f = rawWorkspaces(r, "3", `{"cursor":"n"}`)
	if got := decodeWorkspaces(t, f); len(got.Items) != 1 || got.NextCursor != nil {
		t.Fatalf("after the null entry: %s", f.Body)
	}
}

func workspaceCursorFor(text string) string {
	return "w" + base64RawURL(text)
}

// With no conversation and a request id such that the request just fits and
// the empty reply does not, nothing that claims success is sent.
func TestWorkspacesEmptyReplyThatDoesNotFit(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	r := s.raw()
	r.hello()

	id := longestID(wire.RequestWorkspaces, `{}`)
	// Five bytes shorter, the reply fits exactly: the request is accepted.
	f := rawWorkspaces(r, id[:len(id)-5], `{}`)
	if string(f.Body) != `{"items":[]}` {
		t.Fatalf("the reply that just fits: %s %s", f.Type, f.Body)
	}
	r.sendRaw(jsonString(id), wire.RequestWorkspaces, `{}`)
	r.wantClosed()
}

func TestWorkspacesBetweenPages(t *testing.T) {
	t.Run("a submission does not move a workspace", func(t *testing.T) {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		c := s.dial()
		wsConversation(t, h, strp("/a"))
		wsConversation(t, h, strp("/b"))
		cc := wsConversation(t, h, strp("/c"))
		first, err := c.Workspaces(ctxT(t), "", 1, false)
		if err != nil {
			t.Fatal(err)
		}
		wantNames(t, first.Items, "/a")
		wsTurn(t, h, cc, "2026-05-01T00:00:00Z", false)
		rest, err := c.Workspaces(ctxT(t), *first.NextCursor, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		wantNames(t, rest.Items, "/b", "/c")
		if got := wsTimeText(rest.Items[1]); got != "2026-05-01T00:00:00Z" {
			t.Errorf("/c time = %s", got)
		}
	})
	t.Run("a workspace created after the place and one before it", func(t *testing.T) {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		c := s.dial()
		wsConversation(t, h, strp("/b"))
		wsConversation(t, h, strp("/d"))
		wsConversation(t, h, strp("/f"))
		first, err := c.Workspaces(ctxT(t), "", 2, false)
		if err != nil {
			t.Fatal(err)
		}
		wantNames(t, first.Items, "/b", "/d")
		wsConversation(t, h, strp("/a"))
		wsConversation(t, h, strp("/e"))
		rest, err := c.Workspaces(ctxT(t), *first.NextCursor, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		wantNames(t, rest.Items, "/e", "/f")
	})
	t.Run("an adoption after the null entry was returned", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			pagesMade int // 1: the null entry; 2: and the page of /m
			dir       string
			rest      []string
		}{
			{"into a workspace after the place", 1, "/z", []string{"/m", "/y", "/z"}},
			{"into a workspace before the place, its page not made", 1, "/a", []string{"/a", "/m", "/y"}},
			{"into a workspace whose page was made", 2, "/m", []string{"/y"}},
			{"into one created before the place of a page made", 2, "/a", []string{"/y"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newHarness(t)
				s := serve(t, h.Engine, h.Store, h.Hub)
				c := s.dial()
				adopter := wsConversation(t, h, nil)
				wsConversation(t, h, strp("/m"))
				wsConversation(t, h, strp("/y"))
				last, err := c.Workspaces(ctxT(t), "", 1, false)
				if err != nil {
					t.Fatal(err)
				}
				wantNames(t, last.Items, "<null>")
				if last.Items[0].Conversations != 1 {
					t.Fatalf("null entry counts %d", last.Items[0].Conversations)
				}
				if tc.pagesMade == 2 {
					if last, err = c.Workspaces(ctxT(t), *last.NextCursor, 1, false); err != nil {
						t.Fatal(err)
					}
					wantNames(t, last.Items, "/m")
					if last.Items[0].Conversations != 1 {
						t.Fatalf("/m counts %d before the adoption", last.Items[0].Conversations)
					}
				}
				wsAdopt(t, h, adopter, tc.dir)
				rest, err := c.Workspaces(ctxT(t), *last.NextCursor, 10, false)
				if err != nil {
					t.Fatal(err)
				}
				wantNames(t, rest.Items, tc.rest...)
				if got := byName(t, append(rest.Items, wire.WorkspaceItem{Workspace: strp(tc.dir)}), tc.dir).Conversations; tc.pagesMade == 1 && got != 1 {
					t.Fatalf("%s counts %d", tc.dir, got)
				}
			})
		}
	})
	t.Run("C adopts /b after the page ending at /c", func(t *testing.T) {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		c := s.dial()
		conv := wsConversation(t, h, nil)
		wsConversation(t, h, strp("/a"))
		wsConversation(t, h, strp("/c"))
		wsConversation(t, h, strp("/d"))
		first, err := c.Workspaces(ctxT(t), "", 1, false)
		if err != nil {
			t.Fatal(err)
		}
		wantNames(t, first.Items, "<null>")
		second, err := c.Workspaces(ctxT(t), *first.NextCursor, 2, false)
		if err != nil {
			t.Fatal(err)
		}
		wantNames(t, second.Items, "/a", "/c")
		wsAdopt(t, h, conv, "/b")
		rest, err := c.Workspaces(ctxT(t), *second.NextCursor, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		wantNames(t, rest.Items, "/d")
		if first.Items[0].Conversations != 1 {
			t.Fatalf("C was counted %d times under the null entry", first.Items[0].Conversations)
		}
	})
}

func TestWorkspacesFeatureAndAvailability(t *testing.T) {
	h := newHarness(t)
	wsConversation(t, h, strp("/a"))

	t.Run("hello carries both features", func(t *testing.T) {
		c := serve(t, h.Engine, h.Store, h.Hub).dial()
		if !c.HelloHasFeature(wire.FeatureConversationNames) || !c.HelloHasFeature(wire.FeatureWorkspaces) {
			t.Fatalf("features = %v", c.Hello().Features)
		}
	})
	t.Run("answered while probing", func(t *testing.T) {
		c := serve(t, probingEngine{h.Engine}, h.Store, h.Hub).dial()
		reply, err := c.Workspaces(ctxT(t), "", 0, false)
		if err != nil || len(reply.Items) != 1 {
			t.Fatalf("reply = %+v, %v", reply, err)
		}
	})
	t.Run("withheld", func(t *testing.T) {
		s := serveWith(t, h.Engine, h.Store, h.Hub, func(o *server.Options) { o.WithholdFeatures = []string{wire.FeatureWorkspaces} })
		c := s.dial()
		if c.HelloHasFeature(wire.FeatureWorkspaces) || !c.HelloHasFeature(wire.FeatureConversationNames) {
			t.Fatalf("features = %v", c.Hello().Features)
		}
		_, err := c.Workspaces(ctxT(t), "", 0, false)
		wantCode(t, err, wire.ErrorCodeBadRequest)
	})
	t.Run("handshake requires no feature", func(t *testing.T) {
		c := serve(t, noFeaturesEngine{h.Engine}, h.Store, h.Hub).dial()
		if c.HelloHasFeature(wire.FeatureWorkspaces) {
			t.Fatal("says it has workspaces")
		}
	})
	t.Run("reads only", func(t *testing.T) {
		before := totalTurns(t, h.Store)
		c := serve(t, h.Engine, h.Store, h.Hub).dial()
		if _, err := c.Workspaces(ctxT(t), "", 0, false); err != nil {
			t.Fatal(err)
		}
		if totalTurns(t, h.Store) != before {
			t.Fatal("the request changed the journal")
		}
	})
}

func base64RawURL(text string) string { return base64.RawURLEncoding.EncodeToString([]byte(text)) }
