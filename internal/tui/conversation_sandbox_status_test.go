package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// statusHas says which of the three phrases of the v26 delta the status line
// carries, as one string of the phrases present ("" for none).
func (r *sandboxRig) phrases() string {
	r.t.Helper()
	line := r.app.statusLine(200)
	var got []string
	for _, p := range []string{phraseNoSandbox, phraseNotPermitted, phraseSandboxChecks} {
		if strings.Contains(line, p) {
			got = append(got, p)
		}
	}
	return strings.Join(got, "|")
}

func (r *sandboxRig) wantPhrase(what, want string) {
	r.t.Helper()
	if got := r.phrases(); got != want {
		r.t.Errorf("%s: status line carries %q, want %q (line %q)", what, got, want, r.app.statusLine(200))
	}
}

// notice returns the last sandbox notice drawn since the last call, and
// takes the notices off the screen.
func (r *sandboxRig) notice() string {
	n := ""
	if lines := r.app.sandboxNoticeLines(1000); len(lines) > 0 {
		n = lines[len(lines)-1]
	}
	r.app.dismissSandboxNotes()
	return n
}

func (r *sandboxRig) submit(id, sandbox string, notApplied bool) {
	r.t.Helper()
	r.update(submitMsg{turnID: id, conversationID: sandboxConv, sub: submission{input: "hi"}, sandbox: sandbox, optOutNotApplied: notApplied})
}

// endTurn makes the open turn terminal.
func (r *sandboxRig) endTurn(id string) {
	r.t.Helper()
	r.app.state = setTurnState(r.app.state, id, "approved")
	ti := r.app.state.Turns[id]
	ti.State = "approved"
	turns := copyMap(r.app.state.Turns)
	turns[id] = ti
	r.app.state.Turns = turns
	r.app.state.CurrentTurn = ""
}

var (
	// noneFix is an opt-out in force.
	noneFix = wire.ConversationSandboxReply{OptOut: true, Seq: 4, Permitted: true, RosterSandbox: "required", NextTurn: "none"}
	// plainFix is no opt-out under a roster that sandboxes.
	plainFix = wire.ConversationSandboxReply{OptOut: false, Seq: 5, Permitted: true, RosterSandbox: "required", NextTurn: "required"}
	// noneRosterFix is the roster's sandbox "none" with the key false and a stored opt-out.
	noneRosterFix = wire.ConversationSandboxReply{OptOut: true, Seq: 6, Permitted: false, RosterSandbox: "none", NextTurn: "none"}
	// noneRosterPlainFix is the roster's sandbox "none" and a conversation with no opt-out.
	noneRosterPlainFix = wire.ConversationSandboxReply{OptOut: false, Seq: 7, Permitted: false, RosterSandbox: "none", NextTurn: "none"}
)

// Idle: each phrase from its snapshot, and checking while none is held.
func TestSandboxStatusIdlePhrases(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.wantPhrase("between connection and the read's answer", phraseSandboxChecks)
	// Enter is not withheld: a submit is sent while checking (below); here the
	// state alone.
	for _, c := range []struct {
		f    wire.ConversationSandboxReply
		want string
	}{
		{noneFix, phraseNoSandbox},
		{openFix, phraseNotPermitted},
		{plainFix, ""},
		{noneRosterFix, phraseNoSandbox}, // roster none, key false, opt-out stored: the same conversation
		{noneRosterPlainFix, ""},         // roster none, no opt-out: v7's display of the roster only
	} {
		c.f.Seq = r.app.sandboxFloor[sandboxConv] + 1
		eng.reply.Store(&c.f)
		r.update(r.eventFrame(sandboxConv, c.f.Seq, c.f.OptOut))
		r.handle(r.one("the event's read"))
		r.wantPhrase(c.f.RosterSandbox+" "+c.f.NextTurn, c.want)
		if n := r.notice(); n != "" && c.want != phraseNotPermitted {
			t.Errorf("notice for %+v: %q", c.f, n)
		}
	}
}

// The status line phrases appear in every tab.
func TestSandboxStatusEveryTab(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	for tb := tabChat; tb < tab(len(r.app.tabNames())); tb++ {
		r.app.tab = tb
		r.wantPhrase("tab "+r.app.tabNames()[tb], phraseNoSandbox)
	}
}

// sandbox: checking ends when a reply is taken, from a read or a set, and
// not when the read is sent; a refused read leaves it.
func TestSandboxStatusChecking(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	reply := r.one("the opening")
	r.wantPhrase("read sent, not answered", phraseSandboxChecks)
	r.handle(reply)
	r.wantPhrase("read answered", phraseNotPermitted)

	eng.reply.Store(&noneFix)
	r.reconnect()
	r.wantPhrase("a reconnect", phraseSandboxChecks)
	r.handle(r.one("the reconnect"))
	r.wantPhrase("answered", phraseNoSandbox)

	// An event drops the snapshot until the read is answered.
	p := at(plainFix, 9)
	eng.reply.Store(&p)
	r.event(sandboxConv, 9, false)
	r.wantPhrase("between an event and the read's answer", phraseSandboxChecks)
	r.handle(r.one("the event's read"))
	r.wantPhrase("event's read answered", "")

	// A set's reply ends checking as a read's does.
	n10 := at(noneFix, 10)
	eng.reply.Store(&n10)
	r.event(sandboxConv, 10, true)
	r.wantPhrase("event again", phraseSandboxChecks)
	set := at(noneFix, 11)
	set.ConversationID = sandboxConv
	r.takeSet(set)
	r.wantPhrase("a set taken", phraseNoSandbox)

	// A refused read leaves checking.
	eng.refuse.Store(true)
	r.reconnect()
	r.handle(r.one("the refused read"))
	r.wantPhrase("refused", phraseSandboxChecks)
}

// An opening shows checking until the read of the new conversation is answered.
func TestSandboxStatusOpening(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	eng.reply.Store(&noneFix)
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantPhrase("an opening", phraseSandboxChecks)
	r.handle(r.one("the opening"))
	r.wantPhrase("opening answered", phraseNoSandbox)
}

// Holding no snapshot withholds nothing: Enter submits and a retry is sent,
// each request reaching the engine and its reply handled.
func TestSandboxCheckingSubmitIsSent(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureRetry)
	r := newSandboxRig(t, eng)
	r.wantPhrase("checking", phraseSandboxChecks)
	r.app.input.SetValue("hello")
	cmd := r.app.enter()
	if cmd == nil {
		t.Fatal("Enter sent nothing while no snapshot was held")
	}
	msg, ok := cmd().(submitMsg)
	if !ok || msg.err != nil {
		t.Fatalf("submit answered %+v", msg)
	}
	if got := eng.submitted(); len(got) != 1 || got[0].Input != "hello" || got[0].RetryOf != "" {
		t.Fatalf("submits received: %+v", got)
	}
	r.update(msg)
	r.wantPhrase("a submit answered, no snapshot", "")
	r.endTurn("t-wire")

	r.app.sandbox = nil
	retry := cmdRetry(r.app, nil)
	if retry == nil {
		t.Fatalf("a retry was not sent while checking: %q", r.app.refusal)
	}
	if msg, ok = retry().(submitMsg); !ok || msg.err != nil {
		t.Fatalf("retry answered %+v", msg)
	}
	if got := eng.submitted(); len(got) != 2 || got[1].RetryOf != "t-wire" {
		t.Fatalf("submits received: %+v", got)
	}
	r.update(msg)
	r.wantPhrase("a retry answered, its turn already ended, no snapshot", phraseSandboxChecks)
}

// A replayed reply after the key is restored: the roster permits the opt-out
// again, the line says no sandbox when idle, and neither notice but the one of
// the admitted turn is shown.
func TestSandboxReplayAfterKeyRestored(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng) // openFix: the key false, an opt-out stored
	r.handle(r.one("the connection"))
	r.wantPhrase("key false", phraseNotPermitted)
	if n := r.notice(); n != noticeRosterWithdrew {
		t.Fatalf("notice at the first snapshot: %q", n)
	}
	eng.reply.Store(&noneFix) // the key restored
	r.reconnect()
	r.handle(r.one("the reconnect"))
	r.wantPhrase("key restored, idle", phraseNoSandbox)
	if n := r.notice(); n != "" {
		t.Errorf("a notice at the snapshot after the key was restored: %q", n)
	}
	// The replay of the submit the roster admitted required: its reply is
	// rebuilt from the turn's row and still says the opt-out was not applied.
	eng.submit.Store(&wire.SubmitReply{TurnID: "t9", ConversationID: sandboxConv, OptOutNotApplied: true})
	r.app.input.SetValue("hello")
	msg, ok := r.app.enter()().(submitMsg)
	if !ok || msg.err != nil {
		t.Fatalf("submit answered %+v", msg)
	}
	r.update(msg)
	if n := r.notice(); n != noticeNotApplied {
		t.Errorf("notice of the replayed reply: %q", n)
	}
	r.wantPhrase("the replayed turn open", "")
	r.endTurn("t9")
	r.wantPhrase("idle after the replayed turn", phraseNoSandbox)
	if n := r.notice(); n != "" {
		t.Errorf("a notice at the end of the turn: %q", n)
	}
}

// A turn recorded none follows its own sandbox, whatever the snapshot says;
// a turn recorded required never carries no sandbox.
func TestSandboxStatusOpenTurn(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("idle, opt-out in force", phraseNoSandbox)

	// Turn recorded required while the snapshot says in force (stale): no phrase.
	r.submit("t1", "", false)
	r.wantPhrase("a turn recorded required, stale snapshot in force", "")
	// The event that clears the opt-out and the read it sends are handled
	// before the turn ends: the idle line is the refreshed snapshot's.
	p19 := at(plainFix, 19)
	eng.reply.Store(&p19)
	r.event(sandboxConv, 19, false)
	r.wantPhrase("the clearing event, read not answered", "")
	r.handle(r.one("the clearing event's read"))
	r.wantPhrase("the refreshed snapshot, turn open", "")
	r.endTurn("t1")
	r.wantPhrase("after the turn, refreshed snapshot", "")

	// Turn recorded none: no sandbox, even if the snapshot says not permitted.
	o20 := at(openFix, 20)
	eng.reply.Store(&o20)
	r.event(sandboxConv, 20, true)
	r.handle(r.one("the event's read"))
	r.wantPhrase("idle, not permitted", phraseNotPermitted)
	r.submit("t2", "none", false)
	r.wantPhrase("a turn recorded none", phraseNoSandbox)
	r.endTurn("t2")

	// Turn recorded required with the opt-out not applied: not permitted,
	// never no sandbox, while the snapshot says so.
	r.submit("t3", "", true)
	r.wantPhrase("a turn admitted under the last row", phraseNotPermitted)
	// The key restored: the snapshot is refreshed; the open turn carries none
	// of no sandbox.
	n21 := at(noneFix, 21)
	eng.reply.Store(&n21)
	r.event(sandboxConv, 21, true)
	r.wantPhrase("event while the turn is open, no snapshot", "")
	r.handle(r.one("the read"))
	r.wantPhrase("restored while the required turn is open", "")
	r.endTurn("t3")
	r.wantPhrase("idle after: next turn is none", phraseNoSandbox)
}

// With no snapshot held a turn recorded none says no sandbox and a turn
// recorded required none of the three.
func TestSandboxStatusOpenTurnNoSnapshot(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.wantPhrase("no snapshot", phraseSandboxChecks)
	r.submit("t1", "none", false)
	r.wantPhrase("none turn, no snapshot", phraseNoSandbox)
	r.endTurn("t1")
	r.submit("t2", "", false)
	r.wantPhrase("required turn, no snapshot", "")
	// After a reconnect the turn recorded required stays open with no snapshot.
	r.reconnect()
	r.wantPhrase("required turn after a reconnect, no snapshot", "")
	r.handle(r.one("the read"))
	r.wantPhrase("read answered, stored opt-out not permitted", phraseNotPermitted)
}

// The turn reply is the authority for the turn's state, and the submit
// reply's absence of sandbox does not undo what it gave.
func TestSandboxTurnReplyCarriesSandbox(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&plainFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.submit("t1", "", false)
	r.wantPhrase("replayed reply, nothing said", "")
	r.app.state = MergeTurn(r.app.state, "t1", &wire.TurnReply{State: "submitted", Sandbox: "none"}, r.app.now())
	if got := r.app.state.Turns["t1"].Sandbox; got != "none" {
		t.Fatalf("turn reply's sandbox not kept: %q", got)
	}
	r.wantPhrase("turn reply none", phraseNoSandbox)
	r.endTurn("t1")
	r.app.state = MergeTurn(r.app.state, "t1", &wire.TurnReply{State: "approved", Sandbox: "unknown"}, r.app.now())
	r.app.state.CurrentTurn = "t1"
	r.wantPhrase("a turn whose sandbox is unknown", "")
}

// The submit's reply handled before turn_submitted: the record keeps what the
// reply gave, for a turn recorded none and for a turn admitted required with
// the opt-out not applied, and the line shows it after the event.
func TestSandboxSubmitReplyBeforeTurnSubmitted(t *testing.T) {
	for _, c := range []struct {
		name       string
		sandbox    string
		notApplied bool
		want       string
	}{
		{"none", "none", false, phraseNoSandbox},
		{"required, opt-out not applied", "", true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.reply.Store(&plainFix)
			r := newSandboxRig(t, eng)
			r.handle(r.one("the connection"))
			r.submit("t4", c.sandbox, c.notApplied)
			body, _ := json.Marshal(wire.EvTurnSubmitted{TurnID: "t4", ConversationID: sandboxConv})
			r.app.state = apply(r.app.state, wire.Frame{Type: "event", Kind: wire.EventKindTurnSubmitted, Seq: 50, Body: body})
			ti := r.app.state.Turns["t4"]
			if ti.Sandbox != c.sandbox || ti.OptOutNotApplied != c.notApplied {
				t.Errorf("record after turn_submitted: %+v", ti)
			}
			r.wantPhrase("after turn_submitted", c.want)
		})
	}
}

// A selected submit's reply carrying the sandbox members keeps the turn
// selecting, with its time and no preset, whichever the members.
func TestSandboxSelectingSubmitKeepsSelecting(t *testing.T) {
	for _, c := range []struct {
		name       string
		sandbox    string
		notApplied bool
		want       string
	}{
		{"required", "", false, ""},
		{"none", "none", false, phraseNoSandbox},
		{"required, opt-out not applied", "", true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.reply.Store(&plainFix)
			r := newSandboxRig(t, eng)
			r.handle(r.one("the connection"))
			r.update(submitMsg{turnID: "t1", conversationID: sandboxConv, state: wire.StateSelecting, sub: submission{input: "hi"}, sandbox: c.sandbox, optOutNotApplied: c.notApplied})
			if got := r.app.state.TurnState["t1"]; got != wire.StateSelecting {
				t.Errorf("turn state %q, want selecting", got)
			}
			ti := r.app.state.Turns["t1"]
			if ti.State != wire.StateSelecting || ti.SubmittedAt.IsZero() || ti.Preset != "" {
				t.Errorf("record %+v, want selecting with its time and no preset", ti)
			}
			if ti.Sandbox != c.sandbox || ti.OptOutNotApplied != c.notApplied {
				t.Errorf("record %+v lost the sandbox members", ti)
			}
			r.wantPhrase("selecting", c.want)
			if line := r.app.statusLine(200); !strings.Contains(line, "selecting") {
				t.Errorf("status line %q lost the selecting state", line)
			}
		})
	}
}

// The notice of the present state: once for a conversation while it stays
// open, not at each submit, not while no snapshot is held; after a reconnect
// shown if it was not shown before.
func TestSandboxNoticeOfPresentState(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	if n := r.notice(); n != "" {
		t.Fatalf("a notice before any snapshot: %q", n)
	}
	r.handle(r.one("the opening"))
	if n := r.notice(); n != noticeRosterWithdrew {
		t.Fatalf("notice at the first snapshot %q", n)
	}
	// Not at each submit, nor at the next snapshot of the same state.
	r.submit("t1", "", false)
	r.endTurn("t1")
	if n := r.notice(); n != "" {
		t.Errorf("a notice at a submit: %q", n)
	}
	r.event(sandboxConv, 9, true)
	r.handle(r.one("the read"))
	if n := r.notice(); n != "" {
		t.Errorf("shown twice for one open: %q", n)
	}
	r.reconnect()
	r.handle(r.one("the reconnect"))
	if n := r.notice(); n != "" {
		t.Errorf("shown again after a reconnect: %q", n)
	}
	// Another opening shows it again; a conversation not in that state does not.
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.wantPhrase("checking", phraseSandboxChecks)
	if n := r.notice(); strings.Contains(n, "no longer permits") {
		t.Errorf("a notice while no snapshot is held: %q", n)
	}
	r.handle(r.one("the opening"))
	if n := r.notice(); n != noticeRosterWithdrew {
		t.Errorf("notice at the second opening: %q", n)
	}
}

// Where the state shows for the first time after a reconnect, the notice is shown then.
func TestSandboxNoticeFirstAfterReconnect(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	if n := r.notice(); n != "" {
		t.Fatalf("notice for a state in force: %q", n)
	}
	eng.reply.Store(&openFix)
	r.reconnect()
	r.handle(r.one("the reconnect"))
	if n := r.notice(); n != noticeRosterWithdrew {
		t.Errorf("notice after the reconnect: %q", n)
	}
	r.event(sandboxConv, 30, true)
	r.handle(r.one("the read"))
	if n := r.notice(); n != "" {
		t.Errorf("notice twice: %q", n)
	}
}

// The notice of an admitted turn is shown whenever the reply is handled with
// opt_out_not_applied, with or without a snapshot, and changes nothing else.
func TestSandboxNoticeNotApplied(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	reply := r.one("the opening")
	// While sandbox: checking.
	r.wantPhrase("checking", phraseSandboxChecks)
	r.submit("t1", "", true)
	if n := r.notice(); n != noticeNotApplied {
		t.Fatalf("notice with no snapshot %q", n)
	}
	r.wantPhrase("a required turn with no snapshot", "")
	r.handle(reply) // a read's answer shows the notice of the present state, not this one
	if n := r.notice(); n != noticeRosterWithdrew {
		t.Errorf("read answered: %q", n)
	}
	r.endTurn("t1")
	// A replayed reply carries it again and shows it again.
	r.submit("t1", "", true)
	if n := r.notice(); n != noticeNotApplied {
		t.Errorf("replayed reply: %q", n)
	}
	// A reply without the member shows none.
	r.endTurn("t1")
	r.submit("t2", "", false)
	if n := r.notice(); n != "" {
		t.Errorf("notice for a reply without the member: %q", n)
	}
}

// Without the feature the status line carries none of the phrases.
func TestSandboxStatusWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t)
	r := newSandboxRig(t, eng)
	r.wantPhrase("no feature", "")
	r.app.sandbox = &sandboxSnapshot{OptOut: true, NextTurn: "none"}
	r.wantPhrase("a snapshot held without the feature", "")
	r.submit("t1", "none", false)
	r.wantPhrase("a none turn without the feature", "")
	r.endTurn("t1")
	r.app.input.SetValue("hello")
	cmd := r.app.enter()
	if cmd == nil {
		t.Fatal("Enter sent nothing on an engine without the feature")
	}
	msg, ok := cmd().(submitMsg)
	if !ok || msg.err != nil || len(eng.submitted()) != 1 {
		t.Fatalf("submit answered %+v, received %+v", msg, eng.submitted())
	}
	r.update(msg)
	r.wantPhrase("a submit answered without the feature", "")
}

// A snapshot held on a connection with the feature is not drawn on a
// reconnect to one without it, and checking returns on the next with it.
func TestSandboxStatusAcrossEngineWithoutFeature(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&noneFix)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("held", phraseNoSandbox)
	eng.features.Store(&[]string{})
	r.reconnect()
	r.wantPhrase("engine without the feature", "")
	eng.features.Store(&[]string{sandboxFeature})
	r.reconnect()
	r.wantPhrase("with the feature again, until answered", phraseSandboxChecks)
	r.handle(r.one("the read"))
	r.wantPhrase("answered", phraseNoSandbox)
}

// The phrase is kept to the last: it stands after the preset and no step of
// the fit drops it before the right part and the later items.
func TestSandboxStatusFit(t *testing.T) {
	it := statusItems{preset: "p", sandbox: phraseNoSandbox, state: "idle", elapsed: "1s", tokens: "est. 5", round: "round 1/2", next: "next: q", chatTab: true}
	for w := 120; w > cellWidth("p · "+phraseNoSandbox); w-- {
		line := fitStatusLine(it, w)
		if cellWidth(line) > w {
			t.Fatalf("width %d: line %q is %d cells", w, line, cellWidth(line))
		}
		if !strings.Contains(line, phraseNoSandbox) {
			t.Fatalf("width %d dropped the phrase: %q", w, line)
		}
	}
}

// Styles: with colour on the warning and the notice are drawn in the styles
// the TUI has, and the plain frame carries the same words and no escape.
func TestSandboxStyledPhrase(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	for _, c := range []struct {
		phrase string
		style  lipgloss.Style
	}{
		{phraseNoSandbox, draftBanner},
		{phraseNotPermitted, promptMark},
		{phraseSandboxChecks, promptMark},
	} {
		line := "p · " + c.phrase + "    tab: switch  /help"
		if got := styleSandboxPhrase(line, c.phrase, true); got != line {
			t.Errorf("plain frame changed the line: %q", got)
		}
		got := styleSandboxPhrase(line, c.phrase, false)
		want := "p · " + c.style.Render(c.phrase) + "    tab: switch  /help"
		if got != want || !strings.Contains(got, "\x1b[") {
			t.Errorf("%q drawn %q, want %q", c.phrase, got, want)
		}
		if ansi.Strip(got) != line {
			t.Errorf("styled line carries other words: %q", ansi.Strip(got))
		}
	}
}
