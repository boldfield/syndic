package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// This file is the TUI's side of a reload (v12 delta, section 6): the
// /reload command, each refusal's text, and the observation of the restart
// that an accepted reload, or another client's, sets going.
//
// A reload is confirmed only by a hello carrying its reload_id with state
// started. engine_started is journaled before the start can still fail (R9),
// so it confirms nothing. A hello with the id and state probing is the new
// engine restarting; a started hello of another run without the id is some
// other start, and the engine that is up is not restarting. An engine that
// answers probing, with the id or without it, is read again until it says
// started. No engine answering is not proof of failure: after 15 seconds
// without an answer the strip says the restart is not confirmed, and the TUI
// keeps trying. What a hello proves of a reload, that an engine started with
// its id, is taken from any connection, however stale; what it says of the
// moment, and of which run is up, is taken only from a live one.

const (
	// reloadObservationDeadline is how long no engine may answer before the
	// strip says the restart is not confirmed.
	reloadObservationDeadline = 15 * time.Second
	// reloadProbeInterval is how often hello is read again while the engine
	// the TUI is connected to answers probing, and how long the next
	// connection attempt waits after an engine answered hello and refused
	// status or subscribe.
	reloadProbeInterval = time.Second
	// maxEngineNotices is how many notices the chat keeps; the oldest whole
	// notice goes first. A notice is never cut.
	maxEngineNotices = 20
)

// The texts of section 6.
const (
	reloadUsage           = "usage: /reload [force]"
	reloadBusyTurn        = "a turn is open; /reload force ends it incomplete"
	reloadBusyDelivery    = "a delivery is in flight; retry shortly, or /reload force"
	reloadBusyApply       = "an apply is in progress; reload when it has finished"
	reloadNotUnderstood   = "this engine cannot reload; restart it by hand"
	reloadRefusedHeadline = "reload refused: the roster file is invalid"
)

// reloadReplyMsg is the engine's answer to a /reload: the accepted reply, or
// the refusal. gen is the connection it was asked on.
type reloadReplyMsg struct {
	gen   int
	reply wire.ReloadAcceptedReply
	err   error
}

// reloadDeadlineMsg fires 15 seconds after the observation began or the
// connection was last lost. seq tells a stale one from the current.
type reloadDeadlineMsg struct{ seq int }

// reloadProbeTickMsg asks for hello to be read again while the connected
// engine answers probing. gen and seq fence off an ended chain.
type reloadProbeTickMsg struct{ gen, seq int }

// reloadProbeMsg is what a separate short-lived dial read as hello, or the
// error of the dial.
type reloadProbeMsg struct {
	gen, seq int
	hello    wire.HelloReply
	err      error
}

// engineNotice is lines of the engine's shown in the chat as content: the
// refusal lines of a reload, in the order received. Its place is one rule: a
// notice stands after everything the chat had drawn when it was received,
// and everything drawn later stands after it, whether that is a new turn, a
// turn a first load held back, or later content of the turn that was open.
// So a chat at the bottom shows it as it arrives (v6 addendum 1, section 3),
// and what arrives after it is followed past it. The place is kept as the
// turn the chat drew last at receipt and, by item of that turn, how many of
// its characters were drawn: the content anchors of v6 addendum 1, which
// hold across widths and across a progress line replaced in place.
type engineNotice struct {
	id      int            // unique for the life of the process, so a row's anchor survives trimming
	opening int            // the opening of the chat it arrived in
	after   string         // the turn the chat drew last when it arrived; "" when it drew none
	extent  map[string]int // by item of that turn, the characters of it the chat had drawn
	lines   []string       // raw lines; drawn as safe text
}

// cmdReload sends reload, with force when the one argument is "force". There
// is no confirmation prompt.
func cmdReload(a *App, args []string) tea.Cmd {
	force := false
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "force":
		force = true
	default:
		a.refusal = reloadUsage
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

// chatEnd is where the chat ends now: the turn it draws last and, by item,
// how many characters of that turn it draws, or "" and nil when it draws no
// turn. A turn a first load holds back is not drawn, and a chat held entirely
// ends at its head.
func (a *App) chatEnd() (after string, extent map[string]int) {
	in := a.chatIn()
	slots, _ := chatSlots(a.state, chatTurns(a.state), in)
	if len(slots) == 0 {
		return "", nil
	}
	after = slots[len(slots)-1].id
	_, rows, _, _ := chatRows(a.state, in)
	extent = map[string]int{}
	prefix := after + "/"
	for _, r := range rows {
		if strings.HasPrefix(r.Item, prefix) && r.End > extent[r.Item] {
			extent[r.Item] = r.End
		}
	}
	return after, extent
}

// onReloadReply shows a refusal or begins observing an accepted reload. An
// accepted reply never replaces an observation in progress for a different
// reload id: the reply is of a reload whose stopping event was missed and
// whose start the newer reload's run has since outlived, and it changes
// nothing. With no other observation in progress it begins the reload's own,
// as when the connection was lost before the stopping event. An engine's
// refusal is shown whatever connection it arrived on: the engine answered it,
// and a reconnect in between does not unsay it. A transport failure of a
// connection since replaced is dropped like any stale message. Refusal lines
// go where the chat ends as they arrive: the check runs beside other clients'
// turns and before the open turn is tested (section 3), so a turn may have
// arrived, or be open, when the lines come, and a chat following at the
// bottom must show the lines and then what the turn draws after them.
func (a *App) onReloadReply(msg reloadReplyMsg) tea.Cmd {
	if msg.err == nil {
		if r := a.state.Reload; r != nil && r.ID != msg.reply.ReloadID {
			return nil
		}
		return a.beginReload(msg.reply.ReloadID, msg.reply.RunID)
	}
	var we *wire.Error
	if !errors.As(msg.err, &we) {
		if msg.gen != a.gen {
			return nil
		}
		a.say(formatRefusal(msg.err))
		return nil
	}
	switch we.Code {
	case wire.ErrorCodeRosterInvalid:
		if len(we.Refusals) == 0 {
			a.say(formatRefusal(msg.err))
			return nil
		}
		after, extent := a.chatEnd()
		a.addEngineNotice(a.opening, after, extent, we.Refusals)
	case wire.ErrorCodeBusy:
		switch {
		case we.TurnID != nil:
			a.say(reloadBusyTurn)
		case we.Detail != nil && *we.Detail == wire.BusyDetailDelivery:
			a.say(reloadBusyDelivery)
		case we.Detail != nil && *we.Detail == wire.BusyDetailApply:
			a.say(reloadBusyApply)
		default:
			a.say(formatRefusal(msg.err))
		}
	case wire.ErrorCodeBadRequest:
		a.say(reloadNotUnderstood)
	default:
		a.say(formatRefusal(msg.err))
	}
	return nil
}

// addEngineNotice adds the lines to the chat after what it had drawn of the
// turn named, in the opening named. The oldest notice goes when there are more
// than the chat keeps; a notice is never cut.
func (a *App) addEngineNotice(opening int, after string, extent map[string]int, lines []string) {
	a.noticeSeq++
	a.notices = append(a.notices, engineNotice{id: a.noticeSeq, opening: opening, after: after, extent: extent, lines: append([]string(nil), lines...)})
	if n := len(a.notices) - maxEngineNotices; n > 0 {
		a.notices = append([]engineNotice(nil), a.notices[n:]...)
	}
}

// noticesOf is the notices of one chat opening, oldest first.
func (a *App) noticesOf(opening int) []engineNotice {
	var out []engineNotice
	for _, n := range a.notices {
		if n.opening == opening {
			out = append(out, n)
		}
	}
	return out
}

// noticePlaces is where the chat draws its notices: at its head, within or
// after the turn named, or after every turn. The one rule is that a notice
// stands after everything the chat had drawn when it was received, and
// everything drawn later stands after it. A notice received when the chat
// drew no turn heads it, and every turn drawn later, a first load's held
// turns included, follows it. One received after a drawn turn stands in that
// turn after the characters of it then drawn (spliceNotices), so the turn's
// later content, an open turn's answer for one, follows it. One whose turn is
// no longer drawn at all follows everything that is.
type noticePlaces struct {
	head  []engineNotice
	after map[string][]engineNotice
	tail  []engineNotice
}

// placeNotices sorts the notices by place, given the slots the chat draws.
func placeNotices(notices []engineNotice, slots []chatSlot) noticePlaces {
	var p noticePlaces
	if len(notices) == 0 {
		return p
	}
	drawn := make(map[string]bool, len(slots))
	for _, sl := range slots {
		drawn[sl.id] = true
	}
	p.after = map[string][]engineNotice{}
	for _, n := range notices {
		switch {
		case n.after == "":
			p.head = append(p.head, n)
		case drawn[n.after]:
			p.after[n.after] = append(p.after[n.after], n)
		default:
			p.tail = append(p.tail, n)
		}
	}
	return p
}

// noticeSplit is the row of the turn before which the notice stands: the
// first row that begins past what the chat had drawn of its item when the
// notice was received, or that is of an item not then drawn; len(rows) when
// every row was. A row that begins within what was drawn stands before the
// notice however it has grown since, so a progress line replaced in place
// stays where it was while the tool lines and the answer that come after it
// follow the notice.
func noticeSplit(n engineNotice, rows []FollowRow) int {
	for i, r := range rows {
		if e, ok := n.extent[r.Item]; !ok || r.Char >= e {
			return i
		}
	}
	return len(rows)
}

// spliceNotices draws the notices that stand in one turn among its rows, each
// before the row noticeSplit names, in the order received. A notice is never
// drawn before an older one: a later notice whose place is earlier, because
// the turn drew less when it was received, stands with the older.
func spliceNotices(lines []string, rows []FollowRow, notices []engineNotice, width int) ([]string, []FollowRow) {
	if len(notices) == 0 {
		return lines, rows
	}
	at := make([]int, len(notices))
	for i, n := range notices {
		at[i] = noticeSplit(n, rows)
	}
	outLines := make([]string, 0, len(lines))
	outRows := make([]FollowRow, 0, len(rows))
	k := 0
	for i := 0; i <= len(rows); i++ {
		for k < len(notices) && at[k] <= i {
			nl, nr := noticeRows(notices[k:k+1], width)
			outLines, outRows = append(outLines, nl...), append(outRows, nr...)
			k++
		}
		if i < len(rows) {
			outLines, outRows = append(outLines, lines[i]), append(outRows, rows[i])
		}
	}
	return outLines, outRows
}

// noticeRows draws the notices, in order: a headline, then each line as
// content, wrapped to the width. Each notice is one item whose rows count its
// characters, so a view away from the bottom keeps its place on it as rows
// arrive.
func noticeRows(notices []engineNotice, width int) (lines []string, rows []FollowRow) {
	for _, n := range notices {
		item := fmt.Sprintf("notice/%d", n.id)
		char := 0
		add := func(l string) {
			c := max(rowChars(l), 1)
			lines = append(lines, l)
			rows = append(rows, FollowRow{Item: item, Char: char, End: char + c})
			char += c
		}
		add(reloadRefusedHeadline)
		for _, raw := range n.lines {
			for _, l := range SafeTextWithPrefix(raw, width) {
				add(l)
			}
		}
	}
	return lines, rows
}

// beginReload starts observing the reload id, whose ending run is oldRun,
// unless a hello already confirmed it or its observation already began. An
// observation begins once, on the accepted reply or the stopping event,
// whichever is handled first: a reply or event handled late, after the
// observation it began ended with its confirmation or with some other start,
// reopens nothing. A live stopping event of another reload replaces an
// observation in progress, since the engine that stops is the one that was
// up; an accepted reply does not, which onReloadReply sees to. The latest
// hello an engine answered and is held to be answering, whether on the
// connection held, on one being made or by a probe, settles what can be
// settled at once: the new engine may have answered probing before the
// accepted reply was handled.
func (a *App) beginReload(id, oldRun string) tea.Cmd {
	if id == "" || a.confirmedReloads[id] || a.observedReloads[id] {
		return nil
	}
	if a.observedReloads == nil {
		a.observedReloads = map[string]bool{}
	}
	a.observedReloads[id] = true
	a.state.Reload = &ReloadState{ID: id, OldRun: oldRun}
	var cmds []tea.Cmd
	if a.lastHello != nil {
		a.observeReloadHello(*a.lastHello, true)
	}
	if cmd := a.reloadProbeChain(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if a.state.Reload != nil && a.cl == nil && a.pending == nil {
		cmds = append(cmds, a.armReloadDeadline())
	}
	return tea.Batch(cmds...)
}

// observeReloadHello folds what an engine answered as hello into the
// observation. What the hello proves is recorded whatever connection it came
// on, so a reload confirmed before its accepted reply or stopping event is
// handled is never observed afterwards, and a confirmation read just before
// the connection was lost is not lost with it. What it says of the moment,
// that an engine answers and answers probing, is recorded only when live:
// when the engine that answered is held to be answering still.
func (a *App) observeReloadHello(h wire.HelloReply, live bool) {
	if h.ReloadID != "" && h.State == "started" {
		if a.confirmedReloads == nil {
			a.confirmedReloads = map[string]bool{}
		}
		a.confirmedReloads[h.ReloadID] = true
	}
	if live {
		a.lastHello = &h
	}
	r := a.state.Reload
	if r == nil {
		return
	}
	switch client.ClassifyReloadHello(h, r.ID) {
	case client.ReloadConfirmed:
		a.state.Reload = nil
	case client.ReloadRestarting:
		if live {
			r.Unconfirmed, r.Probing = false, true
		}
	case client.ReloadOtherStart:
		if !live {
			// A hello of an earlier connection's run says nothing of what is
			// up now: only the reload's own id proves anything when stale.
			return
		}
		if h.State == "started" && h.RunID != r.OldRun {
			// Some other start: the old run has ended and the engine that is
			// up is not restarting.
			a.state.Reload = nil
			return
		}
		// The old run still stopping, or another start still probing. The
		// latter is read again until it says started (reloadProbeChain).
		r.Unconfirmed, r.Probing = false, false
	}
}

// engineAnswersProbing reports whether the engine the TUI is connected to
// answered probing as its latest hello, with the observed reload's id or
// without it. Either way nothing follows the started barrier (R9) but hello
// itself, so hello is what is read again.
func (a *App) engineAnswersProbing() bool {
	return a.cl != nil && a.lastHello != nil && a.lastHello.State == "probing"
}

// onReloadConnectionLost is called when a connection the TUI held, or one an
// engine had answered hello on, is gone. Nothing is answering now: probing
// is no longer what is seen, and the 15 seconds run from here.
func (a *App) onReloadConnectionLost() tea.Cmd {
	a.lastHello = nil
	r := a.state.Reload
	if r == nil {
		return nil
	}
	r.Probing = false
	return a.armReloadDeadline()
}

// onReloadAnswered is called when an engine answered hello on a connection
// that then ended with its refusal of status or subscribe. The engine is
// answering, so what its hello said stands, and the 15 seconds run from
// this answer.
func (a *App) onReloadAnswered() tea.Cmd {
	if a.state.Reload == nil {
		return nil
	}
	return a.armReloadDeadline()
}

// armReloadDeadline starts the 15 seconds, replacing any pending deadline.
func (a *App) armReloadDeadline() tea.Cmd {
	a.reloadSeq++
	seq := a.reloadSeq
	return tea.Tick(reloadObservationDeadline, func(time.Time) tea.Msg { return reloadDeadlineMsg{seq: seq} })
}

// onReloadDeadline marks the restart not confirmed when the deadline is the
// current one and no engine is answering. A deadline that finds the TUI
// connected, or an engine's hello answered on a connection being made,
// changes nothing: an engine answered, and losing it arms another.
func (a *App) onReloadDeadline(msg reloadDeadlineMsg) {
	r := a.state.Reload
	if msg.seq != a.reloadSeq || r == nil || a.cl != nil || a.pending != nil {
		return
	}
	r.Unconfirmed = true
	r.Probing = false
}

// reloadProbeChain begins reading hello again every second while a reload is
// observed and the TUI is connected to an engine answering probing, or
// returns nil. With the reload's id, the engine is the restart, and its
// started hello confirms the reload; without it, it is some other start,
// which its started hello establishes and which ends the observation. The
// connection itself is kept: only the started barrier (R9) is being waited
// for, and no event follows it.
func (a *App) reloadProbeChain() tea.Cmd {
	if a.state.Reload == nil || !a.engineAnswersProbing() {
		return nil
	}
	a.probeSeq++
	return reloadProbeTickCmd(a.gen, a.probeSeq)
}

func reloadProbeTickCmd(gen, seq int) tea.Cmd {
	return tea.Tick(reloadProbeInterval, func(time.Time) tea.Msg { return reloadProbeTickMsg{gen: gen, seq: seq} })
}

// onReloadProbeTick reads hello with a dial of its own, while the chain is
// current and there is still a probing engine to ask.
func (a *App) onReloadProbeTick(msg reloadProbeTickMsg) tea.Cmd {
	if msg.gen != a.gen || msg.seq != a.probeSeq || a.state.Reload == nil || !a.engineAnswersProbing() {
		return nil
	}
	return reloadHelloCmd(a.ctx, a.socket, msg.gen, msg.seq)
}

// reloadHelloCmd dials, takes the hello and closes.
func reloadHelloCmd(ctx context.Context, socket string, gen, seq int) tea.Cmd {
	return func() tea.Msg {
		cl, err := client.Dial(ctx, socket, "syndic-tui", "0")
		if err != nil {
			return reloadProbeMsg{gen: gen, seq: seq, err: err}
		}
		h := cl.Hello()
		_ = cl.Close()
		return reloadProbeMsg{gen: gen, seq: seq, hello: h}
	}
}

// onReloadProbe folds the hello a probe read, and asks again in a second
// while the engine still answers probing. A dial that failed while the
// connection stands is asked again too; the connection's loss ends the chain.
// A hello that ends the observation, the reload's confirmation or another
// start's started hello, refreshes status, so the roster banner reads the
// finished manifest. A probe of an ended chain still proves what its hello
// proves: a started hello read just before the connection was lost confirms
// the reload; what it said of the moment is not taken, and it asks nothing
// more.
func (a *App) onReloadProbe(msg reloadProbeMsg) tea.Cmd {
	current := msg.gen == a.gen && msg.seq == a.probeSeq && a.cl != nil
	observed := a.state.Reload != nil
	if msg.err == nil {
		a.observeReloadHello(msg.hello, current)
	}
	if !current || !observed {
		return nil
	}
	if a.state.Reload == nil {
		return a.requestStatus()
	}
	if a.engineAnswersProbing() {
		return reloadProbeTickCmd(msg.gen, msg.seq)
	}
	return nil
}

// reloadOfStopping is the reload_id an engine_stopping event carries, and the
// run that is ending, or "" when the stop is not a reload.
func reloadOfStopping(s State, f wire.Frame) (id, oldRun string) {
	var body wire.EvEngineStopping
	if f.Kind != wire.EventKindEngineStopping || json.Unmarshal(f.Body, &body) != nil || body.ReloadID == "" {
		return "", ""
	}
	oldRun = body.RunID
	if oldRun == "" {
		oldRun = s.Run.ID
	}
	if oldRun == "" {
		oldRun = s.Hello.RunID
	}
	return body.ReloadID, oldRun
}
