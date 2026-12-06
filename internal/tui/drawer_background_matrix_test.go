package tui

import (
	"fmt"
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
		first++ // the fallback rule under the header
	}
	return first
}

// frameHasDrawer reports whether any cell of the frame is on the drawer background.
func frameHasDrawer(t *testing.T, a *App) bool {
	t.Helper()
	for _, row := range frameRows(a) {
		if rowHasDrawer(t, row) {
			return true
		}
	}
	return false
}

// wantShownRows fails unless the first shown rows of the allotment are on drawer
// across the width, and the others are empty with no background.
func wantShownRows(t *testing.T, name string, a *App, w, shown int) {
	t.Helper()
	hs := a.layout()
	rows := frameRows(a)
	first := drawerFirst(a)
	for i := 0; i < hs.Drawer; i++ {
		row := rows[first+i]
		if i < shown {
			if !rowOnDrawer(t, row, w) {
				t.Errorf("%s: drawer row %d is not on drawer: %q", name, i, row)
			}
		} else if rowHasDrawer(t, row) || ansi.Strip(row) != "" {
			t.Errorf("%s: row %d should be empty with no background: %q", name, i, row)
		}
	}
	for _, i := range []int{first - 1, first + hs.Drawer} {
		if rowHasDrawer(t, rows[i]) {
			t.Errorf("%s: row %d outside the allotment carries drawer", name, i)
		}
	}
}

// restDrawer is settledDrawerApp with the content the scenario names.
func restDrawer(t *testing.T, w, h int, scenario string) *App {
	t.Helper()
	a := bandApp(t, w, h)
	a.openDrawer(0)
	a.reviewsDrawer.animPos, a.reviewsDrawer.animating = 1, false
	a.syncDrawerWant()
	d := a.reviewsDrawer
	turn := d.selectedTurnID()
	block := func(n int) wire.ReviewItem {
		it := wire.ReviewItem{Participant: "alpha", Kind: "approve"}
		for i := 0; i < n; i++ {
			it.Blocks = append(it.Blocks, wire.ReviewBlock{BlockID: fmt.Sprintf("b%d", i), State: "ok"})
		}
		return it
	}
	switch scenario {
	case "loading":
	case "as built":
		d.UpdateReviews(turn, []wire.ReviewItem{block(2)})
	case "long":
		d.UpdateReviews(turn, []wire.ReviewItem{block(40)})
	case "two rows":
		d.UpdateReviews(turn, []wire.ReviewItem{block(1)})
	case "no reviews":
		d.UpdateReviews(turn, nil)
	case "unavailable":
		d.SetReviewsError(turn, fmt.Errorf("refused"))
	case "deliberate":
		a.content.Store("r-p", "proposal text", nil)
		a.content.Store("r-c", "critique text", nil)
		d.SetDeliberate(map[string]bool{turn: false})
		d.UpdateDeliberation(turn, []wire.DeliberationItem{
			{Phase: "propose", Participant: "a", Content: wire.ContentReference{Ref: "r-p"}},
			{Phase: "critique", Participant: "b", Content: wire.ContentReference{Ref: "r-c"}},
		})
		d.UpdateReviews(turn, []wire.ReviewItem{block(1)})
	default:
		t.Fatalf("scenario %q", scenario)
	}
	return a
}

var drawerScenarios = []string{"as built", "long", "two rows", "loading", "no reviews", "unavailable", "deliberate"}

func TestViewDrawerContentVariantsPaintedAndTextUnchanged(t *testing.T) {
	for _, sc := range drawerScenarios {
		for _, w := range []int{80, 100, 190} {
			for _, h := range []int{24, 31} {
				name := fmt.Sprintf("%s %dx%d", sc, w, h)
				a := restDrawer(t, w, h, sc)
				if sc == "deliberate" {
					for _, section := range []int{0, 1} {
						a.reviewsDrawer.selectedRound = section
						wantShownRows(t, fmt.Sprintf("%s section %d", name, section), a, w, a.layout().Drawer)
					}
					a.reviewsDrawer.selectedRound = 0
				}
				wantShownRows(t, name, a, w, a.layout().Drawer)
				painted := a.layout().Drawer
				first := drawerFirst(a)
				var withBand []string
				for _, r := range frameRows(a)[first : first+painted] {
					withBand = append(withBand, strings.TrimRight(ansi.Strip(r), " "))
				}
				// the same frame without the band: the text each drawer row held before
				forceColourProfile(t, termenv.ANSI)
				first = drawerFirst(a)
				for i, r := range frameRows(a)[first : first+painted] {
					if got := strings.TrimRight(ansi.Strip(r), " "); got != withBand[i] {
						t.Errorf("%s row %d text %q, want %q", name, i, withBand[i], got)
					}
				}
				forceColourProfile(t, termenv.TrueColor)
			}
		}
	}
}

func TestViewDrawerDarkLightAnd256(t *testing.T) {
	cases := []struct {
		profile termenv.Profile
		dark    bool
		hex     string
	}{
		{termenv.TrueColor, true, drawer.Dark},
		{termenv.TrueColor, false, drawer.Light},
		{termenv.ANSI256, true, drawer.Dark},
		{termenv.ANSI256, false, drawer.Light},
	}
	for _, c := range cases {
		name := fmt.Sprintf("profile %v dark %v", c.profile, c.dark)
		lipgloss.SetHasDarkBackground(c.dark)
		t.Cleanup(func() { lipgloss.SetHasDarkBackground(true) })
		a := restDrawer(t, 80, 24, "as built")
		forceColourProfile(t, c.profile)
		// the renderer's own conversion of the table's value
		want := c.profile.Color(c.hex).Sequence(true)
		if drawerParams() != want {
			t.Fatalf("%s: drawer background %q, want %q", name, drawerParams(), want)
		}
		wantShownRows(t, name, a, 80, a.layout().Drawer)
	}
}

func TestViewDrawerRowsThroughAppKeepStyles(t *testing.T) {
	a := restDrawer(t, 80, 24, "as built")
	lines := []string{
		"a\x1b[7mb\x1b[27mc",
		"d\x1b[48;2;1;2;3me\x1b[0mf",
		"g\x1b[38;2;4;5;6mhi\x1b[0mj",
		"日本éx",
	}
	var rows []FollowRow
	for i := range lines {
		rows = append(rows, FollowRow{Item: "x", Char: i, End: i + 1})
	}
	a.reviewsDrawer.rowsFn = func() ([]string, []FollowRow) { return lines, rows }
	frame := frameRows(a)
	first := drawerFirst(a)
	if len(bandCells(t, frame[first+1])) != 80 {
		t.Fatalf("row cells %d", len(bandCells(t, frame[first+1])))
	}
	onDrawer := func(c bandCell) bool { return c.backgroundN == drawerParams() }

	cells := bandCells(t, frame[first+1])
	if !cells[1].reverse || !onDrawer(cells[0]) || !onDrawer(cells[2]) || !onDrawer(cells[79]) {
		t.Errorf("reverse video row: %+v", cells[:4])
	}
	cells = bandCells(t, frame[first+2])
	if cells[1].backgroundN == drawerParams() || cells[1].backgroundN == "" || !onDrawer(cells[0]) || !onDrawer(cells[2]) {
		t.Errorf("own background row: %+v", cells[:4])
	}
	cells = bandCells(t, frame[first+3])
	if !onDrawer(cells[0]) || !onDrawer(cells[1]) || !onDrawer(cells[2]) || !onDrawer(cells[3]) || !onDrawer(cells[4]) {
		t.Errorf("foreground row not on drawer: %+v", cells[:5])
	}
	if cells[0].foreground != "" || cells[1].foreground == "" || cells[2].foreground != cells[1].foreground || cells[3].foreground != "" {
		t.Errorf("foreground row foregrounds: %+v", cells[:5])
	}
	row := frame[first+4]
	if got := ansi.StringWidth(row); got != 80 {
		t.Errorf("wide row is %d cells, want 80", got)
	}
	if !strings.Contains(ansi.Strip(row), "é") {
		t.Errorf("combining mark lost: %q", ansi.Strip(row))
	}
	if len(bandCells(t, row)) != 80 {
		t.Errorf("wide row has %d cells", len(bandCells(t, row)))
	}
}

func TestViewDrawerBaseOnlyOnDrawerRows(t *testing.T) {
	for _, open := range []bool{true, false} {
		a := bandApp(t, 80, 40)
		a.state.ConnState = ConnStateReconnecting
		a.state.Status.RosterFileChanged = true
		if open {
			a.openDrawer(0)
			a.reviewsDrawer.animPos, a.reviewsDrawer.animating = 1, false
			a.syncDrawerWant()
		}
		hs := a.layout()
		if hs.Banners != 2 {
			t.Fatalf("layout %+v", hs)
		}
		rows := frameRows(a)
		wantBand(t, "header", rows[0], 80)
		firstBanner := 1 + hs.Body
		for i := firstBanner; i < firstBanner+hs.Banners; i++ {
			if rowHasDrawer(t, rows[i]) {
				t.Errorf("banner row %d carries drawer", i)
			}
		}
		if rowHasDrawer(t, rows[firstBanner-1]) {
			t.Error("last chat row carries drawer")
		}
		first := drawerFirst(a)
		for i := first; i < first+hs.Drawer; i++ {
			if rowHasChrome(t, rows[i]) {
				t.Errorf("drawer row %d carries chrome", i)
			}
		}
		for i := first + hs.Drawer; i < len(rows); i++ {
			wantBand(t, "foot row", rows[i], 80)
			if rowHasDrawer(t, rows[i]) {
				t.Errorf("foot row %d carries drawer", i)
			}
		}
	}
}

func TestViewDrawerClosedAfterAnimationCarriesNoDrawer(t *testing.T) {
	a := bandApp(t, 80, 24)
	if frameHasDrawer(t, a) {
		t.Fatal("drawer painted before it was first opened")
	}
	a.openDrawer(0)
	for i := 0; i < 2000 && a.reviewsDrawer.IsAnimating(); i++ {
		a.reviewsDrawer.Step()
		a.syncDrawerWant()
	}
	if !frameHasDrawer(t, a) {
		t.Fatal("open drawer not painted")
	}
	a.closeDrawer()
	a.reviewsDrawer.animPos = 0.5
	if !frameHasDrawer(t, a) {
		t.Fatal("closing drawer not painted")
	}
	for i := 0; i < 2000 && a.reviewsDrawer.IsAnimating(); i++ {
		a.reviewsDrawer.Step()
		a.syncDrawerWant()
	}
	if a.reviewsDrawer.Visible() || frameHasDrawer(t, a) {
		t.Error("drawer painted after the closing animation finished")
	}
	if got := len(frameRows(a)); got != 24 {
		t.Errorf("frame is %d rows", got)
	}
}

func TestViewDrawerAnimationDirections(t *testing.T) {
	for _, opening := range []bool{true, false} {
		a := restDrawer(t, 80, 24, "as built")
		d := a.reviewsDrawer
		d.open, d.animating = opening, true
		a.syncDrawerWant()
		for _, shown := range []int{3, 0, 1} {
			d.animPos = (float64(shown) + 0.1) / float64(a.layout().Drawer)
			wantShownRows(t, fmt.Sprintf("opening=%v shown %d", opening, shown), a, 80, shown)
			if shown == 0 {
				if frameHasDrawer(t, a) {
					t.Errorf("opening=%v: a frame showing no row carries drawer", opening)
				}
				if got := len(frameRows(a)); got != 24 {
					t.Errorf("frame is %d rows", got)
				}
			}
		}
	}
}

func TestViewDrawerShortContentWhileSliding(t *testing.T) {
	a := restDrawer(t, 80, 24, "as built")
	lines := []string{"one", "two"}
	a.reviewsDrawer.rowsFn = func() ([]string, []FollowRow) {
		return lines, []FollowRow{{Item: "x", Char: 0, End: 3}, {Item: "x", Char: 3, End: 6}}
	}
	d := a.reviewsDrawer
	d.animating = true
	d.animPos = 5.1 / 7
	wantShownRows(t, "five of seven", a, 80, 5)
	rows := frameRows(a)
	first := drawerFirst(a)
	if !strings.Contains(rows[first+2], "two") || ansi.Strip(rows[first+3]) != strings.Repeat(" ", 80) || ansi.Strip(rows[first+4]) != strings.Repeat(" ", 80) {
		t.Errorf("rows 3-5: %q %q %q", ansi.Strip(rows[first+2]), ansi.Strip(rows[first+3]), ansi.Strip(rows[first+4]))
	}
}

func TestViewDrawerClosedWhileOpeningFollowsFrames(t *testing.T) {
	a := bandApp(t, 80, 24)
	a.openDrawer(0)
	d := a.reviewsDrawer
	d.animPos = 2.1 / 7
	wantShownRows(t, "opening, two rows", a, 80, 2)
	a.closeDrawer()
	if d.IsOpen() || !d.IsAnimating() {
		t.Fatalf("open %v animating %v", d.IsOpen(), d.IsAnimating())
	}
	wantShownRows(t, "closed at two rows", a, 80, 2)
	d.animPos = 3.1 / 7
	wantShownRows(t, "one row more", a, 80, 3)
}

func TestViewDrawerWithoutBandIsUnpainted(t *testing.T) {
	for _, profile := range []termenv.Profile{termenv.ANSI, termenv.Ascii} {
		a := restDrawer(t, 80, 24, "as built")
		forceColourProfile(t, profile)
		hs := a.layout()
		rows := frameRows(a)
		first := drawerFirst(a)
		for i := first; i < first+hs.Drawer; i++ {
			for _, c := range bandCells(t, rows[i]) {
				if c.backgroundN != "" {
					t.Errorf("profile %v row %d has a background: %q", profile, i, rows[i])
					break
				}
			}
			if profile == termenv.Ascii && strings.Contains(rows[i], "\x1b[") {
				t.Errorf("colour off: drawer row %d holds a style: %q", i, rows[i])
			}
		}
		if profile == termenv.ANSI {
			if hs.Rules != 2 {
				t.Fatalf("layout %+v has no fallback rules", hs)
			}
			if got := ansi.Strip(rows[first+hs.Drawer]); got != strings.Repeat("─", 80) {
				t.Errorf("row below the allotment is %q, not the rule", got)
			}
		}
	}
}

func TestViewDrawerSixteenColoursRuleBelowAllotmentWhileSliding(t *testing.T) {
	a := restDrawer(t, 80, 24, "as built")
	forceColourProfile(t, termenv.ANSI)
	d := a.reviewsDrawer
	d.animating = true
	d.animPos = 3.1 / 7
	hs := a.layout()
	rows := frameRows(a)
	first := drawerFirst(a)
	if hs.Rules != 2 || hs.Drawer != 7 {
		t.Fatalf("layout %+v", hs)
	}
	if got := ansi.Strip(rows[first+7]); got != strings.Repeat("─", 80) {
		t.Errorf("rule is not below the seventh row: %q", got)
	}
	for i := first + 3; i < first+7; i++ {
		if strings.TrimSpace(ansi.Strip(rows[i])) != "" {
			t.Errorf("row %d should be empty: %q", i, rows[i])
		}
	}
}

func TestViewDrawerSixteenColoursCrowdedFrameHasNoRules(t *testing.T) {
	a := restDrawer(t, 80, 24, "as built")
	forceColourProfile(t, termenv.ANSI)
	a.state.ConnState = ConnStateReconnecting
	a.state.Status.RosterFileChanged = true
	a.attached.tokens = []attachmentToken{{path: "a.txt"}}
	a.attached.sizes = map[string]int64{"a.txt": 10}
	a.input.SetValue("1\n2\n3\n4\n5\n6")
	hs := a.layout()
	if hs.Rules != 0 || hs.Attached != 1 {
		t.Fatalf("layout %+v", hs)
	}
	rows := frameRows(a)
	rule := strings.Repeat("─", 80)
	first := drawerFirst(a)
	for _, i := range []int{2, first + hs.Drawer} {
		if ansi.Strip(rows[i]) == rule {
			t.Errorf("row %d is a fallback rule", i)
		}
	}
	for i := first; i < first+hs.Drawer; i++ {
		for _, c := range bandCells(t, rows[i]) {
			if c.backgroundN != "" {
				t.Errorf("drawer row %d has a background", i)
				break
			}
		}
	}
}

func TestViewDrawerNoColourDrawsNoStyle(t *testing.T) {
	a := restDrawer(t, 80, 24, "as built")
	a.terminalCapabilities.Color = false // what NO_COLOR sets
	if a.bandOn() {
		t.Fatal("band on without colour")
	}
	hs := a.layout()
	rows := frameRows(a)
	first := drawerFirst(a)
	for i := first; i < first+hs.Drawer; i++ {
		if strings.Contains(rows[i], "\x1b") {
			t.Errorf("drawer row %d holds a style: %q", i, rows[i])
		}
	}
}

func TestViewDrawerShrinkingOutOfRegions(t *testing.T) {
	for _, closing := range []bool{false, true} {
		a := restDrawer(t, 80, 24, "as built")
		if closing {
			a.closeDrawer()
			a.reviewsDrawer.animPos = 0.5
			if !frameHasDrawer(t, a) {
				t.Fatal("closing frame not painted")
			}
		}
		a.Update(tea.WindowSizeMsg{Width: 79, Height: 24})
		if frameHasDrawer(t, a) {
			t.Errorf("closing=%v: drawer background after shrinking", closing)
		}
		if got := a.layout().Drawer; got != 0 {
			t.Errorf("closing=%v: %d drawer rows after shrinking", closing, got)
		}
		if got := len(frameRows(a)); got != 24 {
			t.Errorf("closing=%v: frame is %d rows", closing, got)
		}
	}
}

func TestViewDrawerResizeBetweenWidths(t *testing.T) {
	a := restDrawer(t, 100, 24, "long")
	for _, w := range []int{100, 190, 100} {
		a.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		if a.reviewsDrawer.IsAnimating() || !a.reviewsDrawer.IsOpen() {
			t.Fatalf("width %d: drawer state changed", w)
		}
		wantShownRows(t, fmt.Sprintf("width %d", w), a, w, a.layout().Drawer)
	}
}

// drawerTexts is the text of each row of the drawer's allotment, styles removed and
// trailing spaces ignored.
func drawerTexts(a *App) []string {
	first := drawerFirst(a)
	var out []string
	for _, r := range frameRows(a)[first : first+a.layout().Drawer] {
		out = append(out, strings.TrimRight(ansi.Strip(r), " "))
	}
	return out
}

func drawerReviewItem(blocks int) wire.ReviewItem {
	it := wire.ReviewItem{Participant: "alpha", Kind: "approve"}
	for i := 0; i < blocks; i++ {
		it.Blocks = append(it.Blocks, wire.ReviewBlock{BlockID: fmt.Sprintf("b%d", i), State: "ok"})
	}
	return it
}

func TestViewDrawerNewLinesCountUnchangedByPainting(t *testing.T) {
	for _, w := range []int{80, 100, 190} {
		a := restDrawer(t, w, 24, "long")
		d := a.reviewsDrawer
		d.Home(w, a.content)
		frameRows(a) // a layout while scrolled away
		d.UpdateReviews(d.selectedTurnID(), []wire.ReviewItem{drawerReviewItem(48)})
		painted := drawerTexts(a)
		if !strings.Contains(painted[0], "new lines") {
			t.Fatalf("width %d: header has no new-line count: %q", w, painted[0])
		}
		wantShownRows(t, fmt.Sprintf("width %d new lines", w), a, w, a.layout().Drawer)
		forceColourProfile(t, termenv.ANSI)
		plain := drawerTexts(a)
		forceColourProfile(t, termenv.TrueColor)
		for i := range painted {
			if painted[i] != plain[i] {
				t.Errorf("width %d row %d: painted %q, unpainted %q", w, i, painted[i], plain[i])
			}
		}
	}
}

func TestViewDrawerVisibleRowsAcrossResizes(t *testing.T) {
	// following at the bottom: the last row of the content stays the last row shown
	a := restDrawer(t, 100, 24, "long")
	for _, w := range []int{100, 190, 100} {
		a.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		rows := drawerTexts(a)
		lines := a.reviewsDrawer.lines(w, a.content)
		if got, want := rows[len(rows)-1], strings.TrimRight(ansi.Strip(lines[len(lines)-1]), " "); got != want {
			t.Errorf("following, width %d: last row %q, want %q", w, got, want)
		}
		if !a.reviewsDrawer.AtBottom() {
			t.Errorf("following, width %d: not at the bottom", w)
		}
	}

	// scrolled away: the row at the top of the view stays where it was
	a = restDrawer(t, 100, 24, "long")
	d := a.reviewsDrawer
	d.Home(100, a.content)
	d.Scroll(7, 100, a.content)
	frameRows(a)
	top := drawerTexts(a)[1]
	for _, w := range []int{100, 190, 100} {
		a.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		rows := drawerTexts(a)
		if d.AtBottom() {
			t.Errorf("scrolled away, width %d: back at the bottom", w)
		}
		if rows[1] != top {
			t.Errorf("scrolled away, width %d: top row %q, want %q", w, rows[1], top)
		}
		wantShownRows(t, fmt.Sprintf("scrolled width %d", w), a, w, a.layout().Drawer)
	}

	// scrolled to the last row of a short content: clamped, not blank
	a = restDrawer(t, 100, 24, "two rows")
	for _, w := range []int{100, 190, 100} {
		a.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		if rows := drawerTexts(a); rows[0] == "" || rows[1] == "" {
			t.Errorf("short content, width %d: rows %q", w, rows)
		}
	}
}
