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
	// Seven drawer rows, two banners, an attached line and a six-row input at 80x24:
	// the input and banners shrink first, and the rules come only if five remain.
	in := layoutIn{Width: 80, Height: 24, Banners: 2, InputLines: 6, Want: regionWant{Drawer: true, Attached: true}}
	hs := allocate(in)
	if hs.Body+hs.Rules < minBodyLines || hs.total() != 24 {
		t.Fatalf("%+v", hs)
	}
	if hs.Rules != 0 && hs.Body < minBodyLines {
		t.Fatalf("rules left the body under five: %+v", hs)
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
		if hs.Body != h-hs.TabBar-hs.Banners-hs.Drawer-hs.Refusal-hs.Input-hs.Status-2 {
			t.Errorf("%dx%d: body %d is not two rows fewer", w, h, hs.Body)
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
