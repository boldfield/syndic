package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Mouse input is opt-in: --mouse at start, or /mouse on|off while running. It
// is never captured under TERM=dumb or with colour off. A left click on a tab
// name switches to it, on a turn's review count opens the reviews drawer on
// that turn, and on a round number in the drawer's header selects that round.
// Every click is mapped from the lines View draws, using the same layout, so
// a click lands on what is on screen; nothing here is a second keyboard.

// wheelRows is how many rows one notch of the mouse wheel scrolls the chat
// or the transcript.
const wheelRows = 3

// drawerFrameMsg is one frame of the reviews drawer sliding open or shut.
type drawerFrameMsg struct{}

// mouseAllowed reports whether the mouse may be captured at all.
func (a *App) mouseAllowed() bool {
	return a.terminalCapabilities.Color
}

// updateMouse handles a mouse event: only a left press does anything, and
// only when the mouse is on.
func (a *App) updateMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if !a.mouseEnabled || a.plainMode() || a.isTerminalTooSmall() {
		return a, nil
	}
	if a.tab == tabChat && len(a.panel) == 0 && msg.Action == tea.MouseActionPress {
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			a.scrollAnswer(-wheelRows)
			return a, nil
		case tea.MouseButtonWheelDown:
			a.scrollAnswer(wheelRows)
			return a, nil
		}
	}
	if a.tab == tabTranscript && len(a.panel) == 0 && msg.Action == tea.MouseActionPress {
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			a.scrollTranscriptRows(-wheelRows)
			return a, nil
		case tea.MouseButtonWheelDown:
			a.scrollTranscriptRows(wheelRows)
			return a, nil
		}
	}
	if msg.Button != tea.MouseButtonLeft || msg.Action != tea.MouseActionPress {
		return a, nil
	}
	return a, a.click(msg.X, msg.Y)
}

// click acts on a click at cell (x, y) of the screen View draws.
func (a *App) click(x, y int) tea.Cmd {
	hs := a.layout()
	switch {
	case y < hs.TabBar:
		for i, sp := range a.tabSpans() {
			if x >= sp.start && x < sp.end {
				if tab(i) != a.tab {
					return a.setTab(tab(i))
				}
				return nil
			}
		}
	case y == hs.TabBar+hs.Body+hs.Rules/2+hs.Banners && hs.Drawer > 0 && a.reviewsDrawer.IsOpen():
		if i, ok := a.reviewsDrawer.RoundAt(x, a.width); ok {
			a.reviewsDrawer.SelectRound(i)
		}
	default:
		if id, ok := a.reviewCountAt(x, y, hs); ok {
			if i := slices.Index(chatTurns(a.state), id); i >= 0 {
				return a.openDrawer(i)
			}
		}
	}
	return nil
}

// tabSpans is the cells each tab's name takes in the tab bar.
func (a *App) tabSpans() []span {
	names := a.tabNames()
	spans := make([]span, len(names))
	pos := 0
	for i, n := range names {
		w := len(n)
		if tab(i) == a.tab {
			w += 2 // its brackets
		}
		spans[i] = span{pos, pos + w}
		pos += w + len(tabGap)
	}
	return spans
}

// reviewCountAt returns the turn whose review count is drawn at cell (x, y):
// the turn's outcome line ends with "· N reviews", and only those cells count.
func (a *App) reviewCountAt(x, y int, hs heights) (string, bool) {
	if a.tab != tabChat || len(a.panel) > 0 {
		return "", false
	}
	chat := a.layoutChat()
	lines, starts := chat.lines, chat.starts
	// Below the tab bar the chat's first line names the conversation, and the
	// fallback rule row follows it.
	row := y - hs.TabBar - 1 - hs.Rules/2
	if a.firstLoadInProgress() {
		// The loading row sits below the conversation line.
		row--
	}
	if row < 0 || row >= a.answerHeight() {
		return "", false
	}
	idx := chat.first + row
	if idx >= len(lines) {
		return "", false
	}
	// starts holds one row per slot the chat draws, which is not always chatTurns.
	slots, _ := chatSlots(a.state, chatTurns(a.state), a.chatIn())
	ids := make([]string, len(slots))
	for i, sl := range slots {
		ids[i] = sl.id
	}
	// The row is a turn's when it is between the turn's start and its end; the rows
	// of an engine notice between turns, or after the last, are no turn's.
	turn := -1
	for i, s := range starts {
		if s <= idx && idx < turnEnd(starts, chat.ends, i, len(lines)) {
			turn = i
		}
	}
	if turn < 0 || turn >= len(ids) || slots[turn].unread {
		return "", false
	}
	// Only the row of the item that draws the count is the turn's button: a
	// notice placed inside the turn's extent, or an answer whose text holds the
	// same words, is not.
	if idx >= len(chat.rows) || !drawsReviewCount(chat.rows[idx].Item, ids[turn]) {
		return "", false
	}
	count := a.reviewCounts[ids[turn]]
	if count == nil || *count < 0 {
		return "", false
	}
	line := ansi.Strip(lines[idx])
	label := fmt.Sprintf("%d reviews", *count)
	at := strings.LastIndex(line, " · "+label)
	if at < 0 {
		return "", false
	}
	start := ansi.StringWidth(line[:at+len(" · ")])
	if x < start || x >= start+len(label) {
		return "", false
	}
	return ids[turn], true
}

// drawsReviewCount reports whether item, a row's item id, is the outcome or the
// draft line of the turn id: the items that end with the review count.
func drawsReviewCount(item, id string) bool {
	name, ok := strings.CutPrefix(item, id+"/")
	if !ok {
		return false
	}
	name, _, _ = strings.Cut(name, "#")
	return name == "outcome" || name == "draft"
}

// setTab switches to tab t as Tab does: the panel and the drawer go, and the
// chat follows its newest turn again.
func (a *App) setTab(t tab) tea.Cmd {
	a.panel = nil
	a.tab = t
	a.chatFollow.End()
	a.tFollow.End()
	if a.tab != tabChat {
		a.reviewsDrawer.ForceClose()
		a.syncDrawerWant()
	}
	a.updateDrawerTurns()
	if t == tabChanges {
		turn := a.changesTurn()
		return tea.Batch(a.ensureTick(), a.touchRecord(turn))
	}
	return a.ensureTick()
}

// syncDrawerWant makes the layout reserve the drawer's lines for as long as
// it shows, which includes the frames of its closing slide.
func (a *App) syncDrawerWant() {
	a.want.Drawer = a.reviewsDrawer.Visible()
}

// openDrawer opens the reviews drawer on the turn at index i of the chat's
// turns, and fetches its reviews.
func (a *App) openDrawer(i int) tea.Cmd {
	turns := chatTurns(a.state)
	if i < 0 || i >= len(turns) || a.width < regionMinWidth || a.height < regionMinHeight {
		return nil
	}
	a.cancelSearch()
	a.updateDrawerTurns()
	a.closeCommandList()
	a.closeFileList()
	a.showShortHelp = false
	a.reviewsDrawer.Open(i, a.plainMode())
	a.syncDrawerWant()
	a.reviewsDrawer.SetDrawerHeight(a.layout().Drawer)
	return tea.Batch(a.fetchReviewsForTurn(turns[i]), a.fetchDeliberationForTurn(turns[i]), a.animateDrawer())
}

// closeDrawer closes the reviews drawer; its lines stay reserved while it slides out.
func (a *App) closeDrawer() tea.Cmd {
	a.reviewsDrawer.Close(a.plainMode())
	a.syncDrawerWant()
	return a.animateDrawer()
}

// animateDrawer schedules the next frame of the drawer's slide, if it is
// sliding and no frame is already on its way. A frame only redraws the
// drawer: it carries no key and sends nothing.
func (a *App) animateDrawer() tea.Cmd {
	if !a.reviewsDrawer.IsAnimating() || a.drawerAnimating {
		return nil
	}
	a.drawerAnimating = true
	return tea.Tick(drawerFrameInterval, func(time.Time) tea.Msg { return drawerFrameMsg{} })
}
