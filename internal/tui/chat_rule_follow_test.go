package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The fixtures of v6 addendum 5 section 4: F, drawn through the chat tab at 80 columns
// with a rule row between each two of its body rows, and with no rule row at 120.
// Source lines: 1 header, 2 delimiter, 3 to 6 the body lines, then a blank and the paragraph.
const (
	ruleFixtureThirdBody = 5 // the source line of F's third body row
	ruleParagraph        = "closing words of the answer"
)

func ruleAnswer() string { return rowsTable(rowsF...) + "\n\n" + ruleParagraph }

// ruleChatApp is a chat 80 wide holding the answer of ruleAnswer and later turns below it.
func ruleChatApp(t *testing.T, answer string) *App {
	t.Helper()
	a := chatApp(t) // 80x24: a smaller terminal draws the table as written
	a.workDir, a.conversationID, a.convTurns = "/ws", "0123456789abcdef", 2
	addTurn(a, "t1", 1, "approved", numbered("input", 12), answer)
	return a
}

func addLaterTurns(a *App, n int) {
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("later%d", i)
		addTurn(a, id, int64(10+i), "approved", "again", numbered("later answer", 30))
	}
}

func resizeTo(a *App, w int) { a.update(tea.WindowSizeMsg{Width: w, Height: 24}) }

func chatRowsNow(a *App) []FollowRow {
	_, rows, _, _ := chatRows(a.state, a.chatIn())
	return rows
}

// ruleBefore returns the index of the rule row that precedes source line line, or -1.
func ruleBefore(rows []FollowRow, line int) int {
	for i, r := range rows {
		if r.Item == "t1/answer" && r.Line == line && i > 0 && rows[i-1].Rule {
			return i - 1
		}
	}
	return -1
}

func lineRowIndex(t *testing.T, rows []FollowRow, line int) int {
	t.Helper()
	for i, r := range rows {
		if r.Item == "t1/answer" && r.Line == line {
			return i
		}
	}
	t.Fatalf("no row of source line %d", line)
	return -1
}

// expectedRowOf is the row holding character char of the item, as the rows are now: the
// last row of the item that begins at or before it, never a rule row, and the item's
// last row when the character is past its end.
func expectedRowOf(rows []FollowRow, item string, char int) int {
	at, last := -1, -1
	for i, r := range rows {
		if r.Item != item {
			continue
		}
		last = i
		if !r.Rule && r.Char <= char {
			at = i
		}
	}
	if last >= 0 && rows[last].End <= char {
		return last
	}
	return at
}

func TestChatRuleRowsHoldNoCharacter(t *testing.T) {
	a := ruleChatApp(t, ruleAnswer())
	rows := chatRowsNow(a)
	var rules []int
	for i, r := range rows {
		if r.Rule {
			rules = append(rules, i)
			if r.Char != r.End || r.Char != rows[i+1].Char {
				t.Errorf("rule row %d is %+v, want it to begin and end where row %+v begins", i, r, rows[i+1])
			}
			if rows[i+1].Line == 0 {
				t.Errorf("the row after rule row %d names no source line", i)
			}
		}
	}
	if len(rules) != 3 {
		t.Fatalf("%d rule rows between body rows, want 3", len(rules))
	}
	// Every other row is numbered as if the three rule rows were left out.
	char := 0
	for i, r := range rows {
		if r.Item != "t1/answer" || r.Rule {
			continue
		}
		if r.Char == 0 {
			char = 0
		}
		if r.Char != char {
			t.Fatalf("row %d begins at %d, want %d", i, r.Char, char)
		}
		char = r.End
	}
}

func TestChatRuleFirstViewKeepsItsPlace(t *testing.T) {
	a := ruleChatApp(t, ruleAnswer())
	addLaterTurns(a, 3)
	rows := chatRowsNow(a)
	rule := ruleBefore(rows, ruleFixtureThirdBody)
	chatScrollTo(a, rule)
	if l := a.layoutChat(); l.bottom || l.first != rule {
		t.Fatalf("first = %d bottom %t, want the rule row %d", l.first, l.bottom, rule)
	}
	addLaterTurns(a, 5)
	addTurn(a, "later-more", 40, "approved", "more", numbered("more", 10))
	if l := a.layoutChat(); l.first != rule {
		t.Fatalf("after arrivals first = %d, want %d", l.first, rule)
	}
	resizeTo(a, 120)
	rows = chatRowsNow(a)
	if l := a.layoutChat(); l.first != lineRowIndex(t, rows, ruleFixtureThirdBody) || rows[l.first].Rule {
		t.Fatalf("at 120 first = %d, want F's third body row %d", l.first, lineRowIndex(t, rows, ruleFixtureThirdBody))
	}
	resizeTo(a, 80)
	rows = chatRowsNow(a)
	if l := a.layoutChat(); l.first != ruleBefore(rows, ruleFixtureThirdBody) {
		t.Fatalf("at 80 again first = %d, want the rule row %d", l.first, ruleBefore(rows, ruleFixtureThirdBody))
	}
}

func TestChatRuleCharacterAnchorsAfterResizes(t *testing.T) {
	// F's wrapped row's second line, and a row of the paragraph.
	for _, where := range []string{"wrapped line", "paragraph"} {
		a := ruleChatApp(t, ruleAnswer())
		addLaterTurns(a, 4)
		rows := chatRowsNow(a)
		var at int
		if where == "wrapped line" {
			at = lineRowIndex(t, rows, 4) + 1 // F's second body row is source line 4
			if rows[at].Line != 0 || rows[at].Rule {
				t.Fatalf("row %d is %+v, not the second line of the wrapped row", at, rows[at])
			}
		} else {
			at = lineRowIndex(t, rows, 8)
		}
		chatScrollTo(a, at)
		anchor := rows[at]
		for _, w := range []int{120, 80} {
			resizeTo(a, w)
			rows = chatRowsNow(a)
			l := a.layoutChat()
			if want := expectedRowOf(rows, anchor.Item, anchor.Char); l.bottom || l.first != want || rows[l.first].Rule {
				t.Fatalf("%s at %d: first = %d, want %d", where, w, l.first, want)
			}
		}
	}
}

func TestChatRuleSeenMarkThroughResizes(t *testing.T) {
	// The answer first ends with F's second body row, so the view leaves the bottom
	// with its mark there; the rest of F and the later turns arrive afterwards.
	prefix := rowsTable(rowsF[:2]...)
	a := ruleChatApp(t, prefix)
	a.scrollAnswer(-1)
	rows := chatRowsNow(a)
	endOfSecond := rows[len(rows)-1]
	if got := a.chatFollow.seen; got != (followPos{endOfSecond.Item, endOfSecond.End}) {
		t.Fatalf("stored mark = %+v, want the end of the answer's last row %+v", got, endOfSecond)
	}
	a.content.Store("candidate:cand-t1", ruleAnswer(), nil)
	addLaterTurns(a, 3)
	rows = chatRowsNow(a)
	rule := ruleBefore(rows, ruleFixtureThirdBody)
	second := rule - 1
	if rows[second].Item != endOfSecond.Item || rows[second].End != endOfSecond.End {
		t.Fatalf("row %d is %+v, want it to end where the first answer ended", second, rows[second])
	}
	// Scrolled down until the last shown row is the second line of F's second body row.
	for {
		l := a.layoutChat()
		if l.first+a.answerHeight()-1 >= second {
			break
		}
		a.scrollAnswer(1)
	}
	l := a.layoutChat()
	if l.first+a.answerHeight()-1 != second {
		t.Fatalf("last shown row is %d, want %d", l.first+a.answerHeight()-1, second)
	}
	if got := a.chatFollow.seen; got != (followPos{endOfSecond.Item, endOfSecond.End}) || a.chatFollow.seenLine != 0 {
		t.Fatalf("stored mark = %+v line %d, want the end of that row", got, a.chatFollow.seenLine)
	}
	before := l.count
	if before != len(rows)-1-second {
		t.Fatalf("count = %d, want every row after it: %d", before, len(rows)-1-second)
	}
	// One row more: the rule row is last shown, the mark is past it and the count is one less.
	a.scrollAnswer(1)
	l = a.layoutChat()
	if l.first+a.answerHeight()-1 != rule || a.chatFollow.seenLine != ruleFixtureThirdBody || l.count != before-1 {
		t.Fatalf("last shown %d line %d count %d, want rule %d line %d count %d",
			l.first+a.answerHeight()-1, a.chatFollow.seenLine, l.count, rule, ruleFixtureThirdBody, before-1)
	}
	past := l.count
	a.scrollAnswer(-3)
	if l = a.layoutChat(); l.count != past || a.chatFollow.seenLine != ruleFixtureThirdBody {
		t.Fatalf("after scrolling back count = %d line %d, want %d unchanged", l.count, a.chatFollow.seenLine, past)
	}
	resizeTo(a, 120)
	rows = chatRowsNow(a)
	if l = a.layoutChat(); l.count != len(rows)-lineRowIndex(t, rows, ruleFixtureThirdBody) {
		t.Fatalf("at 120 count = %d, want the rows from F's third body row: %d", l.count, len(rows)-lineRowIndex(t, rows, ruleFixtureThirdBody))
	}
	resizeTo(a, 80)
	if l = a.layoutChat(); l.count != past {
		t.Fatalf("at 80 again count = %d, want %d", l.count, past)
	}
	// Raw mode: the count is the rows from the source line's first row on.
	a.rawMode = true
	rows = chatRowsNow(a)
	if l = a.layoutChat(); l.count != len(rows)-lineRowIndex(t, rows, ruleFixtureThirdBody) {
		t.Fatalf("raw count = %d, want %d", l.count, len(rows)-lineRowIndex(t, rows, ruleFixtureThirdBody))
	}
	a.rawMode = false
	if l = a.layoutChat(); l.count != past {
		t.Fatalf("after /raw off count = %d, want %d", l.count, past)
	}
}

func TestChatRuleLaterMarkIsKeptWhenScrollingUpToTheRule(t *testing.T) {
	a := ruleChatApp(t, ruleAnswer())
	addLaterTurns(a, 3)
	rows := chatRowsNow(a)
	rule := ruleBefore(rows, ruleFixtureThirdBody)
	h := a.answerHeight()
	chatScrollTo(a, 0)
	for a.layoutChat().first+h-1 < len(rows)-5 { // the view shows a later turn
		a.scrollAnswer(1)
	}
	mark, line := a.chatFollow.seen, a.chatFollow.seenLine
	count := a.layoutChat().count
	chatScrollTo(a, rule-h+1) // the rule row is the last shown
	if l := a.layoutChat(); l.first+h-1 != rule || a.chatFollow.seen != mark || a.chatFollow.seenLine != line || l.count != count {
		t.Fatalf("mark %+v line %d count %d, want the later mark %+v line %d and count %d kept",
			a.chatFollow.seen, a.chatFollow.seenLine, l.count, mark, line, count)
	}
}

func TestChatRuleBottomAndPastTheEndAfterResize(t *testing.T) {
	a := ruleChatApp(t, ruleAnswer())
	for _, w := range []int{120, 80} {
		resizeTo(a, w)
		wantLastRow(t, a, fmt.Sprintf("at the bottom at %d", w))
	}
	// An anchor on the paragraph's row at 120 is past the end of the answer at 80, where F
	// has fewer characters; the view is shown at the answer's last row.
	resizeTo(a, 120)
	addLaterTurns(a, 3)
	rows := chatRowsNow(a)
	para := lineRowIndex(t, rows, 8)
	chatScrollTo(a, para)
	anchor := rows[para]
	resizeTo(a, 80)
	rows = chatRowsNow(a)
	var last int
	for i, r := range rows {
		if r.Item == anchor.Item {
			last = i
		}
	}
	if rows[last].End > anchor.Char {
		t.Fatalf("anchor %d is within the answer (ends at %d): the fixture does not test the end", anchor.Char, rows[last].End)
	}
	if l := a.layoutChat(); l.bottom || l.first != last {
		t.Fatalf("first = %d bottom %t, want the answer's last row %d", l.first, l.bottom, last)
	}
}

func TestChatRuleRawModeAndBack(t *testing.T) {
	a := ruleChatApp(t, ruleAnswer())
	addLaterTurns(a, 4)
	rows := chatRowsNow(a)
	chatScrollTo(a, ruleBefore(rows, ruleFixtureThirdBody))
	a.rawMode = true
	rows = chatRowsNow(a)
	l := a.layoutChat()
	if want := lineRowIndex(t, rows, ruleFixtureThirdBody); l.first != want || rows[l.first].Rule {
		t.Fatalf("raw first = %d, want the first row of source line %d at %d", l.first, ruleFixtureThirdBody, want)
	}
	if got := strings.TrimSpace(ansi.Strip(chatLinesNow(a)[l.first])); !strings.HasPrefix(got, "| xxxx | xxxx | xxxx |") {
		t.Fatalf("raw row is %q, want the third body line as written", got)
	}
	a.rawMode = false
	rows = chatRowsNow(a)
	if l = a.layoutChat(); l.first != ruleBefore(rows, ruleFixtureThirdBody) {
		t.Fatalf("after /raw off first = %d, want the rule row %d", l.first, ruleBefore(rows, ruleFixtureThirdBody))
	}
}

func chatLinesNow(a *App) []string {
	lines, _, _, _ := chatRows(a.state, a.chatIn())
	return lines
}
