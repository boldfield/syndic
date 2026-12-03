package tui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The changes tab's selection, keys and view (v6 addendum 3, section 2,
// "Selection", "Keys", "The view when rows change" and "Scroll position").

// changesRowID names one row of the changes tab: the entry it belongs to, the
// part of that entry it is drawn for (partTitle, partAbove for the blank row
// above the entry, or a part named by entryRows), its index among that part's
// rows, and its text without styles. Repeated rows, such as the blank row
// above each path, are told apart by their part.
type changesRowID struct {
	entry string
	part  string
	index int
	text  string
}

// partAbove is the blank row above an entry.
const partAbove = "above"

// changesView is what the changes tab's view was laid out from after the last
// message: which row each row was, the first row shown, the body's height and
// the entry selected. The next change of rows is measured against it.
type changesView struct {
	rows     []changesRowID
	first    int
	height   int
	selected string
}

// changesLayout is the changes tab's rows, unclipped, and the name of each.
func (a *App) changesLayout() ([]string, []changesRowID) {
	selected := a.selectedEntry()
	var rows []string
	var ids []changesRowID
	for i, turn := range a.changeEntries() {
		key := entryKey(turn, a.state.Turns[turn])
		if i > 0 {
			rows = append(rows, "")
			ids = append(ids, changesRowID{entry: key, part: partAbove})
		}
		e := changeEntry{turn: turn, selected: turn == selected, expanded: a.entryExpanded(turn), in: a.changesIn(turn)}
		lines, parts := entryRows(a.state, e)
		for j, r := range lines {
			index := 0
			if j > 0 && parts[j-1] == parts[j] {
				index = ids[len(ids)-1].index + 1
			}
			rows = append(rows, r)
			ids = append(ids, changesRowID{entry: key, part: parts[j], index: index, text: ansi.Strip(r)})
		}
	}
	return rows, ids
}

// titleRow is the row of the entry's title line, or -1.
func titleRow(ids []changesRowID, entry string) int {
	for i, id := range ids {
		if id.entry == entry && id.part == partTitle {
			return i
		}
	}
	return -1
}

// changesKeysActive reports whether the list's keys act: the changes tab is
// active and none of the apply form, a question, a confirm or reason form,
// the conversation chooser, the command list and a panel in place of the tab
// owns the keyboard.
func (a *App) changesKeysActive() bool {
	return a.tab == tabChanges && a.applyForm == nil && a.question == nil && a.confirm == nil &&
		a.reasonForm == nil && a.conv == nil && !a.commandListOpen() && len(a.panel) == 0
}

// changesKey handles a key of the list, and reports whether it did. A key it
// does not handle goes on as on any tab.
func (a *App) changesKey(k string) (tea.Cmd, bool) {
	empty := a.input.Value() == ""
	switch k {
	case "up", "down":
		// Whatever the input holds; at either end nothing happens.
		a.cKeyed = true
		entries := a.changeEntries()
		i := slices.Index(entries, a.selectedEntry())
		if k == "up" {
			i--
		} else {
			i++
		}
		if i < 0 || i >= len(entries) {
			return nil, true
		}
		turn := entries[i]
		a.cChosen = entryKey(turn, a.state.Turns[turn])
		a.showSelectedTitle()
		return a.touchRecord(turn), true
	case "pgup", "pgdown":
		page := max(a.bodyHeight()-1, 1)
		if k == "pgup" {
			page = -page
		}
		a.cKeyed = true
		a.scrollChanges(page)
		return nil, true
	case "home", "end":
		if !empty {
			return nil, false
		}
		a.cKeyed = true
		if k == "home" {
			a.cScroll = 0
		} else {
			a.scrollChanges(1 << 30)
		}
		return nil, true
	case "enter":
		// Only spaces, or text, are the input's: enter does nothing or submits.
		if !empty {
			return nil, false
		}
		turn := a.selectedEntry()
		if turn == "" {
			return nil, true
		}
		a.cChosen = entryKey(turn, a.state.Turns[turn])
		return a.setEntryExpanded(turn, !a.entryExpanded(turn)), true
	}
	return nil, false
}

// showSelectedTitle scrolls the view by the least amount that shows the
// selected entry's title line.
func (a *App) showSelectedTitle() {
	rows, ids := a.changesLayout()
	t := titleRow(ids, entryKey(a.selectedEntry(), a.state.Turns[a.selectedEntry()]))
	h := max(a.bodyHeight(), 1)
	first := min(a.cScroll, max(len(rows)-h, 0))
	switch {
	case t < 0:
	case t < first:
		first = t
	case t >= first+h:
		first = t - h + 1
	}
	a.cScroll = min(max(first, 0), max(len(rows)-h, 0))
}

// settleChangesView is run after every message. The chosen entry leaving the
// scope returns the selection to by default. Unless a scrolling key moved the
// view, rows that were added, removed or rewrapped keep the view where it
// was: the selected entry's title line on the same row of the view when it
// was shown, otherwise the row that was first, or that row's entry's title
// line when the row is gone. The view is then brought within the content.
func (a *App) settleChangesView() {
	if a.cChosen != "" {
		chosen := false
		for _, turn := range a.changeEntries() {
			chosen = chosen || entryKey(turn, a.state.Turns[turn]) == a.cChosen
		}
		if !chosen {
			a.cChosen = ""
		}
	}
	keyed := a.cKeyed
	a.cKeyed = false
	if a.tab != tabChanges {
		return
	}
	rows, ids := a.changesLayout()
	h := a.bodyHeight()
	if old := a.cView; old != nil && !keyed {
		if first, ok := anchoredFirst(old, ids); ok {
			a.cScroll = first
		}
	}
	a.cScroll = min(max(a.cScroll, 0), max(len(rows)-h, 0))
	selected := ""
	if turn := a.selectedEntry(); turn != "" {
		selected = entryKey(turn, a.state.Turns[turn])
	}
	a.cView = &changesView{rows: ids, first: a.cScroll, height: h, selected: selected}
}

// anchoredFirst is the first row of the view over the rows named by ids that
// keeps old's view by the rule above, before it is brought within the
// content; ok is false when nothing of old's view is left to keep.
func anchoredFirst(old *changesView, ids []changesRowID) (int, bool) {
	if ot := titleRow(old.rows, old.selected); ot >= 0 && ot >= old.first && ot < old.first+old.height {
		if nt := titleRow(ids, old.selected); nt >= 0 {
			return nt - (ot - old.first), true
		}
	}
	if old.first >= len(old.rows) {
		return 0, false
	}
	was := old.rows[old.first]
	// The same row of the same part of the same entry, where it still reads
	// the same; else the row of that part reading the same nearest to where
	// it was.
	best, bestDist := -1, 0
	for i, id := range ids {
		if id.entry != was.entry || id.part != was.part || id.text != was.text {
			continue
		}
		if id.index == was.index {
			return i, true
		}
		if d := max(id.index-was.index, was.index-id.index); best < 0 || d < bestDist {
			best, bestDist = i, d
		}
	}
	if best >= 0 {
		return best, true
	}
	if t := titleRow(ids, was.entry); t >= 0 {
		return t, true
	}
	return 0, false
}
