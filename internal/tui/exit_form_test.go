package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func armedFormRig(t *testing.T) *App {
	t.Helper()
	a := colourApplyRig(t, &applyEngine{})
	a.Update(resizeMsg(80, 24))
	return a
}

func viewText(a *App) string { return ansi.Strip(a.View()) }

func wantIn(t *testing.T, a *App, parts ...string) {
	t.Helper()
	v := viewText(a)
	for _, p := range parts {
		if !strings.Contains(v, p) {
			t.Fatalf("view lacks %q:\n%s", p, v)
		}
	}
}

func wantNotIn(t *testing.T, a *App, parts ...string) {
	t.Helper()
	v := viewText(a)
	for _, p := range parts {
		if strings.Contains(v, p) {
			t.Fatalf("view has %q:\n%s", p, v)
		}
	}
}

func TestApplyFormArmedShowsNoticeTitleAndChoices(t *testing.T) {
	a := armedFormRig(t)
	press(a, tea.KeyMsg{Type: tea.KeyCtrlD})
	wantIn(t, a, "Press Ctrl+C or Ctrl+D again", "Apply change set cs1", "Apply", "Discard", "Not now")
	a.Update(resizeMsg(40, 10))
	wantIn(t, a, "Press Ctrl+C or Ctrl+D again", "Not now")
	wantNotIn(t, a, "Discard")
	a.Update(resizeMsg(80, 24))
	press(a, tea.KeyMsg{Type: tea.KeyCtrlC})
	_ = a
}

func TestApplyFormSmallDrawsHighlightedChoice(t *testing.T) {
	for _, k := range []struct {
		key  tea.KeyMsg
		want string
	}{
		{tea.KeyMsg{Type: tea.KeyUp}, "Discard"},
		{tea.KeyMsg{Type: tea.KeyHome}, "Apply"},
		{tea.KeyMsg{Type: tea.KeyEnd}, "Not now"},
		{tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("g")}, "Apply"},
		{tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")}, "Not now"},
	} {
		a := armedFormRig(t)
		a.Update(resizeMsg(40, 10))
		a.Update(k.key)
		if a.applyForm == nil {
			t.Fatalf("%v closed the form", k.key)
		}
		if got := a.applyForm.order[a.applyForm.highlighted()]; got == "" {
			t.Fatal("no highlight")
		}
		wantIn(t, a, k.want)
	}
}

func TestApplyFormLinesRule(t *testing.T) {
	title := []string{"T"}
	ch := []string{"A", "B", "C"}
	for _, tc := range []struct {
		hi, n int
		want  string
	}{
		{0, 4, "T A B C"}, {1, 3, "A B C"}, {0, 2, "A B"}, {1, 2, "B C"}, {2, 2, "B C"},
		{0, 1, "A"}, {1, 1, "B"}, {2, 1, "C"},
	} {
		if got := strings.Join(applyFormLines(title, ch, tc.hi, tc.n), " "); got != tc.want {
			t.Errorf("hi %d n %d: %q, want %q", tc.hi, tc.n, got, tc.want)
		}
	}
}

func TestBelowMinimumArmedMessage(t *testing.T) {
	a := offlineApp(t)
	a.Update(resizeMsg(39, 9))
	if cmd := press(a, tea.KeyMsg{Type: tea.KeyCtrlD}); isQuit(cmd) {
		t.Fatal("one press quit")
	}
	if got := a.View(); got != "Press again to detach" {
		t.Fatalf("got %q", got)
	}
	a.Update(resizeMsg(20, 9))
	if got := a.View(); got != "Press again to detach"[:20] {
		t.Fatalf("got %q", got)
	}
	if cmd := press(a, tea.KeyMsg{Type: tea.KeyCtrlC}); !isQuit(cmd) {
		t.Fatal("second press did not quit")
	}
}

func TestReasonFormArmedShowsNoticeAndField(t *testing.T) {
	a := offlineApp(t)
	a.terminalCapabilities.Color = true
	openReasonForm(a, []string{"panel"}, &overridePrompt{turn: "t1"})
	if a.reasonForm == nil {
		t.Skip("no reason form")
	}
	press(a, tea.KeyMsg{Type: tea.KeyCtrlD})
	a.Update(resizeMsg(40, 10))
	wantIn(t, a, "Press Ctrl+C or Ctrl+D again", "reason>")
	lines := strings.Split(viewText(a), "\n")
	if !strings.Contains(lines[len(lines)-2], "reason>") {
		t.Fatalf("field not just above status:\n%s", strings.Join(lines, "\n"))
	}
}
