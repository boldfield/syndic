package server

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func summaries(n, pad int) ([]wire.ConversationSummary, []string) {
	items := make([]wire.ConversationSummary, n)
	cursors := make([]string, n)
	for i := range items {
		ws := strings.Repeat("w", pad)
		items[i] = wire.ConversationSummary{ID: string(rune('a' + i)), Workspace: &ws}
		cursors[i] = "snap," + items[i].ID
	}
	return items, cursors
}

// TestFitConversationsPageBoundary pins the trim to the exact encoded frame:
// a page whose frame is exactly MaxFrameBytes is sent whole, one byte more is
// cut after the last item that fits, with the cursor of that item.
func TestFitConversationsPageBoundary(t *testing.T) {
	const id = "req-1"
	// Find the largest padding of the last of three items that still fits.
	fits := func(pad int) bool {
		items, _ := summaries(3, 100)
		ws := strings.Repeat("w", pad)
		items[2].Workspace = &ws
		return replyFits(id, &wire.ConversationsReply{Items: items})
	}
	lo, hi := 0, wire.MaxFrameBytes
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fits(mid) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	build := func(pad int) ([]wire.ConversationSummary, []string) {
		items, cursors := summaries(3, 100)
		ws := strings.Repeat("w", pad)
		items[2].Workspace = &ws
		return items, cursors
	}

	items, cursors := build(lo)
	reply, err := fitConversationsPage(id, items, cursors, "")
	if err != nil || len(reply.Items) != 3 || reply.NextCursor != nil {
		t.Fatalf("exact fit = %+v, %v; want all 3 items and no cursor", reply, err)
	}
	f, _ := wire.NewReply(id, reply)
	f.V = wire.ProtocolVersion
	data, _ := json.Marshal(f)
	if got := len(data) + 1; got != wire.MaxFrameBytes {
		t.Fatalf("boundary frame is %d bytes, want exactly %d", got, wire.MaxFrameBytes)
	}

	items, cursors = build(lo + 1)
	reply, err = fitConversationsPage(id, items, cursors, "")
	if err != nil || len(reply.Items) != 2 || reply.NextCursor == nil || *reply.NextCursor != cursors[1] {
		t.Fatalf("one byte over = %+v, %v; want 2 items resuming after the second", reply, err)
	}

	// An upstream next cursor is kept when nothing is cut.
	items, cursors = summaries(2, 10)
	reply, err = fitConversationsPage(id, items, cursors, "more")
	if err != nil || len(reply.Items) != 2 || reply.NextCursor == nil || *reply.NextCursor != "more" {
		t.Fatalf("untrimmed page = %+v, %v", reply, err)
	}
}

func TestFitConversationsPageSingleOversizedItem(t *testing.T) {
	items, cursors := summaries(3, 1)
	big := strings.Repeat("w", wire.MaxFrameBytes)
	items[0].Workspace = &big
	if _, err := fitConversationsPage("r", items, cursors, ""); !errors.Is(err, errReplyTooLarge) {
		t.Fatalf("oversized first item: err = %v, want errReplyTooLarge", err)
	}
}

// nextPtr is the next_cursor of a page: nil when there is none.
func nextPtr(next string) *string {
	if next == "" {
		return nil
	}
	return &next
}

// bareItemOfSize is an item with neither name nor hidden whose reply, alone
// on its page, is exactly MaxFrameBytes minus slack bytes.
func bareItemOfSize(slack int, next string) wire.ConversationSummary {
	item := func(pad int) wire.ConversationSummary {
		ws := strings.Repeat("w", pad)
		return wire.ConversationSummary{ID: "a", Workspace: &ws}
	}
	lo, hi := 0, wire.MaxFrameBytes
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if replyFits("req-1", &wire.ConversationsReply{Items: []wire.ConversationSummary{item(mid)}, NextCursor: nextPtr(next)}) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return item(lo - slack)
}

// v22 section 3, "conversations, the inclusive listing": an item that, alone on
// its page, does not fit with both members is tried with name only, then with
// hidden only, then with neither; the first that fits is sent.
func TestDropMembersThatDoNotFitTriesNameThenHiddenThenNeither(t *testing.T) {
	const id = "req-1"
	longName := strings.Repeat("n", 60)
	for _, next := range []string{"", "0,-1,h,an-id"} {
		for _, tc := range []struct {
			label                string
			slack                int // bytes the bare item leaves under the bound
			name                 *string
			wantName, wantHidden bool
			wantFrame            bool
		}{
			{"only name fits (null)", 12, nil, true, false, false},
			{"only hidden fits", 15, &longName, false, true, false},
			{"both fit singly, not together: sent with name", 20, nil, true, false, false},
			{"neither fits: sent bare", 5, nil, false, false, false},
			{"the bare form does not fit", -1, nil, false, false, true},
		} {
			t.Run(tc.label+" next="+next, func(t *testing.T) {
				item := bareItemOfSize(tc.slack, next)
				if tc.slack < 0 {
					ws := *item.Workspace + strings.Repeat("w", -tc.slack)
					item.Workspace = &ws
				}
				hidden := false
				item.Name = wire.ListedName{Listed: true, Text: tc.name}
				item.Hidden = &hidden
				items := []wire.ConversationSummary{item}
				dropMembersThatDoNotFit(id, items, []string{"c"}, next)
				if tc.wantFrame {
					if _, err := fitConversationsPage(id, items, []string{"c"}, next); !errors.Is(err, errReplyTooLarge) {
						t.Fatalf("fit = %v, want errReplyTooLarge", err)
					}
					return
				}
				reply, err := fitConversationsPage(id, items, []string{"c"}, next)
				if err != nil || len(reply.Items) != 1 {
					t.Fatalf("fit = %+v, %v", reply, err)
				}
				got := reply.Items[0]
				if got.Name.Listed != tc.wantName || (got.Hidden != nil) != tc.wantHidden {
					t.Fatalf("item sent with name %v, hidden %v; want name %v, hidden %v", got.Name.Listed, got.Hidden != nil, tc.wantName, tc.wantHidden)
				}
			})
		}
	}
}

// No member is left out of items that share a page: when they all fit, they
// are sent whole.
func TestDropMembersThatDoNotFitLeavesItemsThatFit(t *testing.T) {
	items, cursors := summaries(3, 10)
	hidden := true
	for i := range items {
		items[i].Hidden = &hidden
		items[i].Name = wire.ListedName{Listed: true}
	}
	dropMembersThatDoNotFit("req-1", items, cursors, "")
	for _, it := range items {
		if it.Hidden == nil || !it.Name.Listed {
			t.Fatalf("an item that fits lost a member: %+v", it)
		}
	}
}
