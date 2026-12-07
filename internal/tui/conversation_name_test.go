package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/x/ansi"
)

const nameConvA = "0123456789abcdef"

func nameReply(id, name string, seq int64) conversationNameMsg {
	r := wire.ConversationNameReply{ID: id, Seq: seq}
	if name != "" {
		r.Name = &name
	}
	return conversationNameMsg{reply: r}
}

func nameApp(t *testing.T) *App {
	t.Helper()
	a := chatFollowApp(t)
	a.openConversation(nameConvA, nil)
	a.convTurns = 2
	return a
}

// widthFor is the width at which the line without a name and its right-hand
// part just fit, with one cell between.
func widthFor(a *App) int {
	info := "0 earlier · 0%"
	return ansi.StringWidth(a.conversationHeader()) + 1 + ansi.StringWidth(info)
}

func lineAt(a *App, w int) string {
	return ansi.Strip(a.conversationLine(w, "0 earlier · 0%"))
}

func TestNameShownAfterIdForOpenConversation(t *testing.T) {
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "plan", 1))
	if got, want := lineAt(a, 120), "conversation 01234567 plan, 2 turns · workspace /ws"; !strings.HasPrefix(got, want) {
		t.Fatalf("line %q, want prefix %q", got, want)
	}
}

func TestNameNeverDisplacesTheRightHandPart(t *testing.T) {
	a := nameApp(t)
	w := widthFor(a)
	a.Update(nameReply(nameConvA, "a long name for it", 1))
	got := lineAt(a, w)
	if got != lineAt(&App{conversationID: nameConvA, convTurns: 2, workDir: "/ws"}, w) {
		t.Fatalf("line %q at the width the nameless line just fits", got)
	}
	if !strings.HasSuffix(got, "0 earlier · 0%") || strings.Contains(got, "plan") || ansi.StringWidth(got) != w {
		t.Fatalf("line %q", got)
	}
}

func TestNameIsCutWithEllipsisKeepingTheRest(t *testing.T) {
	a := nameApp(t)
	w := widthFor(a) + 6
	a.Update(nameReply(nameConvA, "abcdefghijkl", 1))
	got := lineAt(a, w)
	want := "conversation 01234567 abcd…, 2 turns · workspace /ws 0 earlier · 0%"
	if got != want || ansi.StringWidth(got) != w {
		t.Fatalf("line %q, want %q", got, want)
	}
}

func TestNameWithEscapeIsDrawnAsSafeText(t *testing.T) {
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "x\x1b[31my\nz", 1))
	got := a.conversationLine(200, "i")
	if strings.ContainsAny(got, "\x1b\n") {
		t.Fatalf("raw control in %q", got)
	}
	if !strings.Contains(got, `x\x1b[31my\x0az`) {
		t.Fatalf("line %q lacks the escaped name", got)
	}
}

func TestLowerSeqDoesNotBringAnOldNameBack(t *testing.T) {
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "new", 5))
	a.Update(nameReply(nameConvA, "old", 3))
	if a.convName == nil || *a.convName != "new" {
		t.Fatalf("name %v after a lower seq", a.convName)
	}
	// Leave and return: the held seq stays, and the open name is read afresh.
	a.openConversation("", nil)
	a.openConversation("bbbbbbbbbbbb", nil)
	a.openConversation(nameConvA, nil)
	a.Update(nameReply(nameConvA, "old", 3))
	if a.convName != nil {
		t.Fatalf("old name %q came back after leaving and returning", *a.convName)
	}
	a.Update(nameReply(nameConvA, "new", 5))
	if a.convName == nil || *a.convName != "new" {
		t.Fatalf("name %v after an equal seq", a.convName)
	}
}

func TestReplyForAnotherConversationChangesNothingButKeepsSeq(t *testing.T) {
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "mine", 1))
	a.openConversation("", nil) // /new
	a.Update(nameReply(nameConvA, "late", 2))
	if a.convName != nil || strings.Contains(a.conversationLine(200, "i"), "late") {
		t.Fatalf("a reply after /new showed %v", a.convName)
	}
	a.openConversation("bbbbbbbbbbbb", nil) // /switch to B
	a.Update(nameReply(nameConvA, "later", 4))
	if a.convName != nil || a.refusal != "" {
		t.Fatalf("a reply for A while B is open: name %v, notice %q", a.convName, a.refusal)
	}
	if a.nameSeqs[nameConvA] != 4 {
		t.Fatalf("seq kept %d, want 4", a.nameSeqs[nameConvA])
	}
}

func TestNoNameBetweenNewAndFirstSubmit(t *testing.T) {
	a := nameApp(t)
	a.Update(nameReply(nameConvA, "plan", 1))
	a.openConversation("", nil)
	if a.convName != nil || strings.Contains(a.conversationLine(200, "i"), "plan") {
		t.Fatal("a name after /new")
	}
}

// A rig on the real engine: the engine's hello has conversation_names, and a
// conversation with a name shows it once the opening's read is answered.
func TestOpeningReadsTheName(t *testing.T) {
	r := startConvRig(t, 1)
	id := submitElsewhere(t, r, "/ws/here", "hello")
	if _, err := r.app.cl.SetConversationName(r.app.ctx, id, "Named"); err != nil {
		t.Fatal(err)
	}
	r.typeLine("/switch " + id[:8])
	r.until("the name on the conversation line", func(string) bool {
		return strings.Contains(conversationLine(r.app), "conversation "+id[:8]+" Named,")
	})
}
