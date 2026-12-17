package tui

import (
	"sort"

	tea "github.com/charmbracelet/bubbletea"
)

// The tab's status (v6 addendum 10, section 3). It is decided from the TUI's
// record of the shown conversation's turns, never from what the screen draws,
// and written outside the screen's content.

const clearStatusSequence = "\x1b]7501;state=clear\a"

const (
	statusWorking = "working"
	statusDone    = "done"
	statusError   = "error"
	statusIdle    = "idle"
)

func statusSequence(state string) string {
	return "\x1b]7501;state=" + state + ":app=" + titleProgramName + "\a"
}

// statusTracker holds what the TUI has learned of the shown conversation's
// turns: for each turn whether its record was held as open, and how the last
// turn whose end was learned of ended, until a key or mouse event is received.
type statusTracker struct {
	conv    string
	opening int
	started bool
	open    map[string]bool // a turn's record as first held, then as it stands; an end is final
	ended   string          // the terminal state of the last turn whose end was learned of; "" once a key was received
}

// observe takes the record of the shown conversation's turns from a.
func (t *statusTracker) observe(a *App) {
	if !t.started || t.conv != a.conversationID || t.opening != a.opening {
		*t = statusTracker{started: true, conv: a.conversationID, opening: a.opening, open: map[string]bool{}}
		t.observeTurns(a, false)
		return
	}
	t.observeTurns(a, true)
}

func (t *statusTracker) observeTurns(a *App, learn bool) {
	if a.conversationID == "" {
		return
	}
	for _, id := range shownTurnIDs(a) {
		rec, ok := a.state.Turns[id]
		if !ok {
			continue
		}
		wasOpen, seen := t.open[id]
		if seen && !wasOpen {
			// Held as ended: a late reply does not reopen it, and a later change of
			// the end (incomplete, then overridden) is not learned of again; the
			// override takes a key press, which ends error.
			continue
		}
		open := !isTerminalState(rec.State)
		t.open[id] = open
		if learn && seen && !open {
			t.ended = rec.State
		}
	}
}

// shownTurnIDs is the turns of the shown conversation the TUI holds, oldest first.
func shownTurnIDs(a *App) []string {
	var ids []string
	if sc := a.state.Scope; sc != nil {
		for _, id := range sc.Order {
			if sc.Turns[id] {
				ids = append(ids, id)
			}
		}
		return ids
	}
	for id := range a.state.Turns {
		if c := a.state.TurnConversation[id]; c == "" || c == a.conversationID {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// state is the table of section 3.
func (t *statusTracker) state() string {
	for _, open := range t.open {
		if open {
			return statusWorking
		}
	}
	switch t.ended {
	case "approved", "solo_complete", "overridden":
		return statusDone
	case "incomplete":
		return statusError
	}
	return statusIdle
}

// noteInput ends done and error at any key or mouse event received.
func (a *App) noteInput(msg tea.Msg) {
	if a.reporter == nil || !a.reporter.status {
		return
	}
	switch msg.(type) {
	case tea.KeyMsg, tea.MouseMsg:
		a.reporter.track.ended = ""
	}
}

// syncStatus writes the status when it differs from the last written.
func (a *App) syncStatus() {
	r := a.reporter
	if r == nil || !r.status {
		return
	}
	r.track.observe(a)
	s := r.track.state()
	if r.statusWritten && s == r.statusLast {
		return
	}
	r.statusLast = s
	r.statusWritten = true
	r.write(statusSequence(s))
}
