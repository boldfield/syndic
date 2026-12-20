package tui

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// reloadObservationDeadline is how long after a reload begins the strip waits
// for any engine to answer before it says the restart is not confirmed (v12
// delta, section 6). The TUI keeps trying after it.
const reloadObservationDeadline = 15 * time.Second

// maxEngineNotices bounds the engine notices the chat keeps.
const maxEngineNotices = 50

// reloadProbeInterval is how often the hello is read again while the engine
// that carries the reload answers probing: no event follows its barrier.
var reloadProbeInterval = time.Second

// reloadProbeMsg asks for the hello to be read again.
type reloadProbeMsg struct {
	id  string
	gen int
}

// ReloadState is what the TUI knows of a reload in progress: the identifier
// the next run will carry, the run that is ending, and what has been observed
// of the restart so far.
type ReloadState struct {
	ID    string
	RunID string
	// Probing is true while the engine that carries ID answers probing.
	Probing bool
	// Unconfirmed is true once the observation deadline passed with no engine
	// answering at all.
	Unconfirmed bool
}

// reloadBanner is the line the strip shows while a reload is in progress, or "".
func reloadBanner(s State) string {
	switch {
	case s.Reload.ID == "":
		return ""
	case s.Reload.Unconfirmed:
		return "engine: restart not confirmed"
	case s.Reload.Probing:
		return "engine: reloading (probing)"
	}
	return "engine: reloading"
}

// reloadReplyMsg is the outcome of a reload request.
type reloadReplyMsg struct {
	gen   int
	reply wire.ReloadAcceptedReply
	err   error
}

// reloadDeadlineMsg says the observation deadline of reload id has passed.
// Only the newest deadline counts: each loss of the connection starts a new one.
type reloadDeadlineMsg struct {
	id  string
	seq int
}

// cmdReload sends /reload or /reload force. There is no confirmation prompt.
func cmdReload(a *App, args []string) tea.Cmd {
	force := false
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "force":
		force = true
	default:
		a.refusal = "usage: /reload [force]"
		return nil
	}
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	gen, cl := a.gen, a.cl
	return func() tea.Msg {
		reply, err := cl.Reload(context.Background(), force)
		return reloadReplyMsg{gen: gen, reply: reply, err: err}
	}
}

// onReloadReply shows a refusal, or begins the observation of an accepted reload.
func (a *App) onReloadReply(msg reloadReplyMsg) (tea.Model, tea.Cmd) {
	if msg.err == nil {
		// An accepted reload stands even when the connection was lost, and so
		// the generation moved on, before the reply was read.
		return a.onReloadAccepted(msg.reply)
	}
	if msg.gen != a.gen {
		return a, nil
	}
	if msg.err != nil {
		var we *wire.Error
		if !errors.As(msg.err, &we) {
			a.say(formatRefusal(msg.err))
			return a, nil
		}
		switch {
		case we.Code == wire.ErrorCodeRosterInvalid:
			a.addEngineNotices(we.Refusals)
		case we.Code == wire.ErrorCodeBusy && we.Detail != nil && *we.Detail == wire.BusyDetailApply:
			a.say("an apply is in progress; reload when it has finished")
		case we.Code == wire.ErrorCodeBusy && we.Detail != nil && *we.Detail == wire.BusyDetailDelivery:
			a.say("a delivery is in flight; retry shortly, or /reload force")
		case we.Code == wire.ErrorCodeBusy && we.TurnID != nil:
			a.say("a turn is open; /reload force ends it incomplete")
		case we.Code == wire.ErrorCodeBadRequest:
			a.say("this engine cannot reload; restart it by hand")
		default:
			a.say(formatRefusal(msg.err))
		}
		return a, nil
	}
	return a, nil
}

// onReloadAccepted begins the observation of an accepted reload and reconciles
// it with the hello of a connection made since.
func (a *App) onReloadAccepted(reply wire.ReloadAcceptedReply) (tea.Model, tea.Cmd) {
	if a.state.Reload.ID != reply.ReloadID {
		a.state.Reload = ReloadState{ID: reply.ReloadID, RunID: reply.RunID}
		if a.cl != nil {
			return a, tea.Batch(a.observeReloadHello(a.state.Hello), a.armReloadDeadline())
		}
	}
	return a, a.armReloadDeadline()
}

// armReloadDeadline starts the observation deadline of the reload in progress,
// once for each reload.
func (a *App) armReloadDeadline() tea.Cmd {
	id := a.state.Reload.ID
	if id == "" || a.reloadTimerFor == id {
		return nil
	}
	a.reloadTimerFor = id
	return a.startReloadDeadline()
}

// startReloadDeadline starts a new deadline, which makes any earlier one stale.
func (a *App) startReloadDeadline() tea.Cmd {
	id := a.state.Reload.ID
	a.reloadDeadlineSeq++
	seq := a.reloadDeadlineSeq
	return tea.Tick(reloadObservationDeadline, func(time.Time) tea.Msg { return reloadDeadlineMsg{id: id, seq: seq} })
}

// onReloadConnectionLost is called when the connection ends while a reload is
// unconfirmed: nothing answers now, so what the last engine said no longer
// stands, and the time without an answer is counted from here.
func (a *App) onReloadConnectionLost() tea.Cmd {
	if a.state.Reload.ID == "" {
		return nil
	}
	a.state.Reload.Probing = false
	return a.startReloadDeadline()
}

// onReloadDeadline says the restart is not confirmed when no engine is
// answering at the deadline. A connection that is still up is an engine still
// answering, so the deadline is armed again.
func (a *App) onReloadDeadline(msg reloadDeadlineMsg) (tea.Model, tea.Cmd) {
	if a.state.Reload.ID != msg.id || msg.seq != a.reloadDeadlineSeq {
		return a, nil
	}
	if a.cl != nil {
		return a, a.startReloadDeadline()
	}
	a.state.Reload.Unconfirmed = true
	return a, nil
}

// observeReloadHello folds the hello of a new connection into the reload in
// progress: an engine answered, and what it answered says whether the reload is
// confirmed, restarting, or some other start.
func (a *App) observeReloadHello(h wire.HelloReply) tea.Cmd {
	r := a.state.Reload
	if r.ID == "" {
		return nil
	}
	r.Unconfirmed = false
	switch {
	case h.ReloadID == r.ID && h.State == "started":
		r = ReloadState{}
	case h.ReloadID == r.ID:
		r.Probing = true
	case h.State == "started" && h.RunID != r.RunID:
		// Another start, not this reload's: nothing more to wait for.
		r = ReloadState{}
	default:
		r.Probing = false
	}
	a.state.Reload = r
	if r.Probing {
		return a.probeReloadHello()
	}
	return nil
}

// probeReloadHello reads the hello again after an interval.
func (a *App) probeReloadHello() tea.Cmd {
	id, gen := a.state.Reload.ID, a.gen
	return tea.Tick(reloadProbeInterval, func(time.Time) tea.Msg { return reloadProbeMsg{id: id, gen: gen} })
}

// onReloadProbe reconnects to read the hello again while the engine still
// answers probing. The strip keeps what it shows meanwhile.
func (a *App) onReloadProbe(msg reloadProbeMsg) (tea.Model, tea.Cmd) {
	if msg.id != a.state.Reload.ID || msg.gen != a.gen || a.cl == nil || !a.state.Reload.Probing {
		return a, nil
	}
	return a, a.reconnectKeeping()
}

// engineNotice is one line the engine refused with, kept with the turn it
// follows and an identifier that survives the trimming of older notices.
type engineNotice struct {
	id    int
	text  string
	after string // the last turn of the chat when the notice arrived, or ""
}

// addEngineNotices adds lines to the chat as engine notices, in order.
func (a *App) addEngineNotices(lines []string) {
	// The whole current list is kept, however long; only older notices go.
	keep := max(maxEngineNotices-len(lines), 0)
	if n := len(a.engineNotices); n > keep {
		a.engineNotices = a.engineNotices[n-keep:]
	}
	after := ""
	if ids := chatTurns(a.state); len(ids) > 0 {
		after = ids[len(ids)-1]
	}
	notices := append([]engineNotice(nil), a.engineNotices...)
	for _, l := range lines {
		a.engineNoticeSeq++
		notices = append(notices, engineNotice{id: a.engineNoticeSeq, text: l, after: after})
	}
	a.engineNotices = notices
}

// engineNoticeRows draws the engine notices as safe text, one item each.
func engineNoticeRows(notices []engineNotice, width int, plain bool) ([]string, []FollowRow) {
	var lines []string
	var rows []FollowRow
	for _, n := range notices {
		item := "engine-notice/" + strconv.Itoa(n.id)
		char := 0
		for _, l := range SafeTextWithPrefix(n.text, width) {
			cl := max(rowChars(l), 1)
			rows = append(rows, FollowRow{Item: item, Char: char, End: char + cl})
			char += cl
			if !plain {
				l = dimmed.Render(l)
			}
			lines = append(lines, l)
		}
	}
	return lines, rows
}

// noticesAfter selects the notices that follow turn id ("" for the head of the chat).
func noticesAfter(notices []engineNotice, id string) []engineNotice {
	var out []engineNotice
	for _, n := range notices {
		if n.after == id {
			out = append(out, n)
		}
	}
	return out
}
