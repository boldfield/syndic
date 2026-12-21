package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The chat's notices (engineNotice, reload.go) carry more than the refusal
// lines of a reload: the two notices of a conversation's sandbox state
// (conversation_sandbox.go) are rows of the chat as well. What is common to
// every notice shown in the chat is here.
//
// The cap (maxEngineNotices) is the reload notices' alone: of the notices
// placed by what was drawn at receipt, the oldest goes when there are more
// than the chat keeps. A notice anchored to a turn or to a set of turns
// (engineNotice.anchored), which the notices of a conversation's sandbox
// state are, is subject to no cap and to no eviction by count: the notice of
// the present state is one row per opening and is in the chat exactly while
// the snapshot held says it; a notice of an admitted turn lives as long as
// its turn is drawn, kept by its conversation and its turn. Neither counts
// toward the reload notices' cap, and no reload notice evicts either.

// addChatNotice adds a notice to the chat after what it has drawn, in the
// opening named: the headline, if there is one, then the lines, as safe text
// or, with atWords, wrapped at spaces. The oldest such notice goes when there
// are more than the chat keeps; a notice is never cut. It returns the
// notice's id.
func (a *App) addChatNotice(opening int, drawn map[string]string, headline string, lines []string, atWords bool) int {
	return a.addNotice(engineNotice{opening: opening, drawn: drawn, headline: headline, lines: lines, atWords: atWords})
}

// addNotice adds n to the chat's notices under a new id, which it returns.
// When the notices the cap is of, those placed by what was drawn at receipt,
// are then more than the chat keeps, the oldest of them goes; an anchored
// notice is neither counted nor dropped, and keeps its place in the order of
// receipt.
func (a *App) addNotice(n engineNotice) int {
	a.noticeSeq++
	n.id = a.noticeSeq
	n.lines = append([]string(nil), n.lines...)
	a.notices = append(a.notices, n)
	capped := 0
	for _, m := range a.notices {
		if !m.anchored() {
			capped++
		}
	}
	if capped > maxEngineNotices {
		kept := make([]engineNotice, 0, len(a.notices))
		drop := capped - maxEngineNotices
		for _, m := range a.notices {
			if drop > 0 && !m.anchored() {
				drop--
				continue
			}
			kept = append(kept, m)
		}
		a.notices = kept
	}
	return n.id
}

// removeNotice takes the notice with the id out of the chat's notices, and
// leaves no row behind. A notice not among them is nothing to remove.
func (a *App) removeNotice(id int) {
	for i, n := range a.notices {
		if n.id == id {
			a.notices = append(a.notices[:i:i], a.notices[i+1:]...)
			return
		}
	}
}

// wordsWithPrefix wraps one line of the TUI's own words at spaces to the
// width, each row under the content prefix as safe text is drawn, and never
// narrower than safe text's least width: a notice at 40 columns is several
// rows, whole words on each. A plain frame and a coloured one draw the same
// characters: the style sets the width and nothing else.
func wordsWithPrefix(line string, width int) []string {
	width = max(width, minContentWidth) - len(contentPrefix)
	wrapped := lipgloss.NewStyle().Width(width).Render(safeLine(line))
	var out []string
	for _, l := range strings.Split(wrapped, "\n") {
		out = append(out, contentPrefix+strings.TrimRight(l, " "))
	}
	return out
}
