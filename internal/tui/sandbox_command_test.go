package tui

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// sets is the value of each set the engine received, in order.
func (e *sandboxEngine) sets() []bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []bool
	for _, a := range e.asks {
		if a.set != nil {
			out = append(out, *a.set)
		}
	}
	return out
}

// created is the conversation_create requests the engine received.
func (e *sandboxEngine) created() []wire.ConversationCreateRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.creates)
}

// said is what the message line and the panel show, on one line.
func (r *sandboxRig) said() string {
	return flat(r.app.refusal + " " + strings.Join(r.app.panel, " "))
}

// asked is the lines of the open question, on one line.
func (r *sandboxRig) asked() string {
	r.t.Helper()
	if r.app.question == nil {
		r.t.Fatalf("no question is open; message %q", r.said())
	}
	return flat(strings.Join(r.app.question.lines, " "))
}

// command types line and Enter, runs the commands that follow, and hands the
// App the replies of the requests of /sandbox, the ones of the reads they
// make included, until none is left.
func (r *sandboxRig) command(line string) {
	r.t.Helper()
	r.app.input.SetValue(line)
	r.update(tea.KeyMsg{Type: tea.KeyEnter})
	r.drain()
}

// press hands the App a key and drains the replies it brings.
func (r *sandboxRig) press(k string) {
	r.t.Helper()
	r.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	r.drain()
}

// drain handles the replies of the last message's requests, and of those each
// brings, in the order they were made.
func (r *sandboxRig) drain() {
	r.t.Helper()
	var pending []tea.Msg
	collect := func() {
		for _, m := range r.last {
			pending = append(pending, m)
		}
		for _, m := range r.others {
			switch m.(type) {
			case sandboxCmdMsg, sandboxCreatedMsg:
				pending = append(pending, m)
			}
		}
	}
	collect()
	for len(pending) > 0 {
		m := pending[0]
		pending = pending[1:]
		r.update(m)
		collect()
	}
}

func newNoConversationRig(t *testing.T, eng *sandboxEngine) *sandboxRig {
	t.Helper()
	r := newSandboxRigWith(t, eng)
	r.drain()
	return r
}

func sandboxStatus(servers []wire.MCPServerStatus, rosterNone bool) *wire.StatusReply {
	// No preset grants exec in either case: the setting is read from the
	// servers' own lines, as the engine's status carries it.
	st := &wire.StatusReply{MCPServers: slices.Clone(servers), Exec: &wire.ExecStatus{OffReason: "not_granted"}}
	if rosterNone {
		for i := range st.MCPServers {
			st.MCPServers[i].UnconfinedLine = "unconfined"
		}
	}
	return st
}

// Line 26: an engine without the feature: the TUI answers /sandbox, in each
// form, with the notice and sends nothing.
func TestSandboxCommandWithoutFeatureSendsNothing(t *testing.T) {
	for _, line := range []string{"/sandbox", "/sandbox on", "/sandbox off"} {
		eng := newSandboxEngine(t, wire.FeatureForks)
		r := newSandboxRig(t, eng)
		r.command(line)
		if r.app.question != nil {
			t.Errorf("%s: asked a question", line)
		}
		if got := r.said(); !strings.Contains(got, "does not support") {
			t.Errorf("%s: said %q", line, got)
		}
		if len(eng.asks) != 0 || len(eng.created()) != 0 {
			t.Errorf("%s: sent %v, %v", line, eng.asks, eng.created())
		}
	}
}

// Anything else after the command word is refused with a notice and sends
// nothing.
func TestSandboxCommandRefusesOtherWords(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newSandboxRig(t, eng)
	r.drain()
	for _, line := range []string{"/sandbox maybe", "/sandbox off now", "/sandbox on off", "/sandbox ON", "/sandbox --help"} {
		r.command(line)
		if got := r.said(); !strings.Contains(got, "usage: /sandbox") {
			t.Errorf("%s: said %q", line, got)
		}
		if r.app.question != nil {
			t.Errorf("%s: asked a question", line)
		}
	}
	r.wantReads("only the connection's", sandboxConv)
	if got := eng.sets(); len(got) != 0 {
		t.Errorf("sets sent: %v", got)
	}
}

// Line 25: /sandbox alone sends a read at once, after a refused read left the
// TUI holding none, and the status line then shows what its reply gives; what
// is shown of the state is that reply's.
func TestSandboxAloneReadsAtOnceAfterRefusedRead(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.refuse.Store(true)
	r := newSandboxRig(t, eng)
	r.drain()
	r.wantHeld("the connection's read was refused", nil)
	r.wantPhrase("refused", phraseChecking)

	eng.refuse.Store(false)
	r.command("/sandbox")
	r.wantReads("one more read", sandboxConv, sandboxConv)
	r.wantHeld("the read of /sandbox", &openFix)
	r.wantPhrase("answered", phraseNotPermitted)
	got := r.said()
	for _, want := range []string{"opt-out stored", "recorded required", "does not permit"} {
		if !strings.Contains(got, want) {
			t.Errorf("the notice %q lacks %q", got, want)
		}
	}
	if len(eng.sets()) != 0 {
		t.Errorf("a set was sent: %v", eng.sets())
	}

	// A refusal of the read is a notice with its reason and changes nothing held.
	eng.refuse.Store(true)
	r.command("/sandbox")
	if !strings.Contains(r.said(), "busy") {
		t.Errorf("the refusal is not shown: %q", r.said())
	}
	r.wantHeld("after a refused /sandbox", &openFix)
}

// Line 25: /sandbox off sends nothing without y; with n it sends nothing; on
// y it sends opt_out true and takes the reply as the snapshot.
func TestSandboxOffAsksFirst(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.reply.Store(&plainFix)
	r := newSandboxRig(t, eng)
	r.drain()

	r.command("/sandbox off")
	q := r.asked()
	if len(eng.sets()) != 0 {
		t.Fatalf("a set was sent before the answer: %v", eng.sets())
	}
	for _, want := range []string{
		"filesystem and network confinement are unenforced",
		"any program of yours",
		"other conversations",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("the question lacks %q: %q", want, q)
		}
	}
	if strings.Contains(q, "shared server") {
		t.Errorf("the question speaks of a run-instance server the roster does not have: %q", q)
	}

	r.press("n")
	if got := eng.sets(); len(got) != 0 {
		t.Fatalf("n sent %v", got)
	}
	r.command("/sandbox off")
	r.update(tea.KeyMsg{Type: tea.KeyEsc})
	if got := eng.sets(); len(got) != 0 {
		t.Fatalf("Esc sent %v", got)
	}

	forced := at(inForceFix, 10)
	eng.reply.Store(&forced)
	r.command("/sandbox off")
	r.press("y")
	if got := eng.sets(); !slices.Equal(got, []bool{true}) {
		t.Fatalf("sets after y: %v", got)
	}
	r.wantHeld("the set's reply", &forced)
	r.wantPhrase("the set's reply", phraseNoSandbox)
	if got := r.said(); !strings.Contains(got, "recorded none") {
		t.Errorf("the notice: %q", got)
	}
	r.wantReads("a set's reply sends no read", sandboxConv)
}

// Line 25: /sandbox on sends at once, with no question, opt_out false.
func TestSandboxOnSendsAtOnce(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.drain()
	eng.reply.Store(&setFix)
	r.command("/sandbox on")
	if r.app.question != nil {
		t.Fatalf("a question was asked")
	}
	if got := eng.sets(); !slices.Equal(got, []bool{false}) {
		t.Fatalf("sets: %v", got)
	}
	r.wantHeld("the set's reply", &setFix)
	r.wantPhrase("the opt-out removed", "")
}

// Line 25: /sandbox off under a roster with sandbox = "none" and a
// run-instance server says that server is unconfined already; under "required"
// that it runs confined; with no such server it says nothing of one. The
// words are the same while the status line carries sandbox: checking.
func TestSandboxOffQuestionSaysWhatTheRunInstanceRunsAs(t *testing.T) {
	run := []wire.MCPServerStatus{{Name: "shared-db", Transport: "local", Instance: "run"}, {Name: "per-turn", Transport: "local", Instance: "turn"}}
	for _, c := range []struct {
		name       string
		status     *wire.StatusReply
		checking   bool
		want, deny []string
	}{
		{"none", sandboxStatus(run, true), false, []string{"shared-db", "unconfined already", `sandbox = "none"`}, []string{"per-turn", "runs confined"}},
		{"none, checking", sandboxStatus(run, true), true, []string{"shared-db", "unconfined already"}, []string{"runs confined"}},
		{"required", sandboxStatus(run, false), false, []string{"shared-db", "runs confined", `sandbox = "required"`}, []string{"per-turn", "unconfined already"}},
		{"required, checking", sandboxStatus(run, false), true, []string{"shared-db", "runs confined"}, []string{"unconfined already"}},
		{"no run server", sandboxStatus([]wire.MCPServerStatus{{Name: "per-turn", Instance: "turn"}}, true), false, nil, []string{"per-turn", "shared server", "unconfined already"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.status.Store(c.status)
			eng.refuse.Store(c.checking)
			r := newSandboxRig(t, eng)
			r.drain()
			if c.checking {
				r.wantPhrase("no snapshot", phraseChecking)
			}
			r.command("/sandbox off")
			q := r.asked()
			for _, w := range c.want {
				if !strings.Contains(q, w) {
					t.Errorf("the question lacks %q: %q", w, q)
				}
			}
			for _, w := range c.deny {
				if strings.Contains(q, w) {
					t.Errorf("the question has %q: %q", w, q)
				}
			}
		})
	}
}

// A refusal of a set is shown as a notice with its reason, the turn named for
// busy; it gives no snapshot, changes nothing held, and sends no read.
func TestSandboxSetRefusalsAreShownWithTheirReason(t *testing.T) {
	turn := "t-open"
	for _, c := range []struct {
		code, want string
		turn       *string
	}{
		{wire.ErrorCodeSandboxOptOutNotPermitted, "sandbox_opt_out_not_permitted", nil},
		{wire.ErrorCodeBusy, "turn_id=t-open", &turn},
		{wire.ErrorCodeStopping, "stopping", nil},
		{wire.ErrorCodeNotFound, "not_found", nil},
	} {
		t.Run(c.code, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			r := newSandboxRig(t, eng)
			r.drain()
			eng.setError.Store(&wire.Error{Code: c.code, TurnID: c.turn})
			r.command("/sandbox on")
			if got := r.said(); !strings.Contains(got, c.want) {
				t.Errorf("said %q, want %q", got, c.want)
			}
			r.command("/sandbox off")
			r.press("y")
			if got := r.said(); !strings.Contains(got, c.want) {
				t.Errorf("said %q, want %q", got, c.want)
			}
			r.wantHeld("a refusal changes nothing", &openFix)
			r.wantReads("a refusal sends no read", sandboxConv)
			if got := eng.sets(); !slices.Equal(got, []bool{false, true}) {
				t.Errorf("sets: %v", got)
			}
		})
	}
}

// Line 25: /sandbox on sent while the opening read is unanswered ends, in each
// of the six orders of the read's reply, the set's reply and the event the set
// made, with the set's values held and shown.
func TestSandboxOnWhileOpeningReadUnansweredEveryOrder(t *testing.T) {
	steps := []string{"the read's reply", "the set's reply", "the event"}
	for _, order := range permutations(len(steps)) {
		t.Run(orderName(steps, order), func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature) // the opening's read is answered openFix
			r := newSandboxRig(t, eng)
			readReply := r.one("the opening")
			eng.reply.Store(&setFix)
			r.app.input.SetValue("/sandbox on")
			r.update(tea.KeyMsg{Type: tea.KeyEnter})
			var setReply tea.Msg
			for _, m := range r.others {
				if _, ok := m.(sandboxCmdMsg); ok {
					setReply = m
				}
			}
			if setReply == nil {
				t.Fatal("no set was sent")
			}
			for _, i := range order {
				switch i {
				case 0:
					r.update(readReply)
				case 1:
					r.update(setReply)
				case 2:
					r.event(sandboxConv, setFix.Seq, false)
				}
				r.drain()
			}
			r.wantHeld("the end", &setFix)
			r.wantPhrase("the end", "")
			if got := eng.sets(); !slices.Equal(got, []bool{false}) {
				t.Errorf("sets: %v", got)
			}
			if got := r.said(); !strings.Contains(got, "recorded none") || strings.Contains(got, "does not permit the opt-out") {
				t.Errorf("what is shown is not the set's values: %q", got)
			}
		})
	}
}

// Deliverable 6: with no conversation open, /sandbox and /sandbox on say there
// is none and send nothing; /sandbox off without the feature forks says a
// conversation must have a turn first, asks nothing and sends nothing.
func TestSandboxWithNoConversation(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newNoConversationRig(t, eng)
	for _, line := range []string{"/sandbox", "/sandbox on"} {
		r.command(line)
		if got := r.said(); !strings.Contains(got, "no conversation") {
			t.Errorf("%s: said %q", line, got)
		}
	}
	r.command("/sandbox off")
	if got := r.said(); !strings.Contains(got, "must have a turn first") {
		t.Errorf("/sandbox off: said %q", got)
	}
	if r.app.question != nil {
		t.Error("a question was asked")
	}
	if len(eng.asks) != 0 || len(eng.created()) != 0 {
		t.Errorf("sent %v %v", eng.asks, eng.created())
	}
	r.wantPhrase("no conversation", "")
}

// Line 25 and the counts carried from review: with no conversation open and
// the feature forks, /sandbox off, after y, makes the conversation with the
// workspace the next submit would carry, opens it with no turn, reads it and
// sets it: one create, one read, one set. It does the same after /new.
func TestSandboxOffCreatesThenSets(t *testing.T) {
	for _, afterNew := range []bool{false, true} {
		name := "at start"
		if afterNew {
			name = "after /new"
		}
		t.Run(name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
			eng.reply.Store(&inForceFix)
			var r *sandboxRig
			if afterNew {
				r = newSandboxRig(t, eng)
				r.drain()
				r.command("/new")
				if r.app.conversationID != "" {
					t.Fatalf("/new left %q open", r.app.conversationID)
				}
			} else {
				r = newNoConversationRig(t, eng)
			}
			before := len(eng.reads())
			r.command("/sandbox off")
			if len(eng.created()) != 0 || len(eng.sets()) != 0 {
				t.Fatalf("something was sent before y")
			}
			if q := r.asked(); !strings.Contains(q, "no conversation yet") {
				t.Errorf("the question does not say a conversation is made: %q", q)
			}
			r.press("y")
			created := eng.created()
			if len(created) != 1 || created[0].Workspace == nil || *created[0].Workspace != r.app.workDir || created[0].CreationID == "" || created[0].FromTurn != nil {
				t.Fatalf("creates: %+v (workspace %q)", created, r.app.workDir)
			}
			if r.app.conversationID != "conv-new" || r.app.convTurns != 0 {
				t.Errorf("open conversation %q with %d turns", r.app.conversationID, r.app.convTurns)
			}
			if got := eng.reads()[before:]; !slices.Equal(got, []string{"conv-new"}) {
				t.Errorf("reads of the opening: %v", got)
			}
			if got := eng.sets(); !slices.Equal(got, []bool{true}) {
				t.Errorf("sets: %v", got)
			}
			r.wantHeld("the end", &inForceFix)
			r.wantPhrase("the end", phraseNoSandbox)
		})
	}
}

// Line 25: a refusal of the second request leaves the conversation, says this
// request did not set the opt-out, with the reason, and neither that the
// conversation has none nor that it is sandboxed; then one more read is sent,
// whose answer is what the status line shows. Counts: one create, the
// opening's read, one set, one more read.
func TestSandboxOffCreateThenSetRefused(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	eng.setError.Store(&wire.Error{Code: wire.ErrorCodeSandboxOptOutNotPermitted})
	eng.reply.Store(&plainFix)
	r := newNoConversationRig(t, eng)
	r.command("/sandbox off")
	r.press("y")
	if r.app.conversationID != "conv-new" {
		t.Fatalf("the conversation is not open: %q", r.app.conversationID)
	}
	if n := len(eng.created()); n != 1 {
		t.Errorf("creates: %d", n)
	}
	if got := eng.reads(); !slices.Equal(got, []string{"conv-new", "conv-new"}) {
		t.Errorf("reads: %v", got)
	}
	if got := eng.sets(); !slices.Equal(got, []bool{true}) {
		t.Errorf("sets: %v", got)
	}
	said := r.said()
	for _, want := range []string{"did not set the opt-out", "sandbox_opt_out_not_permitted"} {
		if !strings.Contains(said, want) {
			t.Errorf("the notice %q lacks %q", said, want)
		}
	}
	for _, deny := range []string{"no opt-out", "sandboxed", "has none"} {
		if strings.Contains(said, deny) {
			t.Errorf("the notice %q says %q", said, deny)
		}
	}
	r.wantHeld("the extra read's reply", &plainFix)
	r.wantPhrase("the extra read's reply", "")
}

// Line 25: where another client set the opt-out and submitted a turn between
// the two requests, the TUI's set is refused busy, its notice does not say the
// conversation has no opt-out, and the status line carries no sandbox.
func TestSandboxOffCreateThenSetRefusedBusyAfterAnotherClient(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	eng.reply.Store(&plainFix)
	r := newNoConversationRig(t, eng)
	r.command("/sandbox off")
	r.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	var made tea.Msg
	for _, m := range r.others {
		if _, ok := m.(sandboxCreatedMsg); ok {
			made = m
		}
	}
	if made == nil {
		t.Fatal("no conversation was made")
	}
	if n := len(eng.created()); n != 1 || len(eng.sets()) != 0 {
		t.Fatalf("after the create: %d creates, sets %v", n, eng.sets())
	}
	// Between the two requests another client sets the opt-out and submits a
	// turn: the engine now answers a set busy and a read with the opt-out in
	// force.
	turn := "t-other"
	eng.setError.Store(&wire.Error{Code: wire.ErrorCodeBusy, Detail: ptr("turn"), TurnID: &turn})
	eng.reply.Store(&inForceFix)
	eng.answerTurn(turn, wire.TurnReply{State: "author_dispatched", Preset: "review", Sandbox: "none"})
	r.update(made)
	r.drain()
	if got := eng.reads(); !slices.Equal(got, []string{"conv-new", "conv-new"}) {
		t.Errorf("reads: %v", got)
	}
	if got := eng.sets(); !slices.Equal(got, []bool{true}) {
		t.Errorf("sets: %v", got)
	}
	screen := r.screen()
	if !strings.Contains(screen, "busy") || !strings.Contains(screen, "t-other") || !strings.Contains(screen, "did not set the opt-out") {
		t.Errorf("the screen: %q", screen)
	}
	for _, deny := range []string{"no opt-out", "has none", "sandboxed"} {
		if strings.Contains(r.said(), deny) {
			t.Errorf("the notice %q says %q", r.said(), deny)
		}
	}
	// The other client's turn is open in the conversation.
	r.turnSubmitted(turn, "conv-new", 100)
	r.readRecords()
	r.wantPhrase("the other client's turn is open, recorded none", phraseNoSandbox)
	r.wantHeld("the extra read", &inForceFix)
}

// Deliverable 5: where the TUI is no longer on the opening that asked when the
// conversation is made, the conversation is not opened and no set is sent.
func TestSandboxOffCreateAfterTheOpeningChangedSetsNothing(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newNoConversationRig(t, eng)
	r.command("/sandbox off")
	r.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	var made tea.Msg
	for _, m := range r.others {
		if _, ok := m.(sandboxCreatedMsg); ok {
			made = m
		}
	}
	if made == nil {
		t.Fatal("no conversation was made")
	}
	// Another conversation is opened before the create's reply is handled.
	r.app.openConversation("conv-2", nil)
	r.update(made)
	r.drain()
	if r.app.conversationID != "conv-2" {
		t.Errorf("the open conversation is %q", r.app.conversationID)
	}
	if got := eng.sets(); len(got) != 0 {
		t.Errorf("sets: %v", got)
	}
	if got := r.said(); !strings.Contains(got, "conv-new") || !strings.Contains(got, "not set") {
		t.Errorf("the notice: %q", got)
	}
}

// Deliverable 8: the conversation list marks a stored opt-out, as it marks a
// hidden conversation, and says nothing of whether it is in force.
func TestConversationListMarksStoredOptOut(t *testing.T) {
	a := &App{}
	plain := a.conversationRow(wire.ConversationSummary{ID: "c1234567890"})
	marked := a.conversationRow(wire.ConversationSummary{ID: "c1234567890", SandboxOptOut: true})
	if strings.Contains(plain, "sandbox") {
		t.Errorf("an unmarked row: %q", plain)
	}
	if !strings.HasSuffix(marked, "[sandbox opt-out]") || strings.Contains(marked, "force") {
		t.Errorf("the marked row: %q", marked)
	}
}

// Deliverable 9: /help and the README's table list /sandbox.
func TestSandboxInHelpAndReadme(t *testing.T) {
	helped := slices.ContainsFunc(commandHelp, func(l string) bool { return strings.HasPrefix(l, "/sandbox ") })
	if !helped {
		t.Error("/help does not list /sandbox")
	}
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "| `/sandbox [on\\|off]` |") {
		t.Error("the README's table does not list /sandbox")
	}
}

// Line 25: a read that is refused leaves sandbox: checking, and a set of the
// operator's whose reply is a snapshot ends it, through /sandbox on and
// through /sandbox off with its y.
func TestSandboxSetEndsCheckingAfterRefusedRead(t *testing.T) {
	for _, c := range []struct {
		name  string
		line  string
		y     bool
		reply wire.ConversationSandboxReply
		want  string
	}{
		{"on", "/sandbox on", false, setFix, ""},
		{"off", "/sandbox off", true, inForceFix, phraseNoSandbox},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			eng.refuse.Store(true)
			r := newSandboxRig(t, eng)
			r.drain()
			r.wantHeld("the read was refused", nil)
			r.wantPhrase("refused", phraseChecking)
			eng.refuse.Store(false)
			eng.reply.Store(&c.reply)
			r.command(c.line)
			if c.y {
				r.press("y")
			}
			r.wantHeld("the set's reply", &c.reply)
			r.wantPhrase("the set's reply", c.want)
		})
	}
}

// What is shown on the screen: the confirmation's prompt and warnings, and
// the notice of a set, as View draws them.
func TestSandboxOffShowsTheQuestionAndNoticeOnScreen(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	eng.status.Store(sandboxStatus([]wire.MCPServerStatus{{Name: "shared-db", Transport: "local", Instance: "run"}}, true))
	r := newSandboxRig(t, eng)
	r.drain()
	r.command("/sandbox off")
	screen := r.screen()
	for _, want := range []string{
		"filesystem and network confinement are unenforced",
		"any program of yours",
		"shared-db",
		"unconfined already",
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("the screen lacks %q: %q", want, screen)
		}
	}
	forced := at(inForceFix, 10)
	eng.reply.Store(&forced)
	r.press("y")
	screen = r.screen()
	if !strings.Contains(screen, "opt-out stored") || !strings.Contains(screen, "recorded none") {
		t.Errorf("the screen lacks the notice: %q", screen)
	}
}

// v26 section 7: a command's reply that the rule of seq does not take is not
// described as the state; the screen shows no state at odds with the status
// line.
func TestSandboxStaleCommandReplyIsNotShownAsTheState(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.drain()
	// /sandbox on is sent, and its reply is held back.
	eng.reply.Store(&setFix)
	r.app.input.SetValue("/sandbox on")
	r.update(tea.KeyMsg{Type: tea.KeyEnter})
	var stale tea.Msg
	for _, m := range r.others {
		if _, ok := m.(sandboxCmdMsg); ok {
			stale = m
		}
	}
	if stale == nil {
		t.Fatal("no set was sent")
	}
	// A newer event is handled first; its read answers the newer state.
	newer := at(inForceFix, 5)
	eng.reply.Store(&newer)
	r.event(sandboxConv, 5, true)
	r.drain()
	r.wantHeld("the newer state", &newer)
	r.update(stale)
	r.drain()
	r.wantHeld("after the stale reply", &newer)
	r.wantPhrase("after the stale reply", phraseNoSandbox)
	screen := r.screen()
	if !strings.Contains(screen, "superseded") {
		t.Errorf("the screen does not say the reply was superseded: %q", screen)
	}
	if strings.Contains(screen, "no opt-out stored") {
		t.Errorf("the screen describes the stale reply as the state: %q", screen)
	}
}

// unansweredSet handles the replies the last message's requests brought, the
// set of /sandbox excepted, which it hands the App as a set with no reply of
// its own (err), and then drains what follows.
func (r *sandboxRig) unansweredSet(err error) {
	r.t.Helper()
	reads, others := r.last, r.others
	var set *sandboxCmdMsg
	for _, m := range others {
		if c, ok := m.(sandboxCmdMsg); ok && c.kind == sandboxSet {
			set = &c
		}
	}
	if set == nil {
		r.t.Fatal("no set was sent")
	}
	for _, m := range reads {
		r.update(m)
	}
	set.reply, set.err = wire.ConversationSandboxReply{}, err
	r.update(*set)
	r.drain()
}

// lostReply is the error of a request whose connection ended with no reply.
var lostReply = errors.Join(client.ErrNoReply, errors.New("the connection ended"))

// v26 section 3: a set that gets no reply may or may not have been stored. The
// notice says it is not known, and says neither that the opt-out is as it was
// nor what it is; nothing held changes and no read is sent for it. The read of
// the connection made next is what the status line then shows.
func TestSandboxUnansweredSetIsNotKnown(t *testing.T) {
	for _, c := range []struct {
		name, line string
		y          bool
		stored     wire.ConversationSandboxReply
	}{
		{"on", "/sandbox on", false, setFix},
		{"off", "/sandbox off", true, inForceFix},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature)
			before := at(plainFix, 1)
			eng.reply.Store(&before)
			r := newSandboxRig(t, eng)
			r.drain()
			r.wantHeld("the opening", &before)
			// The engine stores the set; its reply is lost.
			eng.reply.Store(&c.stored)
			r.app.input.SetValue(c.line)
			r.update(tea.KeyMsg{Type: tea.KeyEnter})
			if c.y {
				r.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
			}
			reads := len(eng.reads())
			r.unansweredSet(lostReply)
			screen := r.screen()
			if !strings.Contains(screen, "not known") {
				t.Errorf("the screen does not say the outcome is not known: %q", screen)
			}
			for _, deny := range []string{"as it was", "opt-out stored", "did not set"} {
				if strings.Contains(r.said(), deny) {
					t.Errorf("the notice %q says %q", r.said(), deny)
				}
			}
			if got := len(eng.reads()); got != reads {
				t.Errorf("reads sent for the lost reply: %d", got-reads)
			}
			r.wantHeld("the lost reply", &before)
			r.reconnect()
			r.drain()
			r.wantHeld("the read after the reconnect", &c.stored)
		})
	}
}

// The same in the create-then-set path: the conversation exists, the notice
// says it is not known whether this request set the opt-out, and not that it
// did not; no read beyond the opening's is sent for it.
func TestSandboxOffCreateThenSetUnanswered(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	eng.reply.Store(&inForceFix)
	r := newNoConversationRig(t, eng)
	r.command("/sandbox off")
	r.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	var made tea.Msg
	for _, m := range r.others {
		if _, ok := m.(sandboxCreatedMsg); ok {
			made = m
		}
	}
	if made == nil {
		t.Fatal("no conversation was made")
	}
	r.update(made)
	r.unansweredSet(lostReply)
	if r.app.conversationID != "conv-new" {
		t.Fatalf("the conversation is not open: %q", r.app.conversationID)
	}
	if got := eng.reads(); !slices.Equal(got, []string{"conv-new"}) {
		t.Errorf("reads: %v", got)
	}
	if got := eng.sets(); !slices.Equal(got, []bool{true}) {
		t.Errorf("sets: %v", got)
	}
	screen := r.screen()
	if !strings.Contains(screen, "was made") || !strings.Contains(screen, "not known") {
		t.Errorf("the screen: %q", screen)
	}
	if strings.Contains(r.said(), "did not set") {
		t.Errorf("the notice %q says the request did not set the opt-out", r.said())
	}
}

// A create with no reply may or may not have made a conversation: nothing is
// opened, no set is sent, and the notice says it is not known.
func TestSandboxOffCreateUnanswered(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
	r := newNoConversationRig(t, eng)
	r.command("/sandbox off")
	r.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	r.update(sandboxCreatedMsg{cl: r.app.cl, opening: r.app.opening, err: lostReply})
	r.drain()
	if r.app.conversationID != "" {
		t.Errorf("a conversation was opened: %q", r.app.conversationID)
	}
	if got := eng.sets(); len(got) != 0 {
		t.Errorf("sets: %v", got)
	}
	if screen := r.screen(); !strings.Contains(screen, "whether a conversation was made is not known") {
		t.Errorf("the screen: %q", screen)
	}
}

// A set given up before it was sent stored nothing, and says so.
func TestSandboxSetNeverSent(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature)
	r := newSandboxRig(t, eng)
	r.drain()
	r.app.input.SetValue("/sandbox on")
	r.update(tea.KeyMsg{Type: tea.KeyEnter})
	r.unansweredSet(errors.Join(client.ErrNeverSent, context.Canceled))
	if got := r.said(); !strings.Contains(got, "was not sent") || strings.Contains(got, "not known") {
		t.Errorf("the notice: %q", got)
	}
}

// v26 section 7: a command's reply that the rule of seq takes but whose
// conversation is no longer open is not called superseded. The notice says
// what the request came to, of that conversation, and that it is not open;
// the screen of the conversation open now shows no state of it.
func TestSandboxReplyAfterSwitchingAwayIsNotSuperseded(t *testing.T) {
	for _, c := range []struct {
		line string
		want string
	}{
		{"/sandbox on", "/sandbox on: conversation conv-1: no opt-out stored"},
		{"/sandbox", "/sandbox: conversation conv-1: no opt-out stored"},
	} {
		t.Run(c.line, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
			r := newSandboxRig(t, eng)
			r.drain()
			// The request is sent, and its reply is held back.
			eng.reply.Store(&setFix)
			r.app.input.SetValue(c.line)
			r.update(tea.KeyMsg{Type: tea.KeyEnter})
			var held tea.Msg
			for _, m := range r.others {
				if _, ok := m.(sandboxCmdMsg); ok {
					held = m
				}
			}
			if held == nil {
				t.Fatal("no request was sent")
			}
			r.command("/new")
			if r.app.conversationID != "" {
				t.Fatalf("/new left %q open", r.app.conversationID)
			}
			r.update(held)
			r.drain()
			screen := r.screen()
			if strings.Contains(screen, "superseded") {
				t.Errorf("the screen says the reply was superseded: %q", screen)
			}
			if !strings.Contains(screen, c.want) || !strings.Contains(screen, "that conversation is not open now") {
				t.Errorf("the screen does not say what the request came to: %q", screen)
			}
			if r.app.sandbox != nil {
				t.Errorf("a snapshot is held with no conversation open: %+v", r.app.sandbox)
			}
			r.wantPhrase("no conversation open", "")
		})
	}
}

// Deliverable 6: the notice of /sandbox and /sandbox on with no conversation
// open names /sandbox off as a way to make one only where the engine has the
// feature forks; on the screen, for both combinations of features.
func TestSandboxNoConversationNoticeFollowsTheFeatures(t *testing.T) {
	for _, forks := range []bool{false, true} {
		features := []string{sandboxFeature}
		if forks {
			features = append(features, wire.FeatureForks)
		}
		for _, line := range []string{"/sandbox", "/sandbox on"} {
			eng := newSandboxEngine(t, features...)
			r := newNoConversationRig(t, eng)
			r.command(line)
			screen := r.screen()
			if !strings.Contains(screen, "there is no conversation") || !strings.Contains(screen, "nothing sent") {
				t.Errorf("forks=%v %s: the screen lacks the notice: %q", forks, line, screen)
			}
			if got := strings.Contains(screen, "/sandbox off makes one"); got != forks {
				t.Errorf("forks=%v %s: the screen offers /sandbox off: %v: %q", forks, line, got, screen)
			}
			if !strings.Contains(screen, "a submit") {
				t.Errorf("forks=%v %s: the screen does not say a submit makes one: %q", forks, line, screen)
			}
			if len(eng.asks) != 0 || len(eng.created()) != 0 {
				t.Errorf("forks=%v %s: sent %v %v", forks, line, eng.asks, eng.created())
			}
		}
	}
}

// holdCommand types line and Enter and returns the reply of the /sandbox
// request it sent, not yet handled.
func (r *sandboxRig) holdCommand(line string) tea.Msg {
	r.t.Helper()
	r.app.input.SetValue(line)
	r.update(tea.KeyMsg{Type: tea.KeyEnter})
	for _, m := range r.others {
		if _, ok := m.(sandboxCmdMsg); ok {
			return m
		}
	}
	r.t.Fatalf("%s sent no request", line)
	return nil
}

// A superseded reply's notice says only what the TUI knows of the newer state,
// on the screen: with the conversation no longer open, and with the newer
// state not read (its read refused, the status line at sandbox: checking), it
// does not say the status line shows the present state.
func TestSandboxSupersededNoticeFollowsWhatIsKnown(t *testing.T) {
	t.Run("not open", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
		r := newSandboxRig(t, eng)
		r.drain()
		eng.reply.Store(&setFix)
		stale := r.holdCommand("/sandbox on")
		newer := at(inForceFix, 5)
		eng.reply.Store(&newer)
		r.event(sandboxConv, 5, true)
		r.drain()
		r.command("/new")
		r.update(stale)
		r.drain()
		screen := r.screen()
		if !strings.Contains(screen, "superseded") || !strings.Contains(screen, "that conversation is not open now") {
			t.Errorf("the screen does not say the reply was superseded of a conversation not open: %q", screen)
		}
		if strings.Contains(screen, "status line") || strings.Contains(screen, "no opt-out stored") {
			t.Errorf("the screen describes a state it does not show: %q", screen)
		}
		r.wantPhrase("no conversation open", "")
	})
	t.Run("not read", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.drain()
		eng.reply.Store(&setFix)
		stale := r.holdCommand("/sandbox on")
		eng.refuse.Store(true)
		r.event(sandboxConv, 5, true)
		r.drain()
		r.wantHeld("the newer state's read was refused", nil)
		r.update(stale)
		r.drain()
		r.wantHeld("after the stale reply", nil)
		r.wantPhrase("after the stale reply", phraseChecking)
		screen := r.screen()
		if !strings.Contains(screen, "superseded") || !strings.Contains(screen, "the newer state has not been read yet") {
			t.Errorf("the screen does not say the newer state is not read: %q", screen)
		}
		if strings.Contains(screen, "status line") || strings.Contains(screen, "no opt-out stored") {
			t.Errorf("the screen describes a state it does not show: %q", screen)
		}
	})
	t.Run("held", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.drain()
		eng.reply.Store(&setFix)
		stale := r.holdCommand("/sandbox on")
		newer := at(inForceFix, 5)
		eng.reply.Store(&newer)
		r.event(sandboxConv, 5, true)
		r.drain()
		r.update(stale)
		r.drain()
		r.wantHeld("after the stale reply", &newer)
		r.wantPhrase("after the stale reply", phraseNoSandbox)
		screen := r.screen()
		if !strings.Contains(screen, "superseded") || !strings.Contains(screen, "the state held now: conversation conv-1: opt-out stored; the next turn would be recorded none") {
			t.Errorf("the screen does not describe the state held: %q", screen)
		}
	})
}

// v26 section 7: what is drawn of the state rests on the snapshot held. A
// /sandbox notice of the state stands while the snapshot it describes is
// held, and leaves the screen once it is not: a newer state read, a newer
// state whose read is refused, and another conversation opened.
func TestSandboxStateNoticeLeavesWithItsSnapshot(t *testing.T) {
	const old = "conversation conv-1: no opt-out stored; the next turn would be recorded required"
	for _, c := range []struct {
		name   string
		then   func(r *sandboxRig, eng *sandboxEngine)
		phrase string
	}{
		{"newer state read", func(r *sandboxRig, eng *sandboxEngine) {
			newer := at(inForceFix, 5)
			eng.reply.Store(&newer)
			r.event(sandboxConv, 5, true)
			r.drain()
		}, phraseNoSandbox},
		{"newer state not read", func(r *sandboxRig, eng *sandboxEngine) {
			eng.refuse.Store(true)
			r.event(sandboxConv, 5, true)
			r.drain()
		}, phraseChecking},
		{"another conversation", func(r *sandboxRig, _ *sandboxEngine) {
			r.command("/new")
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature, wire.FeatureForks)
			first := at(plainFix, 1)
			eng.reply.Store(&first)
			r := newSandboxRig(t, eng)
			r.drain()
			r.command("/sandbox")
			if screen := r.screen(); !strings.Contains(screen, old) {
				t.Fatalf("the screen lacks the reply's notice: %q", screen)
			}
			// An event no newer than the snapshot is no moment: the notice stays.
			r.event(sandboxConv, 1, false)
			r.drain()
			if screen := r.screen(); !strings.Contains(screen, old) {
				t.Fatalf("an event of the same state took the notice away: %q", screen)
			}
			c.then(r, eng)
			r.wantPhrase(c.name, c.phrase)
			if screen := r.screen(); strings.Contains(screen, old) {
				t.Errorf("the notice of the old snapshot is still on the screen: %q", screen)
			}
		})
	}
}
