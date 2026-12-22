package server_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// addTurns appends n terminal turns to the conversation and returns the id of
// the last.
func addTurns(t *testing.T, store *journal.Store, conv string, n int) string {
	t.Helper()
	run, _, err := store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	var last string
	err = store.Tx(func(tx *journal.Tx) (err error) {
		for i := 0; i < n; i++ {
			if last, err = tx.CreateTurnWithConversation(run, "review", nil, conv); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return last
}

func createConversationInWorkspace(t *testing.T, store *journal.Store, workspace string) string {
	t.Helper()
	var id string
	if err := store.Tx(func(tx *journal.Tx) (err error) {
		id, err = tx.CreateConversation(&workspace)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func rawString(t *testing.T, item map[string]json.RawMessage, member string) (string, bool) {
	t.Helper()
	raw, ok := item[member]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s, true
}

// tipOverfill is three conversations, a, b and c, in the order the listing
// walks them, each in a workspace of its own and with a turn. The workspace of
// b is padded to pad bytes.
type tipOverfill struct {
	s       *serving
	r       *rawConn
	ids     [3]string
	tips    [3]string
	workspc [3]string
}

func buildTipOverfill(t *testing.T, pad int) *tipOverfill {
	t.Helper()
	h := newHarness(t)
	o := &tipOverfill{s: serve(t, h.Engine, h.Store, h.Hub)}
	o.workspc = [3]string{"/w/a", "/w/" + strings.Repeat("b", pad), "/w/c"}
	for i := range o.ids {
		o.ids[i] = createConversationInWorkspace(t, h.Store, o.workspc[i])
	}
	// The listing walks the latest turn first: a, then b, then c.
	for _, i := range []int{2, 1, 0} {
		o.tips[i] = addTurns(t, h.Store, o.ids[i], 1)
	}
	o.r = o.s.raw()
	o.r.hello()
	return o
}

// Acceptance line 16, through the control socket: an item that fits a frame
// only without its tip does not fit. The items before it are returned as a
// shorter page, the walk is answered frame at it, and the conversation after
// it, whose own item fits, is not reached.
func TestConversationsNeverLeavesTipOffToFitThroughTheSocket(t *testing.T) {
	// Measure the reply that carries b alone with a cursor on a throwaway
	// server that does the same steps, so every member weighs the same.
	probe := buildTipOverfill(t, 100)
	_, afterA := probe.r.listBody(`{"limit":1}`)
	probe.s.resetFrames()
	probe.r.listBody(`{"limit":1,"cursor":` + jsonString(afterA) + `}`)
	whole := int(probe.s.maxFrame())
	pad := 100 + wire.MaxFrameBytes - whole
	tipMember := len(`,"tip":` + jsonString(probe.tips[1]))

	// At the bound b fits whole, with its tip.
	fit := buildTipOverfill(t, pad)
	_, afterA = fit.r.listBody(`{"limit":1}`)
	fit.s.resetFrames()
	items, cursor := fit.r.listBody(`{"limit":1,"cursor":` + jsonString(afterA) + `}`)
	if got := int(fit.s.maxFrame()); got != wire.MaxFrameBytes || len(items) != 1 || cursor == "" {
		t.Fatalf("fixture: %d items, cursor %q, frame %d; want b whole with a cursor in exactly %d bytes", len(items), cursor, got, wire.MaxFrameBytes)
	}
	if tip, ok := rawString(t, items[0], "tip"); !ok || tip != fit.tips[1] {
		t.Fatalf("tip of b = %q, %v; want %q", tip, ok, fit.tips[1])
	}

	// The bare form drops the name member, which this default listing carries
	// as null. One byte more than that, and the bare form with its tip is over
	// the bound and within it without: the tip is the only member that tips
	// it over.
	if wire.MaxFrameBytes+1-tipMember > wire.MaxFrameBytes {
		t.Fatal("fixture: without its tip the item is still over the bound")
	}
	o := buildTipOverfill(t, pad+len(`,"name":null`)+1)
	items, cursor = o.r.listBody(`{}`)
	if ids := itemIDs(items); len(ids) != 1 || ids[0] != o.ids[0] || cursor == "" {
		t.Fatalf("first page = %v, cursor %q; want only a, with a cursor", ids, cursor)
	}
	if tip, ok := rawString(t, items[0], "tip"); !ok || tip != o.tips[0] {
		t.Fatalf("tip of a = %q, %v; want %q", tip, ok, o.tips[0])
	}
	o.r.sendRaw(`"n"`, wire.RequestConversations, `{"cursor":`+jsonString(cursor)+`}`)
	o.r.wantError(wire.ErrorCodeFrame)

	// c, after b, fits on its own and is not reached by the walk.
	items, _ = o.r.listBody(`{"workspace":` + jsonString(o.workspc[2]) + `}`)
	if ids := itemIDs(items); len(ids) != 1 || ids[0] != o.ids[2] {
		t.Fatalf("c alone = %v", ids)
	}
	if tip, ok := rawString(t, items[0], "tip"); !ok || tip != o.tips[2] {
		t.Fatalf("tip of c = %q, %v; want %q", tip, ok, o.tips[2])
	}
}

// Acceptance line 16, through the control socket: a conversation with no turn
// is sent without a tip.
func TestConversationsEmptyRootHasNoTipOnTheWire(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	id := createConversationInWorkspace(t, h.Store, "/w/e")
	r := s.raw()
	r.hello()
	items, _ := r.listBody(`{}`)
	if ids := itemIDs(items); len(ids) != 1 || ids[0] != id {
		t.Fatalf("items = %v", ids)
	}
	if _, ok := items[0]["tip"]; ok {
		t.Fatal("tip on a conversation with no turn")
	}
}

// Acceptance line 16, through the control socket: a conversation whose
// conversation reply is refused frame still has its tip in conversations,
// where its item and every item before it fit.
func TestConversationsTipOfAConversationRefusedFrame(t *testing.T) {
	h := newHarness(t)
	s := serve(t, h.Engine, h.Store, h.Hub)
	big := createConversationInWorkspace(t, h.Store, "/w/big")
	small := createConversationInWorkspace(t, h.Store, "/w/small")
	r := s.raw()
	r.hello()

	// Turns are added until the reply is over the bound; the size of what a
	// batch adds says how many more it takes.
	var last string
	refused := false
	batch, sent := 500, 0
	for round := 0; round < 20 && !refused; round++ {
		last = addTurns(t, h.Store, big, batch)
		sent += batch
		r.sendRaw(`"n"`, wire.RequestConversation, `{"id":`+jsonString(big)+`}`)
		f := r.read()
		switch f.Type {
		case "error":
			var e wire.Error
			if err := json.Unmarshal(f.Body, &e); err != nil || e.Code != wire.ErrorCodeFrame {
				t.Fatalf("error = %s, want %s", f.Body, wire.ErrorCodeFrame)
			}
			refused = true
		case "reply":
			perTurn := len(f.Body)/sent + 1
			batch = (wire.MaxFrameBytes-len(f.Body))/perTurn + 1
		default:
			t.Fatalf("frame = %s %s", f.Type, f.Body)
		}
	}
	if !refused {
		t.Fatal("fixture: the conversation reply never reached the frame bound")
	}
	// The small conversation is later in the list than none: give it the latest turn.
	smallTip := addTurns(t, h.Store, small, 1)

	items, _ := r.listBody(`{}`)
	want := map[string]string{small: smallTip, big: last}
	if len(items) != len(want) {
		t.Fatalf("%v, want %d items", itemIDs(items), len(want))
	}
	for _, it := range items {
		id, _ := rawString(t, it, "id")
		if tip, ok := rawString(t, it, "tip"); !ok || tip != want[id] {
			t.Errorf("tip of %s = %q, %v; want %q", id, tip, ok, want[id])
		}
	}
}
