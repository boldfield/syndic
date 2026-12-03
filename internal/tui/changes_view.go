package tui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// changesLayout is the changes tab's rows as drawn, and where each entry's
// rows start. An entry's span runs to the start of the next, so the blank row
// between two entries belongs to the entry above it.
type changesLayout struct {
	rows   []string
	keys   []string // the entry keys, in listed order
	starts []int    // the first row of each entry
	sel    string   // the key of the selected entry
	height int      // the rows the view had when this layout was taken
}

// span is the rows of entry i: [start, end).
func (l changesLayout) span(i int) (start, end int) {
	end = len(l.rows)
	if i+1 < len(l.starts) {
		end = l.starts[i+1]
	}
	return l.starts[i], end
}

func (l changesLayout) index(key string) int {
	for i, k := range l.keys {
		if k == key && key != "" {
			return i
		}
	}
	return -1
}

// changesLayout lays out the entries as the tab draws them.
func (a *App) changesLayout() changesLayout {
	selected := a.selectedEntry()
	var l changesLayout
	for i, turn := range a.changeEntries() {
		if i > 0 {
			l.rows = append(l.rows, "")
		}
		ti := a.state.Turns[turn]
		key := entryKey(turn, ti)
		if turn == selected {
			l.sel = key
		}
		l.keys = append(l.keys, key)
		l.starts = append(l.starts, len(l.rows))
		l.rows = append(l.rows, entryLines(a.state, changeEntry{turn: turn, selected: turn == selected, expanded: a.entryExpanded(turn), in: a.changesIn(turn)})...)
	}
	return l
}

// anchoredScroll is the first row of the view once the rows changed from prev
// to now, with the view's first row at s before (v6 addendum 3, section 2,
// "The view when rows change"): the selected entry's title line stays on its
// row of the view if it was shown; otherwise the row that was first stays
// first, or, if it no longer exists, its entry's title line does.
func anchoredScroll(prev, now changesLayout, s int) int {
	if i := prev.index(prev.sel); i >= 0 {
		if title := prev.starts[i]; title >= s && title < s+prev.height {
			if j := now.index(prev.sel); j >= 0 {
				return now.starts[j] - (title - s)
			}
		}
	}
	if s >= len(prev.rows) {
		return s
	}
	i := 0
	for i+1 < len(prev.starts) && prev.starts[i+1] <= s {
		i++
	}
	j := now.index(prev.keys[i])
	if j < 0 {
		return s
	}
	offset := s - prev.starts[i]
	start, end := now.span(j)
	best := -1
	for r := start; r < end; r++ {
		if now.rows[r] != prev.rows[s] {
			continue
		}
		if best < 0 || abs(r-start-offset) < abs(best-start-offset) {
			best = r
		}
	}
	if best < 0 {
		return start
	}
	return best
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// syncChangesView brings the view within the rows now drawn, keeping its place
// by the rule above when they changed since it last looked. It looks only
// while the changes tab is active.
func (a *App) syncChangesView() {
	if a.cChosen != "" && a.chosenEntry() == "" {
		a.cChosen = "" // the chosen entry left the scope
	}
	if a.tab != tabChanges {
		a.cSnap = nil
		return
	}
	now := a.changesLayout()
	height := a.bodyHeight()
	scroll := a.cScroll
	if a.cSnap != nil {
		scroll = anchoredScroll(*a.cSnap, now, scroll)
	}
	a.cScroll = min(max(scroll, 0), max(len(now.rows)-height, 0))
	now.height = height
	a.cSnap = &now
}

// resyncChangesView takes the rows as the new place of the view, after a key
// that moved it or the selection.
func (a *App) resyncChangesView() {
	a.cSnap = nil
	a.syncChangesView()
}

// changesKeysActive reports whether the list's keys act: the changes tab is
// active and no mode that owns the keyboard is open. The command list and the
// file list take their keys before this is asked.
func (a *App) changesKeysActive() bool {
	return a.tab == tabChanges && a.applyForm == nil && a.question == nil && a.confirm == nil && a.conv == nil && len(a.panel) == 0
}

// chosenEntry is the turn of the entry the user chose, or "" when none or when
// it is no longer listed.
func (a *App) chosenEntry() string {
	if a.cChosen == "" {
		return ""
	}
	for _, turn := range a.changeEntries() {
		if entryKey(turn, a.state.Turns[turn]) == a.cChosen {
			return turn
		}
	}
	return ""
}

// chooseSelected makes the selection the user's own, kept by change set.
func (a *App) chooseSelected() {
	if turn := a.selectedEntry(); turn != "" {
		a.cChosen = entryKey(turn, a.state.Turns[turn])
	}
}

// moveChangesSelection selects the previous (-1) or next (1) entry in the
// listed order and scrolls by the least amount that shows its title line.
// At either end it does nothing.
func (a *App) moveChangesSelection(delta int) {
	a.syncChangesView()
	entries := a.changeEntries()
	cur := -1
	for i, turn := range entries {
		if turn == a.selectedEntry() {
			cur = i
		}
	}
	next := cur + delta
	if cur < 0 || next < 0 || next >= len(entries) {
		return
	}
	a.cChosen = entryKey(entries[next], a.state.Turns[entries[next]])
	l := a.changesLayout()
	height := max(a.bodyHeight(), 1)
	if title := l.starts[next]; title < a.cScroll {
		a.cScroll = title
	} else if title >= a.cScroll+height {
		a.cScroll = title - height + 1
	}
	a.resyncChangesView()
}

// changesKey handles a key of the list; ok is false when the key is not one,
// or is the input's.
func (a *App) changesKey(k string) (ok bool) {
	if !a.changesKeysActive() {
		return false
	}
	page := max(a.bodyHeight()-1, 1)
	switch k {
	case "up":
		a.moveChangesSelection(-1)
	case "down":
		a.moveChangesSelection(1)
	case "pgup":
		a.scrollChanges(-page)
	case "pgdown":
		a.scrollChanges(page)
	case "home", "end":
		if a.input.Value() != "" {
			return false // the input's keys, as on the chat tab
		}
		if k == "home" {
			a.scrollChanges(-(1 << 30))
		} else {
			a.scrollChanges(1 << 30)
		}
	default:
		return false
	}
	return true
}

// toggleSelectedEntry expands the selected entry if it is collapsed and
// collapses it if it is expanded, for enter on an empty input.
func (a *App) toggleSelectedEntry() tea.Cmd {
	turn := a.selectedEntry()
	if turn == "" {
		return nil
	}
	a.syncChangesView()
	a.chooseSelected()
	return a.setEntryExpanded(turn, !a.entryExpanded(turn))
}
