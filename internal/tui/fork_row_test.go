package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const (
	forkParentID = "0a1b2c3d4e5f60718293a4b5c6d7e8f9"
	forkTurnID   = "f00dfacecafe0123456789abcdef0123"
	forkChildID  = "c0ffee00112233445566778899aabbcc"
)

// openChild opens the child by the path /switch takes once its reply is in, and
// has the parent's name reply arrive as the read it sends does.
func openChild(t *testing.T, a *App, inherited int, parentName *string) {
	t.Helper()
	conv := wire.ConversationReply{
		ID:        forkChildID,
		Turns:     []wire.ConversationTurnSummary{{ID: "t-own", State: "approved"}},
		Parent:    &wire.ConversationParent{ConversationID: forkParentID, TurnID: forkTurnID},
		Inherited: &inherited,
	}
	a.update(switchMsg{gen: a.gen, conv: conv})
	if parentName != nil {
		a.update(forkParentNameMsg{opening: a.opening, reply: wire.ConversationNameReply{ID: forkParentID, Name: parentName, Seq: 1}})
	}
}

func forkFrame(a *App) string { return ansi.Strip(a.View()) }

// v24 section 6, case 23: the frames at 80x24.
func TestForkRowFramesAt80x24(t *testing.T) {
	cases := []struct {
		name  string
		build func(t *testing.T) *App
	}{
		{"fork-row-named-parent-80x24", func(t *testing.T) *App {
			a := chatApp(t)
			openChild(t, a, 3, str("Design notes"))
			addTurn(a, "t-own", 1, "approved", "carry on", "the child's answer")
			return a
		}},
		{"fork-row-unnamed-parent-80x24", func(t *testing.T) *App {
			a := chatApp(t)
			openChild(t, a, 2, nil)
			addTurn(a, "t-own", 1, "approved", "carry on", "the child's answer")
			return a
		}},
		{"fork-row-root-80x24", func(t *testing.T) *App {
			a := chatApp(t)
			a.update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: forkParentID, Turns: []wire.ConversationTurnSummary{{ID: "t-own", State: "approved"}}}})
			addTurn(a, "t-own", 1, "approved", "carry on", "the answer")
			return a
		}},
		{"fork-row-no-own-turn-80x24", func(t *testing.T) *App {
			a := chatApp(t)
			a.update(switchMsg{gen: a.gen, conv: wire.ConversationReply{
				ID: forkChildID, Parent: &wire.ConversationParent{ConversationID: forkParentID, TurnID: forkTurnID}, Inherited: new(int),
			}})
			return a
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			asciiProfile(t)
			a := c.build(t)
			a.workDir = "/ws/here"
			a.settleFirstLoad("t-own", a.readSeq+1, false)
			assertGolden(t, c.name, a.View())
		})
	}
}

func TestForkRowText(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	a.update(tea.WindowSizeMsg{Width: 200, Height: 24})
	openChild(t, a, 3, str("Design notes"))
	addTurn(a, "t-own", 1, "approved", "carry on", "answer")
	want := "forked from Design notes at turn f00dface · 3 earlier turns are part of this conversation and are not shown here"
	if v := forkFrame(a); !strings.Contains(v, want) {
		t.Fatalf("no fork row %q in\n%s", want, v)
	}
	// Above the first own row.
	lines, _ := chatLines(a.state, a.chatIn())
	if !strings.Contains(lines[0], "forked from") {
		t.Fatalf("first chat row is %q", lines[0])
	}
	// A root draws none.
	r := chatApp(t)
	addTurn(r, "t-own", 1, "approved", "carry on", "answer")
	if strings.Contains(forkFrame(r), "forked from") {
		t.Fatal("a root drew a fork row")
	}
}

func TestForkRowUsesShortIDWithoutNameAndEscapesName(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	openChild(t, a, 0, nil)
	if got := a.forkRowIn().text; !strings.HasPrefix(got, "forked from 0a1b2c3d at turn f00dface · 0 earlier") {
		t.Fatalf("row %q", got)
	}
	a.update(forkParentNameMsg{opening: a.opening, reply: wire.ConversationNameReply{ID: forkParentID, Name: str("x\x1b[31my\nz"), Seq: 2}})
	if got, want := a.forkRowIn().text, "forked from "+safeLine("x\x1b[31my\nz")+" at turn"; !strings.HasPrefix(got, want) {
		t.Fatalf("row %q does not start with %q", got, want)
	}
	if got, want := forkNameWith(t, "a\r\nb\tc"), safeLine("a\r\nb\tc"); !strings.Contains(got, want) {
		t.Fatalf("row %q lacks %q", got, want)
	}
	a.update(tea.WindowSizeMsg{Width: 200, Height: 24})
	v := a.View()
	if strings.Contains(v, "\x1b[31m") || strings.Contains(v, "\x1b]") {
		t.Fatalf("name not escaped: %q", v)
	}
	// A late reply of another opening or a lower seq changes nothing.
	a.update(forkParentNameMsg{opening: a.opening - 1, reply: wire.ConversationNameReply{ID: forkParentID, Name: str("old"), Seq: 9}})
	a.update(forkParentNameMsg{reply: wire.ConversationNameReply{ID: forkParentID, Name: str("older"), Seq: 1}, opening: a.opening})
	if strings.Contains(a.forkRowIn().text, "old") {
		t.Fatalf("a late name was taken: %q", a.forkRowIn().text)
	}
}

func TestForkRowWrapsPlainAndNarrow(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	a.update(tea.WindowSizeMsg{Width: 40, Height: 24})
	openChild(t, a, 3, str("Design notes"))
	rows := forkRowLines(a)
	if len(rows) < 2 {
		t.Fatalf("not wrapped: %q", rows)
	}
	for _, r := range rows {
		if w := ansi.StringWidth(r); w > 40 {
			t.Fatalf("row %q is %d wide", r, w)
		}
	}
	// Plain mode: the same text without the dim role.
	a.terminalCapabilities.Color = false
	if got := strings.Join(forkRowLines(a), ""); strings.Contains(got, "\x1b") || !strings.Contains(strings.Join(strings.Fields(got), " "), "forked from Design notes") {
		t.Fatalf("plain row %q", got)
	}
}

func forkRowLines(a *App) []string {
	lines, _ := forkRows(a.forkRowIn(), a.width)
	return lines
}

// Opening another conversation drops the fork point.
func TestForkRowGoneAfterNewAndSwitchToRoot(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	openChild(t, a, 1, nil)
	a.openConversation("", nil)
	if a.forkRowIn() != nil {
		t.Fatal("fork row kept after /new")
	}
}

// The conversation opened at start carries its fork point by WithFork.
func TestWithForkDrawsTheRowAtStart(t *testing.T) {
	asciiProfile(t)
	n := 4
	a := NewApp(t.Context(), "", WithConversation(forkChildID, nil),
		WithFork(&wire.ConversationParent{ConversationID: forkParentID, TurnID: forkTurnID}, &n))
	if got := a.forkRowIn(); got == nil || !strings.Contains(got.text, "4 earlier turns") {
		t.Fatalf("row %+v", got)
	}
	root := NewApp(t.Context(), "", WithConversation(forkParentID, nil), WithFork(nil, nil))
	if root.forkRowIn() != nil {
		t.Fatal("a root has a fork row")
	}
}

func forkNameWith(t *testing.T, name string) string {
	t.Helper()
	a := chatApp(t)
	openChild(t, a, 0, str(name))
	return a.forkRowIn().text
}
