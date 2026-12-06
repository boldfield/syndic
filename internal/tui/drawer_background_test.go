package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// drawerParams is the SGR parameters of the drawer background in the current profile.
func drawerParams() string {
	return strings.TrimSuffix(strings.TrimPrefix(backgroundSequence(drawer), "\x1b["), "m")
}

func rowOnDrawer(t *testing.T, row string, w int) bool {
	t.Helper()
	cells := bandCells(t, row)
	if len(cells) != w {
		return false
	}
	for _, c := range cells {
		if c.backgroundN != drawerParams() {
			return false
		}
	}
	return true
}

func rowHasDrawer(t *testing.T, row string) bool {
	t.Helper()
	for _, c := range bandCells(t, row) {
		if c.backgroundN == drawerParams() {
			return true
		}
	}
	return false
}

func settledDrawerApp(t *testing.T, w, h int) *App {
	t.Helper()
	a := bandApp(t, w, h)
	a.openDrawer(0)
	a.reviewsDrawer.animPos, a.reviewsDrawer.animating = 1, false
	a.syncDrawerWant()
	return a
}

func TestViewDrawerRowsPaintedAtRest(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {100, 24}, {190, 24}, {80, 31}, {100, 31}, {190, 31}} {
		a := settledDrawerApp(t, size[0], size[1])
		hs := a.layout()
		if hs.Drawer != 7 && hs.Drawer != 9 {
			t.Fatalf("%v: drawer rows %d", size, hs.Drawer)
		}
		rows := frameRows(a)
		first := 1 + hs.Body + hs.Banners
		for i := first; i < first+hs.Drawer; i++ {
			if !rowOnDrawer(t, rows[i], size[0]) {
				t.Errorf("%v row %d not on drawer: %q", size, i, rows[i])
			}
		}
		for _, i := range []int{first - 1, first + hs.Drawer} {
			if rowHasDrawer(t, rows[i]) {
				t.Errorf("%v row %d outside the drawer carries drawer", size, i)
			}
		}
		for i := first; i < first+hs.Drawer; i++ {
			if rowHasChrome(t, rows[i]) {
				t.Errorf("%v drawer row %d carries chrome", size, i)
			}
		}
	}
}

func TestViewDrawerRowsFollowAnimation(t *testing.T) {
	a := settledDrawerApp(t, 80, 24)
	hs := a.layout()
	d := a.reviewsDrawer
	first := 1 + hs.Body + hs.Banners
	for _, shown := range []int{0, 1, 3, 5, 7} {
		d.animating = true
		d.animPos = (float64(shown) + 0.1) / float64(hs.Drawer)
		if got := d.shownRows(); got != shown {
			t.Fatalf("shownRows %d, want %d", got, shown)
		}
		rows := frameRows(a)
		for i := 0; i < hs.Drawer; i++ {
			row := rows[first+i]
			if i < shown && !rowOnDrawer(t, row, 80) {
				t.Errorf("shown %d: row %d not painted", shown, i)
			}
			if i >= shown && (rowHasDrawer(t, row) || ansi.Strip(row) != "") {
				t.Errorf("shown %d: row %d should be empty and unpainted: %q", shown, i, row)
			}
		}
		if rowHasDrawer(t, rows[first-1]) || rowHasDrawer(t, rows[first+hs.Drawer]) {
			t.Errorf("shown %d: row outside the allotment painted", shown)
		}
	}
}

func TestViewDrawerClosedPaintsNothing(t *testing.T) {
	a := bandApp(t, 80, 24)
	for _, row := range frameRows(a) {
		if rowHasDrawer(t, row) {
			t.Fatalf("closed drawer painted: %q", row)
		}
	}
}

func TestViewDrawerNotPaintedWithout256Colours(t *testing.T) {
	a := settledDrawerApp(t, 80, 24)
	forceColourProfile(t, termenv.ANSI)
	if strings.Contains(a.View(), "48;") {
		t.Errorf("16-colour frame carries a 256-colour or true-colour background")
	}
}

func TestViewDrawerRowKeepsOwnBackgroundAndForeground(t *testing.T) {
	trueColorProfile(t)
	got := paintDrawerRow("a\x1b[48;2;1;2;3mb\x1b[0mc\x1b[38;2;4;5;6md\x1b[0me", 8)
	cells := bandCells(t, got)
	if len(cells) != 8 {
		t.Fatalf("%d cells", len(cells))
	}
	for i, c := range cells {
		switch i {
		case 1:
			if c.backgroundN == drawerParams() || c.backgroundN == "" {
				t.Errorf("cell 1 lost its background: %+v", c)
			}
		default:
			if c.backgroundN != drawerParams() {
				t.Errorf("cell %d not on drawer: %+v", i, c)
			}
		}
	}
	if cells[3].foreground == "" || cells[4].foreground != "" {
		t.Errorf("foreground not kept: %+v %+v", cells[3], cells[4])
	}
	wide := bandCells(t, paintDrawerRow("日本é", 10))
	if len(wide) != 10 {
		t.Errorf("wide row %d cells, want 10", len(wide))
	}
}

func TestDrawerContrastAndDistinctness(t *testing.T) {
	data, err := os.ReadFile("testdata/v6/style.md")
	if err != nil {
		t.Fatal(err)
	}
	dark, light := map[string]string{}, map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		c := strings.Split(line, "|")
		if len(c) < 4 {
			continue
		}
		role := strings.TrimSpace(c[1])
		d, l := strings.Trim(strings.TrimSpace(c[2]), "`"), strings.Trim(strings.TrimSpace(c[3]), "`")
		if !strings.HasPrefix(d, "#") || !strings.HasPrefix(l, "#") {
			continue
		}
		dark[role], light[role] = d, l
	}
	if dark["drawer"] != drawer.Dark || light["drawer"] != drawer.Light {
		t.Fatalf("drawer constants differ from table %q/%q", dark["drawer"], light["drawer"])
	}
	for _, role := range []string{"text", "dim", "approve", "warn", "block", "accent", "override"} {
		if r := contrastRatio(t, dark[role], drawer.Dark); r < 4.5 {
			t.Errorf("%s dark on drawer %.2f", role, r)
		}
		if r := contrastRatio(t, light[role], drawer.Light); r < 4.5 {
			t.Errorf("%s light on drawer %.2f", role, r)
		}
	}
	for _, role := range []string{"chrome", "selection", "code"} {
		if dark[role] == drawer.Dark || light[role] == drawer.Light {
			t.Errorf("drawer equals %s", role)
		}
	}
}
