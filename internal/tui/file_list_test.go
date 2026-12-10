package tui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

func entries(paths ...string) []wire.FileEntry {
	out := make([]wire.FileEntry, len(paths))
	for i, p := range paths {
		out[i] = wire.FileEntry{Path: p, Size: int64(100 * (i + 1))}
	}
	return out
}

// ask records a request for query as syncFileList would and returns its
// generation.
func ask(a *App, query string) int64 {
	a.files.requested = query
	return a.files.gen.Add(1)
}

// answer delivers the engine's reply for query as the App would have asked for it.
func answer(a *App, query string, es []wire.FileEntry, truncated bool, err error) {
	a.Update(fileListMsg{gen: ask(a, query), query: query, entries: es, truncated: truncated, err: err})
}

func tapKey(a *App, msg tea.KeyMsg) { a.Update(msg) }

func TestFileWordIsAtTheCursorAndNeedsAQuery(t *testing.T) {
	for _, tc := range []struct {
		input string
		query string
		ok    bool
	}{
		{"@ma", "ma", true},
		{"review @mai", "mai", true},
		{"review @mai now", "mai", true}, // cursor is moved below
		{"@", "", false},
		{"a@b", "", false},
		{"plain", "", false},
		{"review @ma ", "", false},
	} {
		a := offlineApp(t)
		typeRunes(a, tc.input)
		if tc.input == "review @mai now" {
			for range len(" now") {
				press(a, keyOf(tea.KeyLeft))
			}
		}
		w, ok := a.fileWordAtCursor()
		if ok != tc.ok || w.query != tc.query {
			t.Errorf("%q: word (%q, %v), want (%q, %v)", tc.input, w.query, ok, tc.query, tc.ok)
		}
	}
}

func TestFileListOpensNavigatesAndCompletesInPlace(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "review @ma")
	if a.fileListOpen() {
		t.Fatal("list open before the engine answered")
	}
	answer(a, "ma", entries("main.go", "map.go", "math.go"), false, nil)
	v := a.View()
	for _, want := range []string{"› 100 B", "main.go", "map.go", "200 B", "math.go"} {
		if !strings.Contains(v, want) {
			t.Fatalf("view lacks %q:\n%s", want, v)
		}
	}
	if a.input.Value() != "review @ma" {
		t.Fatalf("browsing edited the input: %q", a.input.Value())
	}
	tapKey(a, keyOf(tea.KeyDown))
	tapKey(a, keyOf(tea.KeyDown))
	tapKey(a, keyOf(tea.KeyUp))
	tapKey(a, keyOf(tea.KeyTab))
	if got := a.input.Value(); got != "review @map.go" {
		t.Fatalf("input = %q, want the query replaced by the token", got)
	}
	if got := a.attached.paths(); !slices.Equal(got, []string{"map.go"}) || len(a.attached.tokens) != 1 {
		t.Fatalf("pending = %v (%d tokens)", got, len(a.attached.tokens))
	}
	if a.fileListOpen() {
		t.Fatal("list still open on the token it just made")
	}
	if v := a.View(); !strings.Contains(v, "attached: map.go (200 B)") {
		t.Fatalf("attached line missing:\n%s", v)
	}
}

func TestFileListCompletionKeepsTextAroundTheWord(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "see @ma and more")
	for range len(" and more") {
		press(a, keyOf(tea.KeyLeft))
	}
	answer(a, "ma", entries("main.go"), false, nil)
	tapKey(a, keyOf(tea.KeyTab))
	if got := a.input.Value(); got != "see @main.go and more" {
		t.Fatalf("input = %q", got)
	}
	typeRunes(a, "!")
	if got := a.input.Value(); got != "see @main.go! and more" {
		t.Fatalf("input after typing = %q", got)
	}
}

func TestTypedAtWordAttachesNothing(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "@main.go")
	answer(a, "main.go", entries("main.go"), false, nil)
	tapKey(a, keyOf(tea.KeyEsc))
	if len(a.attached.paths()) != 0 {
		t.Fatalf("a typed word attached %v", a.attached.paths())
	}
}

func TestEscClosesTheListUntilTheInputChanges(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "@ma")
	answer(a, "ma", entries("main.go"), false, nil)
	tapKey(a, keyOf(tea.KeyEsc))
	if a.fileListOpen() || strings.Contains(a.View(), "main.go") {
		t.Fatal("Esc left the list open")
	}
	typeRunes(a, "i")
	answer(a, "mai", entries("main.go"), false, nil)
	if !a.fileListOpen() {
		t.Fatal("list did not reopen after the input changed")
	}
}

func TestTabSwitchesTabsWhenTheListIsClosed(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "@ma")
	before := a.tab
	tapKey(a, keyOf(tea.KeyTab))
	if a.tab == before {
		t.Fatal("Tab did nothing with no list open")
	}
}

func TestStaleResultsAreNotShownOrChosen(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "@ma")
	answer(a, "ma", entries("main.go"), false, nil)
	typeRunes(a, "x") // the query is now "max"; its answer has not come
	if a.fileListOpen() || strings.Contains(a.View(), "main.go") {
		t.Fatal("the answer for an earlier query is still shown")
	}
	tab := a.tab
	tapKey(a, keyOf(tea.KeyTab))
	if len(a.attached.paths()) != 0 || a.input.Value() != "@max" {
		t.Fatalf("Tab chose a stale entry: %q %v", a.input.Value(), a.attached.paths())
	}
	if a.tab == tab {
		t.Fatal("Tab should have switched tabs with no list")
	}
}

func TestLateReplyForAnotherQueryIsDropped(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "@ma")
	gen := ask(a, "max")
	a.Update(fileListMsg{gen: gen, query: "ma", entries: entries("main.go")})
	if a.files.have {
		t.Fatal("a late reply was stored")
	}
}

func TestExistingTokenNeverOpensTheList(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "see @ma")
	answer(a, "ma", entries("map.go"), false, nil)
	tapKey(a, keyOf(tea.KeyTab))
	typeRunes(a, " ")
	tapKey(a, keyOf(tea.KeyBackspace)) // the cursor rests at the end of the token again
	if _, ok := a.fileWordAtCursor(); ok {
		t.Fatal("a token counts as an @ word")
	}
	answer(a, "map.go", entries("map.go", "other.go"), false, nil)
	if a.fileListOpen() {
		t.Fatal("list opened over a token")
	}
	tapKey(a, keyOf(tea.KeyLeft))
	tapKey(a, keyOf(tea.KeyLeft))
	if a.fileListOpen() {
		t.Fatal("list opened with the cursor inside a token")
	}
	if a.input.Value() != "see @map.go" || len(a.attached.tokens) != 1 {
		t.Fatalf("token disturbed: %q %v", a.input.Value(), a.attached.tokens)
	}
}

func TestPartialListSaysSoAndKeepsTheOnlyRow(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "@ma")
	answer(a, "ma", entries("main.go"), true, nil)
	v := a.View()
	if !strings.Contains(v, "results are partial") || !strings.Contains(v, "main.go") {
		t.Fatalf("partial list lacks the note or the row:\n%s", v)
	}
}

func TestFetchErrorIsShownAsSafeTextAndKeepsTheInput(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "keep this @ma")
	answer(a, "ma", nil, false, errors.New("boom\x1b[31m\nbad"))
	v := a.View()
	if !strings.Contains(v, "cannot list files: boom") {
		t.Fatalf("error not shown:\n%s", v)
	}
	if strings.Contains(v, "\x1b[31m") {
		t.Fatalf("error text reached the screen raw:\n%q", v)
	}
	tapKey(a, keyOf(tea.KeyTab)) // nothing to choose: closes
	if a.input.Value() != "keep this @ma" || len(a.attached.paths()) != 0 {
		t.Fatalf("input or set changed: %q", a.input.Value())
	}
	if a.fileListOpen() {
		t.Fatal("Tab left the error list open")
	}
}

func TestNinthFileIsRefusedVisiblyAndNothingIsLost(t *testing.T) {
	a := offlineApp(t)
	for i := range maxAttachments {
		a.insertAttachment(strings.Repeat("a", i+1), 1)
		typeRunes(a, " ")
	}
	typeRunes(a, "@ni")
	answer(a, "ni", entries("nine.go"), false, nil)
	before := a.input.Value()
	tapKey(a, keyOf(tea.KeyTab))
	if !strings.Contains(a.View(), "cannot attach more than 8 files") {
		t.Fatalf("refusal not shown:\n%s", a.View())
	}
	if a.input.Value() != before || len(a.attached.paths()) != maxAttachments {
		t.Fatalf("refusal changed input or set: %q %v", a.input.Value(), a.attached.paths())
	}
	if !a.fileListOpen() {
		t.Fatal("list closed on a refusal; the query is no longer visibly a query")
	}
}

func TestShrinkingResultsKeepASelectedRow(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "@a")
	answer(a, "a", entries("a1", "a2", "a3", "a4", "a5", "a6", "a7"), false, nil)
	for range 6 {
		tapKey(a, keyOf(tea.KeyDown))
	}
	answer(a, "a", entries("a1", "a2"), false, nil)
	if v := a.View(); !strings.Contains(v, "a1") {
		t.Fatalf("no row after the list shrank:\n%s", v)
	}
	tapKey(a, keyOf(tea.KeyTab))
	if !slices.Equal(a.attached.paths(), []string{"a1"}) {
		t.Fatalf("attached %v", a.attached.paths())
	}
}

func TestSmallTerminalKeepsTheListClosed(t *testing.T) {
	b := offlineApp(t)
	typeRunes(b, "@ma")
	answer(b, "ma", entries("main.go"), false, nil)
	b.Update(resizeMsg(79, 24))
	if b.fileListOpen() || strings.Contains(b.View(), "main.go") {
		t.Fatal("list open below 80 columns")
	}
	tab := b.tab
	tapKey(b, keyOf(tea.KeyTab))
	if b.tab == tab {
		t.Fatal("Tab did not switch tabs on the small terminal")
	}
}

func TestDrawerClosesTheFileListForGood(t *testing.T) {
	fileListDelay = 0
	t.Cleanup(func() { fileListDelay = defaultFileListDelay })
	h := scripted(t, enginetest.Reply(answerText), blockVerdict())
	r := startAnswerRig(t, h)
	r.typeLine("question")
	r.until(t, "a settled turn", func(a *App) (string, bool) {
		id := answerTurn(a.state)
		return id, id != "" && a.input.Value() == "" && a.state.Turns[id].State != "reviewers_dispatched" && a.state.Turns[id].State != "open"
	})
	send(r, runes("@file_list"))
	r.until(t, "the file list", func(a *App) (string, bool) { return "", a.fileListOpen() })
	send(r, kt(tea.KeyCtrlO))
	r.until(t, "the drawer open and the list closed", func(a *App) (string, bool) {
		return "", a.reviewsDrawer.IsOpen() && !a.fileListOpen()
	})
	send(r, kt(tea.KeyEsc))
	r.until(t, "the drawer closed with the list still dismissed", func(a *App) (string, bool) {
		return "", !a.reviewsDrawer.IsOpen() && !a.fileListOpen() && a.input.Value() == "@file_list"
	})
}

func TestChosenTokensAreSubmittedAsThePendingSet(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"main.go", "map.go"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fileListDelay = 0
	t.Cleanup(func() { fileListDelay = defaultFileListDelay })
	d, rec := startRigWith(t, WithWorkDir(dir))
	a := d.app
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("check @ma")})
	d.until("the list from the engine, for this workspace", func(string) bool {
		return a.fileListOpen() && strings.Contains(a.View(), "main.go") && strings.Contains(a.View(), "map.go")
	})
	// The engine lists a directory in its own order, so find the row of
	// map.go and move to it with the keys a user would press.
	want := slices.IndexFunc(a.files.entries, func(e wire.FileEntry) bool { return e.Path == "map.go" })
	if want < 0 {
		t.Fatalf("map.go is not in the list: %v", a.files.entries)
	}
	for a.fileListSel() < want {
		d.send(keyOf(tea.KeyDown))
	}
	for a.fileListSel() > want {
		d.send(keyOf(tea.KeyUp))
	}
	d.send(keyOf(tea.KeyTab))
	d.until("the token", func(string) bool { return a.input.Value() == "check @map.go" })
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" @main.go")}) // typed, not chosen
	d.send(keyOf(tea.KeyEnter))
	d.until("the submit", func(string) bool { return len(rec.requests()) == 1 })
	req := rec.requests()[0]
	if !slices.Equal(req.Attachments, []string{"map.go"}) || req.Input != "check @map.go @main.go" {
		t.Errorf("attachments %v, input %q", req.Attachments, req.Input)
	}
	if req.Workspace != dir {
		t.Errorf("workspace %q", req.Workspace)
	}
}
