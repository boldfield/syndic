package tui

// The changes tab's selection, keys and view (v6 addendum 3): section 6,
// "Keys and view", and the two selection sentences of "List and titles".

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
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

func TestChangesExpansionSurvivesTabsAndConversationsSelectionResets(t *testing.T) {
	a := keysApp(t, 80, 24, 3)
	keyPress(a, tea.KeyDown)
	keyPress(a, tea.KeyEnter)
	expanded := func(when string) {
		t.Helper()
		rows := bodyRows(a)
		i := firstRowWith(rows, "change 2")
		if i < 0 || !strings.HasPrefix(rows[i], "→▾ ") {
			t.Errorf("%s: the change 2 row reads %q, want it expanded and selected", when, rows)
		}
	}
	expanded("before")
	goTab(t, a, tabChat)
	goTab(t, a, tabChanges)
	expanded("after switching tabs")
	ids := []string{listTurnID(1), listTurnID(2), listTurnID(3)}
	a.openConversation("conv-b", nil)
	a.openConversation("conv-a", ids)
	rows := bodyRows(a)
	if i := firstRowWith(rows, "change 2"); i < 0 || !strings.HasPrefix(rows[i], " ▾ ") {
		t.Errorf("after returning the change 2 row reads %q, want it expanded and not selected", rows)
	}
	if got := selectedTitle(t, a); got != "change 3" {
		t.Errorf("returning selected %q, want the newest", got)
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

// modeState is what a mode that owns the keyboard leaves of the app after
// keys: which modes are open, the input, and whether an entry was chosen or
// changed.
func modeState(a *App) string {
	return fmt.Sprint(a.applyForm != nil, a.question != nil, a.confirm != nil, a.conv != nil, len(a.panel), a.input.Value(), a.refusal)
}

// TestChangesKeysAreNotTakenFromModesThatOwnTheKeyboard opens each mode as
// built on the changes tab and, as a control, on the chat tab, presses up,
// down and enter on both, and requires the same outcome with no entry chosen
// or changed on the changes tab.
func TestChangesKeysAreNotTakenFromModesThatOwnTheKeyboard(t *testing.T) {
	yes := func(*App) tea.Cmd { return nil }
	type mode struct {
		name  string
		build func(t *testing.T, tabWanted tab) *App
	}
	onKeys := func(open func(a *App)) func(t *testing.T, tabWanted tab) *App {
		return func(t *testing.T, tabWanted tab) *App {
			a := keysApp(t, 80, 24, 3)
			goTab(t, a, tabWanted)
			open(a)
			return a
		}
	}
	ws := "/ws/here"
	modes := []mode{
		{"a panel in place of the tab", onKeys(func(a *App) { a.panel = []string{"a panel"} })},
		{"a confirm form", onKeys(func(a *App) { a.confirm = &releasePrompt{pool: "default"} })},
		{"a question", onKeys(func(a *App) { a.ask(&question{lines: []string{"proceed?"}, yes: yes, no: yes}) })},
		{"the conversation chooser", onKeys(func(a *App) {
			a.conv = &convChooser{loaded: true, items: []wire.ConversationSummary{
				{ID: "aaaaaaaa11", Workspace: &ws, TurnCount: 1, Preview: "alpha"},
				{ID: "bbbbbbbb22", Workspace: &ws, TurnCount: 2, Preview: "beta"},
			}}
		})},
		{"the apply form", func(t *testing.T, tabWanted tab) *App {
			a, _ := applyRig(t, &applyEngine{})
			a.setEntryExpanded("t1", false)
			goTab(t, a, tabWanted)
			openApply(t, a)
			return a
		}},
	}
	for _, m := range modes {
		for _, key := range []tea.KeyType{tea.KeyUp, tea.KeyDown, tea.KeyEnter} {
			a := m.build(t, tabChanges)
			control := m.build(t, tabChat)
			before, chosen := a.entryExpanded(a.selectedEntry()), a.cChosen
			keyPress(a, key)
			keyPress(control, key)
			if a.cChosen != chosen || a.entryExpanded(a.selectedEntry()) != before {
				t.Errorf("%s, key %v: an entry was selected or changed (chosen %q, was %q)", m.name, key, a.cChosen, chosen)
			}
			if got, want := modeState(a), modeState(control); got != want {
				t.Errorf("%s, key %v: left %s on the changes tab, %s on the chat tab", m.name, key, got, want)
			}
		}
	}
}

func TestChangesCommandListKeepsUpAndDownAt80x24AndDoesNotOpenAt40x24(t *testing.T) {
	a := keysApp(t, 80, 24, 3)
	typeText(a, "/")
	if !a.commandListOpen() {
		t.Fatal("the command list did not open at 80x24")
	}
	marked := func() string {
		var found []string
		for _, r := range viewRows(a) {
			if strings.Contains(r, "› ") {
				found = append(found, r)
			}
		}
		if len(found) != 1 {
			t.Fatalf("%d marked command rows: %q", len(found), found)
		}
		return found[0]
	}
	title := selectedTitle(t, a)
	keyPress(a, tea.KeyDown)
	first := marked()
	keyPress(a, tea.KeyDown)
	second := marked()
	if first == second {
		t.Errorf("down did not move the marked command: %q", first)
	}
	keyPress(a, tea.KeyUp)
	if got := marked(); got != first {
		t.Errorf("up marked %q, want %q", got, first)
	}
	if a.cChosen != "" || selectedTitle(t, a) != title {
		t.Errorf("up and down with the command list open moved the selected title off %q", title)
	}
	a = keysApp(t, 40, 24, 3)
	typeText(a, "/")
	if a.commandListOpen() {
		t.Errorf("the command list opened at 40x24")
	}
	if strings.Contains(a.View(), "/apply") {
		t.Errorf("a command list is drawn at 40x24:\n%s", a.View())
	}
}

func TestChangesEntryIsCollapsedAfterTheTUIRestarts(t *testing.T) {
	for _, sz := range listSizes {
		a := keysApp(t, sz.w, sz.h, 2)
		keyPress(a, tea.KeyEnter)
		if r := bodyRows(a)[0]; !strings.HasPrefix(r, "→▾ ") {
			t.Fatalf("%dx%d: enter did not expand: %q", sz.w, sz.h, r)
		}
		restarted := keysApp(t, sz.w, sz.h, 2)
		if r := bodyRows(restarted)[0]; !strings.HasPrefix(r, "→▸ ") {
			t.Errorf("%dx%d: after a restart the entry reads %q, want collapsed", sz.w, sz.h, r)
		}
	}
}

// TestChangesEveryRowIsReachableAndPagingMovesTheDrawnRows checks the paging
// and home/end keys on the rows drawn on screen.
func TestChangesEveryRowIsReachableAndPagingMovesTheDrawnRows(t *testing.T) {
	for _, sz := range listSizes {
		a := keysApp(t, sz.w, sz.h, 20)
		height := a.bodyHeight()
		full := a.changesRows()
		same := func(got, want string) bool { return strings.TrimRight(got, " ") == strings.TrimRight(want, " ") }
		if rows := bodyRows(a); !same(rows[0], full[0]) {
			t.Errorf("%dx%d: the first row is %q, want %q", sz.w, sz.h, rows[0], full[0])
		}
		keyPress(a, tea.KeyPgDown)
		if rows := bodyRows(a); !same(rows[0], full[height-1]) || selectedEntryOnScreen(rows) {
			t.Errorf("%dx%d: pgdn put %q first with the selected title in view, want row %d %q first", sz.w, sz.h, rows[0], height-1, full[height-1])
		}
		if a.selectedEntry() != listTurnID(20) {
			t.Errorf("%dx%d: pgdn changed the selection", sz.w, sz.h)
		}
		keyPress(a, tea.KeyPgUp)
		if rows := bodyRows(a); !same(rows[0], full[0]) {
			t.Errorf("%dx%d: pgup put %q first", sz.w, sz.h, rows[0])
		}
		keyPress(a, tea.KeyEnd)
		if rows := bodyRows(a); !same(rows[len(rows)-1], full[len(full)-1]) {
			t.Errorf("%dx%d: end left %q last, want %q", sz.w, sz.h, rows[len(rows)-1], full[len(full)-1])
		}
		keyPress(a, tea.KeyHome)
		if rows := bodyRows(a); !same(rows[0], full[0]) {
			t.Errorf("%dx%d: home left %q first", sz.w, sz.h, rows[0])
		}
		if got := listRows(t, a); len(got) != len(full) {
			t.Errorf("%dx%d: %d of %d rows reachable", sz.w, sz.h, len(got), len(full))
		}
	}
}

// selectedEntryOnScreen reports whether a row of the view is a selected title.
func selectedEntryOnScreen(rows []string) bool {
	for _, r := range rows {
		if strings.HasPrefix(r, "→") {
			return true
		}
	}
	return false
}

// expandedApp is an app of the size with n turns, every entry expanded so the
// list is tall, the entry of turn n-6 chosen.
func expandedApp(t *testing.T, w, h, n int) *App {
	t.Helper()
	a := keysApp(t, w, h, n)
	for i := 1; i <= n; i++ {
		a.setEntryExpanded(listTurnID(i), true)
	}
	for i := 0; i < 6; i++ {
		keyPress(a, tea.KeyDown)
	}
	a.Update(tickMsg{})
	return a
}

// titleOnRow scrolls so that the selected title is on row r of the view.
func titleOnRow(t *testing.T, a *App, r int) {
	t.Helper()
	a.cScroll = a.cSnap.starts[a.cSnap.index(a.cChosen)] - r
	a.resyncChangesView()
	if got := firstRowWith(bodyRows(a), "→"); got != r {
		t.Fatalf("setup put the selected title on row %d, want %d", got, r)
	}
}

// forgetContents drops the loaded contents of the turn's paths from the cache.
func forgetContents(a *App, turn string) []wire.ChangeSetPathRecord {
	paths := a.state.Turns[turn].ChangeSet.Paths
	for _, p := range paths {
		delete(a.content.data, *p.BaseRef)
		delete(a.content.data, p.NewRef)
	}
	return paths
}

func TestChangesViewKeepsTheSelectedTitleOnItsRow(t *testing.T) {
	const above = 9 // an entry above the selected one, turn 6 of 12
	cases := []struct {
		name  string
		setup func(a *App) // before the title is placed
		do    func(a *App)
	}{
		{"a new entry appearing above", nil, func(a *App) {
			addListTurn(a, 99, "newest", listChangeSet(a, "99", "appliable", "pending"))
			a.Update(tickMsg{})
		}},
		{"a description rewrapping", nil, func(a *App) {
			ti := a.state.Turns[listTurnID(above)]
			ti.State = "overridden"
			ti.ChangeSet.State = "partial"
			ti.ChangeSet.Paths[0].Outcome = "applied"
			a.state.Turns[listTurnID(above)] = ti
			a.Update(tickMsg{})
		}},
		{"a diff arriving in an entry above", func(a *App) { forgetContents(a, listTurnID(above)) }, func(a *App) {
			// The scratch app holds the contents the engine would send.
			b := listApp(t, a.width, a.height)
			cs := listChangeSet(b, fmt.Sprint(above), "appliable", "pending")
			for _, p := range cs.Paths {
				a.Update(contentMsg{ref: *p.BaseRef, data: b.content.Get(*p.BaseRef).Data})
				a.Update(contentMsg{ref: p.NewRef, data: b.content.Get(p.NewRef).Data})
			}
		}},
	}
	for _, c := range cases {
		for _, sz := range listSizes {
			a := expandedApp(t, sz.w, sz.h, 12)
			if c.setup != nil {
				c.setup(a)
				a.Update(tickMsg{})
			}
			titleOnRow(t, a, 2)
			before := len(a.changesRows())
			c.do(a)
			if len(a.changesRows()) == before {
				t.Fatalf("%s %dx%d: the change left the rows as they were", c.name, sz.w, sz.h)
			}
			if r := firstRowWith(bodyRows(a), "→"); r != 2 {
				t.Errorf("%s %dx%d: the title is on row %d, want 2", c.name, sz.w, sz.h, r)
			}
		}
	}
}

// longPaths gives every path of the turns of an app a path of 73 characters,
// which fits a row at 100 columns and wraps at 80.
func longPaths(a *App, n int) {
	for i := 1; i <= n; i++ {
		ti := a.state.Turns[listTurnID(i)]
		for j := range ti.ChangeSet.Paths {
			ti.ChangeSet.Paths[j].Path = strings.Repeat(fmt.Sprintf("d%d/", i), 30)[:68] + fmt.Sprintf("%d.txt", j)
		}
		a.state.Turns[listTurnID(i)] = ti
	}
	a.Update(tickMsg{})
}

func TestChangesViewKeepsTheSelectedTitleOnItsRowAcrossAResize(t *testing.T) {
	a := expandedApp(t, 100, 30, 12)
	longPaths(a, 12)
	titleOnRow(t, a, 2)
	before := len(a.changesRows())
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	if len(a.changesRows()) == before {
		t.Fatal("the resize left the rows as they were")
	}
	if r := firstRowWith(bodyRows(a), "→"); r != 2 {
		t.Errorf("after the resize the title is on row %d, want 2", r)
	}
}

func TestChangesViewKeepsTheSelectedTitleWithinTheContentWhereRowTwoIsImpossible(t *testing.T) {
	for _, sz := range listSizes {
		a := expandedApp(t, sz.w, sz.h, 12)
		// The second oldest entry, with its title on row 2 and the rows of the
		// two oldest entries below it.
		for i := 0; i < 4; i++ {
			keyPress(a, tea.KeyDown)
		}
		titleOnRow(t, a, 2)
		// Collapsing both takes the rows from under the view.
		a.setEntryExpanded(listTurnID(1), false)
		a.setEntryExpanded(listTurnID(2), false)
		a.Update(tickMsg{})
		rows, full := bodyRows(a), a.changesRows()
		if r := firstRowWith(rows, "→"); r < 0 {
			t.Fatalf("%dx%d: the selected title left the view", sz.w, sz.h)
		}
		if strings.TrimRight(rows[len(rows)-1], " ") != strings.TrimRight(full[len(full)-1], " ") {
			t.Errorf("%dx%d: the view is not within the content: last row %q, list ends %q", sz.w, sz.h, rows[len(rows)-1], full[len(full)-1])
		}
	}
}

// entryRow is the row of the list, in the layout now, at the offset into the
// entry of the turn.
func entryRow(a *App, n, offset int) int {
	l := a.changesLayout()
	return l.starts[l.index(entryKey(listTurnID(n), a.state.Turns[listTurnID(n)]))] + offset
}

// viewAtRow puts row r of the list first in the view.
func viewAtRow(a *App, r int) {
	a.cScroll = r
	a.resyncChangesView()
}

func TestChangesViewKeepsTheSameInteriorRowFirstWhenTheSelectionIsOutOfView(t *testing.T) {
	const turn = 5 // an entry below the selected one, turn 6 of 12... of those listed after it
	for _, sz := range listSizes {
		// The changes hash line, the third row of an entry, is its own.
		a := expandedApp(t, sz.w, sz.h, 12)
		keyPress(a, tea.KeyUp) // the selection is the entry of turn 7, well above
		viewAtRow(a, entryRow(a, turn, 2))
		first := bodyRows(a)[0]
		if !strings.Contains(first, "changes ") || strings.HasPrefix(first, "→") || firstRowWith(bodyRows(a), "→") >= 0 {
			t.Fatalf("%dx%d: setup: first row %q, selected title in view: %v", sz.w, sz.h, first, firstRowWith(bodyRows(a), "→") >= 0)
		}
		// A newer entry appears above: the rows move, the first row stays.
		addListTurn(a, 99, "newest of all", listChangeSet(a, "99", "appliable", "pending", "pending"))
		a.Update(tickMsg{})
		if got := bodyRows(a)[0]; got != first {
			t.Errorf("%dx%d: first row %q, want the same row %q", sz.w, sz.h, got, first)
		}
		// A description above the view rewraps: the same.
		ti := a.state.Turns[listTurnID(11)]
		ti.State = "overridden"
		ti.ChangeSet.State = "partial"
		ti.ChangeSet.Paths[0].Outcome = "applied"
		a.state.Turns[listTurnID(11)] = ti
		a.Update(tickMsg{})
		if got := bodyRows(a)[0]; got != first {
			t.Errorf("%dx%d: after a rewrap the first row is %q, want %q", sz.w, sz.h, got, first)
		}
	}
}

func TestChangesViewFallsToTheEntrysTitleWhenTheFirstRowNoLongerExists(t *testing.T) {
	const turn = 5
	for _, sz := range listSizes {
		a := expandedApp(t, sz.w, sz.h, 12)
		keyPress(a, tea.KeyUp)
		viewAtRow(a, entryRow(a, turn, 1)) // the description row
		if first := bodyRows(a)[0]; !strings.Contains(first, "turn 0000000"+fmt.Sprint(turn)) {
			t.Fatalf("%dx%d: setup: first row %q", sz.w, sz.h, first)
		}
		// Its text changes: the row is gone, so its entry's title line is first.
		ti := a.state.Turns[listTurnID(turn)]
		ti.State = "overridden"
		ti.ChangeSet.State = "partial"
		ti.ChangeSet.Paths[0].Outcome = "applied"
		a.state.Turns[listTurnID(turn)] = ti
		a.Update(tickMsg{})
		if got, want := bodyRows(a)[0], fmt.Sprintf(" ▾ change %d", turn); !strings.HasPrefix(got, want) {
			t.Errorf("%dx%d: first row %q, want the title line %q", sz.w, sz.h, got, want)
		}
	}
	// The same on a resize, when the row's wrapped text no longer exists.
	a := expandedApp(t, 100, 30, 12)
	longPaths(a, 12)
	keyPress(a, tea.KeyUp)
	viewAtRow(a, entryRow(a, turn, 5))
	first := bodyRows(a)[0]
	if !strings.Contains(first, "d5/") {
		t.Fatalf("setup: first row %q is not of the long path", first)
	}
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	if got, want := bodyRows(a)[0], fmt.Sprintf(" ▾ change %d", turn); !strings.HasPrefix(got, want) {
		t.Errorf("after the resize first row %q, want %q", got, want)
	}
}
