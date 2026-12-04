package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestAllocateFallbackRulesTakeTwoRowsOnlyWhereFiveRemain(t *testing.T) {
	// Seven body rows become five with the rules; six stay six.
	for _, tc := range []struct {
		body, rules int
	}{{4, 0}, {5, 0}, {6, 0}, {7, 2}, {8, 2}, {20, 2}} {
		in := layoutIn{Width: 80, Height: tc.body + tabBarHeight + stripHeight + 1 + 1}
		hs := allocate(in)
		if hs.Rules != tc.rules {
			t.Errorf("body of %d: Rules = %d, want %d (%+v)", tc.body, hs.Rules, tc.rules, hs)
		}
		if hs.total() != in.Height {
			t.Errorf("body of %d: total %d, want %d", tc.body, hs.total(), in.Height)
		}
		if hs.Body != tc.body-tc.rules {
			t.Errorf("body of %d: Body = %d, want %d", tc.body, hs.Body, tc.body-tc.rules)
		}
	}
	on := allocate(layoutIn{Width: 80, Height: 24, BandOn: true})
	if on.Rules != 0 {
		t.Errorf("band on: Rules = %d, want 0", on.Rules)
	}
}

func TestAllocateFallbackRulesAreDecidedAfterTheShrinking(t *testing.T) {
	// Seven drawer rows, two banner rows, an attached line and a six-row input
	// at 80x24 leave the tab five rows before the rules, so there are none; one
	// row more still leaves none; two rows more draw both.
	for _, tc := range []struct{ height, body, rules int }{{24, 5, 0}, {25, 6, 0}, {26, 5, 2}} {
		in := layoutIn{Width: 80, Height: tc.height, Banners: 2, InputLines: 6, Want: regionWant{Drawer: true, Attached: true}}
		hs := allocate(in)
		if hs.Body != tc.body || hs.Rules != tc.rules || hs.total() != tc.height {
			t.Errorf("height %d: %+v, want body %d and %d rules", tc.height, hs, tc.body, tc.rules)
		}
		if tc.height == 24 && (hs.Drawer != 7 || hs.Banners != 2 || hs.Attached != 1 || hs.Input != 6) {
			t.Errorf("height 24: %+v is not the crowded layout", hs)
		}
	}
}

func frameRuleRows(rows []string) (at []int) {
	for i, r := range rows {
		if strings.HasPrefix(ansi.Strip(r), "──────") {
			at = append(at, i)
		}
	}
	return at
}

func TestFallbackRulesFrameWithBannersAndDrawer(t *testing.T) {
	for _, tc := range []struct{ height, body, rules int }{{24, 5, 0}, {25, 6, 0}, {26, 5, 2}} {
		asciiProfile(t)
		a := chatApp(t)
		a.terminalCapabilities = TerminalCapabilities{}
		a.Update(tea.WindowSizeMsg{Width: 80, Height: tc.height})
		a.state.Participants = map[string]ParticipantInfo{"alpha": {ID: "alpha", Identity: "unknown"}}
		a.state.Status.RosterFileChanged = true
		a.input.SetValue("i1\ni2\ni3\ni4\ni5\ni6\ni7")
		a.updateInput(nil)
		fitInput(&a.input, a.inputRows(), false)
		a.want = regionWant{Drawer: true, Attached: true}
		hs := a.layout()
		if hs.Body != tc.body || hs.Rules != tc.rules {
			t.Fatalf("height %d: %+v, want body %d and %d rules", tc.height, hs, tc.body, tc.rules)
		}
		rows := chatView(a)
		if len(rows) != tc.height {
			t.Fatalf("height %d: %d rows", tc.height, len(rows))
		}
		got := frameRuleRows(rows)
		if tc.rules == 0 {
			if len(got) != 0 {
				t.Errorf("height %d: rule rows %v, want none", tc.height, got)
			}
			continue
		}
		if len(got) != 2 || got[0] != 2 {
			t.Fatalf("height %d: rule rows %v", tc.height, got)
		}
		// the foot rule is below the banners and the drawer
		below := hs.Attached + hs.Help + hs.List + hs.Refusal + hs.Input + hs.Status
		if got[1] != tc.height-below-1 {
			t.Errorf("height %d: foot rule at %d, want %d", tc.height, got[1], tc.height-below-1)
		}
		if got[1] <= hs.TabBar+1+hs.Body+hs.Banners+hs.Drawer-1 {
			t.Errorf("height %d: foot rule at %d is not below the banners and drawer: %+v", tc.height, got[1], hs)
		}
	}
}

func fallbackApp(t *testing.T, w, h int) *App {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.terminalCapabilities = TerminalCapabilities{}
	a.Update(tea.WindowSizeMsg{Width: w, Height: h})
	threeTurns(a)
	return a
}

func TestFallbackRulesFrameAt80x24And100x30(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {100, 30}} {
		w, h := sz[0], sz[1]
		a := fallbackApp(t, w, h)
		hs := a.layout()
		if hs.Rules != 2 {
			t.Fatalf("%dx%d: %+v", w, h, hs)
		}
		rows := strings.Split(a.View(), "\n")
		if len(rows) != h {
			t.Fatalf("%dx%d: %d rows", w, h, len(rows))
		}
		rule := strings.Repeat("─", w)
		if rows[2] != rule {
			t.Errorf("%dx%d: row 2 = %q, want the rule under the conversation row", w, h, rows[2])
		}
		foot := hs.List + hs.Attached + hs.Help + hs.Refusal + hs.Input + 1
		at := len(rows) - foot - 1
		if rows[at] != rule {
			t.Errorf("%dx%d: row %d = %q, want the rule above the foot", w, h, at, rows[at])
		}
		without := allocate(layoutIn{Width: w, Height: h, BandOn: true})
		if hs.Body != without.Body-2 {
			t.Errorf("%dx%d: body %d is not two rows fewer than %d", w, h, hs.Body, without.Body)
		}
		if !strings.Contains(rows[len(rows)-1], "idle") {
			t.Errorf("%dx%d: the last row is not the status line: %q", w, h, rows[len(rows)-1])
		}
	}
}

func TestFallbackRulesOtherTabsHaveTheTabBarAlone(t *testing.T) {
	for _, tb := range []tab{tabTranscript, tabChanges, tabParticipants} {
		a := fallbackApp(t, 80, 24)
		a.setTab(tb)
		rows := strings.Split(a.View(), "\n")
		if rows[1] != strings.Repeat("─", 80) {
			t.Errorf("tab %v: row 1 = %q, want the rule", tb, rows[1])
		}
	}
	a := fallbackApp(t, 80, 24)
	a.panel = []string{"one", "two"}
	if rows := strings.Split(a.View(), "\n"); rows[1] != strings.Repeat("─", 80) {
		t.Errorf("panel: row 1 = %q", rows[1])
	}
	c := chooserApp(t)
	c.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if c.conv == nil || c.layout().Rules != 2 {
		t.Fatalf("conversation list: %+v", c.layout())
	}
	rows := strings.Split(c.View(), "\n")
	if !strings.Contains(rows[0], "[chat]") || rows[1] != strings.Repeat("─", 80) {
		t.Errorf("conversation list: rows 0 and 1 = %q, %q", rows[0], rows[1])
	}
}

func TestFallbackRulesDumbAndColour(t *testing.T) {
	a := fallbackApp(t, 80, 24)
	a.terminalCapabilities = TerminalCapabilities{Dumb: true}
	rows := strings.Split(a.View(), "\n")
	if rows[2] != strings.Repeat("-", 80) {
		t.Errorf("dumb: %q", rows[2])
	}
	if strings.Contains(a.View(), "\x1b") {
		t.Errorf("dumb: escape in the frame")
	}

	forceColourProfile(t, termenv.ANSI)
	c := chatApp(t)
	c.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	threeTurns(c)
	if c.bandOn() || c.layout().Rules != 2 {
		t.Fatalf("16 colours: band %v, %+v", c.bandOn(), c.layout())
	}
	rows = strings.Split(c.View(), "\n")
	if got := ansi.Strip(rows[2]); got != strings.Repeat("─", 80) {
		t.Errorf("16 colours: %q", got)
	}
	if rows[2] != ruleRow(80, false, false) {
		t.Errorf("16 colours: rule %q not in the rule colour", rows[2])
	}
}

func TestFallbackRulesTrueColourSizes(t *testing.T) {
	a := sizedApp(t, 80, 24)
	if hs := a.layout(); hs.Rules != 0 {
		t.Errorf("80x24: %+v", hs)
	}
	for _, sz := range [][2]int{{79, 24}, {80, 23}} {
		b := sizedApp(t, sz[0], sz[1])
		if hs := b.layout(); hs.Rules != 2 {
			t.Errorf("%v: %+v", sz, hs)
		}
		if row := strings.Split(b.View(), "\n")[2]; row != strings.Repeat("─", sz[0]) {
			t.Errorf("%v: rule row %q has a style or is missing", sz, row)
		}
	}
}

func TestFallbackRulesNotBelowTheMinimumSize(t *testing.T) {
	a := fallbackApp(t, 39, 9)
	if got := a.View(); strings.Contains(got, "─") {
		t.Errorf("rule in the too-small message: %q", got)
	}
}

func resizeUntilBandChanges(t *testing.T, a *App, w, h int, band bool) {
	t.Helper()
	a.Update(tea.WindowSizeMsg{Width: w, Height: h})
	if a.bandOn() != band {
		t.Fatalf("%dx%d: bandOn = %v, want %v", w, h, a.bandOn(), band)
	}
}

func TestFallbackRulesResizeKeepsFollowingAtTheBottom(t *testing.T) {
	a := sizedApp(t, 80, 24)
	addTurn(a, "t4", 4, "approved", "long", numbered("tail", 60))
	for _, step := range []struct {
		w    int
		band bool
	}{{80, true}, {79, false}, {80, true}} {
		resizeUntilBandChanges(t, a, step.w, 24, step.band)
		wantLastRow(t, a, "resized")
	}
}

func TestFallbackRulesResizeKeepsTheAnchoredTurn(t *testing.T) {
	a := sizedApp(t, 80, 24)
	addTurn(a, "t4", 4, "approved", "long", numbered("tail", 60))
	_, rows, _, _ := chatRows(a.state, a.chatIn())
	first := -1
	for i, r := range rows {
		if r.Item == "t2/blank" {
			first = i
		}
	}
	if first < 0 {
		t.Fatal("no first row for turn t2")
	}
	chatScrollTo(a, first)
	for _, step := range []struct {
		w    int
		band bool
	}{{80, true}, {79, false}, {80, true}} {
		resizeUntilBandChanges(t, a, step.w, 24, step.band)
		l := a.layoutChat()
		if l.first != first || l.bottom {
			t.Fatalf("at width %d the first row is %d (bottom %t), want %d away from the bottom", step.w, l.first, l.bottom, first)
		}
	}
}

func TestFallbackRulesHaveNoEscapeWithoutColour(t *testing.T) {
	forceColourProfile(t, termenv.Ascii)
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TERM", "xterm-256color")
	for name, caps := range map[string]TerminalCapabilities{
		"colour off": {AltScreen: true},
		"NO_COLOR":   DetectTerminalCapabilities(),
	} {
		a := chatApp(t)
		a.terminalCapabilities = caps
		a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		threeTurns(a)
		if a.layout().Rules != 2 {
			t.Fatalf("%s: %+v", name, a.layout())
		}
		rows := chatView(a)
		hs := a.layout()
		foot := hs.List + hs.Attached + hs.Help + hs.Refusal + hs.Input + hs.Status
		for _, i := range []int{2, len(rows) - foot - 1} {
			if strings.Contains(rows[i], "\x1b") || rows[i] != strings.Repeat("─", 80) {
				t.Errorf("%s: rule row %d = %q", name, i, rows[i])
			}
		}
	}
}

func TestFallbackRulesAtSixteenColoursKeepOtherBackgrounds(t *testing.T) {
	a := colourApplyRig(t, &applyEngine{})
	forceColourProfile(t, termenv.ANSI)
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	hs := a.layout()
	if a.bandOn() || hs.Rules != 2 {
		t.Fatalf("band %v, %+v", a.bandOn(), hs)
	}
	rows := frameRows(a)
	// the header, the rules and the status line have no background; the
	// colour of the rule is the rule colour
	for _, i := range []int{0, 1, len(rows) - 1} {
		for _, c := range bandCells(t, rows[i]) {
			if c.backgroundN != "" || c.otherBg {
				t.Errorf("row %d carries a background: %q", i, rows[i])
				break
			}
		}
	}
	if rows[1] != ruleRow(100, false, false) {
		t.Errorf("rule %q is not in the rule colour", rows[1])
	}
	for _, text := range []string{"-two", "+TWO"} {
		cells, at := cellsWithText(t, rowWith(t, rows[2:hs.Body+3], text), text)
		for i := at; i < at+len(text); i++ {
			if cells[i].backgroundN == "" {
				t.Errorf("diff %q cell %d lost its background: %+v", text, i, cells[i])
			}
		}
	}
}

func TestFallbackRulesAtSixteenColoursKeepTheSelection(t *testing.T) {
	forceColourProfile(t, termenv.ANSI)
	a := chatApp(t)
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	addTurn(a, "t1", 1, "approved", "q", "text")
	approveBy(a, "t1", "alpha")
	runCmd(t, a, openReasonForm(a, []string{"override turn t1?"}, &overridePrompt{turn: "t1"}))
	if a.bandOn() || a.layout().Rules != 2 {
		t.Fatalf("band %v, %+v", a.bandOn(), a.layout())
	}
	cursors := 0
	for _, r := range frameRows(a) {
		for _, c := range bandCells(t, r) {
			if c.reverse {
				cursors++
			}
		}
	}
	if cursors != 1 {
		t.Errorf("%d selection cells, want 1", cursors)
	}
}
