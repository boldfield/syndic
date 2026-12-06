package tui

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func drawerRowsOf(a *App) []string {
	hs := a.layout()
	rows := frameRows(a)
	first := 1 + hs.Body + hs.Banners
	if hs.Rules > 0 {
		first++
	}
	return rows[first : first+hs.Drawer]
}

func rowOnDrawer(row string) bool {
	return strings.Contains(row, backgroundSequence(drawer))
}

func TestViewDrawerRowsPaintedAtRest(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {100, 31}, {190, 31}} {
		a := bandApp(t, size[0], size[1])
		a.openDrawer(0)
		a.reviewsDrawer.animPos, a.reviewsDrawer.animating = 1, false
		a.syncDrawerWant()
		rows := drawerRowsOf(a)
		if len(rows) == 0 {
			t.Fatalf("%v: no drawer rows", size)
		}
		for i, row := range rows {
			if !rowOnDrawer(row) || ansi.StringWidth(row) != size[0] {
				t.Errorf("%v row %d not painted to width: %q", size, i, row)
			}
			wantNoChrome(t, "drawer row", row)
		}
	}
}

func TestViewDrawerRowsFollowAnimation(t *testing.T) {
	a := bandApp(t, 80, 24)
	a.openDrawer(0)
	a.syncDrawerWant()
	d := a.reviewsDrawer
	d.animating, d.animPos = true, 3.0/7
	rows := drawerRowsOf(a)
	if len(rows) != 7 {
		t.Fatalf("%d drawer rows", len(rows))
	}
	for i, row := range rows {
		if got, want := rowOnDrawer(row), i < 3; got != want {
			t.Errorf("row %d painted %v, want %v", i, got, want)
		}
	}
	d.animPos = 0
	for i, row := range drawerRowsOf(a) {
		if rowOnDrawer(row) || row != "" {
			t.Errorf("row %d of an empty frame: %q", i, row)
		}
	}
}

func TestViewDrawerClosedOrUnbandedHasNoBackground(t *testing.T) {
	a := bandApp(t, 80, 24)
	if strings.Contains(a.View(), backgroundSequence(drawer)) {
		t.Error("closed drawer paints")
	}
	a.openDrawer(0)
	a.reviewsDrawer.animPos, a.reviewsDrawer.animating = 1, false
	a.syncDrawerWant()
	forceColourProfile(t, termenv.ANSI)
	if strings.Contains(a.View(), "48;") {
		t.Error("16-colour frame has a background")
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
