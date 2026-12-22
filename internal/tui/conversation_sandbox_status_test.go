package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// phrases is which of the three phrases of the v26 delta the status line
// carries, joined by "|" in the order of their constants; "" for none.
func (r *sandboxRig) phrases() string {
	r.t.Helper()
	return phrasesIn(r.app.statusLine(200))
}

func phrasesIn(line string) string {
	var got []string
	for _, p := range []string{phraseNoSandbox, phraseNotPermitted, phraseChecking} {
		if strings.Contains(line, p) {
			got = append(got, p)
		}
	}
	return strings.Join(got, "|")
}

// wantPhrase checks the status line as drawn now, through App.View's last
// row as well as the line alone.
func (r *sandboxRig) wantPhrase(what, want string) {
	r.t.Helper()
	if got := r.phrases(); got != want {
		r.t.Errorf("%s: status line carries %q, want %q (line %q)", what, got, want, r.app.statusLine(200))
	}
	if got := phrasesIn(r.footer()); got != want {
		r.t.Errorf("%s: View's status row carries %q, want %q", what, got, want)
	}
}

// footer is the last row of the frame: the status line.
func (r *sandboxRig) footer() string {
	rows := strings.Split(r.app.View(), "\n")
	return rows[len(rows)-1]
}

// screen is the frame with its rows joined by single spaces, so a notice the
// chat wrapped is found whole.
func (r *sandboxRig) screen() string { return flat(r.app.View()) }

// noticeCounts is how many times each notice of this delta is in the chat
// of the open conversation: among the notices of its opening, each a notice
// of one line and no headline.
func (r *sandboxRig) noticeCounts() (present, admitted int) {
	for _, n := range r.app.chatNotices() {
		if n.headline != "" || len(n.lines) != 1 {
			continue
		}
		switch n.lines[0] {
		case noticePresentState:
			present++
		case noticeAdmittedTurn:
			admitted++
		}
	}
	return present, admitted
}

// wantNotice checks whether each notice is in the chat of the open
// conversation: among its notices, and whole in the chat's rows.
func (r *sandboxRig) wantNotice(what string, present, admitted bool) {
	r.t.Helper()
	p, ad := r.noticeCounts()
	if (p > 0) != present {
		r.t.Errorf("%s: the notice of the present state in the chat %d times, want shown %v", what, p, present)
	}
	if (ad > 0) != admitted {
		r.t.Errorf("%s: the notice of the admitted turn in the chat %d times, want shown %v", what, ad, admitted)
	}
	r.wantNoticeRows(what, present, admitted)
}

// wantNoticeCounts checks how many times each notice is in the chat of the
// open conversation, and that the chat's rows carry each one that is.
func (r *sandboxRig) wantNoticeCounts(what string, present, admitted int) {
	r.t.Helper()
	p, ad := r.noticeCounts()
	if p != present || ad != admitted {
		r.t.Errorf("%s: the notices in the chat: present state %d, admitted turn %d; want %d and %d", what, p, ad, present, admitted)
	}
	r.wantNoticeRows(what, present > 0, admitted > 0)
}

// wantNoticeRows checks the rows of the chat as laid out now, joined, for
// each notice whole.
func (r *sandboxRig) wantNoticeRows(what string, present, admitted bool) {
	r.t.Helper()
	body := flat(chatBody(r.app))
	if got := strings.Contains(body, noticePresentState); got != present {
		r.t.Errorf("%s: the notice of the present state in the chat's rows = %v, want %v:\n%s", what, got, present, chatBody(r.app))
	}
	if got := strings.Contains(body, noticeAdmittedTurn); got != admitted {
		r.t.Errorf("%s: the notice of the admitted turn in the chat's rows = %v, want %v:\n%s", what, got, admitted, chatBody(r.app))
	}
}

// submit hands the App the reply to a submit of the open conversation.
func (r *sandboxRig) submit(id, sandbox string, notApplied bool) {
	r.t.Helper()
	r.update(submitMsg{turnID: id, conversationID: r.app.conversationID, sub: submission{id: "sub-" + id, input: "hi", opening: r.app.opening, openingSet: true}, sandbox: sandbox, optOutNotApplied: notApplied})
}

// frame hands the App an event of the present connection.
func (r *sandboxRig) frame(kind string, seq int64, body any) {
	r.t.Helper()
	b, _ := json.Marshal(body)
	r.update(eventMsg{gen: r.app.gen, frame: wire.Frame{Type: "event", Kind: kind, Seq: seq, At: "2026-12-20T12:00:00Z", Body: b}})
}

// endTurn ends the turn as the engine's event does.
func (r *sandboxRig) endTurn(id string) {
	r.t.Helper()
	r.frame(wire.EventKindTurnState, 500, wire.EvTurnState{TurnID: id, State: "approved"})
	if ti := r.app.state.Turns[id]; !isTerminalState(ti.State) {
		r.t.Fatalf("turn %s did not end: %+v", id, ti)
	}
}

// turnSubmitted hands the App the turn_submitted event of the turn.
func (r *sandboxRig) turnSubmitted(id, conv string, seq int64) {
	r.t.Helper()
	r.frame(wire.EventKindTurnSubmitted, seq, wire.EvTurnSubmitted{TurnID: id, SubmissionID: "sub-" + id, Preset: "review", ConversationID: conv})
}

// enter types text and Enter, runs the submit the App sends against the
// engine, and hands the App the reply. It fails when nothing was sent or the
// submit was refused.
func (r *sandboxRig) enter(text string) submitMsg {
	r.t.Helper()
	reply := r.sendEnter(text)
	r.update(reply)
	return reply
}

// sendEnter is enter with the reply returned unhandled, so a test can hand
// it to the App after another reply.
func (r *sandboxRig) sendEnter(text string) submitMsg {
	r.t.Helper()
	r.app.input.SetValue(text)
	r.update(tea.KeyMsg{Type: tea.KeyEnter})
	var reply *submitMsg
	for _, m := range r.others {
		if sm, ok := m.(submitMsg); ok {
			reply = &sm
		}
	}
	if reply == nil {
		r.t.Fatalf("Enter sent no submit; message line %q", r.app.refusal)
	}
	if reply.err != nil {
		r.t.Fatalf("the submit was refused: %v", reply.err)
	}
	return *reply
}

// readRecords hands the App the replies to the turn records the last
// message had it read, and to those each of them had it read in turn.
func (r *sandboxRig) readRecords() {
	r.t.Helper()
	pending := r.others
	for len(pending) > 0 {
		var next []tea.Msg
		for _, m := range pending {
			if tm, ok := m.(turnMsg); ok {
				r.update(tm)
				next = append(next, r.others...)
			}
		}
		pending = next
	}
}

// submitted is the submits the engine received.
func (e *sandboxEngine) submitted() []wire.SubmitRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]wire.SubmitRequest(nil), e.submits...)
}

// answerTurn makes the engine answer a turn request for id with rep.
func (e *sandboxEngine) answerTurn(id string, rep wire.TurnReply) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.turns == nil {
		e.turns = map[string]wire.TurnReply{}
	}
	e.turns[id] = rep
}

// Snapshots the status line tests draw from, each valid by section 3.
var (
	// noneFix is the opt-out in force under a roster that sandboxes.
	noneFix = wire.ConversationSandboxReply{OptOut: true, Seq: 4, Permitted: true, RosterSandbox: "required", NextTurn: "none"}
	// plainFix is a conversation with no opt-out under a roster that sandboxes.
	plainFix = wire.ConversationSandboxReply{OptOut: false, Seq: 5, Permitted: true, RosterSandbox: "required", NextTurn: "required"}
	// noneRosterFix is a stored opt-out under a roster whose sandbox is
	// "none" with the key false: every turn runs unconfined.
	noneRosterFix = wire.ConversationSandboxReply{OptOut: true, Seq: 6, Permitted: false, RosterSandbox: "none", NextTurn: "none"}
	// noneRosterPlainFix is no opt-out under a roster whose sandbox is "none".
	noneRosterPlainFix = wire.ConversationSandboxReply{OptOut: false, Seq: 7, Permitted: false, RosterSandbox: "none", NextTurn: "none"}
)

// Line 25: idle, each snapshot gives its phrase, and the notices follow the
// snapshot: the notice of the present state on the read that gives a stored
// opt-out the roster no longer permits, neither notice for the same
// conversation under a roster whose sandbox is "none", and no phrase for a
// conversation with no opt-out under either roster.
func TestSandboxStatusIdlePhrases(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.wantPhrase("between the connection and the read's answer", phraseChecking)
	r.wantNoticeCounts("while checking", 0, 0)
	for _, c := range []struct {
		name   string
		f      wire.ConversationSandboxReply
		want   string
		notice bool // this read shows the notice of the present state, in the chat while this snapshot is held
	}{
		{"opt-out in force", noneFix, phraseNoSandbox, false},
		{"stored opt-out, key withdrawn", openFix, phraseNotPermitted, true},
		{"no opt-out, roster required", plainFix, "", false},
		{"stored opt-out, roster none", noneRosterFix, phraseNoSandbox, false},
		{"no opt-out, roster none", noneRosterPlainFix, "", false},
	} {
		f := at(c.f, r.app.sandboxFloor[sandboxConv]+1)
		eng.reply.Store(&f)
		r.event(sandboxConv, f.Seq, f.OptOut)
		r.wantPhrase(c.name+": the event", phraseChecking)
		r.wantNoticeCounts(c.name+": the event", 0, 0)
		r.handle(r.one(c.name))
		r.wantPhrase(c.name, c.want)
		present := 0
		if c.notice {
			present = 1
		}
		r.wantNoticeCounts(c.name, present, 0)
	}
}

// Line 25: the phrases are shown in every tab.
func TestSandboxStatusEveryTab(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	for tb, name := range r.app.tabNames() {
		r.app.tab = tab(tb)
		r.wantPhrase("tab "+name, phraseNoSandbox)
	}
	// A conversation without the opt-out carries none, in every tab.
	p := at(plainFix, 8)
	eng.reply.Store(&p)
	r.event(sandboxConv, 8, false)
	r.handle(r.one("the event"))
	for tb, name := range r.app.tabNames() {
		r.app.tab = tab(tb)
		r.wantPhrase("tab "+name+", no opt-out", "")
	}
}

// Line 25: sandbox: checking from a connection, a reconnect and an event
// until an eligible reply is taken, from a read or from a set, and not when
// a read is sent; a refused read leaves it.
func TestSandboxStatusChecking(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	reply := r.one("the opening")
	r.wantPhrase("read sent, not answered", phraseChecking)
	r.handle(reply)
	r.wantPhrase("read answered", phraseNotPermitted)

	eng.reply.Store(&noneFix)
	r.reconnect()
	r.wantPhrase("a reconnect", phraseChecking)
	r.handle(r.one("the reconnect"))
	r.wantPhrase("the reconnect's read answered", phraseNoSandbox)

	p := at(plainFix, 9)
	eng.reply.Store(&p)
	r.event(sandboxConv, 9, false)
	r.wantPhrase("between an event and the read's answer", phraseChecking)
	r.handle(r.one("the event's read"))
	r.wantPhrase("the event's read answered", "")

	// A set's reply ends checking as a read's does.
	n := at(noneFix, 10)
	eng.reply.Store(&n)
	r.event(sandboxConv, 10, true)
	r.wantPhrase("another event", phraseChecking)
	setReply, err := r.set(true, at(noneFix, 11))
	if err != nil {
		t.Fatal(err)
	}
	r.wantPhrase("a set sent, its reply not taken", phraseChecking)
	r.takeSet(setReply)
	r.wantPhrase("the set's reply taken", phraseNoSandbox)

	// A refused read leaves checking, and the TUI sends no other.
	eng.refuse.Store(true)
	r.reconnect()
	r.handle(r.one("the refused read"))
	r.wantPhrase("the read refused", phraseChecking)
	r.wantReads("no read after the refusal", reads(5)...)
}

// Line 25: a read refused leaves sandbox: checking; then each of a newer
// event, /sandbox alone's read and a set of the operator's whose reply is a
// snapshot ends it.
func TestSandboxRefusedReadThenEachMomentEndsChecking(t *testing.T) {
	for _, way := range []string{"event", "read now", "set"} {
		t.Run(way, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.refuse.Store(true)
			r := newSandboxRig(t, eng)
			r.handle(r.one("the connection"))
			r.wantPhrase("refused", phraseChecking)
			eng.refuse.Store(false)
			eng.reply.Store(&noneFix)
			switch way {
			case "event":
				r.event(sandboxConv, noneFix.Seq, true)
				r.wantPhrase("the event, its read not answered", phraseChecking)
				r.handle(r.one("the event"))
			case "read now":
				got := r.run(r.app.readSandboxNow())
				r.wantPhrase("the read sent, not answered", phraseChecking)
				r.handle(got[0])
			case "set":
				setReply, err := r.set(true, noneFix)
				if err != nil {
					t.Fatal(err)
				}
				r.takeSet(setReply)
			}
			r.wantPhrase("checking ended", phraseNoSandbox)
		})
	}
}

// Line 25: an opening shows checking until the read of the conversation
// opened is answered, then what it gives.
func TestSandboxStatusOpening(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("conv-1", phraseNotPermitted)
	eng.reply.Store(&noneFix)
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantPhrase("conv-2 opened, its read not answered", phraseChecking)
	r.handle(r.one("the opening"))
	r.wantPhrase("conv-2's read answered", phraseNoSandbox)
}

// Line 25: a read answered seq 1 and next_turn required on one connection and
// handled after a reconnect to an engine whose read gives seq 1 and next_turn
// none changes nothing shown, and the status line carries no sandbox: when the
// old reply is handled after the new connection's, and before it.
func TestSandboxLateReplyAfterReconnectIsNotDrawn(t *testing.T) {
	for _, oldFirst := range []bool{false, true} {
		name := "old reply after the fresh one"
		if oldFirst {
			name = "old reply before the fresh one"
		}
		t.Run(name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature) // openFix: seq 1, next_turn required
			r := newSandboxRig(t, eng)
			old := r.one("the first connection")
			inForce := at(noneFix, 1) // seq 1, next_turn none, of the engine behind the socket now
			eng.reply.Store(&inForce)
			r.reconnect()
			fresh := r.one("the reconnect")
			r.wantPhrase("reconnected, read not answered", phraseChecking)
			if oldFirst {
				r.handle(old)
				r.wantPhrase("the old reply handled first", phraseChecking)
				r.wantNotice("the old reply handled first", false, false)
				r.handle(fresh)
			} else {
				r.handle(fresh)
				r.wantPhrase("the fresh reply", phraseNoSandbox)
				r.handle(old)
			}
			r.wantPhrase("both handled", phraseNoSandbox)
			r.wantHeld("both handled", &inForce)
			r.wantNotice("both handled", false, false)
		})
	}
}

// Line 25: another client changes the opt-out, with no request by the
// operator of this TUI. Between the event and the answer to the read it sends,
// with no turn open, the status line carries sandbox: checking and neither
// other phrase, the notice of the present state is not shown, and Enter
// submits as at any other time, the reply saying what the turn is; when the
// read is answered the line carries what it gives. One roster throughout,
// sandbox required with the key true: the conversation has no opt-out, the
// other client sets one, so the turn Enter submits is recorded none, and
// the read gives the opt-out in force.
func TestSandboxCheckingEnterSubmits(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&plainFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("no opt-out", "")
	r.wantNotice("no opt-out", false, false)

	// Another client sets the opt-out, which the roster permits.
	inForce := at(noneFix, 8)
	eng.reply.Store(&inForce)
	r.event(sandboxConv, 8, true)
	eventRead := r.one("the event")
	r.wantPhrase("the event, its read not answered", phraseChecking)
	r.wantNotice("while checking", false, false)

	// Enter submits; the engine admits the turn recorded none, and the reply says so.
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, Sandbox: "none"})
	msg := r.enter("hello")
	if got := eng.submitted(); len(got) != 1 || got[0].Input != "hello" {
		t.Fatalf("submits received: %+v", got)
	}
	if msg.sandbox != "none" || r.app.state.Turns["t1"].Sandbox != "none" {
		t.Fatalf("the reply's sandbox was not kept: %+v, record %+v", msg, r.app.state.Turns["t1"])
	}
	r.wantPhrase("a turn recorded none open, no snapshot held", phraseNoSandbox)
	r.wantNotice("the reply", false, false)

	r.handle(eventRead)
	r.wantPhrase("the event's read answered, the turn open", phraseNoSandbox)
	r.wantHeld("the event's read answered", &inForce)
	r.wantNotice("the event's read answered", false, false)
	r.endTurn("t1")
	r.wantPhrase("the turn ended: idle on what the read gave", phraseNoSandbox)
	r.wantNotice("the turn ended", false, false)
}

// Line 25: a submit's reply carrying opt_out_not_applied handled while the
// status line carries sandbox: checking shows the notice of the admitted turn
// then, once, and not again when the read is answered; a turn recorded
// required open with no snapshot held carries none of the three phrases.
func TestSandboxNotAppliedWhileChecking(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	r.wantPhrase("checking", phraseChecking)
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, OptOutNotApplied: true})
	r.enter("hello")
	r.wantNoticeCounts("the reply handled while checking", 0, 1)
	r.wantPhrase("a turn recorded required open, no snapshot held", "")
	r.handle(opening)
	r.wantPhrase("the read answered, the turn open", phraseNotPermitted)
	// The read shows the present state's notice and not the admitted turn's again.
	r.wantNoticeCounts("the read answered", 1, 1)
	r.endTurn("t1")
	r.wantPhrase("the turn ended", phraseNotPermitted)
	r.wantNoticeCounts("the turn ended", 1, 1)
}

// Line 25: under a roster with sandbox required and the key false, a
// conversation with a stored opt-out carries sandboxed: opt-out not permitted
// and never no sandbox, also while a turn admitted there is open; the notice
// of the present state is shown when the conversation is opened and not again
// at each submit; each submit's reply with opt_out_not_applied shows the
// notice of the admitted turn.
func TestSandboxNotPermittedWithTurnOpen(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("opened", phraseNotPermitted)
	r.wantNotice("opened", true, false)

	r.submit("t1", "", true)
	r.wantPhrase("a turn admitted required open", phraseNotPermitted)
	// The admitted turn's notice is shown after the present state's, which stays.
	r.wantNoticeCounts("the first submit", 1, 1)
	if ti := r.app.state.Turns["t1"]; !ti.OptOutNotApplied || ti.Sandbox != "" {
		t.Errorf("the record of t1: %+v", ti)
	}
	r.turnSubmitted("t1", sandboxConv, 100)
	r.wantPhrase("the turn's event", phraseNotPermitted)
	if ti := r.app.state.Turns["t1"]; !ti.OptOutNotApplied || ti.Sandbox != "" || ti.Preset != "review" {
		t.Errorf("the record of t1 after turn_submitted: %+v", ti)
	}
	r.endTurn("t1")
	r.wantPhrase("the turn ended", phraseNotPermitted)

	r.submit("t2", "", true)
	r.wantPhrase("a second turn", phraseNotPermitted)
	r.wantNoticeCounts("the second submit: the admitted turn's notice again, not the present state's", 1, 2)
	r.endTurn("t2")
	r.wantPhrase("idle again", phraseNotPermitted)
}

// Line 25: after a turn admitted under section 4's last row has ended and
// the engine is started again with the key restored, nothing says the
// conversation's turns run sandboxed while the TUI checks, nor after the
// restored key is read: the notice of the present state left with the
// snapshot. A replay of the turn's submit shows the notice of the admitted
// turn once more, beside the first, the status line carries no sandbox, and
// nothing shown says the conversation's turns run sandboxed.
func TestSandboxReplayOfSameSubmissionAfterKeyRestored(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix: the key false, an opt-out stored
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("the key withdrawn", phraseNotPermitted)
	r.wantNotice("the key withdrawn", true, false)

	eng.submit.Store(&wire.SubmitReply{TurnID: "t9", ConversationID: sandboxConv, OptOutNotApplied: true})
	first := r.enter("hello")
	r.wantNoticeCounts("the turn admitted", 1, 1)
	r.wantPhrase("the turn admitted", phraseNotPermitted)
	r.endTurn("t9")

	// The engine is started again with the key restored: the conversation's
	// next turn is recorded none, and the read says so. The chat keeps the
	// admitted turn's notice; the present state's is gone with the snapshot,
	// while the TUI checks and after the read.
	eng.reply.Store(&noneFix)
	r.reconnect()
	r.wantPhrase("reconnected, the read not answered", phraseChecking)
	r.wantNoticeCounts("reconnected, the read not answered", 0, 1)
	r.wantSentenceOnScreen("reconnected, the read not answered", noticePresentState, false)
	r.wantSentenceOnScreen("reconnected, the read not answered", noticeAdmittedTurn, true)
	r.handle(r.one("the reconnect"))
	r.wantPhrase("the key restored", phraseNoSandbox)
	r.wantNoticeCounts("the key restored", 0, 1)
	r.wantSentenceOnScreen("the key restored", noticePresentState, false)

	// The same submission is sent again: the engine replays the stored reply.
	msg, ok := submitCmd(r.app.ctx, r.app.cl, first.sub, nil)().(submitMsg)
	if !ok || msg.err != nil || !msg.optOutNotApplied || msg.turnID != "t9" {
		t.Fatalf("the replay answered %+v", msg)
	}
	if got := eng.submitted(); len(got) != 2 || got[0].SubmissionID != got[1].SubmissionID {
		t.Fatalf("submits received: %+v", got)
	}
	r.update(msg)
	// The replay shows the admitted turn's notice once more, of that turn,
	// beside the first; the present state's is not shown, and the line says
	// what the next turn would be.
	r.wantNoticeCounts("the replay", 0, 2)
	r.wantPhrase("the replay of an ended turn", phraseNoSandbox)
	if s := r.screen(); strings.Contains(s, phraseNotPermitted) {
		t.Errorf("the line says the conversation's turns run sandboxed:\n%s", r.app.View())
	}
	r.wantSentenceOnScreen("the replay", noticePresentState, false)
	if v := flat(r.app.View()); strings.Count(v, noticeAdmittedTurn) != 2 {
		t.Errorf("a chat at the bottom does not show both admitted turn notices:\n%s", r.app.View())
	}
	r.wantNoticeBesideTurn("the replay", "t9", noticeAdmittedTurn)
}

// Line 26: a TUI whose chat shows the notice of the present state,
// reconnected to an engine without the feature, draws nothing from the
// snapshot it held: not the phrase, not the notice. Reconnected again to one
// with the feature, it checks, with the notice still absent, and the read
// that shows the state puts it back.
func TestSandboxPresentStateNoticeLeavesOnEngineWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("the key withdrawn", phraseNotPermitted)
	r.wantNoticeCounts("the key withdrawn", 1, 0)
	r.wantSentenceOnScreen("the key withdrawn", noticePresentState, true)

	eng.features.Store(&[]string{})
	r.reconnect()
	r.wantPhrase("on an engine without the feature", "")
	r.wantNoticeCounts("on an engine without the feature", 0, 0)
	r.wantSentenceOnScreen("on an engine without the feature", noticePresentState, false)
	r.enter("hello")
	r.wantSentenceOnScreen("a turn open on an engine without the feature", noticePresentState, false)
	r.endTurn("t-wire")

	eng.features.Store(&[]string{sandboxFeature})
	r.reconnect()
	r.wantPhrase("on an engine with the feature again", phraseChecking)
	r.wantNoticeCounts("on an engine with the feature again, the read not answered", 0, 0)
	r.handle(r.one("the reconnect"))
	r.wantPhrase("the read answered", phraseNotPermitted)
	r.wantNoticeCounts("the read answered", 1, 0)
	r.wantSentenceOnScreen("the read answered", noticePresentState, true)
}

// Deliverable 4, section 7 ("When the TUI opens such a conversation it
// shows the notice"): where the notice of the present state stands does not
// depend on whether the sandbox read or the turn records arrive first. It
// stands after the conversation's turns, the opened turns of a first load
// included, and before a turn submitted after it; so with the read answered
// during the first load of a conversation longer than the window, a chat
// following at the bottom shows the notice when the load ends. With no first
// load, where the read beats the record of the turn whose submit created the
// conversation, the notice stays after that turn when its record arrives.
func TestSandboxPresentStateNoticeAfterOpenedTurns(t *testing.T) {
	t.Run("read answered during the first load", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		var ids []string
		for i := 1; i <= 6; i++ {
			ids = append(ids, fmt.Sprintf("old-%d", i))
		}
		r := newSandboxRigWith(t, eng, WithConversation(sandboxConv, ids))
		r.resize(120, 30)
		if !r.app.firstLoadInProgress() {
			t.Fatal("no first load in progress at the opening")
		}
		r.handle(r.one("the connection"))
		r.wantPhrase("the read answered during the load", phraseNotPermitted)
		r.wantNoticeCounts("the read answered during the load", 1, 0)

		// The six records arrive, each turn with an answer of several
		// lines, and the load ends: the chat is longer than the window.
		r.fillChat(6)
		if r.app.firstLoadInProgress() {
			t.Fatal("the first load did not end")
		}
		l := r.app.layoutChat()
		if !l.bottom || len(l.lines) <= 30 {
			t.Fatalf("the chat is not at the bottom of more rows than the window: bottom %v, %d rows", l.bottom, len(l.lines))
		}
		r.wantOnScreen("the load ended", noticePresentState)
		r.wantOnScreen("the load ended", "answer 6 line 5")
		body := flat(chatBody(r.app))
		if i, j := strings.Index(body, "answer 6 line 5"), strings.Index(body, noticePresentState); i < 0 || j < i {
			t.Errorf("the notice does not stand after the opened turns: %d, %d:\n%s", i, j, chatBody(r.app))
		}
		r.wantNoticesWhole("the load ended", true, false)

		// A turn submitted after it stands after it.
		r.submit("t1", "", false)
		body = flat(chatBody(r.app))
		if i, j := strings.Index(body, noticePresentState), strings.Index(body, "› hi"); i < 0 || j < i {
			t.Errorf("the turn submitted after the notice does not stand after it: %d, %d:\n%s", i, j, chatBody(r.app))
		}
		r.wantOnScreen("a turn submitted", noticePresentState)
		r.endTurn("t1")
	})
	t.Run("no first load, the read beats the turn record", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		r := newSandboxRigWith(t, eng)
		r.resize(120, 30)
		if r.app.firstLoadInProgress() {
			t.Fatal("a first load with no conversation")
		}
		// The first submit creates the conversation; its reply sends the
		// read, which is answered before the turn's record.
		r.update(submitMsg{turnID: "t1", conversationID: sandboxConv, sub: submission{id: "sub-t1", input: "hello there"}})
		r.handle(r.one("the first submit's read"))
		r.wantPhrase("the read answered", phraseNotPermitted)
		r.wantNoticeCounts("the read answered", 1, 0)
		r.wantOnScreen("the read answered", noticePresentState)

		// The turn's record arrives, changing what the turn draws, and the
		// turn runs: the notice stays after the turn, and on screen.
		r.turnSubmitted("t1", sandboxConv, 100)
		hash := "abcdef1234567890t1"
		r.update(turnMsg{gen: r.app.gen, id: "t1", turn: &wire.TurnReply{State: "author_dispatched", Preset: "review", CandidateHash: &hash}})
		r.wantNoticeCounts("the record read", 1, 0)
		r.wantOnScreen("the record read", noticePresentState)
		body := flat(chatBody(r.app))
		if i, j := strings.Index(body, "hello there"), strings.Index(body, noticePresentState); i < 0 || j < i {
			t.Errorf("the notice does not stand after the turn whose record came after it: %d, %d:\n%s", i, j, chatBody(r.app))
		}
		r.endTurn("t1")
		r.wantOnScreen("the turn ended", noticePresentState)
		body = flat(chatBody(r.app))
		if i, j := strings.Index(body, "hello there"), strings.Index(body, noticePresentState); i < 0 || j < i {
			t.Errorf("the notice moved above the turn when it ended: %d, %d:\n%s", i, j, chatBody(r.app))
		}
	})
}

// Line 25: with a turn recorded required open and no snapshot held after a
// reconnect, the status line carries none of the three phrases; when the read
// is answered, the phrase follows the turn and the snapshot.
func TestSandboxRequiredTurnOpenNoSnapshotAfterReconnect(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.submit("t1", "", true)
	r.turnSubmitted("t1", sandboxConv, 100)
	r.wantPhrase("the turn open", phraseNotPermitted)

	eng.status.Store(&wire.StatusReply{TurnsOpen: []string{"t1"}})
	eng.answerTurn("t1", wire.TurnReply{State: "author_dispatched", Preset: "review"})
	eng.refuse.Store(true)
	r.reconnect()
	r.handle(r.one("the reconnect's refused read"))
	r.wantPhrase("a turn recorded required open, no snapshot held", "")
	if ti, ok := r.app.openTurnOfConversation(); !ok || ti.ID != "t1" || ti.Sandbox != "" {
		t.Fatalf("the open turn of the conversation: %+v, %v", ti, ok)
	}

	eng.refuse.Store(false)
	o := at(openFix, 2)
	eng.reply.Store(&o)
	r.event(sandboxConv, 2, true)
	r.wantPhrase("an event, its read not answered, the turn open", "")
	r.handle(r.one("the event"))
	r.wantPhrase("the read answered, the turn open", phraseNotPermitted)
	r.endTurn("t1")
	r.wantPhrase("the turn ended", phraseNotPermitted)
}

// Line 25: with the TUI holding a snapshot that gives next_turn none, another
// client clears the opt-out while the conversation is idle and the TUI's
// submit is admitted required. The TUI handles the reply before the event of
// the clearing: from that reply on the status line does not carry no sandbox,
// the stale snapshot notwithstanding, nor after the event and the read it
// sends are handled, which is before the turn ends, nor when the turn has
// ended, the idle line then drawn from the refreshed snapshot.
func TestSandboxStaleSnapshotSubmitAdmittedRequired(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("the opt-out in force", phraseNoSandbox)

	// The clearing happened at the engine; the TUI's submit is admitted
	// required, and its reply is handled before the event.
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv})
	r.enter("hello")
	r.wantPhrase("the reply: a turn recorded required, the snapshot stale", "")
	r.wantNotice("the reply", false, false)

	p := at(plainFix, 8)
	eng.reply.Store(&p)
	r.event(sandboxConv, 8, false)
	r.wantPhrase("the clearing event, the turn open", "")
	r.handle(r.one("the event"))
	r.wantPhrase("the refreshed snapshot, the turn open", "")
	r.wantHeld("the refreshed snapshot", &p)
	r.endTurn("t1")
	r.wantPhrase("the turn ended: idle on the refreshed snapshot", "")
}

// Line 26: on an engine without the feature the status line never carries
// sandbox: checking or the other two phrases, at a connection, an opening,
// an event, a reconnect or a submit, and Enter submits.
func TestSandboxStatusWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t)
	r := newSandboxRig(t, eng)
	r.wantPhrase("a connection without the feature", "")
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantPhrase("an opening without the feature", "")
	r.event("conv-2", 4, true)
	r.wantPhrase("an event without the feature", "")
	r.reconnect()
	r.wantPhrase("a reconnect without the feature", "")
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: "conv-2", Sandbox: "none"})
	r.enter("hello")
	if got := eng.submitted(); len(got) != 1 {
		t.Fatalf("submits received: %+v", got)
	}
	r.wantPhrase("a turn open, its reply saying none, without the feature", "")
	r.wantReads("without the feature")
	r.wantNotice("without the feature", false, false)
}

// Line 26: a TUI that held a snapshot, reconnected to an engine without the
// feature, shows nothing from it and submits; reconnected again to one with
// the feature, it sends the read and carries sandbox: checking until the read
// is answered.
func TestSandboxStatusAcrossEngineWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("held", phraseNoSandbox)

	eng.features.Store(&[]string{})
	r.reconnect()
	r.wantPhrase("on an engine without the feature", "")
	r.enter("hello")
	if got := eng.submitted(); len(got) != 1 {
		t.Fatalf("submits received: %+v", got)
	}
	r.wantPhrase("a turn open on an engine without the feature", "")
	r.endTurn("t-wire")
	r.wantPhrase("idle on an engine without the feature", "")

	eng.features.Store(&[]string{sandboxFeature})
	eng.reply.Store(&plainFix)
	r.reconnect()
	r.wantReads("the read sent again", sandboxConv, sandboxConv)
	r.wantPhrase("on an engine with the feature again", phraseChecking)
	r.handle(r.one("the reconnect"))
	r.wantPhrase("the read answered", "")
}

// The phrases are drawn as a warning (no sandbox) and as notices (the other
// two) with styles the TUI has, on a colour terminal; the plain rendering,
// as under NO_COLOR, carries the same words and no style.
func TestSandboxPhraseStyles(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	for _, colour := range []bool{true, false} {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRigWith(t, eng, WithConversation(sandboxConv, nil), WithTerminalCapabilities(TerminalCapabilities{Color: colour}))
		check := func(what, phrase string, style lipgloss.Style) {
			t.Helper()
			line := r.footer()
			if !strings.Contains(line, phrase) {
				t.Fatalf("colour=%v, %s: the status row lacks %q: %q", colour, what, phrase, line)
			}
			styled := strings.Contains(line, style.Render(phrase))
			if styled != colour {
				t.Errorf("colour=%v, %s: styled=%v: %q", colour, what, styled, line)
			}
			if !colour && strings.Contains(line, "\x1b") {
				t.Errorf("colour=%v, %s: a plain frame carries an escape: %q", colour, what, line)
			}
		}
		check("checking", phraseChecking, sandboxNoticeStyle)
		r.handle(r.one("the connection"))
		check("not permitted", phraseNotPermitted, sandboxNoticeStyle)
		eng.reply.Store(&noneFix)
		r.event(sandboxConv, noneFix.Seq, true)
		r.handle(r.one("the event"))
		check("no sandbox", phraseNoSandbox, sandboxWarningStyle)
		if colour && !strings.Contains(sandboxWarningStyle.Render(phraseNoSandbox), "\x1b[") {
			t.Error("the warning style draws nothing")
		}
	}
}

// styleSandboxPhrase styles the phrase where it stands and nothing else; a
// line the fit cut the phrase from is left alone.
func TestStyleSandboxPhrase(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	w := sandboxWarningStyle.Render(phraseNoSandbox)
	for _, c := range []struct{ line, phrase, want string }{
		{"review · no sandbox · idle", phraseNoSandbox, "review · " + w + " · idle"},
		{"no sandbox · idle", phraseNoSandbox, w + " · idle"},
		{"review · no sandbox", phraseNoSandbox, "review · " + w},
		{"review · no sandbox     tab: switch  /help", phraseNoSandbox, "review · " + w + "     tab: switch  /help"},
		{"review · no sand…", phraseNoSandbox, "review · no sand…"},
		{"review · idle", "", "review · idle"},
	} {
		if got := styleSandboxPhrase(c.line, c.phrase, false); got != c.want {
			t.Errorf("%q: got %q, want %q", c.line, got, c.want)
		}
		if got := styleSandboxPhrase(c.line, c.phrase, true); got != c.line {
			t.Errorf("%q plain: got %q", c.line, got)
		}
	}
}

// The phrases stand after the preset and are fitted by the status line's
// rule: the two notices give way after the elapsed time and before the turn
// state is removed; no sandbox is dropped by no step, so only the final cut
// from the right can shorten it.
func TestSandboxPhraseFit(t *testing.T) {
	s := revisingState()
	now := stripT0.Add(30 * time.Second)
	const (
		state  = "reviewers_dispatched"
		el     = "30s / 15m0s"
		tokens = "est. 1500 / 3000"
	)
	for _, c := range []struct {
		phrase string
		w      int
		want   string
	}{
		// Wide: everything, the phrase after the preset.
		{phraseNoSandbox, 140, wantLine("review · no sandbox · "+state+" · "+el+" · [████░░░░] "+tokens+" · round 1/3", 140, "ctrl+o: reviews  "+keyHint)},
		// The state has been cut and the elapsed time dropped; the warning stays
		// and the state goes next.
		{phraseNoSandbox, 66, wantLine("review · no sandbox · revi… · "+tokens, 66, keyHint)},
		{phraseNoSandbox, 65, wantLine("review · no sandbox · "+tokens, 65, keyHint)},
		// The right part goes, then the cut from the right reaches the tokens
		// before the warning.
		{phraseNoSandbox, 38, "review · no sandbox · " + tokens},
		{phraseNoSandbox, 37, "review · no sandbox · est. 1500 / 30…"},
		{phraseNoSandbox, 30, "review · no sandbox · est. 15…"},
		{phraseNoSandbox, 21, "review · no sandbox …"},
		// A notice gives way after the elapsed time and before the state.
		{phraseNotPermitted, 88, wantLine("review · "+phraseNotPermitted+" · revi… · "+tokens, 88, keyHint)},
		{phraseNotPermitted, 87, wantLine("review · revi… · "+tokens, 87, keyHint)},
		{phraseChecking, 73, wantLine("review · "+phraseChecking+" · revi… · "+tokens, 73, keyHint)},
		{phraseChecking, 72, wantLine("review · revi… · "+tokens, 72, keyHint)},
	} {
		got := renderStatusLineWith(s, c.phrase, c.w, now, true, false)
		if got != c.want {
			t.Errorf("%q w=%d:\n got %q\nwant %q", c.phrase, c.w, got, c.want)
		}
	}
	// Idle, the phrase stands after the preset and before the state.
	idle := NewState()
	idle.ConnState = ConnStateConnected
	idle.Status = &wire.StatusReply{DefaultPreset: "solo"}
	if got := renderStatusLineWith(idle, phraseNoSandbox, 60, now, false, false); !strings.HasPrefix(got, "solo · no sandbox · idle") {
		t.Errorf("idle: %q", got)
	}
	// engine: connecting stands whole, with no phrase.
	idle.ConnState = ConnStateConnecting
	if got := renderStatusLineWith(idle, phraseChecking, 60, now, false, false); !strings.HasPrefix(got, "engine: connecting") || strings.Contains(got, phraseChecking) {
		t.Errorf("connecting: %q", got)
	}
}

// Deliverable 8: a selected submit's reply with a sandbox keeps the selecting
// state, the auto item and the selection's start; the turn_submitted event
// that follows keeps the reply's members on the record it replaces.
func TestSandboxSelectingSubmitKeepsState(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	before := r.app.now()
	r.update(submitMsg{turnID: "t1", conversationID: sandboxConv, state: wire.StateSelecting, sandbox: "none", sub: submission{id: "sub-t1", input: "hi", selected: true}})
	ti := r.app.state.Turns["t1"]
	if ti.State != wire.StateSelecting || ti.SubmittedAt.Before(before) || ti.Sandbox != "none" {
		t.Fatalf("the record of a selected turn: %+v", ti)
	}
	line := r.app.statusLine(200)
	for _, want := range []string{"auto", "selecting", phraseNoSandbox} {
		if !strings.Contains(line, want) {
			t.Errorf("the line lacks %q: %q", want, line)
		}
	}
	r.turnSubmitted("t1", sandboxConv, 100)
	if after := r.app.state.Turns["t1"]; after.Sandbox != "none" || after.SubmittedAt != ti.SubmittedAt || after.Preset != "review" {
		t.Errorf("after turn_submitted: %+v", after)
	}
	r.wantPhrase("the turn submitted", phraseNoSandbox)

	// The same for a turn admitted required with the opt-out not applied.
	r.endTurn("t1")
	r.update(submitMsg{turnID: "t2", conversationID: sandboxConv, state: wire.StateSelecting, optOutNotApplied: true, sub: submission{id: "sub-t2", input: "hi", selected: true}})
	if ti := r.app.state.Turns["t2"]; ti.State != wire.StateSelecting || !ti.OptOutNotApplied || ti.Sandbox != "" {
		t.Fatalf("the record of t2: %+v", ti)
	}
	if line := r.app.statusLine(200); !strings.Contains(line, "selecting") || strings.Contains(line, phraseNoSandbox) {
		t.Errorf("t2's line: %q", line)
	}
	r.turnSubmitted("t2", sandboxConv, 101)
	if ti := r.app.state.Turns["t2"]; !ti.OptOutNotApplied || ti.Sandbox != "" {
		t.Errorf("t2 after turn_submitted: %+v", ti)
	}
}

// Deliverable 8: the turn reply carries the turn's state to the record, and
// the status line follows it: a turn found open at a reconnect, whose record
// the TUI reads, is drawn by the reply's sandbox.
func TestSandboxTurnReplyCarriesSandbox(t *testing.T) {
	for _, c := range []struct {
		name    string
		sandbox string
		snap    wire.ConversationSandboxReply
		want    string
	}{
		{"none", "none", plainFix, phraseNoSandbox},
		{"required, no opt-out", "", plainFix, ""},
		{"required, the key withdrawn", "", openFix, phraseNotPermitted},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.reply.Store(&c.snap)
			r := newSandboxRig(t, eng)
			r.handle(r.one("the connection"))
			r.submit("t1", "", false) // the TUI did not see the turn's reply on this connection
			eng.status.Store(&wire.StatusReply{TurnsOpen: []string{"t1"}})
			eng.answerTurn("t1", wire.TurnReply{State: "author_dispatched", Preset: "review", Sandbox: c.sandbox})
			r.reconnect()
			reply := r.one("the reconnect")
			r.readRecords()
			r.handle(reply)
			if ti := r.app.state.Turns["t1"]; ti.Sandbox != c.sandbox || isTerminalState(ti.State) {
				t.Fatalf("the record after the turn reply: %+v", ti)
			}
			r.wantPhrase("the turn open", c.want)
			// The record read again gives the same.
			r.update(turnMsg{gen: r.app.gen, id: "t1", turn: &wire.TurnReply{State: "author_dispatched", Preset: "review", Sandbox: c.sandbox}})
			r.wantPhrase("the record read again", c.want)
		})
	}
}

// Deliverable 2: the phrase follows the turn open in the conversation shown,
// not the status line's own turn, when turns are open in two conversations at
// once and the operator switches between them.
func TestSandboxPhraseFollowsSelectedConversation(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneRosterPlainFix) // a roster whose sandbox is none; no opt-out stored anywhere
	r := newSandboxRig(t, eng)
	r.handle(r.one("conv-1"))
	r.wantPhrase("conv-1 idle", "")
	r.submit("t1", "none", false)
	r.turnSubmitted("t1", sandboxConv, 100)
	r.wantPhrase("conv-1's turn open", phraseNoSandbox)

	// Another client's turn in conv-2, recorded required (a roster change
	// between the two is not this test's: the record says what it says).
	r.turnSubmitted("t2", "conv-2", 101)
	r.update(turnMsg{gen: r.app.gen, id: "t2", turn: &wire.TurnReply{State: "author_dispatched", Preset: "review"}})
	r.wantPhrase("conv-1 shown, conv-2's turn open too", phraseNoSandbox)

	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2", Turns: []wire.ConversationTurnSummary{{ID: "t2"}}}})
	r.handle(r.one("conv-2's opening"))
	r.wantPhrase("conv-2 shown: its turn is recorded required", "")

	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: sandboxConv, Turns: []wire.ConversationTurnSummary{{ID: "t1"}}}})
	r.handle(r.one("conv-1's opening"))
	r.wantPhrase("conv-1 shown again", phraseNoSandbox)
	r.endTurn("t1")
	r.wantPhrase("conv-1's turn ended, conv-2's still open", "")
}

// Deliverable 2: the TUI started on no conversation, whose first submit
// creates one: another conversation's open turn is not the open
// conversation's, in both directions.
func TestSandboxPhraseFreshStartOtherConversationTurn(t *testing.T) {
	for _, c := range []struct {
		name string
		snap wire.ConversationSandboxReply
		idle string
	}{
		{"opt-out in force", noneFix, phraseNoSandbox},
		{"sandboxed", plainFix, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.reply.Store(&c.snap)
			r := newSandboxRigWith(t, eng)
			r.wantReads("no conversation")
			r.wantPhrase("no conversation open", "")
			r.update(submitMsg{turnID: "t1", conversationID: sandboxConv, sub: submission{id: "sub-t1", input: "hi"}})
			r.handle(r.one("the first submit's read"))
			r.turnSubmitted("t1", sandboxConv, 100)
			r.endTurn("t1")
			r.wantPhrase("idle", c.idle)

			// Another client's turn in another conversation opens and is read.
			r.turnSubmitted("t-other", "conv-other", 101)
			r.update(turnMsg{gen: r.app.gen, id: "t-other", turn: &wire.TurnReply{State: "author_dispatched", Preset: "review", Sandbox: "none"}})
			if r.app.state.Turns["t-other"].Sandbox != "none" {
				t.Fatalf("the other turn's record: %+v", r.app.state.Turns["t-other"])
			}
			r.wantPhrase("another conversation's turn open", c.idle)
			if _, ok := r.app.openTurnOfConversation(); ok {
				t.Error("another conversation's turn counted as the open conversation's")
			}
		})
	}
}

// A submit's reply handled before the turn has a record, for an opening the
// chat has left, is kept until the record exists.
func TestSandboxReplyBeforeRecordIsKept(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("conv-1"))
	r.submit("t0", "none", false) // the status line's turn, so a late reply makes no record
	// A reply of an earlier opening, the conversation left since.
	r.update(submitMsg{turnID: "t1", conversationID: "conv-old", sub: submission{id: "sub-t1", input: "hi", opening: r.app.opening - 1, openingSet: true}, sandbox: "none", optOutNotApplied: false})
	if _, ok := r.app.state.Turns["t1"]; ok {
		t.Fatal("a record was made for a turn of an earlier opening")
	}
	r.turnSubmitted("t1", "conv-old", 100)
	if ti := r.app.state.Turns["t1"]; ti.Sandbox != "none" {
		t.Errorf("the record made by turn_submitted lacks the reply's sandbox: %+v", ti)
	}
	if len(r.app.sandboxPending) != 0 {
		t.Errorf("pending left: %v", r.app.sandboxPending)
	}
}
