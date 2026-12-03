package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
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

// plainRows are the tab's rows unclipped with styles removed and no space at
// their ends removed.
func changesPlainRows(a *App) []string {
	var out []string
	for _, r := range a.changesRows() {
		out = append(out, ansi.Strip(r))
	}
	return out
}

// atSize sets the size the TUI is laid out for.
func atSize(a *App, w, h int) *App {
	a.width, a.height = w, h
	return a
}

// chunk cuts text, whose characters are one cell each, into rows of first and
// then rest characters.
func chunk(text string, first, rest int) []string {
	r := []rune(text)
	var out []string
	room := first
	for len(r) > room {
		out = append(out, string(r[:room]))
		r, room = r[room:], rest
	}
	return append(out, string(r))
}

// markedWant is the rows of a line that carries "↳ " on its continuations.
func markedWant(w int, text string) []string {
	rows := chunk(text, w-4, w-6)
	for i := range rows {
		if i == 0 {
			rows[i] = "    " + rows[i]
		} else {
			rows[i] = "    ↳ " + rows[i]
		}
	}
	return rows
}

// diffWant is the rows of an added, removed or context line: each continuation
// repeats the first character.
func diffWant(w int, lead, text string) []string {
	rows := chunk(text, w-5, w-5)
	for i := range rows {
		rows[i] = "    " + lead + rows[i]
	}
	return rows
}

// splitReplacement reports whether the row holds a backslash that does not
// begin a whole visible replacement.
func splitReplacement(row string) bool {
	return strings.Contains(visibleEscapeAny.ReplaceAllString(row, ""), `\`)
}

var visibleEscapeAny = regexp.MustCompile(`\\x[0-9a-f]{2}|\\u[0-9a-f]{4}`)

// columnsZeroToTwo fails when a row holds content before column 3 other than
// the marks, or, for a row that is not a title line, before column 4.
func columnsZeroToTwo(t *testing.T, what, row string) {
	t.Helper()
	for i, c := range []rune(row) {
		if i >= 3 {
			break
		}
		if !strings.ContainsRune(" →▸▾", c) {
			t.Errorf("%s: row %q holds %q in column %d", what, row, c, i)
		}
	}
	if !strings.HasPrefix(row, "→") && !strings.HasPrefix(row, " ▸") && !strings.HasPrefix(row, " ▾") && !strings.HasPrefix(row, "→▾") && !strings.HasPrefix(row, "→▸") && strings.TrimSpace(row) != "" && !strings.HasPrefix(row, "    ") {
		t.Errorf("%s: row %q begins before column 4", what, row)
	}
}

func TestChangesListThreeEntriesNewestFirstCollapsed(t *testing.T) {
	for _, sz := range listSizes {
		a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		listEntry(a, "t1", 1, "first change", "applied", "applied")
		addTurn(a, "t2", 2, "approved", "no change here", "answer")
		a.state.Scope.add("t2")
		listEntry(a, "t3", 3, "third change", "appliable", "pending", "pending")
		listEntry(a, "t4", 4, "fourth change", "discarded", "pending")
		// A turn of another conversation does not list.
		listEntry(a, "t9", 9, "elsewhere", "appliable", "pending")
		delete(a.state.Scope.Turns, "t9")
		a.state.Scope.Order = a.state.Scope.Order[:len(a.state.Scope.Order)-1]
		if !strings.Contains(a.tabBar(), "changes") {
			t.Fatalf("%dx%d: no changes tab: %q", sz.w, sz.h, a.tabBar())
		}
		goTab(t, a, tabChanges)
		rows := unwrapRows(changesPlainRows(a))
		want := []string{
			"→▸ fourth change", "    turn t4 · discarded · 1 path", "",
			" ▸ third change", "    turn t3 · appliable · 2 paths", "",
			" ▸ first change", "    turn t1 · applied · 1 path · 1 of 1 applied",
		}
		if strings.Join(rows, "\n") != strings.Join(want, "\n") {
			t.Errorf("%dx%d rows:\n%s\nwant:\n%s", sz.w, sz.h, strings.Join(rows, "\n"), strings.Join(want, "\n"))
		}
		for _, r := range changesPlainRows(a) {
			columnsZeroToTwo(t, "collapsed list", r)
		}
	}
}

func TestChangesListOnlyOtherConversationHasNoTab(t *testing.T) {
	for _, sz := range listSizes {
		a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		listEntry(a, "t9", 9, "elsewhere", "appliable", "pending")
		delete(a.state.Scope.Turns, "t9")
		a.state.Scope.Order = nil
		if strings.Contains(a.tabBar(), "changes") {
			t.Fatalf("%dx%d: a turn outside the scope makes the tab exist", sz.w, sz.h)
		}
		a.state.Scope = nil
		if a.changesAvailable() {
			t.Fatal("no conversation scope still has a changes tab")
		}
	}
}

func TestChangesListTitles(t *testing.T) {
	long := strings.Repeat("abcdefghij", 10)
	for _, sz := range listSizes {
		a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		listEntry(a, "t1", 1, "  \t  ", "appliable", "pending")
		listEntry(a, "t2", 2, "", "appliable", "pending")
		a.content.Store("input:t2", "", fmt.Errorf("gone"))
		listEntry(a, "t3", 3, long, "appliable", "pending")
		listEntry(a, "t4", 4, "x\x1b[31m\u202ey\r", "appliable", "pending")
		listEntry(a, "t5", 5, "unused", "appliable", "pending")
		listEntry(a, "t6", 6, "unused", "appliable", "pending")
		for id, ref := range map[string]string{"t5": "", "t6": "input:never-arrives"} {
			ti := a.state.Turns[id]
			ti.InputRef = ref
			a.state.Turns[id] = ti
		}
		listEntry(a, "t7", 7, "  padded title  \nsecond line", "appliable", "pending")
		goTab(t, a, tabChanges)
		rows := changesPlainRows(a)
		for _, want := range []string{
			" ▸ (input loading…)", " ▸ (input not recorded)", " ▸ (input unavailable)", " ▸ (no text)",
			" ▸ " + long[:sz.w-4] + "…", " ▸ x\\x1b[31m\\u202ey\\x0d", "→▸ padded title",
		} {
			found := false
			for _, r := range rows {
				found = found || r == want
			}
			if !found {
				t.Errorf("%dx%d: no row %q in\n%s", sz.w, sz.h, want, strings.Join(rows, "\n"))
			}
		}
		for _, r := range rows {
			if strings.Contains(r, "…") && strings.HasPrefix(r[3:], "abc") && ansi.StringWidth(r) != sz.w {
				t.Errorf("%dx%d: cut title %q does not end in the last column", sz.w, sz.h, r)
			}
		}
	}
}

// A title holding an escape sequence, a carriage return and a bidirectional
// override, laid out for 12 columns, splits no replacement.
func TestChangesListTitleAtTwelveColumnsSplitsNoReplacement(t *testing.T) {
	a := listApp(t, 80, 24)
	listEntry(a, "t1", 1, "\x1b[31m\u202e\r\x1b[0m end", "appliable", "pending")
	for _, w := range []int{12, 13, 14, 16, 20} {
		for _, r := range changesRowsAt(a, w) {
			if ansi.StringWidth(r) > w {
				t.Errorf("width %d: row %q is wider", w, r)
			}
			if splitReplacement(r) {
				t.Errorf("width %d: row %q splits a replacement", w, r)
			}
			columnsZeroToTwo(t, "title", r)
		}
		if title := changesRowsAt(a, w)[0]; !strings.HasSuffix(title, "…") {
			t.Errorf("width %d: title %q is not cut with …", w, title)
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
	for _, sz := range listSizes {
		desc := func(a *App) string { return unwrapRows(changesPlainRows(a))[1] }
		for _, c := range cases {
			a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
			listEntry(a, "t1", 1, "x", c.state, c.outcomes...)
			goTab(t, a, tabChanges)
			if got := desc(a); got != "    "+c.want {
				t.Errorf("%dx%d description %q, want %q", sz.w, sz.h, got, c.want)
			}
		}
		a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		listEntry(a, "t1", 1, "x", "applied", "applied")
		ti := a.state.Turns["t1"]
		ti.State = "overridden"
		a.state.Turns["t1"] = ti
		goTab(t, a, tabChanges)
		if got := desc(a); got != "    turn t1 · applied · 1 path · 1 of 1 applied · applied under human override" {
			t.Errorf("%dx%d override suffix: %q", sz.w, sz.h, got)
		}
		// The expanded discarded entry shows an applied and a not applied path.
		a = atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		cs := listEntry(a, "t1", 1, "x", "discarded", "applied", "pending")
		a.toggleExpanded(cs.ID)
		goTab(t, a, tabChanges)
		v := strings.Join(unwrapRows(changesPlainRows(a)), "\n")
		if !strings.Contains(v, "    f0.txt (create): applied") || !strings.Contains(v, "    f1.txt (create): not applied") {
			t.Errorf("%dx%d expanded discarded entry:\n%s", sz.w, sz.h, v)
		}
		// An unsettled record says so in place of the state and the count.
		a.recSync = map[string]recordSync{"t1": {began: 1, status: readFailed}}
		if got := desc(a); got != "    turn t1 · state unknown · 2 paths" {
			t.Errorf("%dx%d unsettled description %q", sz.w, sz.h, got)
		}
	}
}

func TestChangesListExpandedEntryRows(t *testing.T) {
	for _, sz := range listSizes {
		a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		cs := listEntry(a, "t1", 1, "x", "appliable", "pending")
		body := "keep\n" + strings.Repeat("+", 3) + " added\n"
		p := &cs.Paths[0]
		*p = wire.ChangeSetPathRecord{Path: "f.txt", Op: "modify", NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body)),
			BaseSHA256: sum("keep\n"), BaseRef: ptr(wire.ContentRef(sum("keep\n"))), Outcome: "pending"}
		a.content.Store(p.NewRef, body, nil)
		a.content.Store(*p.BaseRef, "keep\n", nil)
		goTab(t, a, tabChanges)
		if strings.Contains(strings.Join(changesPlainRows(a), "\n"), "f.txt") {
			t.Fatal("a collapsed entry draws its paths")
		}
		a.toggleExpanded(cs.ID)
		rows := changesPlainRows(a)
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
		if got := unwrapRows(rows); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%dx%d rows:\n%s\nwant:\n%s", sz.w, sz.h, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// Wrapped rows carry the mark; a diff line that fits does not.
		if sz.w == 40 && rows[3] != "    ↳ "+want[2][4+36-2:] && !strings.HasPrefix(rows[3], "    ↳ ") {
			t.Errorf("%dx%d continuation of the hashes line: %q", sz.w, sz.h, rows[3])
		}
		for _, r := range rows {
			columnsZeroToTwo(t, "expanded entry", r)
		}
		a.toggleExpanded(cs.ID)
		if strings.Contains(strings.Join(changesPlainRows(a), "\n"), "f.txt") {
			t.Error("collapsing leaves the paths")
		}
	}
}

// diffEntry is an expanded entry whose one path is a modify of old into new.
func diffEntry(a *App, path, old, new, state string, check string) *wire.ChangeSetRecord {
	cs := listEntry(a, "t1", 1, "x", state, "pending")
	p := &cs.Paths[0]
	*p = wire.ChangeSetPathRecord{Path: path, Op: "modify", NewSHA256: sum(new), NewLen: int64(len(new)), NewRef: wire.ContentRef(sum(new)),
		BaseSHA256: sum(old), BaseRef: ptr(wire.ContentRef(sum(old))), Outcome: "pending"}
	a.content.Store(p.NewRef, new, nil)
	a.content.Store(*p.BaseRef, old, nil)
	if check != "" {
		a.baseChecks = map[string]*baseCheck{"t1": {changeSet: cs.ID, state: cs.State, paths: map[string]string{path: check}, done: true}}
	}
	a.toggleExpanded(cs.ID)
	return cs
}

// A path of 200 characters, one beginning "+@@-", wraps with "↳ " in the path
// line, both file headers, the base check line that names it and the hunk
// header; nothing is cut.
func TestChangesListLongRowsWrapWithMarks(t *testing.T) {
	long := "+@@-" + strings.Repeat("p", 196)
	for _, w := range []int{12, 20, 40, 80} {
		a := listApp(t, w, 24)
		diffEntry(a, long, "z\n", strings.Repeat("a", 30)+"   \n", "appliable", "conflict")
		var want []string
		want = append(want, "→▾ x")
		for _, l := range []string{
			"turn t1 · appliable · 1 path",
			"changes " + sum("ct1")[:12] + " · snapshot " + sum("st1")[:12],
			"base check: base changed: " + long,
		} {
			want = append(want, markedWant(w, l)...)
		}
		want = append(want, "")
		for _, l := range []string{long + " (modify): pending", "--- a/" + long, "+++ b/" + long, "@@ -1 +1 @@"} {
			want = append(want, markedWant(w, l)...)
		}
		want = append(want, diffWant(w, "-", "z")...)
		want = append(want, diffWant(w, "+", strings.Repeat("a", 30)+"   ")...)
		got := changesRowsAt(a, w)
		for i := range got {
			got[i] = ansi.Strip(got[i])
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("width %d rows:\n%s\nwant:\n%s", w, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		for _, r := range got {
			if ansi.StringWidth(r) > w {
				t.Errorf("width %d: row %q is wider", w, r)
			}
		}
	}
	// Through the TUI at both sizes the same rows are drawn, plain.
	for _, sz := range listSizes {
		a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		diffEntry(a, long, "z\n", "a\n", "appliable", "conflict")
		goTab(t, a, tabChanges)
		v := strings.Join(unwrapRows(changesPlainRows(a)), "\n")
		for _, l := range []string{"    base check: base changed: " + long, "    --- a/" + long, "    +++ b/" + long} {
			if !strings.Contains(v, l) {
				t.Errorf("%dx%d: no unwrapped line %q", sz.w, sz.h, l)
			}
		}
		if strings.Contains(chatViewText(a), "\x1b") {
			t.Errorf("%dx%d: escape sequence in plain mode", sz.w, sz.h)
		}
	}
}

func chatViewText(a *App) string { return strings.Join(chatView(a), "\n") }

// An added, a removed and a context line each three times the width wrap with
// the line's first character repeated; a line ending in three spaces keeps
// them; the no-newline marker is drawn under its line with "↳ " on its
// continuations at 12 columns.
func TestChangesListDiffLineContinuationsAndNoNewline(t *testing.T) {
	for _, w := range []int{12, 40, 80} {
		a := listApp(t, w, 24)
		cell := strings.Repeat("0123456789", 3*w/10+1)[:3*w]
		old := "ctx " + cell + "\nold " + cell + "\n"
		body := "ctx " + cell + "\nnew " + cell + "   "
		diffEntry(a, "f.txt", old, body, "applied", "")
		got := changesRowsAt(a, w)
		for i := range got {
			got[i] = ansi.Strip(got[i])
		}
		var want []string
		want = append(want, diffWant(w, " ", "ctx "+cell)...)
		want = append(want, diffWant(w, "-", "old "+cell)...)
		want = append(want, diffWant(w, "+", "new "+cell+"   ")...)
		want = append(want, markedWant(w, `\ No newline at end of file`)...)
		tail := got[len(got)-len(want):]
		if strings.Join(tail, "\n") != strings.Join(want, "\n") {
			t.Errorf("width %d tail:\n%s\nwant:\n%s", w, strings.Join(tail, "\n"), strings.Join(want, "\n"))
		}
		for _, r := range got {
			if ansi.StringWidth(r) > w {
				t.Errorf("width %d: row %q is wider", w, r)
			}
		}
		if w == 12 {
			n := 0
			for _, r := range tail {
				if strings.HasPrefix(r, "    ↳ ") {
					n++
				}
			}
			if n == 0 {
				t.Errorf("no marked continuation row of the marker at 12 columns:\n%s", strings.Join(tail, "\n"))
			}
		}
	}
}

// A path, a title and a diff line holding an escape sequence, a carriage
// return and a bidirectional override, laid out for 12 columns.
func TestChangesListHostileTextAtTwelveColumns(t *testing.T) {
	hostile := "a\x1b[31m\u202eb\rc"
	for _, w := range []int{12, 14, 20} {
		a := listApp(t, w, 24)
		diffEntry(a, "p"+hostile, "x"+hostile+"\n", "y"+hostile+"\n", "appliable", "")
		a.content.Store("input:t1", hostile, nil)
		rows := changesRowsAt(a, w)
		if len(rows) < 6 {
			t.Fatalf("rows: %q", rows)
		}
		for _, r := range rows {
			r = ansi.Strip(r)
			if ansi.StringWidth(r) > w {
				t.Errorf("width %d: row %q is wider", w, r)
			}
			if splitReplacement(r) {
				t.Errorf("width %d: row %q splits a replacement", w, r)
			}
			if strings.ContainsAny(r, "\x1b\r\u202e") {
				t.Errorf("width %d: row %q holds a raw character", w, r)
			}
			columnsZeroToTwo(t, "hostile", r)
		}
		// Every replacement is drawn whole.
		joined := strings.Join(unwrapRows(changesPlainRows(a)), "\n")
		for _, want := range []string{`\x1b`, `\u202e`, `\x0d`} {
			if !strings.Contains(joined, want) {
				t.Errorf("width %d: %q is missing", w, want)
			}
		}
	}
}

func TestChangesListStylesAtEightyByTwentyFour(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	a := chatApp(t)
	a.width, a.height = 80, 24
	a.terminalCapabilities.Color = true
	diffEntry(a, "f.txt", "-- gone\nkeep\n", "keep\n++ new", "applied", "")
	rows := a.changesRows()
	find := func(plain string) string {
		for _, r := range rows {
			if ansi.Strip(r) == plain {
				return r
			}
		}
		t.Fatalf("no row %q in %q", plain, rows)
		return ""
	}
	closed := func(r string) bool { return strings.HasSuffix(r, "\x1b[0m") }
	for plain, style := range map[string]lipgloss.Style{
		"    +++ new":                     diffAddStyle,
		"    --- gone":                    diffRemoveStyle,
		"    --- a/f.txt":                 diffDimStyle,
		"    +++ b/f.txt":                 diffDimStyle,
		"    @@ -1,2 +1,2 @@":             diffDimStyle,
		`    \ No newline at end of file`: diffDimStyle,
	} {
		r := find(plain)
		if !strings.Contains(r, style.Render(strings.TrimPrefix(plain, "    "))) || !closed(r) {
			t.Errorf("row %q is %q", plain, r)
		}
	}
	for _, r := range rows {
		if strings.Count(r, "\x1b[0m") > 1 {
			t.Errorf("row %q holds more than one style", r)
		}
	}
	// At 40×24 the TUI is in plain mode: the same rows hold no style.
	b := atSize(chatApp(t), 40, 24)
	b.terminalCapabilities.Color = true
	diffEntry(b, "f.txt", "-- gone\nkeep\n", "keep\n++ new", "applied", "")
	goTab(t, b, tabChanges)
	if v := strings.Join(b.changesRows(), "\n"); strings.Contains(v, "\x1b") {
		t.Errorf("a style at 40x24: %q", v)
	}
	// With colour off at 80×24 the rows hold no style either.
	c := atSize(chatApp(t), 80, 24)
	c.terminalCapabilities.Color = false
	diffEntry(c, "f.txt", "-- gone\nkeep\n", "keep\n++ new", "applied", "")
	goTab(t, c, tabChanges)
	if v := strings.Join(c.changesRows(), "\n"); strings.Contains(v, "\x1b") {
		t.Errorf("a style with colour off: %q", v)
	}
}

// A diff not yet loaded, failed, or binary stands in as its own row, at both
// sizes.
func TestChangesListDiffPlaceholders(t *testing.T) {
	for _, sz := range listSizes {
		a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		cs := diffEntry(a, "f.txt", "a\n", "b\n", "appliable", "")
		p := cs.Paths[0]
		goTab(t, a, tabChanges)
		a.content = NewContentCache()
		a.content.Store("input:t1", "x", nil)
		if v := strings.Join(unwrapRows(changesPlainRows(a)), "\n"); !strings.Contains(v, "    (diff loading…)") {
			t.Errorf("%dx%d: no loading row:\n%s", sz.w, sz.h, v)
		}
		a.content.Store(*p.BaseRef, "", fmt.Errorf("gone"))
		a.content.Store(p.NewRef, "b\n", nil)
		if v := strings.Join(unwrapRows(changesPlainRows(a)), "\n"); !strings.Contains(v, "    (diff unavailable: gone)") {
			t.Errorf("%dx%d: no unavailable row:\n%s", sz.w, sz.h, v)
		}
		a.content.Store(*p.BaseRef, "a\x00\n", nil)
		if v := strings.Join(unwrapRows(changesPlainRows(a)), "\n"); !strings.Contains(v, "    binary content, not shown: base ") {
			t.Errorf("%dx%d: no binary row:\n%s", sz.w, sz.h, v)
		}
	}
}

// contentEngine answers hello and content requests, recording each ref asked.
type contentEngine struct {
	mu   sync.Mutex
	refs []string
}

func (e *contentEngine) asked() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.refs...)
}

func (e *contentEngine) serve(t *testing.T, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r, w := wire.NewReader(conn), wire.NewWriter(conn)
	for {
		f, err := r.Read()
		if err != nil {
			return
		}
		var body any = struct{}{}
		switch f.Type {
		case wire.RequestHello:
			body = wire.HelloReply{Protocol: wire.ProtocolVersion, State: "running"}
		case wire.RequestContent:
			var req wire.ContentRequest
			_ = json.Unmarshal(f.Body, &req)
			e.mu.Lock()
			e.refs = append(e.refs, req.Ref)
			e.mu.Unlock()
			body = wire.ContentReply{Ref: req.Ref, Data: wire.EncodePage([]byte("data")), Total: 4, SHA256: sum("data")}
		}
		out, err := wire.NewReply(f.ID, body)
		if err != nil {
			return
		}
		if err := w.Write(out); err != nil {
			return
		}
	}
}

func dialContentEngine(t *testing.T, e *contentEngine) *client.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "ce")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go e.serve(t, conn)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := client.Dial(ctx, filepath.Join(dir, "s"), "test", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// Every entry's input is requested once, however many updates follow; a change
// set's contents are requested only when its entry is expanded or the apply
// form opens on it; the on-screen turn's change set is not requested.
func TestChangesListBoundsContentFetches(t *testing.T) {
	for _, sz := range listSizes {
		e := &contentEngine{}
		a := atSize(listApp(t, sz.w, sz.h), sz.w, sz.h)
		a.cl = dialContentEngine(t, e)
		const n = 30
		for i := 1; i <= n; i++ {
			id := fmt.Sprintf("t%03d", i)
			cs := listEntry(a, id, int64(i), "input", "appliable", "pending")
			delete(a.expanded, cs.ID)
		}
		a.content = NewContentCache() // no input has arrived
		a.state.CurrentTurn = fmt.Sprintf("t%03d", n)
		update := func() {
			_, cmd := a.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			runCmd(t, a, cmd)
		}
		update()
		update()
		update()
		inputs := map[string]int{}
		for _, r := range e.asked() {
			if !strings.HasPrefix(r, "input:") {
				t.Fatalf("%dx%d: a collapsed entry asked for %q", sz.w, sz.h, r)
			}
			inputs[r]++
		}
		if len(inputs) != n {
			t.Errorf("%dx%d: %d inputs asked for, want %d", sz.w, sz.h, len(inputs), n)
		}
		for r, c := range inputs {
			if c != 1 {
				t.Errorf("%dx%d: %s asked for %d times", sz.w, sz.h, r, c)
			}
		}
		before := len(e.asked())
		goTab(t, a, tabChanges)
		update()
		if len(e.asked()) != before {
			t.Errorf("%dx%d: showing the tab asked for %v", sz.w, sz.h, e.asked()[before:])
		}
		cs := a.state.Turns["t007"].ChangeSet
		runCmd(t, a, a.toggleExpanded(cs.ID))
		update()
		update()
		got := map[string]int{}
		for _, r := range e.asked()[before:] {
			got[r]++
		}
		for _, r := range changesRefs(cs) {
			if got[r] != 1 {
				t.Errorf("%dx%d: expanding asked for %s %d times, want 1 (%v)", sz.w, sz.h, r, got[r], got)
			}
		}
		if len(got) != len(changesRefs(cs)) {
			t.Errorf("%dx%d: expanding asked for %v, want only %v", sz.w, sz.h, got, changesRefs(cs))
		}
	}
}

// The apply form opened on a change set asks for its contents although its
// entry is collapsed.
func TestChangesListApplyFormFetchesItsChangeSet(t *testing.T) {
	e := &contentEngine{}
	a := atSize(listApp(t, 80, 24), 80, 24)
	a.cl = dialContentEngine(t, e)
	cs := listEntry(a, "t1", 1, "input", "appliable", "pending")
	a.content = NewContentCache()
	a.applyForm = &applyForm{turn: "t1", changeSet: cs.ID}
	_, cmd := a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	runCmd(t, a, cmd)
	got := e.asked()
	for _, r := range changesRefs(cs) {
		if !slices.Contains(got, r) {
			t.Errorf("the form did not ask for %s: %v", r, got)
		}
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
