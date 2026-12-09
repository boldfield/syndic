package server_test

import (
	"encoding/json"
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
	for _, body := range []string{`{"include_hidden":true}`, `{"include_hidden":true}`, `{"include_hidden":true}`} {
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
