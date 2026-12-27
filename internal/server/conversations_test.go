package server_test

import (
	"encoding/json"
	"errors"
	"fmt"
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

// seedConversations creates n conversations with no turns, each in a
// workspace padded to pad bytes, and returns their ids.
func seedConversations(t *testing.T, store *journal.Store, n, pad int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		ws := "/w/" + strings.Repeat("x", pad)
		var id string
		err := store.Tx(func(tx *journal.Tx) (err error) {
			id, err = tx.CreateConversation(&ws)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

// totalTurns counts the turns of every conversation.
func totalTurns(t *testing.T, store *journal.Store) int {
	t.Helper()
	rows, _, err := store.ListConversations(nil, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range rows {
		n += r.TurnCount
	}
	return n
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != code {
		t.Fatalf("error = %v, want code %q", err, code)
	}
}

// probingEngine answers as an engine still probing: hello says so and submit
// is refused, as the real engine does before its run starts.
type probingEngine struct{ server.Engine }

func (p probingEngine) Hello() wire.HelloReply {
	h := p.Engine.Hello()
	h.State = "probing"
	return h
}

func (p probingEngine) Submit(wire.SubmitRequest) (wire.SubmitReply, error) {
	return wire.SubmitReply{}, &wire.Error{Code: wire.ErrorCodeProbing}
}

func TestConversationReadsWorkDuringProbing(t *testing.T) {
	h := newHarness(t)
	ids := seedConversations(t, h.Store, 2, 1)
	s := serve(t, probingEngine{h.Engine}, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	if hello := c.Hello(); hello.State != "probing" {
		t.Fatalf("hello state = %q, want probing", hello.State)
	}
	list, err := c.Conversations(ctx, nil, "", 10, false)
	if err != nil || len(list.Items) != 2 {
		t.Fatalf("conversations during probing = %+v, %v", list, err)
	}
	conv, err := c.Conversation(ctx, ids[0][:12])
	if err != nil || conv.ID != ids[0] {
		t.Fatalf("conversation during probing = %+v, %v", conv, err)
	}
	_, err = c.Submit(ctx, soloReq("probing-1"))
	wantCode(t, err, wire.ErrorCodeProbing)
}

func TestConversationUnknownAndAmbiguousSendNoSubmit(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	// Hex ids: 17 conversations force two to share a first character.
	ids := seedConversations(t, h.Store, 17, 1)
	byFirst := map[string]int{}
	ambiguous := ""
	for _, id := range ids {
		byFirst[id[:1]]++
		if byFirst[id[:1]] == 2 {
			ambiguous = id[:1]
		}
	}
	if ambiguous == "" {
		t.Fatal("no two ids share a first character")
	}

	for _, tc := range []struct{ name, prefix, code string }{
		{"unknown", "zz-not-an-id", wire.ErrorCodeNotFound},
		{"ambiguous", ambiguous, wire.ErrorCodeAmbiguous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.resetFrames()
			_, err := c.Conversation(ctx, tc.prefix)
			wantCode(t, err, tc.code)
			_, err = c.SubmitToConversation(ctx, tc.prefix, soloReq("guarded-"+tc.name))
			wantCode(t, err, tc.code)
			if n := totalTurns(t, h.Store); n != 0 {
				t.Fatalf("%d turns after a failed resolution, want none", n)
			}
		})
	}
}

func TestSubmitToConversationUsesCanonicalID(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	ids := seedConversations(t, h.Store, 1, 1) // workspace "/w/x"
	req := soloReq("canon-1")
	req.Workspace = "/w/other"
	_, err := c.SubmitToConversation(ctx, ids[0][:10], req)
	wantCode(t, err, wire.ErrorCodeWorkspaceMismatch)
	if n := totalTurns(t, h.Store); n != 0 {
		t.Fatalf("workspace mismatch submitted %d turns", n)
	}

	req.Workspace = "/w/x"
	reply, err := c.SubmitToConversation(ctx, ids[0][:10], req)
	if err != nil {
		t.Fatal(err)
	}
	if reply.ConversationID != ids[0] {
		t.Fatalf("submit went to %s, want %s", reply.ConversationID, ids[0])
	}
	conv, err := c.Conversation(ctx, ids[0][:10])
	if err != nil || conv.ID != ids[0] || len(conv.Turns) != 1 || conv.Turns[0].ID != reply.TurnID {
		t.Fatalf("conversation = %+v, %v", conv, err)
	}
}

func TestReconnectSeesLatestTurnState(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c1 := s.dial()
	ctx := ctxT(t)

	release := h.Hold("author")
	reply, err := c1.Submit(ctx, reviewReq("recon-1"))
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateAuthorDispatched)

	// A new connection sees the journaled turn_state of the live turn, and the list marks it running.
	c2 := s.dial()
	conv, err := c2.Conversation(ctx, reply.ConversationID[:8])
	if err != nil || len(conv.Turns) != 1 {
		t.Fatalf("conversation = %+v, %v", conv, err)
	}
	if got := conv.Turns[0].State; got != engine.StateAuthorDispatched {
		t.Fatalf("live turn state = %q, want %q", got, engine.StateAuthorDispatched)
	}
	list, err := c2.Conversations(ctx, nil, "", 10, false)
	if err != nil || len(list.Items) != 1 || !list.Items[0].Running || list.Items[0].TurnCount != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// After the turn ends, a later reconnect reports the terminal state.
	release()
	row := waitTerminal(t, h, reply.TurnID)
	_ = c2.Close()
	c3 := s.dial()
	conv, err = c3.Conversation(ctx, reply.ConversationID)
	if err != nil || conv.Turns[0].State != row.TerminalState {
		t.Fatalf("after end: %+v (terminal %q), %v", conv, row.TerminalState, err)
	}
	list, err = c3.Conversations(ctx, nil, "", 10, false)
	if err != nil || list.Items[0].Running {
		t.Fatalf("list after end = %+v, %v", list, err)
	}
}

func walk(t *testing.T, c *client.Client, ws *string, limit int) (pages int, seen []string) {
	t.Helper()
	ctx := ctxT(t)
	cursor := ""
	for {
		pages++
		if pages > 500 {
			t.Fatal("paging does not terminate")
		}
		page, err := c.Conversations(ctx, ws, cursor, limit, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			seen = append(seen, it.ID)
		}
		if page.NextCursor == nil {
			return pages, seen
		}
		if len(page.Items) == 0 {
			t.Fatal("empty page with a next cursor")
		}
		cursor = *page.NextCursor
	}
}

func assertEach(t *testing.T, seen, want []string) {
	t.Helper()
	count := map[string]int{}
	for _, id := range seen {
		count[id]++
	}
	for _, id := range want {
		if count[id] != 1 {
			t.Fatalf("conversation %s returned %d times", id, count[id])
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("returned %d conversations, want %d", len(seen), len(want))
	}
}

func TestConversationListPagesByCursor(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ids := seedConversations(t, h.Store, 7, 1)

	pages, seen := walk(t, c, nil, 3)
	if pages != 3 {
		t.Fatalf("%d pages of 3 for 7 conversations, want 3", pages)
	}
	assertEach(t, seen, ids)

	// The limit is clamped to the protocol maximum.
	page, err := c.Conversations(ctxT(t), nil, "", 100000, false)
	if err != nil || len(page.Items) != 7 || page.NextCursor != nil {
		t.Fatalf("clamped page = %+v, %v", page, err)
	}

	_, err = c.Conversations(ctxT(t), nil, "not-a-cursor", 3, false)
	wantCode(t, err, wire.ErrorCodeBadRequest)
}

// TestConversationListStopsEarlyAtFrameLimit fills a page past the frame
// limit and walks the next_cursor chain: every conversation arrives exactly
// once and no frame exceeds the limit.
func TestConversationListStopsEarlyAtFrameLimit(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	// 150 items of ~12 KiB: one default page of 200 cannot fit in 1 MiB.
	n := 150
	if testing.Short() {
		n = 100 // still over the limit at ~12 KiB each
	}
	ids := seedConversations(t, h.Store, n, 12<<10)

	s.resetFrames()
	first, err := c.Conversations(ctxT(t), nil, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) == 0 || len(first.Items) >= n || first.NextCursor == nil {
		t.Fatalf("first page has %d of %d items, next %v; want a trimmed page", len(first.Items), n, first.NextCursor)
	}
	if s.maxFrame() > wire.MaxFrameBytes {
		t.Fatalf("frame of %d bytes exceeds the limit", s.maxFrame())
	}
	pages, seen := walk(t, c, nil, 0)
	if pages < 2 {
		t.Fatalf("%d pages, want the list split across several", pages)
	}
	assertEach(t, seen, ids)
}

func TestConversationRefusedWhenOneItemExceedsFrame(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	seedConversations(t, h.Store, 1, wire.MaxFrameBytes)

	_, err := c.Conversations(ctxT(t), nil, "", 10, false)
	wantCode(t, err, wire.ErrorCodeFrame)
}

// listRaw sends one conversations request as id "n" and returns the reply's
// items as raw members and the reply's next_cursor.
func listRaw(t *testing.T, r *rawConn, cursor string) ([]map[string]json.RawMessage, string) {
	t.Helper()
	return listRawLimit(t, r, cursor, 0)
}

// listRawLimit is listRaw with a page limit (0: the default).
func listRawLimit(t *testing.T, r *rawConn, cursor string, limit int) ([]map[string]json.RawMessage, string) {
	t.Helper()
	body := `{}`
	switch {
	case cursor != "" && limit > 0:
		body = fmt.Sprintf(`{"cursor":%s,"limit":%d}`, jsonString(cursor), limit)
	case cursor != "":
		body = `{"cursor":` + jsonString(cursor) + `}`
	case limit > 0:
		body = fmt.Sprintf(`{"limit":%d}`, limit)
	}
	r.sendRaw(`"n"`, wire.RequestConversations, body)
	f := r.read()
	if f.Type != "reply" {
		t.Fatalf("frame = %s %s, want a reply", f.Type, f.Body)
	}
	var reply struct {
		Items      []map[string]json.RawMessage `json:"items"`
		NextCursor string                       `json:"next_cursor"`
	}
	if err := json.Unmarshal(f.Body, &reply); err != nil {
		t.Fatal(err)
	}
	return reply.Items, reply.NextCursor
}

func TestConversationListCarriesNameOrNull(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)
	ids := seedConversations(t, h.Store, 2, 1)

	if !c.HelloHasFeature(wire.FeatureConversationNames) {
		t.Fatalf("hello features = %v, want conversation_names", c.Hello().Features)
	}
	if c.HelloHasFeature("no_such_feature") {
		t.Fatal("hello has a feature it was not given")
	}
	if _, err := c.SetConversationName(ctx, ids[0], `a "named" one`); err != nil {
		t.Fatal(err)
	}
	names := func() map[string]wire.ListedName {
		page, err := c.Conversations(ctx, nil, "", 10, false)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]wire.ListedName{}
		for _, it := range page.Items {
			if it.Preview != "" {
				t.Fatalf("preview of an empty conversation = %q", it.Preview)
			}
			got[it.ID] = it.Name
		}
		return got
	}
	got := names()
	if n := got[ids[0]]; !n.Listed || n.Text == nil || *n.Text != `a "named" one` {
		t.Fatalf("named item = %+v", n)
	}
	if n := got[ids[1]]; !n.Listed || n.Text != nil {
		t.Fatalf("unnamed item = %+v, want null", n)
	}
	if _, err := c.SetConversationName(ctx, ids[0], "  "); err != nil {
		t.Fatal(err)
	}
	if n := names()[ids[0]]; !n.Listed || n.Text != nil {
		t.Fatalf("item after removal = %+v, want null", n)
	}
}

// withTurn gives the seeded conversation one turn, and waits for it to end, so
// that the list orders it by its turn and not by its id.
func withTurn(t *testing.T, h *enginetest.Harness, c *client.Client, id, submission string) {
	t.Helper()
	req := soloReq(submission)
	req.ConversationID = &id
	reply, err := c.Submit(ctxT(t), req)
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, reply.TurnID)
}

// frameOfListing is the size of the frame the engine sends for one request of
// the list, as raw members.
func frameOfListing(s *serving, r *rawConn, t *testing.T, limit int) int {
	t.Helper()
	s.resetFrames()
	listRawLimit(t, r, "", limit)
	return int(s.maxFrame())
}

// overfillScenario is a list in which one conversation, B, alone on its page,
// fits the frame bound without its name member and not with it: the member is
// the text (name non-nil) or null (nil). B is last in the list when withCursor
// is false, and first, with another conversation after it, when it is true.
// It returns B's id and what the list says of it, page by page.
type overfillResult struct {
	big    string
	pages  [][]map[string]json.RawMessage
	cursor []string
}

func overfillScenario(t *testing.T, name *string, withCursor bool) (*overfillResult, *serving, *client.Client, *enginetest.Harness) {
	t.Helper()
	const smallPad = 100
	setName := func(c *client.Client, id string) {
		if name == nil {
			return
		}
		if _, err := c.SetConversationName(ctxT(t), id, *name); err != nil {
			t.Fatal(err)
		}
	}
	// What B's page weighs at a small padding: measured on a throwaway server
	// with a conversation of the same shape (a turn, the same name) and, when
	// B's page is to carry a cursor, another conversation after it.
	mh := newHarness(t)
	ms := serve(t, mh.Engine, mh.Store, mh.Hub)
	mc := ms.dial()
	probe := seedConversations(t, mh.Store, 1, smallPad)[0]
	withTurn(t, mh, mc, probe, "probe-1")
	setName(mc, probe)
	limit := 0
	if withCursor {
		seedConversations(t, mh.Store, 1, 1)
		limit = 1
	}
	mr := ms.raw()
	mr.hello()
	small := frameOfListing(ms, mr, t, limit)
	// The member is the last of the item, so a frame without it is shorter by
	// its bytes.
	member := len(`,"name":null`)
	if name != nil {
		member = len(`,"name":` + jsonString(*name))
	}
	// A cursor's digits may differ by a few bytes between the two servers; the
	// slack keeps the item over the bound with its name all the same.
	slack := 0
	if withCursor {
		slack = 6
	}
	over := wire.MaxFrameBytes + 1 + slack
	if over-member > wire.MaxFrameBytes {
		t.Fatalf("scenario cannot be built: the member is %d bytes", member)
	}
	pad := smallPad + over - small

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	big := seedConversations(t, h.Store, 1, pad)[0]
	filler := seedConversations(t, h.Store, 1, 1)[0]
	switch {
	case withCursor:
		// B has the later turn, so it is listed first, and the filler, with
		// no turn, last.
		withTurn(t, h, c, big, "big-1")
	default:
		// The filler has the later turn, so B is listed after it, last.
		withTurn(t, h, c, big, "big-1")
		withTurn(t, h, c, filler, "filler-1")
	}
	setName(c, big)
	setName(c, filler)

	r := s.raw()
	r.hello()
	res := &overfillResult{big: big}
	cursor := ""
	for n := 0; ; n++ {
		if n > 5 {
			t.Fatal("paging does not terminate")
		}
		s.resetFrames()
		items, next := listRaw(t, r, cursor)
		if int(s.maxFrame()) > wire.MaxFrameBytes {
			t.Fatalf("frame of %d bytes exceeds the bound", s.maxFrame())
		}
		res.pages = append(res.pages, items)
		res.cursor = append(res.cursor, next)
		if next == "" {
			break
		}
		cursor = next
	}
	return res, s, c, h
}

func (o *overfillResult) pageOf(t *testing.T, id string) (page int, item map[string]json.RawMessage) {
	t.Helper()
	for i, items := range o.pages {
		for _, it := range items {
			var got string
			_ = json.Unmarshal(it["id"], &got)
			if got == id {
				return i, it
			}
		}
	}
	t.Fatalf("conversation %s is not in the list", id)
	return 0, nil
}

// An item that, alone on its page, is within the frame bound without name and
// over it with name (null or the text) is sent without the member, with the
// page that holds it answered; its page carries a cursor when more items
// remain, and the name stays readable through conversation_name.
func TestConversationListLeavesNameOffAnItemOnlyItsNameOverfills(t *testing.T) {
	text := strings.Repeat("n", 50)
	for _, tc := range []struct {
		label      string
		name       *string
		withCursor bool
	}{
		{"text, last item", &text, false},
		{"text, a cursor follows", &text, true},
		{"null, last item", nil, false},
		{"null, a cursor follows", nil, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			res, s, c, h := overfillScenario(t, tc.name, tc.withCursor)
			page, item := res.pageOf(t, res.big)
			if _, ok := item["name"]; ok {
				t.Fatalf("the item that only its name overfills was sent with name %s", item["name"])
			}
			if len(item["preview"]) == 0 {
				t.Fatal("the item sent without name lacks its preview")
			}
			if len(res.pages[page]) != 1 {
				t.Fatalf("the item is on a page of %d items, want it alone", len(res.pages[page]))
			}
			if tc.withCursor {
				if res.cursor[page] == "" || page == len(res.pages)-1 {
					t.Fatalf("page %d of %d carries cursor %q, want one and a next page", page, len(res.pages), res.cursor[page])
				}
			} else if res.cursor[page] != "" || page != len(res.pages)-1 {
				t.Fatalf("page %d of %d carries cursor %q, want the last page", page, len(res.pages), res.cursor[page])
			}
			// The other item, which fits, keeps its member.
			for i, items := range res.pages {
				if i == page {
					continue
				}
				for _, it := range items {
					if _, ok := it["name"]; !ok {
						t.Fatalf("an item that fits was sent without name: %s", it["id"])
					}
				}
			}
			// The client keeps "does not say" apart from "no name".
			list, err := c.Conversations(ctxT(t), nil, "", 10, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range list.Items {
				if it.ID == res.big && it.Name.Listed {
					t.Fatalf("client reads the missing member as %+v", it.Name)
				}
			}
			reply, err := c.ConversationName(ctxT(t), res.big)
			if err != nil {
				t.Fatal(err)
			}
			if (tc.name == nil) != (reply.Name == nil) || (tc.name != nil && *reply.Name != *tc.name) {
				t.Fatalf("conversation_name = %v, want %v", reply.Name, tc.name)
			}
			_ = s
			// Against an engine that also has conversation_select, a lookup
			// by that name from the conversation's own workspace finds it.
			if tc.name != nil {
				var ws string
				if err := json.Unmarshal(item["workspace"], &ws); err != nil {
					t.Fatal(err)
				}
				// The line's precondition: no other conversation holds the
				// name, and no id is or begins with it.
				ids := make([]string, 0, len(list.Items))
				for _, it := range list.Items {
					ids = append(ids, it.ID)
					if it.ID != res.big {
						nameConversation(t, h.Store, it.ID, nil)
					}
				}
				requireNoIDStartsWith(t, ids, *tc.name)
				wantSelected(t, c, *tc.name, ws, res.big)
			}
		})
	}
}

// A client from before the delta sends only the requests it knew and ignores
// the member; a list whose items fit one page without names takes more pages
// with them.
func TestConversationListWithNamesTakesMorePagesForAnOlderClient(t *testing.T) {
	const count = 10
	build := func(pad int) (*serving, *rawConn, []string) {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		ids := seedConversations(t, h.Store, count, pad)
		r := s.raw()
		r.hello()
		return s, r, ids
	}
	const probePad = 1000
	s, r, _ := build(probePad)
	// Every item is null named: the page weighs 12 bytes more per item than
	// the same page without the member.
	member := len(`,"name":null`)
	with := frameOfListing(s, r, t, 0)
	// One page of this many items weighs between 1 and count bytes over the
	// bound with the members, and under it without them.
	pad := probePad + (wire.MaxFrameBytes+1-with+count-1)/count
	if count*member <= count {
		t.Fatal("scenario cannot be built")
	}
	_, r, ids := build(pad)

	// What a client of before names has for an item.
	type olderItem struct {
		ID        string `json:"id"`
		Workspace string `json:"workspace"`
		Preview   string `json:"preview"`
	}
	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		pages++
		if pages > 5 {
			t.Fatal("paging does not terminate")
		}
		r.sendRaw(`"n"`, wire.RequestConversations, listBody(cursor))
		f := r.read()
		var older struct {
			Items      []olderItem `json:"items"`
			NextCursor *string     `json:"next_cursor"`
		}
		if err := json.Unmarshal(f.Body, &older); err != nil {
			t.Fatalf("an older client cannot read the reply: %v", err)
		}
		for _, it := range older.Items {
			seen[it.ID] = true
		}
		if older.NextCursor == nil {
			break
		}
		cursor = *older.NextCursor
	}
	if pages < 2 {
		t.Fatalf("the list took %d page, want more with the names than without", pages)
	}
	if len(seen) != count {
		t.Fatalf("an older client saw %d of %d conversations", len(seen), count)
	}
	for _, id := range ids {
		if !seen[id] {
			t.Fatalf("an older client missed %s", id)
		}
	}
}

func listBody(cursor string) string {
	if cursor == "" {
		return `{}`
	}
	return `{"cursor":` + jsonString(cursor) + `}`
}

// noFeaturesEngine answers hello as an engine that has no feature to name
// but turns, which every engine and client of this build declares.
type noFeaturesEngine struct{ server.Engine }

func (n noFeaturesEngine) Hello() wire.HelloReply {
	h := n.Engine.Hello()
	h.Features = []string{wire.FeatureTurns}
	return h
}

// The handshake does not require conversation_names: a connection whose hello
// carries no features is made, says it has none, and lists conversations.
func TestHandshakeDoesNotRequireConversationNames(t *testing.T) {
	h := newHarness(t)
	seedConversations(t, h.Store, 1, 1)
	s := serve(t, noFeaturesEngine{h.Engine}, h.Store, h.Hub)
	c := s.dial()
	if c.HelloHasFeature(wire.FeatureConversationNames) {
		t.Fatal("the connection says it has conversation_names")
	}
	list, err := c.Conversations(ctxT(t), nil, "", 10, false)
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

// The conversation{id} reply is the same bytes before and after the
// conversation is named, with a name that needs escaping in JSON, when its turn
// list is just within the frame bound.
func TestConversationReplyIsUnchangedByAName(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	r := s.raw()
	r.hello()
	id := seedConversations(t, h.Store, 1, 1)[0]

	addTurns := func(n int) {
		t.Helper()
		err := h.Store.Tx(func(tx *journal.Tx) error {
			run, _, err := tx.CreateRun([]byte(`{}`))
			if err != nil {
				return err
			}
			for i := 0; i < n; i++ {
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
	}
	read := func() (string, int) {
		t.Helper()
		s.resetFrames()
		r.sendRaw(`"n"`, wire.RequestConversation, `{"id":`+jsonString(id)+`}`)
		// The engine reads every turn of a list this long; give it longer
		// than the usual deadline on a loaded or race-instrumented host.
		if err := r.c.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			t.Fatal(err)
		}
		f, err := r.r.Read()
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		if f.Type != "reply" {
			t.Fatalf("frame = %s %s", f.Type, f.Body)
		}
		return string(f.Body), int(s.maxFrame())
	}

	// Every turn weighs the same; find how many fit.
	addTurns(1)
	_, one := read()
	addTurns(1)
	_, two := read()
	each := two - one
	total := 2
	addTurns((wire.MaxFrameBytes - two) / each)
	total += (wire.MaxFrameBytes - two) / each
	before, size := read()
	if size > wire.MaxFrameBytes || size+each <= wire.MaxFrameBytes {
		t.Fatalf("the reply of %d turns weighs %d bytes, want it just within %d", total, size, wire.MaxFrameBytes)
	}
	if _, err := c.SetConversationName(ctxT(t), id, "q\"uote <tag> \u00e9 \\"); err != nil {
		t.Fatal(err)
	}
	if after, _ := read(); after != before {
		t.Fatalf("the reply changed by naming (%d bytes before, %d after)", len(before), len(after))
	}
}
