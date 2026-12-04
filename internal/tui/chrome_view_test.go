package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// frameRows is the frame split into rows.
func frameRows(a *App) []string { return strings.Split(a.View(), "\n") }

// rowHasChrome reports whether any cell of the row is on the chrome background.
func rowHasChrome(t *testing.T, row string) bool {
	t.Helper()
	for _, c := range bandCells(t, row) {
		if c.chrome {
			return true
		}
	}
	return false
}

// wantBand fails unless every cell of the row, from column 0 to w, is on
// chrome, except a cell that keeps reverse video or a background of its own.
func wantBand(t *testing.T, name, row string, w int) {
	t.Helper()
	cells := bandCells(t, row)
	if len(cells) != w {
		t.Errorf("%s: %d cells, want %d", name, len(cells), w)
		return
	}
	for i, c := range cells {
		if !c.chrome && !c.reverse && !c.otherBg {
			t.Errorf("%s: cell %d has no chrome: %+v", name, i, c)
			return
		}
	}
}

// wantNoChrome fails if any cell of the row is on the chrome background.
func wantNoChrome(t *testing.T, name, row string) {
	t.Helper()
	if rowHasChrome(t, row) {
		t.Errorf("%s carries chrome: %q", name, ansi.Strip(row))
	}
}

func sizedApp(t *testing.T, w, h int) *App {
	t.Helper()
	forceColourProfile(t, termenv.TrueColor)
	a := chatApp(t)
	a.Update(tea.WindowSizeMsg{Width: w, Height: h})
	threeTurns(a)
	return a
}

func bandApp(t *testing.T, w, h int) *App {
	t.Helper()
	a := sizedApp(t, w, h)
	if !a.bandOn() {
		t.Fatal("the band is off")
	}
	return a
}

func TestViewBandHeaderAndFootAtWidths(t *testing.T) {
	for _, w := range []int{80, 100, 190} {
		a := bandApp(t, w, 30)
		hs := a.layout()
		rows := frameRows(a)
		wantBand(t, "tab bar", rows[0], w)
		wantBand(t, "conversation row", rows[1], w)
		wantNoChrome(t, "chat row", rows[2])
		foot := hs.List + hs.Attached + hs.Help + hs.Refusal + hs.Input + 1
		for i := len(rows) - foot; i < len(rows); i++ {
			wantBand(t, "foot row", rows[i], w)
		}
		if len(rows) != 30 {
			t.Errorf("%d rows at width %d", len(rows), w)
		}
	}
}

func TestViewBandTextUnchanged(t *testing.T) {
	for _, w := range []int{80, 100, 190} {
		on := bandApp(t, w, 30)
		banded := frameRows(on)
		forceColourProfile(t, termenv.Ascii)
		plain := frameRows(on)
		if len(banded) != len(plain) {
			t.Fatalf("%d rows banded, %d plain", len(banded), len(plain))
		}
		for i := range plain {
			if got, want := strings.TrimRight(ansi.Strip(banded[i]), " "), strings.TrimRight(ansi.Strip(plain[i]), " "); got != want {
				t.Errorf("width %d row %d: %q, want %q", w, i, got, want)
			}
		}
	}
}

func TestViewBandOtherTabsAndPanelsPaintTheTabBarOnly(t *testing.T) {
	for name, setup := range map[string]func(a *App){
		"transcript":   func(a *App) { a.tab = tabTranscript },
		"participants": func(a *App) { a.tab = tabParticipants },
		"changes":      func(a *App) { a.tab = tabChanges },
		"panel":        func(a *App) { a.panel = []string{"one", "two", "three"} },
		"conversations": func(a *App) {
			a.conv = &convChooser{sel: -1, epoch: a.convEpoch}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := bandApp(t, 80, 30)
			setup(a)
			hs := a.layout()
			rows := frameRows(a)
			wantBand(t, "tab bar", rows[0], 80)
			for i := 1; i <= hs.Body; i++ {
				wantNoChrome(t, "tab row", rows[i])
			}
			if len(rows) != 30 {
				t.Errorf("%d rows", len(rows))
			}
		})
	}
}

func TestViewBandFootWithAndWithoutBanners(t *testing.T) {
	for _, banners := range []bool{false, true} {
		a := bandApp(t, 80, 30)
		if banners {
			a.state.ConnState = ConnStateReconnecting
			a.state.Status.RosterFileChanged = true
		}
		typeRunes(a, "/")
		if !a.commandListOpen() {
			t.Fatal("the command list is not open")
		}
		a.attached.tokens = []attachmentToken{{path: "a.txt"}}
		a.attached.sizes = map[string]int64{"a.txt": 10}
		a.showShortHelp = true
		hs := a.layout()
		if hs.List == 0 || hs.Attached == 0 || hs.Help == 0 {
			t.Fatalf("layout %+v lacks a foot row", hs)
		}
		if banners && hs.Banners == 0 {
			t.Fatal("no banners")
		}
		rows := frameRows(a)
		foot := hs.List + hs.Attached + hs.Help + hs.Refusal + hs.Input + 1
		for i := len(rows) - foot; i < len(rows); i++ {
			wantBand(t, "foot row", rows[i], 80)
		}
		first := 1 + hs.Body
		for i := first; i < first+hs.Banners; i++ {
			wantNoChrome(t, "banner", rows[i])
		}
	}
}

func TestViewBandDrawerAndBannersUnpainted(t *testing.T) {
	a := bandApp(t, 80, 40)
	a.state.ConnState = ConnStateReconnecting
	a.state.Status.RosterFileChanged = true
	a.openDrawer(0)
	a.reviewsDrawer.animPos, a.reviewsDrawer.animating = 1, false
	a.syncDrawerWant()
	hs := a.layout()
	if hs.Drawer == 0 || hs.Banners != 2 {
		t.Fatalf("layout %+v", hs)
	}
	rows := frameRows(a)
	first := 1 + hs.Body
	for i := first; i < first+hs.Banners+hs.Drawer; i++ {
		wantNoChrome(t, "banner or drawer row", rows[i])
	}
	for i := first + hs.Banners + hs.Drawer; i < len(rows); i++ {
		wantBand(t, "row below", rows[i], 80)
	}
}

func TestViewBandProgressLineUnpainted(t *testing.T) {
	a := bandApp(t, 80, 30)
	addTurn(a, "t4", 4, "running", "fourth", "")
	rows := frameRows(a)
	for i := 2; i <= a.layout().Body; i++ {
		wantNoChrome(t, "chat row", rows[i])
	}
}

func TestViewBandThreeRowInput(t *testing.T) {
	a := bandApp(t, 80, 30)
	a.input.SetValue("one\ntwo\nthree")
	hs := a.layout()
	if hs.Input < 3 {
		t.Fatalf("input is %d rows", hs.Input)
	}
	rows := frameRows(a)
	for i := len(rows) - 1 - hs.Refusal - hs.Input; i < len(rows); i++ {
		wantBand(t, "input or status row", rows[i], 80)
	}
}

func TestViewNoBandWhereItDoesNotApply(t *testing.T) {
	cases := map[string]func(t *testing.T) *App{
		"79x24": func(t *testing.T) *App { return sizedApp(t, 79, 24) },
		"80x23": func(t *testing.T) *App { return sizedApp(t, 80, 23) },
		"16 colours": func(t *testing.T) *App {
			a := bandApp(t, 80, 24)
			forceColourProfile(t, termenv.ANSI)
			return a
		},
		"colour off": func(t *testing.T) *App {
			a := bandApp(t, 80, 24)
			forceColourProfile(t, termenv.Ascii)
			return a
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			a := mk(t)
			for i, row := range frameRows(a) {
				if strings.Contains(row, "48;2;28;33;43") || strings.Contains(row, "48;2;233;236;241") || strings.Contains(row, "48;5;") && rowHasChrome(t, row) {
					t.Errorf("row %d carries chrome: %q", i, row)
				}
			}
		})
	}
}

func TestViewBandApplyFormIsFootAndDiffIsNot(t *testing.T) {
	a := colourApplyRig(t, &applyEngine{})
	forceColourProfile(t, termenv.TrueColor)
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if !a.bandOn() {
		t.Fatal("the band is off")
	}
	rows := frameRows(a)
	hs := a.layout()
	wantBand(t, "tab bar", rows[0], 100)
	for i := len(rows) - hs.Refusal - hs.Input - 1; i < len(rows); i++ {
		wantBand(t, "form or status row", rows[i], 100)
	}
	for i := 1; i <= hs.Body; i++ {
		wantNoChrome(t, "tab row", rows[i])
	}
}
