package server_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
)

func hiddenRows(t *testing.T, h *enginetest.Harness) int {
	t.Helper()
	var n int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM conversation_hidden`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// v22 section 6, "A submit", last line: through the control socket, opening,
// reading and naming a hidden conversation leave it hidden, and only a
// submit admitted to it shows it again.
func TestSocketOpeningReadingNamingKeepHiddenUntilSubmit(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText)},
		"reviewer": {approve(), approve()},
	}
	h := enginetest.New(t, enginetest.RosterTOML, scripts)
	s := serve(t, h.Engine, h.Store, h.Hub)
	c := s.dial()
	ctx := ctxT(t)

	first, err := c.Submit(ctx, reviewReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, first.TurnID)
	conv := first.ConversationID
	if n := hiddenRows(t, h); n != 0 {
		t.Fatalf("creating submit stored %d rows", n)
	}
	hiddenReply, err := c.SetConversationHidden(ctx, conv, true)
	if err != nil || !hiddenReply.Hidden {
		t.Fatalf("hide = %+v, %v", hiddenReply, err)
	}
	wantStillHidden := func(step string) {
		t.Helper()
		got, err := c.ConversationHidden(ctx, conv)
		if err != nil || !got.Hidden || got.Seq != hiddenReply.Seq || hiddenRows(t, h) != 1 {
			t.Fatalf("after %s: %+v, %v, rows %d", step, got, err, hiddenRows(t, h))
		}
	}
	wantStillHidden("hiding")

	if _, err := c.Conversation(ctx, conv); err != nil {
		t.Fatal(err)
	}
	wantStillHidden("opening")
	if _, err := c.ConversationName(ctx, conv); err != nil {
		t.Fatal(err)
	}
	wantStillHidden("reading the name")
	if _, err := c.SetConversationName(ctx, conv, "renamed"); err != nil {
		t.Fatal(err)
	}
	wantStillHidden("naming")

	second, err := c.SubmitToConversation(ctx, conv, reviewReq("s2"))
	if err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, h, second.TurnID)
	got, err := c.ConversationHidden(ctx, conv)
	if err != nil || got.Hidden || hiddenRows(t, h) != 2 {
		t.Fatalf("after the submit: %+v, %v, rows %d", got, err, hiddenRows(t, h))
	}
}
