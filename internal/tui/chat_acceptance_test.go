package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// These tests close v6 addendum 4 section 5: the lines of its Turns group and
// its reference frames, and the ledger that names the test for every line. The
// Words, Width and Following lines are proved by the tests the ledger names.

// plainChat is the chat's rows as drawn, styles stripped and trailing spaces trimmed.
func plainChat(a *App) []string {
	rows := stripAll(drawnRows(a))
	for i, r := range rows {
		rows[i] = strings.TrimRight(r, " ")
	}
	return rows
}

// rowIndex is the index of the first row at or after from that begins with prefix.
func rowIndex(t *testing.T, rows []string, from int, prefix string) int {
	t.Helper()
	for i := from; i < len(rows); i++ {
		if strings.HasPrefix(rows[i], prefix) {
			return i
		}
	}
	t.Fatalf("no row from %d begins %q in %q", from, prefix, rows)
	return -1
}

// wantOrder fails unless the rows beginning with each prefix appear in the order given.
func wantOrder(t *testing.T, what string, rows []string, prefixes ...string) []int {
	t.Helper()
	at := make([]int, len(prefixes))
	from := 0
	for i, p := range prefixes {
		at[i] = rowIndex(t, rows, from, p)
		from = at[i] + 1
	}
	return at
}

func withLookups(a *App, turn string, n int) {
	att := "att-" + turn + "alpha"
	v := a.state.Verdicts["v-"+att]
	for i := 0; i < n; i++ {
		v.ResultIDs = append(v.ResultIDs, "res-"+strconv.Itoa(i))
	}
	a.state.Verdicts["v-"+att] = v
}

func withReason(a *App, turn, reason string) {
	ti := a.state.Turns[turn]
	ti.TerminalReason = &reason
	a.state.Turns[turn] = ti
}

func TestChatAcceptanceBlankRowsBetweenTurns(t *testing.T) {
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "first", "one")
	approveBy(a, "t1", "alpha")
	addTurn(a, "t2", 2, "approved", "second", "two")
	approveBy(a, "t2", "alpha")
	addTurn(a, "t3", 3, "approved", "third", "three")
	approveBy(a, "t3", "alpha")
	rows := plainChat(a)
	if rows[0] != "" {
		t.Errorf("no blank row before the first prompt: %q", rows)
	}
	for i, q := range []string{"› first", "› second", "› third"} {
		p := rowIndex(t, rows, 0, q)
		// The first turn's row above its prompt is blank; every later turn's is the rule.
		above := ""
		if i > 0 {
			above = strings.Repeat("─", a.width)
		}
		if rows[p-1] != above || (p > 1 && (rows[p-2] == "" || rows[p-2] == above)) {
			t.Errorf("%s: want exactly one row %q above, got %q", q, above, rows[max(p-2, 0):p])
		}
		answer := []string{"one", "two", "three"}[i]
		at := wantOrder(t, q, rows[p:], q, "✓ approved by", "  "+answer)
		if at[1] != 1 || at[2] != 2 {
			t.Errorf("%s: a row lies between prompt, outcome and answer: %q", q, rows[p:p+4])
		}
	}
}

func TestChatAcceptanceApprovedAndSoloOrder(t *testing.T) {
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "q1", "answer one")
	approveBy(a, "t1", "alpha")
	withLookups(a, "t1", 3)
	a.reviewCounts["t1"] = ptr(4)
	addTurn(a, "t2", 2, "approved", "q2", "answer two")
	approveBy(a, "t2", "alpha")
	addTurn(a, "t3", 3, "solo_complete", "q3", "")
	a.state.Attempts["au-t3"] = AttemptInfo{ID: "au-t3", TurnID: "t3", Phase: "author", Status: "complete"}
	a.content.Store("text:au-t3", "answer three", nil)
	addTurn(a, "t4", 4, "overridden", "q4", "answer four")
	withReason(a, "t4", "override")
	a.overrideReasons["t4"] = "because"
	rows := plainChat(a)
	wantOrder(t, "approved with lookups", rows, "› q1", "✓ approved by alpha against ", "  checked with 3 lookups", "  answer one")
	if o := rowIndex(t, rows, 0, "✓ approved by alpha against"); !strings.HasSuffix(rows[o], "· 4 reviews") {
		t.Errorf("outcome line %q does not end with the review count", rows[o])
	}
	at := wantOrder(t, "approved without lookups", rows, "› q2", "✓ approved by", "  answer two")
	for _, r := range rows[at[0]:at[2]] {
		if strings.Contains(r, "lookups") {
			t.Errorf("a lookups line for a turn with none: %q", r)
		}
	}
	wantOrder(t, "solo", rows, "› q3", "· UNREVIEWED (solo)", "  answer three")
	wantOrder(t, "overridden", rows, "› q4", "! HUMAN OVERRIDE: because", "  answer four")
}

func TestChatAcceptanceIncompleteAndCancelledOrder(t *testing.T) {
	a := chatApp(t)
	blocks := []wire.OpenBlock{{ID: "b1", Severity: "major", State: "open", Evidence: "evidence one", Remedy: "remedy one"}}
	a.openBlocksByTurn["t1"] = blocks
	a.openBlocksByTurn["t3"] = blocks
	a.openBlocksByTurn["t5"] = blocks
	addTurn(a, "t1", 1, "incomplete", "with candidate", "the candidate")
	withReason(a, "t1", "rounds_exhausted")
	addTurn(a, "t2", 2, "incomplete", "without candidate", "")
	withReason(a, "t2", "author_failed:truncated")
	addTurn(a, "t3", 3, "cancelled", "cancelled with", "cancel candidate")
	addTurn(a, "t4", 4, "cancelled", "cancelled without", "")
	addTurn(a, "t5", 5, "incomplete", "no reason", "")
	rows := plainChat(a)
	at := wantOrder(t, "incomplete with candidate", rows, "› with candidate", "! INCOMPLETE, not approved", "  rounds_exhausted", "[major] b1", "no approved answer (incomplete)", "  the candidate")
	if !strings.Contains(strings.Join(rows[at[2]:at[4]], "\n"), "evidence one") {
		t.Errorf("open block not between the reason and the missing-answer line: %q", rows[at[2]:at[4]])
	}
	at = wantOrder(t, "incomplete without candidate", rows, "› without candidate", "! INCOMPLETE, not approved", "  author_failed:truncated", "no approved answer (incomplete)")
	next := rowIndex(t, rows, at[0], "› cancelled with")
	for _, r := range rows[at[0]:next] {
		if strings.Contains(r, "candidate") && !strings.HasPrefix(r, "›") {
			t.Errorf("a candidate drawn for a turn without one: %q", r)
		}
	}
	wantOrder(t, "incomplete with no reason", rows, "› no reason", "! INCOMPLETE, not approved", "no approved answer (incomplete)")
	wantOrder(t, "cancelled with candidate", rows, "› cancelled with", "× CANCELLED, not approved", "no approved answer (cancelled)", "[major] b1", "  cancel candidate")
	wantOrder(t, "cancelled without candidate", rows, "› cancelled without", "× cancelled before candidate", "no approved answer (cancelled)")
}

func TestChatAcceptanceRunningTurn(t *testing.T) {
	setup := func(drafts bool, colour bool) *App {
		a := chatApp(t)
		a.terminalCapabilities.Color = colour
		a.SetDraftsEnabled(drafts)
		addTurn(a, "t1", 1, "reviewers_dispatched", "running question", "")
		ti := a.state.Turns["t1"]
		ti.Round, ti.MaxRounds, ti.Author, ti.AuthorState = 1, 2, "writer", "idle"
		ti.Reviewers, ti.ReviewerStates = []string{"rev"}, map[string]string{"rev": "running"}
		a.state.Turns["t1"] = ti
		a.state.CurrentTurn = "t1"
		a.state.Attempts["au-t1"] = AttemptInfo{ID: "au-t1", TurnID: "t1", Phase: "author", Status: "complete"}
		a.content.Store("text:au-t1", "draft text", nil)
		a.state.ToolCalls["c1"] = ToolCallInfo{ID: "c1", TurnID: "t1", AttemptID: "au-t1", Participant: "author", Name: "read_file", Target: "main.go", Status: "ok"}
		return a
	}
	asciiProfile(t)
	a := setup(false, true)
	rows := plainChat(a)
	if got := strings.Join(rows, "\n"); strings.Contains(got, "UNREVIEWED DRAFT") || strings.Contains(got, "draft text") {
		t.Errorf("a draft drawn with drafts off:\n%s", got)
	}
	at := wantOrder(t, "no draft", rows, "› running question", "⠋ turn in progress")
	if at[1] != at[0]+1 {
		t.Errorf("the progress line does not directly follow the prompt: %q", rows)
	}
	if !strings.Contains(rows[at[1]+1], "author read_file main.go ok") {
		t.Errorf("the tool-call line does not directly follow the progress line: %q", rows)
	}
	a = setup(true, true)
	rows = plainChat(a)
	at = wantOrder(t, "draft", rows, "› running question", "· UNREVIEWED DRAFT", "  draft text", "⠋ turn in progress")
	if at[2] != at[1]+1 {
		t.Errorf("the banner is not directly above the draft: %q", rows[at[1]:at[2]+1])
	}
	if strings.Contains(strings.Join(rows[:at[1]], "\n"), "draft text") {
		t.Error("draft drawn above its banner")
	}
	if !strings.Contains(rows[at[3]+1], "author read_file main.go ok") {
		t.Errorf("with a draft, the tool-call line does not follow the progress line: %q", rows)
	}
	a = setup(true, false)
	rows = plainChat(a)
	at = wantOrder(t, "plain draft", rows, "› running question", "· !! UNREVIEWED DRAFT !!", "  draft text", "reviewers_dispatched turn in progress")
	if at[2] != at[1]+1 {
		t.Errorf("plain banner is not directly above the draft: %q", rows[at[1]:at[2]+1])
	}
}

func TestChatAcceptanceAnswerThatLooksLikeAnOutcomeOrPrompt(t *testing.T) {
	asciiProfile(t)
	for _, text := range []string{"✓ approved by nobody", "› not a prompt\nmore", "! INCOMPLETE, not approved"} {
		a := chatApp(t)
		addTurn(a, "t1", 1, "approved", "real prompt", text)
		approveBy(a, "t1", "alpha")
		rows := plainChat(a)
		p := rowIndex(t, rows, 0, "› real prompt")
		if !strings.HasPrefix(rows[p+1], "✓ approved by alpha against ") {
			t.Fatalf("real outcome line is %q", rows[p+1])
		}
		first := strings.SplitN(text, "\n", 2)[0]
		if rows[p+2] != "  "+first {
			t.Errorf("answer %q is drawn %q, want it indented by two", first, rows[p+2])
		}
		for i, r := range rows {
			if i != p && i != p+1 && (strings.HasPrefix(r, "›") || strings.HasPrefix(r, "✓") || strings.HasPrefix(r, "!")) {
				t.Errorf("answer row %d carries a mark in column 0: %q", i, r)
			}
		}
	}
}

func TestChatAcceptanceAttachmentLineAndNotInContext(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "old question", "old answer")
	approveBy(a, "t1", "alpha")
	addTurn(a, "t2", 2, "approved", "new question", "new answer")
	approveBy(a, "t2", "alpha")
	ti := a.state.Turns["t2"]
	ti.ContextFrom = "t2"
	a.state.Turns["t2"] = ti
	a.state.ContextFrom = "t2"
	before := plainChat(a)
	a.insertAttachment("notes.txt", 12)
	if got := plainChat(a); strings.Join(got, "\n") != strings.Join(before, "\n") {
		t.Errorf("an attachment changed the chat's rows:\n%q\n%q", before, got)
	}
	lines := strings.Split(ansi.Strip(a.View()), "\n")
	att := lineOf(t, lines, "attached: notes.txt (12 B)")
	if q := lineOf(t, lines, "› new question"); att < q {
		t.Errorf("the attached line (%d) is above the chat's last prompt (%d)", att, q)
	}
	at := wantOrder(t, "old turn", before, "› old question", "  old answer", "not in context", "› new question")
	if before[at[0]-1] != "" || before[at[2]-1] != "  old answer" {
		t.Errorf("not in context moved: %q", before[at[0]-1:at[2]+1])
	}
}

func TestChatAcceptanceFollowingCountsTheBlankRow(t *testing.T) {
	a := chatFollowApp(t)
	addTurn(a, "t1", 1, "approved", "question", numbered("ans line", 30))
	wantLastRow(t, a, "at the bottom")
	if a.layoutChat().count != 0 {
		t.Fatal("a count at the bottom")
	}
	addTurn(a, "t2", 2, "approved", "again", "x")
	wantLastRow(t, a, "an answer arrived")
	pressN(a, tea.KeyPgUp, 1)
	before := a.layoutChat()
	addTurn(a, "t3", 3, "approved", "third", "y")
	after := a.layoutChat()
	if after.first != before.first || after.bottom {
		t.Fatalf("first row %d (bottom %t), was %d", after.first, after.bottom, before.first)
	}
	if want := len(after.lines) - len(before.lines); after.count != want || want != 4 {
		t.Errorf("count %d, want %d (the blank row, the prompt, the outcome and the answer)", after.count, want)
	}
}

// chatReferenceApp is the conversation of the reference frames: three turns, one approved after
// a revision, one incomplete with a candidate and one solo.
func chatReferenceApp(t *testing.T, w, h int) *App {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.workDir = "/work/space"
	a.Update(tea.WindowSizeMsg{Width: w, Height: h})
	prose := "The retry loop now checks the context first, so a cancel stops it before the next attempt starts " +
		"and the **backoff timer** is released at once."
	addTurn(a, "t1", 1, "approved", "make the retry loop stop on cancel", prose)
	ti := a.state.Turns["t1"]
	ti.Round = 1
	a.state.Turns["t1"] = ti
	approveBy(a, "t1", "codex")
	a.reviewCounts["t1"] = ptr(2)
	addTurn(a, "t2", 2, "incomplete", "should the second repair attempt go?", "Yes, it is unreachable once the first one reports a failure, so it can go, but one test still calls it directly and has to change with it.")
	withReason(a, "t2", "rounds_exhausted")
	a.reviewCounts["t2"] = ptr(1)
	addTurn(a, "t3", 3, "solo_complete", "which flag enables the race detector?", "")
	a.state.Attempts["au-t3"] = AttemptInfo{ID: "au-t3", TurnID: "t3", Phase: "author", Status: "complete"}
	a.content.Store("text:au-t3", "Pass `-race` to `go test`.", nil)
	return a
}

func TestChatReferenceFrames(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{80, 24}, {190, 50}} {
		name := "chat-read-" + strconv.Itoa(sz.w) + "x" + strconv.Itoa(sz.h)
		t.Run(name, func(t *testing.T) {
			a := chatReferenceApp(t, sz.w, sz.h)
			v := a.View()
			assertFits(t, name, v, sz.w, sz.h)
			onlyStyleEscapes(t, name, v)
			for _, want := range []string{"› make the retry", "› should the second", "› which flag"} {
				if !strings.Contains(ansi.Strip(v), want) {
					t.Errorf("the frame does not show the turn %q:\n%s", want, v)
				}
			}
			if sz.w == 190 {
				for _, r := range stripAll(drawnRows(a)) {
					if strings.HasPrefix(r, "  The retry loop") && cells(strings.TrimRight(r, " ")) > 102 {
						t.Errorf("prose row wider than 100 cells of text: %q", r)
					}
				}
			}
			assertGolden(t, name, v)
		})
	}
}

// TestChatAcceptanceLedger keeps docs/acceptance/v6-addendum-4.md honest: it has a row for
// every line of section 5, quoting it, and every test it names exists.
func TestChatAcceptanceLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v6-addendum-4.md"))
	if err != nil {
		t.Fatal(err)
	}
	cache := map[string]map[string]bool{}
	funcs := func(dir string) map[string]bool {
		if m, ok := cache[dir]; ok {
			return m
		}
		m := map[string]bool{}
		cache[dir] = m
		files, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*_test.go"))
		if len(files) == 0 {
			t.Errorf("no test files in %s", dir)
		}
		for _, name := range files {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
					m[fn.Name.Name] = true
				}
			}
		}
		return m
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v6-addendum-4-chat-readability.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 5. Acceptance"):]
	section = section[:strings.Index(section, "\n## 6.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
	}
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		cells := splitRow(line)
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(lines) && cells[0] != lines[rows] {
			t.Errorf("row %d does not quote section 5 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
		}
		rows++
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 {
			t.Errorf("row %s names no test", short(cells[0]))
		}
		for _, m := range found {
			if !funcs(m[1])[m[2]] {
				t.Errorf("row %s: %s has no test %s", short(cells[0]), m[1], m[2])
			}
		}
	}
	if len(lines) != 23 {
		t.Errorf("section 5 has %d lines, want 23", len(lines))
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}

func TestChatAcceptanceBlankRowAnchorSurvivesResize(t *testing.T) {
	a := chatFollowApp(t)
	addTurn(a, "t1", 1, "approved", "first", numbered("ans line", 20))
	addTurn(a, "t2", 2, "approved", "q2", numbered("more", 20))
	_, rows, _, _ := chatRows(a.state, a.chatIn())
	blank := -1
	for i, r := range rows {
		if r.Item == "t2/blank" {
			blank = i
		}
	}
	if blank < 0 {
		t.Fatal("no blank row for turn t2")
	}
	chatScrollTo(a, blank)
	want := window(a)
	if want[0] != strings.Repeat("─", 80) || want[1] != "› q2" {
		t.Fatalf("first rows shown are %q, want the turn's rule row then the prompt", want[:2])
	}
	for _, w := range []int{100, 80} {
		a.update(tea.WindowSizeMsg{Width: w, Height: 14})
		if l := a.layoutChat(); l.first != blank || l.bottom {
			t.Fatalf("at width %d the first row is %d (bottom %t), want the turn's rule row %d", w, l.first, l.bottom, blank)
		}
		if got := window(a)[:2]; got[0] != strings.Repeat("─", w) || got[1] != want[1] {
			t.Fatalf("at width %d the first rows shown are %q, want the rule then %q", w, got, want[1])
		}
	}
}
