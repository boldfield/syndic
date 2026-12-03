package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// wrapChangeSet is an app on the changes tab whose one path changes base to body.
func wrapChangeSet(t *testing.T, width, height int, base, body string) *App {
	t.Helper()
	a := chatApp(t)
	a.width, a.height = width, height
	addTurn(a, "t1", 1, "approved", "q", "answer")
	approveBy(a, "t1", "rev")
	p := wire.ChangeSetPathRecord{Path: "f.txt", Op: "modify", NewSHA256: sum(body), NewLen: int64(len(body)),
		NewRef: wire.ContentRef(sum(body)), BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))), Outcome: "pending"}
	a.content.Store(p.NewRef, body, nil)
	a.content.Store(*p.BaseRef, base, nil)
	cs := &wire.ChangeSetRecord{ID: "cs1", State: "appliable", ChangesHash: sum("c"), SnapshotHash: sum("s"), Paths: []wire.ChangeSetPathRecord{p}}
	withChangeSet(a, "t1", cs)
	a.openConversation("conv-1", []string{"t1"})
	a.setEntryExpanded("t1", true)
	goTab(t, a, tabChanges)
	return a
}

func TestChangesTabWrapsLongDiffLines(t *testing.T) {
	asciiProfile(t)
	for _, w := range []int{80, 40} {
		removed := strings.Repeat("abcdefghi ", w*3/10)
		added := strings.Repeat("jklmnopqr ", w*3/10)
		a := wrapChangeSet(t, w, 60, "keep\n"+removed+"\n", "keep\n"+added+"\n")
		var rows []string
		for _, l := range chatView(a) {
			if ansi.StringWidth(l) > w {
				t.Errorf("width %d: row %q is %d wide", w, l, ansi.StringWidth(l))
			}
			rows = append(rows, l)
		}
		for _, c := range []struct{ lead, text string }{{"-", removed}, {"+", added}} {
			var got strings.Builder
			n := 0
			for _, r := range rows {
				// A diff row is indented by four, as every row of an entry is.
				r, ok := strings.CutPrefix(r, entryIndent)
				if ok && strings.HasPrefix(r, c.lead) && !strings.HasPrefix(r, c.lead+c.lead) {
					got.WriteString(r[1:])
					n++
				}
			}
			if n < 3 || got.String() != c.text {
				t.Errorf("width %d: %q rows %d, joined %q, want %q", w, c.lead, n, got.String(), c.text)
			}
		}
	}
}

// viewRows is the rows of the rendered App.
func viewRows(a *App) []string { return strings.Split(a.View(), "\n") }

func TestChangesTabColoursAddedAndRemovedRows(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	removed, added := strings.Repeat("r", 250), "++ not a header "+strings.Repeat("a", 250)
	a := wrapChangeSet(t, 80, 60, "keep\n"+removed+"\n", "keep\n"+added+"\n")
	a.terminalCapabilities.Color = true
	var nAdd, nRem int
	for _, l := range viewRows(a) {
		plain := strings.TrimPrefix(strings.TrimRight(ansi.Strip(l), " "), entryIndent)
		switch {
		case plain == "--- a/f.txt" || plain == "+++ b/f.txt" || strings.HasPrefix(plain, "@@"):
			if !strings.Contains(l, diffDimStyle.Render(plain)) {
				t.Errorf("header row %q is not dim", l)
			}
		case strings.HasPrefix(plain, "+"):
			nAdd++
			if !strings.Contains(l, diffAddStyle.Render(plain)) || !strings.Contains(l, "\x1b[0m") {
				t.Errorf("added row %q is not the diff add style, closed", l)
			}
		case strings.HasPrefix(plain, "-"):
			nRem++
			if !strings.Contains(l, diffRemoveStyle.Render(plain)) || !strings.Contains(l, "\x1b[0m") {
				t.Errorf("removed row %q is not the diff remove style, closed", l)
			}
		}
	}
	if nAdd < 3 || nRem < 3 {
		t.Errorf("added rows %d, removed rows %d", nAdd, nRem)
	}
	if !strings.Contains(ansi.Strip(a.View()), "+++ not a header") {
		t.Error("the added line \"++ not a header\" is missing")
	}
	// The added line starting "++ " is an added line, never a header.
	if got := diffRows(diffLine{diffAddKind, "+++ not a header"}, a.changesIn("t1")); got[0] != diffAddStyle.Render("+++ not a header") {
		t.Errorf("added line drawn as %q", got[0])
	}
}

func TestChangesTabHasNoEscapeWithColourOffOrTermDumb(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	removed, added := strings.Repeat("r", 250), strings.Repeat("a", 250)
	for _, off := range []string{"colour", "dumb"} {
		a := wrapChangeSet(t, 80, 60, "keep\n"+removed+"\n", "keep\n"+added+"\n")
		if off == "colour" {
			a.terminalCapabilities.Color = false
		} else {
			t.Setenv("TERM", "dumb")
			t.Setenv("NO_COLOR", "")
			a.terminalCapabilities = DetectTerminalCapabilities()
		}
		if a.terminalCapabilities.Color {
			t.Fatalf("%s: colour is still on", off)
		}
		for _, l := range viewRows(a) {
			if strings.Contains(l, "\x1b") && !strings.HasPrefix(l, "┃") {
				t.Errorf("%s: escape in %q", off, l)
			}
		}
		if !strings.Contains(a.View(), "\n    -rrrr") || !strings.Contains(a.View(), "\n    +aaaa") {
			t.Errorf("%s: diff rows are gone:\n%s", off, a.View())
		}
	}
}

func TestChangesTabWrapsUnsafeBytesWhole(t *testing.T) {
	asciiProfile(t)
	body := "x\x1b[31m\ry\u202ez" + strings.Repeat("k", 30) + "\x1b\r\u202e\n"
	a := wrapChangeSet(t, 40, 60, "x\n", body)
	rows := viewRows(a)
	if narrow := a.changesIn("t1"); true {
		// The App draws nothing under 40 columns; the rows are checked at 20.
		narrow.width = 20
		rows = append(rows, changesListLines(a.state, []changeEntry{{turn: "t1", expanded: true, in: narrow}})...)
	}
	for i, l := range rows {
		rows[i] = strings.TrimPrefix(l, entryIndent)
	}
	v := strings.Join(rows, "\n")
	for _, bad := range []string{"\x1b", "\r", "\u202e"} {
		if strings.Contains(v, bad) {
			t.Errorf("view holds %q", bad)
		}
	}
	for _, rep := range []string{`\x1b`, `\x0d`, `\u202e`} {
		if !strings.Contains(v, rep) {
			t.Errorf("view lacks %s:\n%s", rep, v)
		}
	}
	// No replacement is split across rows: no row ends or starts inside one.
	for _, l := range rows {
		for _, part := range []string{`\x`, `\u`} {
			if i := strings.LastIndex(l, part); i >= 0 && len(strings.TrimRight(l[i:], " ")) < 4 {
				t.Errorf("row %q cuts a replacement", l)
			}
		}
		if strings.HasPrefix(l, "+") && (strings.HasPrefix(l[1:], "202e") || strings.HasPrefix(l[1:], "x1b") || strings.HasPrefix(l[1:], "x0d")) {
			t.Errorf("row %q begins inside a replacement", l)
		}
	}
	var joined string
	for _, l := range rows {
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			joined += strings.TrimRight(l[1:], " ")
		}
	}
	if want := `x\x1b[31m\x0dy\u202ez`; !strings.HasPrefix(joined, want) {
		t.Errorf("joined rows %q, want prefix %q", joined, want)
	}
}

func TestChangesTabScrollsWrappedRows(t *testing.T) {
	asciiProfile(t)
	long := strings.Repeat("0123456789", 20)
	a := wrapChangeSet(t, 80, 24, "a\n", "a\n"+strings.Repeat(long+"\n", 12))
	total := len(a.changesRows())
	if total <= a.bodyHeight() {
		t.Fatal("content does not exceed the tab")
	}
	a.Update(tea.KeyMsg{Type: tea.KeyHome})
	if bar := chatView(a)[0]; !strings.HasSuffix(bar, " 0%") {
		t.Errorf("top: %q", bar)
	}
	seen := map[string]bool{}
	for i := 0; i < total; i++ {
		for _, l := range chatView(a)[1 : 1+a.bodyHeight()] {
			seen[l] = true
		}
		// down selects an entry and no longer scrolls (v6 addendum 3, S3): pgdown pages.
		a.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	}
	for _, r := range a.changesRows() {
		if r != "" && !seen[r] {
			t.Errorf("row %q was never on screen", r)
		}
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEnd})
	if bar := chatView(a)[0]; !strings.HasSuffix(bar, " 100%") {
		t.Errorf("bottom: %q", bar)
	}
	// Narrowing and widening keep the view within the content.
	for _, w := range []int{40, 120, 80} {
		a.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		if v := a.View(); !strings.Contains(v, "0123456789") {
			t.Errorf("width %d: view left the content:\n%s", w, v)
		}
		a.scrollChanges(0)
		if max := max(len(a.changesRows())-a.bodyHeight(), 0); a.cScroll > max {
			t.Errorf("width %d: scroll %d beyond %d", w, a.cScroll, max)
		}
	}
}

func TestApplyFormWrapsItsDiffs(t *testing.T) {
	asciiProfile(t)
	long := strings.Repeat("0123456789", 12)
	a, _ := applyRig(t, &applyEngine{})
	a.width = 40
	base, body := "a\n", "a\n"+long+"\n"
	p := wire.ChangeSetPathRecord{Path: "a.txt", Op: "modify", NewSHA256: sum(body), NewLen: int64(len(body)),
		NewRef: wire.ContentRef(sum(body)), BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))), Outcome: "pending"}
	a.content.Store(p.NewRef, body, nil)
	a.content.Store(*p.BaseRef, base, nil)
	withChangeSet(a, "t1", &wire.ChangeSetRecord{ID: "cs1", State: "appliable", ChangesHash: sum("c"), SnapshotHash: sum("s"), Paths: []wire.ChangeSetPathRecord{p}})
	openApply(t, a)
	var joined string
	n := 0
	for _, l := range viewRows(a) {
		if ansi.StringWidth(l) > 40 {
			t.Errorf("row %q wider than 40", l)
		}
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			joined += strings.TrimRight(l[1:], " ")
			n++
		}
	}
	if n < 3 || joined != long {
		t.Errorf("rows %d joined %q", n, joined)
	}
}
