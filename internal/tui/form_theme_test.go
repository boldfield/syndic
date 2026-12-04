package tui

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// styleTableColours reads the hex colours of the style table by role, for the
// dark and the light variant.
func styleTableColours(t *testing.T) (dark, light map[string]string) {
	t.Helper()
	data, err := os.ReadFile("testdata/v6/style.md")
	if err != nil {
		t.Fatal(err)
	}
	hexRe := regexp.MustCompile("^`(#[0-9a-fA-F]{6})`$")
	dark, light = map[string]string{}, map[string]string{}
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
	return dark, light
}

var sgrSequence = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// foregroundColours is every true-colour foreground the rows set, as r;g;b. A
// foreground in any other form fails the test.
func foregroundColours(t *testing.T, rows []string) map[[3]int]bool {
	t.Helper()
	out := map[[3]int]bool{}
	for _, row := range rows {
		for _, m := range sgrSequence.FindAllStringSubmatch(row, -1) {
			f := strings.Split(m[1], ";")
			for i := 0; i < len(f); i++ {
				n, _ := strconv.Atoi(f[i])
				switch {
				case n == 38 && i+4 < len(f) && f[i+1] == "2":
					var c [3]int
					for k := range c {
						c[k], _ = strconv.Atoi(f[i+2+k])
					}
					out[c] = true
					i += 4
				case n == 48 && i+4 < len(f) && f[i+1] == "2":
					i += 4
				case n == 38, n >= 30 && n <= 37, n >= 90 && n <= 97:
					t.Errorf("row sets a foreground outside true colour: %q", row)
				}
			}
		}
	}
	return out
}

// hexRGB is the r, g, b of a hex colour.
func hexRGB(hex string) [3]int {
	var c [3]int
	_, _ = fmt.Sscanf(hex, "#%02x%02x%02x", &c[0], &c[1], &c[2])
	return c
}

// sameColour reports whether two colours differ by at most one in each
// channel: the renderer rounds when it converts.
func sameColour(a, b [3]int) bool {
	for i := range a {
		if d := a[i] - b[i]; d > 1 || d < -1 {
			return false
		}
	}
	return true
}

// formCase opens one of the forms on a colour terminal and returns the app.
type formCase struct {
	name string
	open func(t *testing.T) *App
	form func(a *App) *huh.Form
}

func colourEffectApp(t *testing.T, state string) *App {
	t.Helper()
	a := effectRig(t, &applyEngine{}, state)
	a.terminalCapabilities.Color = true
	forceColourProfile(t, termenv.TrueColor)
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if state == "stopped" {
		ti := a.state.Turns["t1"]
		ti.Effects[0].State = "done"
		ti.Effects[1].State = "failed"
		a.state.Turns["t1"] = ti
	}
	typeRunes(a, "/apply")
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
	if a.applyForm == nil || a.applyForm.huhForm == nil {
		t.Fatalf("/apply opened no Huh form; refusal %q", a.refusal)
	}
	return a
}

func colourReasonApp(t *testing.T, typed string) *App {
	t.Helper()
	a := bandApp(t, 100, 40)
	runCmd(t, a, openReasonForm(a, []string{"override turn t0?"}, &overridePrompt{turn: "t0"}))
	if a.reasonForm == nil {
		t.Fatal("no reason form")
	}
	if typed == "" {
		// An empty submit shows the error.
		runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
	} else {
		typeRunes(a, typed)
	}
	return a
}

func formCases() []formCase {
	apply := func(a *App) *huh.Form { return a.applyForm.huhForm }
	reason := func(a *App) *huh.Form { return a.reasonForm.huhForm }
	return []formCase{
		{"apply change set", func(t *testing.T) *App {
			a := colourApplyRig(t, &applyEngine{})
			forceColourProfile(t, termenv.TrueColor)
			a.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
			return a
		}, apply},
		{"apply effect set", func(t *testing.T) *App { return colourEffectApp(t, "appliable") }, apply},
		{"apply stopped effect set", func(t *testing.T) *App { return colourEffectApp(t, "stopped") }, apply},
		{"reason with error", func(t *testing.T) *App { return colourReasonApp(t, "") }, reason},
		{"reason typed", func(t *testing.T) *App { return colourReasonApp(t, "because") }, reason},
	}
}

func formRows(a *App) []string {
	rows := frameRows(a)
	return rows[len(rows)-a.layout().Refusal-a.layout().Input-1 : len(rows)-1]
}

func TestFormThemeColoursAreStyleTableRoles(t *testing.T) {
	dark, light := styleTableColours(t)
	defaults := []string{"#02ba84", "#f780e2", "#7571f9", "#5a56e0"}
	for _, variant := range []struct {
		name   string
		isDark bool
		table  map[string]string
	}{{"dark", true, dark}, {"light", false, light}} {
		for _, fc := range formCases() {
			t.Run(variant.name+"/"+fc.name, func(t *testing.T) {
				lipgloss.SetHasDarkBackground(variant.isDark)
				t.Cleanup(func() { lipgloss.SetHasDarkBackground(true) })
				a := fc.open(t)
				used := foregroundColours(t, formRows(a))
				if len(used) == 0 {
					t.Fatal("the form uses no foreground colour")
				}
				for c := range used {
					role := ""
					for _, r := range []string{"text", "dim", "accent", "block", "rule"} {
						if sameColour(c, hexRGB(variant.table[r])) {
							role = r
						}
					}
					if role == "" {
						t.Errorf("foreground %v is not text, dim, accent, block or rule", c)
						continue
					}
					if role == "rule" {
						continue
					}
					if r := contrastRatio(t, variant.table[role], variant.table["chrome"]); r < 4.5 {
						t.Errorf("%s on chrome: contrast %.2f < 4.5", role, r)
					}
					for _, d := range defaults {
						if sameColour(c, hexRGB(d)) {
							t.Errorf("the form uses the default theme's %s", d)
						}
					}
				}
			})
		}
	}
}

func TestFormThemeKeepsTheRowsOfTheDefaultTheme(t *testing.T) {
	for _, fc := range formCases() {
		t.Run(fc.name, func(t *testing.T) {
			a := fc.open(t)
			// Styles removed: the text of the rows.
			got := ansi.Strip(strings.Join(formRows(a), "\n"))
			fc.form(a).WithTheme(huh.ThemeCharm())
			want := ansi.Strip(strings.Join(formRows(a), "\n"))
			if got != want {
				t.Errorf("rows differ from the default theme's:\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestFormThemeRowsCarryChromeExceptTheCursor(t *testing.T) {
	for _, fc := range formCases() {
		t.Run(fc.name, func(t *testing.T) {
			a := fc.open(t)
			for i, row := range formRows(a) {
				for j, c := range bandCells(t, row) {
					if !c.chrome && !c.reverse {
						t.Errorf("row %d cell %d has no chrome: %+v", i, j, c)
						break
					}
				}
			}
		})
	}
}
