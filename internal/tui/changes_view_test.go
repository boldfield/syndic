package tui

// The changes tab's selection, keys and view (v6 addendum 3): section 6, "Keys
// and view", and the two selection sentences of "List and titles". Each line
// is tested through the App at 80×24 and at 40×24 unless it names a size, and
// asserts the rows the App draws.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var (
	keyUp    = tea.KeyMsg{Type: tea.KeyUp}
	keyDown  = tea.KeyMsg{Type: tea.KeyDown}
	keyEnter = tea.KeyMsg{Type: tea.KeyEnter}
	keyEsc   = tea.KeyMsg{Type: tea.KeyEsc}
	keyPgUp  = tea.KeyMsg{Type: tea.KeyPgUp}
	keyPgDn  = tea.KeyMsg{Type: tea.KeyPgDown}
	keyHome  = tea.KeyMsg{Type: tea.KeyHome}
	keyEnd   = tea.KeyMsg{Type: tea.KeyEnd}
)

// viewApp is listApp on the changes tab with n entries, "change 1" the oldest
// and "change n" the newest, each appliable with one path, all collapsed.
func viewApp(t *testing.T, w, h, n int) *App {
	t.Helper()
	a := listApp(t, w, h)
	for i := 1; i <= n; i++ {
		addListTurn(a, i, fmt.Sprintf("change %d", i), listChangeSet(a, fmt.Sprint(i), "appliable", "pending"))
	}
	goTab(t, a, tabChanges)
	return a
}

// record is a turn record holding the change set, as a read of it replies.
func record(cs *wire.ChangeSetRecord) *wire.TurnReply {
	return &wire.TurnReply{State: "approved", Mode: "review", ChangeSet: cs}
}

// unmarked is a row with the selection mark in column 0 taken out, so two
// views can be compared whatever entry they show selected.
func unmarked(r string) string {
	if rest, ok := strings.CutPrefix(r, "→"); ok {
		return " " + rest
	}
	return r
}

// selectedRow is the row of the view holding the selected entry's title line,
// and that title; -1 when it is not on screen.
func selectedRow(a *App) (int, string) {
	for i, r := range bodyRows(a) {
		if rest, ok := strings.CutPrefix(ansi.Strip(r), "→"); ok {
			return i, strings.TrimSpace(strings.TrimLeft(rest, "▸▾"))
		}
	}
	return -1, ""
}

// selectedTitle is the selected entry's title as the view shows it, or "".
func selectedTitle(a *App) string {
	_, title := selectedRow(a)
	return title
}

// tabInfo is the scroll position at the tab bar's right.
func tabInfo(a *App) string {
	bar := strings.TrimRight(viewRows(a)[0], " ")
	return bar[strings.LastIndex(bar, " ")+1:]
}

// sameRows reports whether two views hold the same rows.
func sameRows(x, y []string) bool { return strings.Join(x, "\n") == strings.Join(y, "\n") }

func TestChangesSelectionByDefaultWhateverTheOrderRecordsArrive(t *testing.T) {
	for _, sz := range listSizes {
		for _, order := range [][]int{{3, 2, 1}, {1, 2, 3}} {
			a := listApp(t, sz.w, sz.h)
			for i := 1; i <= 3; i++ {
				addListTurn(a, i, fmt.Sprintf("change %d", i), nil)
			}
			for _, i := range order {
				landRead(a, listTurnID(i), 0, record(listChangeSet(a, fmt.Sprint(i), "appliable", "pending")))
			}
			goTab(t, a, tabChanges)
			if got := bodyRows(a)[0]; got != "→▸ change 3" || selectedTitle(a) != "change 3" {
				t.Errorf("%dx%d records in order %v: first row %q, selected %q; want the newest selected", sz.w, sz.h, order, got, selectedTitle(a))
			}
		}

		// After down, a newer entry appearing does not move the chosen selection.
		a := viewApp(t, sz.w, sz.h, 3)
		a.Update(keyDown)
		addListTurn(a, 4, "change 4", nil)
		landRead(a, listTurnID(4), 0, record(listChangeSet(a, "4", "appliable", "pending")))
		rows := bodyRows(a)
		if rows[0] != " ▸ change 4" || selectedTitle(a) != "change 2" {
			t.Errorf("%dx%d: after down and a new entry, first row %q and selected %q; want the new entry on top and change 2 selected:\n%s",
				sz.w, sz.h, rows[0], selectedTitle(a), strings.Join(rows, "\n"))
		}
	}
}

func TestChangesSelectionLeavingTheScopeReturnsToByDefault(t *testing.T) {
	for _, sz := range listSizes {
		a := viewApp(t, sz.w, sz.h, 3)
		a.Update(keyDown)
		if selectedTitle(a) != "change 2" {
			t.Fatalf("%dx%d: down selected %q", sz.w, sz.h, selectedTitle(a))
		}
		// The chosen entry leaves the scope: the selection is by default again,
		// and stays so when the entry comes back.
		delete(a.state.Scope.Turns, listTurnID(2))
		a.Update(tickMsg{})
		if selectedTitle(a) != "change 3" {
			t.Errorf("%dx%d: chosen entry gone, selected %q, want change 3", sz.w, sz.h, selectedTitle(a))
		}
		a.state.Scope.Turns[listTurnID(2)] = true
		addListTurn(a, 4, "change 4", nil)
		landRead(a, listTurnID(4), 0, record(listChangeSet(a, "4", "appliable", "pending")))
		if selectedTitle(a) != "change 4" {
			t.Errorf("%dx%d: by default again, a newer entry selected %q, want change 4", sz.w, sz.h, selectedTitle(a))
		}
	}
}

func TestChangesEnterExpandsCollapsesOrIsTheInputs(t *testing.T) {
	for _, sz := range listSizes {
		a := viewApp(t, sz.w, sz.h, 3)
		var submitted []string
		a.onSubmitRequest = func(r wire.SubmitRequest) { submitted = append(submitted, r.Input) }
		a.cl = dialApplyEngine(t, &applyEngine{})

		a.Update(keyEnter)
		rows := bodyRows(a)
		if rows[0] != "→▾ change 3" || !strings.HasPrefix(rows[2], "    changes ") {
			t.Errorf("%dx%d: enter did not expand the selected entry:\n%s", sz.w, sz.h, strings.Join(rows, "\n"))
		}
		a.Update(keyEnter)
		rows = bodyRows(a)
		if rows[0] != "→▸ change 3" || rows[2] != "" {
			t.Errorf("%dx%d: enter again did not collapse it:\n%s", sz.w, sz.h, strings.Join(rows, "\n"))
		}

		// Only spaces: enter does nothing.
		typeRunes(a, "   ")
		before := bodyRows(a)
		if _, cmd := a.Update(keyEnter); cmd != nil {
			runCmd(t, a, cmd)
		}
		if !sameRows(bodyRows(a), before) || a.input.Value() != "   " || len(submitted) != 0 {
			t.Errorf("%dx%d: enter on spaces changed something: input %q, sent %q:\n%s", sz.w, sz.h, a.input.Value(), submitted, strings.Join(bodyRows(a), "\n"))
		}
		a.clearInput()

		// Text: enter submits it and changes no entry.
		typeRunes(a, "fix the tests")
		before = bodyRows(a)
		_, cmd := a.Update(keyEnter)
		for _, c := range flattenCmd(cmd) {
			c()
		}
		if len(submitted) != 1 || submitted[0] != "fix the tests" {
			t.Errorf("%dx%d: enter with text sent %q, want the text", sz.w, sz.h, submitted)
		}
		if !sameRows(bodyRows(a), before) {
			t.Errorf("%dx%d: enter with text changed an entry:\n%s", sz.w, sz.h, strings.Join(bodyRows(a), "\n"))
		}
	}
}

// flattenCmd is cmd's commands, a batch taken apart, without running them.
func flattenCmd(cmd tea.Cmd) []tea.Cmd {
	if cmd == nil {
		return nil
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case m := <-done:
		if b, ok := m.(tea.BatchMsg); ok {
			var out []tea.Cmd
			for _, c := range b {
				out = append(out, flattenCmd(c)...)
			}
			return out
		}
		return []tea.Cmd{func() tea.Msg { return m }}
	case <-time.After(5 * time.Second):
		return nil
	}
}

// walkSelection presses k n times and checks each press selects the entry
// next in k's direction and scrolls by the least amount that shows its title
// line: the view does not move while the title was on screen, and otherwise
// the title becomes the view's last row (down) or first row (up).
func walkSelection(t *testing.T, a *App, k tea.KeyMsg, n int, from int, label string) {
	t.Helper()
	step := -1
	if k.Type == tea.KeyUp {
		step = 1
	}
	for i := 0; i < n; i++ {
		before := bodyRows(a)
		want := fmt.Sprintf("change %d", from+step*(i+1))
		shown := false
		for _, r := range before {
			shown = shown || unmarked(r) == " ▸ "+want
		}
		a.Update(k)
		row, title := selectedRow(a)
		if title != want {
			t.Fatalf("%s: press %d selected %q, want %q", label, i+1, title, want)
		}
		after := bodyRows(a)
		switch {
		case shown:
			for j := range after {
				if unmarked(after[j]) != unmarked(before[j]) {
					t.Fatalf("%s: press %d scrolled though %q was on screen:\n%s", label, i+1, want, strings.Join(after, "\n"))
				}
			}
		case step < 0 && row != len(after)-1, step > 0 && row != 0:
			t.Fatalf("%s: press %d left %q on row %d, not the nearest edge:\n%s", label, i+1, want, row, strings.Join(after, "\n"))
		}
	}
}

func TestChangesUpAndDownSelectAndShowTheTitle(t *testing.T) {
	for _, sz := range listSizes {
		for _, multi := range []bool{false, true} {
			label := fmt.Sprintf("%dx%d multi-line input %v", sz.w, sz.h, multi)
			a := viewApp(t, sz.w, sz.h, 12)
			if multi {
				typeRunes(a, "first line")
				press(a, altEnter)
				typeRunes(a, "second line")
				a.Update(tickMsg{})
			}
			input := a.input.Value()
			before := viewRows(a)
			a.Update(keyUp)
			if !sameRows(viewRows(a), before) {
				t.Errorf("%s: up on the newest changed the view:\n%s", label, a.View())
			}
			walkSelection(t, a, keyDown, 11, 12, label)
			before = viewRows(a)
			a.Update(keyDown)
			if !sameRows(viewRows(a), before) {
				t.Errorf("%s: down on the oldest changed the view:\n%s", label, a.View())
			}
			walkSelection(t, a, keyUp, 11, 1, label)
			if a.input.Value() != input {
				t.Errorf("%s: input %q after the keys, want %q", label, a.input.Value(), input)
			}
		}
	}
}

func TestChangesPagingHomeEndAndThePercentage(t *testing.T) {
	for _, sz := range listSizes {
		label := fmt.Sprintf("%dx%d", sz.w, sz.h)
		// The percentage is drawn at the tab bar's right where it has room, as
		// built: at 40 columns the tab names fill the bar and it is not drawn.
		pct := func(a *App, want string) bool {
			if sz.w < 80 {
				return !strings.HasSuffix(strings.TrimRight(viewRows(a)[0], " "), "%")
			}
			return tabInfo(a) == want
		}
		// A list that fits is at 100%.
		small := viewApp(t, sz.w, sz.h, 2)
		if got := tabInfo(small); !pct(small, "100%") {
			t.Errorf("%s: a list that fits shows %q", label, got)
		}

		a := viewApp(t, sz.w, sz.h, 12)
		a.Update(keyDown) // change 11 is selected
		h := len(bodyRows(a))
		if got := tabInfo(a); !pct(a, "0%") {
			t.Errorf("%s: top shows %q, want 0%%", label, got)
		}
		// Page down from the top: each page moves the view by its height less
		// one, the last by what is left, until the list's last row is on screen.
		pages := [][]string{bodyRows(a)}
		for i := 0; i < 20; i++ {
			a.Update(keyPgDn)
			page, prev := bodyRows(a), pages[len(pages)-1]
			if sameRows(page, prev) {
				break
			}
			shift := 0
			for s := 1; s < h && shift == 0; s++ {
				if sameRows(prev[s:], page[:h-s]) {
					shift = s
				}
			}
			if bottom := page[h-1] == "    turn 00000001 · appliable · 1 path"; shift == 0 || (!bottom && shift != h-1) {
				t.Fatalf("%s: pgdn moved the view by %d rows, want %d:\n%s\n--\n%s", label, shift, h-1, strings.Join(prev, "\n"), strings.Join(page, "\n"))
			}
			pages = append(pages, page)
		}
		last := pages[len(pages)-1]
		if last[h-1] != "    turn 00000001 · appliable · 1 path" || !pct(a, "100%") {
			t.Errorf("%s: paging down did not reach the bottom at 100%% (%s):\n%s", label, tabInfo(a), strings.Join(last, "\n"))
		}
		// Every row of the list was on screen.
		seen := map[string]bool{}
		for _, p := range pages {
			for _, r := range p {
				seen[unmarked(r)] = true
			}
		}
		for i := 1; i <= 12; i++ {
			for _, r := range []string{fmt.Sprintf(" ▸ change %d", i), fmt.Sprintf("    turn %08d · appliable · 1 path", i)} {
				if !seen[r] {
					t.Errorf("%s: row %q was never on screen", label, r)
				}
			}
		}
		// Page up returns by the same steps, and the selection never moved.
		for i := len(pages) - 2; i >= 0; i-- {
			a.Update(keyPgUp)
			if got := bodyRows(a); i == 0 && !sameRows(got, pages[0]) {
				t.Errorf("%s: pgup did not return to the top:\n%s", label, strings.Join(got, "\n"))
			}
		}
		if selectedTitle(a) != "change 11" {
			t.Errorf("%s: paging changed the selection to %q", label, selectedTitle(a))
		}

		// home and end with an empty input reach the first and the last row.
		a.Update(keyEnd)
		if got := bodyRows(a); got[h-1] != "    turn 00000001 · appliable · 1 path" || !pct(a, "100%") {
			t.Errorf("%s: end did not reach the last row:\n%s", label, strings.Join(got, "\n"))
		}
		a.Update(keyHome)
		if got := bodyRows(a); got[0] != " ▸ change 12" || !pct(a, "0%") {
			t.Errorf("%s: home did not reach the first row:\n%s", label, strings.Join(got, "\n"))
		}
		// With text in the input they move its cursor, and the view stays.
		typeRunes(a, "abc")
		before := bodyRows(a)
		a.Update(keyEnd)
		a.Update(keyHome)
		typeRunes(a, "<")
		a.Update(keyEnd)
		typeRunes(a, ">")
		if got := a.input.Value(); got != "<abc>" {
			t.Errorf("%s: home and end with text left the input %q, want %q", label, got, "<abc>")
		}
		if !sameRows(bodyRows(a), before) {
			t.Errorf("%s: home or end with text moved the view:\n%s", label, strings.Join(bodyRows(a), "\n"))
		}
	}
}

func TestChangesCommandListOwnsUpAndDown(t *testing.T) {
	// At 80×24 the list opens and up and down select a command; no entry moves.
	a := viewApp(t, 80, 24, 12)
	body := bodyRows(a)
	typeRunes(a, "/")
	if !a.commandListOpen() {
		t.Fatal("the command list did not open at 80x24")
	}
	marked := func() string {
		for _, r := range viewRows(a) {
			if strings.HasPrefix(r, "› /") {
				return strings.Fields(r)[1]
			}
		}
		return ""
	}
	open := bodyRows(a)
	if marked() != "" {
		t.Fatalf("a command is selected before any key: %q", marked())
	}
	a.Update(keyDown)
	first := marked()
	a.Update(keyDown)
	second := marked()
	a.Update(keyUp)
	if first == "" || second == "" || first == second || marked() != first {
		t.Errorf("up and down did not move the command list's selection: %q, %q, then %q", first, second, marked())
	}
	// The scroll keys are not the list's either while it is open.
	a.Update(keyPgDn)
	a.Update(keyEnd)
	if !sameRows(bodyRows(a), open) || selectedTitle(a) != "change 12" {
		t.Errorf("keys with the command list open moved the changes list:\n%s", strings.Join(bodyRows(a), "\n"))
	}
	a.Update(keyEsc)
	a.clearInput()
	a.Update(tickMsg{})
	if !sameRows(bodyRows(a), body) {
		t.Errorf("after the command list closed the changes list had moved:\n%s", strings.Join(bodyRows(a), "\n"))
	}

	// At 40×24 the list does not open, as built, so down is the changes list's.
	b := viewApp(t, 40, 24, 3)
	typeRunes(b, "/")
	for _, r := range viewRows(b) {
		if strings.HasPrefix(r, "› /") || strings.HasPrefix(r, "  /apply") {
			t.Errorf("a command list row at 40x24: %q", r)
		}
	}
	b.Update(keyDown)
	if selectedTitle(b) != "change 2" || b.input.Value() != "/" {
		t.Errorf("at 40x24 down selected %q with input %q, want change 2 and the input kept", selectedTitle(b), b.input.Value())
	}
}

// modeRig is viewApp with an engine and a workspace, the turn on screen the
// newest entry's and approved, so /apply opens the form on it.
func modeRig(t *testing.T, w, h int) (*App, *applyEngine) {
	t.Helper()
	a := viewApp(t, w, h, 12)
	e := &applyEngine{}
	a.cl = dialApplyEngine(t, e)
	a.workDir = t.TempDir()
	approveBy(a, listTurnID(12), "rev")
	a.state.CurrentTurn = listTurnID(12)
	a.Update(tickMsg{})
	return a, e
}

func TestChangesModesKeepTheirKeys(t *testing.T) {
	type mode struct {
		name  string
		open  func(t *testing.T, a *App)
		keys  func(t *testing.T, a *App) // up, down and enter, and what each does as built
		close func(t *testing.T, a *App)
	}
	modes := []mode{
		{"the apply form", func(t *testing.T, a *App) {
			typeRunes(a, "/apply")
			runCmd(t, a, press(a, keyEnter))
			if a.applyForm == nil {
				t.Fatalf("/apply opened no form: %q", a.refusal)
			}
		}, func(t *testing.T, a *App) {
			if a.applyForm.huhForm != nil {
				// The select: up moves to Discard, down back to Not now, and
				// enter chooses Not now, which closes the form.
				v := a.View()
				runCmd(t, a, press(a, keyUp))
				if a.View() == v {
					t.Error("up did not move the form's select")
				}
				runCmd(t, a, press(a, keyDown))
				if a.View() != v {
					t.Error("down did not move the form's select back")
				}
				choose(t, a, applyChoiceNotNow)
				if a.applyForm != nil {
					t.Error("enter on Not now left the form open")
				}
				return
			}
			// The one-line form takes only its letters: up, down and enter leave it open.
			for _, k := range []tea.KeyMsg{keyUp, keyDown, keyEnter} {
				runCmd(t, a, press(a, k))
			}
			if a.applyForm == nil {
				t.Error("a key other than its letters closed the one-line form")
			}
		}, func(t *testing.T, a *App) {
			if a.applyForm != nil {
				a.Update(keyEsc)
			}
		}},
		{"a question", func(t *testing.T, a *App) {
			a.ask(&question{lines: []string{"drop turns?"}, yes: func(*App) tea.Cmd { return nil }, no: func(*App) tea.Cmd { return nil }})
			a.Update(tickMsg{})
		}, func(t *testing.T, a *App) {
			for _, k := range []tea.KeyMsg{keyUp, keyDown, keyEnter} {
				a.Update(k)
			}
			if a.question == nil {
				t.Error("up, down or enter answered the question")
			}
		}, func(t *testing.T, a *App) { a.Update(keyEsc) }},
		{"a confirm form", func(t *testing.T, a *App) {
			runCmd(t, a, openReasonForm(a, []string{"override turn?"}, &overridePrompt{turn: listTurnID(12)}))
			a.Update(tickMsg{})
		}, func(t *testing.T, a *App) {
			for _, k := range []tea.KeyMsg{keyUp, keyDown, keyEnter} {
				runCmd(t, a, press(a, k))
			}
			if a.confirm == nil {
				t.Error("up, down or enter on an empty reason closed the confirm form")
			}
		}, func(t *testing.T, a *App) { a.Update(keyEsc) }},
		{"the conversation chooser", func(t *testing.T, a *App) {
			typeRunes(a, "/conversations")
			press(a, keyEnter) // the list is not read: its reply is given below
			here := a.workDir
			a.Update(conversationsMsg{gen: a.gen, epoch: a.convEpoch, items: []wire.ConversationSummary{
				{ID: "aaaaaaaa11", Workspace: &here, TurnCount: 1, Preview: "alpha question"},
				{ID: "bbbbbbbb22", Workspace: &here, TurnCount: 2, Preview: "beta question"},
			}})
			if a.conv == nil {
				t.Fatal("/conversations opened no chooser")
			}
		}, func(t *testing.T, a *App) {
			marked := func() string {
				for _, r := range viewRows(a) {
					if strings.HasPrefix(r, "› ") {
						return r
					}
				}
				return ""
			}
			first := marked()
			a.Update(keyDown)
			second := marked()
			a.Update(keyUp)
			if first == "" || second == first || marked() != first {
				t.Errorf("up and down did not move the chooser's selection: %q, %q, %q", first, second, marked())
			}
			// enter switches to the selected conversation; the switch is not run.
			_, cmd := a.Update(keyEnter)
			if cmd == nil {
				t.Error("enter in the chooser did nothing")
			}
		}, func(t *testing.T, a *App) {
			if a.conv != nil {
				a.Update(keyEsc)
			}
		}},
		{"a panel in place of the tab", func(t *testing.T, a *App) {
			typeRunes(a, "/help")
			runCmd(t, a, press(a, keyEnter))
			if len(a.panel) == 0 {
				t.Fatal("/help showed no panel")
			}
		}, func(t *testing.T, a *App) {
			v := bodyRows(a)
			a.Update(keyDown)
			if sameRows(bodyRows(a), v) {
				t.Error("down did not scroll the panel")
			}
			a.Update(keyUp)
			if !sameRows(bodyRows(a), v) {
				t.Error("up did not scroll the panel back")
			}
			a.Update(keyEnter)
			if len(a.panel) == 0 {
				t.Error("enter on an empty input closed the panel")
			}
		}, func(t *testing.T, a *App) { a.Update(keyEsc) }},
	}
	for _, sz := range listSizes {
		for _, m := range modes {
			t.Run(fmt.Sprintf("%dx%d %s", sz.w, sz.h, m.name), func(t *testing.T) {
				a, e := modeRig(t, sz.w, sz.h)
				a.Update(keyDown) // change 2 is chosen
				before := bodyRows(a)
				m.open(t, a)
				// The page keys are not the list's either while the mode is open.
				for _, k := range []tea.KeyMsg{keyPgDn, keyPgDn, keyPgUp, keyPgUp} {
					runCmd(t, a, press(a, k))
				}
				m.keys(t, a)
				m.close(t, a)
				a.clearInput()
				a.Update(tickMsg{})
				if a.tab != tabChanges {
					t.Fatalf("not on the changes tab after %s", m.name)
				}
				if got := bodyRows(a); !sameRows(got, before) {
					t.Errorf("with %s open an entry was selected, expanded or collapsed:\n%s\n--- before\n%s", m.name, strings.Join(got, "\n"), strings.Join(before, "\n"))
				}
				if applies, discards := e.sent(); len(applies)+len(discards) > 0 {
					t.Errorf("with %s open, sent apply %v discard %v", m.name, applies, discards)
				}
			})
		}
	}
}

func TestChangesExpansionKeptForTheProcess(t *testing.T) {
	for _, sz := range listSizes {
		label := fmt.Sprintf("%dx%d", sz.w, sz.h)
		a := viewApp(t, sz.w, sz.h, 3)
		ids := []string{listTurnID(1), listTurnID(2), listTurnID(3)}
		a.Update(keyDown)
		a.Update(keyEnter)
		want := func(when, title, selected string) {
			t.Helper()
			goTab(t, a, tabChanges)
			found := false
			for _, r := range bodyRows(a) {
				found = found || unmarked(r) == " "+title
			}
			if !found || selectedTitle(a) != selected {
				t.Errorf("%s %s: want a row %q and %q selected:\n%s", label, when, title, selected, strings.Join(bodyRows(a), "\n"))
			}
		}
		want("expanded", "▾ change 2", "change 2")

		goTab(t, a, tabChat)
		want("after the chat tab and back", "▾ change 2", "change 2")

		a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "conv-b"}})
		if a.changesAvailable() {
			t.Fatalf("%s: conversation B has a changes tab", label)
		}
		var turns []wire.ConversationTurnSummary
		for _, id := range ids {
			turns = append(turns, wire.ConversationTurnSummary{ID: id})
		}
		a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "conv-a", Turns: turns}})
		want("back from conversation B", "▾ change 2", "change 3")

		// A new process over the same records starts every entry collapsed.
		b := viewApp(t, sz.w, sz.h, 3)
		want2 := bodyRows(b)
		if got := want2[3]; got != " ▸ change 2" {
			t.Errorf("%s: after a restart change 2 reads %q, want collapsed", label, got)
		}
	}
}

// placeView puts the changes tab's view at its first row as the starting
// point of a test, as the scrolling keys would leave it.
func placeView(a *App, first int) {
	a.cScroll, a.cView = first, nil
	a.Update(tickMsg{})
}

// placeTitle places the view so that change n's title line is on the row.
func placeTitle(a *App, n, row int) {
	_, ids := a.changesLayout()
	placeView(a, titleRow(ids, entryKey(listTurnID(n), a.state.Turns[listTurnID(n)]))-row)
}

// overridden is a record whose description is long: conflict, one of two
// paths applied, applied under human override. It wraps at 80 columns and
// at 40, and fits on one row at 100.
func overridden(a *App, n int) *wire.TurnReply {
	rec := record(listChangeSet(a, fmt.Sprint(n), "conflict", "applied", "conflict"))
	rec.State = "overridden"
	return rec
}

// anchorRig is viewApp with sixteen entries, "change 8" chosen and its title
// line on the view's third row, with more than a view of rows below it.
func anchorRig(t *testing.T, w, h int) *App {
	t.Helper()
	a := viewApp(t, w, h, 16)
	walkSelection(t, a, keyDown, 8, 16, "setup")
	placeTitle(a, 8, 2)
	if row, title := selectedRow(a); row != 2 || title != "change 8" {
		t.Fatalf("setup: %q on row %d", title, row)
	}
	return a
}

func TestChangesViewKeepsTheSelectedTitleOnItsRow(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, a *App)
	}{
		{"a new entry appearing above", func(t *testing.T, a *App) {
			addListTurn(a, 17, "change 17", nil)
			landRead(a, listTurnID(17), 0, record(listChangeSet(a, "17", "appliable", "pending")))
			if got := a.changesRows()[0]; got != " ▸ change 17" {
				t.Fatalf("the new entry is not first: %q", got)
			}
		}},
		{"a description rewrapping above", func(t *testing.T, a *App) {
			rows := len(a.changesRows())
			landRead(a, listTurnID(12), 0, overridden(a, 12))
			if len(a.changesRows()) == rows {
				t.Fatal("the description did not rewrap")
			}
		}},
		{"a diff arriving in an entry above", func(t *testing.T, a *App) {
			// change 12 is expanded with its contents not loaded yet.
			base, body := "a\n", "a\n"+strings.Repeat("added line\n", 6)
			cs := &wire.ChangeSetRecord{ID: "cs-late", State: "applied", ChangesHash: sum("c late"), SnapshotHash: sum("s late"),
				Paths: []wire.ChangeSetPathRecord{{Path: "late.txt", Op: "modify", Outcome: "applied",
					BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))), NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body))}}}
			landRead(a, listTurnID(12), 0, record(cs))
			walkSelection(t, a, keyUp, 4, 8, "setup")
			a.Update(keyEnter)
			walkSelection(t, a, keyDown, 4, 12, "setup")
			placeTitle(a, 8, 2)
			if !strings.Contains(strings.Join(a.changesRows(), "\n"), "(diff loading…)") {
				t.Fatalf("the diff is not loading:\n%s", strings.Join(a.changesRows(), "\n"))
			}
			rows := len(a.changesRows())
			a.Update(contentMsg{ref: string(*cs.Paths[0].BaseRef), data: base})
			a.Update(contentMsg{ref: string(cs.Paths[0].NewRef), data: body})
			if len(a.changesRows()) == rows {
				t.Fatal("the diff's arrival added no rows")
			}
		}},
	}
	for _, sz := range listSizes {
		for _, c := range cases {
			a := anchorRig(t, sz.w, sz.h)
			c.change(t, a)
			if row, title := selectedRow(a); row != 2 || title != "change 8" {
				t.Errorf("%dx%d %s: %q on row %d, want change 8 on row 2:\n%s", sz.w, sz.h, c.name, title, row, strings.Join(bodyRows(a), "\n"))
			}
		}
	}
}

func TestChangesViewKeepsTheSelectedTitleOnItsRowAcrossAResize(t *testing.T) {
	a := anchorRig(t, 100, 24)
	for i := 9; i <= 16; i++ {
		landRead(a, listTurnID(i), 0, overridden(a, i))
	}
	placeTitle(a, 8, 2)
	rows := len(a.changesRows())
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if len(a.changesRows()) == rows {
		t.Fatal("nothing above the selection rewrapped from 100 to 80 columns")
	}
	if row, title := selectedRow(a); row != 2 || title != "change 8" {
		t.Errorf("100→80: %q on row %d, want change 8 on row 2:\n%s", title, row, strings.Join(bodyRows(a), "\n"))
	}
}

func TestChangesViewStaysWithinTheContent(t *testing.T) {
	for _, sz := range listSizes {
		// change 2 expanded and selected, its title on the third row: after
		// it collapses too few rows are left below to keep the title there,
		// so the view ends at the list's last row.
		a := viewApp(t, sz.w, sz.h, 10)
		landRead(a, listTurnID(2), 0, record(listChangeSet(a, "2", "appliable", "pending", "pending", "pending")))
		walkSelection(t, a, keyDown, 8, 10, "setup")
		a.Update(keyEnter)
		placeTitle(a, 2, 2)
		if row, _ := selectedRow(a); row != 2 {
			t.Fatalf("%dx%d setup: selected title on row %d:\n%s", sz.w, sz.h, row, strings.Join(bodyRows(a), "\n"))
		}
		a.Update(keyEnter)
		rows, full := bodyRows(a), a.changesRows()
		if len(full) <= len(rows) {
			t.Fatalf("%dx%d: the collapsed list fits the view", sz.w, sz.h)
		}
		if !sameRows(rows, full[len(full)-len(rows):]) {
			t.Errorf("%dx%d: the view does not end at the list's last row after the collapse:\n%s", sz.w, sz.h, strings.Join(rows, "\n"))
		}
		if row, title := selectedRow(a); title != "change 2" || row <= 2 {
			t.Errorf("%dx%d: %q on row %d after the collapse, want change 2 below row 2", sz.w, sz.h, title, row)
		}
	}
}

func TestChangesViewKeepsTheFirstRowWhenTheSelectionIsOutOfView(t *testing.T) {
	const desc9 = "    turn 00000009 · appliable · 1 path"
	for _, sz := range listSizes {
		label := fmt.Sprintf("%dx%d", sz.w, sz.h)
		// change 16 is chosen and the view starts at change 9's description,
		// an interior row: the selection is out of view.
		rig := func() *App {
			a := viewApp(t, sz.w, sz.h, 16)
			a.Update(keyDown)
			a.Update(keyUp)
			placeTitle(a, 9, -1)
			if row, _ := selectedRow(a); row >= 0 {
				t.Fatalf("%s setup: the selection is on screen", label)
			}
			if got := bodyRows(a)[0]; got != desc9 {
				t.Fatalf("%s setup: first row %q", label, got)
			}
			return a
		}

		// An entry appearing above and one above rewrapping leave the same row first.
		a := rig()
		addListTurn(a, 17, "change 17", nil)
		landRead(a, listTurnID(17), 0, record(listChangeSet(a, "17", "appliable", "pending")))
		if got := bodyRows(a)[0]; got != desc9 {
			t.Errorf("%s: after a new entry above, first row %q, want change 9's description", label, got)
		}
		landRead(a, listTurnID(12), 0, overridden(a, 12))
		if got := bodyRows(a)[0]; got != desc9 {
			t.Errorf("%s: after a rewrap above, first row %q, want change 9's description", label, got)
		}

		// That row changing: its entry's title line is first.
		a = rig()
		landRead(a, listTurnID(9), 0, overridden(a, 9))
		if got := bodyRows(a)[0]; got != " ▸ change 9" {
			t.Errorf("%s: after the first row changed, first row %q, want change 9's title line", label, got)
		}
	}

	// On a resize the first row, a continuation of a description at 80
	// columns, is gone at 100: its entry's title line is first.
	a := viewApp(t, 80, 24, 16)
	a.Update(keyDown)
	a.Update(keyUp)
	landRead(a, listTurnID(9), 0, overridden(a, 9))
	placeTitle(a, 9, -2)
	if got := bodyRows(a)[0]; !strings.HasPrefix(got, "    ↳ ") {
		t.Fatalf("setup: first row %q, want a continuation row", got)
	}
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	if got := bodyRows(a)[0]; got != " ▸ change 9" {
		t.Errorf("80→100: first row %q, want change 9's title line", got)
	}
}

func TestChangesViewKeepsARepeatedInteriorRowFirst(t *testing.T) {
	for _, sz := range listSizes {
		label := fmt.Sprintf("%dx%d", sz.w, sz.h)
		// change 9 is expanded with two paths, neither's contents loaded;
		// change 16 is chosen and the view starts at the blank row above
		// second.txt, one of several blank rows of change 9.
		a := viewApp(t, sz.w, sz.h, 16)
		path := func(name, base, body string) wire.ChangeSetPathRecord {
			return wire.ChangeSetPathRecord{Path: name, Op: "modify", Outcome: "applied",
				BaseSHA256: sum(base), BaseRef: ptr(wire.ContentRef(sum(base))), NewSHA256: sum(body), NewLen: int64(len(body)), NewRef: wire.ContentRef(sum(body))}
		}
		base, body := "first\n", "first\n"+strings.Repeat("added line\n", 8)
		cs := &wire.ChangeSetRecord{ID: "cs-two", State: "applied", ChangesHash: sum("c two"), SnapshotHash: sum("s two"),
			Paths: []wire.ChangeSetPathRecord{path("first.txt", base, body), path("second.txt", "second\n", "second\nmore\n")}}
		landRead(a, listTurnID(9), 0, record(cs))
		walkSelection(t, a, keyDown, 7, 16, label+" setup")
		a.Update(keyEnter)
		walkSelection(t, a, keyUp, 7, 9, label+" setup")
		full := a.changesRows()
		sep := -1
		for i := 1; i < len(full); i++ {
			if full[i-1] == "" && strings.HasPrefix(full[i], "    second.txt ") {
				sep = i - 1
			}
		}
		if sep < 0 {
			t.Fatalf("%s setup: no blank row above second.txt:\n%s", label, strings.Join(full, "\n"))
		}
		placeView(a, sep)
		rows := bodyRows(a)
		if row, _ := selectedRow(a); row >= 0 {
			t.Fatalf("%s setup: the selection is on screen", label)
		}
		if rows[0] != "" || !strings.HasPrefix(rows[1], "    second.txt ") {
			t.Fatalf("%s setup: the view does not start at the blank row above second.txt:\n%s", label, strings.Join(rows, "\n"))
		}

		// first.txt's diff arrives above: the same blank row stays first, not
		// the one above first.txt.
		n := len(a.changesRows())
		a.Update(contentMsg{ref: string(*cs.Paths[0].BaseRef), data: base})
		a.Update(contentMsg{ref: string(cs.Paths[0].NewRef), data: body})
		if len(a.changesRows()) == n {
			t.Fatalf("%s: the diff's arrival added no rows", label)
		}
		if rows := bodyRows(a); rows[0] != "" || !strings.HasPrefix(rows[1], "    second.txt ") {
			t.Errorf("%s: after first.txt's diff arrived the view does not start at the blank row above second.txt:\n%s", label, strings.Join(rows, "\n"))
		}
	}
}

// Each effect is a part of its own: when one effect's arguments arrive, the
// blank row above the next effect stays first, not the one above the effect
// whose arguments arrived.
func TestChangesViewKeepsARepeatedEffectRowFirst(t *testing.T) {
	for _, sz := range listSizes {
		label := fmt.Sprintf("%dx%d", sz.w, sz.h)
		// change 9 is expanded with two effects, e1's arguments held by ref
		// and not loaded; change 16 is chosen and the view starts at the
		// blank row above e2, one of several blank rows of change 9.
		a := viewApp(t, sz.w, sz.h, 16)
		args := strings.Repeat("argument line\n", 31)
		ref := &wire.BoundedContent{Ref: "content:" + sum(args), SHA256: sum(args), ByteLen: int64(len(args))}
		ti := a.state.Turns[listTurnID(9)]
		ti.EffectsState, ti.Effects = "stopped", listEffects(ref)
		a.state.Turns[listTurnID(9)] = ti
		walkSelection(t, a, keyDown, 7, 16, label+" setup")
		a.Update(keyEnter)
		walkSelection(t, a, keyUp, 7, 9, label+" setup")
		full := a.changesRows()
		sep := -1
		for i := 1; i < len(full); i++ {
			if full[i-1] == "" && strings.HasPrefix(full[i], "    e2 ") {
				sep = i - 1
			}
		}
		if sep < 0 {
			t.Fatalf("%s setup: no blank row above e2:\n%s", label, strings.Join(full, "\n"))
		}
		placeView(a, sep)
		rows := bodyRows(a)
		if row, _ := selectedRow(a); row >= 0 {
			t.Fatalf("%s setup: the selection is on screen", label)
		}
		if rows[0] != "" || !strings.HasPrefix(rows[1], "    e2 ") {
			t.Fatalf("%s setup: the view does not start at the blank row above e2:\n%s", label, strings.Join(rows, "\n"))
		}

		// e1's arguments arrive above: the same blank row stays first, not
		// the one above e1.
		n := len(a.changesRows())
		a.Update(contentMsg{ref: ref.Ref, data: args})
		if len(a.changesRows()) == n {
			t.Fatalf("%s: the arguments' arrival added no rows", label)
		}
		if rows := bodyRows(a); rows[0] != "" || !strings.HasPrefix(rows[1], "    e2 ") {
			t.Errorf("%s: after e1's arguments arrived the view does not start at the blank row above e2:\n%s", label, strings.Join(rows, "\n"))
		}
	}
}
