package server

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// forkedStore holds a root with one terminal turn and a child forked at it.
func forkedStore(t *testing.T) (store *journal.Store, root, child, turn string) {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store = journal.NewStore(db)
	run, _, err := store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if root, err = store.CreateConversation(nil); err != nil {
		t.Fatal(err)
	}
	err = store.Tx(func(tx *journal.Tx) (err error) {
		turn, err = tx.CreateTurnWithConversation(run, "review", nil, root)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetTurnTerminal(turn, "approved"); err != nil {
		t.Fatal(err)
	}
	err = store.Tx(func(tx *journal.Tx) (err error) {
		child, err = tx.CreateConversationFor(journal.ConversationCreation{CreationID: "k", CreationHash: "h", ForkTurnID: &turn})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return store, root, child, turn
}

// TestConversationReplyBoundWithParent puts the reply of a child at the frame
// bound: parent and inherited add to its size, and the request id is padded
// until the reply is exactly MaxFrameBytes (sent whole) and one byte over
// (errReplyTooLarge).
func TestConversationReplyBoundWithParent(t *testing.T) {
	store, root, child, turn := forkedStore(t)
	openState := func(string) (string, error) { return "", nil }

	reply, err := getConversation(store, openState, "r", child)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Parent == nil || reply.Parent.ConversationID != root || reply.Parent.TurnID != turn ||
		reply.Inherited == nil || *reply.Inherited != 1 || len(reply.Turns) != 0 {
		t.Fatalf("child reply = %+v", reply)
	}
	bare := *reply
	bare.Parent, bare.Inherited = nil, nil
	if size(t, "r", &bare) >= size(t, "r", reply) {
		t.Fatal("parent and inherited add nothing to the size of the reply")
	}

	exact := strings.Repeat("i", wire.MaxFrameBytes-size(t, "i", reply)+1)
	if got, err := getConversation(store, openState, exact, child); err != nil || got.Parent == nil {
		t.Fatalf("reply of exactly the bound = %+v, %v", got, err)
	}
	if size(t, exact, reply) != wire.MaxFrameBytes {
		t.Fatalf("fixture is %d bytes, want %d", size(t, exact, reply), wire.MaxFrameBytes)
	}
	if _, err := getConversation(store, openState, exact+"i", child); !errors.Is(err, errReplyTooLarge) {
		t.Fatalf("reply one byte over the bound = %v, want errReplyTooLarge", err)
	}
	// The same request id fits the root's reply, which carries neither member.
	if _, err := getConversation(store, openState, exact+"i", root); err != nil {
		t.Fatalf("the root's reply of that request id: %v", err)
	}
}

func size(t *testing.T, id string, body any) int {
	t.Helper()
	f, err := wire.NewReply(id, body)
	if err != nil {
		t.Fatal(err)
	}
	f.V = wire.ProtocolVersion
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return len(data) + 1
}

// TestFitConversationsPageBoundaryWithParent is the boundary of
// TestFitConversationsPageBoundary with a parent on every item: a page of
// exactly the bound is sent whole, one byte over is cut by the rule that
// exists, and a parent is never dropped from an item alone on its page.
func TestFitConversationsPageBoundaryWithParent(t *testing.T) {
	const id = "req-1"
	parent := &wire.ConversationParent{ConversationID: "c-parent", TurnID: "t-fork"}
	build := func(pad int) ([]wire.ConversationSummary, []string) {
		items, cursors := summaries(3, 100)
		for i := range items {
			items[i].Parent = parent
		}
		ws := strings.Repeat("w", pad)
		items[2].Workspace = &ws
		return items, cursors
	}
	lo, hi := 0, wire.MaxFrameBytes
	for lo < hi {
		mid := (lo + hi + 1) / 2
		items, _ := build(mid)
		if replyFits(id, &wire.ConversationsReply{Items: items}) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	items, cursors := build(lo)
	reply, err := fitConversationsPage(id, items, cursors, "")
	if err != nil || len(reply.Items) != 3 || reply.NextCursor != nil {
		t.Fatalf("exact fit = %+v, %v; want all 3 items and no cursor", reply, err)
	}
	if got := size(t, id, reply); got != wire.MaxFrameBytes {
		t.Fatalf("boundary frame is %d bytes, want %d", got, wire.MaxFrameBytes)
	}
	items, cursors = build(lo + 1)
	reply, err = fitConversationsPage(id, items, cursors, "")
	if err != nil || len(reply.Items) != 2 || reply.NextCursor == nil || *reply.NextCursor != cursors[1] {
		t.Fatalf("one byte over = %+v, %v; want 2 items resuming after the second", reply, err)
	}
	for _, it := range reply.Items {
		if it.Parent == nil {
			t.Fatal("an item lost its parent")
		}
	}

	// Parent adds to an item's size: the same item without it fits where this one does not.
	bare, bareCursors := build(lo)
	for i := range bare {
		bare[i].Parent = nil
	}
	if !replyFits(id, &wire.ConversationsReply{Items: bare}) {
		t.Fatal("fixture without parent does not fit")
	}
	withParent, _ := build(lo)
	withParent[0].Parent = &wire.ConversationParent{ConversationID: strings.Repeat("p", 64), TurnID: "t"}
	reply, err = fitConversationsPage(id, withParent, bareCursors, "")
	if err != nil || len(reply.Items) >= 3 {
		t.Fatalf("a larger parent still fit: %d items, %v", len(reply.Items), err)
	}

	// An item that cannot fit alone is handled as now, with its parent kept.
	alone, _ := build(lo)
	big := strings.Repeat("w", wire.MaxFrameBytes)
	alone[0].Workspace = &big
	if _, err := fitConversationsPage(id, alone[:1], cursors[:1], ""); !errors.Is(err, errReplyTooLarge) {
		t.Fatalf("an item too large alone = %v, want errReplyTooLarge", err)
	}
	hidden, name := false, "n"
	one, _ := build(0)
	one[0].Hidden, one[0].Name = &hidden, wire.ListedName{Listed: true, Text: &name}
	reply, err = fitConversationsPage(id, one[:1], cursors[:1], "")
	if err != nil || reply.Items[0].Parent == nil {
		t.Fatalf("single item = %+v, %v; want its parent kept", reply, err)
	}
}
