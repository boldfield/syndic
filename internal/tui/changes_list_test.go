package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// listSizes are the sizes addendum 3 section 6 tests the tab at.
var listSizes = []struct{ w, h int }{{80, 24}, {40, 24}}

// listEntry adds a turn with a one-path change set whose input is loaded, and
// leaves the entry collapsed.
func listEntry(a *App, id string, seq int64, input, state string, outcomes ...string) *wire.ChangeSetRecord {
	addTurn(a, id, seq, "approved", "", "")
	ref := "input:" + id
	a.content.Store(ref, input, nil)
	cs := &wire.ChangeSetRecord{ID: "cs-" + id, State: state, ChangesHash: sum("c" + id), SnapshotHash: sum("s" + id)}
	for i, o := range outcomes {
		body := fmt.Sprintf("body %s %d\n", id, i)
		p := wire.ChangeSetPathRecord{Path: fmt.Sprintf("f%d.txt", i), Op: "create", NewSHA256: sum(body), NewLen: int64(len(body)),
			NewRef: wire.ContentRef(sum(body)), Outcome: o}
		cs.Paths = append(cs.Paths, p)
	}
	ti := a.state.Turns[id]
	ti.InputRef = ref
	a.state.Turns[id] = ti
	withChangeSet(a, id, cs)
	delete(a.expanded, cs.ID)
	return cs
}

func listApp(t *testing.T, w, h int) *App {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.width, a.height = w, h
	return a
}

func trimmedRows(a *App) []string {
	var out []string
	for _, r := range chatView(a)[1:] {
		out = append(out, strings.TrimRight(ansi.Strip(r), " "))
	}
	return out
}

// unwrapRows joins each row marked "↳ " to the row before it.
func unwrapRows(rows []string) []string {
	var out []string
	for _, r := range rows {
		if strings.HasPrefix(r, "    ↳ ") && len(out) > 0 {
			out[len(out)-1] += strings.TrimPrefix(r, "    ↳ ")
			continue
		}
		out = append(out, r)
	}
	return out
}

func TestChangesListThreeEntriesNewestFirstCollapsed(t *testing.T) {
	for _, sz := range listSizes {
		a := listApp(t, sz.w, sz.h)
		listEntry(a, "t1", 1, "first change", "applied", "applied")
		addTurn(a, "t2", 2, "approved", "no change here", "answer")
		a.state.Scope.add("t2")
		listEntry(a, "t3", 3, "third change", "appliable", "pending", "pending")
		listEntry(a, "t4", 4, "fourth change", "discarded", "pending")
		// A turn of another conversation does not list.
		other := listEntry(a, "t9", 9, "elsewhere", "appliable", "pending")
		delete(a.state.Scope.Turns, "t9")
		a.state.Scope.Order = a.state.Scope.Order[:len(a.state.Scope.Order)-1]
		_ = other
		goTab(t, a, tabChanges)
		rows := unwrapRows(trimmedRows(a))[:8]
		want := []string{
			"→▸ fourth change", "    turn t4 · discarded · 1 path", "",
			" ▸ third change", "    turn t3 · appliable · 2 paths", "",
			" ▸ first change", "    turn t1 · applied · 1 path · 1 of 1 applied",
		}
		for i, w := range want {
			if strings.ReplaceAll(rows[i], " ", "") != strings.ReplaceAll(w, " ", "") {
				t.Errorf("%dx%d row %d = %q, want %q", sz.w, sz.h, i, rows[i], w)
			}
		}
		if strings.Contains(strings.Join(rows, "\n"), "elsewhere") {
			t.Errorf("a turn outside the scope is listed")
		}
	}
}

func TestChangesListOnlyOtherConversationHasNoTab(t *testing.T) {
	a := listApp(t, 80, 24)
	listEntry(a, "t9", 9, "elsewhere", "appliable", "pending")
	delete(a.state.Scope.Turns, "t9")
	a.state.Scope.Order = nil
	if strings.Contains(a.tabBar(), "changes") {
		t.Fatal("a turn outside the scope makes the tab exist")
	}
	a.state.Scope = nil
	if a.changesAvailable() {
		t.Fatal("no conversation scope still has a changes tab")
	}
}

func TestChangesListTitles(t *testing.T) {
	a := listApp(t, 80, 40)
	long := strings.Repeat("abcdefghij", 10)
	listEntry(a, "t1", 1, "  \t  ", "appliable", "pending")
	listEntry(a, "t2", 2, "", "appliable", "pending")
	a.content.Store("input:t2", "", fmt.Errorf("gone"))
	listEntry(a, "t3", 3, long, "appliable", "pending")
	listEntry(a, "t4", 4, "x\x1b[31m\u202ey\r", "appliable", "pending")
	listEntry(a, "t5", 5, "", "appliable", "pending")
	ti := a.state.Turns["t5"]
	ti.InputRef = ""
	a.state.Turns["t5"] = ti
	listEntry(a, "t6", 6, "", "appliable", "pending")
	a.content = NewContentCache() // nothing has arrived
	for _, id := range []string{"t1", "t3", "t4", "t7"} {
		_ = id
	}
	listEntry(a, "t7", 7, "  padded title  \nsecond line", "appliable", "pending")
	a.content.Store("input:t1", "  \t  ", nil)
	a.content.Store("input:t2", "", fmt.Errorf("gone"))
	a.content.Store("input:t3", long, nil)
	a.content.Store("input:t4", "x\x1b[31m\u202ey\r", nil)
	goTab(t, a, tabChanges)
	rows := trimmedRows(a)
	for _, want := range []string{
		" ▸ (input loading…)", " ▸ (input not recorded)", " ▸ (input unavailable)", " ▸ (no text)",
		" ▸ " + long[:76] + "…", " ▸ x\\x1b[31m\\u202ey\\x0d", "→▸ padded title",
	} {
		found := false
		for _, r := range rows {
			found = found || r == want
		}
		if !found {
			t.Errorf("no row %q in\n%s", want, strings.Join(rows, "\n"))
		}
	}
}

func TestChangesListDescriptions(t *testing.T) {
	cases := []struct {
		state    string
		outcomes []string
		want     string
	}{
		{"appliable", []string{"pending", "pending"}, "turn t1 · appliable · 2 paths"},
		{"applied", []string{"applied"}, "turn t1 · applied · 1 path · 1 of 1 applied"},
		{"partial", []string{"applied", "pending", "pending"}, "turn t1 · partial · 3 paths · 1 of 3 applied"},
		{"conflict", []string{"applied", "conflict"}, "turn t1 · conflict · 2 paths · 1 of 2 applied"},
		{"discarded", []string{"applied", "pending"}, "turn t1 · discarded · 2 paths · 1 of 2 applied"},
		{"discarded", []string{"pending", "pending"}, "turn t1 · discarded · 2 paths"},
	}
	for _, c := range cases {
		a := listApp(t, 120, 24)
		listEntry(a, "t1", 1, "x", c.state, c.outcomes...)
		goTab(t, a, tabChanges)
		if got := trimmedRows(a)[1]; got != "    "+c.want {
			t.Errorf("description %q, want %q", got, c.want)
		}
	}
	a := listApp(t, 120, 24)
	listEntry(a, "t1", 1, "x", "applied", "applied")
	ti := a.state.Turns["t1"]
	ti.State = "overridden"
	a.state.Turns["t1"] = ti
	goTab(t, a, tabChanges)
	if got := trimmedRows(a)[1]; !strings.HasSuffix(got, " · applied under human override") {
		t.Errorf("override suffix missing: %q", got)
	}
	// The expanded discarded entry shows an applied and a not applied path.
	a = listApp(t, 120, 40)
	cs := listEntry(a, "t1", 1, "x", "discarded", "applied", "pending")
	a.toggleExpanded(cs.ID)
	goTab(t, a, tabChanges)
	v := strings.Join(trimmedRows(a), "\n")
	if !strings.Contains(v, "f0.txt (create): applied") || !strings.Contains(v, "f1.txt (create): not applied") {
		t.Errorf("expanded discarded entry:\n%s", v)
	}
	// An unsettled record says so in place of the state and the count.
	a.recSync = map[string]recordSync{"t1": {began: 1, status: readFailed}}
	if got := trimmedRows(a)[1]; got != "    turn t1 · state unknown · 2 paths" {
		t.Errorf("unsettled description %q", got)
	}
}

func TestChangesListExpandedEntryRows(t *testing.T) {
	a := listApp(t, 80, 40)
	cs := listEntry(a, "t1", 1, "x", "appliable", "pending")
	body := "keep\n" + strings.Repeat("+", 3) + " added\n"
	p := &cs.Paths[0]
	*p = wire.ChangeSetPathRecord{Path: "f.txt", Op: "modify", NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body)),
		BaseSHA256: sum("keep\n"), BaseRef: ptr(wire.ContentRef(sum("keep\n"))), Outcome: "pending"}
	a.content.Store(p.NewRef, body, nil)
	a.content.Store(*p.BaseRef, "keep\n", nil)
	goTab(t, a, tabChanges)
	if len(trimmedRows(a)) > 0 && strings.Contains(strings.Join(trimmedRows(a), "\n"), "f.txt") {
		t.Fatal("a collapsed entry draws its paths")
	}
	a.toggleExpanded(cs.ID)
	rows := trimmedRows(a)
	want := []string{
		"→▾ x",
		"    turn t1 · appliable · 1 path",
		"    changes " + sum("ct1")[:12] + " · snapshot " + sum("st1")[:12],
		"    base check: checking the workspace…",
		"",
		"    f.txt (modify): pending",
		"    --- a/f.txt",
		"    +++ b/f.txt",
		"    @@ -1 +1,2 @@",
		"     keep",
		"    ++++ added",
	}
	for i, w := range want {
		if i >= len(rows) || rows[i] != w {
			t.Errorf("row %d = %q, want %q", i, rows[i], w)
		}
	}
	a.toggleExpanded(cs.ID)
	if strings.Contains(strings.Join(trimmedRows(a), "\n"), "f.txt") {
		t.Error("collapsing leaves the paths")
	}
}

func TestChangesListLongRowsWrapWithMarks(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	long := "+@@-" + strings.Repeat("p", 196)
	cs := listEntry(a, "t1", 1, "x", "appliable", "pending")
	body := strings.Repeat("a", 30) + "   \n"
	p := &cs.Paths[0]
	*p = wire.ChangeSetPathRecord{Path: long, Op: "modify", NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body)),
		BaseSHA256: sum("z"), BaseRef: ptr(wire.ContentRef(sum("z"))), Outcome: "pending"}
	a.content.Store(p.NewRef, body, nil)
	a.content.Store(*p.BaseRef, "z", nil)
	a.toggleExpanded(cs.ID)
	for _, w := range []int{12, 20, 80} {
		rows := changesRowsAt(a, w)
		var joined strings.Builder
		marks := 0
		for _, r := range rows {
			if ansi.StringWidth(r) > w {
				t.Errorf("width %d: row %q is wider", w, r)
			}
			if strings.HasPrefix(r, "    ↳ ") {
				marks++
			}
			if strings.HasPrefix(r, "    +++ b/") {
				joined.WriteString(strings.TrimPrefix(r, "    +++ b/"))
			} else if strings.HasPrefix(r, "    ↳ ") && joined.Len() > 0 && joined.Len() < len(long) {
				joined.WriteString(strings.TrimPrefix(r, "    ↳ "))
			}
			for _, c := range []rune(r)[:min(3, len([]rune(r)))] {
				if !strings.ContainsRune(" →▸▾", c) {
					t.Errorf("width %d: row %q has content in columns 0 to 2", w, r)
				}
			}
		}
		if marks == 0 {
			t.Errorf("width %d: no continuation row is marked", w)
		}
		if w == 12 {
			// Rows begin at column 4 and hold no more than 8 cells; a unit of six fits after the mark.
			for _, r := range rows[2:] {
				if strings.TrimSpace(r) != "" && !strings.HasPrefix(r, "    ") && !strings.HasPrefix(r, "→") && !strings.HasPrefix(r, " ▸") {
					t.Errorf("row %q breaks the indentation", r)
				}
			}
		}
	}
}

func TestChangesListDiffLineContinuationsAndNoNewline(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	cs := listEntry(a, "t1", 1, "x", "applied", "applied")
	long := strings.Repeat("0123456789", 6)
	base := "ctx " + long + "\nold " + long + "\n"
	body := "ctx " + long + "\nnew " + long + "   "
	p := &cs.Paths[0]
	*p = wire.ChangeSetPathRecord{Path: "f.txt", Op: "modify", NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body)),
		BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))), Outcome: "applied"}
	a.content.Store(p.NewRef, body, nil)
	a.content.Store(*p.BaseRef, base, nil)
	a.toggleExpanded(cs.ID)
	rows := changesRowsAt(a, 20)
	var lead = map[string]int{}
	for _, r := range rows {
		for _, l := range []string{"     ", "    -", "    +"} {
			if strings.HasPrefix(r, l) && !strings.HasPrefix(r, "    +++") && !strings.HasPrefix(r, "    ---") {
				lead[l]++
			}
		}
		if ansi.StringWidth(r) > 20 {
			t.Errorf("row %q is wider than 20", r)
		}
	}
	for l, n := range lead {
		if n < 3 {
			t.Errorf("lead %q on %d rows", l, n)
		}
	}
	v := strings.Join(rows, "\n")
	if !strings.Contains(v, "    \\ No newline") && !strings.Contains(v, "    ↳ ") {
		t.Errorf("no marker or continuation:\n%s", v)
	}
	if !strings.Contains(v, "No newline at end of file") && !strings.Contains(strings.ReplaceAll(strings.ReplaceAll(v, "\n    ↳ ", ""), "\n", ""), "No newline at end of file") {
		t.Errorf("the no-newline marker is missing:\n%s", v)
	}
	// Row at 12: every row begins at four and continuation rows of the marker have the mark.
	for _, r := range changesRowsAt(a, 12) {
		if strings.HasPrefix(r, "    \\ ") || strings.HasPrefix(r, "    ↳ ") {
			continue
		}
		if ansi.StringWidth(r) > 12 {
			t.Errorf("row %q is wider than 12", r)
		}
	}
}

func TestChangesListStylesAtEightyByTwentyFour(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	a := chatApp(t)
	a.width, a.height = 80, 60
	a.terminalCapabilities.Color = true
	cs := listEntry(a, "t1", 1, "x", "applied", "applied")
	body := "-- not a header\n++ not a header\n"
	base := "-- gone\n"
	p := &cs.Paths[0]
	*p = wire.ChangeSetPathRecord{Path: "f.txt", Op: "modify", NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body)),
		BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))), Outcome: "applied"}
	a.content.Store(p.NewRef, body, nil)
	a.content.Store(*p.BaseRef, base, nil)
	a.toggleExpanded(cs.ID)
	rows := a.changesRows()
	find := func(plain string) string {
		for _, r := range rows {
			if ansi.Strip(r) == plain {
				return r
			}
		}
		t.Fatalf("no row %q", plain)
		return ""
	}
	if r := find("    +++ not a header"); !strings.HasSuffix(r, "\x1b[0m") || !strings.Contains(r, diffAddStyle.Render("+++ not a header")) {
		t.Errorf("added row %q", r)
	}
	if r := find("    --- gone"); !strings.Contains(r, diffRemoveStyle.Render("--- gone")) {
		t.Errorf("removed row %q", r)
	}
	if r := find("    --- a/f.txt"); !strings.Contains(r, diffDimStyle.Render("--- a/f.txt")) {
		t.Errorf("header row %q", r)
	}
}

func TestChangesListBoundsContentFetches(t *testing.T) {
	a := listApp(t, 80, 24)
	for i := 1; i <= 200; i++ {
		listEntry(a, fmt.Sprintf("t%03d", i), int64(i), "input", "appliable", "pending")
	}
	a.state.CurrentTurn = "t200"
	inputs := 0
	for _, r := range a.evidenceRefs() {
		if !strings.HasPrefix(r, "input:") {
			t.Fatalf("collapsed entries ask for %q", r)
		}
		inputs++
	}
	if inputs != 200 {
		t.Errorf("%d inputs asked for, want 200", inputs)
	}
	a.toggleExpanded("cs-t007")
	var contents []string
	for _, r := range a.evidenceRefs() {
		if !strings.HasPrefix(r, "input:") {
			contents = append(contents, r)
		}
	}
	if want := changesRefs(a.state.Turns["t007"].ChangeSet); strings.Join(contents, ",") != strings.Join(want, ",") {
		t.Errorf("expanding asks for %v, want %v", contents, want)
	}
}

func TestChangesListExpansionLastsAcrossTabsAndTurns(t *testing.T) {
	a := listApp(t, 80, 24)
	cs := listEntry(a, "t1", 1, "x", "appliable", "pending")
	a.toggleExpanded(cs.ID)
	goTab(t, a, tabChanges)
	goTab(t, a, tabChat)
	goTab(t, a, tabChanges)
	if !strings.Contains(strings.Join(trimmedRows(a), "\n"), "f0.txt (create)") {
		t.Error("the entry collapsed on switching tabs")
	}
}
