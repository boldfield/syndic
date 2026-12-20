package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// screen is the whole frame the App draws.
func (r *sandboxRig) screen() string {
	r.t.Helper()
	return strings.Join(strings.Fields(ansiStrip(r.app.View())), " ")
}

// With two turns open in two conversations, the phrase follows the turn open
// in the conversation shown, whichever turn the status line's own selection
// follows: the conversations are left and opened again by /switch's reply.
func TestSandboxPhraseFollowsOpenTurnOfSelectedConversation(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneRosterPlainFix) // no opt-out: no phrase while idle
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.submit("t1", "none", false)
	r.wantPhrase("t1 open in conv-1", phraseNoSandbox)

	r.switchTo("conv-2")
	r.handle(r.one("the switch to conv-2"))
	r.wantPhrase("conv-2 idle, t1 open in conv-1", "")
	r.update(submitMsg{turnID: "t2", conversationID: "conv-2", sub: submission{input: "hi"}, sandbox: "none"})
	r.wantPhrase("t2 open in conv-2", phraseNoSandbox)

	r.switchTo(sandboxConv, "t1")
	r.handle(r.one("the switch back to conv-1"))
	r.update(turnMsg{gen: r.app.gen, id: "t1", turn: &wire.TurnReply{State: "submitted", Sandbox: "none"}})
	if !r.app.state.inScope("t1") || r.app.state.inScope("t2") {
		t.Fatalf("scope does not hold t1 alone: %+v", r.app.state.Scope)
	}
	r.wantPhrase("t1 open in conv-1 shown", phraseNoSandbox)
	if !strings.Contains(r.screen(), phraseNoSandbox) {
		t.Errorf("the screen lacks %q:\n%s", phraseNoSandbox, r.screen())
	}
	r.endTurn("t1")
	r.app.state.CurrentTurn = "t2"
	r.wantPhrase("only a turn of another conversation open", "")
}

// switchTo hands the App /switch's reply for conv, which holds turns.
func (r *sandboxRig) switchTo(conv string, turns ...string) {
	r.t.Helper()
	reply := wire.ConversationReply{ID: conv}
	for _, id := range turns {
		reply.Turns = append(reply.Turns, wire.ConversationTurnSummary{ID: id})
	}
	r.update(switchMsg{gen: r.app.gen, conv: reply})
}

// The notice of the present state leaves the screen when the snapshot it
// described is dropped, and does not come back when a snapshot that no longer
// warrants it is read; the notice of an admitted turn stays.
func TestSandboxPresentStateNoticeLeavesTheScreen(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng) // openFix
	r.handle(r.one("the connection"))
	if !strings.Contains(r.screen(), noticeRosterWithdrew) {
		t.Fatalf("the notice is not on the screen:\n%s", r.screen())
	}
	p := at(plainFix, 9)
	eng.reply.Store(&p)
	r.event(sandboxConv, 9, false)
	r.wantPhrase("checking", phraseSandboxChecks)
	if s := r.screen(); strings.Contains(s, noticeRosterWithdrew) {
		t.Errorf("the notice is drawn while no snapshot is held:\n%s", s)
	}
	r.handle(r.one("the event's read"))
	r.wantPhrase("read", "")
	if s := r.screen(); strings.Contains(s, noticeRosterWithdrew) {
		t.Errorf("the notice is drawn after a snapshot that does not warrant it:\n%s", s)
	}
	// An admitted turn's notice is not taken off by a later snapshot.
	r.submit("t1", "", true)
	if !strings.Contains(r.screen(), noticeNotApplied) {
		t.Fatalf("the admitted turn's notice is not shown:\n%s", r.screen())
	}
	r.event(sandboxConv, 10, false)
	if !strings.Contains(r.screen(), noticeNotApplied) {
		t.Errorf("the admitted turn's notice was taken off by an event")
	}
}

// The replay of a submit, with the same submission id, after the turn it
// admitted ended and the key was restored: the admitted turn's notice and the
// idle no sandbox are on the screen together, and the present-state notice is
// not.
func TestSandboxReplayOfSameSubmissionAfterKeyRestored(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng) // the key false, an opt-out stored
	r.handle(r.one("the connection"))
	r.notice()
	eng.submit.Store(&wire.SubmitReply{TurnID: "t9", ConversationID: sandboxConv, OptOutNotApplied: true})
	sub := submission{id: "sub-1", input: "hello"}
	first, ok := submitCmd(r.app.ctx, r.app.cl, sub, nil)().(submitMsg)
	if !ok || first.err != nil {
		t.Fatalf("first submit: %+v", first)
	}
	r.update(first)
	r.wantPhrase("admitted required, opt-out still stored", phraseNotPermitted)
	r.endTurn("t9")
	r.notice()

	eng.reply.Store(&noneFix) // the key restored
	r.reconnect()
	r.handle(r.one("the reconnect"))
	r.wantPhrase("key restored, idle", phraseNoSandbox)
	replay, ok := submitCmd(r.app.ctx, r.app.cl, sub, nil)().(submitMsg)
	if !ok || replay.err != nil || !replay.optOutNotApplied {
		t.Fatalf("replay: %+v", replay)
	}
	if got := eng.submitted(); len(got) != 2 || got[0].SubmissionID != "sub-1" || got[1].SubmissionID != "sub-1" {
		t.Fatalf("submits: %+v", got)
	}
	r.update(replay)
	s := r.screen()
	if !strings.Contains(s, noticeNotApplied) || !strings.Contains(s, phraseNoSandbox) || strings.Contains(s, noticeRosterWithdrew) {
		t.Errorf("replay screen:\n%s", s)
	}
}

// A retry sent while checking admits a new turn; its reply's sandbox and
// notice are handled.
func TestSandboxRetryWhileCheckingHandlesItsReply(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureRetry)
	r := newSandboxRig(t, eng)
	r.app.input.SetValue("hello")
	first := r.app.enter()().(submitMsg)
	r.update(first)
	r.endTurn("t-wire")
	r.event(sandboxConv, 9, false) // its read is left unanswered
	r.wantPhrase("checking", phraseSandboxChecks)
	eng.submit.Store(&wire.SubmitReply{TurnID: "t-retry", ConversationID: sandboxConv, Sandbox: "none", OptOutNotApplied: false})
	retry := cmdRetry(r.app, nil)
	if retry == nil {
		t.Fatalf("retry not sent while checking: %q", r.app.refusal)
	}
	msg := retry().(submitMsg)
	if got := eng.submitted(); len(got) != 2 || got[1].RetryOf != "t-wire" {
		t.Fatalf("submits: %+v", got)
	}
	r.update(msg)
	if msg.turnID != "t-retry" {
		t.Fatalf("retry admitted %q", msg.turnID)
	}
	r.wantPhrase("the retry's turn open, recorded none, no snapshot", phraseNoSandbox)
	if s := r.screen(); !strings.Contains(s, phraseNoSandbox) {
		t.Errorf("screen lacks the phrase:\n%s", s)
	}
	eng.submit.Store(&wire.SubmitReply{TurnID: "t-retry2", ConversationID: sandboxConv, OptOutNotApplied: true})
	r.endTurn("t-retry")
	r.update(retryMsgOf(t, r))
	if !strings.Contains(r.screen(), noticeNotApplied) {
		t.Errorf("the retry's notice is not shown:\n%s", r.screen())
	}
}

func retryMsgOf(t *testing.T, r *sandboxRig) submitMsg {
	t.Helper()
	cmd := cmdRetry(r.app, nil)
	if cmd == nil {
		t.Fatalf("retry not sent: %q", r.app.refusal)
	}
	return cmd().(submitMsg)
}

// Line 26 across engines: a submit on the intermediate connection without the
// feature is sent and draws no phrase; the held snapshot shows nothing; the
// connection with the feature again shows checking until its read is
// answered, and then the new connection's required warning.
func TestSandboxAcrossEngineWithoutFeatureRendered(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	old := r.one("the first connection")
	r.handle(old)
	r.wantPhrase("held", phraseNoSandbox)

	eng.features.Store(&[]string{})
	r.reconnect()
	r.wantPhrase("engine without the feature", "")
	r.app.input.SetValue("hello")
	msg := r.app.enter()().(submitMsg)
	if msg.err != nil || len(eng.submitted()) != 1 {
		t.Fatalf("submit without the feature: %+v, %d sent", msg, len(eng.submitted()))
	}
	r.update(msg)
	r.wantPhrase("a turn open without the feature", "")
	r.endTurn("t-wire")
	r.wantPhrase("idle without the feature", "")

	eng.features.Store(&[]string{sandboxFeature})
	r.reconnect()
	r.wantPhrase("with the feature again, unread", phraseSandboxChecks)
	fresh := r.one("the reconnect")
	// The reply of the connection before is discarded: the new one's read shows.
	r.handle(old)
	r.wantPhrase("the old connection's reply", phraseSandboxChecks)
	r.handle(fresh)
	r.wantPhrase("read answered, opt-out in force", phraseNoSandbox)
}

// Started on no conversation, the first submit creates it: the phrase follows
// that conversation alone, and a turn of another conversation, another
// client's, neither hides the warning of an opt-out in force nor draws one for
// a sandboxed conversation.
func TestSandboxFreshStartIgnoresAnotherConversationsTurn(t *testing.T) {
	for _, c := range []struct {
		name string
		snap wire.ConversationSandboxReply
		want string
	}{
		{"opt-out in force", noneFix, phraseNoSandbox},
		{"sandboxed", plainFix, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.reply.Store(&c.snap)
			r := newSandboxRigWith(t, eng)
			if len(r.last) != 0 || r.app.state.Scope != nil {
				t.Fatalf("started on a conversation: %d reads, scope %+v", len(r.last), r.app.state.Scope)
			}
			r.app.input.SetValue("hello")
			r.update(r.app.enter()().(submitMsg))
			if r.app.conversationID != sandboxConv {
				t.Fatalf("the submit did not open its conversation: %q", r.app.conversationID)
			}
			r.handle(r.one("the conversation's opening"))
			r.endTurn("t-wire")
			r.wantPhrase("idle", c.want)

			body, _ := json.Marshal(wire.EvTurnSubmitted{TurnID: "t-other", ConversationID: "conv-other"})
			r.update(eventMsg{gen: r.app.gen, frame: wire.Frame{Type: "event", Kind: wire.EventKindTurnSubmitted, Seq: 5000, Body: body}})
			r.update(turnMsg{gen: r.app.gen, id: "t-other", turn: &wire.TurnReply{State: "submitted", Sandbox: "none"}})
			if ti, ok := r.app.state.Turns["t-other"]; !ok || ti.Sandbox != "none" || isTerminalState(ti.State) {
				t.Fatalf("the other conversation's turn is not held open, recorded none: %+v", ti)
			}
			r.wantPhrase("another conversation's turn open", c.want)
			if got := strings.Contains(r.screen(), phraseNoSandbox); got != (c.want == phraseNoSandbox) {
				t.Errorf("screen carries no sandbox: %v, want %v:\n%s", got, !got, r.screen())
			}
		})
	}
}

// At 80 columns the present-state notice is in the panel. A conversation
// opened by /switch takes it off the screen, though the snapshot that showed
// it arrived between the command and its reply, and the switch's own message
// stays while the new conversation's read is outstanding and after it.
func TestSandboxSwitchTakesOffPresentStateNotice(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	r.update(tea.WindowSizeMsg{Width: 80, Height: 30})
	// /switch conv-2 is typed; its reply has not come.
	r.handle(opening)
	if len(r.app.panel) != 1 || r.app.panel[0] != noticeRosterWithdrew {
		t.Fatalf("the notice is not in the panel: %q", r.app.panel)
	}
	if !strings.Contains(r.screen(), noticeRosterWithdrew) {
		t.Fatalf("the notice is not on the screen:\n%s", r.screen())
	}
	eng.reply.Store(&plainFix)
	r.switchTo("conv-2")
	read := r.one("the switch")
	s := r.screen()
	if strings.Contains(s, noticeRosterWithdrew) || !strings.Contains(s, "switched to conversation") {
		t.Errorf("after the switch, its read outstanding:\n%s", s)
	}
	r.wantPhrase("conv-2 unread", phraseSandboxChecks)
	r.handle(read)
	r.wantPhrase("conv-2 read", "")
	s = r.screen()
	if strings.Contains(s, noticeRosterWithdrew) || !strings.Contains(s, "switched to conversation") {
		t.Errorf("after conv-2's read:\n%s", s)
	}
}

// A command's outcome shown after the present-state notice is kept when the
// notice is taken off, at 80 columns where the notice is in the panel and at
// 100 where it is the line under the body.
func TestSandboxNoticeTakenOffKeepsLaterOutcome(t *testing.T) {
	for _, width := range []int{80, 100} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature) // openFix
			r := newSandboxRig(t, eng)
			opening := r.one("the connection")
			r.update(tea.WindowSizeMsg{Width: width, Height: 30})
			r.handle(opening)
			if !strings.Contains(r.screen(), noticeRosterWithdrew) {
				t.Fatalf("the notice is not on the screen:\n%s", r.screen())
			}
			// A reply to /switch, handled after the notice, says it did not switch.
			r.update(switchMsg{gen: r.app.gen, err: errors.New("no such conversation")})
			outcome := r.app.refusal
			if !strings.HasPrefix(outcome, "switch: ") {
				t.Fatalf("the command's outcome: %q", outcome)
			}
			p := at(plainFix, 9)
			eng.reply.Store(&p)
			r.event(sandboxConv, 9, false)
			r.wantPhrase("checking", phraseSandboxChecks)
			s := r.screen()
			if strings.Contains(s, noticeRosterWithdrew) || !strings.Contains(s, outcome) {
				t.Errorf("checking:\n%s", s)
			}
			r.handle(r.one("the event's read"))
			s = r.screen()
			if strings.Contains(s, noticeRosterWithdrew) || !strings.Contains(s, outcome) {
				t.Errorf("read:\n%s", s)
			}
		})
	}
}

// Line 25: a read answered seq 1 and next_turn required on one connection,
// handled after a reconnect to an engine whose read gave seq 1 and next_turn
// none, changes nothing shown: the line carries no sandbox and the
// present-state notice is not shown.
func TestSandboxOldConnectionReplyAfterFreshRendered(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix: seq 1, next_turn required
	r := newSandboxRig(t, eng)
	old := r.one("the first connection")
	fresh1 := at(noneFix, 1)
	eng.reply.Store(&fresh1)
	r.reconnect()
	r.handle(r.one("the reconnect"))
	r.wantPhrase("the fresh read", phraseNoSandbox)
	before := r.screen()
	r.handle(old)
	r.wantHeld("the old connection's reply", &fresh1)
	r.wantPhrase("the old connection's reply", phraseNoSandbox)
	if s := r.screen(); s != before || strings.Contains(s, noticeRosterWithdrew) {
		t.Errorf("the old reply changed the screen:\nbefore %s\nafter  %s", before, s)
	}
}
