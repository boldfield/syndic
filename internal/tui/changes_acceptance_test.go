package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// changesFrameSizes are the sizes of the reference frames of the changes tab.
var changesFrameSizes = []struct {
	name string
	w, h int
}{{"80x24", 80, 24}, {"40x24", 40, 24}}

// changesFramePath is a path long enough to wrap in the path line and both file
// headers at the width, yet few enough rows to leave the diff in the frame.
func changesFramePath(w int) string {
	if w < 80 {
		return "internal/long/directory/for/a/wrapping/file.go"
	}
	return "internal/long/directory/structure/for/a/path/that/wraps/in/the/path/line/and/both/file/headers/file.go"
}

// TestChangesTabReferenceFrames compares the frames of the changes tab with the
// golden frames under testdata/v6/golden whose names begin changes-list-.
func TestChangesTabReferenceFrames(t *testing.T) {
	for _, sz := range changesFrameSizes {
		t.Run("collapsed "+sz.name, func(t *testing.T) {
			a := listApp(t, sz.w, sz.h)
			addListTurn(a, 1, "fix the parser", listChangeSet(a, "1", "appliable", "pending", "pending"))
			addListTurn(a, 2, "rename the flag everywhere", listChangeSet(a, "2", "applied", "applied"))
			addListTurn(a, 3, "add a retry to the client", listChangeSet(a, "3", "partial", "applied", "pending", "pending"))
			goTab(t, a, tabChanges)
			assertGolden(t, "changes-list-collapsed-"+sz.name, a.View())
		})
		t.Run("expanded "+sz.name, func(t *testing.T) {
			n := 2 + sz.w/10 // the lines wrap on two rows at both widths
			removed := "removed " + strings.Repeat("old text ", n)
			added := "added " + strings.Repeat("new text ", n)
			a, _ := diffApp(t, sz.w, sz.h, changesFramePath(sz.w), removed+"\n", added+"\n")
			assertGolden(t, "changes-list-expanded-"+sz.name, a.View())
		})
		t.Run("refreshing "+sz.name, func(t *testing.T) {
			a := listApp(t, sz.w, sz.h)
			addListTurn(a, 1, "fix the parser", listChangeSet(a, "1", "appliable", "pending"))
			id := addListTurn(a, 2, "rename the flag everywhere", listChangeSet(a, "2", "appliable", "pending", "pending"))
			goTab(t, a, tabChanges)
			a.recSync = map[string]recordSync{id: {began: 1, status: readPending}} // a read begun by an event, not yet landed
			if !strings.Contains(a.View(), "refreshing…") {
				t.Fatalf("no entry reads refreshing…:\n%s", a.View())
			}
			assertGolden(t, "changes-list-refreshing-"+sz.name, a.View())
		})
		t.Run("discarded "+sz.name, func(t *testing.T) {
			a := listApp(t, sz.w, sz.h)
			id := addListTurn(a, 1, "fix the parser", listChangeSet(a, "1", "discarded", "applied", "pending"))
			a.setEntryExpanded(id, true)
			goTab(t, a, tabChanges)
			assertGolden(t, "changes-list-discarded-"+sz.name, a.View())
		})
	}
}

// TestASecondApplySendsNothingWhileTheEntryIsRefreshing is the /apply case of the
// line on a read finished before the apply's reply: the existing test of that
// line sends /discard.
func TestASecondApplySendsNothingWhileTheEntryIsRefreshing(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{state: "applied"}, sz.w, sz.h)
		send, seq := sendApplyNow(t, a)
		landRead(a, "t1", seq, recordOf(a, "appliable"))
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		typeRunes(a, "/apply")
		if cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || a.applyForm != nil {
			t.Fatalf("%dx%d: a second /apply opened the form or sent", sz.w, sz.h)
		}
		wantView(t, a, "change set cs1 is being refreshed; nothing sent")
		a.Update(send())
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		landRead(a, "t1", a.readSeq, recordOf(a, "applied"))
		wantView(t, a, "turn t1 · applied · 3 paths · 3 of 3 applied")
	}
}

// TestChangesAcceptanceLedger keeps docs/acceptance/v6-addendum-3.md honest: it has a
// row for every line of section 6, quoting it, and every test it names exists.
func TestChangesAcceptanceLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v6-addendum-3.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v6-addendum-3-changes-tab.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 6. Acceptance"):]
	section = section[:strings.Index(section, "\n## 7.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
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
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		cells := splitRow(line)
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(lines) && cells[0] != lines[rows] {
			t.Errorf("row %d does not quote section 6 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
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
	if len(lines) != 29 {
		t.Errorf("section 6 has %d lines, want 29", len(lines))
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}

// TestSelectingAFailedEntryBeginsTheReadAgain is the selecting part of the line
// on a failed read: down and up onto the entry, and expanding it, begin a read.
func TestSelectingAFailedEntryBeginsTheReadAgain(t *testing.T) {
	for _, sz := range syncSizes {
		for _, how := range []string{"down", "up", "expand"} {
			a, _ := modeRig(t, sz.w, sz.h)
			failed := listTurnID(11) // the second entry; the first, 12, is selected
			if how == "up" {
				runCmd(t, a, press(a, keyDown))
				failed = listTurnID(12)
			}
			csEvent(a, failed)
			failRead(a, failed, a.readSeq)
			if a.recSync[failed].status != readFailed {
				t.Fatalf("%dx%d %s: the read of %s did not fail", sz.w, sz.h, how, failed)
			}
			wantView(t, a, "state unknown")
			before := a.readSeq
			var cmd tea.Cmd
			switch how {
			case "down":
				cmd = press(a, keyDown)
			case "up":
				cmd = press(a, keyUp)
			default:
				cmd = a.setEntryExpanded(failed, true)
			}
			if a.readSeq != before+1 || a.recSync[failed].status != readPending {
				t.Fatalf("%dx%d %s: selecting the failed entry began no read: %d, %d", sz.w, sz.h, how, before, a.readSeq)
			}
			if !carriesRead(cmd, failed, before+1) {
				t.Fatalf("%dx%d %s: the command carries no read of %s", sz.w, sz.h, how, failed)
			}
			wantView(t, a, "refreshing…")
			wantNotView(t, a, "state unknown")
			landRead(a, failed, a.readSeq, record(a.state.Turns[failed].ChangeSet))
			wantNotView(t, a, "refreshing…")
			wantNotView(t, a, "state unknown")
		}
	}
}

// TestBaseCheckIsDrawnForAppliableEntries is the appliable case of the line on
// the base check line: the existing test of it has partial and conflict.
func TestBaseCheckIsDrawnForAppliableEntries(t *testing.T) {
	for _, sz := range syncSizes {
		a, _ := modeRig(t, sz.w, sz.h)
		turn := listTurnID(11)
		ti := a.state.Turns[turn]
		ti.ChangeSet = listChangeSet(a, "11", "appliable", "pending", "pending")
		a.state.Turns[turn] = ti
		writeBase(t, a, "11", 1, "")
		runCmd(t, a, press(a, keyDown))
		cmd := press(a, keyEnter)
		if len(baseChecksOf(cmd)) != 1 {
			t.Fatalf("%dx%d: no base check begun on expand", sz.w, sz.h)
		}
		wantView(t, a, "base check: checking the workspace…")
		runCmd(t, a, cmd)
		wantView(t, a, "base check: ")
		wantNotView(t, a, "checking the workspace")
	}
}

// TestDiscardOnTheChatTabNamesTheTurnOnScreen is the /discard case of the line
// on the commands of the chat tab: the existing test of it sends /apply.
func TestDiscardOnTheChatTabNamesTheTurnOnScreen(t *testing.T) {
	for _, sz := range syncSizes {
		a, e := modeRig(t, sz.w, sz.h)
		runCmd(t, a, press(a, keyDown)) // the second entry is selected on the changes tab
		goTab(t, a, tabChat)
		typeRunes(a, "/discard")
		runCmd(t, a, press(a, keyEnter))
		if _, discards := e.sent(); len(discards) != 1 || discards[0] != listTurnID(12) {
			t.Errorf("%dx%d: discards %v, want [%s]", sz.w, sz.h, discards, listTurnID(12))
		}
	}
}

// TestTheApplyFormDiscardAfterAFailedRead is the Discard case of the form's
// failed read: the existing test of the line chooses Apply.
func TestTheApplyFormDiscardAfterAFailedRead(t *testing.T) {
	for _, sz := range syncSizes {
		e := &applyEngine{}
		a := syncRig(t, e, sz.w, sz.h)
		openApply(t, a)
		csEvent(a, "t1")
		failRead(a, "t1", a.readSeq)
		wantView(t, a, "state state unknown")
		seq := a.readSeq
		if !carriesRead(choose(t, a, applyChoiceDiscard), "t1", seq+1) {
			t.Fatalf("%dx%d: choosing Discard on a failed read returned no read", sz.w, sz.h)
		}
		if a.applyForm == nil || a.readSeq != seq+1 || a.recSync["t1"].status != readPending {
			t.Fatalf("%dx%d: choosing Discard on a failed read began no read or closed the form", sz.w, sz.h)
		}
		wantView(t, a, "change set cs1 is being refreshed; nothing sent", "state refreshing…")
		if ap, di := e.sent(); len(ap)+len(di) != 0 {
			t.Fatalf("sent apply %v discard %v", ap, di)
		}
	}
}
