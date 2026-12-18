package server_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// sandboxView is what the three reads say of one conversation's opt-out.
type sandboxView struct {
	sandbox, summary, reply bool
}

func readSandboxViews(t *testing.T, c *client.Client, id string) sandboxView {
	t.Helper()
	ctx := ctxT(t)
	var v sandboxView
	read, err := c.ConversationSandbox(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	v.sandbox = read.OptOut
	list, err := c.Conversations(ctx, nil, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list.Items {
		if item.ID == id {
			v.summary, found = item.SandboxOptOut, true
		}
	}
	if !found {
		t.Fatalf("conversation %s is not listed", id)
	}
	conv, err := c.Conversation(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	v.reply = conv.SandboxOptOut
	return v
}

// awaitTurnEnd blocks on the hub's events, not a clock, until the turn has a
// terminal state.
func awaitTurnEnd(t *testing.T, h *enginetest.Harness, turnID string) {
	t.Helper()
	sub, _, err := h.Hub.Subscribe(0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	ctx := ctxT(t)
	for {
		ev, err := sub.Next(ctx)
		if err != nil {
			t.Fatalf("turn %s never ended: %v", turnID, err)
		}
		if ev.Kind != wire.EventKindTurnState || ev.TurnID != turnID {
			continue
		}
		row, err := h.Store.GetTurn(turnID)
		if err != nil {
			t.Fatal(err)
		}
		if row.TerminalState != "" {
			return
		}
	}
}

// Lines 8 and 24 of section 10: a conversation made by a submit, by
// conversation_create and as a fork of one with the opt-out has none, by each
// of the three reads; the opt-out is carried where it is set and omitted where
// a newer row removes it. The restart is also checked here (line 7, first
// clause).
func TestConversationSandboxOptOutOnTheWire(t *testing.T) {
	scripts := map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText), enginetest.Reply(authorText)},
		"reviewer": {approve(), approve(), approve()},
	}
	h := enginetest.New(t, enginetest.RosterTOML+optOutRoster, scripts)
	s := serveWith(t, h.Engine, h.Store, h.Hub, nil)
	c := s.dial()
	ctx := ctxT(t)

	submitted, err := c.Submit(ctx, soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	awaitTurnEnd(t, h, submitted.TurnID)
	created := newConversation(t, c)
	none := sandboxView{}
	for name, id := range map[string]string{"submit": submitted.ConversationID, "conversation_create": created} {
		if got := readSandboxViews(t, c, id); got != none {
			t.Fatalf("conversation made by %s reads %+v, want no opt-out", name, got)
		}
	}

	if _, err := c.SetConversationSandbox(ctx, submitted.ConversationID, true); err != nil {
		t.Fatal(err)
	}
	if got := readSandboxViews(t, c, submitted.ConversationID); got != (sandboxView{true, true, true}) {
		t.Fatalf("parent with the opt-out reads %+v, want it on all three", got)
	}
	forkReply, err := c.CreateConversation(ctx, wire.ConversationCreateRequest{CreationID: "fork", FromTurn: &submitted.TurnID})
	if err != nil {
		t.Fatal(err)
	}
	fork := forkReply.ConversationID
	if got := readSandboxViews(t, c, fork); got != none {
		t.Fatalf("fork of a conversation with the opt-out reads %+v, want none", got)
	}
	if got := readSandboxViews(t, c, created); got != none {
		t.Fatalf("an unrelated conversation reads %+v after the parent's set", got)
	}

	// A newest row that removes the opt-out omits it everywhere.
	if _, err := c.SetConversationSandbox(ctx, created, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetConversationSandbox(ctx, created, false); err != nil {
		t.Fatal(err)
	}
	if got := readSandboxViews(t, c, created); got != none {
		t.Fatalf("conversation whose newest row removes the opt-out reads %+v", got)
	}

	// Line 7: after a restart the three reads say what they said.
	h.Crash()
	again := enginetest.New(t, enginetest.RosterTOML+optOutRoster, nil, enginetest.OnJournalOf(h))
	c2 := serveWith(t, again.Engine, again.Store, again.Hub, nil).dial()
	want := map[string]sandboxView{submitted.ConversationID: {true, true, true}, created: none, fork: none}
	for id, w := range want {
		if got := readSandboxViews(t, c2, id); got != w {
			t.Fatalf("after a restart %s reads %+v, want %+v", id, got, w)
		}
	}
}

// Line 7, second clause: the newest row is chosen by seq when two rows have
// equal set_at, and when the newest row's set_at is the earliest; the three
// reads agree, and agree again after a restart.
func TestConversationSandboxNewestBySeqOnTheWire(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+optOutRoster, nil)
	c := serveWith(t, h.Engine, h.Store, h.Hub, nil).dial()
	ctx := ctxT(t)
	id := newConversation(t, c)
	if _, err := c.SetConversationSandbox(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetConversationSandbox(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	conn := h.DB.Conn()
	if _, err := conn.Exec(`DROP TRIGGER conversation_sandbox_update_prevented`); err != nil {
		t.Fatal(err)
	}
	// Equal set_at on the opposite-state rows: the larger seq (off) wins.
	if _, err := conn.Exec(`UPDATE conversation_sandbox SET set_at = '2026-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	check := func(c *client.Client, wantOn bool, wantSeq int64) {
		t.Helper()
		read, err := c.ConversationSandbox(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if read.Seq != wantSeq {
			t.Fatalf("read seq = %d, want %d", read.Seq, wantSeq)
		}
		want := sandboxView{wantOn, wantOn, wantOn}
		if got := readSandboxViews(t, c, id); got != want {
			t.Fatalf("reads = %+v, want %+v", got, want)
		}
	}
	var offSeq int64
	if err := conn.QueryRow(`SELECT MAX(seq) FROM conversation_sandbox`).Scan(&offSeq); err != nil {
		t.Fatal(err)
	}
	check(c, false, offSeq)

	// A newest row (on) whose set_at is earlier than every other row's.
	_, err := c.SetConversationSandbox(ctx, id, true)
	if err != nil {
		t.Fatal(err)
	}
	var onSeq int64
	if err := conn.QueryRow(`SELECT MAX(seq) FROM conversation_sandbox`).Scan(&onSeq); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE conversation_sandbox SET set_at = '2020-01-01T00:00:00Z' WHERE seq = ?`, onSeq); err != nil {
		t.Fatal(err)
	}
	check(c, true, onSeq)

	h.Crash()
	again := enginetest.New(t, enginetest.RosterTOML+optOutRoster, nil, enginetest.OnJournalOf(h))
	check(serveWith(t, again.Engine, again.Store, again.Hub, nil).dial(), true, onSeq)
}
