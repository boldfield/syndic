package engine_test

import (
	"context"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	keyTrue  = "\n[tools.exec]\nconversation_opt_out = true\n"
	keyFalse = "\n[tools.exec]\nconversation_opt_out = false\n"
	noneKey  = "\n[tools.exec]\nsandbox = \"none\"\nconversation_opt_out = true\n"
)

func sandboxSet(id string, optOut bool) engine.ConversationSandboxChange {
	return engine.ConversationSandboxChange{ID: id, OptOut: &optOut}
}

func sandboxRead(id string) engine.ConversationSandboxChange {
	return engine.ConversationSandboxChange{ID: id}
}

func newConv(t *testing.T, e *engine.Engine, creationID string) string {
	t.Helper()
	reply, err := e.CreateConversation(engine.ConversationCreation{CreationID: creationID})
	if err != nil {
		t.Fatal(err)
	}
	return reply.ConversationID
}

func sandboxRows(t *testing.T, h *enginetest.Harness) (rows, events int) {
	t.Helper()
	db := h.DB.Conn()
	if err := db.QueryRow(`SELECT COUNT(*) FROM conversation_sandbox`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = ?`, wire.EventKindConversationSandboxChanged).Scan(&events); err != nil {
		t.Fatal(err)
	}
	return rows, events
}

// Section 4's table, as the one function CS-07 uses answers it.
func TestTurnSandboxStateTable(t *testing.T) {
	for _, tc := range []struct {
		sandbox     string
		key, optOut bool
		want        string
	}{
		{config.ExecSandboxNone, false, false, "none"},
		{config.ExecSandboxNone, true, true, "none"},
		{config.ExecSandboxNone, false, true, "none"},
		{config.ExecSandboxRequired, false, false, "required"},
		{config.ExecSandboxRequired, true, false, "required"},
		{config.ExecSandboxRequired, true, true, "none"},
		{config.ExecSandboxRequired, false, true, "required"},
	} {
		got := engine.TurnSandboxState(config.ExecSettings{Sandbox: tc.sandbox, ConversationOptOut: tc.key}, tc.optOut)
		if got != tc.want {
			t.Errorf("sandbox %s key %v opt-out %v: %s, want %s", tc.sandbox, tc.key, tc.optOut, got, tc.want)
		}
	}
}

// Lines 1 and 5: without the key a set to true is refused and writes nothing,
// a read says not permitted, and a set to false is accepted.
func TestConversationSandboxKeyFalse(t *testing.T) {
	for _, tail := range []string{"", keyFalse} {
		h := enginetest.New(t, enginetest.RosterTOML+tail, nil)
		conv := newConv(t, h.Engine, "c")
		read, err := h.Engine.ConversationSandbox(sandboxRead(conv))
		if err != nil || read.OptOut || read.Permitted || read.Seq != 0 || read.RosterSandbox != "required" || read.NextTurn != "required" || read.ConversationID != conv {
			t.Fatalf("read = %+v, %v", read, err)
		}
		_ = wantRefusal(t, func() error { _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); return err }(), wire.ErrorCodeSandboxOptOutNotPermitted)
		if rows, events := sandboxRows(t, h); rows != 0 || events != 0 {
			t.Fatalf("a refused set wrote %d rows and %d events", rows, events)
		}
		if reply, err := h.Engine.ConversationSandbox(sandboxSet(conv, false)); err != nil || reply != read {
			t.Fatalf("set false = %+v, %v", reply, err)
		}
	}
}

// Line 3: a set writes one row and one event; the same set again writes none
// and answers the same seq.
func TestConversationSandboxSetAndNoOp(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+keyTrue, nil)
	conv := newConv(t, h.Engine, "c")
	on, err := h.Engine.ConversationSandbox(sandboxSet(conv, true))
	if err != nil || !on.OptOut || on.Seq == 0 || !on.Permitted || on.NextTurn != "none" {
		t.Fatalf("set = %+v, %v", on, err)
	}
	if rows, events := sandboxRows(t, h); rows != 1 || events != 1 {
		t.Fatalf("rows %d events %d, want 1 and 1", rows, events)
	}
	again, err := h.Engine.ConversationSandbox(sandboxSet(conv, true))
	if err != nil || again != on {
		t.Fatalf("set again = %+v, %v; want %+v", again, err, on)
	}
	if rows, events := sandboxRows(t, h); rows != 1 || events != 1 {
		t.Fatalf("no-op wrote: rows %d events %d", rows, events)
	}
	off, err := h.Engine.ConversationSandbox(sandboxSet(conv, false))
	if err != nil || off.OptOut || off.Seq <= on.Seq || off.NextTurn != "required" {
		t.Fatalf("remove = %+v, %v", off, err)
	}
	// Removing what is not held writes nothing.
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, false)); err != nil {
		t.Fatal(err)
	}
	if rows, events := sandboxRows(t, h); rows != 2 || events != 2 {
		t.Fatalf("rows %d events %d, want 2 and 2", rows, events)
	}
	read, err := h.Engine.ConversationSandbox(sandboxRead(conv))
	if err != nil || read != off {
		t.Fatalf("read = %+v, %v; want %+v", read, err, off)
	}
}

// Line 4: busy, detail turn, naming the turn, while a turn is open in the
// conversation; accepted while the turn is open in another conversation.
// Line 6 and the carried review: the order of the refusals, and the refusals
// before the no-op.
func TestConversationSandboxBusyAndOrder(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+keyTrue, soloScriptN("a1"))
	other := newConv(t, h.Engine, "other")
	release := h.Hold("author")
	open, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)
	conv := open.ConversationID
	for _, optOut := range []bool{true, false} {
		we := wantRefusal(t, func() error { _, err := h.Engine.ConversationSandbox(sandboxSet(conv, optOut)); return err }(), wire.ErrorCodeBusy)
		if we.TurnID == nil || *we.TurnID != open.TurnID || we.Detail == nil || *we.Detail != "turn" {
			t.Fatalf("busy = %+v", we)
		}
	}
	if read, err := h.Engine.ConversationSandbox(sandboxRead(conv)); err != nil || read.OptOut {
		t.Fatalf("read while open = %+v, %v", read, err)
	}
	if reply, err := h.Engine.ConversationSandbox(sandboxSet(other, true)); err != nil || !reply.OptOut {
		t.Fatalf("set in another conversation = %+v, %v", reply, err)
	}
	if rows, _ := sandboxRows(t, h); rows != 1 {
		t.Fatalf("rows = %d, want only the other conversation's", rows)
	}
	release()
	wantEnd(t, h, open.TurnID, engine.StateSoloComplete, "solo_ok")
	if reply, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil || !reply.OptOut {
		t.Fatalf("set after the turn = %+v, %v", reply, err)
	}
}

func TestConversationSandboxOrderOfRefusals(t *testing.T) {
	// Key false: the key is refused before an open turn, and after the id.
	h := enginetest.New(t, enginetest.RosterTOML+keyFalse, soloScriptN("a1"))
	release := h.Hold("author")
	open, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)
	ask := func(id string, optOut bool) error {
		_, err := h.Engine.ConversationSandbox(sandboxSet(id, optOut))
		return err
	}
	_ = wantRefusal(t, ask(open.ConversationID, true), wire.ErrorCodeSandboxOptOutNotPermitted)
	_ = wantRefusal(t, ask("no-such-conversation", true), wire.ErrorCodeNotFound)
	_ = wantRefusal(t, ask(open.ConversationID, false), wire.ErrorCodeBusy)
	// A prefix is not a conversation.
	_ = wantRefusal(t, ask(open.ConversationID[:8], false), wire.ErrorCodeNotFound)
	if _, err := h.Engine.ConversationSandbox(sandboxRead(open.ConversationID[:8])); err == nil {
		t.Fatal("a read of a prefix succeeded")
	}
	release()
	wantEnd(t, h, open.TurnID, engine.StateSoloComplete, "solo_ok")

	// Stopping: before the conversation, after nothing a read has; a read is
	// answered.
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = wantRefusal(t, ask("no-such-conversation", true), wire.ErrorCodeStopping)
	_ = wantRefusal(t, ask(open.ConversationID, false), wire.ErrorCodeStopping)
	if read, err := h.Engine.ConversationSandbox(sandboxRead(open.ConversationID)); err != nil || read.OptOut {
		t.Fatalf("read while stopping = %+v, %v", read, err)
	}
	_ = wantRefusal(t, func() error { _, err := h.Engine.ConversationSandbox(sandboxRead("nope")); return err }(), wire.ErrorCodeNotFound)
}

// The carried line: a set of true for a conversation that already has the
// opt-out is refused at step 4 once the roster withdraws the key, and at step
// 5 while its turn is open; and a stored opt-out the roster does not permit
// reads next_turn required.
func TestConversationSandboxRefusalsBeforeNoOp(t *testing.T) {
	first := enginetest.New(t, enginetest.RosterTOML+keyTrue, nil)
	conv := newConv(t, first.Engine, "c")
	if _, err := first.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	second := enginetest.New(t, enginetest.RosterTOML+keyFalse, soloScriptN("a1"), enginetest.OnJournalOf(first))
	_ = wantRefusal(t, func() error { _, err := second.Engine.ConversationSandbox(sandboxSet(conv, true)); return err }(), wire.ErrorCodeSandboxOptOutNotPermitted)
	read, err := second.Engine.ConversationSandbox(sandboxRead(conv))
	if err != nil || !read.OptOut || read.Permitted || read.NextTurn != "required" {
		t.Fatalf("read = %+v, %v; want a stored opt-out not in force", read, err)
	}
	if off, err := second.Engine.ConversationSandbox(sandboxSet(conv, false)); err != nil || off.OptOut {
		t.Fatalf("remove = %+v, %v", off, err)
	}

	third := enginetest.New(t, enginetest.RosterTOML+keyTrue, soloScriptN("a1"), enginetest.OnJournalOf(second))
	if _, err := third.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	release := third.Hold("author")
	preset := "solo"
	open, err := third.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: &preset, ConversationID: &conv})
	if err != nil {
		t.Fatal(err)
	}
	third.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)
	_ = wantRefusal(t, func() error { _, err := third.Engine.ConversationSandbox(sandboxSet(conv, true)); return err }(), wire.ErrorCodeBusy)
	release()
	wantEnd(t, third, open.TurnID, engine.StateSoloComplete, "solo_ok")
}

// The carried line: under sandbox = "none" with the key true a set is stored
// and next_turn is none before and after.
func TestConversationSandboxUnderRosterNone(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+noneKey, nil)
	conv := newConv(t, h.Engine, "c")
	before, err := h.Engine.ConversationSandbox(sandboxRead(conv))
	if err != nil || before.NextTurn != "none" || before.RosterSandbox != "none" || !before.Permitted {
		t.Fatalf("read = %+v, %v", before, err)
	}
	after, err := h.Engine.ConversationSandbox(sandboxSet(conv, true))
	if err != nil || !after.OptOut || after.Seq == 0 || after.NextTurn != "none" {
		t.Fatalf("set = %+v, %v", after, err)
	}
	if rows, _ := sandboxRows(t, h); rows != 1 {
		t.Fatalf("rows = %d", rows)
	}
	// And the key false under none refuses the set, as the delta has it.
	h = enginetest.New(t, enginetest.RosterTOML+"\n[tools.exec]\nsandbox = \"none\"\n", nil)
	conv = newConv(t, h.Engine, "c")
	_ = wantRefusal(t, func() error { _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); return err }(), wire.ErrorCodeSandboxOptOutNotPermitted)
}
