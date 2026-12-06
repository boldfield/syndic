package tui

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/boldfield/syndic/internal/wire"
)

// drawerFirst is the index of the first row of the drawer's allotment.
func drawerFirst(a *App) int {
	hs := a.layout()
	first := 1 + hs.Body + hs.Banners
	if hs.Rules > 0 {
		first++
	}
	return first
}

func drawerRowsOf(a *App) []string {
	first := drawerFirst(a)
	return frameRows(a)[first : first+a.layout().Drawer]
}

// drawerParams is the SGR parameters that set the drawer background now.
func drawerParams() string {
	return strings.TrimSuffix(strings.TrimPrefix(backgroundSequence(drawer), "\x1b["), "m")
}

// hexParams is the SGR parameters the renderer converts a table value to,
// worked out without the adaptive colour.
func hexParams(hex string) string {
	out := lipgloss.NewStyle().Background(lipgloss.Color(hex)).Render("x")
	prefix, _, _ := strings.Cut(out, "x")
	return strings.TrimSuffix(strings.TrimPrefix(prefix, "\x1b["), "m")
}

// rowHasDrawer reports whether any cell of the row has the drawer background.
func rowHasDrawer(t *testing.T, row string) bool {
	t.Helper()
	want := drawerParams()
	for _, c := range bandCells(t, row) {
		if c.backgroundN == want {
			return true
		}
	}
	return false
}

// wantDrawerRow fails unless every cell of the row, from column 0 to w, is on
// the drawer background.
func wantDrawerRow(t *testing.T, name, row string, w int) {
	t.Helper()
	want := drawerParams()
	cells := bandCells(t, row)
	if len(cells) != w || ansi.StringWidth(row) != w {
		t.Errorf("%s: %d cells, width %d, want %d", name, len(cells), ansi.StringWidth(row), w)
		return
	}
	for i, c := range cells {
		if c.backgroundN != want {
			t.Errorf("%s: cell %d is not on the drawer background: %+v", name, i, c)
			return
		}
	}
	wantNoChrome(t, name, row)
}

// wantNoDrawerOutside fails if any cell of any row but those of the allotment
// [from, to) carries the drawer background.
func wantNoDrawerOutside(t *testing.T, a *App, from, to int) {
	t.Helper()
	for i, row := range frameRows(a) {
		if (i < from || i >= to) && rowHasDrawer(t, row) {
			t.Errorf("row %d outside the drawer carries drawer: %q", i, ansi.Strip(row))
		}
	}
}

// drawerAtRest opens the drawer on the first turn and settles it.
func drawerAtRest(a *App) {
	a.openDrawer(0)
	a.reviewsDrawer.animPos, a.reviewsDrawer.animating = 1, false
	a.syncDrawerWant()
}

// drawerThemeApp is a sized app drawn with the profile on a dark or light terminal.
func drawerThemeApp(t *testing.T, w, h int, profile termenv.Profile, dark bool) *App {
	t.Helper()
	lipgloss.SetHasDarkBackground(dark)
	t.Cleanup(func() { lipgloss.SetHasDarkBackground(true) })
	a := sizedApp(t, w, h)
	forceColourProfile(t, profile)
	if !a.bandOn() {
		t.Fatal("the band is off")
	}
	return a
}

// trimmedTexts is the plain text of each row, trailing spaces ignored.
func trimmedTexts(rows []string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = strings.TrimRight(ansi.Strip(r), " ")
	}
	return out
}

// drawerTextBefore is the text each drawer row held before the background:
// the drawer's own rendering cut to the width.
func drawerTextBefore(a *App) []string {
	hs := a.layout()
	a.reviewsDrawer.SetDrawerHeight(hs.Drawer)
	lines := strings.Split(a.reviewsDrawer.render(a.width, a.content, a.plainMode()), "\n")
	shown := min(a.reviewsDrawer.shownRows(a.plainMode()), hs.Drawer)
	rows := make([]string, hs.Drawer)
	for i := range rows {
		if i < len(lines) && i < shown {
			rows[i] = ansi.Truncate(lines[i], a.width, "")
		}
	}
	return trimmedTexts(rows)
}

// wantDrawerText fails unless the drawer rows hold the text they held before.
func wantDrawerText(t *testing.T, name string, a *App) {
	t.Helper()
	got := trimmedTexts(drawerRowsOf(a))
	want := drawerTextBefore(a)
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s row %d: %q, want %q", name, i, got[i], want[i])
		}
	}
}

// fakeContent stands in for the drawer's content: n rows under the header.
func fakeContent(a *App, lines ...string) {
	a.reviewsDrawer.rowsFn = func() ([]string, []FollowRow) {
		rows := make([]FollowRow, len(lines))
		for i, l := range lines {
			rows[i] = FollowRow{Item: "r", Char: i * 100, End: i*100 + max(len(l), 1)}
		}
		return lines, rows
	}
}

func numberedLines(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("  review line %d", i+1)
	}
	return out
}

func TestViewDrawerRowsPaintedAtRest(t *testing.T) {
	profiles := []struct {
		name    string
		profile termenv.Profile
		dark    bool
	}{
		{"true colour dark", termenv.TrueColor, true},
		{"true colour light", termenv.TrueColor, false},
		{"256 colours dark", termenv.ANSI256, true},
		{"256 colours light", termenv.ANSI256, false},
	}
	for _, p := range profiles {
		for _, h := range []int{24, 31} {
			for _, w := range []int{80, 100, 190} {
				a := drawerThemeApp(t, w, h, p.profile, p.dark)
				drawerAtRest(a)
				hs := a.layout()
				if want := map[int]int{24: 7, 31: 9}[h]; hs.Drawer != want {
					t.Fatalf("%s %dx%d: %d drawer rows, want %d", p.name, w, h, hs.Drawer, want)
				}
				hex := drawer.Light
				if p.dark {
					hex = drawer.Dark
				}
				if got, want := drawerParams(), hexParams(hex); got != want {
					t.Fatalf("%s: background %q, want %q", p.name, got, want)
				}
				name := fmt.Sprintf("%s %dx%d", p.name, w, h)
				for i, row := range drawerRowsOf(a) {
					wantDrawerRow(t, fmt.Sprintf("%s drawer row %d", name, i), row, w)
				}
				wantDrawerText(t, name, a)
				if !strings.Contains(drawerRowsOf(a)[0], "%") {
					t.Errorf("%s: the header lacks its scroll figure", name)
				}
				first := drawerFirst(a)
				wantNoDrawerOutside(t, a, first, first+hs.Drawer)
				rows := frameRows(a)
				wantBand(t, name+" header", rows[0], w)
				for i := first + hs.Drawer; i < len(rows); i++ {
					wantBand(t, name+" foot row", rows[i], w)
				}
			}
		}
	}
}

// drawerStates are the contents a drawer can show.
var drawerStates = map[string]struct {
	set  func(a *App)
	text string
}{
	"longer than its rows": {func(a *App) { fakeContent(a, numberedLines(40)...) }, "review line 40"},
	"two rows":             {func(a *App) { fakeContent(a, numberedLines(2)...) }, "review line 2"},
	"loading":              {func(a *App) {}, "loading…"},
	"no reviews":           {func(a *App) { a.reviewsDrawer.UpdateReviews("t1", nil) }, "no reviews"},
	"unavailable": {func(a *App) {
		a.reviewsDrawer.SetReviewsError("t1", fmt.Errorf("boom"))
	}, "reviews unavailable"},
	"proposals": {func(a *App) { deliberateRows(a, 0) }, "proposal from a"},
	"critiques": {func(a *App) { deliberateRows(a, 1) }, "critique from b"},
}

func deliberateRows(a *App, section int) {
	d := a.reviewsDrawer
	d.SetRoster([]string{"a", "b"})
	d.SetDeliberate(map[string]bool{"t1": false})
	a.content.Store("r-pa", "proposal from a", nil)
	a.content.Store("r-cb", "critique from b", nil)
	d.UpdateDeliberation("t1", []wire.DeliberationItem{
		{Phase: "propose", Participant: "a", Content: wire.ContentReference{Ref: "r-pa"}},
		{Phase: "critique", Participant: "b", Content: wire.ContentReference{Ref: "r-cb"}},
	})
	for range section {
		d.SelectRoundRight()
	}
}

func TestViewDrawerContentStatesPaintedAndTextUnchanged(t *testing.T) {
	for name, st := range drawerStates {
		for _, h := range []int{24, 31} {
			for _, w := range []int{80, 100, 190} {
				a := bandApp(t, w, h)
				drawerAtRest(a)
				st.set(a)
				label := fmt.Sprintf("%s %dx%d", name, w, h)
				rows := drawerRowsOf(a)
				if !strings.Contains(strings.Join(trimmedTexts(rows), "\n"), st.text) {
					t.Errorf("%s: %q not shown in %q", label, st.text, trimmedTexts(rows))
				}
				for i, row := range rows {
					wantDrawerRow(t, fmt.Sprintf("%s row %d", label, i), row, w)
				}
				wantDrawerText(t, label, a)
			}
		}
	}
}

func TestViewDrawerCellsKeepTheirOwnStyle(t *testing.T) {
	a := bandApp(t, 80, 24)
	drawerAtRest(a)
	fakeContent(a,
		"ab\x1b[44mXY\x1b[0mcd",
		"ab\x1b[7mR\x1b[0mcd",
		"\x1b[31mfg\x1b[0mtail \x1b[1;32mgreen\x1b[0m end",
	)
	rows := drawerRowsOf(a)
	want := drawerParams()
	bg := bandCells(t, rows[1])
	for i, c := range bg {
		if own := i == 2 || i == 3; own == (c.backgroundN == want) || (own && c.backgroundN != "44") {
			t.Errorf("own-background row, cell %d: %+v", i, c)
		}
	}
	rev := bandCells(t, rows[2])
	for i, c := range rev {
		if i == 2 {
			if !c.reverse {
				t.Errorf("reverse cell lost its video: %+v", c)
			}
			continue
		}
		if c.backgroundN != want || c.reverse {
			t.Errorf("cell %d beside the reverse cell: %+v", i, c)
		}
	}
	fg := bandCells(t, rows[3])
	for i, c := range fg {
		if c.backgroundN != want {
			t.Errorf("foreground row, cell %d lacks drawer: %+v", i, c)
		}
		switch {
		case i < 2 && !strings.Contains(c.foreground, "31"):
			t.Errorf("cell %d lost its foreground: %+v", i, c)
		case i >= 2 && i < 7 && c.foreground != "":
			t.Errorf("cell %d kept a foreground after the reset: %+v", i, c)
		case i >= 7 && i < 12 && !strings.Contains(c.foreground, "32"):
			t.Errorf("cell %d lost its green: %+v", i, c)
		}
	}
	if len(fg) != 80 {
		t.Errorf("%d cells", len(fg))
	}
}

func TestViewDrawerWideAndCombiningRowsFillTheWidth(t *testing.T) {
	for _, w := range []int{80, 100, 190} {
		a := bandApp(t, w, 24)
		drawerAtRest(a)
		fakeContent(a, "日本語のレビュー text", "cafe\u0301 e\u0301e\u0301 ✓ 🙂 x", strings.Repeat("日", w))
		for i, row := range drawerRowsOf(a) {
			wantDrawerRow(t, fmt.Sprintf("width %d row %d", w, i), row, w)
		}
	}
}

func TestViewDrawerBaseOnlyOnDrawerRows(t *testing.T) {
	a := bandApp(t, 80, 40)
	a.state.ConnState = ConnStateReconnecting
	a.state.Status.RosterFileChanged = true
	drawerAtRest(a)
	hs := a.layout()
	if hs.Banners != 2 || hs.Drawer == 0 {
		t.Fatalf("layout %+v", hs)
	}
	rows := frameRows(a)
	first := 1 + hs.Body
	if rowHasDrawer(t, rows[first-1]) {
		t.Error("the last chat row carries drawer")
	}
	for i := first; i < first+hs.Banners; i++ {
		if rowHasDrawer(t, rows[i]) {
			t.Errorf("banner row %d carries drawer", i)
		}
	}
	start := first + hs.Banners
	for i := start; i < start+hs.Drawer; i++ {
		wantDrawerRow(t, "drawer row", rows[i], 80)
	}
	if rowHasDrawer(t, rows[start+hs.Drawer]) {
		t.Error("the foot's first row carries drawer")
	}
	wantNoDrawerOutside(t, a, start, start+hs.Drawer)
	wantBand(t, "header", rows[0], 80)
	for i := start + hs.Drawer; i < len(rows); i++ {
		wantBand(t, "foot row", rows[i], 80)
	}
}

func TestViewDrawerClosedCarriesNoBackgroundAndChromeStays(t *testing.T) {
	a := bandApp(t, 80, 24)
	check := func(when string) {
		t.Helper()
		rows := frameRows(a)
		for i, row := range rows {
			if rowHasDrawer(t, row) {
				t.Errorf("%s: row %d carries drawer", when, i)
			}
		}
		wantBand(t, when+" header", rows[0], 80)
		wantBand(t, when+" status", rows[len(rows)-1], 80)
	}
	check("before it is first opened")
	drawerAtRest(a)
	a.reviewsDrawer.Close(false)
	for a.reviewsDrawer.Step() {
	}
	a.syncDrawerWant()
	if a.reviewsDrawer.Visible() {
		t.Fatal("the drawer is still visible")
	}
	check("after the closing animation")
}

func slidingApp(t *testing.T, pos float64, opening bool) *App {
	t.Helper()
	a := bandApp(t, 80, 24)
	a.openDrawer(0)
	d := a.reviewsDrawer
	d.open, d.animating, d.animPos = opening, true, pos
	a.syncDrawerWant()
	return a
}

func TestViewDrawerRowsFollowAnimation(t *testing.T) {
	for _, opening := range []bool{true, false} {
		a := slidingApp(t, 3.0/7, opening)
		hs := a.layout()
		if hs.Drawer != 7 {
			t.Fatalf("%d drawer rows", hs.Drawer)
		}
		first := drawerFirst(a)
		rows := drawerRowsOf(a)
		for i, row := range rows {
			if i < 3 {
				wantDrawerRow(t, fmt.Sprintf("opening %v row %d", opening, i), row, 80)
			} else if row != "" {
				t.Errorf("opening %v: row %d should be empty, is %q", opening, i, row)
			}
		}
		wantNoDrawerOutside(t, a, first, first+3)
	}
}

func TestViewDrawerFrameShowingNoRowPaintsNothing(t *testing.T) {
	for _, opening := range []bool{true, false} {
		a := slidingApp(t, 0, opening)
		for i, row := range frameRows(a) {
			if rowHasDrawer(t, row) {
				t.Errorf("row %d carries drawer", i)
			}
		}
		rows := drawerRowsOf(a)
		if len(rows) != 7 {
			t.Fatalf("%d rows", len(rows))
		}
		for i, row := range rows {
			if row != "" {
				t.Errorf("row %d: %q", i, row)
			}
		}
	}
}

func TestViewDrawerShortContentPaintsBlankRowsWhileSliding(t *testing.T) {
	a := slidingApp(t, 5.0/7, true)
	fakeContent(a, numberedLines(2)...)
	first := drawerFirst(a)
	rows := drawerRowsOf(a)
	for i, row := range rows {
		switch {
		case i < 5:
			wantDrawerRow(t, fmt.Sprintf("row %d", i), row, 80)
			if blank := strings.TrimSpace(ansi.Strip(row)) == ""; blank != (i >= 3) {
				t.Errorf("row %d blank %v: %q", i, blank, ansi.Strip(row))
			}
		case row != "":
			t.Errorf("row %d should have no background: %q", i, row)
		}
	}
	wantNoDrawerOutside(t, a, first, first+5)
}

func TestViewDrawerClosedWhileOpeningPaintsEachFrameThatManyRows(t *testing.T) {
	a := slidingApp(t, 2.0/7, true)
	d := a.reviewsDrawer
	d.animVel = 8
	d.Close(false)
	a.syncDrawerWant()
	grew := false
	prev := d.shownRows(false)
	for step := 0; step < 60 && d.IsAnimating(); step++ {
		d.Step()
		a.syncDrawerWant()
		n := min(d.shownRows(false), a.layout().Drawer)
		grew = grew || n == prev+1
		prev = n
		painted := 0
		for _, row := range drawerRowsOf(a) {
			if rowHasDrawer(t, row) {
				wantDrawerRow(t, "painted row", row, 80)
				painted++
			}
		}
		if painted != n {
			t.Fatalf("step %d: %d rows painted, %d shown", step, painted, n)
		}
	}
	if !grew {
		t.Error("no frame showed one row more than the one before")
	}
}

func sixteenColourApp(t *testing.T) *App {
	t.Helper()
	a := sizedApp(t, 80, 24)
	forceColourProfile(t, termenv.ANSI)
	return a
}

func TestViewDrawerSixteenColoursHaveNoBackgroundAndKeepRule(t *testing.T) {
	for _, sliding := range []bool{false, true} {
		a := sixteenColourApp(t)
		if sliding {
			a.openDrawer(0)
			a.reviewsDrawer.animating, a.reviewsDrawer.animPos = true, 3.0/7
			a.syncDrawerWant()
		} else {
			drawerAtRest(a)
		}
		hs := a.layout()
		if a.bandOn() || hs.Rules != 2 || hs.Drawer != 7 {
			t.Fatalf("band %v, %+v", a.bandOn(), hs)
		}
		rows := frameRows(a)
		for i, row := range rows {
			for _, c := range bandCells(t, row) {
				if c.backgroundN != "" {
					t.Fatalf("sliding %v: row %d has a background: %q", sliding, i, row)
				}
			}
		}
		first := drawerFirst(a)
		if want := ruleRow(80, a.plainMode(), a.terminalCapabilities.Dumb); rows[first+hs.Drawer] != want {
			t.Errorf("sliding %v: rule not directly around the allotment: %q", sliding, rows[first+hs.Drawer])
		}
		wantDrawerText(t, "16 colours", a)
	}
}

func TestViewDrawerSixteenColoursWithBannersHasNoRulesAndNoBackground(t *testing.T) {
	a := sixteenColourApp(t)
	a.state.ConnState = ConnStateReconnecting
	a.state.Status.RosterFileChanged = true
	a.attached.tokens = []attachmentToken{{path: "a.txt"}}
	a.attached.sizes = map[string]int64{"a.txt": 10}
	a.input.SetValue("1\n2\n3\n4\n5\n6")
	drawerAtRest(a)
	hs := a.layout()
	if hs.Rules != 0 || hs.Banners != 2 || hs.Attached != 1 || hs.Input < 6 {
		t.Fatalf("layout %+v", hs)
	}
	rule := ruleRow(80, a.plainMode(), a.terminalCapabilities.Dumb)
	for i, row := range frameRows(a) {
		if row == rule {
			t.Errorf("row %d is a fallback rule", i)
		}
		for _, c := range bandCells(t, row) {
			if c.backgroundN != "" {
				t.Fatalf("row %d has a background: %q", i, row)
			}
		}
	}
}

func TestViewDrawerWithoutColourHasNoStyle(t *testing.T) {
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
		drawerAtRest(a)
		if a.layout().Drawer == 0 {
			t.Fatalf("%s: no drawer rows", name)
		}
		for i, row := range drawerRowsOf(a) {
			if strings.Contains(row, "\x1b") {
				t.Errorf("%s: drawer row %d has a style: %q", name, i, row)
			}
		}
	}
}

func TestViewDrawerBelowMinimumSizeHasNoRowsOrBackground(t *testing.T) {
	for _, closing := range []bool{false, true} {
		a := bandApp(t, 80, 24)
		drawerAtRest(a)
		if closing {
			a.reviewsDrawer.Close(false)
			a.reviewsDrawer.animPos = 3.0 / 7
		}
		a.Update(tea.WindowSizeMsg{Width: 79, Height: 24})
		if a.layout().Drawer != 0 {
			t.Fatalf("closing %v: %d drawer rows", closing, a.layout().Drawer)
		}
		for i, row := range frameRows(a) {
			if rowHasDrawer(t, row) {
				t.Errorf("closing %v: row %d carries drawer", closing, i)
			}
		}
	}
}

func TestViewDrawerResizedBetweenWidthsStaysPainted(t *testing.T) {
	a := bandApp(t, 100, 24)
	for _, w := range []int{100, 190, 100} {
		a.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		drawerAtRest(a)
		for i, row := range drawerRowsOf(a) {
			wantDrawerRow(t, fmt.Sprintf("width %d row %d", w, i), row, w)
		}
	}
}

func TestDrawerContrastFromStyleTable(t *testing.T) {
	data, err := os.ReadFile("testdata/v6/style.md")
	if err != nil {
		t.Fatal(err)
	}
	hexRe := regexp.MustCompile("^`(#[0-9a-fA-F]{6})`$")
	dark, light := map[string]string{}, map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 {
			continue
		}
		d := hexRe.FindStringSubmatch(strings.TrimSpace(cells[2]))
		l := hexRe.FindStringSubmatch(strings.TrimSpace(cells[3]))
		if d != nil && l != nil {
			role := strings.TrimSpace(cells[1])
			dark[role], light[role] = d[1], l[1]
		}
	}
	if dark["drawer"] != drawer.Dark || light["drawer"] != drawer.Light {
		t.Fatalf("drawer constants differ from table %q/%q", dark["drawer"], light["drawer"])
	}
	for _, role := range []string{"text", "dim", "warn", "block", "accent", "approve", "override"} {
		if r := contrastRatio(t, dark[role], drawer.Dark); r < 4.5 {
			t.Errorf("%s dark on drawer: %.2f", role, r)
		}
		if r := contrastRatio(t, light[role], drawer.Light); r < 4.5 {
			t.Errorf("%s light on drawer: %.2f", role, r)
		}
	}
	for _, other := range []string{"chrome", "selection", "code"} {
		if dark[other] == drawer.Dark || light[other] == drawer.Light {
			t.Errorf("drawer equals %s", other)
		}
	}
}
