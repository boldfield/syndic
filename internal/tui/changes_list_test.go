package tui

// The changes tab as a list (v6 addendum 3): section 6, "List and titles"
// (but for the selection's two sentences), "Rows and diffs" (but for the apply
// form's diffs) and "Bounds". Each line is tested through the App at 80×24 and
// 40×24; a line that names a width under 40 is tested on the row layout,
// since the App draws no tab that narrow.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// listSizes are the sizes section 6 names: 80×24 with colour on, and 40×24,
// where the TUI is in plain mode.
var listSizes = []struct{ w, h int }{{80, 24}, {40, 24}}

// listTurnID is a turn id of full length whose first eight characters are n,
// so that a description showing more than eight is caught.
func listTurnID(n int) string { return fmt.Sprintf("%08d-7c1e-4b5a-9d3f-0123456789ab", n) }

// listApp is an app of the size on an open conversation with no turns yet.
func listApp(t *testing.T, w, h int) *App {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.width, a.height = w, h
	a.openConversation("conv-a", nil)
	return a
}

// listChangeSet is a change set of one path per outcome, each path changing
// "old" to "new", its contents loaded.
func listChangeSet(a *App, id, state string, outcomes ...string) *wire.ChangeSetRecord {
	cs := &wire.ChangeSetRecord{ID: "cs-" + id, State: state, ChangesHash: sum("changes " + id), SnapshotHash: sum("snapshot " + id)}
	for i, o := range outcomes {
		base, body := fmt.Sprintf("old %s %d\n", id, i), fmt.Sprintf("new %s %d\n", id, i)
		p := wire.ChangeSetPathRecord{Path: fmt.Sprintf("p%d.txt", i+1), Op: "modify", Outcome: o,
			BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))),
			NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body))}
		a.content.Store(*p.BaseRef, base, nil)
		a.content.Store(p.NewRef, body, nil)
		cs.Paths = append(cs.Paths, p)
	}
	return cs
}

// addListTurn adds turn n of the open conversation with its input recorded and
// loaded, and its change set, if any. It returns the turn's id.
func addListTurn(a *App, n int, input string, cs *wire.ChangeSetRecord) string {
	id := listTurnID(n)
	addTurn(a, id, int64(n), "approved", "", "answer")
	ti := a.state.Turns[id]
	ti.InputRef = wire.ContentRef(sum("input " + id))
	ti.ChangeSet = cs
	a.state.Turns[id] = ti
	a.content.Store(ti.InputRef, input, nil)
	a.state.Scope.add(id)
	return id
}

// bodyRows is the tab's rows as the App draws them on screen, below the tab bar.
func bodyRows(a *App) []string {
	rows := viewRows(a)
	hs := a.layout()
	first := 1
	if hs.Rules > 0 {
		first++ // the rule under the tab bar
	}
	return rows[first : first+hs.Body]
}

// listRows is every row of the changes tab as the App draws it, read page by
// page from the top with pgdown. It also checks that the pages hold exactly
// the rows the tab lays out, so nothing was clipped at the terminal's edge.
func listRows(t *testing.T, a *App) []string {
	t.Helper()
	full := a.changesRows()
	a.Update(tea.KeyMsg{Type: tea.KeyHome})
	got := make([]string, len(full))
	seen := make([]bool, len(full))
	for {
		body := bodyRows(a)
		first := min(a.cScroll, max(len(full)-len(body), 0))
		for i, r := range body {
			if first+i < len(full) {
				got[first+i], seen[first+i] = r, true
			}
		}
		before := a.cScroll
		a.Update(tea.KeyMsg{Type: tea.KeyPgDown})
		if a.cScroll == before {
			break
		}
	}
	for i := range full {
		if !seen[i] {
			t.Fatalf("row %d was never on screen", i)
		}
		if got[i] != full[i] {
			t.Fatalf("row %d drawn as %q, laid out as %q", i, got[i], full[i])
		}
	}
	return got
}

// joinMarked joins the line that begins at rows[i] (after the indentation of
// four) with its continuation rows, each of which must begin "    ↳ ". It
// returns the line and the index of the row after it.
func joinMarked(t *testing.T, rows []string, i int) (string, int) {
	t.Helper()
	line, ok := strings.CutPrefix(rows[i], entryIndent)
	if !ok {
		t.Fatalf("row %q is not indented by four", rows[i])
	}
	i++
	for ; i < len(rows); i++ {
		rest, ok := strings.CutPrefix(rows[i], entryIndent+entryMarkRows)
		if !ok {
			break
		}
		line += rest
	}
	return line, i
}

// rowStarting is the index of the first row that begins with prefix.
func rowStarting(t *testing.T, rows []string, prefix string) int {
	t.Helper()
	for i, r := range rows {
		if strings.HasPrefix(r, prefix) {
			return i
		}
	}
	t.Fatalf("no row begins %q:\n%s", prefix, strings.Join(rows, "\n"))
	return -1
}

func TestChangesListThreeEntriesNewestFirstCollapsed(t *testing.T) {
	for _, sz := range listSizes {
		a := listApp(t, sz.w, sz.h)
		addListTurn(a, 1, "first change\nmore", listChangeSet(a, "1", "appliable", "pending"))
		addListTurn(a, 2, "second change", listChangeSet(a, "2", "appliable", "pending"))
		addListTurn(a, 3, "only a question", nil)
		addListTurn(a, 4, "third change", listChangeSet(a, "4", "appliable", "pending"))
		// A turn of another conversation with a change set is known but not in scope.
		addTurn(a, "other-turn", 9, "approved", "", "answer")
		withChangeSet(a, "other-turn", listChangeSet(a, "other", "appliable", "pending"))

		want := []string{
			"→▸ third change",
			"    turn 00000004 · appliable · 1 path",
			"",
			" ▸ second change",
			"    turn 00000002 · appliable · 1 path",
			"",
			" ▸ first change",
			"    turn 00000001 · appliable · 1 path",
		}
		check := func(when string) {
			t.Helper()
			goTab(t, a, tabChanges)
			body := bodyRows(a)
			for i, w := range want {
				if body[i] != w {
					t.Errorf("%dx%d %s: row %d = %q, want %q", sz.w, sz.h, when, i, body[i], w)
				}
			}
			for i, r := range body[len(want):] {
				if r != "" {
					t.Errorf("%dx%d %s: row %d after the list = %q, want blank", sz.w, sz.h, when, len(want)+i, r)
				}
			}
		}
		check("newest on screen")

		// A turn without a change set on screen: the tab stays and lists the others.
		addListTurn(a, 5, "a later question", nil)
		a.state.CurrentTurn = listTurnID(5)
		a.Update(tickMsg{})
		if !strings.Contains(a.tabBar(), "changes") {
			t.Fatalf("%dx%d: no changes tab with a turn without a change set on screen", sz.w, sz.h)
		}
		check("a turn without a change set on screen")

		// With no change set in scope there is no changes tab, and another
		// conversation's change set does not make one.
		b := listApp(t, sz.w, sz.h)
		addListTurn(b, 1, "only a question", nil)
		if strings.Contains(b.tabBar(), "changes") {
			t.Errorf("%dx%d: a changes tab with no change set in scope: %q", sz.w, sz.h, b.tabBar())
		}
		addTurn(b, "other-turn", 9, "approved", "", "answer")
		withChangeSet(b, "other-turn", listChangeSet(b, "other", "appliable", "pending"))
		b.state.CurrentTurn = "other-turn"
		if strings.Contains(b.tabBar(), "changes") {
			t.Errorf("%dx%d: another conversation's change set made a changes tab: %q", sz.w, sz.h, b.tabBar())
		}
	}
}

func TestChangesListTitles(t *testing.T) {
	for _, sz := range listSizes {
		w := sz.w
		long := strings.Repeat("abcdefghij", 20)
		straddle := strings.Repeat("a", w-6) + "\x1bzzzzzz"
		cases := []struct {
			name  string
			input *string // nil: the record has no input reference
			err   error   // the fetch of the input failed
			ready bool
			want  string
		}{
			{"longer than the width", ptr(long + "\nsecond line"), nil, true, "→▸ " + long[:w-4] + "…"},
			{"a unit straddling the cut", ptr(straddle), nil, true, "→▸ " + strings.Repeat("a", w-6) + "…"},
			{"spaces at both ends", ptr("   padded title   \nsecond line"), nil, true, "→▸ padded title"},
			{"first line only spaces", ptr("     \nsecond line"), nil, true, "→▸ (no text)"},
			{"loading", ptr("never shown"), nil, false, "→▸ (input loading…)"},
			{"failed", ptr(""), errors.New("gone"), true, "→▸ (input unavailable)"},
			{"no reference", nil, nil, true, "→▸ (input not recorded)"},
			{"escape and override", ptr("fix \x1b[31mred\u202e end"), nil, true, `→▸ fix \x1b[31mred\u202e end`},
		}
		for _, c := range cases {
			a := listApp(t, w, sz.h)
			id := addListTurn(a, 1, "", listChangeSet(a, "1", "appliable", "pending"))
			ti := a.state.Turns[id]
			switch {
			case c.input == nil:
				ti.InputRef = ""
			case !c.ready:
				ti.InputRef = wire.ContentRef(sum("not loaded"))
			default:
				a.content.Store(ti.InputRef, *c.input, c.err)
			}
			a.state.Turns[id] = ti
			goTab(t, a, tabChanges)
			body := bodyRows(a)
			if body[0] != c.want {
				t.Errorf("%dx%d %s: title line %q, want %q", w, sz.h, c.name, body[0], c.want)
			}
			if ansi.StringWidth(body[0]) > w {
				t.Errorf("%dx%d %s: title line %d wide", w, sz.h, c.name, ansi.StringWidth(body[0]))
			}
			// The title line is one row: the description follows it.
			if !strings.HasPrefix(body[1], "    turn 00000001 · ") {
				t.Errorf("%dx%d %s: the row after the title is %q", w, sz.h, c.name, body[1])
			}
		}
		// The cut title ends in … in the last column.
		a := listApp(t, w, sz.h)
		addListTurn(a, 1, long, listChangeSet(a, "1", "appliable", "pending"))
		goTab(t, a, tabChanges)
		if row := bodyRows(a)[0]; ansi.StringWidth(row) != w || !strings.HasSuffix(row, "…") {
			t.Errorf("%dx%d: the cut title %q does not end in … in column %d", w, sz.h, row, w-1)
		}
	}
}

func TestChangesListDescriptions(t *testing.T) {
	cases := []struct {
		state     string
		turnState string
		outcomes  []string
		want      string
		paths     []string // expanded: each path's line
	}{
		{"appliable", "approved", []string{"pending", "pending"}, "turn 00000001 · appliable · 2 paths", nil},
		{"applied", "approved", []string{"applied"}, "turn 00000001 · applied · 1 path · 1 of 1 applied", nil},
		{"partial", "approved", []string{"applied", "pending", "pending"}, "turn 00000001 · partial · 3 paths · 1 of 3 applied", nil},
		{"conflict", "approved", []string{"applied", "conflict"}, "turn 00000001 · conflict · 2 paths · 1 of 2 applied", nil},
		{"discarded", "approved", []string{"applied", "pending"}, "turn 00000001 · discarded · 2 paths · 1 of 2 applied",
			[]string{"p1.txt (modify): applied", "p2.txt (modify): not applied"}},
		{"discarded", "approved", []string{"pending", "pending"}, "turn 00000001 · discarded · 2 paths", nil},
		{"applied", "overridden", []string{"applied"}, "turn 00000001 · applied · 1 path · 1 of 1 applied · applied under human override", nil},
	}
	for _, sz := range listSizes {
		for _, c := range cases {
			a := listApp(t, sz.w, sz.h)
			id := addListTurn(a, 1, "the change", listChangeSet(a, "1", c.state, c.outcomes...))
			ti := a.state.Turns[id]
			ti.State = c.turnState
			a.state.Turns[id] = ti
			if c.paths != nil {
				a.setEntryExpanded(id, true)
			}
			goTab(t, a, tabChanges)
			rows := listRows(t, a)
			got, _ := joinMarked(t, rows, 1)
			if got != c.want {
				t.Errorf("%dx%d %s: description %q, want %q", sz.w, sz.h, c.state, got, c.want)
			}
			for _, p := range c.paths {
				if line, _ := joinMarked(t, rows, rowStarting(t, rows, entryIndent+p[:6])); line != p {
					t.Errorf("%dx%d %s: path line %q, want %q", sz.w, sz.h, c.state, line, p)
				}
			}
		}
	}
}

// diffApp is an app on the changes tab with one expanded entry whose one path
// f.txt changes base to body.
func diffApp(t *testing.T, w, h int, path, base, body string) (*App, string) {
	t.Helper()
	a := listApp(t, w, h)
	p := wire.ChangeSetPathRecord{Path: path, Op: "modify", Outcome: "pending",
		BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))),
		NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body))}
	a.content.Store(*p.BaseRef, base, nil)
	a.content.Store(p.NewRef, body, nil)
	cs := &wire.ChangeSetRecord{ID: "cs-1", State: "appliable", ChangesHash: sum("c"), SnapshotHash: sum("s"), Paths: []wire.ChangeSetPathRecord{p}}
	id := addListTurn(a, 1, "the change", cs)
	a.setEntryExpanded(id, true)
	goTab(t, a, tabChanges)
	return a, id
}

// noRowWider fails for a row wider than w.
func noRowWider(t *testing.T, rows []string, w int) {
	t.Helper()
	for _, r := range rows {
		if ansi.StringWidth(r) > w {
			t.Errorf("row %q is %d wide, more than %d", r, ansi.StringWidth(r), w)
		}
	}
}

func TestChangesListLongDiffLinesKeepEveryUnit(t *testing.T) {
	for _, sz := range listSizes {
		w := sz.w
		unit := func(c byte) string {
			var b strings.Builder
			for i := 0; b.Len() < 3*w; i++ {
				fmt.Fprintf(&b, "%c%d", c, i%10)
			}
			return b.String()
		}
		removed := unit('r')
		added := unit('a') + "   " // a line ending in three spaces keeps them
		context := unit('c')
		a, _ := diffApp(t, w, sz.h, "f.txt", removed+"\n"+context+"\n", added+"\n"+context+"\n")
		rows := listRows(t, a)
		noRowWider(t, rows, w)
		for _, c := range []struct{ lead, text string }{{"-", removed}, {"+", added}, {" ", context}} {
			i := rowStarting(t, rows, entryIndent+c.lead+c.text[:2])
			var got strings.Builder
			n := 0
			for ; i < len(rows) && strings.HasPrefix(rows[i], entryIndent+c.lead) && got.Len() < len(c.text); i++ {
				// Each continuation row begins with the line's first character,
				// then the unit that continues the line.
				rest := strings.TrimPrefix(rows[i], entryIndent+c.lead)
				if n > 0 && (rest == "" || !strings.HasPrefix(c.text[got.Len():], rest[:1])) {
					t.Errorf("%dx%d: row %q does not continue the %q line", w, sz.h, rows[i], c.lead)
				}
				got.WriteString(rest)
				n++
			}
			if n < 3 || got.String() != c.text {
				t.Errorf("%dx%d: %q line over %d rows reads %q, want %q", w, sz.h, c.lead, n, got.String(), c.text)
			}
		}
		if !strings.HasSuffix(added, "   ") || !strings.Contains(strings.Join(rows, "\n"), "   \n") {
			t.Errorf("%dx%d: the spaces ending the added line are gone", w, sz.h)
		}
	}
}

// markedPath is a path of 200 characters whose path line, laid out for width
// w, has continuation rows that begin with +, - and @@.
func markedPath(w int) string {
	p := []byte(strings.Repeat("abcdefghijklmnopqrstuvwxy/", 8)[:200])
	first, rest := w-len(entryIndent), w-len(entryIndent)-2
	for i, m := range []string{"+", "-", "@@"} {
		at := first + i*rest
		if at+len(m) <= len(p) {
			copy(p[at:], m)
		}
	}
	return string(p)
}

func TestChangesListLongPathWrapsWithMarks(t *testing.T) {
	for _, sz := range listSizes {
		w := sz.w
		path := markedPath(w)
		a, id := diffApp(t, w, sz.h, path, "old\n", "new\n")
		a.workDir = t.TempDir() // the path is not there: its base changed
		a.Update(a.checkBase(id)())
		rows := listRows(t, a)
		noRowWider(t, rows, w)
		for _, want := range []string{
			path + " (modify): pending",
			"--- a/" + path,
			"+++ b/" + path,
			"base check: base changed: " + path,
		} {
			line, _ := joinMarked(t, rows, rowStarting(t, rows, entryIndent+want[:min(len(want), 12)]))
			if line != want {
				t.Errorf("%dx%d: line %q, want %q", w, sz.h, line, want)
			}
		}
		// Every continuation row is marked, whatever its text begins with.
		var starts []string
		for _, r := range rows {
			if rest, ok := strings.CutPrefix(r, entryIndent+entryMarkRows); ok {
				starts = append(starts, rest)
			}
		}
		for _, lead := range []string{"+", "-", "@@"} {
			found := false
			for _, s := range starts {
				found = found || strings.HasPrefix(s, lead)
			}
			if !found && (lead != "@@" || w == 40) {
				t.Errorf("%dx%d: no continuation row begins %q:\n%s", w, sz.h, lead, strings.Join(rows, "\n"))
			}
		}
	}
	// A hunk header too long for the row wraps the same way; it is laid out
	// for 12 columns, where the App draws no tab.
	a, id := diffApp(t, 80, 24, "f.txt", "old\n", "new\n")
	in := a.changesIn(id)
	in.width = 12
	rows := changesListLines(a.state, []changeEntry{{turn: id, expanded: true, in: in}})
	noRowWider(t, rows, 12)
	if line, _ := joinMarked(t, rows, rowStarting(t, rows, entryIndent+"@@")); line != "@@ -1 +1 @@" {
		t.Errorf("hunk header at 12 columns reads %q:\n%s", line, strings.Join(rows, "\n"))
	}
	if i := rowStarting(t, rows, entryIndent+"@@"); !strings.HasPrefix(rows[i+1], entryIndent+entryMarkRows) {
		t.Errorf("the hunk header's continuation row %q is not marked", rows[i+1])
	}
}

func TestChangesListNoNewlineMarker(t *testing.T) {
	const marker = `\ No newline at end of file`
	removed := strings.Repeat("b", 50)
	for _, sz := range listSizes {
		a, _ := diffApp(t, sz.w, sz.h, "f.txt", "a\n"+removed, "a\nc")
		rows := listRows(t, a)
		// The marker is drawn directly under the last row of the line it describes.
		i := rowStarting(t, rows, entryIndent+"-b")
		for i+1 < len(rows) && strings.HasPrefix(rows[i+1], entryIndent+"-b") {
			i++
		}
		if rows[i+1] != entryIndent+marker {
			t.Errorf("%dx%d: row under the removed line %q, want the marker", sz.w, sz.h, rows[i+1])
		}
		if rows[i+2] != entryIndent+"+c" || rows[i+3] != entryIndent+marker {
			t.Errorf("%dx%d: rows after the marker %q, %q", sz.w, sz.h, rows[i+2], rows[i+3])
		}
	}
	// Dim at 80×24 with colour on.
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	a, id := diffApp(t, 80, 24, "f.txt", "a\nb", "a\nc")
	lipgloss.SetColorProfile(termenv.TrueColor)
	if v := a.View(); !strings.Contains(v, entryIndent+diffDimStyle.Render(marker)+"\n") {
		t.Errorf("the marker is not dim:\n%q", v)
	}
	// Laid out for 12 columns, its continuation rows begin ↳.
	in := a.changesIn(id)
	in.width, in.colour = 12, false
	rows := changesListLines(a.state, []changeEntry{{turn: id, expanded: true, in: in}})
	noRowWider(t, rows, 12)
	i := rowStarting(t, rows, entryIndent+`\ No`)
	if line, next := joinMarked(t, rows, i); line != marker || next-i < 3 {
		t.Errorf("marker at 12 columns reads %q over %d rows:\n%s", line, next-i, strings.Join(rows, "\n"))
	}
	if rows[i-1] != entryIndent+"-b" {
		t.Errorf("at 12 columns the marker is not under its line: %q", rows[i-1])
	}
}

func TestChangesListStyles(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	base, body := "keep\n-- not a header\nend", "keep\n++ not a header\nend"
	a, _ := diffApp(t, 80, 24, "f.txt", base, body)
	lipgloss.SetColorProfile(termenv.TrueColor) // listApp set the ASCII profile
	if !a.terminalCapabilities.Color || a.plainMode() {
		t.Fatal("80x24 is not in colour")
	}
	rows := listRows(t, a)
	plain := func(s string) string { return s }
	dim := func(s string) string { return diffDimStyle.Render(s) }
	add := func(s string) string { return diffAddStyle.Render(s) }
	remove := func(s string) string { return diffRemoveStyle.Render(s) }
	want := []struct {
		text  string
		style func(string) string
	}{
		{"--- a/f.txt", dim},
		{"+++ b/f.txt", dim},
		{"@@ -1,3 +1,3 @@", dim},
		{" keep", plain},
		{"--- not a header", remove},
		{"+++ not a header", add},
		{" end", plain},
		{`\ No newline at end of file`, dim},
	}
	i := rowStarting(t, rows, entryIndent+diffDimStyle.Render("--- a/f.txt"))
	for j, w := range want {
		if got, exp := rows[i+j], entryIndent+w.style(w.text); got != exp {
			t.Errorf("row %d = %q, want %q", j, got, exp)
		}
		if w.style(w.text) != w.text && !strings.HasSuffix(rows[i+j], "\x1b[0m") {
			t.Errorf("row %q is not ended at the row's end", rows[i+j])
		}
	}
	if !strings.HasPrefix(rows[0], selectionStyle.Render("→▾ the change")) {
		t.Errorf("the selected title line is not in the selection style: %q", rows[0])
	}

	// With colour off, with TERM=dumb and at 40×24 the same rows hold no escape.
	for _, off := range []string{"colour", "dumb", "40x24"} {
		b, _ := diffApp(t, 80, 24, "f.txt", base, body)
		lipgloss.SetColorProfile(termenv.TrueColor)
		switch off {
		case "colour":
			b.terminalCapabilities.Color = false
		case "dumb":
			t.Setenv("TERM", "dumb")
			t.Setenv("NO_COLOR", "")
			b.terminalCapabilities = DetectTerminalCapabilities()
		case "40x24":
			b.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
		}
		got := listRows(t, b)
		for _, r := range got {
			if strings.Contains(r, "\x1b") {
				t.Errorf("%s: escape in %q", off, r)
			}
		}
		k := rowStarting(t, got, entryIndent+"--- a/f.txt")
		for j, w := range want {
			if got[k+j] != entryIndent+w.text {
				t.Errorf("%s: row %d = %q, want %q", off, j, got[k+j], entryIndent+w.text)
			}
		}
	}
}

// hostileUnits holds an escape sequence, a carriage return and a bidirectional override.
const hostileUnits = "\x1b[2J\r\u202e"

// replacementsWhole fails for a row that holds a raw control or splits a
// visible replacement, and for a row that draws anything but spaces, →, ▸ and
// ▾ in columns 0 to 2.
func replacementsWhole(t *testing.T, rows []string, w int) {
	t.Helper()
	for _, r := range rows {
		for _, bad := range []string{"\x1b", "\r", "\u202e"} {
			if strings.Contains(r, bad) {
				t.Errorf("row %q holds %q", r, bad)
			}
		}
		for _, part := range []struct {
			mark string
			n    int
		}{{`\x`, 2}, {`\u`, 4}} {
			for i := strings.Index(r, part.mark); i >= 0; {
				hex := r[i+2:]
				if len(hex) < part.n || strings.Trim(hex[:part.n], "0123456789abcdef") != "" {
					t.Errorf("row %q splits a replacement", r)
				}
				next := strings.Index(r[i+2:], part.mark)
				if next < 0 {
					break
				}
				i += 2 + next
			}
		}
		if strings.HasPrefix(strings.TrimPrefix(r, entryIndent+entryMarkRows), "1b") || strings.HasPrefix(strings.TrimPrefix(r, entryIndent+entryMarkRows), "202e") {
			t.Errorf("row %q begins inside a replacement", r)
		}
		col := 0
		for _, c := range r {
			if col > 2 {
				break
			}
			if c != ' ' && c != '→' && c != '▸' && c != '▾' {
				t.Errorf("row %q draws %q in column %d", r, c, col)
			}
			col++
		}
		if w > 0 && ansi.StringWidth(r) > w {
			t.Errorf("row %q is wider than %d", r, w)
		}
	}
}

func TestChangesListUnsafeTextIsDrawnWhole(t *testing.T) {
	path := "p" + hostileUnits + ".txt"
	title := "t" + hostileUnits + "x"
	base, body := "a\n", "a\nd"+hostileUnits+"z\n"
	want := []string{`\x1b`, `\x0d`, `\u202e`}
	for _, sz := range listSizes {
		a, _ := diffApp(t, sz.w, sz.h, path, base, body)
		ti := a.state.Turns[listTurnID(1)]
		a.content.Store(ti.InputRef, title, nil)
		rows := listRows(t, a)
		replacementsWhole(t, rows, sz.w)
		if rows[0] != `→▾ t\x1b[2J\x0d\u202ex` {
			t.Errorf("%dx%d: title line %q", sz.w, sz.h, rows[0])
		}
		if line, _ := joinMarked(t, rows, rowStarting(t, rows, entryIndent+"p")); line != `p\x1b[2J\x0d\u202e.txt (modify): pending` {
			t.Errorf("%dx%d: path line %q", sz.w, sz.h, line)
		}
		if i := rowStarting(t, rows, entryIndent+"+d"); rows[i] != entryIndent+`+d\x1b[2J\x0d\u202ez` {
			t.Errorf("%dx%d: added line %q", sz.w, sz.h, rows[i])
		}
	}
	// Laid out for 12 columns: each replacement whole, on rows no wider than 12.
	a, id := diffApp(t, 80, 24, path, base, body)
	a.content.Store(a.state.Turns[id].InputRef, title, nil)
	in := a.changesIn(id)
	in.width, in.colour = 12, false
	rows := changesListLines(a.state, []changeEntry{{turn: id, selected: true, expanded: true, in: in}})
	replacementsWhole(t, rows, 12)
	// The title is cut at nine cells: the carriage return's replacement would
	// straddle the cut, so it is dropped whole.
	if rows[0] != `→▾ t\x1b[2J…` {
		t.Errorf("title at 12 columns: %q", rows[0])
	}
	pathLine, _ := joinMarked(t, rows, rowStarting(t, rows, entryIndent+"p"))
	if pathLine != `p\x1b[2J\x0d\u202e.txt (modify): pending` {
		t.Errorf("path line at 12 columns reads %q", pathLine)
	}
	var added string
	for _, r := range rows {
		if rest, ok := strings.CutPrefix(r, entryIndent+"+"); ok && !strings.HasPrefix(rest, "++") {
			added += rest
		}
	}
	for _, rep := range want {
		if !strings.Contains(added, rep) || !strings.Contains(pathLine, rep) {
			t.Errorf("at 12 columns %s is not drawn whole in the path %q and the diff line %q", rep, pathLine, added)
		}
	}
}

func TestChangesListDiffNotShownRows(t *testing.T) {
	for _, sz := range listSizes {
		// A just-expanded entry whose contents have not arrived.
		a := listApp(t, sz.w, sz.h)
		cs := listChangeSet(a, "1", "appliable", "pending")
		p := cs.Paths[0]
		a.content = NewContentCache()
		id := addListTurn(a, 1, "the change", cs)
		goTab(t, a, tabChanges)
		a.setEntryExpanded(id, true)
		rows := listRows(t, a)
		i := rowStarting(t, rows, entryIndent+"p1.txt (modify): pending")
		if rows[i+1] != entryIndent+"(diff loading…)" {
			t.Errorf("%dx%d: under the path %q, want (diff loading…)", sz.w, sz.h, rows[i+1])
		}
		a.Update(contentMsg{ref: *p.BaseRef, data: "old 1 0\n"})
		a.Update(contentMsg{ref: p.NewRef, data: "new 1 0\n"})
		rows = listRows(t, a)
		if i := rowStarting(t, rows, entryIndent+"p1.txt (modify): pending"); rows[i+1] != entryIndent+"--- a/p1.txt" {
			t.Errorf("%dx%d: the diff did not replace the loading row: %q", sz.w, sz.h, rows[i+1])
		}
		a.Update(contentMsg{ref: p.NewRef, err: errors.New("gone")})
		if v := strings.Join(listRows(t, a), "\n"); !strings.Contains(v, entryIndent+"(diff unavailable: gone)") {
			t.Errorf("%dx%d: an unavailable content is not shown:\n%s", sz.w, sz.h, v)
		}
		a.Update(contentMsg{ref: p.NewRef, data: "bin\x00ary"})
		if v := strings.Join(listRows(t, a), "\n"); !strings.Contains(v, entryIndent+"binary content, not shown: base") {
			t.Errorf("%dx%d: a binary path is not marked:\n%s", sz.w, sz.h, v)
		}
	}
	// For an unavailable and a binary content the apply form refuses apply, as built.
	for _, c := range []struct {
		name string
		data string
		err  error
	}{{"unavailable", "", errors.New("gone")}, {"binary", "bin\x00ary", nil}} {
		for _, sz := range listSizes {
			a, _ := applyRig(t, &applyEngine{})
			a.width, a.height = sz.w, sz.h
			a.terminalCapabilities.Color = false
			a.content.Store(a.state.Turns["t1"].ChangeSet.Paths[0].NewRef, c.data, c.err)
			openApply(t, a)
			if v := flat(a.View()); !strings.Contains(v, "Apply is not available: the diff is not fully shown") {
				t.Errorf("%s %dx%d: the form does not refuse apply:\n%s", c.name, sz.w, sz.h, a.View())
			}
		}
	}
}

// contentEngine is a fake engine that answers hello and every content request
// with the bytes of the ref's name, recording each content request.
type contentEngine struct {
	mu   sync.Mutex
	refs []string
}

func (e *contentEngine) requested() map[string]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]int{}
	for _, r := range e.refs {
		out[r]++
	}
	return out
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
			body = wire.HelloReply{Protocol: wire.ProtocolVersion, Features: []string{wire.FeatureTurns}, State: "running"}
		case wire.RequestContent:
			var req wire.ContentRequest
			_ = json.Unmarshal(f.Body, &req)
			e.mu.Lock()
			e.refs = append(e.refs, req.Ref)
			e.mu.Unlock()
			data := []byte("content of " + req.Ref)
			h := sha256.Sum256(data)
			body = wire.ContentReply{Ref: req.Ref, Data: wire.EncodePage(data), Total: int64(len(data)), SHA256: hex.EncodeToString(h[:])}
		}
		out, err := wire.NewReply(f.ID, body)
		if err != nil {
			t.Error(err)
			return
		}
		if err := w.Write(out); err != nil {
			return
		}
	}
}

func dialContentEngine(t *testing.T, e *contentEngine) *client.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "ch03")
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
	cl, err := client.Dial(t.Context(), filepath.Join(dir, "s"), "test", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// runFetches runs cmd, batches included, and feeds every content reply back to
// the app, running what that returns the same way. Any other message is
// dropped, and a command still running after a second (a tick) is left.
func runFetches(t *testing.T, a *App, cmd tea.Cmd) {
	t.Helper()
	msgs := make(chan tea.Msg, 4096)
	pending := 0
	start := func(c tea.Cmd) {
		if c == nil {
			return
		}
		pending++
		go func() { msgs <- c() }()
	}
	start(cmd)
	for pending > 0 {
		select {
		case m := <-msgs:
			pending--
			switch m := m.(type) {
			case tea.BatchMsg:
				for _, c := range m {
					start(c)
				}
			case contentMsg:
				_, next := a.Update(m)
				start(next)
			}
		case <-time.After(time.Second):
			return
		}
	}
}

func TestChangesListBounds(t *testing.T) {
	for _, sz := range listSizes {
		e := &contentEngine{}
		a := listApp(t, sz.w, sz.h)
		a.content = NewContentCache()
		a.cl = dialContentEngine(t, e)
		var contents []string
		ids := make([]string, 200)
		for n := range ids {
			cs := &wire.ChangeSetRecord{ID: fmt.Sprintf("cs-%d", n), State: "applied", ChangesHash: sum("c"), SnapshotHash: sum("s")}
			base, body := fmt.Sprintf("base %d\n", n), fmt.Sprintf("new %d\n", n)
			cs.Paths = []wire.ChangeSetPathRecord{{Path: "f.txt", Op: "modify", Outcome: "applied",
				BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))), NewSHA256: sum(body), NewRef: wire.ContentRef(sum(body))}}
			contents = append(contents, *cs.Paths[0].BaseRef, cs.Paths[0].NewRef)
			id := listTurnID(n + 1)
			addTurn(a, id, int64(n+1), "approved", "", "")
			ti := a.state.Turns[id]
			ti.InputRef, ti.ChangeSet = wire.ContentRef(sum("input "+id)), cs
			a.state.Turns[id] = ti
			a.state.Scope.add(id)
			ids[n] = id
		}
		// One of them is the turn on screen.
		a.state.CurrentTurn = ids[150]
		for _, msg := range []tea.Msg{tickMsg{}, tea.WindowSizeMsg{Width: sz.w, Height: sz.h}, tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeyTab}, tickMsg{}} {
			_, cmd := a.Update(msg)
			runFetches(t, a, cmd)
		}
		if a.tab != tabChanges {
			t.Fatalf("%dx%d: not on the changes tab", sz.w, sz.h)
		}
		got := e.requested()
		for _, ref := range contents {
			if got[ref] != 0 {
				t.Errorf("%dx%d: content %s of a collapsed entry was requested", sz.w, sz.h, ref)
			}
		}
		for _, id := range ids {
			if n := got[a.state.Turns[id].InputRef]; n != 1 {
				t.Errorf("%dx%d: the input of %s was requested %d times, want once", sz.w, sz.h, id, n)
			}
		}
		if len(got) != len(ids) {
			t.Errorf("%dx%d: %d refs requested, want only the %d inputs", sz.w, sz.h, len(got), len(ids))
		}

		// Expanding one requests only that one's contents.
		runFetches(t, a, a.setEntryExpanded(ids[7], true))
		for _, msg := range []tea.Msg{tickMsg{}, tickMsg{}} {
			_, cmd := a.Update(msg)
			runFetches(t, a, cmd)
		}
		got = e.requested()
		mine := map[string]bool{contents[14]: true, contents[15]: true}
		for _, ref := range contents {
			if want := map[bool]int{true: 1, false: 0}[mine[ref]]; got[ref] != want {
				t.Errorf("%dx%d: content %s requested %d times, want %d", sz.w, sz.h, ref, got[ref], want)
			}
		}
		for _, id := range ids {
			if n := got[a.state.Turns[id].InputRef]; n != 1 {
				t.Errorf("%dx%d: the input of %s was requested %d times after an expansion, want once", sz.w, sz.h, id, n)
			}
		}
		if v := strings.Join(listRows(t, a), "\n"); !strings.Contains(v, entryIndent+"+content of ") || !utf8.ValidString(v) {
			t.Errorf("%dx%d: the expanded entry does not draw its diff", sz.w, sz.h)
		}
	}
}

// listEffects are two effects of the tracker server: the first done with a
// result, the second failed.
func listEffects(args *wire.BoundedContent) []wire.EffectResult {
	return []wire.EffectResult{
		{EffectID: "ef1", Server: "tracker", Tool: "create_issue", State: "done", Arguments: args, Result: inline("created 12\nsee \x1b[31mthere")},
		{EffectID: "ef2", Server: "tracker", Tool: "close_issue", State: "failed", Arguments: inline(`{"id":7}`), Result: inline("boom")},
	}
}

// The effect set is listed under the change set (v9 delta, section 10), and a
// turn with effects and no change set is an entry too (OQ-16).
func TestChangesListEffectSets(t *testing.T) {
	for _, sz := range listSizes {
		a := listApp(t, sz.w, sz.h)
		a.state.Status.MCPServers = []wire.MCPServerStatus{{Name: "tracker", Transport: "http", URL: "https://tracker.example/mcp"}}
		both := addListTurn(a, 1, "change and file", listChangeSet(a, "1", "applied", "applied"))
		alone := addListTurn(a, 2, "file an issue", nil)
		for _, id := range []string{both, alone} {
			ti := a.state.Turns[id]
			ti.EffectsState, ti.Effects = "stopped", listEffects(inline(`{"title":"x"}`))
			a.state.Turns[id] = ti
		}
		goTab(t, a, tabChanges)
		rows := listRows(t, a)
		if rows[0] != "→▸ file an issue" {
			t.Errorf("%dx%d: the effect-only entry's title %q", sz.w, sz.h, rows[0])
		}
		if got, _ := joinMarked(t, rows, 1); got != "turn 00000002 · effects stopped · 2 effects" {
			t.Errorf("%dx%d: the effect-only entry's description %q", sz.w, sz.h, got)
		}
		if strings.Contains(strings.Join(rows, "\n"), "created 12") {
			t.Errorf("%dx%d: a collapsed entry draws its effects", sz.w, sz.h)
		}
		a.setEntryExpanded(both, true)
		a.setEntryExpanded(alone, true)
		rows = listRows(t, a)
		replacementsWhole(t, rows, sz.w)
		var lines []string
		for i := 0; i < len(rows); {
			if !strings.HasPrefix(rows[i], entryIndent) {
				lines = append(lines, rows[i])
				i++
				continue
			}
			var line string
			line, i = joinMarked(t, rows, i)
			lines = append(lines, line)
		}
		joined := strings.Join(lines, "\n")
		for _, want := range []string{
			"effects: stopped",
			"e1 tracker.create_issue: done",
			"  server: tracker · https://tracker.example/mcp\n  tool: create_issue",
			`    {"title":"x"}`,
			"    created 12\n    see \\x1b[31mthere",
			"e2 tracker.close_issue: failed",
			"  a reported failure does not show that nothing happened",
			"    boom",
		} {
			if strings.Count(joined, want) != 2 {
				t.Errorf("%dx%d: %q is not drawn under both entries:\n%s", sz.w, sz.h, want, joined)
			}
		}
		// Under the change set: its paths first, then the effect set.
		if i, j := strings.LastIndex(joined, "p1.txt (modify): applied"), strings.LastIndex(joined, "effects: stopped"); i < 0 || j < i {
			t.Errorf("%dx%d: the effect set is not under the change set:\n%s", sz.w, sz.h, joined)
		}
	}
}

// An expanded entry's effect arguments and results held by reference are
// requested, whichever turn is on screen; a collapsed entry's are not.
func TestChangesListFetchesEffectContentOfExpandedEntries(t *testing.T) {
	e := &contentEngine{}
	a := listApp(t, 80, 24)
	a.content = NewContentCache()
	a.cl = dialContentEngine(t, e)
	args := &wire.BoundedContent{Ref: wire.ContentRef(sum("big arguments")), SHA256: sum("big arguments"), ByteLen: 5000}
	older := addListTurn(a, 1, "file an issue", nil)
	ti := a.state.Turns[older]
	ti.EffectsState, ti.Effects = "applied", listEffects(args)
	a.state.Turns[older] = ti
	newer := addListTurn(a, 2, "the change", listChangeSet(a, "2", "appliable", "pending"))
	a.state.CurrentTurn = newer
	_, cmd := a.Update(tickMsg{})
	runFetches(t, a, cmd)
	if n := e.requested()[args.Ref]; n != 0 {
		t.Fatalf("a collapsed entry's effect arguments were requested %d times", n)
	}
	runFetches(t, a, a.setEntryExpanded(older, true))
	if n := e.requested()[args.Ref]; n != 1 {
		t.Fatalf("the expanded entry's effect arguments were requested %d times, want once", n)
	}
	goTab(t, a, tabChanges)
	if v := strings.Join(listRows(t, a), "\n"); !strings.Contains(v, "content of "+args.Ref[:20]) || strings.Contains(v, "(loading…)") {
		t.Errorf("the arguments are not drawn:\n%s", v)
	}
}
