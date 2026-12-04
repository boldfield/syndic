package tui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// The reference frames of v6 addendum 6: a plain three-turn chat with both fallback
// rules, the crowded case in which neither is drawn, and the same chat under TERM=dumb.
// The band frame is checked cell by cell and writes no file.

// crowdedChatApp is the crowded 80x24 layout of addendum 6 section 5: a seven-row drawer,
// two banner rows, an attached line and a six-row input leave the tab five rows before the
// rules, so neither rule is drawn. Three turns are in the chat.
func crowdedChatApp(t *testing.T) *App {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.terminalCapabilities = TerminalCapabilities{}
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	threeTurns(a)
	a.state.Participants = map[string]ParticipantInfo{"alpha": {ID: "alpha", Identity: "unknown"}}
	a.state.Status.RosterFileChanged = true
	a.input.SetValue("i1\ni2\ni3\ni4\ni5\ni6\ni7")
	a.updateInput(nil)
	fitInput(&a.input, a.inputRows(), false)
	a.want = regionWant{Drawer: true, Attached: true}
	a.workDir = "/ws/alpha"
	return a
}

// shortThreeTurnsApp is fallbackApp with one-line answers, so that all three turns, the
// blank row before the first and both turn rules, are on screen at 80x24.
func shortThreeTurnsApp(t *testing.T, dumb bool) *App {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.terminalCapabilities = TerminalCapabilities{Dumb: dumb}
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for i, q := range []string{"first", "second", "third"} {
		id := "t" + strconv.Itoa(i+1)
		addTurn(a, id, int64(i+1), "approved", q, q+" answer")
		approveBy(a, id, "alpha")
	}
	return a
}

// wantTurnRulesOnScreen fails unless the rows hold the blank row before "first" and a
// rule row before each of "second" and "third", all between the two fallback rules.
func wantTurnRulesOnScreen(t *testing.T, rows []string, rule string) {
	t.Helper()
	for i, q := range []string{"› second", "› third"} {
		at := lineOf(t, rows, q)
		if rows[at-1] != rule {
			t.Errorf("the row before %q is %q, want a turn rule", q, rows[at-1])
		}
		if at-1 <= 2 {
			t.Errorf("turn rule %d is at row %d, not below the fallback rule at row 2", i+2, at-1)
		}
	}
	if first := lineOf(t, rows, "› first"); rows[first-1] != "" || rows[first-2] != rule {
		t.Errorf("rows before the first prompt are %q and %q, want the fallback rule and a blank", rows[first-2], rows[first-1])
	}
}

func TestChromeFramePlainThreeTurnsGolden(t *testing.T) {
	a := shortThreeTurnsApp(t, false)
	a.workDir = "/ws/alpha"
	hs := a.layout()
	if hs.Rules != 2 || hs.Body != allocate(layoutIn{Width: 80, Height: 24, BandOn: true}).Body-2 {
		t.Fatalf("layout %+v does not draw both fallback rules", hs)
	}
	v := a.View()
	if ansi.Strip(v) != v {
		t.Errorf("plain frame holds escape sequences: %q", v)
	}
	assertFits(t, "plain three turns", v, 80, 24)
	rows := strings.Split(v, "\n")
	rule := strings.Repeat("─", 80)
	if rows[2] != rule {
		t.Errorf("row 2 = %q, want the rule under the conversation row", rows[2])
	}
	if n := len(frameRuleRows(rows)); n != 4 {
		t.Errorf("%d rule rows, want two fallback rules and two turn rules:\n%s", n, v)
	}
	wantTurnRulesOnScreen(t, rows, rule)
	assertGolden(t, "chrome-plain-three-turns-80x24", v)
}

func TestChromeFrameCrowdedDrawsNeitherFallbackRuleGolden(t *testing.T) {
	a := crowdedChatApp(t)
	hs := a.layout()
	if hs.Body != 5 || hs.Rules != 0 || hs.Drawer != 7 || hs.Banners != 2 || hs.Attached != 1 || hs.Input != 6 {
		t.Fatalf("layout %+v is not the crowded one", hs)
	}
	v := a.View()
	rows := strings.Split(v, "\n")
	if len(rows) != 24 {
		t.Fatalf("%d rows", len(rows))
	}
	if strings.HasPrefix(rows[2], "──") || len(frameRuleRows(rows)) != 0 {
		t.Errorf("rule rows %v in the crowded frame", frameRuleRows(rows))
	}
	assertGolden(t, "chrome-crowded-no-rules-80x24", v)
}

// Where neither fallback rule is drawn the chat still draws a rule row before the second
// and the third turn: the rows are in the conversation, wherever the tab is scrolled to.
func TestChromeFrameCrowdedChatStillHasTurnRules(t *testing.T) {
	a := crowdedChatApp(t)
	if hs := a.layout(); hs.Rules != 0 {
		t.Fatalf("layout %+v draws a fallback rule", hs)
	}
	l := a.layoutChat()
	if len(l.starts) != 3 {
		t.Fatalf("%d turns", len(l.starts))
	}
	for _, s := range l.starts[1:] {
		if l.lines[s] != strings.Repeat("─", 80) {
			t.Errorf("turn rule row is %q", l.lines[s])
		}
	}
}

func TestChromeFrameDumbGolden(t *testing.T) {
	a := shortThreeTurnsApp(t, true)
	a.workDir = "/ws/alpha"
	v := a.View()
	if strings.Contains(v, "\x1b") || strings.Contains(v, "─") {
		t.Errorf("the frame under TERM=dumb holds an escape or a ─:\n%q", v)
	}
	rows := strings.Split(v, "\n")
	dashes := strings.Repeat("-", 80)
	if rows[2] != dashes {
		t.Errorf("row 2 = %q, want 80 of -", rows[2])
	}
	n := 0
	for _, r := range rows {
		if r == dashes {
			n++
		}
	}
	if n != 4 {
		t.Errorf("%d rows of -, want two fallback rules and two turn rules:\n%s", n, v)
	}
	wantTurnRulesOnScreen(t, rows, dashes)
	assertFits(t, "dumb three turns", v, 80, 24)
	assertGolden(t, "chrome-dumb-three-turns-80x24", v)
}

// The band frame at true colour, 80x24: the header and the foot are on chrome from column
// 0 to column 79, every other row is not, and no fallback rule is drawn. No file is written.
func TestChromeFrameBandCellsAt80x24(t *testing.T) {
	a := bandApp(t, 80, 24)
	hs := a.layout()
	if hs.Rules != 0 {
		t.Fatalf("layout %+v draws fallback rules with the band on", hs)
	}
	rows := frameRows(a)
	if len(rows) != 24 {
		t.Fatalf("%d rows", len(rows))
	}
	foot := hs.List + hs.Attached + hs.Help + hs.Refusal + hs.Input + 1
	for i, row := range rows {
		switch {
		case i < 2 || i >= len(rows)-foot:
			wantBand(t, "header or foot row", row, 80)
			if !rowHasChrome(t, row) {
				t.Errorf("row %d has no chrome cell", i)
			}
		default:
			wantNoChrome(t, "row "+ansi.Strip(row), row)
		}
	}
}

// Plain, the reason form is the input's own prompt (v6 section 6): its row is the input
// region, directly below the foot rule, and the panel it asks about stays in the tab's rows.
func TestChromeFramePlainReasonFormIsAFootRow(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	a.terminalCapabilities = TerminalCapabilities{}
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	threeTurns(a)
	runCmd(t, a, openReasonForm(a, []string{"override turn t1?"}, &overridePrompt{turn: "t1"}))
	if a.reasonForm != nil || a.input.Prompt != reasonPrompt {
		t.Fatalf("the plain reason form is not the input's prompt: %q", a.input.Prompt)
	}
	hs := a.layout()
	if hs.Rules != 2 {
		t.Fatalf("layout %+v", hs)
	}
	rows := frameRows(a)
	foot := hs.List + hs.Attached + hs.Help + hs.Refusal + hs.Input + 1
	footRule := len(rows) - foot - 1
	if rows[footRule] != strings.Repeat("─", 80) {
		t.Errorf("row %d = %q, want the foot rule", footRule, rows[footRule])
	}
	if at := lineOf(t, rows, "override turn t1?"); at >= footRule {
		t.Errorf("the panel is at row %d, not above the foot rule at %d", at, footRule)
	}
	if row := rowWith(t, rows, reasonPrompt); lineOf(t, rows, reasonPrompt) <= footRule {
		t.Errorf("the reason prompt %q is not below the foot rule", row)
	}
	if !strings.Contains(rows[len(rows)-1], "idle") {
		t.Errorf("the last row is not the status line: %q", rows[len(rows)-1])
	}
}

// Plain, the apply form is a one-line question in the input region: below the foot rule,
// with the changeset's diff above the rule.
func TestChromeFramePlainApplyFormIsAFootRow(t *testing.T) {
	a, _ := applyRig(t, &applyEngine{})
	openApply(t, a)
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	hs := a.layout()
	if hs.Rules != 2 {
		t.Fatalf("layout %+v", hs)
	}
	rows := frameRows(a)
	foot := hs.List + hs.Attached + hs.Help + hs.Refusal + hs.Input + 1
	footRule := len(rows) - foot - 1
	if rows[footRule] != strings.Repeat("─", 80) {
		t.Errorf("row %d = %q, want the foot rule", footRule, rows[footRule])
	}
	if at := lineOf(t, rows, "[a]pply"); at <= footRule {
		t.Errorf("the question is at row %d, not below the foot rule at %d", at, footRule)
	}
	if at := lineOf(t, rows, "-two"); at >= footRule {
		t.Errorf("the diff is at row %d, not above the foot rule at %d", at, footRule)
	}
}

// Where the band does not apply the turn rules go with the frame: unstyled at 80x23 in
// true colour, in the rule colour at 16 colours.
func TestChromeFrameTurnRulesWhereTheBandDoesNotApply(t *testing.T) {
	a := sizedApp(t, 80, 23)
	if a.bandOn() {
		t.Fatal("the band is on at 80x23")
	}
	l := a.layoutChat()
	if len(l.starts) != 3 {
		t.Fatalf("%d turns", len(l.starts))
	}
	for _, s := range l.starts[1:] {
		if l.lines[s] != strings.Repeat("─", 80) {
			t.Errorf("80x23: turn rule %q has a style or is missing", l.lines[s])
		}
	}
	forceColourProfile(t, termenv.ANSI)
	c := chatApp(t)
	c.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	threeTurns(c)
	if c.bandOn() {
		t.Fatal("the band is on at 16 colours")
	}
	l = c.layoutChat()
	for _, s := range l.starts[1:] {
		if l.lines[s] != ruleRow(80, false, false) || ansi.Strip(l.lines[s]) != strings.Repeat("─", 80) {
			t.Errorf("16 colours: turn rule %q is not the rule colour", l.lines[s])
		}
	}
}

// Below 40x10 the message is shown, with no rule, however many turns there are.
func TestChromeFrameTooSmallShowsTheMessageAndNoRule(t *testing.T) {
	a := fallbackApp(t, 39, 9)
	v := a.View()
	if !strings.HasPrefix(v, "Terminal too small. Resize to 40×10.") {
		t.Errorf("view %q is not the too-small message", v)
	}
	if strings.ContainsAny(v, "─-\x1b\n") {
		t.Errorf("rule or escape in the too-small message: %q", v)
	}
}

// The operator's illustrations show the rule between turns: in each chat frame, the row
// before every prompt after the first one drawn is a rule row of the frame's width (`─`; `-`
// under TERM=dumb). A frame that shows one turn's start is left alone.
func TestChromeIllustrationsShowTheTurnRule(t *testing.T) {
	for name, want := range map[string]struct {
		rule    string
		prompts int
	}{
		"chat-idle-100x30.txt":     {strings.Repeat("─", 100), 4},
		"chat-outcomes-100x30.txt": {strings.Repeat("─", 100), 4},
		"chat-drawer-80x24.txt":    {strings.Repeat("─", 80), 2},
		"chat-dumb-80x24.txt":      {strings.Repeat("-", 80), 3},
		"chat-attach-100x30.txt":   {"", 1},
	} {
		raw, err := os.ReadFile(filepath.Join("testdata", "v6", name))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(raw), "\n")
		prompts := 0
		for i, l := range lines {
			if !strings.HasPrefix(l, "› ") {
				continue
			}
			prompts++
			if prompts == 1 {
				if lines[i-1] != "" {
					t.Errorf("%s line %d: the row before the first prompt is %q, want blank", name, i, lines[i-1])
				}
				continue
			}
			if lines[i-1] != want.rule {
				t.Errorf("%s line %d: the row before the prompt is %q, want a rule", name, i, lines[i-1])
			}
		}
		if prompts != want.prompts {
			t.Errorf("%s shows %d prompts, want %d", name, prompts, want.prompts)
		}
	}
}
