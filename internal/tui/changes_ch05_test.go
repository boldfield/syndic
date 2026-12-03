package tui

// The changes tab's base check per entry, the commands on the selected entry
// and the apply form's bound diffs (v6 addendum 3): section 6, "Base check",
// the first line of "Commands and state" and the last of "Rows and diffs".

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// baseChecksOf runs cmd and returns the base checks it carries, in the order
// they were begun, without feeding anything to the app.
func baseChecksOf(cmd tea.Cmd) []baseCheckMsg {
	var out []baseCheckMsg
	for _, c := range flattenCmd(cmd) {
		if m, ok := c().(baseCheckMsg); ok {
			out = append(out, m)
		}
	}
	return out
}

// landRecord delivers the latest read of the turn as the record, returning
// the commands the app gave.
func landRecord(a *App, turn string, rec *wire.TurnReply) tea.Cmd {
	_, cmd := a.Update(turnMsg{gen: a.gen, id: turn, seq: a.recSync[turn].began, turn: rec})
	return cmd
}

// writeBase puts the base content of path n of change set id in the workspace.
func writeBase(t *testing.T, a *App, id string, n int, body string) {
	t.Helper()
	name := filepath.Join(a.workDir, "p"+string(rune('0'+n))+".txt")
	if body == "" {
		body = "old " + id + " 0\n"
	}
	if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestBaseCheckIsMadePerExpandedEntryWhateverTurnIsOnScreen(t *testing.T) {
	for _, sz := range syncSizes {
		a, _ := modeRig(t, sz.w, sz.h)
		turn := listTurnID(11) // not the turn on screen
		writeBase(t, a, "11", 1, "")
		runCmd(t, a, press(a, keyDown))
		cmd := press(a, keyEnter)
		wantView(t, a, "base check: checking the workspace…")
		runCmd(t, a, cmd)
		wantView(t, a, "base check: every path is at its base")

		// The file changes; an event of the change set checks the entry again,
		// though it is not the turn on screen.
		writeBase(t, a, "11", 1, "edited\n")
		csEvent(a, turn)
		runCmd(t, a, landRecord(a, turn, record(a.state.Turns[turn].ChangeSet)))
		wantView(t, a, "base check: base changed: p1.txt")
	}
}

func TestBaseCheckFirstExpandReportsAFileChangedBefore(t *testing.T) {
	a, _ := modeRig(t, 80, 24)
	writeBase(t, a, "11", 1, "changed before\n")
	runCmd(t, a, press(a, keyDown))
	runCmd(t, a, press(a, keyEnter))
	wantView(t, a, "base check: base changed: p1.txt")
}

func TestBaseCheckIsNotMadeOrDrawnForAppliedOrDiscarded(t *testing.T) {
	for _, state := range []string{"applied", "discarded"} {
		a := viewApp(t, 80, 24, 2)
		turn := listTurnID(2)
		ti := a.state.Turns[turn]
		ti.ChangeSet = listChangeSet(a, "2", state, "applied")
		a.state.Turns[turn] = ti
		cmd := press(a, keyEnter)
		if checks := baseChecksOf(cmd); len(checks) != 0 {
			t.Errorf("%s: a base check was begun", state)
		}
		wantNotView(t, a, "base check")
	}
}

func TestBaseCheckOlderFinishingLaterDoesNotReplaceTheNewer(t *testing.T) {
	a, _ := modeRig(t, 80, 24)
	turn := listTurnID(11)
	writeBase(t, a, "11", 1, "")
	runCmd(t, a, press(a, keyDown))
	first := baseChecksOf(press(a, keyEnter))
	writeBase(t, a, "11", 1, "edited\n")
	csEvent(a, turn)
	second := baseChecksOf(landRecord(a, turn, record(a.state.Turns[turn].ChangeSet)))
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("checks begun: %d then %d", len(first), len(second))
	}
	// The one begun last finishes first; the older one finishing after it is dropped.
	a.Update(second[0])
	wantView(t, a, "base check: base changed: p1.txt")
	a.Update(first[0])
	wantView(t, a, "base check: base changed: p1.txt")
	wantNotView(t, a, "every path is at its base")
}

func TestBaseCheckOlderFinishingFirstStandsUntilTheNewerReplacesIt(t *testing.T) {
	a, _ := modeRig(t, 80, 24)
	turn := listTurnID(11)
	writeBase(t, a, "11", 1, "")
	runCmd(t, a, press(a, keyDown))
	first := baseChecksOf(press(a, keyEnter))
	writeBase(t, a, "11", 1, "edited\n")
	csEvent(a, turn)
	second := baseChecksOf(landRecord(a, turn, record(a.state.Turns[turn].ChangeSet)))
	a.Update(first[0])
	wantView(t, a, "base check: every path is at its base")
	a.Update(second[0])
	wantView(t, a, "base check: base changed: p1.txt")
}

func TestCommandsNameTheSelectedEntryOnTheChangesTab(t *testing.T) {
	for _, sz := range syncSizes {
		a, e := modeRig(t, sz.w, sz.h)
		second := listTurnID(11)
		runCmd(t, a, press(a, keyDown))
		typeRunes(a, "/apply")
		runCmd(t, a, press(a, keyEnter))
		if a.applyForm == nil || a.applyForm.turn != second || a.applyForm.changeSet != "cs-11" {
			t.Fatalf("%dx%d: the form is %+v, want turn %s", sz.w, sz.h, a.applyForm, second)
		}
		a.closeApplyForm("")

		typeRunes(a, "/discard")
		runCmd(t, a, press(a, keyEnter))
		if _, discards := e.sent(); len(discards) != 1 || discards[0] != second {
			t.Errorf("%dx%d: discards %v, want [%s]", sz.w, sz.h, discards, second)
		}

		// On the chat tab both name the turn on screen.
		goTab(t, a, tabChat)
		typeRunes(a, "/apply")
		runCmd(t, a, press(a, keyEnter))
		if a.applyForm == nil || a.applyForm.turn != listTurnID(12) {
			t.Errorf("%dx%d: on the chat tab the form is %+v, want turn on screen", sz.w, sz.h, a.applyForm)
		}
	}
}

func TestTheFormStaysOpenAndValidWhenTheTurnOnScreenChanges(t *testing.T) {
	for _, sz := range syncSizes {
		a, _ := modeRig(t, sz.w, sz.h)
		second := listTurnID(11)
		runCmd(t, a, press(a, keyDown))
		typeRunes(a, "/apply")
		runCmd(t, a, press(a, keyEnter))
		if a.applyForm == nil {
			t.Fatalf("%dx%d: no form: %q", sz.w, sz.h, a.refusal)
		}
		// Another client's submit puts a new turn on screen.
		addListTurn(a, 13, "newer", nil)
		a.state.CurrentTurn = listTurnID(13)
		a.refreshApplyForm()
		if a.applyForm == nil || a.applyForm.turn != second {
			t.Fatalf("%dx%d: the form closed or moved: %+v", sz.w, sz.h, a.applyForm)
		}
		if got := strings.Join(a.panel, "\n"); !strings.Contains(got, "cs-11") || !strings.Contains(got, second) {
			t.Errorf("%dx%d: the form does not name the second entry:\n%s", sz.w, sz.h, got)
		}
	}
}

// formRig is a form opened on a change set whose one path holds long lines.
func formRig(t *testing.T, w, h int) *App {
	t.Helper()
	a, _ := modeRig(t, w, h)
	if w >= 80 {
		a.terminalCapabilities.Color = true
		lipgloss.SetColorProfile(termenv.ANSI256)
	}
	turn := listTurnID(12)
	ti := a.state.Turns[turn]
	cs := ti.ChangeSet
	p := &cs.Paths[0]
	long := strings.Repeat("x", 3*w)
	base, body := "keep\n"+long+"   \n", "keep\n"+long+"+\n"
	a.content.Store(*p.BaseRef, base, nil)
	a.content.Store(p.NewRef, body, nil)
	a.state.Turns[turn] = ti
	typeRunes(a, "/apply")
	runCmd(t, a, press(a, keyEnter))
	if a.applyForm == nil {
		t.Fatalf("no form: %q", a.refusal)
	}
	return a
}

func TestApplyFormDrawsTheDiffsAsTheTUIsOwnRows(t *testing.T) {
	for _, sz := range syncSizes {
		a := formRig(t, sz.w, sz.h)
		rows := a.panelLines()
		in := changesInput{content: a.content, width: a.width, colour: !a.plainMode()}
		want := pathDiffLines(a.state.Turns[listTurnID(12)].ChangeSet.Paths[0], a.content, in)
		if len(want) < 6 {
			t.Fatalf("%dx%d: too few diff rows: %d", sz.w, sz.h, len(want))
		}
		joined := strings.Join(rows, "\n")
		if !strings.Contains(joined, strings.Join(want, "\n")) {
			t.Errorf("%dx%d: the form's rows do not hold the diff rows as they are:\n%q\nwant\n%q", sz.w, sz.h, joined, strings.Join(want, "\n"))
		}
		for _, r := range rows {
			if ansi.StringWidth(r) > sz.w {
				t.Errorf("%dx%d: row wider than the terminal: %q", sz.w, sz.h, r)
			}
		}
		if sz.w >= 80 {
			if !strings.Contains(joined, "\x1b[") {
				t.Errorf("%dx%d: no style written on the form", sz.w, sz.h)
			}
		} else if strings.Contains(joined, "\x1b") {
			t.Errorf("%dx%d: plain mode wrote a style: %q", sz.w, sz.h, joined)
		}
	}
}

func TestApplyFormKeepsTheTrailingSpacesOfADiffLine(t *testing.T) {
	a := formRig(t, 80, 24)
	kept := false
	for _, r := range a.panelLines() {
		if strings.HasPrefix(ansi.Strip(r), "-") && strings.HasSuffix(ansi.Strip(r), "   ") {
			kept = true
		}
	}
	if !kept {
		t.Errorf("no removed row keeps its three trailing spaces:\n%q", a.panelLines())
	}
}
