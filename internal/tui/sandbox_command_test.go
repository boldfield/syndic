package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// Tests of /sandbox, /sandbox off and /sandbox on (v26 delta, section 7,
// "/sandbox in the TUI" and "Before a conversation exists"; section 10,
// lines 25 and 26). Each drives the App through its keys against the fake
// engine of conversation_sandbox_test.go, which records every request.

// command types line and Enter, runs the commands the App returns, keeps the
// replies of the reads among them in r.last, and returns every other message
// unhandled: the command's own reply, or the create's.
func (r *sandboxRig) command(line string) []tea.Msg {
	r.t.Helper()
	r.app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(line)})
	_, cmd := r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	reads, others := r.runAll(cmd)
	r.last = reads
	return others
}

// press presses one key, as command does with a line.
func (r *sandboxRig) press(s string) []tea.Msg {
	r.t.Helper()
	_, cmd := r.app.Update(runesKey(s))
	reads, others := r.runAll(cmd)
	r.last = reads
	return others
}

// cmdReply is the one command reply among msgs.
func (r *sandboxRig) cmdReply(what string, msgs []tea.Msg) sandboxCmdMsg {
	r.t.Helper()
	var out []sandboxCmdMsg
	for _, m := range msgs {
		if c, ok := m.(sandboxCmdMsg); ok {
			out = append(out, c)
		}
	}
	if len(out) != 1 {
		r.t.Fatalf("%s: %d command replies among %v, want 1", what, len(out), msgs)
	}
	return out[0]
}

// createdReply is the one create reply among msgs.
func (r *sandboxRig) createdReply(what string, msgs []tea.Msg) sandboxCreatedMsg {
	r.t.Helper()
	var out []sandboxCreatedMsg
	for _, m := range msgs {
		if c, ok := m.(sandboxCreatedMsg); ok {
			out = append(out, c)
		}
	}
	if len(out) != 1 {
		r.t.Fatalf("%s: %d create replies among %v, want 1", what, len(out), msgs)
	}
	return out[0]
}

// wantSets checks every set the engine received, in order.
func (r *sandboxRig) wantSets(what string, want ...sandboxAsk) {
	r.t.Helper()
	got := r.eng.sets()
	if len(got) != len(want) {
		r.t.Fatalf("%s: sets sent %+v, want %+v", what, got, want)
	}
	for i := range got {
		if got[i].conv != want[i].conv || *got[i].set != *want[i].set {
			r.t.Errorf("%s: set %d is %s=%v, want %s=%v", what, i, got[i].conv, *got[i].set, want[i].conv, *want[i].set)
		}
	}
}

// wantCreates checks how many conversation_create requests the engine
// received.
func (r *sandboxRig) wantCreates(what string, n int) {
	r.t.Helper()
	if got := r.eng.created(); len(got) != n {
		r.t.Errorf("%s: %d creates sent, want %d: %+v", what, len(got), n, got)
	}
}

// wantScreen checks that the frame, as drawn now, carries each part whole.
func (r *sandboxRig) wantScreen(what string, parts ...string) {
	r.t.Helper()
	screen := r.screen()
	for _, p := range parts {
		if !strings.Contains(screen, p) {
			r.t.Errorf("%s: the screen lacks %q:\n%s", what, p, r.app.View())
		}
	}
}

// wantNotOnScreen checks that the frame carries none of the parts.
func (r *sandboxRig) wantNotOnScreen(what string, parts ...string) {
	r.t.Helper()
	screen := r.screen()
	for _, p := range parts {
		if strings.Contains(screen, p) {
			r.t.Errorf("%s: the screen carries %q:\n%s", what, p, r.app.View())
		}
	}
}

// wantNoQuestion checks that no question owns the keyboard.
func (r *sandboxRig) wantNoQuestion(what string) {
	r.t.Helper()
	if r.app.question != nil {
		r.t.Errorf("%s: a question is open: %v", what, r.app.question.lines)
	}
}

func setOf(conv string, optOut bool) sandboxAsk { return sandboxAsk{conv: conv, set: &optOut} }

// A conversation with no opt-out row, under a roster that permits none.
var noneStoredFix = wire.ConversationSandboxReply{OptOut: false, Seq: 0, Permitted: false, RosterSandbox: "required", NextTurn: "required"}

// Line 25: a read that is refused leaves sandbox: checking, and then each of
// a newer event, /sandbox alone and a set of the operator's whose reply is a
// snapshot ends it. The set is sent through the command, /sandbox on and
// /sandbox off with y, and the status line is asserted after the reply.
func TestSandboxRefusedReadThenEventCommandOrSetEndsChecking(t *testing.T) {
	refused := func(t *testing.T) (*sandboxEngine, *sandboxRig) {
		eng := newSandboxEngine(t, sandboxFeature)
		eng.refuse.Store(true)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.wantPhrase("the refused read", phraseChecking)
		r.wantReads("the refused read", sandboxConv)
		eng.refuse.Store(false)
		return eng, r
	}
	t.Run("a newer event", func(t *testing.T) {
		eng, r := refused(t)
		eng.reply.Store(&openFix)
		r.event(sandboxConv, 1, true)
		r.wantReads("the event", reads(2)...)
		r.handle(r.one("the event"))
		r.wantHeld("the event's read", &openFix)
		r.wantPhrase("the event's read", phraseNotPermitted)
	})
	t.Run("/sandbox alone", func(t *testing.T) {
		eng, r := refused(t)
		eng.reply.Store(&openFix)
		msgs := r.command("/sandbox")
		r.wantReads("/sandbox alone sends a read at once", reads(2)...)
		r.wantSets("/sandbox alone sets nothing")
		r.update(r.cmdReply("/sandbox", msgs))
		r.wantHeld("/sandbox alone answered", &openFix)
		r.wantPhrase("/sandbox alone answered", phraseNotPermitted)
		r.wantScreen("/sandbox alone answered", "/sandbox: conversation conv-1: the opt-out is stored, and the roster does not permit it; the next turn would be recorded required")
	})
	t.Run("/sandbox on", func(t *testing.T) {
		eng, r := refused(t)
		eng.reply.Store(&setFix)
		msgs := r.command("/sandbox on")
		r.wantNoQuestion("/sandbox on")
		r.wantSets("/sandbox on", setOf(sandboxConv, false))
		r.wantReads("/sandbox on reads nothing", sandboxConv)
		r.update(r.cmdReply("/sandbox on", msgs))
		r.wantHeld("the set's reply is the snapshot", &setFix)
		r.wantPhrase("the set's reply ends checking", "")
		r.wantScreen("the set's reply", "/sandbox on: conversation conv-1: the opt-out is removed; the next turn would be recorded none")
	})
	t.Run("/sandbox off and y", func(t *testing.T) {
		eng, r := refused(t)
		eng.reply.Store(&inForceFix)
		if msgs := r.command("/sandbox off"); len(msgs) != 0 {
			t.Fatalf("/sandbox off sent before y: %v", msgs)
		}
		r.wantPhrase("the question is of the roster, not of a snapshot", phraseChecking)
		msgs := r.press("y")
		r.wantSets("y", setOf(sandboxConv, true))
		r.wantReads("y reads nothing", sandboxConv)
		r.update(r.cmdReply("y", msgs))
		r.wantHeld("the set's reply is the snapshot", &inForceFix)
		r.wantPhrase("the set's reply ends checking", phraseNoSandbox)
		r.wantScreen("the set's reply", "/sandbox off: conversation conv-1: the opt-out is set and in force; the next turn would be recorded none")
	})
}

// Line 25: /sandbox off sends nothing without y. The question is on the
// screen with v7's consequences, section 3's consequence for other
// conversations and the keys; n, Esc and any other key send nothing; y sends
// opt_out: true, once.
func TestSandboxOffAsksFirstAndSendsNothingWithoutY(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))

	if msgs := r.command("/sandbox off"); len(msgs) != 0 {
		t.Fatalf("/sandbox off sent something before y: %v", msgs)
	}
	if r.app.question == nil {
		t.Fatal("/sandbox off asked no question")
	}
	r.wantScreen("the question", "Take conversation conv-1 out of the sandbox?",
		"filesystem and network confinement are unenforced",
		"can then send the same request for any other conversation that has no open turn",
		"y sends opt_out: true; any other key sends nothing")
	r.wantSets("before an answer")
	r.wantReads("before an answer", sandboxConv)

	// Another key leaves the question open and sends nothing.
	r.press("x")
	if r.app.question == nil {
		t.Fatal("x closed the question")
	}
	r.wantSets("x")
	r.press("n")
	r.wantNoQuestion("n")
	r.wantSets("n")
	r.wantScreen("n", "/sandbox off: nothing sent")

	r.command("/sandbox off")
	r.app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	r.wantNoQuestion("Esc")
	r.wantSets("Esc")

	eng.reply.Store(&inForceFix)
	r.command("/sandbox off")
	msgs := r.press("y")
	r.wantNoQuestion("y")
	r.wantSets("y", setOf(sandboxConv, true))
	r.update(r.cmdReply("y", msgs))
	r.wantHeld("the set's reply", &inForceFix)
	r.wantPhrase("the set's reply", phraseNoSandbox)
	r.wantScreen("the set's reply", "/sandbox off: conversation conv-1: the opt-out is set and in force")
	r.wantReads("no read of the command's own", sandboxConv)
}

// Line 25: /sandbox on sends at once, with no question, and its reply is the
// snapshot.
func TestSandboxOnSendsAtOnce(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("before", phraseNotPermitted)
	eng.reply.Store(&setFix)
	msgs := r.command("/sandbox on")
	r.wantNoQuestion("/sandbox on")
	r.wantSets("/sandbox on", setOf(sandboxConv, false))
	r.update(r.cmdReply("/sandbox on", msgs))
	r.wantHeld("the reply", &setFix)
	r.wantPhrase("the reply", "")
	r.wantScreen("the reply", `/sandbox on: conversation conv-1: the opt-out is removed; the next turn would be recorded none (roster sandbox = "none", seq 2)`)
	r.wantReads("no read of the command's own", sandboxConv)
}

// Line 25 and "Before a conversation exists": with no conversation open and
// the feature forks, /sandbox off creates the conversation with the workspace
// the next submit would carry, opens it with no turn, and then sets it. The
// counts: one create, the opening's read, one set, and no other read.
func TestSandboxOffWithNoConversationCreatesThenSets(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newSandboxRigWith(t, eng)
	r.app.workDir = "/ws/here"
	r.wantReads("no conversation, no read")
	set := wire.ConversationSandboxReply{OptOut: true, Seq: 1, Permitted: true, RosterSandbox: "required", NextTurn: "none"}
	eng.reply.Store(&set)

	if msgs := r.command("/sandbox off"); len(msgs) != 0 {
		t.Fatalf("/sandbox off sent something before y: %v", msgs)
	}
	r.wantScreen("the question", "Make a conversation and take it out of the sandbox?", "workspace /ws/here", "filesystem and network confinement are unenforced")
	msgs := r.press("y")
	created := r.createdReply("y", msgs)
	r.wantCreates("y", 1)
	if ws := eng.created()[0].Workspace; ws == nil || *ws != "/ws/here" {
		t.Errorf("the create's workspace is %v, want /ws/here", ws)
	}
	r.wantSets("before the create is answered")
	r.wantReads("before the create is answered")
	if r.app.conversationID != "" {
		t.Fatalf("the conversation opened before the create's reply: %q", r.app.conversationID)
	}

	r.update(created)
	if r.app.conversationID != "conv-new" || r.app.convTurns != 0 {
		t.Fatalf("after the create: conversation %q with %d turns, want conv-new with none", r.app.conversationID, r.app.convTurns)
	}
	if _, open := r.app.openTurnOfConversation(); open {
		t.Error("the created conversation has an open turn")
	}
	r.wantReads("the opening's read", "conv-new")
	r.wantSets("the set after the create", setOf("conv-new", true))
	r.wantPhrase("before the replies", phraseChecking)
	r.wantScreen("the create", "conversation conv-new, 0 turns", "/sandbox off: conversation conv-new created; setting its opt-out")

	setMsgs := r.others // kept before the read's handling runs other commands
	r.handle(r.one("the opening"))
	r.wantHeld("the opening's read", &set)
	r.update(r.cmdReply("the set", setMsgs))
	r.wantHeld("the set's reply", &set)
	r.wantPhrase("the set's reply", phraseNoSandbox)
	r.wantScreen("the set's reply", "/sandbox off: conversation conv-new: the opt-out is set and in force; the next turn would be recorded none")
	r.wantCreates("the end", 1)
	r.wantReads("the end: the opening's read and no other", "conv-new")
	r.wantSets("the end", setOf("conv-new", true))
}

// Line 25: a refusal of the set after the create leaves the conversation,
// says that this request did not set the opt-out with the reason, and says
// neither that the conversation has no opt-out nor that it is sandboxed; it
// is followed by one more read, whose answer is what the status line shows.
// Counts: one create, two reads, one set.
func TestSandboxOffCreatedThenRefusedSetReadsOnceMore(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newSandboxRigWith(t, eng)
	eng.reply.Store(&noneStoredFix)
	eng.refuseSet.Store(&wire.Error{Code: wire.ErrorCodeSandboxOptOutNotPermitted})

	r.command("/sandbox off")
	created := r.createdReply("y", r.press("y"))
	r.update(created)
	r.wantReads("the opening's read", "conv-new")
	r.wantSets("the set", setOf("conv-new", true))
	setMsgs := r.others
	r.handle(r.one("the opening"))
	r.wantHeld("the opening's read", &noneStoredFix)
	r.wantPhrase("the opening's read", "")

	// Between the opening's read and the refusal, another client sets the
	// opt-out: the read after the refusal gives it, and the notice of the
	// refusal has not said that the conversation has none.
	eng.reply.Store(&inForceFix)
	r.update(r.cmdReply("the refusal", setMsgs))
	if r.app.conversationID != "conv-new" {
		t.Fatalf("the refusal closed the conversation: %q", r.app.conversationID)
	}
	line := r.app.refusal
	if len(r.app.panel) == 1 {
		line = r.app.panel[0]
	}
	for _, want := range []string{"/sandbox off: conversation conv-new: the conversation was created, and this request did not set the opt-out:", "the roster does not permit a conversation's sandbox opt-out", "[sandbox_opt_out_not_permitted]"} {
		if !strings.Contains(line, want) {
			t.Errorf("the notice %q lacks %q", line, want)
		}
	}
	for _, not := range []string{"no opt-out", "sandboxed", "is as it was"} {
		if strings.Contains(line, not) {
			t.Errorf("the notice %q says %q", line, not)
		}
	}
	r.wantScreen("the refusal on the screen", "did not set the opt-out")
	r.wantReads("one more read after the refusal", "conv-new", "conv-new")
	r.handle(r.one("the read after the refusal"))
	r.wantHeld("the read after the refusal", &inForceFix)
	r.wantPhrase("the read after the refusal", phraseNoSandbox)
	r.wantCreates("the end", 1)
	r.wantSets("the end", setOf("conv-new", true))
	r.wantReads("the end", "conv-new", "conv-new")
}

// Line 25: another client sets the opt-out and submits a turn between the
// create and the set. The TUI's set is refused busy, naming the turn; its
// notice does not say the conversation has no opt-out; the status line
// carries no sandbox. Counts: one create, two reads, one set.
func TestSandboxOffCreatedThenBusyAfterAnotherClientsTurn(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newSandboxRigWith(t, eng)
	eng.reply.Store(&noneStoredFix)

	r.command("/sandbox off")
	created := r.createdReply("y", r.press("y"))
	r.wantCreates("the create", 1)
	// The create is answered; before the TUI sends the set, the other client
	// sets the opt-out and submits a turn, so the engine now refuses a set
	// busy and reads the opt-out in force.
	_, cmd := r.app.Update(created)
	r.wantSets("before the set is sent")
	turn := "t-other"
	eng.reply.Store(&inForceFix)
	eng.refuseSet.Store(&wire.Error{Code: wire.ErrorCodeBusy, TurnID: &turn})
	r.last = r.run(cmd)
	r.wantReads("the opening's read", "conv-new")
	r.wantSets("the set", setOf("conv-new", true))

	setMsgs := r.others
	r.handle(r.one("the opening"))
	r.wantPhrase("the opening's read", phraseNoSandbox)
	r.update(r.cmdReply("the refusal", setMsgs))
	line := r.app.refusal
	if len(r.app.panel) == 1 {
		line = r.app.panel[0]
	}
	for _, want := range []string{"this request did not set the opt-out", "a turn t-other is open in the conversation", "[busy"} {
		if !strings.Contains(line, want) {
			t.Errorf("the notice %q lacks %q", line, want)
		}
	}
	if strings.Contains(line, "no opt-out") || strings.Contains(line, "sandboxed") {
		t.Errorf("the notice %q says the conversation has no opt-out or is sandboxed", line)
	}
	r.wantReads("one more read after the refusal", "conv-new", "conv-new")
	r.handle(r.one("the read after the refusal"))
	r.wantHeld("the end", &inForceFix)
	r.wantPhrase("the end", phraseNoSandbox)
	r.wantScreen("the end", "did not set the opt-out")
	r.wantCreates("the end", 1)
	r.wantSets("the end", setOf("conv-new", true))
}

// A conversation created after the operator opened another is left as it
// is: not opened here, its opt-out not set, and named.
func TestSandboxOffCreatedAfterAnotherConversationOpenedSetsNothing(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newSandboxRigWith(t, eng)
	r.command("/sandbox off")
	created := r.createdReply("y", r.press("y"))
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	r.update(created)
	if r.app.conversationID != "conv-2" {
		t.Fatalf("the create opened %q over conv-2", r.app.conversationID)
	}
	r.wantSets("nothing set")
	r.wantReads("the opening of conv-2 alone", "conv-2")
	r.wantScreen("the notice", "conversation conv-new was created, but another conversation was opened meanwhile", "/switch conv-new opens it")
}

// Line 25: /sandbox on sent while the opening read is unanswered, with the
// opening read's reply (seq 1), the set's reply (seq 2) and the event (seq 2)
// handled in each of their six orders, ends in every order with the set's
// values shown and no further request of the operator needed.
func TestSandboxOnWhileOpeningReadUnansweredInEveryOrder(t *testing.T) {
	steps := []string{"opening reply", "set reply", "event"}
	for _, order := range permutations(3) {
		t.Run(orderName(steps, order), func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			r := newSandboxRig(t, eng)
			opening := r.one("the connection") // seq 1, unhandled
			eng.reply.Store(&setFix)
			setReply := r.cmdReply("/sandbox on", r.command("/sandbox on"))
			r.wantSets("/sandbox on", setOf(sandboxConv, false))
			var eventRead []sandboxReplyMsg
			for _, i := range order {
				switch i {
				case 0:
					r.handle(opening)
				case 1:
					r.update(setReply)
				case 2:
					r.event(sandboxConv, 2, false)
					eventRead = r.last
				}
			}
			if len(eventRead) == 1 {
				r.handle(eventRead[0])
			}
			r.wantHeld("the end", &setFix)
			r.wantPhrase("the end", "")
			r.wantSets("the end: the one set", setOf(sandboxConv, false))
			if n := len(eng.reads()); n > 2 {
				t.Errorf("%d reads sent, want at most the opening's and the event's", n)
			}
		})
	}
}

// Line 25: /sandbox off under a roster with sandbox = "none" and a
// run-instance server says that server is unconfined already; under
// "required" that it runs confined. What the question says of the roster is
// from the status reply of the present connection and not from a snapshot:
// it is the same while the status line carries sandbox: checking, and it is
// right for a roster where no preset grants exec (v9's line on the server)
// as for one where exec is granted (v7's line in the account of exec).
func TestSandboxOffQuestionSaysWhatARunInstanceServerRunsAs(t *testing.T) {
	run := func(unconfined string) wire.MCPServerStatus {
		return wire.MCPServerStatus{Name: "loc", Transport: "stdio", Instance: "run", SharedLine: `mcp server "loc" is shared by every participant`, UnconfinedLine: unconfined}
	}
	turnServer := wire.MCPServerStatus{Name: "turnsrv", Transport: "stdio", Instance: "turn"}
	const (
		confined   = `mcp server "loc" (instance = "run") is not changed by the opt-out: the roster has sandbox = "required", so it runs confined`
		unconfined = `mcp server "loc" (instance = "run") is not changed by the opt-out: the roster has sandbox = "none", so it is unconfined already`
	)
	cases := []struct {
		name   string
		status wire.StatusReply
		want   string
		not    string
	}{
		{"required", wire.StatusReply{MCPServers: []wire.MCPServerStatus{run(""), turnServer}}, confined, unconfined},
		{"none, no preset grants exec", wire.StatusReply{MCPServers: []wire.MCPServerStatus{run(`mcp server "loc": exec: sandbox none; filesystem and network confinement are unenforced`), turnServer}}, unconfined, confined},
		{"none, exec granted", wire.StatusReply{Exec: &wire.ExecStatus{Offered: true, OptOut: "exec: sandbox none; filesystem and network confinement are unenforced"}, MCPServers: []wire.MCPServerStatus{run(""), turnServer}}, unconfined, confined},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.status.Store(&c.status)
			eng.refuse.Store(true) // no snapshot: the status line says checking
			r := newSandboxRig(t, eng)
			r.handle(r.one("the connection"))
			r.wantPhrase("while checking", phraseChecking)
			r.command("/sandbox off")
			r.wantScreen("the question", c.want)
			r.wantNotOnScreen("the question", c.not, "turnsrv")
			r.press("n")
			r.wantSets("n")
		})
	}
	t.Run("no run-instance server", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		eng.status.Store(&wire.StatusReply{MCPServers: []wire.MCPServerStatus{turnServer}})
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.command("/sandbox off")
		r.wantNotOnScreen("the question", `instance = "run"`)
		r.press("n")
	})
}

// Carried from review: a /sandbox off question is of the connection it was
// asked on. Its words of the roster are from that connection's status reply,
// so when the connection ends the question is withdrawn: it is not carried
// to the new connection and not rebuilt from the new status reply. After the
// reconnect the screen shows no line of the old question and a confirming
// key sends nothing; the question asked again shows the roster of the
// present connection. The sandbox read is refused on both connections, so
// the status line says checking throughout and nothing here is from a
// snapshot.
func TestSandboxOffQuestionIsWithdrawnWhenItsConnectionEnds(t *testing.T) {
	run := func(unconfined string) wire.MCPServerStatus {
		return wire.MCPServerStatus{Name: "loc", Transport: "stdio", Instance: "run", SharedLine: `mcp server "loc" is shared by every participant`, UnconfinedLine: unconfined}
	}
	const (
		confined   = `the roster has sandbox = "required", so it runs confined`
		unconfined = `the roster has sandbox = "none", so it is unconfined already`
	)
	// Every line of the question, by a part that fits one screen row.
	questionParts := []string{"Take conversation", "filesystem and network confinement are unenforced", "Any program of this user", `instance = "run"`, "y sends opt_out: true"}
	required := wire.StatusReply{MCPServers: []wire.MCPServerStatus{run("")}}
	none := wire.StatusReply{MCPServers: []wire.MCPServerStatus{run(`mcp server "loc": exec: sandbox none; filesystem and network confinement are unenforced`)}}

	eng := newSandboxEngine(t, sandboxFeature)
	eng.status.Store(&required)
	eng.refuse.Store(true) // no snapshot on either connection
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	r.wantPhrase("while checking", phraseChecking)
	r.command("/sandbox off")
	r.wantScreen("the question", confined)
	r.wantScreen("the question", questionParts...)

	// The engine behind the socket now has a roster with sandbox = "none".
	eng.status.Store(&none)
	r.reconnect()
	r.handle(r.one("the reconnect"))
	r.wantPhrase("after the reconnect", phraseChecking)
	r.wantNoQuestion("after the reconnect")
	r.wantNotOnScreen("after the reconnect", confined, unconfined)
	r.wantNotOnScreen("after the reconnect", questionParts...)
	r.wantScreen("after the reconnect", "/sandbox off: the question was withdrawn")
	r.press("y")
	r.wantSets("y after the reconnect")
	r.wantCreates("y after the reconnect", 0)
	r.wantReads("y after the reconnect", reads(2)...)
	if got := r.app.input.Value(); got != "y" {
		t.Errorf("the y after the reconnect went to %q, want the input line", got)
	}
	r.app.input.SetValue("")

	// Asked again, the question is of the present connection.
	r.command("/sandbox off")
	r.wantScreen("asked again", unconfined)
	r.wantScreen("asked again", questionParts...)
	r.wantNotOnScreen("asked again", confined)
	r.press("n")
	r.wantSets("n")
	r.wantNoQuestion("n")

	// Confirmed on the present connection, the set goes.
	r.command("/sandbox off")
	eng.refuseSet.Store(nil)
	eng.refuse.Store(false)
	r.press("y")
	r.wantSets("y on the present connection", setOf(sandboxConv, true))
}

// A /sandbox off question waiting behind another question is withdrawn with
// the connection too, and the other question stays.
func TestSandboxOffQuestionWaitingIsWithdrawnWhenItsConnectionEnds(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	other := &question{lines: []string{"Another question?"}, yes: func(*App) tea.Cmd { return nil }, no: func(*App) tea.Cmd { return nil }}
	r.app.ask(other)
	// The other question owns the keyboard, so /sandbox off is asked as
	// the command asks it, and waits.
	r.run(r.app.sandboxOff())
	if len(r.app.questions) != 1 || r.app.question != other {
		t.Fatalf("the /sandbox off question did not wait behind the other: open %v, waiting %d", r.app.question, len(r.app.questions))
	}
	r.reconnect()
	r.handle(r.one("the reconnect"))
	if r.app.question != other || len(r.app.questions) != 0 {
		t.Errorf("after the reconnect: open %v, waiting %d; want the other question open and none waiting", r.app.question, len(r.app.questions))
	}
	r.wantScreen("after the reconnect", "Another question?", "the question was withdrawn")
	r.press("y")
	r.wantNoQuestion("y answered the other question")
	r.wantSets("y after the reconnect")
}

// Line 26: an engine without the feature: the TUI answers /sandbox, in every
// form, with the notice and sends nothing.
func TestSandboxWithoutTheFeatureSaysSoAndSendsNothing(t *testing.T) {
	eng := newSandboxEngine(t, wire.FeatureForks)
	r := newSandboxRig(t, eng)
	r.wantReads("no read without the feature")
	for _, line := range []string{"/sandbox", "/sandbox on", "/sandbox off", "/sandbox maybe"} {
		if msgs := r.command(line); len(msgs) != 0 {
			t.Errorf("%s sent something: %v", line, msgs)
		}
		r.wantNoQuestion(line)
		r.wantScreen(line, "/sandbox: the engine does not support a conversation's sandbox opt-out")
	}
	r.wantReads("the end")
	r.wantSets("the end")
	r.wantCreates("the end", 0)
	r.wantPhrase("never checking", "")
}

// Deliverable 6: with the feature and no conversation open, /sandbox and
// /sandbox on say there is no conversation and send nothing, with what makes
// one on this engine; without forks, /sandbox off says a conversation must
// have a turn first and sends nothing.
func TestSandboxWithNoConversationOpen(t *testing.T) {
	t.Run("without forks", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRigWith(t, eng)
		for _, line := range []string{"/sandbox", "/sandbox on"} {
			if msgs := r.command(line); len(msgs) != 0 {
				t.Errorf("%s sent something: %v", line, msgs)
			}
			r.wantScreen(line, line+": there is no conversation yet; the first submit creates one; nothing sent")
			r.wantNotOnScreen(line, "/sandbox off makes one")
		}
		if msgs := r.command("/sandbox off"); len(msgs) != 0 {
			t.Errorf("/sandbox off sent something: %v", msgs)
		}
		r.wantNoQuestion("/sandbox off without forks")
		r.wantScreen("/sandbox off", "/sandbox off: a conversation must have a turn first; the first submit creates one; nothing sent")
		r.wantReads("the end")
		r.wantCreates("the end", 0)
	})
	t.Run("with forks, after /new", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.command("/new")
		if r.app.conversationID != "" {
			t.Fatal("/new left a conversation open")
		}
		for _, line := range []string{"/sandbox", "/sandbox on"} {
			if msgs := r.command(line); len(msgs) != 0 {
				t.Errorf("%s sent something: %v", line, msgs)
			}
			r.wantScreen(line, line+": there is no conversation yet; /sandbox off makes one, or the first submit does; nothing sent")
		}
		r.wantReads("the end", sandboxConv)
		r.wantSets("the end")
		r.wantCreates("the end", 0)
	})
}

// Anything else after the command word is refused with a notice and sends
// nothing.
func TestSandboxOtherWordsAreRefused(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	for _, line := range []string{"/sandbox maybe", "/sandbox on off", "/sandbox OFF", "/sandbox off now"} {
		if msgs := r.command(line); len(msgs) != 0 {
			t.Errorf("%s sent something: %v", line, msgs)
		}
		r.wantNoQuestion(line)
		r.wantScreen(line, sandboxUsage)
	}
	r.wantReads("the end", sandboxConv)
	r.wantSets("the end")
}

// Deliverable 8: the conversation list marks a row that has a stored
// opt-out, from sandbox_opt_out, as [hidden] is marked; the mark is of the
// stored state and does not say whether it is in force.
func TestConversationListMarksAStoredSandboxOptOut(t *testing.T) {
	here := "/ws/here"
	hidden := true
	a := chooserApp(t,
		wire.ConversationSummary{ID: "aaaaaaaa11", Workspace: &here, TurnCount: 1, Preview: "alpha", SandboxOptOut: true},
		wire.ConversationSummary{ID: "bbbbbbbb22", Workspace: &here, TurnCount: 2, Preview: "beta"},
		wire.ConversationSummary{ID: "cccccccc33", Workspace: &here, TurnCount: 1, Preview: "gamma", Hidden: &hidden, SandboxOptOut: true},
	)
	rows := map[string]string{}
	for _, it := range a.conv.items {
		rows[it.ID] = a.conversationRow(it)
	}
	if !strings.Contains(rows["aaaaaaaa11"], "  [sandbox opt-out]") {
		t.Errorf("a row with the opt-out is not marked: %q", rows["aaaaaaaa11"])
	}
	if strings.Contains(rows["bbbbbbbb22"], "sandbox") {
		t.Errorf("a row without the opt-out is marked: %q", rows["bbbbbbbb22"])
	}
	if !strings.Contains(rows["cccccccc33"], "[hidden]  [sandbox opt-out]") {
		t.Errorf("a hidden row with the opt-out lacks both marks: %q", rows["cccccccc33"])
	}
	for id, row := range rows {
		if strings.Contains(row, phraseNoSandbox) || strings.Contains(row, "in force") {
			t.Errorf("row %s says whether the opt-out is in force: %q", id, row)
		}
	}
	screen := flat(a.View())
	if !strings.Contains(screen, "[sandbox opt-out]") {
		t.Errorf("the list on the screen lacks the mark:\n%s", a.View())
	}
}

// Deliverable 4: a refusal of a set is shown as a notice with its reason:
// sandbox_opt_out_not_permitted, busy naming the turn, stopping, not_found.
// No refusal of a set to an open conversation sends a read, and the snapshot
// held is unchanged.
func TestSandboxSetRefusalsShowTheirReason(t *testing.T) {
	turn := "t-busy-1234"
	cases := []struct {
		err  wire.Error
		want []string
	}{
		{wire.Error{Code: wire.ErrorCodeSandboxOptOutNotPermitted}, []string{"the roster does not permit a conversation's sandbox opt-out", "[sandbox_opt_out_not_permitted]"}},
		{wire.Error{Code: wire.ErrorCodeBusy, TurnID: &turn}, []string{"a turn t-busy-1 is open in the conversation", "[busy", "turn_id=t-busy-1234"}},
		{wire.Error{Code: wire.ErrorCodeStopping}, []string{"the engine is stopping", "[stopping]"}},
		{wire.Error{Code: wire.ErrorCodeNotFound}, []string{"the conversation was not found", "[not_found]"}},
	}
	for _, c := range cases {
		t.Run(c.err.Code, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			r := newSandboxRig(t, eng)
			r.handle(r.one("the connection"))
			eng.refuseSet.Store(&c.err)
			for _, line := range []string{"/sandbox on", "/sandbox off"} {
				msgs := r.command(line)
				if line == "/sandbox off" {
					msgs = r.press("y")
				}
				r.update(r.cmdReply(line, msgs))
				r.wantScreen(line, append([]string{line + ": conversation conv-1: refused, and nothing was changed:"}, c.want...)...)
				r.wantHeld(line, &openFix)
			}
			r.wantReads("no read after a refusal", sandboxConv)
			r.wantSets("both sets", setOf(sandboxConv, false), setOf(sandboxConv, true))
		})
	}
}

// A command's reply that the rule of seq ignores, a newer change having been
// handled first, is not shown as the state: the notice says it was
// superseded, and where the present state is, accurately whether a snapshot
// is held or the status line says checking.
func TestSandboxStaleCommandReplyIsNotShownAsTheState(t *testing.T) {
	t.Run("a newer snapshot is held", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		stale := r.cmdReply("/sandbox", r.command("/sandbox")) // seq 1, unhandled
		eng.reply.Store(&inForceFix)
		r.event(sandboxConv, 3, true)
		r.handle(r.one("the event"))
		r.wantPhrase("the event's read", phraseNoSandbox)
		r.update(stale)
		r.wantHeld("the stale reply changes nothing", &inForceFix)
		r.wantPhrase("the stale reply changes nothing", phraseNoSandbox)
		r.wantScreen("the stale reply", "/sandbox: conversation conv-1: the reply (seq 1) was superseded by a newer change handled before it; the status line shows the present state")
		r.wantNotOnScreen("the stale reply", "does not permit it")
	})
	t.Run("the newer read was refused", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		stale := r.cmdReply("/sandbox", r.command("/sandbox"))
		eng.refuse.Store(true)
		r.event(sandboxConv, 3, true)
		r.handle(r.one("the event"))
		r.wantPhrase("the refused read", phraseChecking)
		r.update(stale)
		r.wantPhrase("the stale reply", phraseChecking)
		r.wantScreen("the stale reply", "was superseded by a newer change handled before it; the TUI holds no state of the present connection yet")
		r.wantNotOnScreen("the stale reply", "the status line shows", "does not permit it")
	})
}

// A command's reply handled after the operator left the conversation is no
// snapshot and is not said to be superseded: the notice says the outcome and
// that the conversation is not open now; the new screen is unchanged.
func TestSandboxReplyAfterLeavingTheConversation(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	eng.reply.Store(&setFix)
	reply := r.cmdReply("/sandbox on", r.command("/sandbox on"))
	r.command("/new")
	r.update(reply)
	if r.app.conversationID != "" {
		t.Fatalf("the reply opened %q", r.app.conversationID)
	}
	r.wantHeld("nothing held on no conversation", nil)
	r.wantPhrase("no phrase on no conversation", "")
	r.wantScreen("the reply", "/sandbox on: conversation conv-1: the opt-out is removed; the next turn would be recorded none", "; the conversation is not open now")
	r.wantNotOnScreen("the reply", "superseded")
}

// A set whose connection ended with no reply may or may not have been
// stored: the notice says it is not known, for an open conversation and for
// one this command created, and nothing is drawn from it.
func TestSandboxLostReplyIsNotKnown(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newSandboxRig(t, eng)
	r.handle(r.one("the connection"))
	on := true
	r.update(sandboxCmdMsg{cl: r.app.cl, word: sandboxOffWord, conv: sandboxConv, set: &on, err: client.ErrNoReply})
	r.wantHeld("unchanged", &openFix)
	r.wantScreen("a lost set", "/sandbox off: conversation conv-1: the connection ended with no reply, so whether the opt-out was changed is not known")
	r.wantNotOnScreen("a lost set", "is as it was", "did not set")

	r.update(sandboxCmdMsg{cl: r.app.cl, word: sandboxOffWord, conv: sandboxConv, set: &on, created: true, err: client.ErrNoReply})
	r.wantScreen("a lost set after a create", "the conversation was created, and the connection ended with no reply to the set, so whether this request set the opt-out is not known")
	r.wantNotOnScreen("a lost set after a create", "did not set the opt-out")
	r.wantReads("no read of the command's own", sandboxConv)
}

// Section 7: a conversation_sandbox reply of a connection that has ended, a
// success or a refusal the engine sent, is dropped whole when it is handled
// after that connection ended: it is no snapshot, it changes nothing held
// and nothing drawn, and it sends nothing. Each case holds a reply
// unhandled, ends the connection it was answered on, and compares View
// before and after the late reply, byte for byte. The clock is pinned so
// that two frames differ in nothing but state. The rule is of that request
// and of no other: the create's reply and client.ErrNoReply are the two
// tests that follow.
func TestSandboxReplyOfAnEndedConnectionIsDroppedWhole(t *testing.T) {
	pin := func(r *sandboxRig) {
		fixed := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		r.app.now = func() time.Time { return fixed }
	}
	// wantSame checks that the frame is the one drawn before the late reply.
	wantSame := func(t *testing.T, r *sandboxRig, before string) {
		t.Helper()
		if after := r.app.View(); after != before {
			t.Errorf("the late reply changed the screen\nbefore:\n%s\nafter:\n%s", before, after)
		}
	}

	t.Run("a read reply after a reconnect to an engine without the feature", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		pin(r)
		r.handle(r.one("the connection"))
		eng.reply.Store(&setFix)
		late := r.cmdReply("/sandbox", r.command("/sandbox"))
		r.wantScreen("the read's reply is held, not handled", "conversation conv-1")

		eng.features.Store(&[]string{})
		r.reconnect()
		r.wantHeld("on an engine without the feature", nil)
		r.wantPhrase("on an engine without the feature", "")
		r.wantReads("no read on an engine without the feature", reads(2)...)
		before := r.app.View()
		r.update(late)
		wantSame(t, r, before)
		r.wantHeld("after the late reply", nil)
		r.wantNotOnScreen("after the late reply", "/sandbox: conversation", "the next turn would be recorded", "answered on a connection")
		r.wantReads("the late reply sends nothing", reads(2)...)
	})

	t.Run("a read reply after a reconnect to an engine with the feature", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		pin(r)
		r.handle(r.one("the connection"))
		eng.reply.Store(&setFix)
		late := r.cmdReply("/sandbox", r.command("/sandbox"))

		eng.reply.Store(&inForceFix)
		r.reconnect()
		r.handle(r.one("the reconnect"))
		r.wantHeld("the reconnect's read", &inForceFix)
		r.wantPhrase("the reconnect's read", phraseNoSandbox)
		before := r.app.View()
		r.update(late)
		wantSame(t, r, before)
		r.wantHeld("after the late reply", &inForceFix)
		r.wantPhrase("after the late reply", phraseNoSandbox)
		r.wantReads("the late reply sends nothing", reads(3)...)
	})

	t.Run("a set reply", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		pin(r)
		r.handle(r.one("the connection"))
		eng.reply.Store(&setFix)
		late := r.cmdReply("/sandbox on", r.command("/sandbox on"))
		r.wantSets("the set", setOf(sandboxConv, false))

		eng.reply.Store(&inForceFix)
		r.reconnect()
		r.handle(r.one("the reconnect"))
		r.wantPhrase("the reconnect's read", phraseNoSandbox)
		before := r.app.View()
		r.update(late)
		wantSame(t, r, before)
		r.wantHeld("after the late reply", &inForceFix)
		r.wantNotOnScreen("after the late reply", "the opt-out is removed", "answered on a connection")
		r.wantReads("the late reply sends nothing", reads(2)...)
		r.wantSets("the late reply sends nothing", setOf(sandboxConv, false))
	})

	t.Run("an error reply", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
		r := newSandboxRig(t, eng)
		pin(r)
		r.handle(r.one("the connection"))
		eng.refuseSet.Store(&wire.Error{Code: wire.ErrorCodeBusy})
		refused := r.cmdReply("/sandbox on", r.command("/sandbox on"))
		if refused.err == nil {
			t.Fatal("the set was not refused")
		}
		eng.refuseSet.Store(nil)
		old := r.app.cl

		eng.reply.Store(&inForceFix)
		r.reconnect()
		r.handle(r.one("the reconnect"))
		r.wantPhrase("the reconnect's read", phraseNoSandbox)
		before := r.app.View()
		on := true
		for _, c := range []struct {
			name string
			msg  tea.Msg
		}{
			{"a refused set", refused},
			{"a refused set after a create", sandboxCmdMsg{cl: old, word: sandboxOffWord, conv: sandboxConv, set: &on, created: true, err: &wire.Error{Code: wire.ErrorCodeSandboxOptOutNotPermitted}}},
			{"a refused read", sandboxCmdMsg{cl: old, word: sandboxWord, conv: sandboxConv, err: &wire.Error{Code: wire.ErrorCodeNotFound}}},
		} {
			r.update(c.msg)
			if after := r.app.View(); after != before {
				t.Errorf("%s: the late reply changed the screen\nbefore:\n%s\nafter:\n%s", c.name, before, after)
			}
		}
		r.wantHeld("after the late replies", &inForceFix)
		r.wantNotOnScreen("after the late replies", "refused", "did not set", "busy", "not found")
		r.wantReads("no late reply sends a read, the refused set after a create included", reads(2)...)
		r.wantSets("no late reply sends a set", setOf(sandboxConv, false))
		r.wantCreates("no late reply sends a create", 0)
	})
}

// Section 7's discard rule "is of that request and that event and of no
// other": the reply to conversation_create is not under it. A conversation
// made on a connection that has ended exists: it is opened with no turn, the
// notice says that it was created and that this request did not set its
// opt-out, no set is sent for it, and nothing of the old connection's state
// is drawn; what the status line shows of it is what the opening's read on
// the present connection gives, sent at the opening where a connection is
// held and at the connection made where none is. The notice says the
// outcome of this request and nothing of the stored state, which the
// create's reply does not establish: with the notice still on screen, the
// opening's read is handled, its snapshot says the opt-out is set, and the
// screen carries the notice beside the status line's `no sandbox` with no
// sentence that says the opt-out is not set. A refusal of the create is
// shown with its reason. Each case asserts through View.
func TestSandboxCreateReplyOfAnEndedConnectionIsShown(t *testing.T) {
	const (
		created    = "/sandbox off: conversation conv-new was created, but the connection it was made on ended before the set was sent; it is opened with no turn, and this request did not set its opt-out; enter /sandbox off again to set it"
		headerLine = "conversation conv-new, 0 turns"
	)
	// storedState are the words that would state the stored opt-out from
	// anything but the present connection's snapshot; none is on screen at
	// any point, the notice beside the read's answer included.
	storedState := []string{"opt-out is not set", "no opt-out was set", "no opt-out is stored", "the opt-out is set", "the opt-out is removed", "has no opt-out", "sandboxed"}
	// ask runs /sandbox off and y on an App with no conversation open, and
	// returns the create's reply unhandled; nothing else was sent.
	ask := func(t *testing.T, r *sandboxRig) sandboxCreatedMsg {
		t.Helper()
		r.command("/sandbox off")
		msg := r.createdReply("y", r.press("y"))
		r.wantCreates("y", 1)
		r.wantSets("before the create is answered")
		r.wantReads("before the create is answered")
		return msg
	}
	// wantOpenedNotSet checks the conversation opened with no turn, the
	// notice with no word of the stored state, and that no set and no
	// second create were sent. The notice is left on screen.
	wantOpenedNotSet := func(t *testing.T, r *sandboxRig) {
		t.Helper()
		if r.app.conversationID != "conv-new" || r.app.convTurns != 0 {
			t.Errorf("conversation %q with %d turns, want conv-new with none", r.app.conversationID, r.app.convTurns)
		}
		r.wantScreen("the late create's reply", created)
		r.wantNotOnScreen("the late create's reply", "setting its opt-out", "created at the first submit")
		r.wantNotOnScreen("the late create's reply", storedState...)
		r.wantCreates("the late create's reply", 1)
		r.wantSets("the late create's reply sends no set")
	}
	// wantNoticeBesideNoSandbox checks, after the opening's read whose
	// snapshot says the opt-out is set is handled with the notice still on
	// screen, that the notice's words stand beside the status line's `no
	// sandbox` and that no sentence on screen says the opt-out is not set;
	// then dismisses the notice and checks the header it stood in for.
	wantNoticeBesideNoSandbox := func(t *testing.T, r *sandboxRig, what string) {
		t.Helper()
		r.wantHeld(what, &inForceFix)
		r.wantPhrase(what, phraseNoSandbox)
		r.wantScreen(what+": the notice beside the read's answer", created, "this request did not set its opt-out")
		r.wantNotOnScreen(what+": the notice beside the read's answer", storedState...)
		r.esc() // the notice stands in for the tab until dismissed
		r.wantScreen(what+": the header after the notice is dismissed", headerLine)
		r.wantNotOnScreen(what+": the header after the notice is dismissed", "created at the first submit", "did not set")
		r.wantPhrase(what+": after the notice is dismissed", phraseNoSandbox)
	}

	t.Run("the conversation made, handled after the connection is remade", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
		r := newSandboxRigWith(t, eng)
		late := ask(t, r)
		eng.reply.Store(&inForceFix)
		r.reconnect()
		r.wantReads("no conversation open at the reconnect: no read")
		r.wantScreen("after the reconnect", "created at the first submit")

		r.update(late)
		opening := r.one("the opening's read, on the present connection")
		wantOpenedNotSet(t, r)
		r.wantReads("the opening's read, on the present connection", "conv-new")
		r.wantPhrase("before the opening's read is handled", phraseChecking)
		r.handle(opening) // with the notice still on screen
		wantNoticeBesideNoSandbox(t, r, "the opening's read")
		r.wantReads("the end: the opening's read and no other", "conv-new")
		r.wantSets("the end: no set")

		// Asked again, /sandbox off is of the present connection and sets
		// the conversation that was made.
		r.command("/sandbox off")
		r.wantScreen("asked again", "Take conversation conv-new out of the sandbox?")
		r.update(r.cmdReply("y", r.press("y")))
		r.wantSets("y on the present connection", setOf("conv-new", true))
		r.wantCreates("y on the present connection makes no conversation", 1)
	})

	t.Run("the conversation made, handled while the connection is being remade", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
		r := newSandboxRigWith(t, eng)
		late := ask(t, r)
		eng.reply.Store(&inForceFix)
		dial := r.app.reconnect()
		if r.app.cl != nil {
			t.Fatal("a connection is held while the reconnect is in progress")
		}

		r.update(late)
		wantOpenedNotSet(t, r)
		r.wantReads("no connection: the opening sends no read")
		r.update(finishConnect(t, r.app, dial))
		r.wantReads("the connection made reads the open conversation", "conv-new")
		r.wantScreen("the connection made, before its read is answered", created)
		r.handle(r.one("the connection made")) // with the notice still on screen
		wantNoticeBesideNoSandbox(t, r, "the connection's read")
		r.wantSets("the end: no set")
		r.wantCreates("the end", 1)
	})

	t.Run("the conversation made, another opened meanwhile", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
		r := newSandboxRigWith(t, eng)
		late := ask(t, r)
		r.reconnect()
		r.app.openConversation(sandboxConv, nil)
		r.last = r.run(r.app.readSandboxNow()) // the opening's read, as /switch sends it
		r.handle(r.one("the opening"))
		before := r.app.sandboxHeld()

		r.update(late)
		if r.app.conversationID != sandboxConv {
			t.Errorf("the late create's reply opened %q", r.app.conversationID)
		}
		r.wantScreen("the late create's reply", "conversation conv-new was created, but another conversation was opened meanwhile; it is not opened, and this request did not set its opt-out; /switch conv-new opens it")
		r.wantNotOnScreen("the late create's reply", "opt-out is not set", "no opt-out was set")
		r.wantHeld("the late create's reply changes nothing held", &openFix)
		if held := r.app.sandboxHeld(); held == nil || before == nil || *held != *before {
			t.Errorf("the snapshot changed: %+v, was %+v", held, before)
		}
		r.wantReads("no read of the late reply's own", sandboxConv)
		r.wantSets("no set")
	})

	t.Run("a refusal", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
		r := newSandboxRigWith(t, eng)
		old := r.app.cl
		r.reconnect()
		r.update(sandboxCreatedMsg{cl: old, err: &wire.Error{Code: wire.ErrorCodeStopping}})
		if r.app.conversationID != "" {
			t.Errorf("a refused create opened %q", r.app.conversationID)
		}
		r.wantScreen("the refusal", "/sandbox off: the conversation was not created: ", "stopping", "; this request set no opt-out")
		r.wantNotOnScreen("the refusal", "opt-out is not set", "no opt-out was set")
		r.wantReads("the refusal sends no read")
		r.wantSets("the refusal sends no set")
		r.wantCreates("the refusal sends no create", 0)
	})
}

// client.ErrNoReply is no reply of an earlier connection: none came. For a
// set, and for a create, the notice says the outcome is not known whichever
// of the reconnect and the error the TUI handles first. The notice names no
// state: what is held is what the present connection's read gave, no set
// and no read of the command's own is sent, and the words that would state
// an outcome ("is as it was", "did not set", "refused") are absent.
func TestSandboxNoReplyIsNotKnownInEitherOrder(t *testing.T) {
	on := true
	const (
		setLost     = "/sandbox off: conversation conv-1: the connection ended with no reply, so whether the opt-out was changed is not known"
		createdLost = "/sandbox off: conversation conv-1: the conversation was created, and the connection ended with no reply to the set, so whether this request set the opt-out is not known"
		createLost  = "/sandbox off: the connection ended with no reply to conversation_create, so whether a conversation was made is not known; this request set no opt-out"
	)
	cases := []struct {
		name   string
		msg    func(cl *client.Client) tea.Msg
		notice string
	}{
		{"a set", func(cl *client.Client) tea.Msg {
			return sandboxCmdMsg{cl: cl, word: sandboxOffWord, conv: sandboxConv, set: &on, err: client.ErrNoReply}
		}, setLost},
		{"the set after a create", func(cl *client.Client) tea.Msg {
			return sandboxCmdMsg{cl: cl, word: sandboxOffWord, conv: sandboxConv, set: &on, created: true, err: client.ErrNoReply}
		}, createdLost},
		{"a create", func(cl *client.Client) tea.Msg {
			return sandboxCreatedMsg{cl: cl, err: client.ErrNoReply}
		}, createLost},
	}
	absent := []string{"is as it was", "did not set the opt-out", "refused", "the opt-out is set", "the opt-out is removed"}
	for _, c := range cases {
		t.Run(c.name+", the reconnect handled first", func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
			r := newSandboxRig(t, eng)
			r.handle(r.one("the connection"))
			old := r.app.cl
			eng.reply.Store(&inForceFix)
			r.reconnect()
			r.handle(r.one("the reconnect"))
			r.wantPhrase("the reconnect's read", phraseNoSandbox)

			r.update(c.msg(old))
			r.wantScreen("the error after the reconnect", c.notice)
			r.wantNotOnScreen("the error after the reconnect", absent...)
			r.wantHeld("the error changes nothing held", &inForceFix)
			r.wantPhrase("the error changes nothing drawn of the state", phraseNoSandbox)
			r.wantReads("no read of the error's own", reads(2)...)
			r.wantSets("no set")
			r.wantCreates("no create", 0)
		})
		t.Run(c.name+", the error handled first", func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
			r := newSandboxRig(t, eng)
			r.handle(r.one("the connection"))

			r.update(c.msg(r.app.cl))
			r.wantScreen("the error before the reconnect", c.notice)
			r.wantNotOnScreen("the error before the reconnect", absent...)
			r.wantHeld("the error changes nothing held", &openFix)
			r.wantReads("no read of the error's own", reads(1)...)

			eng.reply.Store(&inForceFix)
			r.reconnect()
			r.handle(r.one("the reconnect"))
			r.wantHeld("the reconnect's read", &inForceFix)
			r.wantPhrase("the reconnect's read", phraseNoSandbox)
			r.wantNotOnScreen("after the reconnect", absent...)
			r.wantReads("the reconnect's read and no other", reads(2)...)
			r.wantSets("no set")
			r.wantCreates("no create", 0)
		})
	}
}

// A notice a command showed of the state leaves with the snapshot it
// describes: at a newer event, when the next read is answered the notice is
// not beside a status line that rests on another snapshot; and of two
// accepted replies in a row, at a width where the first fills the panel and
// the second fits the message line, the first is withdrawn when the second
// is taken.
func TestSandboxStateNoticeLeavesWithItsSnapshot(t *testing.T) {
	t.Run("a newer event", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.update(r.cmdReply("/sandbox", r.command("/sandbox")))
		const said = "/sandbox: conversation conv-1: the opt-out is stored, and the roster does not permit it"
		r.wantScreen("the reply", said)
		eng.reply.Store(&inForceFix)
		r.event(sandboxConv, 3, true)
		r.wantPhrase("the event", phraseChecking)
		r.wantNotOnScreen("the event dropped the snapshot", said)
		r.handle(r.one("the event"))
		r.wantPhrase("the event's read", phraseNoSandbox)
		r.wantNotOnScreen("the event's read", said, "does not permit it")
	})
	t.Run("two accepted replies", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		eng.reply.Store(&openFix)
		first := r.cmdReply("/sandbox", r.command("/sandbox")) // seq 1
		eng.reply.Store(&setFix)
		off := false
		second := r.cmdReply("/sandbox on", r.command("/sandbox on")) // seq 2
		long := "/sandbox: conversation conv-1: " + describeSandboxReply(nil, openFix)
		short := "/sandbox on: conversation conv-1: " + describeSandboxReply(&off, setFix)
		if len(short) >= len(long) {
			t.Fatalf("the fixtures do not differ in length: %d and %d", len(short), len(long))
		}
		width := (len(short) + len(long)) / 2
		r.app.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		r.update(first)
		if len(r.app.panel) != 1 || r.app.panel[0] != long || r.app.refusal != "/sandbox" {
			t.Fatalf("the first reply: panel %v, message %q; want the panel to hold the line", r.app.panel, r.app.refusal)
		}
		r.update(second)
		r.wantHeld("the second reply", &setFix)
		if len(r.app.panel) != 0 || r.app.refusal != short {
			t.Errorf("the second reply: panel %v, message %q; want no panel and the message line", r.app.panel, r.app.refusal)
		}
		r.wantNotOnScreen("the second reply", "does not permit it")
		r.wantScreen("the second reply", "the opt-out is removed")
	})
	// Two accepted replies whose snapshots are identical: an idempotent
	// /sandbox on of a conversation with no opt-out, then /sandbox alone,
	// both answered with the same five values, at a width that puts the
	// first notice in the panel and the second on the message line. The
	// first notice goes when the second is shown, and a newer event's read
	// then leaves no notice of either beside the status line it changes.
	t.Run("two accepted replies of the same snapshot", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		eng.reply.Store(&noneStoredFix)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.wantHeld("the opening", &noneStoredFix)
		off := false
		first := r.cmdReply("/sandbox on", r.command("/sandbox on")) // seq 0, a no-op
		second := r.cmdReply("/sandbox", r.command("/sandbox"))      // seq 0, the same values
		long := "/sandbox on: conversation conv-1: " + describeSandboxReply(&off, noneStoredFix)
		short := "/sandbox: conversation conv-1: " + describeSandboxReply(nil, noneStoredFix)
		if len(short) >= len(long) {
			t.Fatalf("the fixtures do not differ in length: %d and %d", len(short), len(long))
		}
		width := (len(short) + len(long)) / 2
		r.app.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		r.update(first)
		r.wantHeld("the first reply", &noneStoredFix)
		if len(r.app.panel) != 1 || r.app.panel[0] != long || r.app.refusal != "/sandbox" {
			t.Fatalf("the first reply: panel %v, message %q; want the panel to hold the line", r.app.panel, r.app.refusal)
		}
		r.wantScreen("the first reply", "the opt-out is removed")
		r.update(second)
		r.wantHeld("the second reply", &noneStoredFix)
		if len(r.app.panel) != 0 || r.app.refusal != short {
			t.Errorf("the second reply: panel %v, message %q; want no panel and the message line", r.app.panel, r.app.refusal)
		}
		r.wantNotOnScreen("the second reply", "the opt-out is removed")
		r.wantScreen("the second reply", "no opt-out is stored")
		// Another client sets the opt-out: the event drops the snapshot and
		// its read gives one of other values. Neither notice stays.
		eng.reply.Store(&inForceFix)
		r.event(sandboxConv, 3, true)
		r.wantPhrase("the event", phraseChecking)
		r.wantNotOnScreen("the event dropped the snapshot", "the opt-out is removed", "no opt-out is stored")
		r.handle(r.one("the event"))
		r.wantHeld("the event's read", &inForceFix)
		r.wantPhrase("the event's read", phraseNoSandbox)
		r.wantNotOnScreen("the event's read", "the opt-out is removed", "no opt-out is stored", "seq 0")
	})
	t.Run("the operator left the conversation", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.update(r.cmdReply("/sandbox", r.command("/sandbox")))
		r.wantScreen("the reply", "the opt-out is stored, and the roster does not permit it")
		r.app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/new")})
		r.app.Update(tea.KeyMsg{Type: tea.KeyEnter})
		r.wantNotOnScreen("/new", "does not permit it")
	})
}

// Deliverable 9: the command is in /help and in the README's command table.
func TestHelpAndReadmeListSandbox(t *testing.T) {
	help := ""
	for _, l := range commandHelp {
		if strings.HasPrefix(l, "/sandbox ") {
			help = l
		}
	}
	if !strings.Contains(help, "[on|off]") {
		t.Errorf("/help does not list /sandbox [on|off]: %q", help)
	}
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(raw)
	table := readme[strings.Index(readme, "### Commands"):]
	table = table[:strings.Index(table, "### Conversations")]
	row := ""
	for _, l := range strings.Split(table, "\n") {
		if strings.HasPrefix(l, "| `/sandbox") {
			row = l
		}
	}
	if !strings.Contains(row, "conversation_sandbox") || !strings.Contains(row, "`/sandbox off`") || !strings.Contains(row, "`/sandbox on`") {
		t.Errorf("the README's command table does not describe /sandbox: %q", row)
	}
}
