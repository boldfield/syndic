package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// TestConversationReplyBoundWithSandboxOptOut puts the reply of a conversation
// that has the opt-out at the frame bound: the member adds to its size, and the
// request id is padded until the reply is exactly MaxFrameBytes (sent whole)
// and one byte over (errReplyTooLarge). v26 delta, section 3, "Where else it is
// returned".
func TestConversationReplyBoundWithSandboxOptOut(t *testing.T) {
	store, root, _, _ := forkedStore(t)
	openState := func(string) (string, error) { return "", nil }
	if _, err := store.ChangeConversationSandbox(root, true); err != nil {
		t.Fatal(err)
	}
	reply, err := getConversation(store, openState, "r", root)
	if err != nil {
		t.Fatal(err)
	}
	if !reply.SandboxOptOut {
		t.Fatalf("reply = %+v, want the opt-out", reply)
	}
	bare := *reply
	bare.SandboxOptOut = false
	if size(t, "r", &bare) >= size(t, "r", reply) {
		t.Fatal("the opt-out adds nothing to the size of the reply")
	}
	exact := strings.Repeat("i", wire.MaxFrameBytes-size(t, "i", reply)+1)
	if got, err := getConversation(store, openState, exact, root); err != nil || !got.SandboxOptOut {
		t.Fatalf("reply of exactly the bound = %+v, %v", got, err)
	}
	if _, err := getConversation(store, openState, exact+"i", root); !errors.Is(err, errReplyTooLarge) {
		t.Fatalf("reply one byte over the bound = %v, want errReplyTooLarge", err)
	}
	// A conversation whose newest row removes the opt-out omits it, and so
	// the same request id fits.
	if _, err := store.ChangeConversationSandbox(root, false); err != nil {
		t.Fatal(err)
	}
	got, err := getConversation(store, openState, exact+"i", root)
	if err != nil || got.SandboxOptOut {
		t.Fatalf("reply after removal = %+v, %v", got, err)
	}
}

// TestConversationsPageBoundWithSandboxOptOut is the same for a page: an item
// with the opt-out, alone on its page, is sent whole at exactly the bound and
// is errReplyTooLarge one byte over; the member is never dropped to fit.
func TestConversationsPageBoundWithSandboxOptOut(t *testing.T) {
	const id = "req-1"
	build := func(pad int) []wire.ConversationSummary {
		items, _ := summaries(1, pad)
		items[0].SandboxOptOut = true
		return items
	}
	lo, hi := 0, wire.MaxFrameBytes
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if replyFits(id, &wire.ConversationsReply{Items: build(mid)}) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	page, err := fitConversationsPage(id, build(lo), []string{"c"}, "")
	if err != nil || len(page.Items) != 1 || !page.Items[0].SandboxOptOut {
		t.Fatalf("item of exactly the bound = %+v, %v", page, err)
	}
	if size(t, id, page) != wire.MaxFrameBytes {
		t.Fatalf("fixture is %d bytes, want %d", size(t, id, page), wire.MaxFrameBytes)
	}
	if _, err := fitConversationsPage(id, build(lo+1), []string{"c"}, ""); !errors.Is(err, errReplyTooLarge) {
		t.Fatalf("item one byte over the bound = %v, want errReplyTooLarge", err)
	}
	// Without the member the same item is smaller and fits.
	bare := build(lo + 1)
	bare[0].SandboxOptOut = false
	if _, err := fitConversationsPage(id, bare, []string{"c"}, ""); err != nil {
		t.Fatalf("item without the opt-out: %v", err)
	}
}
