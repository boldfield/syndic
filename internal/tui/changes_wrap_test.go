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
				if strings.HasPrefix(r, c.lead) && !strings.HasPrefix(r, c.lead+c.lead) {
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

func TestChangesTabColoursAddedAndRemovedRows(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
	removed, added := strings.Repeat("r", 250), "++ not a header "+strings.Repeat("a", 250)
	a := wrapChangeSet(t, 80, 60, "keep\n"+removed+"\n", "keep\n"+added+"\n")
	in := a.changesIn()
	if !in.colour {
		t.Fatal("colour is off")
	}
	var nAdd, nRem int
	for _, l := range changesLines(a.state, "t1", in) {
		plain := ansi.Strip(l)
		switch {
		case plain == "--- a/f.txt" || plain == "+++ b/f.txt" || strings.HasPrefix(plain, "@@"):
			if l != diffDimStyle.Render(plain) {
				t.Errorf("header row %q is not dim", l)
			}
		case strings.HasPrefix(plain, "+"):
			nAdd++
			if !strings.HasPrefix(l, "\x1b[") || !strings.HasSuffix(l, "\x1b[0m") || l != diffAddStyle.Render(plain) {
				t.Errorf("added row %q is not the diff add style", l)
			}
		case strings.HasPrefix(plain, "-"):
			nRem++
			if l != diffRemoveStyle.Render(plain) {
				t.Errorf("removed row %q is not the diff remove style", l)
			}
		}
	}
	if nAdd < 3 || nRem < 3 {
		t.Errorf("added rows %d, removed rows %d", nAdd, nRem)
	}
	if !strings.Contains(ansi.Strip(strings.Join(changesLines(a.state, "t1", in), "\n")), "+++ not a header") {
		t.Error("the added line \"++ not a header\" is missing")
	}
	// The added line starting "++ " is an added line, never a header.
	if got := diffRows(diffLine{diffAddKind, "+++ not a header"}, in); got[0] != diffAddStyle.Render("+++ not a header") {
		t.Errorf("added line drawn as %q", got[0])
	}

	for _, off := range []string{"colour", "dumb"} {
		if off == "colour" {
			a.terminalCapabilities.Color = false
		} else {
			a.terminalCapabilities.Color, a.terminalCapabilities.AltScreen = false, false
		}
		for _, l := range chatView(a)[:1+a.bodyHeight()] {
			if strings.Contains(l, "\x1b") {
				t.Errorf("%s off: escape in %q", off, l)
			}
		}
		if !strings.Contains(strings.Join(chatView(a), "\n"), "\n-rrrr") {
			t.Errorf("%s off: removed rows are gone", off)
		}
	}
}

func TestChangesTabWrapsUnsafeBytesWhole(t *testing.T) {
	asciiProfile(t)
	body := "x\x1b[31m\ry\u202ez" + strings.Repeat("k", 30) + "\x1b\r\u202e\n"
	a := wrapChangeSet(t, 80, 60, "x\n", body)
	in := a.changesIn()
	in.width = 20
	rows := changesLines(a.state, "t1", in)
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
	// No replacement is split across rows: the rows joined hold each whole.
	joined := ""
	for _, l := range rows {
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			joined += l[1:]
		}
	}
	if want := strings.Join([]string{`x\x1b[31m\x0dy\u202ez`}, ""); !strings.HasPrefix(joined, want) {
		t.Errorf("joined rows %q, want prefix %q", joined, want)
	}
}

func TestChangesTabScrollsWrappedRows(t *testing.T) {
	asciiProfile(t)
	long := strings.Repeat("0123456789", 20)
	a := wrapChangeSet(t, 80, 24, "a\n", "a\n"+strings.Repeat(long+"\n", 12))
	total := len(changesLines(a.state, "t1", a.changesIn()))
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
		a.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	for _, r := range changesLines(a.state, "t1", a.changesIn()) {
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
		if max := max(len(changesLines(a.state, "t1", a.changesIn()))-a.bodyHeight(), 0); a.cScroll > max {
			t.Errorf("width %d: scroll %d beyond %d", w, a.cScroll, max)
		}
	}
}

func TestApplyFormWrapsItsDiffs(t *testing.T) {
	asciiProfile(t)
	long := strings.Repeat("0123456789", 12)
	a := wrapChangeSet(t, 40, 60, "a\n", "a\n"+long+"\n")
	a.panel = applyFormLines(a.state, "t1", "cand", "/w", changesInput{content: a.content, width: 40}, false)
	lines := a.panelLines()
	var joined string
	n := 0
	for _, l := range lines {
		if ansi.StringWidth(l) > 40 {
			t.Errorf("row %q wider than 40", l)
		}
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			joined += l[1:]
			n++
		}
	}
	if n < 3 || joined != long {
		t.Errorf("rows %d joined %q", n, joined)
	}
}
