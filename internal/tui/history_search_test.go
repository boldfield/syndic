package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var ctrlR = ctrl(tea.KeyCtrlR)

func searchApp(t *testing.T, entries ...string) *App {
	t.Helper()
	a := offlineApp(t)
	for _, e := range entries {
		submitOffline(a, e)
	}
	return a
}

func typeKey(a *App, s string) { tapKey(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }

func notice(a *App) string {
	lines := strings.Split(ansi.Strip(a.View()), "\n")
	return strings.TrimRight(lines[len(lines)-2-a.inputRows()], " ")
}

func wantNotice(t *testing.T, a *App, want string) {
	t.Helper()
	if got := notice(a); got != strings.TrimRight(want, " ") {
		t.Fatalf("notice = %q, want %q", got, want)
	}
}

func TestSearchPreviewsAndNotice(t *testing.T) {
	a := searchApp(t, "alpha one", "beta", "ALPHA two")
	typeKey(a, "draft")
	tapKey(a, ctrlR)
	wantNotice(t, a, "(reverse-i-search)`': ")
	typeKey(a, "alph")
	wantInput(t, a, "ALPHA two")
	wantNotice(t, a, "(reverse-i-search)`alph': ")
	tapKey(a, ctrlR)
	wantInput(t, a, "alpha one")
	tapKey(a, ctrlR)
	wantInput(t, a, "alpha one")
	wantNotice(t, a, "(failing reverse-i-search)`alph': ")
	wantCursor(t, a, 0)
	// no wrap, and a letter that ends all matches keeps the preview and cursor
	typeKey(a, "z")
	wantInput(t, a, "alpha one")
	wantNotice(t, a, "(failing reverse-i-search)`alphz': ")
	tapKey(a, keyOf(tea.KeyBackspace))
	wantInput(t, a, "ALPHA two") // searched again from the newest
	wantNotice(t, a, "(reverse-i-search)`alph': ")
	for range 4 {
		tapKey(a, keyOf(tea.KeyBackspace))
	}
	wantInput(t, a, "draft")
	wantNotice(t, a, "(reverse-i-search)`': ")
	tapKey(a, keyOf(tea.KeyBackspace)) // with nothing typed: nothing
	tapKey(a, ctrlR)
	wantInput(t, a, "draft")
	if a.search == nil {
		t.Fatal("search ended")
	}
}

func TestSearchFurtherLetterGoesOlder(t *testing.T) {
	a := searchApp(t, "xfoo old", "xfoo new")
	tapKey(a, ctrlR)
	typeKey(a, "x")
	tapKey(a, ctrlR)
	wantInput(t, a, "xfoo old")
	typeKey(a, "foo") // one message: looks from the preview towards older
	wantInput(t, a, "xfoo old")
	if string(a.search.typed) != "xfoo" {
		t.Fatalf("typed = %q", string(a.search.typed))
	}
}

func TestSearchNoMatchFromStart(t *testing.T) {
	a := searchApp(t, "one")
	typeKey(a, "d")
	tapKey(a, ctrlR)
	typeKey(a, "q")
	wantInput(t, a, "d")
	wantNotice(t, a, "(failing reverse-i-search)`q': ")
}

func TestSearchCursorAtLastOccurrence(t *testing.T) {
	a := searchApp(t, "ab xx ab xx")
	tapKey(a, ctrlR)
	typeKey(a, "ab")
	wantCursor(t, a, 6)
}

func TestSearchCaseFoldAndCombining(t *testing.T) {
	a := searchApp(t, "Foo bar", "É here", "é here")
	tapKey(a, ctrlR)
	typeKey(a, "foo")
	wantInput(t, a, "Foo bar")
	tapKey(a, ctrlR)
	tapKey(a, keyOf(tea.KeyEsc))
	tapKey(a, ctrlR)
	typeKey(a, "é")
	wantInput(t, a, "É here")
	tapKey(a, keyOf(tea.KeyEsc))
	// precomposed é does not find e + combining accent
	b := searchApp(t, "é only")
	tapKey(b, ctrlR)
	typeKey(b, "é")
	wantNotice(t, b, "(failing reverse-i-search)`é': ")
	// a space finds those words with that space
	c := searchApp(t, "foo  bar", "foo bar x")
	tapKey(c, ctrlR)
	typeKey(c, "foo")
	tapKey(c, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	typeKey(c, "bar")
	wantInput(t, c, "foo bar x")
	tapKey(c, ctrlR)
	wantNotice(t, c, "(failing reverse-i-search)`foo bar': ")
}

func TestSearchEmptyHistoryDoesNothing(t *testing.T) {
	a := offlineApp(t)
	a.refusal = "kept"
	tapKey(a, ctrlR)
	if a.search != nil {
		t.Fatal("search started")
	}
	wantNotice(t, a, "kept")
	typeKey(a, "x")
	wantInput(t, a, "x")
}

func TestSearchMultiCharMessage(t *testing.T) {
	a := searchApp(t, "say foo")
	tapKey(a, ctrlR)
	typeKey(a, "foo")
	wantInput(t, a, "say foo")
	if a.search == nil || string(a.search.typed) != "foo" {
		t.Fatal("search not holding foo")
	}
	typeKey(a, "a\tb") // not printable: accepts, then is typed
	if a.search != nil {
		t.Fatal("search still active")
	}
}

func TestSearchQuestionMarkIsTyped(t *testing.T) {
	a := searchApp(t, "why?")
	tapKey(a, ctrlR)
	typeKey(a, "?")
	wantInput(t, a, "why?")
	if a.showShortHelp {
		t.Fatal("short help shown")
	}
	wantNotice(t, a, "(reverse-i-search)`?': ")
}

func TestSearchEnterAcceptsWithoutSubmit(t *testing.T) {
	a := searchApp(t, "first", "second", "third")
	typeKey(a, "dr")
	tapKey(a, ctrlR)
	typeKey(a, "sec")
	cmd := press(a, keyOf(tea.KeyEnter))
	if cmd != nil {
		t.Fatal("a command was returned")
	}
	wantInput(t, a, "second")
	wantHistory(t, a, "first", "second", "third")
	if a.search != nil {
		t.Fatal("search active")
	}
	// the walk continues from the accepted entry
	tapKey(a, ctrlP)
	wantInput(t, a, "first")
	undo(a)
	wantInput(t, a, "second")
}

func TestSearchEnterThenUndoRestoresDraft(t *testing.T) {
	a := searchApp(t, "first", "second")
	typeKey(a, "dr")
	tapKey(a, ctrlR)
	typeKey(a, "f")
	typeKey(a, "i")
	tapKey(a, keyOf(tea.KeyEnter))
	undo(a)
	wantInput(t, a, "dr")
	tapKey(a, ctrlP)
	wantInput(t, a, "second")
}

func TestSearchCancelKeysRestoreDraft(t *testing.T) {
	for name, k := range map[string]tea.KeyMsg{"esc": keyOf(tea.KeyEsc), "ctrl+g": ctrl(tea.KeyCtrlG), "ctrl+c": ctrl(tea.KeyCtrlC)} {
		t.Run(name, func(t *testing.T) {
			a := searchApp(t, "first")
			typeKey(a, "dr")
			press(a, ctrl(tea.KeyCtrlA))
			tapKey(a, ctrlR)
			typeKey(a, "f")
			tapKey(a, k)
			wantInput(t, a, "dr")
			wantCursor(t, a, 0)
			if a.exitArmed || a.search != nil {
				t.Fatal("armed or still searching")
			}
		})
	}
}

func TestSearchCancelledThenCtrlPMakesNewStep(t *testing.T) {
	a := searchApp(t, "first")
	typeKey(a, "dr")
	tapKey(a, ctrlR)
	typeKey(a, "f")
	tapKey(a, keyOf(tea.KeyEsc))
	tapKey(a, ctrlP)
	wantInput(t, a, "first")
	undo(a)
	wantInput(t, a, "dr")
}

func TestSearchCancelledThenUndoIsEarlierStep(t *testing.T) {
	a := searchApp(t, "first")
	typeKey(a, "dr")
	tapKey(a, ctrlR)
	typeKey(a, "f")
	typeKey(a, "i")
	tapKey(a, keyOf(tea.KeyEsc))
	undo(a)
	wantInput(t, a, "") // the typing of "dr", from before the search
}

func TestSearchDuringWalkCancelledKeepsWalk(t *testing.T) {
	a := searchApp(t, "one", "two", "three")
	tapKey(a, ctrlP)
	tapKey(a, ctrlP)
	wantInput(t, a, "two")
	tapKey(a, ctrlR)
	typeKey(a, "one")
	tapKey(a, keyOf(tea.KeyEsc))
	wantInput(t, a, "two")
	tapKey(a, ctrlP)
	wantInput(t, a, "one")
	undo(a)
	wantInput(t, a, "")
}

func TestSearchPreviewIsEntryNoLists(t *testing.T) {
	a := searchApp(t, "/help", "see @ma")
	tapKey(a, ctrlR)
	typeKey(a, "help")
	wantInput(t, a, "/help")
	if a.commandListOpen() {
		t.Fatal("list open on a preview")
	}
	tapKey(a, keyOf(tea.KeyEnter))
	if a.commandListOpen() {
		t.Fatal("list open after accept")
	}
	tapKey(a, ctrl(tea.KeyCtrlE))
	if a.commandListOpen() {
		t.Fatal("list open after a non-edit")
	}
	tapKey(a, keyOf(tea.KeyBackspace))
	wantInput(t, a, "/hel")
	if !a.commandListOpen() {
		t.Fatal("list closed after an edit")
	}
}

func TestSearchCancelRestoresCommandList(t *testing.T) {
	a := offlineApp(t)
	submitOffline(a, "some prompt")
	typeKey(a, "/r")
	if !a.commandListOpen() {
		t.Fatal("list not open")
	}
	tapKey(a, ctrlR)
	typeKey(a, "s")
	if a.commandListOpen() {
		t.Fatal("list open on a preview")
	}
	tapKey(a, keyOf(tea.KeyEsc))
	wantInput(t, a, "/r")
	if !a.commandListOpen() {
		t.Fatal("list not restored")
	}
	// closed by Esc stays closed
	tapKey(a, keyOf(tea.KeyEsc))
	if a.commandListOpen() {
		t.Fatal("list not closed")
	}
	tapKey(a, ctrlR)
	typeKey(a, "s")
	tapKey(a, keyOf(tea.KeyEsc))
	if a.commandListOpen() {
		t.Fatal("closed list reopened")
	}
}

func TestSearchRecalledDraftStaysRecalled(t *testing.T) {
	a := searchApp(t, "/help", "other")
	tapKey(a, ctrlP)
	tapKey(a, ctrlP)
	wantInput(t, a, "/help")
	tapKey(a, ctrlR)
	typeKey(a, "oth")
	tapKey(a, keyOf(tea.KeyEsc))
	wantInput(t, a, "/help")
	if a.commandListOpen() {
		t.Fatal("list open on a recalled draft")
	}
}

func TestSearchDraftAttachments(t *testing.T) {
	a := searchApp(t, "older")
	typeKey(a, "dr ")
	a.insertAttachment("main.go", 10)
	tapKey(a, ctrlR)
	typeKey(a, "old")
	if len(a.attached.tokens) != 0 {
		t.Fatal("preview has attachments")
	}
	tapKey(a, keyOf(tea.KeyEsc))
	if len(a.attached.tokens) != 1 {
		t.Fatal("attachment not back after Esc")
	}
	tapKey(a, ctrlR)
	typeKey(a, "old")
	tapKey(a, keyOf(tea.KeyEnter))
	if len(a.attached.tokens) != 0 {
		t.Fatal("accepted entry has attachments")
	}
	undo(a)
	if len(a.attached.tokens) != 1 {
		t.Fatal("undo did not bring the file back")
	}
}

func TestSearchPasteAccepts(t *testing.T) {
	a := searchApp(t, "entry")
	tapKey(a, ctrlR)
	typeKey(a, "ent")
	press(a, ctrl(tea.KeyCtrlA))
	tapKey(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x\ny"), Paste: true})
	if a.search != nil {
		t.Fatal("search active")
	}
	wantInput(t, a, "x\nyentry")
}

func TestSearchPasteInsertsAtCursor(t *testing.T) {
	a := searchApp(t, "abc entry")
	tapKey(a, ctrlR)
	typeKey(a, "entry")
	tapKey(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("P"), Paste: true})
	wantInput(t, a, "abc Pentry")
}

func TestSearchCtrlD(t *testing.T) {
	a := searchApp(t, "abc")
	tapKey(a, ctrlR)
	typeKey(a, "b")
	tapKey(a, ctrl(tea.KeyCtrlD))
	wantInput(t, a, "ac")
	b := searchApp(t, "abc")
	tapKey(b, ctrlR)
	typeKey(b, "zz")
	tapKey(b, ctrl(tea.KeyCtrlD))
	if b.search != nil || !b.exitArmed {
		t.Fatal("search not ended or exit not armed")
	}
}

func TestSearchOtherKeyAcceptsThenActs(t *testing.T) {
	a := searchApp(t, "abc")
	tapKey(a, ctrlR)
	typeKey(a, "b")
	tapKey(a, ctrl(tea.KeyCtrlE))
	wantCursor(t, a, 3)
	if a.search != nil {
		t.Fatal("search active")
	}
}

func TestSearchClipboardTextAccepts(t *testing.T) {
	a := searchApp(t, "entry")
	typeKey(a, "dr")
	tapKey(a, ctrlR)
	typeKey(a, "ent")
	wantCursor(t, a, 0)
	a.disarmOnInputChange(func() tea.Cmd { a.input.InsertString("CLIP"); return nil })
	wantInput(t, a, "CLIPentry")
	if a.search != nil {
		t.Fatal("search active")
	}
	undo(a)
	wantInput(t, a, "entry")
	undo(a)
	wantInput(t, a, "dr")
}

func TestSearchUnrelatedMessageKeepsSearch(t *testing.T) {
	a := searchApp(t, "entry")
	tapKey(a, ctrlR)
	typeKey(a, "ent")
	a.disarmOnInputChange(func() tea.Cmd { return nil })
	if a.search == nil {
		t.Fatal("search ended")
	}
}

func TestSearchQuestionCancels(t *testing.T) {
	a := searchApp(t, "entry")
	typeKey(a, "dr")
	tapKey(a, ctrlR)
	typeKey(a, "ent")
	a.ask(&question{lines: []string{"ok?"}, yes: func(*App) tea.Cmd { return nil }, no: func(*App) tea.Cmd { return nil }})
	wantInput(t, a, "dr")
	if a.search != nil || a.question == nil {
		t.Fatal("search not cancelled or question not open")
	}
	tapKey(a, ctrlR)
	if a.search != nil {
		t.Fatal("search started under a question")
	}
}

func TestSearchDrawerOpenCancels(t *testing.T) {
	a := chatApp(t)
	addTurn(a, "t1", 1, "done", "hello", "answer")
	a.history.add("hello")
	typeKey(a, "dr")
	tapKey(a, ctrlR)
	typeKey(a, "hel")
	a.openDrawer(0)
	wantInput(t, a, "dr")
	if a.search != nil {
		t.Fatal("search active")
	}
	tapKey(a, ctrlR)
	if a.search != nil {
		t.Fatal("search started under the drawer")
	}
}

func TestSearchPanelKeepsSearchAndEscCancelsOnly(t *testing.T) {
	a := searchApp(t, "entry")
	tapKey(a, ctrlR)
	typeKey(a, "ent")
	a.panel = []string{"panel"}
	if a.search == nil {
		t.Fatal("search ended")
	}
	tapKey(a, keyOf(tea.KeyEsc))
	if a.search != nil || len(a.panel) != 1 {
		t.Fatalf("search %v panel %v", a.search, a.panel)
	}
}

func TestSearchOnPanelStarts(t *testing.T) {
	a := searchApp(t, "entry")
	a.panel = []string{"panel"}
	tapKey(a, ctrlR)
	if a.search == nil {
		t.Fatal("search did not start")
	}
	typeKey(a, "ent")
	tapKey(a, keyOf(tea.KeyEsc))
	if len(a.panel) != 1 {
		t.Fatal("panel left")
	}
}

func TestSearchApplicationClearCancelsWithoutDraft(t *testing.T) {
	a := searchApp(t, "entry")
	typeKey(a, "draft")
	tapKey(a, ctrlR)
	typeKey(a, "ent")
	a.onSubmit(submitMsg{turnID: "t1", sub: submission{input: "hello"}})
	if a.search != nil {
		t.Fatal("search active")
	}
	wantInput(t, a, "")
	undo(a)
	wantInput(t, a, "")
}

func TestKeyHelpListsCtrlR(t *testing.T) {
	for _, l := range keyHelp {
		if strings.HasPrefix(l, "Ctrl+R") {
			return
		}
	}
	t.Fatal("keyHelp does not list Ctrl+R")
}

func TestSearchCombiningAccentDoesNotFindPrecomposed(t *testing.T) {
	a := searchApp(t, "caf\u00e9 au lait")
	tapKey(a, ctrlR)
	typeKey(a, "e\u0301")
	wantNotice(t, a, "(failing reverse-i-search)`e\u0301': ")
	wantInput(t, a, "")
}

func TestSearchFailingLetterKeepsPreviewCursor(t *testing.T) {
	a := searchApp(t, "ab xx ab")
	tapKey(a, ctrlR)
	typeKey(a, "ab")
	wantCursor(t, a, 6)
	typeKey(a, "z")
	wantNotice(t, a, "(failing reverse-i-search)`abz': ")
	wantInput(t, a, "ab xx ab")
	wantCursor(t, a, 6)
}

func TestSearchSingleLetterGoesToOlderNotNewer(t *testing.T) {
	a := searchApp(t, "xfoo old", "xbar mid", "xfoo new")
	tapKey(a, ctrlR)
	typeKey(a, "x")
	wantInput(t, a, "xfoo new")
	tapKey(a, ctrlR)
	tapKey(a, ctrlR)
	wantInput(t, a, "xfoo old")
	// the preview is the oldest; "xb" is only in a newer entry, which is not
	// searched, so the search fails and the preview stays
	typeKey(a, "b")
	wantInput(t, a, "xfoo old")
	wantNotice(t, a, "(failing reverse-i-search)`xb': ")
	tapKey(a, keyOf(tea.KeyBackspace))
	// from "xfoo new" a single further letter finds the older entry only
	b := searchApp(t, "fa old", "zz", "fb new")
	tapKey(b, ctrlR)
	typeKey(b, "f")
	wantInput(t, b, "fb new")
	typeKey(b, "a")
	wantInput(t, b, "fa old")
}

func TestSearchAcceptedMultiRowPreviewWalksRowsThenOlder(t *testing.T) {
	a := searchApp(t, "older", "first row\nsecond foo row")
	tapKey(a, ctrlR)
	typeKey(a, "foo")
	tapKey(a, keyOf(tea.KeyEnter))
	wantInput(t, a, "first row\nsecond foo row")
	tapKey(a, ctrlP) // from the second row: to the first
	wantInput(t, a, "first row\nsecond foo row")
	tapKey(a, ctrlP)
	wantInput(t, a, "older")
}

func TestSearchPreviewHoldingAtOpensNoList(t *testing.T) {
	a := searchApp(t, "see @ma", "other")
	tapKey(a, ctrlR)
	typeKey(a, "@ma")
	wantInput(t, a, "see @ma")
	if a.fileListOpen() {
		t.Fatal("file list open on a preview")
	}
	tapKey(a, keyOf(tea.KeyEnter))
	if a.fileListOpen() {
		t.Fatal("file list open after accepting")
	}
}

func TestSearchCancelRestoresCommandSelectionAndWalk(t *testing.T) {
	a := historyWithHelp(t)
	typeRunes(a, "/r")
	matches := commandListMatches("/r")
	idx := slices.IndexFunc(matches, func(c commandEntry) bool { return c.name == "release" })
	if idx < 1 {
		t.Fatalf("/release is not a later entry of the /r list: %v", matches)
	}
	for range idx + 1 {
		tapKey(a, keyOf(tea.KeyDown))
	}
	selected := func() string { return matches[a.commandListSel()].name }
	if selected() != "release" {
		t.Fatalf("selected %q before the search", selected())
	}
	tapKey(a, ctrlR)
	typeKey(a, "p")
	tapKey(a, keyOf(tea.KeyEsc))
	wantInput(t, a, "/r")
	if !a.commandListOpen() || selected() != "release" {
		t.Fatalf("list open %v, selected %q", a.commandListOpen(), selected())
	}
	// the same after Ctrl+P and Ctrl+N back to the draft
	tapKey(a, ctrlP)
	tapKey(a, ctrlN)
	tapKey(a, ctrlR)
	typeKey(a, "p")
	tapKey(a, keyOf(tea.KeyEsc))
	wantInput(t, a, "/r")
	if !a.commandListOpen() || selected() != "release" {
		t.Fatalf("after a walk: list open %v, selected %q", a.commandListOpen(), selected())
	}
}

func TestSearchCancelledOnRecalledHelpLeavesWalk(t *testing.T) {
	a := historyWithHelp(t)
	tapKey(a, ctrlP)
	tapKey(a, ctrlP)
	wantInput(t, a, "/help")
	tapKey(a, ctrlR)
	typeKey(a, "last")
	tapKey(a, keyOf(tea.KeyEsc))
	wantInput(t, a, "/help")
	if a.commandListOpen() {
		t.Fatal("list open on a recalled entry")
	}
	tapKey(a, ctrlP)
	wantInput(t, a, "a prompt")
	tapKey(a, ctrlN)
	tapKey(a, ctrlN)
	tapKey(a, ctrlN)
	wantInput(t, a, "")
}

func TestSearchCancelRestoresFileSelection(t *testing.T) {
	for _, gone := range []bool{false, true} {
		a := offlineApp(t)
		submitOffline(a, "older")
		typeRunes(a, "see @ma")
		answer(a, "ma", entries("main.go", "make.go", "map.go"), false, nil)
		tapKey(a, keyOf(tea.KeyDown))
		tapKey(a, keyOf(tea.KeyDown))
		tapKey(a, keyOf(tea.KeyDown))
		chosen := a.files.entries[a.fileListSel()].Path
		if chosen == "main.go" {
			t.Fatal("the first entry is selected; the test needs another")
		}
		tapKey(a, ctrlR)
		typeKey(a, "old")
		if a.fileListOpen() {
			t.Fatal("file list open on a preview")
		}
		tapKey(a, keyOf(tea.KeyEsc))
		wantInput(t, a, "see @ma")
		fresh := entries("map.go", "make.go", "main.go")
		want := chosen
		if gone {
			fresh = entries("map.go", "main.go")
			want = "map.go"
			if chosen == "map.go" {
				fresh = entries("main.go", "make.go")
				want = "main.go"
			}
		}
		answer(a, "ma", fresh, false, nil)
		if !a.fileListOpen() || a.files.entries[a.fileListSel()].Path != want {
			t.Fatalf("gone=%v: selected %d of %v, want %s", gone, a.fileListSel(), a.files.entries, want)
		}
	}
}

func TestSearchDraftFileIsListedAfterEscAndSubmitted(t *testing.T) {
	for name, k := range map[string]tea.KeyMsg{"esc": keyOf(tea.KeyEsc), "ctrl+g": ctrl(tea.KeyCtrlG), "ctrl+c": ctrl(tea.KeyCtrlC)} {
		t.Run(name, func(t *testing.T) {
			a := searchApp(t, "older")
			typeKey(a, "dr ")
			a.insertAttachment("main.go", 10)
			tapKey(a, ctrlR)
			typeKey(a, "old")
			if len(a.attached.tokens) != 0 {
				t.Fatal("attached while a preview is shown")
			}
			tapKey(a, k)
			if len(a.attached.tokens) != 1 || !strings.Contains(ansi.Strip(a.View()), "main.go") {
				t.Fatalf("file not listed after %s:\n%s", name, a.View())
			}
			if got := a.attached.paths(); !slices.Equal(got, []string{"main.go"}) {
				t.Fatalf("a submit would send %v", got)
			}
		})
	}
}

func TestSearchRefusedUnderEveryOtherOwner(t *testing.T) {
	owners := map[string]func(t *testing.T, a *App){
		"reason prompt": func(t *testing.T, a *App) {
			runCmd(t, a, openReasonForm(a, []string{"release?"}, &overridePrompt{turn: "t1"}))
		},
		"chooser":    func(t *testing.T, a *App) { a.conv = &convChooser{sel: -1} },
		"apply form": func(t *testing.T, a *App) { a.applyForm = &applyForm{turn: "t1", changeSet: "cs1"} },
	}
	for name, open := range owners {
		t.Run(name, func(t *testing.T) {
			a := chatApp(t)
			a.history.add("entry")
			open(t, a)
			a.Update(ctrlR)
			if a.search != nil {
				t.Fatalf("search started under the %s", name)
			}
		})
	}
	t.Run("colour apply form", func(t *testing.T) {
		a := colourApplyRig(t, &applyEngine{})
		a.history.add("entry")
		a.Update(ctrlR)
		if a.search != nil {
			t.Fatal("search started under the Huh form")
		}
	})
	t.Run("confirmation", func(t *testing.T) {
		a := chatApp(t)
		a.history.add("entry")
		a.confirm = &overridePrompt{turn: "t1"}
		a.Update(ctrlR)
		if a.search != nil {
			t.Fatal("search started under a confirmation")
		}
	})
}

func TestSearchCancelledWhenApplyPromptArrives(t *testing.T) {
	a, _ := applyRig(t, &applyEngine{})
	a.history.add("entry")
	typeRunes(a, "dr")
	a.Update(ctrlR)
	typeKey(a, "ent")
	runCmd(t, a, a.openApplyForm())
	if a.applyForm == nil {
		t.Fatalf("no apply prompt; refusal %q", a.refusal)
	}
	if a.search != nil {
		t.Fatal("search still active")
	}
	wantInput(t, a, "dr")
}

func TestSearchCancelledWhenConfirmationArrives(t *testing.T) {
	a := chatApp(t)
	a.history.add("entry")
	typeRunes(a, "dr")
	a.Update(ctrlR)
	typeKey(a, "ent")
	runCmd(t, a, openReasonForm(a, []string{"override turn t1?"}, &overridePrompt{turn: "t1"}))
	if a.confirm == nil {
		t.Fatal("no confirmation")
	}
	if a.search != nil {
		t.Fatal("search still active")
	}
	wantInput(t, a, "dr")
}

func TestSearchPanelFromACommandReplyKeepsSearch(t *testing.T) {
	a := searchApp(t, "entry")
	tapKey(a, ctrlR)
	typeKey(a, "ent")
	a.Update(whyMsg{gen: a.gen, id: "t9", turn: &wire.TurnReply{State: "open"}})
	if len(a.panel) == 0 {
		t.Fatal("no panel opened")
	}
	if a.search == nil {
		t.Fatal("search ended")
	}
	wantInput(t, a, "entry")
}

func TestSearchDrawerClickCancelsAndDrawerHasKeyboard(t *testing.T) {
	a := mouseApp(t)
	a.history.add("question t1")
	typeRunes(a, "dr")
	a.Update(ctrlR)
	typeKey(a, "question")
	x, y := where(t, a, "3 reviews")
	click(a, x+2, y)
	if a.search != nil {
		t.Fatal("search still active")
	}
	if !a.reviewsDrawer.IsOpen() {
		t.Fatal("drawer not open")
	}
	wantInput(t, a, "dr")
	a.Update(ctrlR)
	if a.search != nil {
		t.Fatal("search started under the drawer")
	}
}

func TestSearchAcceptSameTextIsStillOneStep(t *testing.T) {
	a := searchApp(t, "abc")
	typeKey(a, "abc")
	tapKey(a, ctrlR)
	typeKey(a, "b")
	tapKey(a, keyOf(tea.KeyEnter))
	undo(a)
	wantInput(t, a, "abc")
	wantCursor(t, a, 3)
}
