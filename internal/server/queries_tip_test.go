package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance line 16: each item carries the tip, in the default and the
// inclusive listing, with and without names; none for a conversation without
// a turn.
func TestListConversationsCarriesTipInEveryForm(t *testing.T) {
	store, root, child, turn := forkedStore(t)
	empty, err := store.CreateConversation(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{root: turn, child: turn, empty: ""}
	for _, names := range []bool{false, true} {
		for _, include := range []bool{false, true} {
			reply, err := listConversations(store, "r", nil, "", 50, names, include)
			if err != nil {
				t.Fatal(err)
			}
			if len(reply.Items) != len(want) {
				t.Fatalf("names=%v include=%v: %d items", names, include, len(reply.Items))
			}
			for _, it := range reply.Items {
				if it.Tip != want[it.ID] {
					t.Errorf("names=%v include=%v: item %s tip = %q, want %q", names, include, it.ID, it.Tip, want[it.ID])
				}
			}
		}
	}
}

// Acceptance line 16: the conversation reply gives the same turn, as the last
// item of turns for a root with turns and as parent.turn_id for a child with none.
func TestConversationReplyGivesTheTipOfTheListing(t *testing.T) {
	store, root, child, _ := forkedStore(t)
	openState := func(string) (string, error) { return "", nil }
	list, err := listConversations(store, "r", nil, "", 50, false, false)
	if err != nil {
		t.Fatal(err)
	}
	tips := map[string]string{}
	for _, it := range list.Items {
		tips[it.ID] = it.Tip
	}
	r, err := getConversation(store, openState, "r", root)
	if err != nil || len(r.Turns) == 0 || r.Turns[len(r.Turns)-1].ID != tips[root] {
		t.Fatalf("root reply = %+v, %v; want last turn %q", r, err, tips[root])
	}
	c, err := getConversation(store, openState, "r", child)
	if err != nil || len(c.Turns) != 0 || c.Parent == nil || c.Parent.TurnID != tips[child] {
		t.Fatalf("child reply = %+v, %v; want parent.turn_id %q", c, err, tips[child])
	}
}

// Acceptance line 16: an item that fits a frame only without its tip does not
// fit. The items before it are a shorter page, the walk is answered frame at
// it, and a later item whose own item fits is not reached.
func TestFitConversationsPageNeverLeavesTipOffToFit(t *testing.T) {
	const id = "req-1"
	tip := strings.Repeat("t", 40)
	item := func(label string, pad int, withTip bool) wire.ConversationSummary {
		ws := strings.Repeat("w", pad)
		it := wire.ConversationSummary{ID: label, Workspace: &ws}
		if withTip {
			it.Tip = tip
		}
		return it
	}
	alone := func(it wire.ConversationSummary) bool {
		return replyFits(id, &wire.ConversationsReply{Items: []wire.ConversationSummary{it}})
	}
	// The largest padding at which the item fits alone without its tip.
	lo, hi := 0, wire.MaxFrameBytes
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if alone(item("b", mid, false)) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	big := item("b", lo, true)
	if !alone(item("b", lo, false)) || alone(big) {
		t.Fatal("fixture: the item must fit alone only without its tip")
	}
	items := []wire.ConversationSummary{item("a", 10, true), big, item("c", 10, true)}
	cursors := []string{"after-a", "after-b", "after-c"}

	page, err := fitConversationsPage(id, items, cursors, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "a" || page.NextCursor == nil || *page.NextCursor != "after-a" {
		t.Fatalf("page = %+v, %v; want the item before it, resuming after it", page, err)
	}
	if page.Items[0].Tip != tip {
		t.Fatal("tip left off a kept item")
	}
	// The walk reaches the item: frame, and the item after it is not reached.
	if _, err := fitConversationsPage(id, items[1:], cursors[1:], ""); !errors.Is(err, errReplyTooLarge) {
		t.Fatalf("walk at the item = %v, want errReplyTooLarge", err)
	}
	// Alone with every member it may go without, it still keeps its tip.
	hidden := false
	big.Hidden, big.Name = &hidden, wire.ListedName{Listed: true}
	if _, err := fitConversationsPage(id, []wire.ConversationSummary{big}, []string{"x"}, ""); !errors.Is(err, errReplyTooLarge) {
		t.Fatalf("alone = %v, want errReplyTooLarge", err)
	}
	// An item that fits whole is sent with its tip.
	if got, ok := reduceToFitAlone(id, item("a", 10, true), ""); !ok || got.Tip != tip {
		t.Fatalf("reduceToFitAlone = %+v, %v; want tip kept", got, ok)
	}
}
