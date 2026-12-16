package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// createdWithNoTurn makes a conversation with conversation_create from another
// connection and returns its id.
func createdWithNoTurn(t *testing.T, r *convRig, creationID, name string) string {
	t.Helper()
	req := wire.ConversationCreateRequest{CreationID: creationID}
	if name != "" {
		req.Name = &name
	}
	ws := "/ws/here"
	req.Workspace = &ws
	reply, err := dial(t, r.paths).CreateConversation(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return reply.ConversationID
}

func TestConversationRowWithNoTurnDrawsDashAndEmptyPreview(t *testing.T) {
	a := chatApp(t)
	row := a.conversationRow(wire.ConversationSummary{ID: "abcdef0123456789"})
	if want := "  abcdef01  -  0 turns  "; strings.TrimRight(row, " ") != strings.TrimRight(want, " ") {
		t.Errorf("row = %q, want %q", row, want)
	}
}

// v24 section 6, case 14b, by the path a key press takes.
func TestNameInAConversationWithNoTurnOpenedBySwitch(t *testing.T) {
	r := startConvRig(t, 1)
	id := createdWithNoTurn(t, r, "create-1", "")
	other := createdWithNoTurn(t, r, "create-2", "Named")

	r.command("/switch "+id[:8], "switched to conversation "+id[:8], "0 turns")
	r.until("the opening's read", func(string) bool { _, ok := r.app.nameSeqs[id]; return ok })
	if r.app.conversationID != id || r.app.convTurns != 0 {
		t.Fatalf("open %q with %d turns", r.app.conversationID, r.app.convTurns)
	}

	r.command("/name", "has no name")
	r.command("/name Fresh", "is now named Fresh")
	if got := storedName(t, r, id); got != "Fresh" {
		t.Fatalf("stored name %q", got)
	}
	r.command("/name", "is named Fresh")
	r.command("/name --clear", "has no name now")
	if got := storedName(t, r, id); got != "<none>" {
		t.Fatalf("stored name %q after --clear", got)
	}

	// After /new, /name is refused as v21 has it, and nothing is sent.
	r.command("/new", "new conversation")
	for _, line := range []string{"/name x", "/name", "/name --clear"} {
		r.app.refusal, r.app.panel = "", nil
		r.typeLine(line)
		if got := nameNotice(r.app); !strings.Contains(got, "no conversation yet") {
			t.Fatalf("%q said %q", line, got)
		}
	}
	if got := storedName(t, r, id); got != "<none>" {
		t.Fatalf("a name %q was sent after /new", got)
	}

	// /switch to a named conversation with no turn shows its name before any submit.
	r.typeLine("/switch " + other[:8])
	r.until("the name shown", func(v string) bool {
		return r.app.conversationID == other && strings.Contains(r.app.conversationLine(80, ""), "Named")
	})
}

// Opening one by the list, and a submit goes to it.
func TestListOpensAConversationWithNoTurnAndSubmitGoesToIt(t *testing.T) {
	r := startConvRig(t, 2)
	id := createdWithNoTurn(t, r, "create-1", "Empty one")
	r.command("/conversations", id[:8], "Empty one")
	rows := r.app.conv.visible()
	idx := -1
	for i, c := range rows {
		if c.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("the conversation is not listed")
	}
	if line := r.app.conversationRow(rows[idx]); !strings.Contains(line, "  -  0 turns  ") {
		t.Errorf("row = %q", line)
	}
	for r.app.conv.sel < idx {
		r.send(tea.KeyMsg{Type: tea.KeyDown})
	}
	r.send(tea.KeyMsg{Type: tea.KeyEnter})
	r.until("the switch", func(string) bool { return r.app.conversationID == id })
	r.until("the name", func(string) bool { return r.app.convNameKnown })
	if got := r.app.conversationLine(80, ""); !strings.Contains(got, "Empty one") {
		t.Errorf("header %q lacks the name", got)
	}
	runTurn(t, r.driver, "first question")
	if r.app.conversationID != id {
		t.Errorf("the submit went to %q, want %q", r.app.conversationID, id)
	}
}
