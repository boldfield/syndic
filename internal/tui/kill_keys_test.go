package tui

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

var (
	keyAltD         = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d"), Alt: true}
	keyAltDelete    = tea.KeyMsg{Type: tea.KeyDelete, Alt: true}
	keyAltBackspace = tea.KeyMsg{Type: tea.KeyBackspace, Alt: true}
)

// killKeyCases are the six kill keys, each with the cursor's distance from
// the end of "one two three" that makes it remove something.
var killKeyCases = []struct {
	name    string
	key     tea.KeyMsg
	forward bool
}{
	{"ctrl+k", ctrl(tea.KeyCtrlK), true},
	{"alt+d", keyAltD, true},
	{"alt+delete", keyAltDelete, true},
	{"ctrl+u", ctrl(tea.KeyCtrlU), false},
	{"ctrl+w", ctrl(tea.KeyCtrlW), false},
	{"alt+backspace", keyAltBackspace, false},
}

// positionForKill puts "one two three" in the input with the cursor where the
// key has something to remove.
func positionForKill(a *App, forward bool) {
	typeRunes(a, "one two three")
	if forward {
		press(a, ctrl(tea.KeyCtrlA))
		pressN(a, tea.KeyRight, 4)
	}
}

func TestEveryKillKeyFollowedByCtrlYRestoresTheRemovedText(t *testing.T) {
	for _, tc := range killKeyCases {
		t.Run(tc.name, func(t *testing.T) {
			a := offlineApp(t)
			positionForKill(a, tc.forward)
			press(a, tc.key)
			if a.input.Value() == "one two three" || a.killBuf == "" {
				t.Fatalf("%s removed nothing: value %q kill buffer %q", tc.name, a.input.Value(), a.killBuf)
			}
			press(a, ctrl(tea.KeyCtrlY))
			if got := a.input.Value(); got != "one two three" {
				t.Fatalf("after Ctrl+Y the input is %q, want it restored", got)
			}
		})
	}
}

func TestAltDeleteKillsAsAltDDoes(t *testing.T) {
	run := func(key tea.KeyMsg) (value, buf string, cursor int) {
		a := offlineApp(t)
		positionForKill(a, true)
		press(a, key)
		return a.input.Value(), a.killBuf, inputOffset(a.input)
	}
	dv, db, dc := run(keyAltD)
	wv, wb, wc := run(keyAltDelete)
	if dv != wv || db != wb || dc != wc || db == "" {
		t.Fatalf("Alt+D left %q, buffer %q, cursor %d; Alt+Delete left %q, buffer %q, cursor %d", dv, db, dc, wv, wb, wc)
	}
}

func TestTwoKillsInARowAccumulateInTheRightOrder(t *testing.T) {
	t.Run("forward appends", func(t *testing.T) {
		a := offlineApp(t)
		typeRunes(a, "one two three")
		press(a, ctrl(tea.KeyCtrlA))
		press(a, keyAltD)
		press(a, keyAltDelete)
		if a.input.Value() != " three" {
			t.Fatalf("input = %q", a.input.Value())
		}
		press(a, ctrl(tea.KeyCtrlY))
		if got := a.input.Value(); got != "one two three" {
			t.Fatalf("yank gave %q, want the two words in their order", got)
		}
	})
	t.Run("backward prepends", func(t *testing.T) {
		a := offlineApp(t)
		typeRunes(a, "one two three")
		press(a, ctrl(tea.KeyCtrlW))
		press(a, keyAltBackspace)
		if a.input.Value() != "one " {
			t.Fatalf("input = %q", a.input.Value())
		}
		press(a, ctrl(tea.KeyCtrlY))
		if got := a.input.Value(); got != "one two three" {
			t.Fatalf("yank gave %q, want the two words in their order", got)
		}
	})
}

func TestCursorMovementBetweenTwoKillsMakesTheSecondReplaceTheFirst(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "one two three")
	press(a, ctrl(tea.KeyCtrlW)) // "three"
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	press(a, ctrl(tea.KeyCtrlW)) // "two"
	if a.killBuf != "two" {
		t.Fatalf("kill buffer = %q, want the second kill alone", a.killBuf)
	}
	a.clearInput()
	press(a, ctrl(tea.KeyCtrlY))
	if got := a.input.Value(); got != "two" {
		t.Fatalf("yank gave %q, want the second kill alone", got)
	}
}

func TestKillBufferSurvivesASubmit(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "keep this")
	press(a, ctrl(tea.KeyCtrlU))
	submitOffline(a, "something else")
	if a.killBuf != "keep this" {
		t.Fatalf("kill buffer after a submit = %q", a.killBuf)
	}
	press(a, ctrl(tea.KeyCtrlY))
	if got := a.input.Value(); got != "keep this" {
		t.Fatalf("yank after a submit gave %q", got)
	}
}

// The README's key table and /help state the same rules.
func TestHelpAndReadmeStateTheSameKeyRules(t *testing.T) {
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(raw)
	table := readme[strings.Index(readme, "### Keys"):]
	table = table[:strings.Index(table, "### Commands")]

	helpLine := func(prefix string) string {
		for _, l := range keyHelp {
			if strings.HasPrefix(l, prefix+" ") {
				return l
			}
		}
		return ""
	}
	readmeRow := func(key string) string {
		for _, l := range strings.Split(table, "\n") {
			if strings.HasPrefix(l, "| "+key+" |") {
				return l
			}
		}
		return ""
	}
	for _, key := range []string{"Ctrl+C", "Ctrl+D"} {
		for name, text := range map[string]string{"/help": helpLine(key), "README": readmeRow(key)} {
			if !strings.Contains(text, "twice") {
				t.Errorf("%s does not state the two-press rule for %s: %q", name, key, text)
			}
		}
	}
	for _, key := range []string{"Ctrl+_", "Ctrl+P", "Ctrl+N", "Ctrl+R"} {
		if helpLine(key) == "" {
			t.Errorf("/help does not list %s", key)
		}
		if readmeRow(key) == "" {
			t.Errorf("the README's key table does not list %s", key)
		}
	}
	for name, text := range map[string]string{"/help": strings.Join(keyHelp, "\n"), "README": table} {
		for _, bad := range []string{"one press", "On an empty input, detach.", "on an empty one, detach"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s still says %q", name, bad)
			}
		}
	}
	for _, key := range []string{"Ctrl+A", "Ctrl+E", "Ctrl+B", "Ctrl+F", "Alt+B", "Alt+F", "Ctrl+T", "Alt+U", "Alt+L", "Alt+C"} {
		if !strings.Contains(strings.Join(keyHelp, "\n"), key) {
			t.Errorf("/help does not list %s", key)
		}
		if !strings.Contains(table, key) {
			t.Errorf("the README's key table does not list %s", key)
		}
	}
	if !strings.Contains(table, "Option or Alt as Meta") {
		t.Error("the README's key table has no note on Option or Alt as Meta")
	}
}

// Every /help key line puts its description in the shared column.
func TestHelpKeyLinesShareTheDescriptionColumn(t *testing.T) {
	const column = 26
	for _, l := range keyHelp {
		if strings.HasPrefix(l, "Detaching") {
			continue
		}
		if len(l) <= column || l[column-1] != ' ' || l[column] == ' ' {
			t.Errorf("help line %q does not start its description at column %d", l, column+1)
		}
	}
}
