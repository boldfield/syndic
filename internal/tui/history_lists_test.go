package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func historyWithHelp(t *testing.T) *App {
	t.Helper()
	a := offlineApp(t)
	submitOffline(a, "a prompt")
	submitOffline(a, "/help")
	submitOffline(a, "last prompt")
	return a
}

func TestListsStayClosedOnRecalledEntriesUntilEdited(t *testing.T) {
	a := historyWithHelp(t)
	for range 3 {
		tapKey(a, ctrlP)
		if a.commandListOpen() {
			t.Fatalf("command list open on recalled %q", a.input.Value())
		}
	}
	tapKey(a, ctrlN)
	wantInput(t, a, "/help")
	tapKey(a, keyOf(tea.KeyBackspace))
	wantInput(t, a, "/hel")
	if !a.commandListOpen() {
		t.Fatal("command list closed after the first edit")
	}
}

func TestListsStayClosedOnNonEdits(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "/help")
	submitOffline(a, "see @ma")
	tapKey(a, ctrlP)
	tapKey(a, keyOf(tea.KeyLeft))
	tapKey(a, keyOf(tea.KeyRight))
	tapKey(a, keyOf(tea.KeyCtrlY))
	tapKey(a, keyOf(tea.KeyCtrlD)) // at the end: removes nothing
	tapKey(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u"), Alt: true})
	answer(a, "ma", entries("main.go"), false, nil)
	wantInput(t, a, "see @ma")
	if a.fileListOpen() || a.commandListOpen() {
		t.Fatal("a list opened without an edit")
	}
	tapKey(a, keyOf(tea.KeyBackspace))
	tapKey(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	answer(a, "ma", entries("main.go"), false, nil)
	if !a.fileListOpen() {
		t.Fatal("file list closed after an edit")
	}
	// A command line: the cursor moving opens nothing.
	a.clearInput()
	a.recalled = nil
	submitOffline(a, "/help")
	tapKey(a, ctrlP)
	tapKey(a, keyOf(tea.KeyLeft))
	if a.commandListOpen() {
		t.Fatal("command list opened on a cursor move")
	}
}

func TestListOpenOnTypedTextCtrlPWalksAndCtrlNReturns(t *testing.T) {
	a := historyWithHelp(t)
	typeRunes(a, "/he")
	tapKey(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("")})
	if !a.commandListOpen() {
		t.Fatal("command list not open on /he")
	}
	tapKey(a, ctrlP)
	wantInput(t, a, "last prompt")
	if a.commandListOpen() {
		t.Fatal("list open on recalled entry")
	}
	tapKey(a, ctrlN)
	wantInput(t, a, "/he")
	if !a.commandListOpen() {
		t.Fatal("list closed after returning to the draft")
	}
}

func TestReturnToDraftKeepsCommandSelectionAndEsc(t *testing.T) {
	a := historyWithHelp(t)
	typeRunes(a, "/r")
	matches := commandListMatches("/r")
	idx := slices.IndexFunc(matches, func(c commandEntry) bool { return c.name == "release" })
	if idx < 1 {
		t.Fatalf("/release is not a later entry of the /r list: %v", matches)
	}
	for range idx + 1 { // the first Down selects the first entry
		tapKey(a, keyOf(tea.KeyDown))
	}
	if got := matches[a.commandListSel()].name; got != "release" {
		t.Fatalf("selected %q before the walk, want /release", got)
	}
	want := "release"
	tapKey(a, ctrlP)
	tapKey(a, ctrlN)
	wantInput(t, a, "/r")
	if !a.commandListOpen() {
		t.Fatal("list closed")
	}
	if got := matches[a.commandListSel()].name; got != want {
		t.Fatalf("selected %q, want %q", got, want)
	}

	b := historyWithHelp(t)
	typeRunes(b, "/he")
	tapKey(b, keyOf(tea.KeyEsc))
	tapKey(b, ctrlP)
	tapKey(b, ctrlN)
	wantInput(t, b, "/he")
	if b.commandListOpen() {
		t.Fatal("list reopened after Esc")
	}
}

func TestReturnToDraftKeepsFileSelection(t *testing.T) {
	for _, gone := range []bool{false, true} {
		a := offlineApp(t)
		submitOffline(a, "older")
		typeRunes(a, "see @ma")
		answer(a, "ma", entries("main.go", "make.go", "map.go"), false, nil)
		tapKey(a, keyOf(tea.KeyDown))
		tapKey(a, keyOf(tea.KeyDown))
		tapKey(a, ctrlP)
		tapKey(a, ctrlN)
		wantInput(t, a, "see @ma")
		fresh := entries("map.go", "main.go", "make.go")
		if gone {
			fresh = entries("main.go", "make.go")
		}
		answer(a, "ma", fresh, false, nil)
		want := "map.go"
		if gone {
			want = "main.go"
		}
		if !a.fileListOpen() || a.files.entries[a.fileListSel()].Path != want {
			t.Fatalf("gone=%v: selected %d of %v, want %s", gone, a.fileListSel(), a.files.entries, want)
		}
	}
}

// An answer asked for before a walk, for the same query as the draft, arrives
// after the walk has returned to the draft: it is dropped, and the fresh answer
// keeps the selected file.
func TestReturnToDraftDropsAnInFlightAnswerForTheSameQuery(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	typeRunes(a, "see @ma")
	answer(a, "ma", entries("main.go", "make.go", "map.go"), false, nil)
	tapKey(a, keyOf(tea.KeyDown))
	tapKey(a, keyOf(tea.KeyDown))
	tapKey(a, ctrlP)
	tapKey(a, ctrlN)
	stale := ask(a, "ma") // the refetch after the first return, still on its way
	tapKey(a, ctrlP)
	tapKey(a, ctrlN)
	wantInput(t, a, "see @ma")
	fresh := ask(a, "ma")
	a.Update(fileListMsg{gen: stale, query: "ma", entries: entries("main.go", "make.go", "map.go")})
	if a.files.have {
		t.Fatal("an answer from before the walk was stored")
	}
	a.Update(fileListMsg{gen: fresh, query: "ma", entries: entries("make.go", "main.go", "map.go")})
	if !a.fileListOpen() || a.files.entries[a.fileListSel()].Path != "map.go" {
		t.Fatalf("selected %d of %v, want map.go", a.fileListSel(), a.files.entries)
	}
	if !strings.Contains(a.View(), "› "+padRight(formatAttachmentSize(300), 9)+"map.go") {
		t.Fatalf("map.go is not shown selected:\n%s", a.View())
	}
}

func TestCtrlCThenUndoOpensListsAgain(t *testing.T) {
	a := historyWithHelp(t)
	tapKey(a, ctrlP)
	tapKey(a, ctrlN)
	tapKey(a, ctrlN)
	tapKey(a, ctrlP)
	tapKey(a, ctrlP)
	wantInput(t, a, "/help")
	tapKey(a, keyOf(tea.KeyCtrlC))
	tapKey(a, ctrlUnderscore)
	wantInput(t, a, "/help")
	if !a.commandListOpen() {
		t.Fatal("list closed on an input restored by undo")
	}
	tapKey(a, ctrlP)
	wantInput(t, a, "last prompt")
}

func TestDraftThatWasRecalledStaysRecalled(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "older")
	// An input that is a recalled entry with no walk under way, as an accepted
	// search leaves it.
	a.replaceInput("/help", 5)
	r := a.saveInput()
	a.recalled = &r
	tapKey(a, ctrlP)
	wantInput(t, a, "older")
	tapKey(a, ctrlN)
	wantInput(t, a, "/help")
	if a.commandListOpen() {
		t.Fatal("list open on the unedited recalled draft")
	}
}

func TestNewEndsTheListsStayClosedState(t *testing.T) {
	a := historyWithHelp(t)
	tapKey(a, ctrlP)
	tapKey(a, ctrlP)
	tapKey(a, ctrlP)
	tapKey(a, ctrlN)
	a.openConversation("", nil)
	if a.recalled != nil {
		t.Fatal("recalled state survived a new conversation")
	}
}

func TestReturnToDraftSelectsFirstCommandWhenNoneWasSelected(t *testing.T) {
	a := historyWithHelp(t)
	typeRunes(a, "/he")
	tapKey(a, ctrlP)
	tapKey(a, ctrlN)
	wantInput(t, a, "/he")
	if !a.commandListOpen() || a.commandListSel() != 0 {
		t.Fatalf("open=%v sel=%d, want open with the first entry selected", a.commandListOpen(), a.commandListSel())
	}
}

func TestListsVisibleOnlyWhereTheyShouldBe(t *testing.T) {
	a := historyWithHelp(t)
	matches := commandListMatches("/he")
	// The drawn row, marker and padding included, which the status line's
	// permanent "/help" hint cannot match.
	row := padRight(matches[0].usage, helpColumn) + matches[0].desc
	typeRunes(a, "/he")
	if v := a.View(); !strings.Contains(v, "  "+row) || strings.Contains(v, "› ") {
		t.Fatalf("typed /he: want the unselected row %q and no marker:\n%s", row, v)
	}
	tapKey(a, ctrlP)
	tapKey(a, ctrlP)
	wantInput(t, a, "/help")
	if v := a.View(); strings.Contains(v, "› ") || strings.Contains(v, row) {
		t.Fatalf("recalled /help: view shows a list row:\n%s", v)
	}
	tapKey(a, ctrlN)
	tapKey(a, ctrlN)
	wantInput(t, a, "/he")
	if !strings.Contains(a.View(), "› "+row) {
		t.Fatalf("back at the draft: view lacks the selected row %q", "› "+row)
	}
}
