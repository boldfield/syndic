package tui

import (
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// historySearch is a Ctrl+R search under way: what was typed, the input the
// search began from, and the entry shown as the preview.
type historySearch struct {
	typed   []rune
	draft   inputState
	lists   listSnapshot // the lists' state when the search began
	pos     int          // index in the history's entries of the preview, -1 for the draft
	failing bool         // the last search found nothing
}

// searchNotice is the line above the input while a search is active.
func (s *historySearch) notice() string {
	head := "(reverse-i-search)"
	if s.failing {
		head = "(failing reverse-i-search)"
	}
	return head + "`" + string(s.typed) + "': "
}

// foldRune is the smallest rune of r's simple case folding orbit, so two runes
// that fold together compare equal.
func foldRune(r rune) rune {
	m := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		m = min(m, f)
	}
	return m
}

func foldRunes(s string) []rune {
	rs := []rune(s)
	for i, r := range rs {
		rs[i] = foldRune(r)
	}
	return rs
}

// lastMatch is the rune offset of the last place in text where the folded
// needle occurs as one unbroken run, or -1. Combining characters are not
// normalised.
func lastMatch(text string, needle []rune) int {
	hay := foldRunes(text)
	for i := len(hay) - len(needle); i >= 0; i-- {
		match := true
		for j, r := range needle {
			if hay[i+j] != r {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// startSearch is Ctrl+R on the main input. With an empty history it does
// nothing.
func (a *App) startSearch() {
	if len(a.history.entries) == 0 {
		return
	}
	a.search = &historySearch{draft: a.saveInput(), lists: a.snapshotLists(), pos: -1}
	a.markPreview()
}

// markPreview keeps any list from opening on the input shown now.
func (a *App) markPreview() {
	r := a.saveInput()
	a.recalled = &r
}

// searchFrom looks for the search string in the entries from index start
// towards the oldest. A match becomes the preview with the cursor at its last
// occurrence; none leaves the preview as it was.
func (a *App) searchFrom(start int) {
	s := a.search
	needle := foldRunes(string(s.typed))
	for i := min(start, len(a.history.entries)-1); i >= 0; i-- {
		if off := lastMatch(a.history.entries[i], needle); off >= 0 {
			s.pos, s.failing = i, false
			a.replaceInput(a.history.entries[i], off)
			a.markPreview()
			return
		}
	}
	s.failing = true
}

// showSearchDraft makes the draft the preview.
func (a *App) showSearchDraft() {
	s := a.search
	s.pos, s.failing = -1, false
	a.restoreInput(s.draft)
	a.markPreview()
}

// cancelSearch ends an active search and restores the draft, with the lists as
// they were when it began.
func (a *App) cancelSearch() {
	s := a.search
	if s == nil {
		return
	}
	a.search = nil
	a.restoreInput(s.draft)
	a.restoreLists(s.lists)
}

// acceptSearch ends an active search keeping the preview as the input. The
// draft is restored where the preview is the draft. It reports whether an
// entry was accepted, which is one step of undo and where a walk continues.
func (a *App) acceptSearch() bool {
	s := a.search
	if s == nil {
		return false
	}
	if s.pos < 0 {
		a.cancelSearch()
		return false
	}
	a.search = nil
	pre := a.saveInput()
	a.continueWalk(s, pre)
	return true
}

// continueWalk makes the accepted entry, which is the input accepted, one step
// of undo and the point a walk continues from, with the search's draft for the
// walk's draft unless a walk was under way already.
func (a *App) continueWalk(s *historySearch, accepted inputState) {
	if a.walk == nil {
		a.walk = &historyWalk{draft: s.draft, since: a.undo.next, lists: s.lists}
	}
	a.walk.pos = s.pos
	// Always a step, even where the entry equals the draft in text: undo then
	// restores the draft with its cursor, and does not consume an earlier step.
	a.undo.push(s.draft)
	a.recalled = &accepted
}

// searchKey handles a key while a search is active. handled is false when the
// key ended the search by accepting and is then handled as it always is.
func (a *App) searchKey(msg tea.KeyMsg) (handled bool) {
	s := a.search
	if msg.Paste {
		a.acceptSearch()
		return false
	}
	switch msg.String() {
	case "ctrl+r":
		if len(s.typed) > 0 {
			start := len(a.history.entries) - 1
			if s.pos >= 0 {
				start = s.pos - 1
			}
			a.searchFrom(start)
		}
		return true
	case "backspace":
		if len(s.typed) == 0 {
			return true
		}
		s.typed = s.typed[:len(s.typed)-1]
		if len(s.typed) == 0 {
			a.showSearchDraft()
		} else {
			a.searchFrom(len(a.history.entries) - 1)
		}
		return true
	case "enter":
		a.acceptSearch()
		return true
	case "esc", "ctrl+g", "ctrl+c":
		a.cancelSearch()
		return true
	}
	if rs, ok := printableKey(msg); ok {
		s.typed = append(s.typed, rs...)
		start := len(a.history.entries) - 1
		if s.pos >= 0 {
			start = s.pos
		}
		a.searchFrom(start)
		return true
	}
	a.acceptSearch()
	return false
}

// printableKey is the characters a key message types, when it holds only
// characters that are not control characters and has no Alt.
func printableKey(msg tea.KeyMsg) ([]rune, bool) {
	if msg.Alt {
		return nil, false
	}
	rs := msg.Runes
	switch msg.Type {
	case tea.KeySpace:
		if len(rs) == 0 {
			rs = []rune{' '}
		}
	case tea.KeyRunes:
	default:
		return nil, false
	}
	if len(rs) == 0 {
		return nil, false
	}
	for _, r := range rs {
		if unicode.IsControl(r) {
			return nil, false
		}
	}
	return rs, true
}

// acceptSearchOnPaste is for text that arrived while a search was active and
// changed the input, which was pre before it. The search ends by accepting pre,
// as a step apart from the paste, which the caller keeps next.
func (a *App) acceptSearchOnPaste(pre inputState) {
	s := a.search
	a.search = nil
	if s.pos < 0 {
		// The draft was the preview: nothing is accepted. Only the recalled mark is
		// restored, not the rest of the list snapshot: the text is edited by the
		// paste anyway, so the dismissed flags and selection could not be seen.
		a.recalled = s.lists.recalled
		return
	}
	a.continueWalk(s, pre)
}
