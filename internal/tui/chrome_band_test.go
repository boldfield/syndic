package tui

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// bandCell is one cell of a painted row.
type bandCell struct {
	text        string
	chrome      bool
	otherBg     bool
	reverse     bool
	foreground  string
	backgroundN string
}

// trueColorProfile draws with 24-bit colour for the test.
func trueColorProfile(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

// bandCells expands a painted row into its cells by interpreting the SGR
// sequences independently of paintBand.
func bandCells(t *testing.T, row string) []bandCell {
	t.Helper()
	chromeParams := strings.TrimSuffix(strings.TrimPrefix(chromeBackground(), "\x1b["), "m")
	var bg, fg string
	reverse := false
	var cells []bandCell
	for i := 0; i < len(row); {
		if strings.HasPrefix(row[i:], "\x1b[") {
			end := strings.IndexAny(row[i+2:], "@ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
			if end < 0 {
				t.Fatalf("unterminated escape in %q", row)
			}
			end += i + 2
			if row[end] == 'm' {
				f := strings.Split(row[i+2:end], ";")
				for j := 0; j < len(f); j++ {
					n, _ := strconv.Atoi(f[j])
					take := func(k int) string {
						s := strings.Join(f[j:min(j+k, len(f))], ";")
						j += k - 1
						return s
					}
					switch {
					case f[j] == "" || n == 0:
						bg, fg, reverse = "", "", false
					case n == 7:
						reverse = true
					case n == 27:
						reverse = false
					case n == 49:
						bg = ""
					case n == 39:
						fg = ""
					case n == 48 && j+1 < len(f) && f[j+1] == "5":
						bg = take(3)
					case n == 48 && j+1 < len(f) && f[j+1] == "2":
						bg = take(5)
					case n == 38 && j+1 < len(f) && f[j+1] == "5":
						fg = take(3)
					case n == 38 && j+1 < len(f) && f[j+1] == "2":
						fg = take(5)
					case n >= 40 && n <= 47, n >= 100 && n <= 107:
						bg = f[j]
					case n >= 30 && n <= 37, n >= 90 && n <= 97, n == 2 || n == 1:
						fg += f[j] + ";"
					}
				}
			}
			i = end + 1
			continue
		}
		var cluster string
		rest := row[i:]
		w := 0
		for _, r := range rest {
			if strings.HasPrefix(rest[w:], "\x1b") {
				break
			}
			cluster += string(r)
			w += len(string(r))
			if ansi.StringWidth(cluster) > 0 && (w >= len(rest) || !isCombining(rest[w:])) {
				break
			}
		}
		i += w
		for k := 0; k < max(ansi.StringWidth(cluster), 1); k++ {
			c := bandCell{reverse: reverse, foreground: fg, backgroundN: bg}
			if k == 0 {
				c.text = cluster
			}
			c.chrome = bg == chromeParams
			c.otherBg = bg != "" && bg != chromeParams
			cells = append(cells, c)
		}
	}
	return cells
}

func isCombining(s string) bool {
	for _, r := range s {
		return ansi.StringWidth(string(r)) == 0 && r != 0x1b
	}
	return false
}

func TestPaintBandCells(t *testing.T) {
	trueColorProfile(t)
	const width = 20
	cases := []struct {
		name string
		row  string
		// per-cell expectations by column: "c" chrome, "o" other background, "r" reverse
		wantByText map[string]string
	}{
		{"plain text shorter than width", "hello", map[string]string{"h": "c", "o": "c"}},
		{"empty row", "", nil},
		{"foreground then reset", "\x1b[2mdim\x1b[0m more", map[string]string{"d": "c", "m": "c", "o": "c"}},
		{"cursor reverse", "ab\x1b[7mX\x1b[0mcd", map[string]string{"a": "c", "X": "r", "c": "c", "d": "c"}},
		{"cursor reverse with short reset", "ab\x1b[7mX\x1b[mcd", map[string]string{"a": "c", "X": "r", "c": "c"}},
		{"reverse ended by 27", "ab\x1b[7mX\x1b[27mcd", map[string]string{"X": "r", "c": "c"}},
		{"16 colour background", "a\x1b[44mB\x1b[0mc", map[string]string{"a": "c", "B": "o", "c": "c"}},
		{"bright background", "a\x1b[104mB\x1b[0mc", map[string]string{"a": "c", "B": "o", "c": "c"}},
		{"256 colour background", "a\x1b[48;5;75mB\x1b[0mc", map[string]string{"a": "c", "B": "o", "c": "c"}},
		{"true colour background", "a\x1b[48;2;1;2;3mB\x1b[0mc", map[string]string{"a": "c", "B": "o", "c": "c"}},
		{"background ended by 49", "a\x1b[44mB\x1b[49mc", map[string]string{"a": "c", "B": "o", "c": "c"}},
		{"several codes with reverse", "a\x1b[1;38;5;75;7mB\x1b[mc", map[string]string{"a": "c", "B": "r", "c": "c"}},
		{"foreground 256 colour number is not a background", "\x1b[38;5;44mA\x1b[0m", map[string]string{"A": "c"}},
		{"reset together with a background", "\x1b[7ma\x1b[0;44mb\x1b[0mc", map[string]string{"a": "r", "b": "o", "c": "c"}},
		{"non-SGR sequence passes", "a\x1b[2Kb", map[string]string{"a": "c", "b": "c"}},
		{"reverse running to the end of the row", "ab\x1b[7mc", map[string]string{"c": "r"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := paintBand(tc.row, width)
			cells := bandCells(t, got)
			if len(cells) != width {
				t.Fatalf("got %d cells, want %d: %q", len(cells), width, got)
			}
			for i, c := range cells {
				want, ok := tc.wantByText[c.text]
				if !ok || c.text == "" {
					want = "c"
				}
				switch want {
				case "c":
					if !c.chrome || c.reverse {
						t.Errorf("cell %d %q: want chrome, got %+v", i, c.text, c)
					}
				case "o":
					if c.chrome || !c.otherBg {
						t.Errorf("cell %d %q: want its own background, got %+v", i, c.text, c)
					}
				case "r":
					if c.chrome || !c.reverse {
						t.Errorf("cell %d %q: want reverse and no chrome, got %+v", i, c.text, c)
					}
				}
			}
			if a, b := strings.TrimRight(ansi.Strip(got), " "), strings.TrimRight(ansi.Strip(tc.row), " "); a != b {
				t.Errorf("text changed: %q vs %q", a, b)
			}
			if !strings.HasSuffix(got, "\x1b[0m") {
				t.Errorf("row does not end with a reset: %q", got)
			}
			if after := bandCells(t, got+"z"); after[len(after)-1].chrome || after[len(after)-1].otherBg || after[len(after)-1].reverse {
				t.Errorf("background leaks into the next row")
			}
		})
	}
}

func TestPaintBandKeepsForeground(t *testing.T) {
	trueColorProfile(t)
	cells := bandCells(t, paintBand("\x1b[38;5;75mab\x1b[0mc", 5))
	if cells[0].foreground != "38;5;75" || !cells[0].chrome {
		t.Errorf("styled cell: %+v", cells[0])
	}
	if cells[2].foreground != "" || !cells[2].chrome {
		t.Errorf("cell after reset: %+v", cells[2])
	}
}

func TestPaintBandWidth(t *testing.T) {
	trueColorProfile(t)
	cases := []struct {
		name, row string
		width     int
	}{
		{"wide characters", "日本語", 10},
		{"wide characters styled", "\x1b[2m日本\x1b[0m語x", 12},
		{"combining characters", "éá", 6},
		{"already as wide", "abcdef", 6},
		{"longer than width is not cut", "abcdefgh", 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := paintBand(tc.row, tc.width)
			if w := ansi.StringWidth(got); w != max(tc.width, ansi.StringWidth(tc.row)) {
				t.Errorf("width %d, want %d: %q", w, max(tc.width, ansi.StringWidth(tc.row)), got)
			}
			if a, b := strings.TrimRight(ansi.Strip(got), " "), strings.TrimRight(ansi.Strip(tc.row), " "); a != b {
				t.Errorf("text changed: %q vs %q", a, b)
			}
			for i, c := range bandCells(t, got) {
				if !c.chrome {
					t.Errorf("cell %d lacks chrome", i)
				}
			}
		})
	}
}

func TestPaintBandEmptyRow(t *testing.T) {
	trueColorProfile(t)
	got := paintBand("", 7)
	if ansi.Strip(got) != strings.Repeat(" ", 7) {
		t.Errorf("got %q", ansi.Strip(got))
	}
}

func TestPaintBandUses256ColourProfile(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	got := paintBand("a", 3)
	if !strings.Contains(got, "48;5;") || strings.Contains(got, "48;2;") {
		t.Errorf("want a 256-colour background, got %q", got)
	}
}

func TestPaintBandRealRows(t *testing.T) {
	trueColorProfile(t)
	in := newInput()
	in.Focus()
	in.SetValue("first row\nsecond row\nthird row")
	app := NewApp(context.Background(), "")
	for _, width := range []int{80, 100, 190} {
		in.SetWidth(width)
		rows := map[string]string{
			"input":  renderInput(in, "", width, 3),
			"tabs":   app.tabBar(),
			"status": renderStatusLine(State{}, width, time.Unix(0, 0), true, false),
		}
		for name, block := range rows {
			for n, row := range strings.Split(block, "\n") {
				if ansi.StringWidth(row) > width {
					t.Fatalf("%s row %d is %d cells, over %d", name, n, ansi.StringWidth(row), width)
				}
				cells := bandCells(t, paintBand(row, width))
				if len(cells) != width {
					t.Fatalf("%s row %d at %d: %d cells", name, n, width, len(cells))
				}
				for i, c := range cells {
					if !c.chrome && !c.reverse {
						t.Errorf("%s row %d at %d, cell %d: %+v", name, n, width, i, c)
					}
				}
			}
		}
	}
}

func TestPaintBandInputCursorKeepsReverse(t *testing.T) {
	trueColorProfile(t)
	in := newInput()
	in.Focus()
	in.SetValue("abc")
	in.SetWidth(40)
	reversed := 0
	for _, row := range strings.Split(renderInput(in, "", 40, 1), "\n") {
		for _, c := range bandCells(t, paintBand(row, 40)) {
			if c.reverse {
				reversed++
				if c.chrome {
					t.Errorf("cursor cell has chrome: %+v", c)
				}
			} else if !c.chrome {
				t.Errorf("cell without chrome: %+v", c)
			}
		}
	}
	if reversed == 0 {
		t.Skip("the input drew no reverse-video cursor")
	}
}
