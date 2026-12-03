package tui

// The changes tab's selection, keys and view (v6 addendum 3): section 6,
// "Keys and view", and the two selection sentences of "List and titles".

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func keyPress(a *App, k tea.KeyType) { a.Update(tea.KeyMsg{Type: k}) }

func typeText(a *App, s string) { a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }

// keysApp is an app of the size showing the changes tab of n turns, each with
// one appliable path, turn i titled "change i". The newest is turn n.
func keysApp(t *testing.T, w, h, n int) *App {
	t.Helper()
	a := listApp(t, w, h)
	for i := 1; i <= n; i++ {
		addListTurn(a, i, fmt.Sprintf("change %d", i), listChangeSet(a, fmt.Sprint(i), "appliable", "pending"))
	}
	goTab(t, a, tabChanges)
	return a
}

// selectedTitle is the title of the row marked as selected on screen.
func selectedTitle(t *testing.T, a *App) string {
	t.Helper()
	var found []string
	for _, r := range bodyRows(a) {
		if strings.HasPrefix(r, "→") {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d selected title rows on screen: %q", len(found), found)
	}
	return strings.TrimSpace(found[0][len("→▸ "):])
}

func firstRowWith(rows []string, text string) int {
	for i, r := range rows {
		if strings.Contains(r, text) {
			return i
		}
	}
	return -1
}

func TestChangesSelectionByDefaultFollowsNewestInAnyArrivalOrder(t *testing.T) {
	for _, sz := range listSizes {
		for _, order := range [][]int{{1, 2, 3}, {3, 2, 1}} {
			a := listApp(t, sz.w, sz.h)
			for n := 1; n <= 3; n++ {
				addListTurn(a, n, fmt.Sprintf("change %d", n), nil)
			}
			for _, n := range order {
				id := listTurnID(n)
				ti := a.state.Turns[id]
				ti.ChangeSet = listChangeSet(a, fmt.Sprint(n), "appliable", "pending")
				a.state.Turns[id] = ti
				a.Update(tickMsg{})
			}
			goTab(t, a, tabChanges)
			if got := selectedTitle(t, a); got != "change 3" {
				t.Errorf("%dx%d order %v: selected %q, want the newest", sz.w, sz.h, order, got)
			}
		}
	}
}

func TestChangesSelectionChosenStaysWhenANewerEntryAppears(t *testing.T) {
	for _, sz := range listSizes {
		a := keysApp(t, sz.w, sz.h, 3)
		keyPress(a, tea.KeyDown)
		if got := selectedTitle(t, a); got != "change 2" {
			t.Fatalf("%dx%d: after down selected %q", sz.w, sz.h, got)
		}
		addListTurn(a, 4, "change 4", listChangeSet(a, "4", "appliable", "pending"))
		a.Update(tickMsg{})
		rows := bodyRows(a)
		if !strings.Contains(rows[0], "change 4") || strings.HasPrefix(rows[0], "→") {
			t.Errorf("%dx%d: the new entry is not at the top unselected: %q", sz.w, sz.h, rows[0])
		}
		if got := selectedTitle(t, a); got != "change 2" {
			t.Errorf("%dx%d: selected %q after a newer entry appeared, want change 2", sz.w, sz.h, got)
		}
	}
}

func TestChangesUpDownMoveSelectionAndStopAtTheEnds(t *testing.T) {
	for _, sz := range listSizes {
		a := keysApp(t, sz.w, sz.h, 3)
		keyPress(a, tea.KeyUp)
		if got := selectedTitle(t, a); got != "change 3" {
			t.Errorf("%dx%d: up on the newest selected %q", sz.w, sz.h, got)
		}
		keyPress(a, tea.KeyDown)
		keyPress(a, tea.KeyDown)
		keyPress(a, tea.KeyDown)
		if got := selectedTitle(t, a); got != "change 1" {
			t.Errorf("%dx%d: down past the oldest selected %q", sz.w, sz.h, got)
		}
		keyPress(a, tea.KeyUp)
		if got := selectedTitle(t, a); got != "change 2" {
			t.Errorf("%dx%d: up selected %q", sz.w, sz.h, got)
		}
		// With a multi-line input in progress as well.
		typeText(a, "one")
		a.Update(altEnter)
		typeText(a, "two")
		keyPress(a, tea.KeyUp)
		if got := selectedTitle(t, a); got != "change 3" {
			t.Errorf("%dx%d: up with a multi-line input selected %q", sz.w, sz.h, got)
		}
		if v := a.input.Value(); v != "one\ntwo" {
			t.Errorf("%dx%d: input %q changed", sz.w, sz.h, v)
		}
	}
}

func TestChangesDownScrollsByTheLeastToShowTheTitle(t *testing.T) {
	a := keysApp(t, 80, 24, 12)
	height := a.bodyHeight()
	for i := 0; i < 11; i++ {
		keyPress(a, tea.KeyDown)
		rows := bodyRows(a)
		row := firstRowWith(rows, "→")
		if row < 0 {
			t.Fatalf("step %d: the selected title is not in view", i)
		}
		if a.cScroll > 0 && row != height-1 {
			t.Errorf("step %d: scrolled more than needed: title on row %d of %d", i, row, height)
		}
	}
	for i := 0; i < 11; i++ {
		keyPress(a, tea.KeyUp)
		if firstRowWith(bodyRows(a), "→") < 0 {
			t.Fatalf("up step %d: the selected title is not in view", i)
		}
	}
	if a.cScroll != 0 {
		t.Errorf("scroll %d after returning to the newest", a.cScroll)
	}
}

func TestChangesEnterExpandsCollapsesAndLeavesTextAlone(t *testing.T) {
	for _, sz := range listSizes {
		a := keysApp(t, sz.w, sz.h, 2)
		keyPress(a, tea.KeyEnter)
		if r := bodyRows(a)[0]; !strings.HasPrefix(r, "→▾ ") {
			t.Fatalf("%dx%d: enter did not expand: %q", sz.w, sz.h, r)
		}
		if !a.entryExpanded(listTurnID(2)) || a.entryExpanded(listTurnID(1)) {
			t.Errorf("%dx%d: wrong entry expanded", sz.w, sz.h)
		}
		keyPress(a, tea.KeyEnter)
		if r := bodyRows(a)[0]; !strings.HasPrefix(r, "→▸ ") {
			t.Errorf("%dx%d: enter did not collapse: %q", sz.w, sz.h, r)
		}
		// Only spaces: nothing.
		typeText(a, "  ")
		keyPress(a, tea.KeyEnter)
		if a.entryExpanded(listTurnID(2)) || a.input.Value() != "  " {
			t.Errorf("%dx%d: enter on spaces changed something (input %q)", sz.w, sz.h, a.input.Value())
		}
		// Text: submitted as on every tab, no entry changed.
		a.clearInput()
		typeText(a, "hello")
		keyPress(a, tea.KeyEnter)
		if a.entryExpanded(listTurnID(2)) || a.entryExpanded(listTurnID(1)) {
			t.Errorf("%dx%d: enter with text changed an entry", sz.w, sz.h)
		}
		if a.refusal == "" {
			t.Errorf("%dx%d: enter with text did not try to submit it", sz.w, sz.h)
		}
	}
}

func TestChangesEnterByExpandingMakesTheSelectionChosen(t *testing.T) {
	a := keysApp(t, 80, 24, 3)
	keyPress(a, tea.KeyEnter)
	addListTurn(a, 4, "change 4", listChangeSet(a, "4", "appliable", "pending"))
	a.Update(tickMsg{})
	if got := selectedTitle(t, a); got != "change 3" {
		t.Errorf("selected %q after a newer entry, want change 3", got)
	}
}

func TestChangesPagingKeepsSelectionAndHomeEndReachTheEnds(t *testing.T) {
	for _, sz := range listSizes {
		a := keysApp(t, sz.w, sz.h, 20)
		height := a.bodyHeight()
		total := len(a.changesRows())
		keyPress(a, tea.KeyPgDown)
		if a.cScroll != height-1 {
			t.Errorf("%dx%d: pgdn moved to %d, want %d", sz.w, sz.h, a.cScroll, height-1)
		}
		if a.selectedEntry() != listTurnID(20) {
			t.Errorf("%dx%d: pgdn changed the selection", sz.w, sz.h)
		}
		keyPress(a, tea.KeyPgUp)
		if a.cScroll != 0 {
			t.Errorf("%dx%d: pgup moved to %d", sz.w, sz.h, a.cScroll)
		}
		keyPress(a, tea.KeyEnd)
		if a.cScroll != total-height {
			t.Errorf("%dx%d: end moved to %d, want %d", sz.w, sz.h, a.cScroll, total-height)
		}
		keyPress(a, tea.KeyHome)
		if a.cScroll != 0 {
			t.Errorf("%dx%d: home moved to %d", sz.w, sz.h, a.cScroll)
		}
		// With text in the input they are the input's keys.
		keyPress(a, tea.KeyEnd)
		a.clearInput()
		typeText(a, "abc")
		keyPress(a, tea.KeyHome)
		if inputOffset(a.input) != 0 {
			t.Errorf("%dx%d: home with text left the cursor at %d", sz.w, sz.h, inputOffset(a.input))
		}
		if a.cScroll != total-height {
			t.Errorf("%dx%d: home with text scrolled the list", sz.w, sz.h)
		}
	}
}

func TestChangesScrollPercentage(t *testing.T) {
	a := keysApp(t, 80, 24, 2)
	if v := a.View(); !strings.Contains(v, "100%") {
		t.Errorf("a list that fits is not 100%%:\n%s", v)
	}
	a = keysApp(t, 80, 24, 20)
	if v := a.View(); !strings.Contains(v, " 0%") {
		t.Errorf("the top is not 0%%:\n%s", v)
	}
	keyPress(a, tea.KeyEnd)
	if v := a.View(); !strings.Contains(v, "100%") {
		t.Errorf("the bottom is not 100%%:\n%s", v)
	}
	keyPress(a, tea.KeyEnter) // expanding rewraps: the percentage is of the rows as drawn
	rows := a.changesRows()
	first := min(a.cScroll, max(len(rows)-a.bodyHeight(), 0))
	if want := fmt.Sprintf("%d%%", scrollPercent(len(rows), a.bodyHeight(), first)); !strings.Contains(a.View(), want) {
		t.Errorf("percentage %s not shown", want)
	}
}

func TestChangesKeysAreNotTakenFromModesThatOwnTheKeyboard(t *testing.T) {
	a := keysApp(t, 80, 24, 3)
	a.panel = []string{"a panel"}
	keyPress(a, tea.KeyDown)
	keyPress(a, tea.KeyEnter)
	if a.entryExpanded(listTurnID(3)) || a.cChosen != "" {
		t.Errorf("a panel did not keep its keys: chosen %q", a.cChosen)
	}
	a.panel = nil
	a.confirm = &releasePrompt{pool: "default"}
	keyPress(a, tea.KeyDown)
	if a.cChosen != "" {
		t.Errorf("a confirm form lost its keys")
	}
	a.confirm = nil
	a.applyForm = &applyForm{turn: listTurnID(3)}
	if a.applyForm == nil {
		t.Fatalf("the apply form did not open: %q", a.refusal)
	}
	keyPress(a, tea.KeyDown)
	keyPress(a, tea.KeyEnter)
	if a.cChosen != "" || a.entryExpanded(listTurnID(3)) {
		t.Errorf("the apply form lost its keys")
	}
}

func TestChangesCommandListKeepsUpAndDownAt80x24(t *testing.T) {
	a := keysApp(t, 80, 24, 3)
	typeText(a, "/")
	if !a.commandListOpen() {
		t.Fatal("the command list did not open")
	}
	keyPress(a, tea.KeyDown)
	if a.cChosen != "" {
		t.Errorf("down with the command list open chose an entry")
	}
}

func TestChangesExpansionSurvivesTabsAndConversationsSelectionResets(t *testing.T) {
	a := keysApp(t, 80, 24, 3)
	keyPress(a, tea.KeyDown)
	keyPress(a, tea.KeyEnter)
	goTab(t, a, tabChat)
	goTab(t, a, tabChanges)
	if !a.entryExpanded(listTurnID(2)) {
		t.Error("the entry was collapsed by switching tabs")
	}
	ids := []string{listTurnID(1), listTurnID(2), listTurnID(3)}
	a.openConversation("conv-b", nil)
	a.openConversation("conv-a", ids)
	if !a.entryExpanded(listTurnID(2)) {
		t.Error("the entry was collapsed by opening another conversation")
	}
	if got := a.selectedEntry(); got != listTurnID(3) {
		t.Errorf("returning selected %s, want the newest", got)
	}
}

func TestChangesChosenEntryLeavingTheScopeReturnsToDefault(t *testing.T) {
	a := keysApp(t, 80, 24, 3)
	keyPress(a, tea.KeyDown)
	delete(a.state.Scope.Turns, listTurnID(2))
	a.Update(tickMsg{})
	if got := a.selectedEntry(); got != listTurnID(3) || a.cChosen != "" {
		t.Errorf("selected %s chosen %q, want the default newest", got, a.cChosen)
	}
}

func TestChangesCommandNamingTheSelectedEntryChoosesIt(t *testing.T) {
	a := keysApp(t, 80, 24, 3)
	keyPress(a, tea.KeyDown)
	if got := a.commandTurn(); got != listTurnID(2) {
		t.Errorf("/apply names %s, want the selected entry's turn", got)
	}
	goTab(t, a, tabChat)
	if got := a.commandTurn(); got != a.changesTurn() {
		t.Errorf("on the chat tab /apply names %s, want the turn on screen", got)
	}
}

// viewApp is an app of the size with n turns, the second oldest expanded
// rows... every entry expanded so the list is tall; the selected one chosen.
func expandedApp(t *testing.T, w, h, n int) *App {
	t.Helper()
	a := keysApp(t, w, h, n)
	for i := 1; i <= n; i++ {
		a.setEntryExpanded(listTurnID(i), true)
	}
	a.Update(tickMsg{})
	return a
}

func TestChangesViewKeepsTheSelectedTitleOnItsRow(t *testing.T) {
	// Each of these leaves the selected title line on the third row.
	changes := map[string]func(a *App){
		"a new entry appearing above": func(a *App) {
			addListTurn(a, 99, "newest", listChangeSet(a, "99", "appliable", "pending"))
		},
		"a description rewrapping": func(a *App) {
			ti := a.state.Turns[listTurnID(10)]
			ti.ChangeSet.State = "conflict"
			a.state.Turns[listTurnID(10)] = ti
		},
		"a diff arriving in an entry above": func(a *App) {
			a.setEntryExpanded(listTurnID(10), false)
			a.setEntryExpanded(listTurnID(10), true)
		},
	}
	for name, change := range changes {
		for _, sz := range listSizes {
			a := expandedApp(t, sz.w, sz.h, 12)
			for i := 0; i < 3; i++ {
				keyPress(a, tea.KeyDown)
			}
			// Put the selected title on the third row of the view.
			a.cScroll = a.cSnap.starts[a.cSnap.index(a.cChosen)] - 2
			a.resyncChangesView()
			if r := firstRowWith(bodyRows(a), "→"); r != 2 {
				t.Fatalf("%s %dx%d: setup put the title on row %d", name, sz.w, sz.h, r)
			}
			change(a)
			a.Update(tickMsg{})
			if r := firstRowWith(bodyRows(a), "→"); r != 2 {
				t.Errorf("%s %dx%d: the title is on row %d, want 2", name, sz.w, sz.h, r)
			}
		}
	}
}

func TestChangesViewKeepsTheSelectedTitleOnItsRowAcrossAResize(t *testing.T) {
	a := expandedApp(t, 100, 30, 12)
	for i := 0; i < 3; i++ {
		keyPress(a, tea.KeyDown)
	}
	a.cScroll = a.cSnap.starts[a.cSnap.index(a.cChosen)] - 2
	a.resyncChangesView()
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	if r := firstRowWith(bodyRows(a), "→"); r != 2 {
		t.Errorf("after the resize the title is on row %d, want 2", r)
	}
}

func TestChangesViewKeepsTheSameInteriorRowFirstWhenTheSelectionIsOutOfView(t *testing.T) {
	for _, sz := range listSizes {
		a := expandedApp(t, sz.w, sz.h, 12)
		// The selection is the newest entry; scroll its title out of view, to
		// an interior row of an entry far below.
		keyPress(a, tea.KeyPgDown)
		keyPress(a, tea.KeyPgDown)
		rows := a.changesRows()
		first := rows[a.cScroll]
		if first == "" || strings.HasPrefix(first, "→") {
			a.cScroll++
			a.resyncChangesView()
			first = rows[a.cScroll]
		}
		if r := firstRowWith(bodyRows(a)[:1], strings.TrimSpace(first)); r != 0 {
			t.Fatalf("%dx%d: setup", sz.w, sz.h)
		}
		before := a.cScroll
		// A newer entry appears above, and an entry far above the view expands
		// differently: the rows move, the first row stays.
		addListTurn(a, 99, "newest of all", listChangeSet(a, "99", "appliable", "pending", "pending"))
		a.Update(tickMsg{})
		if got := bodyRows(a)[0]; got != first {
			t.Errorf("%dx%d: first row %q, want the same row %q (scroll was %d)", sz.w, sz.h, got, first, before)
		}
		// A resize.
		a.Update(tea.WindowSizeMsg{Width: sz.w + 7, Height: sz.h})
		if got := strings.TrimSpace(bodyRows(a)[0]); got == "" {
			t.Errorf("%dx%d: blank first row after the resize", sz.w, sz.h)
		}
	}
}
