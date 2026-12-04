package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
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

// formRegion is the rows of the frame the form and notice fill, and the
// status line under them.
func formRegion(t *testing.T, a *App) (region []string, status string) {
	t.Helper()
	lines := strings.Split(viewText(a), "\n")
	if len(lines) != a.height {
		t.Fatalf("view has %d lines, want %d:\n%s", len(lines), a.height, strings.Join(lines, "\n"))
	}
	hs := a.layout()
	n := hs.Refusal + hs.Input
	return lines[len(lines)-1-n : len(lines)-1], lines[len(lines)-1]
}

func regionHas(region []string, part string) bool {
	return strings.Contains(strings.Join(region, "\n"), part)
}

func wantRegion(t *testing.T, a *App, has, lacks []string) {
	t.Helper()
	region, _ := formRegion(t, a)
	for _, p := range has {
		if !regionHas(region, p) {
			t.Fatalf("region lacks %q:\n%s", p, strings.Join(region, "\n"))
		}
	}
	for _, p := range lacks {
		if regionHas(region, p) {
			t.Fatalf("region has %q:\n%s", p, strings.Join(region, "\n"))
		}
	}
}

// highlightedRow is the choice the form draws marked as highlighted.
func highlightedRow(t *testing.T, a *App) string {
	t.Helper()
	region, _ := formRegion(t, a)
	for _, l := range region {
		if i := strings.Index(l, "> "); i >= 0 {
			return strings.TrimSpace(l[i+2:])
		}
	}
	t.Fatalf("no highlighted row:\n%s", strings.Join(region, "\n"))
	return ""
}

func addBanners(a *App) {
	a.state.ConnState = ConnStateReconnecting
	if a.state.Status == nil {
		a.state.Status = &wire.StatusReply{}
	}
	a.state.Status.RosterFileChanged = true
}

func wantStatusLast(t *testing.T, a *App) {
	t.Helper()
	_, status := formRegion(t, a)
	if strings.TrimSpace(status) == "" {
		t.Fatal("status line is empty")
	}
}

var (
	keyCtrD = tea.KeyMsg{Type: tea.KeyCtrlD}
)

const armedNotice = "Press Ctrl+C or Ctrl+D again"

func TestApplyFormArmedShowsNoticeTitleAndChoices(t *testing.T) {
	for _, banners := range []bool{false, true} {
		a := armedFormRig(t)
		if banners {
			addBanners(a)
		}
		wantRegion(t, a, []string{"Apply change set cs1", "Apply", "Discard", "Not now"}, []string{armedNotice})
		before, _ := formRegion(t, a)
		press(a, keyCtrD)
		if !a.exitArmed {
			t.Fatal("not armed")
		}
		wantRegion(t, a, []string{armedNotice, "Apply change set cs1", "Apply", "Discard", "Not now"}, nil)
		wantStatusLast(t, a)
		if got := highlightedRow(t, a); got != "Not now" {
			t.Fatalf("highlighted %q", got)
		}

		// Shrunk, still armed: the notice, the highlighted choice, the status line.
		a.Update(resizeMsg(40, 10))
		if !a.exitArmed {
			t.Fatal("resize disarmed")
		}
		wantRegion(t, a, []string{armedNotice, "Not now"}, []string{"Apply change set", "Apply\n"})
		wantStatusLast(t, a)
		if got := highlightedRow(t, a); got != "Not now" {
			t.Fatalf("highlighted %q", got)
		}

		// Another choice: moving the highlight disarms; arm again, then look.
		press(a, keyUp)
		if a.exitArmed {
			t.Fatal("a key did not disarm")
		}
		press(a, keyCtrD)
		wantRegion(t, a, []string{armedNotice, "Discard"}, nil)
		wantStatusLast(t, a)
		if got := highlightedRow(t, a); got != "Discard" {
			t.Fatalf("highlighted %q", got)
		}

		// Grown back and disarmed: the form is as it was, with the highlight kept.
		a.Update(resizeMsg(80, 24))
		press(a, keyDown)
		if a.exitArmed {
			t.Fatal("a key did not disarm")
		}
		after, _ := formRegion(t, a)
		if strings.Join(after, "\n") != strings.Join(before, "\n") {
			t.Fatalf("form changed:\n%s\n--\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
		}
	}
}

func TestApplyFormSmallDrawsHighlightedChoice(t *testing.T) {
	for _, banners := range []bool{false, true} {
		a := armedFormRig(t)
		if banners {
			addBanners(a)
		}
		a.Update(resizeMsg(40, 10))
		for _, step := range []struct {
			key  tea.KeyMsg
			want string
		}{{keyUp, "Discard"}, {keyUp, "Apply"}, {keyDown, "Discard"}, {keyDown, "Not now"}} {
			if step.key.Type != tea.KeyEnter {
				a.Update(step.key)
			}
			if got := highlightedRow(t, a); got != step.want {
				t.Fatalf("drawn %q, want %q", got, step.want)
			}
		}
	}
}

func TestApplyFormJumpKeysDrawHighlightedChoice(t *testing.T) {
	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	for _, tc := range []struct {
		name  string
		first tea.KeyMsg
		jump  tea.KeyMsg
		want  string
		other string
	}{
		{"home then end", tea.KeyMsg{Type: tea.KeyHome}, tea.KeyMsg{Type: tea.KeyEnd}, "Not now", "Apply"},
		{"g then G", runes("g"), runes("G"), "Not now", "Apply"},
		{"end then home", tea.KeyMsg{Type: tea.KeyEnd}, tea.KeyMsg{Type: tea.KeyHome}, "Apply", "Not now"},
		{"G then g", runes("G"), runes("g"), "Apply", "Not now"},
	} {
		a := armedFormRig(t)
		a.Update(resizeMsg(40, 10))
		a.Update(tc.first)
		a.Update(tc.jump)
		if a.applyForm == nil {
			t.Fatalf("%s closed the form", tc.name)
		}
		if got := a.applyForm.order[a.applyForm.highlighted()]; got == "" {
			t.Fatalf("%s: no highlight", tc.name)
		}
		if got := highlightedRow(t, a); got != tc.want {
			t.Errorf("%s: drawn %q, want %q", tc.name, got, tc.want)
		}
		wantRegion(t, a, []string{tc.want}, []string{tc.other + "\n", tc.other + " "})
	}
}

// With the form given two rows, armed, the notice takes one of the region's
// rows and the form the rest; the highlighted choice and a neighbour show.
func TestApplyFormViewTwoAndOneRowsArmed(t *testing.T) {
	a := armedFormRig(t)
	f := a.applyForm
	for _, tc := range []struct {
		keys []tea.KeyMsg
		rows int
		want string
	}{
		{[]tea.KeyMsg{{Type: tea.KeyHome}}, 2, "Apply Discard"},
		{[]tea.KeyMsg{{Type: tea.KeyHome}, keyDown}, 2, "Discard Not now"},
		{[]tea.KeyMsg{{Type: tea.KeyEnd}}, 2, "Discard Not now"},
		{[]tea.KeyMsg{{Type: tea.KeyHome}, keyDown}, 1, "Discard"},
		{[]tea.KeyMsg{{Type: tea.KeyHome}}, 3, "Apply Discard Not now"},
	} {
		for _, k := range tc.keys {
			a.Update(k)
		}
		// view takes the rows of the region less the refusal row.
		out := strings.Split(ansi.Strip(f.view(80, tc.rows, true)), "\n")
		if len(out) != tc.rows+1 {
			t.Fatalf("%d rows: %d lines", tc.rows, len(out))
		}
		if !strings.Contains(out[0], armedNotice) {
			t.Fatalf("first row %q is not the notice", out[0])
		}
		var got []string
		for _, l := range out[1:] {
			got = append(got, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "┃")), ">")))
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("rows %d: %q, want %q", tc.rows, got, tc.want)
		}
	}
}

// Production turn and change-set IDs are 32 characters; the title then wraps
// at 80 columns and must not overrun the region.
func TestApplyFormLongIDsStayInRegion(t *testing.T) {
	a := armedFormRig(t)
	f := a.applyForm
	f.turn = strings.Repeat("t", 32)
	f.changeSet = strings.Repeat("c", 32)
	f.newHuhForm(false)
	for rows := 1; rows <= 6; rows++ {
		for _, armed := range []bool{false, true} {
			if got := len(strings.Split(f.view(80, rows, armed), "\n")); got != rows+1 {
				t.Errorf("rows %d armed %v: %d lines, want %d", rows, armed, got, rows+1)
			}
		}
	}
	for _, banners := range []bool{false, true} {
		if banners {
			addBanners(a)
		}
		a.Update(resizeMsg(80, 24))
		press(a, keyCtrD)
		formRegion(t, a) // fails unless the frame is exactly the terminal's height
		wantStatusLast(t, a)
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
	a.Update(resizeMsg(80, 24))
	openReasonForm(a, []string{"panel"}, &overridePrompt{turn: "t1"})
	if a.reasonForm == nil || a.reasonForm.huhForm == nil {
		t.Fatal("no reason form")
	}
	// The key path arms only an empty field, so type the text first and set
	// the armed state directly: arming and the resize must leave it alone.
	typeRunes(a, "because")
	if a.reasonForm.reasonValue != "because" {
		t.Fatalf("typed text %q", a.reasonForm.reasonValue)
	}
	a.exitArmed = true
	addBanners(a)
	a.Update(resizeMsg(40, 10))
	region, _ := formRegion(t, a)
	if !strings.Contains(region[0], armedNotice) {
		t.Fatalf("first row is not the notice:\n%s", strings.Join(region, "\n"))
	}
	if !regionHas(region[1:], "reason>") || !regionHas(region[1:], "because") {
		t.Fatalf("field or its text missing:\n%s", strings.Join(region, "\n"))
	}
	wantStatusLast(t, a)
	if a.reasonForm.reasonValue != "because" {
		t.Fatalf("text %q", a.reasonForm.reasonValue)
	}
}
