package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/wire"
)

// The reference frames of v6 addendum 8: the loading row with a turn submitted during the
// load below it, the reveal with one unread record among the turns, and the loading row in
// plain mode under addendum 6's fallback rule.

func TestLoadingRowSubmittedTurnFrame80x24Golden(t *testing.T) {
	a := chatRig(t, 80, 24)
	asciiProfile(t)
	a.terminalCapabilities.Color = false
	a.workDir = "/work"
	seq := openHeld(a, "convB", "t1", "t2", "t3")
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	a.input.SetValue("next question")
	if _, cmd := a.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
		t.Fatal("submit sent nothing")
	}
	var sub submission
	for id := range a.submitsOut {
		sub = submission{id: id, input: "next question", opening: a.opening, openingSet: true}
	}
	conv := "convB"
	sub.conversationID = &conv
	a.Update(submitMsg{sub: sub, turnID: "tnew", conversationID: "convB"})
	f := frameOf(a)
	wantLoadingRow(t, a, 1, 3)
	if strings.Index(f, "loading conversation") > strings.Index(f, "next question") {
		t.Fatalf("the submitted turn is not below the loading row:\n%s", f)
	}
	assertGolden(t, "loading-row-submitted-turn-80x24", f)
}

func TestLoadingRevealRecordNotReadFrame80x24Golden(t *testing.T) {
	a := chatRig(t, 80, 24)
	asciiProfile(t)
	a.terminalCapabilities.Color = false
	a.workDir = "/work"
	seq := openHeld(a, "convB", "t1", "t2", "t3")
	for _, id := range []string{"t1", "t2", "t3"} {
		a.inputs[id] = "question-" + id
	}
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	failRead(a, "t2", seq["t2"])
	landRead(a, "t3", seq["t3"], recordOf(a, "appliable"))
	f := wantNoLoading(t, a)
	if strings.Count(f, "turn t2: record not read") != 1 || drawnTurns(f) != 2 {
		t.Fatalf("want two turns and one unread row:\n%s", f)
	}
	assertGolden(t, "loading-reveal-record-not-read-80x24", f)
}

func TestLoadingRowPlainFallbackRuleFrame80x24Golden(t *testing.T) {
	a := chatRig(t, 80, 24)
	asciiProfile(t)
	a.terminalCapabilities.Color = false
	a.workDir = "/work"
	openHeld(a, "convB", "t1", "t2", "t3")
	if hs := a.layout(); hs.Rules != 2 {
		t.Fatalf("layout %+v does not draw the fallback rules", hs)
	}
	f := frameOf(a)
	if ansiStrip(f) != f {
		t.Errorf("plain frame holds escape sequences: %q", f)
	}
	rows := strings.Split(f, "\n")
	if rows[2] != strings.Repeat("─", 80) || strings.TrimSpace(rows[3]) != "loading conversation: 0 of 3 turns" {
		t.Fatalf("the loading row is not directly below the fallback rule:\n%s", f)
	}
	assertGolden(t, "loading-row-plain-80x24", f)
}

// Deliverable 4: the /hide transition of v22 to a new conversation during a first load
// abandons it: no loading row in the next frame, and the held reply draws nothing later.
func TestFirstLoadHideTransitionDrawsNoRowAndNothingLater(t *testing.T) {
	a := chatRig(t, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	wantLoading(t, a, 0, 2)
	a.Update(hideReplyMsg{conv: "convB", hide: true, opening: a.opening, cl: a.cl,
		reply: wire.ConversationHiddenReply{ID: "convB", Hidden: true, Seq: 1}})
	if a.conversationID != "" {
		t.Fatalf("the hide did not leave the conversation: %q", a.conversationID)
	}
	before := wantNoLoading(t, a)
	first, atBottom := a.layoutChat().first, a.chatFollow.AtBottom()
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	failRead(a, "t2", seq["t2"])
	got := wantNoLoading(t, a)
	if drawnTurns(got) != 0 || strings.Contains(got, "record not read") {
		t.Fatalf("a held reply drew something:\n%s\nbefore:\n%s", got, before)
	}
	if a.layoutChat().first != first || a.chatFollow.AtBottom() != atBottom {
		t.Fatal("a held reply moved the chat")
	}
}
