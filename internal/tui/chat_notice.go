package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The chat's notices (engineNotice, reload.go) carry more than the refusal
// lines of a reload: the two notices of a conversation's sandbox state
// (conversation_sandbox.go) are rows of the chat as well. What is common to
// every notice shown in the chat is here.

// addChatNotice adds a notice to the chat after what it has drawn, in the
// opening named: the headline, if there is one, then the lines, as safe text
// or, with atWords, wrapped at spaces. The oldest notice goes when there are
// more than the chat keeps; a notice is never cut.
func (a *App) addChatNotice(opening int, drawn map[string]string, headline string, lines []string, atWords bool) {
	a.noticeSeq++
	a.notices = append(a.notices, engineNotice{id: a.noticeSeq, opening: opening, drawn: drawn, headline: headline, lines: append([]string(nil), lines...), atWords: atWords})
	if n := len(a.notices) - maxEngineNotices; n > 0 {
		a.notices = append([]engineNotice(nil), a.notices[n:]...)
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
