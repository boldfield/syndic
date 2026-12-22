package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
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
	// maxEngineNotices is how many of the reload's notices the chat keeps;
	// the oldest whole notice goes first. A notice is never cut. The cap is
	// of the notices placed by what was drawn at receipt alone: an anchored
	// notice (engineNotice.anchored) is neither counted nor dropped
	// (chat_notice.go).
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
// refusal lines of a reload, in the order received. Where a notice stands is
// one rule, built in placeNotices:
//
//   - A notice is placed between whole items. No item is ever split, and
//     every item's rows are adjacent, so the contract of FollowRow holds.
//   - A notice stands immediately before the first item, in the chat's
//     order, that was not drawn when the notice was received or whose
//     source has changed since then; every item after that point stands
//     after the notice. An item drawn at receipt and unchanged since stands
//     before it.
//   - So content that arrives after a notice, whether a new turn, a held
//     turn of the first load, a new item of the open turn, or more of an
//     item that was already there (a loaded answer replacing "loading…", a
//     growing draft, a new tool line in the progress item), is below the
//     notice and is what a chat following at the bottom shows. A notice's
//     place can move only upward over time, and an item once below a notice
//     stays below it.
//   - Two notices keep their order of receipt.
//
// Whether an item has changed is read from its source, never from its
// rendering: each item has a source key (chat_source.go), a key of the values
// it is built from, the turn's record, the bytes of a body it shows, the
// attempts and tool calls it reads, and of nothing it is drawn with. The
// width, the height, plain mode, /raw, the colours and a table's padding do
// not enter the key, so a resize or a change of mode moves no notice, and a
// body replaced in place by one of the same length is a change all the same.
// drawn holds, by item, the source key of every item the chat drew when the
// notice was received, for as long as the item stands before the notice:
// placeNotices removes an item from it when the item comes to stand after the
// notice, so it stays there.
//
// Two kinds of notice stand by another rule than the items drawn at receipt,
// the notices of a conversation's sandbox state (conversation_sandbox.go):
//
//   - A notice with afterTurns stands before the first turn, in the chat's
//     order, whose id is not in the set, and after every turn when all are.
//     The turns in the set stand before it whatever their items do later: a
//     record read again, an answer loaded in place of "loading…", or the
//     opened turns of a first load drawn when it ends. Turns that arrive
//     later stand after it.
//   - A notice with turn stands immediately after that turn's rows, wherever
//     the turn is drawn, and is not drawn while the turn is not: it is of
//     that turn and goes with it.
//
// Neither kind drags another notice: the rule that a later notice never
// stands before an earlier one is among the notices placed by what was drawn
// at receipt. A notice with conv is of that conversation and is drawn in
// every opening of it, not only the opening it arrived in.
type engineNotice struct {
	id         int               // unique for the life of the process, so a row's anchor survives trimming
	opening    int               // the opening of the chat it arrived in
	conv       string            // the conversation the notice is of, drawn in each opening of it; "" for one of its opening alone
	turn       string            // the turn the notice stands immediately after, and is not drawn without; "" for none
	afterTurns map[string]bool   // the turns the notice stands after, whatever their items do; nil for none
	drawn      map[string]string // by item, its source key at receipt, while it stands before the notice
	headline   string            // the row that heads the notice, drawn as it is; "" for a notice of lines alone
	lines      []string          // raw lines; drawn as safe text
	atWords    bool              // the lines are the TUI's own words, wrapped at spaces rather than wherever the width falls
}

// anchored says whether the notice stands by a turn or a set of turns rather
// than by what was drawn at receipt.
func (n engineNotice) anchored() bool { return n.turn != "" || n.afterTurns != nil }

// noticeItemPrefix begins the item id of a notice's rows.
const noticeItemPrefix = "notice/"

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

// chatDrawn is what the chat draws now, by item: for each item of every turn
// it draws, its source key (chat_source.go). The notices and the fork row are
// not items of a turn and are left out. A turn a first load holds back is not
// drawn, and a chat held entirely draws nothing.
func (a *App) chatDrawn() map[string]string {
	drawn := map[string]string{}
	for _, turn := range a.chatBuild().sources {
		for item, source := range turn {
			drawn[item] = source
		}
	}
	return drawn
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
// stand after what the chat has drawn as they arrive (engineNotice): the
// check runs beside other clients' turns and before the open turn is tested
// (section 3), so a turn may have arrived, or be open, when the lines come,
// and a chat following at the bottom must show the lines and then what the
// turn draws after them.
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
		a.addEngineNotice(a.opening, a.chatDrawn(), we.Refusals)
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

// addEngineNotice adds the refusal lines of a reload to the chat after what
// it has drawn, in the opening named, under the reload's headline
// (addChatNotice, chat_notice.go).
func (a *App) addEngineNotice(opening int, drawn map[string]string, lines []string) {
	a.addChatNotice(opening, drawn, reloadRefusedHeadline, lines, false)
}

// chatNotices is the notices the chat draws now, oldest first: those of the
// present opening, and those of the open conversation whatever opening they
// arrived in.
func (a *App) chatNotices() []engineNotice {
	var out []engineNotice
	for _, n := range a.notices {
		if n.opening == a.opening || n.conv != "" && n.conv == a.conversationID {
			out = append(out, n)
		}
	}
	return out
}

// noticePlace is where one notice stands: before row row of the turn in
// slot slot, or after every turn when slot is the number of slots, or
// nowhere, when skip is set: a notice of a turn the chat does not draw.
// overtook lists the items that stood before the notice until this placement
// and stand after it from now on.
type noticePlace struct {
	slot, row int
	skip      bool
	overtook  []string
}

// atOrBefore reports whether the place is at or before row r of slot i.
func (p noticePlace) atOrBefore(i, r int) bool {
	return p.slot < i || p.slot == i && p.row <= r
}

// before reports whether the place is before q.
func (p noticePlace) before(q noticePlace) bool {
	return p.slot < q.slot || p.slot == q.slot && p.row < q.row
}

// placeNotices finds each notice's place among the rows of the turns the chat
// draws, given in the chat's order by id, with each turn's rows and its
// items' source keys, under the rule of engineNotice: before the first item
// that is not in the notice's drawn set with the source key recorded there,
// or after every turn when every item is. That item and every item after it
// are then removed from the set, so that an item once after the notice stays
// after it, and the place moves only upward: the removed items are the
// place's overtook. A later notice never stands before an earlier one: where
// its rule would put it earlier, the earlier one stands with it, so both have
// moved up and neither down. An anchored notice (engineNotice.anchored) is
// placed by its turn or its set of turns instead, overtakes nothing, and is
// left out of that rule. The places are returned in the notices' order; among
// the notices that are not anchored they are non-decreasing.
func placeNotices(notices []engineNotice, ids []string, turns [][]FollowRow, sources []map[string]string) []noticePlace {
	places := make([]noticePlace, len(notices))
	for k, n := range notices {
		if n.anchored() {
			places[k] = placeAnchored(n, ids)
			continue
		}
		p := noticePlace{slot: len(turns)}
		found := false
		for i, rows := range turns {
			for r := 0; r < len(rows); {
				item := rows[r].Item
				end := r
				for end < len(rows) && rows[end].Item == item {
					end++
				}
				if !found {
					if source, ok := n.drawn[item]; !ok || source != sources[i][item] {
						found = true
						p.slot, p.row = i, r
					}
				}
				if found {
					if _, ok := n.drawn[item]; ok {
						delete(n.drawn, item)
						p.overtook = append(p.overtook, item)
					}
				}
				r = end
			}
		}
		places[k] = p
	}
	next := -1 // the latest notice after k that is not anchored
	for k := len(places) - 1; k >= 0; k-- {
		if notices[k].anchored() {
			continue
		}
		if next >= 0 && !places[k].atOrBefore(places[next].slot, places[next].row) {
			places[k].slot, places[k].row = places[next].slot, places[next].row
		}
		next = k
	}
	return places
}

// placeAnchored is the place of a notice anchored to a turn or to a set of
// turns, among the turns drawn in the chat's order: immediately after its
// turn, or nowhere when that turn is not drawn; before the first turn not in
// its set, or after every turn when all are.
func placeAnchored(n engineNotice, ids []string) noticePlace {
	if n.turn != "" {
		for i, id := range ids {
			if id == n.turn {
				return noticePlace{slot: i + 1}
			}
		}
		return noticePlace{slot: len(ids), skip: true}
	}
	for i, id := range ids {
		if !n.afterTurns[id] {
			return noticePlace{slot: i}
		}
	}
	return noticePlace{slot: len(ids)}
}

// noticeOrder is the notices to draw, as indexes into notices, in the order
// of their places: a notice placed nowhere is left out, and two at one place
// keep their order of receipt.
func noticeOrder(places []noticePlace) []int {
	var order []int
	for k, p := range places {
		if !p.skip {
			order = append(order, k)
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return places[order[i]].before(places[order[j]]) })
	return order
}

// noticeRows draws the notices, in order: the headline, where the notice has
// one, then each line as content, wrapped to the width: safe text wrapped
// where the width falls, or the TUI's own words wrapped at spaces. Each
// notice is one item whose rows count its characters, so a view away from
// the bottom keeps its place on it as rows arrive.
func noticeRows(notices []engineNotice, width int) (lines []string, rows []FollowRow) {
	for _, n := range notices {
		item := fmt.Sprintf("%s%d", noticeItemPrefix, n.id)
		char := 0
		add := func(l string) {
			c := max(rowChars(l), 1)
			lines = append(lines, l)
			rows = append(rows, FollowRow{Item: item, Char: char, End: char + c})
			char += c
		}
		if n.headline != "" {
			add(n.headline)
		}
		for _, raw := range n.lines {
			var rows []string
			if n.atWords {
				rows = wordsWithPrefix(raw, width)
			} else {
				rows = SafeTextWithPrefix(raw, width)
			}
			for _, l := range rows {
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
