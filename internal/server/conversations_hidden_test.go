package server_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// itemsOf is the ids of the raw items, in order.
func itemIDs(items []map[string]json.RawMessage) []string {
	var ids []string
	for _, it := range items {
		var id string
		_ = json.Unmarshal(it["id"], &id)
		ids = append(ids, id)
	}
	return ids
}

// listHiddenRaw sends a conversations request with body and returns the reply.
func (r *rawConn) listBody(body string) ([]map[string]json.RawMessage, string) {
	r.t.Helper()
	r.sendRaw(`"n"`, wire.RequestConversations, body)
	f := r.read()
	if f.Type != "reply" {
		r.t.Fatalf("frame = %s %s, want a reply", f.Type, f.Body)
	}
	var reply struct {
		Items      []map[string]json.RawMessage `json:"items"`
		NextCursor string                       `json:"next_cursor"`
	}
	if err := json.Unmarshal(f.Body, &reply); err != nil {
		r.t.Fatal(err)
	}
	return reply.Items, reply.NextCursor
}

// v22 section 6, "Members": include_hidden on conversations is the member
// found from the request's own bytes.
func TestConversationsIncludeHiddenMemberIsFoundFromTheBytes(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ids := seedConversations(t, h.Store, 2, 1)
	if _, err := h.Store.ChangeConversationHidden(ids[0], true, nil); err != nil {
		t.Fatal(err)
	}
	r := s.raw()
	r.hello()

	for _, body := range []string{`{}`, `{"include_hidden":false}`, `{"Include_Hidden":true}`, `{"INCLUDE_HIDDEN":true}`} {
		items, _ := r.listBody(body)
		if len(items) != 1 || itemIDs(items)[0] != ids[1] {
			t.Fatalf("%s: items = %v, want the default listing [%s]", body, itemIDs(items), ids[1])
		}
		if _, ok := items[0]["hidden"]; ok {
			t.Fatalf("%s: a default listing item carries hidden", body)
		}
	}
	for _, body := range []string{`{"include_hidden":true}`, `{"i\u006eclude_hidden":true}`, `{"\u0069nclude_hidden":true}`, `{"include_hidden":true,"limit":10}`} {
		items, _ := r.listBody(body)
		if len(items) != 2 {
			t.Fatalf("%s: %d items, want the inclusive listing's 2", body, len(items))
		}
		for _, it := range items {
			var id string
			var hidden bool
			_ = json.Unmarshal(it["id"], &id)
			if raw, ok := it["hidden"]; !ok || json.Unmarshal(raw, &hidden) != nil || hidden != (id == ids[0]) {
				t.Fatalf("%s: item %s hidden = %s", body, id, raw)
			}
		}
	}
	for _, body := range []string{
		`{"include_hidden":null}`, `{"include_hidden":1}`, `{"include_hidden":0}`, `{"include_hidden":"true"}`,
		`{"include_hidden":[]}`, `{"include_hidden":{}}`, `{"include_hidden":[true]}`,
		`{"include_hidden":true,"include_hidden":true}`, `{"include_hidden":false,"include_hidden":true}`,
		`{"include_hidden":true,"Include_Hidden":null,"include_hidden":false}`,
		`{"include_hidden":true,"i\u006eclude_hidden":true}`, `{"i\u006eclude_hidden":false,"include_hidden":true}`,
		`{"i\u006eclude_hidden":true,"\u0069nclude_hidden":true}`,
	} {
		r.sendRaw(`"n"`, wire.RequestConversations, body)
		r.wantError(wire.ErrorCodeBadRequest)
	}
}

// v22 section 6, "The lists": default conversations; five conversations of
// which two are hidden and limit 2 give pages of two and one, the first
// carrying a cursor; the inclusive listing has every conversation with hidden.
func TestConversationsDefaultAndInclusiveListings(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ids := seedConversations(t, h.Store, 5, 1)
	for _, i := range []int{1, 3} {
		if _, err := h.Store.ChangeConversationHidden(ids[i], true, nil); err != nil {
			t.Fatal(err)
		}
	}
	r := s.raw()
	r.hello()

	first, cursor := r.listBody(`{"limit":2}`)
	if cursor == "" || len(first) != 2 {
		t.Fatalf("first page has %d items, cursor %q", len(first), cursor)
	}
	second, cursor2 := r.listBody(`{"limit":2,"cursor":` + jsonString(cursor) + `}`)
	if cursor2 != "" || len(second) != 1 {
		t.Fatalf("second page has %d items, cursor %q", len(second), cursor2)
	}
	for _, it := range append(first, second...) {
		if _, ok := it["hidden"]; ok {
			t.Fatalf("a default item carries hidden: %s", it["id"])
		}
	}
	if got, want := strings.Join(append(itemIDs(first), itemIDs(second)...), ","), strings.Join([]string{ids[0], ids[2], ids[4]}, ","); got != want {
		// Without turns the order is by id, so compare as sets.
		for _, id := range []string{ids[0], ids[2], ids[4]} {
			if !strings.Contains(got, id) {
				t.Fatalf("default ids = %s, want the three that are not hidden", got)
			}
		}
	}

	// The inclusive listing, through the client: every conversation, the same
	// kind on every page, each with hidden.
	c := s.dial()
	seen := map[string]bool{}
	incCursor := ""
	var incFirstCursor string
	for n := 0; ; n++ {
		if n > 5 {
			t.Fatal("walk does not end")
		}
		page, err := c.Conversations(ctxT(t), nil, incCursor, 2, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			if it.Hidden == nil {
				t.Fatalf("an inclusive item lacks hidden: %s", it.ID)
			}
			wantHidden := it.ID == ids[1] || it.ID == ids[3]
			if *it.Hidden != wantHidden || seen[it.ID] {
				t.Fatalf("item %s hidden %v (seen %v), want %v", it.ID, *it.Hidden, seen[it.ID], wantHidden)
			}
			seen[it.ID] = true
		}
		if page.NextCursor == nil {
			break
		}
		if incFirstCursor == "" {
			incFirstCursor = *page.NextCursor
		}
		incCursor = *page.NextCursor
	}
	if len(seen) != 5 {
		t.Fatalf("inclusive walk saw %d conversations, want 5", len(seen))
	}

	// A cursor of each kind sent with the other is bad_request.
	r.sendRaw(`"n"`, wire.RequestConversations, `{"include_hidden":true,"cursor":`+jsonString(cursor)+`}`)
	r.wantError(wire.ErrorCodeBadRequest)
	r.sendRaw(`"n"`, wire.RequestConversations, `{"cursor":`+jsonString(incFirstCursor)+`}`)
	r.wantError(wire.ErrorCodeBadRequest)
	r.sendRaw(`"n"`, wire.RequestConversations, `{"include_hidden":false,"cursor":`+jsonString(incFirstCursor)+`}`)
	r.wantError(wire.ErrorCodeBadRequest)
}

// A cursor from an engine before the delta ("snapshot,key,id") continues a
// default listing.
func TestConversationsCursorFromBeforeTheDeltaContinues(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	ids := seedConversations(t, h.Store, 3, 1)
	r := s.raw()
	r.hello()
	// No turns: every key is -1, and ids order ascending.
	sorted := append([]string(nil), ids...)
	for i := range sorted {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] < sorted[i] {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	old := "0,-1," + sorted[0]
	items, _ := r.listBody(`{"cursor":` + jsonString(old) + `}`)
	if got := itemIDs(items); strings.Join(got, ",") != strings.Join(sorted[1:], ",") {
		t.Fatalf("items = %v, want %v", got, sorted[1:])
	}
}

// v22 section 6: an inclusive item alone on its page that fits the frame bound
// with its name and not with name and hidden is sent with name only, through
// the control socket; the state is still readable with conversation_hidden.
func TestConversationsInclusiveItemAloneLeavesHiddenOff(t *testing.T) {
	probe := newHarness(t)
	ps := serve(t, probe.Engine, probe.Store, probe.Hub)
	seedConversations(t, probe.Store, 1, 100)
	pr := ps.raw()
	pr.hello()
	small := frameOfListing(ps, pr, t, 0)
	pad := 100 + wire.MaxFrameBytes - small

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	id := seedConversations(t, h.Store, 1, pad)[0]
	r := s.raw()
	r.hello()
	if got := frameOfListing(s, r, t, 0); got != wire.MaxFrameBytes {
		t.Fatalf("default frame is %d bytes, want exactly %d", got, wire.MaxFrameBytes)
	}
	s.resetFrames()
	items, _ := r.listBody(`{"include_hidden":true}`)
	if len(items) != 1 {
		t.Fatalf("%d items, want 1", len(items))
	}
	if _, ok := items[0]["hidden"]; ok {
		t.Fatal("the item that only hidden overfills was sent with hidden")
	}
	if _, ok := items[0]["name"]; !ok {
		t.Fatal("the item was sent without name though it fits with it")
	}
	if int(s.maxFrame()) > wire.MaxFrameBytes {
		t.Fatalf("frame of %d bytes exceeds the bound", s.maxFrame())
	}
	c := s.dial()
	got, err := c.ConversationHidden(ctxT(t), id)
	if err != nil || got.Hidden {
		t.Fatalf("conversation_hidden = %+v, %v", got, err)
	}
}

// v22 section 6, "The lists": the inclusive item alone on its page, with a
// cursor to be carried, is sent with name only when hidden is what overfills
// it, through the control socket.
func TestConversationsInclusiveItemAloneWithCursorLeavesHiddenOff(t *testing.T) {
	probe := newHarness(t)
	ps := serve(t, probe.Engine, probe.Store, probe.Hub)
	seedConversations(t, probe.Store, 2, 100)
	pr := ps.raw()
	pr.hello()
	small := frameOfListing(ps, pr, t, 1)
	// The inclusive cursor is longer than the default one by its kind marker,
	// so the name-only form fits the bound only if the padding leaves room.
	_, defaultCursor := pr.listBody(`{"limit":1}`)
	_, inclusiveCursor := pr.listBody(`{"include_hidden":true,"limit":1}`)
	marker := len(inclusiveCursor) - len(defaultCursor)
	if marker <= 0 {
		t.Fatalf("cursors %q and %q: the inclusive one is not longer", inclusiveCursor, defaultCursor)
	}
	pad := 100 + wire.MaxFrameBytes - marker - small

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	seedConversations(t, h.Store, 2, pad)
	r := s.raw()
	r.hello()
	if got := frameOfListing(s, r, t, 1); got != wire.MaxFrameBytes-marker {
		t.Fatalf("default frame is %d bytes, want exactly %d", got, wire.MaxFrameBytes-marker)
	}
	s.resetFrames()
	items, cursor := r.listBody(`{"include_hidden":true,"limit":1}`)
	if len(items) != 1 || cursor == "" {
		t.Fatalf("%d items, cursor %q; want one item and a cursor", len(items), cursor)
	}
	if _, ok := items[0]["hidden"]; ok {
		t.Fatal("the item that only hidden overfills was sent with hidden")
	}
	if _, ok := items[0]["name"]; !ok {
		t.Fatal("the item was sent without name though it fits with it")
	}
	if int(s.maxFrame()) > wire.MaxFrameBytes {
		t.Fatalf("frame of %d bytes exceeds the bound", s.maxFrame())
	}
}

// v22 section 6, "The lists": an inclusive item alone on its page that fits no
// form is a frame error.
func TestConversationsInclusiveItemAloneThatFitsNoFormIsFrame(t *testing.T) {
	probe := newHarness(t)
	ps := serve(t, probe.Engine, probe.Store, probe.Hub)
	seedConversations(t, probe.Store, 1, 100)
	pr := ps.raw()
	pr.hello()
	small := frameOfListing(ps, pr, t, 0)
	// Over the bound even without name and hidden.
	pad := 100 + wire.MaxFrameBytes - small + 40

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	seedConversations(t, h.Store, 1, pad)
	r := s.raw()
	r.hello()
	r.sendRaw(`"n"`, wire.RequestConversations, `{"include_hidden":true}`)
	r.wantError(wire.ErrorCodeFrame)
}

// v22 section 6, "The lists", between two pages of a default listing: a
// conversation shown by an admitted submit keeps its place in the pinned order.
func TestConversationsDefaultShownBySubmitBetweenPagesKeepsItsPlace(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ids := seedConversations(t, h.Store, 3, 1)
	// Activity order, newest first: ids[2], ids[1], ids[0].
	for i, id := range ids {
		withTurn(t, h, c, id, fmt.Sprintf("sub-%d", i))
	}
	if _, err := h.Store.ChangeConversationHidden(ids[0], true, nil); err != nil {
		t.Fatal(err)
	}
	r := s.raw()
	r.hello()
	first, cursor := r.listBody(`{"limit":1}`)
	if got := itemIDs(first); len(got) != 1 || got[0] != ids[2] || cursor == "" {
		t.Fatalf("first page = %v, cursor %q; want [%s] and a cursor", got, cursor, ids[2])
	}
	// The hidden conversation, not yet reached, is shown by a submit, whose
	// activity is newer than every other.
	withTurn(t, h, c, ids[0], "sub-shown")
	rest, next := r.listBody(`{"limit":10,"cursor":` + jsonString(cursor) + `}`)
	if got, want := strings.Join(itemIDs(rest), ","), ids[1]+","+ids[0]; got != want || next != "" {
		t.Fatalf("second page = %s, cursor %q; want %s at its pinned place", got, next, want)
	}
}

// inclusiveAloneFrame builds n conversations of one shape, each with name (nil:
// none) and padded so that the inclusive page of limit (1 carries a cursor, 0
// does not) weighs over bytes more than the frame bound with both members, and
// asks for that page through the control socket. The padding is measured on a
// throwaway server that does the same steps, so the cursor and every other
// member weigh the same on both.
func inclusiveAloneFrame(t *testing.T, n int, name *string, over, limit int) (*serving, *rawConn, map[string]string) {
	t.Helper()
	const smallPad = 100
	build := func(pad int) (*serving, *rawConn, map[string]string) {
		h := newHarness(t)
		s := serve(t, h.Engine, h.Store, h.Hub)
		ids := seedConversations(t, h.Store, n, pad)
		// Every conversation has a turn, so every item carries its tip.
		tips := map[string]string{}
		for _, id := range ids {
			tips[id] = addTurns(t, h.Store, id, 1)
		}
		if name != nil {
			c := s.dial()
			for _, id := range ids {
				if _, err := c.SetConversationName(ctxT(t), id, *name); err != nil {
					t.Fatal(err)
				}
			}
		}
		r := s.raw()
		r.hello()
		return s, r, tips
	}
	body := fmt.Sprintf(`{"include_hidden":true,"limit":%d}`, limit)
	if limit == 0 {
		body = `{"include_hidden":true}`
	}
	ps, pr, _ := build(smallPad)
	ps.resetFrames()
	pr.listBody(body)
	whole := int(ps.maxFrame())

	s, r, tips := build(smallPad + wire.MaxFrameBytes + over - whole)
	s.resetFrames()
	r.sendRaw(`"n"`, wire.RequestConversations, body)
	return s, r, tips
}

// v22 section 6, "The lists": an inclusive item alone on its page, through the
// control socket, for which only name fits, only hidden fits, both fit singly
// and not together, neither fits, and the bare form does not fit; each without
// and with a cursor to be carried.
func TestConversationsInclusiveItemAloneFormsThroughTheSocket(t *testing.T) {
	longName := strings.Repeat("n", 60)
	hiddenMember := len(`,"hidden":false`)
	nameMember := func(name *string) int {
		if name == nil {
			return len(`,"name":null`)
		}
		return len(`,"name":` + jsonString(*name))
	}
	for _, withCursor := range []bool{false, true} {
		for _, tc := range []struct {
			label                string
			name                 *string
			over                 int // bytes the whole item is over the bound
			wantName, wantHidden bool
			wantFrame            bool
		}{
			{"only name fits", nil, 13, true, false, false},
			{"only hidden fits", &longName, 20, false, true, false},
			{"both fit singly, not together: sent with name", nil, 1, true, false, false},
			{"neither fits: sent bare", nil, 20, false, false, false},
			{"the bare form does not fit", nil, 28, false, false, true},
		} {
			t.Run(fmt.Sprintf("%s cursor=%v", tc.label, withCursor), func(t *testing.T) {
				n, limit := 1, 0
				if withCursor {
					n, limit = 2, 1
				}
				s, r, tips := inclusiveAloneFrame(t, n, tc.name, tc.over, limit)
				if tc.wantFrame {
					r.wantError(wire.ErrorCodeFrame)
					return
				}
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
				if len(reply.Items) != 1 || (reply.NextCursor != "") != withCursor {
					t.Fatalf("%d items, cursor %q; want one item, cursor %v", len(reply.Items), reply.NextCursor, withCursor)
				}
				// v28 section 3: the tip is kept in every reduced form.
				if id, _ := rawString(t, reply.Items[0], "id"); id == "" || tips[id] == "" {
					t.Fatalf("item %q is none of the seeded conversations", id)
				} else if tip, ok := rawString(t, reply.Items[0], "tip"); !ok || tip != tips[id] {
					t.Fatalf("tip = %q, %v; want %q", tip, ok, tips[id])
				}
				_, gotName := reply.Items[0]["name"]
				_, gotHidden := reply.Items[0]["hidden"]
				if gotName != tc.wantName || gotHidden != tc.wantHidden {
					t.Fatalf("item sent with name %v, hidden %v; want name %v, hidden %v", gotName, gotHidden, tc.wantName, tc.wantHidden)
				}
				want := wire.MaxFrameBytes + tc.over
				if !gotName {
					want -= nameMember(tc.name)
				}
				if !gotHidden {
					want -= hiddenMember
				}
				if got := int(s.maxFrame()); got != want {
					t.Fatalf("frame of %d bytes, want %d", got, want)
				}
			})
		}
	}
}

// v22 section 6, "The lists": no member is dropped from an item that shares a
// page. Through the control socket: a small conversation first, then one whose
// whole and name-only forms are over the bound alone and whose hidden-only
// form fits, with room beside it for the small one. The small one is sent
// alone and whole with a cursor, the large one on the next page without name.
func TestConversationsInclusiveNoMemberDroppedFromAnItemThatSharesAPage(t *testing.T) {
	const smallPad = 100
	// A name of the most bytes a name may have, MaxNameBytes, in 64 cells:
	// each letter carries two combining marks of no width.
	longName := strings.Repeat("a\u0301\u0301", 64)
	if len(longName) != wire.MaxNameBytes {
		t.Fatalf("name of %d bytes, want %d", len(longName), wire.MaxNameBytes)
	}
	const over = 16 // one more than hidden's bytes, far less than name's
	// The large one's page alone, measured with a small padding.
	ph := newHarness(t)
	ps := serve(t, ph.Engine, ph.Store, ph.Hub)
	probe := seedConversations(t, ph.Store, 1, smallPad)[0]
	if _, err := ps.dial().SetConversationName(ctxT(t), probe, longName); err != nil {
		t.Fatal(err)
	}
	pr := ps.raw()
	pr.hello()
	ps.resetFrames()
	pr.listBody(`{"include_hidden":true}`)
	whole := int(ps.maxFrame())

	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	big := seedConversations(t, h.Store, 1, smallPad+wire.MaxFrameBytes+over-whole)[0]
	if _, err := c.SetConversationName(ctxT(t), big, longName); err != nil {
		t.Fatal(err)
	}
	small := seedConversations(t, h.Store, 1, 0)[0]
	// The small one has the latest activity, so it is listed first.
	withTurn(t, h, c, small, "s")
	r := s.raw()
	r.hello()

	s.resetFrames()
	first, cursor := r.listBody(`{"include_hidden":true}`)
	if got := itemIDs(first); len(got) != 1 || got[0] != small || cursor == "" {
		t.Fatalf("first page = %v, cursor %q; want [%s] alone with a cursor", got, cursor, small)
	}
	if _, ok := first[0]["name"]; !ok {
		t.Fatal("the small item was sent without name")
	}
	if _, ok := first[0]["hidden"]; !ok {
		t.Fatal("the small item was sent without hidden")
	}
	// The small item's page, and the large one reduced to hidden only, would
	// fit one frame together: only the rule keeps them apart.
	reduced := wire.MaxFrameBytes + over - len(`,"name":`+jsonString(longName))
	alone := len(`{"items":[]}`)
	// The combined page would end with the large item, so it carries no cursor of the small one.
	cursorBytes := len(`,"next_cursor":` + jsonString(cursor))
	if together := int(s.maxFrame()) - cursorBytes + reduced - alone + len(","); together > wire.MaxFrameBytes {
		t.Fatalf("the two items would weigh %d bytes together; the scenario does not test the rule", together)
	}
	second, next := r.listBody(`{"include_hidden":true,"cursor":` + jsonString(cursor) + `}`)
	if got := itemIDs(second); len(got) != 1 || got[0] != big || next != "" {
		t.Fatalf("second page = %v, cursor %q; want [%s] alone and last", got, next, big)
	}
	if _, ok := second[0]["name"]; ok {
		t.Fatal("the large item was sent with name, which does not fit")
	}
	if _, ok := second[0]["hidden"]; !ok {
		t.Fatal("the large item was sent without hidden, which fits")
	}
	if int(s.maxFrame()) > wire.MaxFrameBytes {
		t.Fatalf("frame of %d bytes exceeds the bound", s.maxFrame())
	}
}
