package tui

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// reloadObservationDeadline is how long the strip waits, from the moment no
// engine is answering, before it says the restart is not confirmed (v12 delta,
// section 6). The TUI keeps trying after it.
const reloadObservationDeadline = 15 * time.Second

// reloadProbeInterval is how often the hello of an engine that answers
// probing is read again, until it says started.
const reloadProbeInterval = time.Second

// reloadProbeTimeout bounds one read of the hello on a connection of its own.
const reloadProbeTimeout = 5 * time.Second

// maxEngineNotices bounds the engine notices the chat keeps. The lines of the
// newest refusal are always kept whole; only older notices go.
const maxEngineNotices = 256

// ReloadState is what the TUI knows of a reload in progress: the identifier
// the next run will carry, the run that is ending, and what has been observed
// of the restart so far.
type ReloadState struct {
	ID    string
	RunID string
	// Probing is true while the engine the TUI is connected to carries ID and
	// answers probing.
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

// reloadProbeMsg says it is time to read the hello of the probing engine again.
// Only the newest chain of probes counts.
type reloadProbeMsg struct {
	id  string
	seq int
}

// reloadHelloMsg is the hello a probe read on a connection of its own, or the
// error that ended the read.
type reloadHelloMsg struct {
	id    string
	seq   int
	hello wire.HelloReply
	err   error
}

// engineNotice is one line the engine refused with, as the chat shows it: it
// stands after the turn that was last in the chat when it arrived, in the
// opening of the chat it arrived in.
type engineNotice struct {
	id      int
	opening int
	after   string
	text    string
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
		return a, a.onReloadAccepted(msg.reply)
	}
	if msg.gen != a.gen {
		return a, nil
	}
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

// onReloadAccepted begins the observation of an accepted reload, unless the
// event already began it, and reconciles it with the hello of a connection
// made since.
func (a *App) onReloadAccepted(reply wire.ReloadAcceptedReply) tea.Cmd {
	if reply.ReloadID == "" || a.state.Reload.ID == reply.ReloadID {
		return nil
	}
	a.state.Reload = ReloadState{ID: reply.ReloadID, RunID: reply.RunID}
	if a.cl == nil {
		// The connection was lost before the reply was read: nothing answers
		// now, and the time without an answer is counted from here.
		return a.startReloadDeadline()
	}
	return a.observeReloadHello(a.state.Hello)
}

// startReloadDeadline starts a new deadline, which makes any earlier one stale.
func (a *App) startReloadDeadline() tea.Cmd {
	id := a.state.Reload.ID
	a.reloadDeadlineSeq++
	seq := a.reloadDeadlineSeq
	return tea.Tick(reloadObservationDeadline, func(time.Time) tea.Msg { return reloadDeadlineMsg{id: id, seq: seq} })
}

// onReloadConnectionLost is called when the connection ends: nothing answers
// now, so what the last engine said no longer stands, and the time without an
// answer is counted from here.
func (a *App) onReloadConnectionLost() tea.Cmd {
	if a.state.Reload.ID == "" {
		return nil
	}
	a.state.Reload.Probing = false
	a.reloadProbeSeq++ // the probes of the lost connection stop
	return a.startReloadDeadline()
}

// onReloadDeadline says the restart is not confirmed when no engine has
// answered since the deadline began. The connection is dropped only by a loss,
// and each loss starts a newer deadline, so a connection that is up at the
// newest deadline is an engine that is answering.
func (a *App) onReloadDeadline(msg reloadDeadlineMsg) (tea.Model, tea.Cmd) {
	if a.state.Reload.ID != msg.id || msg.seq != a.reloadDeadlineSeq || a.cl != nil {
		return a, nil
	}
	a.state.Reload.Unconfirmed = true
	return a, nil
}

// observeReloadHello folds the hello of the engine the TUI is connected to
// into the reload in progress: an engine answered, and what it answered says
// whether the reload is confirmed, restarting, or some other start. While the
// engine answers probing its hello is read again until it says otherwise.
func (a *App) observeReloadHello(h wire.HelloReply) tea.Cmd {
	r := a.state.Reload
	if r.ID == "" {
		return nil
	}
	wasProbing := r.Probing
	r.Unconfirmed = false
	switch {
	case h.ReloadID == r.ID && h.State == "started":
		r = ReloadState{}
	case h.ReloadID == r.ID:
		r.Probing = true
	case h.RunID == r.RunID:
		// The run that is ending still answers: the reload has not begun its start.
		r.Probing = false
	default:
		// Another start, not this reload's: nothing more to wait for.
		r = ReloadState{}
	}
	a.state.Reload = r
	if r.Probing && !wasProbing {
		a.reloadProbeSeq++
		return a.nextReloadProbe()
	}
	return nil
}

// nextReloadProbe waits, then reads the hello again.
func (a *App) nextReloadProbe() tea.Cmd {
	id, seq := a.state.Reload.ID, a.reloadProbeSeq
	return tea.Tick(reloadProbeInterval, func(time.Time) tea.Msg { return reloadProbeMsg{id: id, seq: seq} })
}

// reloadProbeNow reads the hello at once, as when engine_started of the
// reload arrives: the event can be journaled before a start fails, so only the
// hello confirms it.
func (a *App) reloadProbeNow() tea.Cmd {
	if !a.state.Reload.Probing || a.cl == nil {
		return nil
	}
	a.reloadProbeSeq++
	_, cmd := a.onReloadProbe(reloadProbeMsg{id: a.state.Reload.ID, seq: a.reloadProbeSeq})
	return cmd
}

// onReloadProbe reads the hello on a connection of its own, so the connection
// the TUI is subscribed on is never dropped to ask.
func (a *App) onReloadProbe(msg reloadProbeMsg) (tea.Model, tea.Cmd) {
	r := a.state.Reload
	if r.ID != msg.id || msg.seq != a.reloadProbeSeq || !r.Probing || a.cl == nil {
		return a, nil
	}
	ctx, socket := a.ctx, a.socket
	return a, func() tea.Msg {
		h, err := readHello(ctx, socket)
		return reloadHelloMsg{id: msg.id, seq: msg.seq, hello: h, err: err}
	}
}

// readHello dials, reads the hello and hangs up.
func readHello(ctx context.Context, socket string) (wire.HelloReply, error) {
	ctx, cancel := context.WithTimeout(ctx, reloadProbeTimeout)
	defer cancel()
	cl, err := client.Dial(ctx, socket, "syndic-tui", "0")
	if err != nil {
		return wire.HelloReply{}, err
	}
	h := cl.Hello()
	_ = cl.Close()
	return h, nil
}

// onReloadHello folds a probe's hello into the reload. Whether an engine is
// answering is the subscribed connection's to say: a probe that fails, or one
// that returns after that connection was lost, changes nothing.
func (a *App) onReloadHello(msg reloadHelloMsg) (tea.Model, tea.Cmd) {
	r := a.state.Reload
	if r.ID != msg.id || msg.seq != a.reloadProbeSeq || !r.Probing || a.cl == nil {
		return a, nil
	}
	if msg.err != nil {
		return a, a.nextReloadProbe()
	}
	if cmd := a.observeReloadHello(msg.hello); cmd != nil {
		return a, cmd
	}
	if a.state.Reload.Probing {
		return a, a.nextReloadProbe()
	}
	if msg.hello.RunID == a.state.Hello.RunID {
		// The engine the TUI is connected to has started: what it says of
		// itself, the roster file included, is asked again.
		a.state.Hello = msg.hello
		return a, a.requestStatus()
	}
	return a, nil
}

// addEngineNotices adds lines to the chat as engine notices, in order, after
// the turn that is last in the chat now.
func (a *App) addEngineNotices(lines []string) {
	after := ""
	if ids := chatTurns(a.state); len(ids) > 0 {
		after = ids[len(ids)-1]
	}
	keep := max(maxEngineNotices-len(lines), 0)
	if n := len(a.engineNotices); n > keep {
		a.engineNotices = a.engineNotices[n-keep:]
	}
	notices := append([]engineNotice(nil), a.engineNotices...)
	for _, l := range lines {
		a.noticeSeq++
		notices = append(notices, engineNotice{id: a.noticeSeq, opening: a.opening, after: after, text: l})
	}
	a.engineNotices = notices
}

// openingNotices is the engine notices of the current opening of the chat.
func (a *App) openingNotices() []engineNotice {
	var out []engineNotice
	for _, n := range a.engineNotices {
		if n.opening == a.opening {
			out = append(out, n)
		}
	}
	return out
}

// engineNoticeRows draws engine notices as safe text, one item each, under ids
// that do not change as older notices go.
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

// noticesByTurn groups notices by the turn they stand after. A notice whose
// turn is not drawn stands before the first turn.
func noticesByTurn(notices []engineNotice, slots []chatSlot) map[string][]engineNotice {
	if len(notices) == 0 {
		return nil
	}
	drawn := map[string]bool{}
	for _, s := range slots {
		drawn[s.id] = true
	}
	out := map[string][]engineNotice{}
	for _, n := range notices {
		after := n.after
		if !drawn[after] {
			after = ""
		}
		out[after] = append(out[after], n)
	}
	return out
}
