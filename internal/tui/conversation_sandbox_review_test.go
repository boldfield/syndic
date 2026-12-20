package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// screen is the whole frame the App draws.
func (r *sandboxRig) screen() string {
	r.t.Helper()
	return strings.Join(strings.Fields(ansiStrip(r.app.View())), " ")
}

// With two turns open in two conversations, the phrase follows the turn open
// in the conversation shown, whichever turn the status line's own selection
// follows.
func TestSandboxPhraseFollowsOpenTurnOfSelectedConversation(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneRosterPlainFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.submit("t1", "none", false)
	// A second turn, in another conversation, is the one CurrentTurn names.
	r.app.state.Turns = copyMap(r.app.state.Turns)
	r.app.state.Turns["t2"] = TurnInfo{State: "submitted", Sandbox: "none"}
	r.app.state.TurnConversation = withTurnConversation(r.app.state.TurnConversation, "t2", "conv-2")
	r.app.state.CurrentTurn = "t2"
	if !r.app.state.inScope("t1") || r.app.state.inScope("t2") {
		t.Fatalf("scope does not hold t1 alone: %+v", r.app.state.Scope)
	}
	r.wantPhrase("t1 open in the conversation shown", phraseNoSandbox)
	if !strings.Contains(r.screen(), phraseNoSandbox) {
		t.Errorf("the screen lacks %q:\n%s", phraseNoSandbox, r.screen())
	}
	// Left for the other conversation's turn being the only one open here.
	r.endTurn("t1")
	r.app.state.CurrentTurn = "t2"
	r.wantPhrase("only a turn of another conversation open", "")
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
	r.endTurn("t9")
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
	r.app.sandbox = nil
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
