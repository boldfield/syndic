package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// resize gives the App another terminal size; the replies of the last
// message's reads stay to be handled.
func (r *sandboxRig) resize(w, h int) {
	last := r.last
	r.update(tea.WindowSizeMsg{Width: w, Height: h})
	r.last = last
}

// esc presses Esc.
func (r *sandboxRig) esc() { r.update(tea.KeyMsg{Type: tea.KeyEsc}) }

// Deliverable 4: the notice of the present state is shown when a snapshot
// arrives that gives a stored opt-out the roster no longer permits, once for
// a conversation while it stays open: not again at a submit, not again after
// a reconnect for the same opening, and once more for another conversation
// opened; where the first snapshot after a reconnect shows the state for the
// first time, it is shown then.
func TestSandboxPresentStateNoticeOncePerOpening(t *testing.T) {
	t.Run("shown at the opening", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		r := newSandboxRig(t, eng)
		r.wantNotice("the read not answered", false, false)
		r.handle(r.one("the connection"))
		r.wantNotice("the read answered", true, false)
		r.esc()
		r.wantNotice("dismissed", false, false)

		r.submit("t1", "", true)
		r.wantNotice("a submit: the admitted turn's, not the present state's again", false, true)
		r.esc()
		r.endTurn("t1")
		r.submit("t2", "", false)
		r.wantNotice("a submit whose reply says nothing", false, false)
		r.endTurn("t2")

		r.reconnect()
		r.handle(r.one("the reconnect"))
		r.wantPhrase("the reconnect's read", phraseNotPermitted)
		r.wantNotice("the same opening after a reconnect", false, false)

		r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
		r.wantNotice("conv-2 opened, its read not answered", false, false)
		r.handle(r.one("conv-2"))
		r.wantNotice("conv-2's read", true, false)
	})
	t.Run("first shown after a reconnect", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		eng.reply.Store(&plainFix)
		r := newSandboxRig(t, eng)
		r.handle(r.one("the connection"))
		r.wantNotice("no opt-out", false, false)
		eng.reply.Store(&openFix) // the engine started again under a roster that withdrew the key
		r.reconnect()
		r.wantNotice("reconnected, the read not answered", false, false)
		r.handle(r.one("the reconnect"))
		r.wantNotice("the first snapshot that shows the state", true, false)
		r.esc()
		// A later snapshot of the same state shows it no second time.
		o := at(openFix, 2)
		eng.reply.Store(&o)
		r.event(sandboxConv, 2, true)
		r.handle(r.one("the event"))
		r.wantNotice("the same state again", false, false)
	})
}

// Deliverable 4: the notice of the present state is not on the screen while
// no snapshot is held, or when the snapshot held no longer gives the state:
// it leaves at the event that drops the snapshot and does not return with a
// read that gives another state. A short message shown since, on the line
// under the body, stays.
func TestSandboxPresentStateNoticeLeavesWithTheSnapshot(t *testing.T) {
	for _, width := range []int{100, 80} {
		t.Run(strconv.Itoa(width)+" columns", func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature) // openFix
			r := newSandboxRig(t, eng)
			r.resize(width, 30)
			r.handle(r.one("the connection"))
			r.wantNoticesWhole("the read answered", true, false)
			if len(r.app.panel) == 0 || r.app.refusal != "" {
				t.Fatalf("the notice is the panel and leaves the message line alone: panel %q, line %q", r.app.panel, r.app.refusal)
			}
			// A command's outcome since, on the message line.
			r.app.say("hidden")
			if !strings.Contains(r.app.View(), "hidden") {
				t.Fatal("the outcome is not shown")
			}
			p := at(plainFix, 2)
			eng.reply.Store(&p)
			r.event(sandboxConv, 2, false)
			r.wantPhrase("the event", phraseChecking)
			r.wantNotice("the event dropped the snapshot", false, false)
			if v := r.app.View(); !strings.Contains(v, "hidden") {
				t.Errorf("the outcome left with the notice:\n%s", v)
			}
			r.handle(r.one("the event"))
			r.wantPhrase("the read answered", "")
			r.wantNotice("a snapshot of another state", false, false)
			if v := r.app.View(); !strings.Contains(v, "hidden") {
				t.Errorf("the outcome left with the read:\n%s", v)
			}
		})
	}
}

// Deliverable 4: when the connection is lost the notice of the present state
// leaves the screen at once, before another connection is made, since no
// snapshot is held then; the notice of an admitted turn stays. The connection
// made after it shows the notice no second time for the same opening.
func TestSandboxPresentStateNoticeLeavesAtDisconnect(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.resize(80, 30)
	r.handle(r.one("the connection"))
	r.wantNotice("the read answered", true, false)
	_, connect := r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("connection reset")})
	if r.app.sandboxHeld() != nil {
		t.Fatal("a snapshot held with no connection")
	}
	if v := r.app.View(); !strings.Contains(v, "engine: reconnecting") {
		t.Fatalf("not reconnecting:\n%s", v)
	}
	r.wantNotice("the connection lost, none made yet", false, false)
	r.wantPhrase("the connection lost", "")
	cm, ok := connect().(connectedMsg)
	if !ok {
		t.Fatal("no connection made")
	}
	r.update(cm)
	r.wantPhrase("connected, the read not answered", phraseChecking)
	r.handle(r.one("the reconnect"))
	r.wantPhrase("the read answered", phraseNotPermitted)
	r.wantNotice("the same opening after the reconnect", false, false)

	// The admitted turn's notice is of an admission and stays.
	r.submit("t1", "", true)
	r.wantNotice("the turn admitted", false, true)
	_, connect = r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("connection reset")})
	r.wantNotice("the connection lost", false, true)
	cm, ok = connect().(connectedMsg)
	if !ok {
		t.Fatal("no connection made")
	}
	r.update(cm)
	r.wantNotice("connected again", false, true)
}

// Deliverable 4: the notice of a conversation left does not survive the
// opening of another: with the first conversation's read answered after the
// switch was entered, the switch's reply clears it while the new
// conversation's read is pending, and the switch's own message stays.
func TestSandboxPresentStateNoticeLeavesAtOpening(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.resize(80, 30)
	opening := r.one("the connection")
	r.handle(opening)
	r.wantNotice("conv-1's read", true, false)
	r.update(switchMsg{gen: r.app.gen, conv: wire.ConversationReply{ID: "conv-2"}})
	conv2 := r.one("conv-2")
	r.wantPhrase("conv-2 opened, its read pending", phraseChecking)
	r.wantNotice("conv-2 opened", false, false)
	if v := r.app.View(); !strings.Contains(v, "switched to conversation conv-2") {
		t.Errorf("the switch's message is not shown:\n%s", v)
	}
	// conv-1's reply, handled again now, is of a conversation that was left.
	r.handle(opening)
	r.wantNotice("conv-1's late reply", false, false)
	r.handle(conv2)
	r.wantNotice("conv-2's read", true, false)
}

// wantNoticesWhole checks, through App.View, that each notice wanted is on
// the screen whole and each not wanted is absent: every wrapped line of the
// panel is seen on some page as PgDn scrolls it from the top, and the panel's
// text, joined, carries the notice entire. No row is wider than the terminal.
func (r *sandboxRig) wantNoticesWhole(what string, present, admitted bool) {
	r.t.Helper()
	a := r.app
	for range 40 {
		if a.panelRow == 0 {
			break
		}
		r.update(tea.KeyMsg{Type: tea.KeyPgUp})
	}
	seen := map[string]bool{}
	pages := 0
	for {
		pages++
		for _, row := range strings.Split(a.View(), "\n") {
			if cellWidth(row) > a.width {
				r.t.Errorf("%s: a row wider than %d: %q", what, a.width, row)
			}
			seen[row] = true
		}
		before := a.panelRow
		r.update(tea.KeyMsg{Type: tea.KeyPgDown})
		if min(a.panelRow, a.maxPanelRow()) == min(before, a.maxPanelRow()) || pages > 40 {
			break
		}
	}
	whole := ""
	if len(a.panel) > 0 {
		lines := a.panelLines()
		for _, l := range lines {
			if !seen[l] {
				r.t.Errorf("%s: the panel's line %q is on no page", what, l)
			}
		}
		whole = flat(strings.Join(lines, " "))
	}
	if got := strings.Contains(whole, noticePresentState); got != present {
		r.t.Errorf("%s: the notice of the present state whole on the screen = %v, want %v:\n%s", what, got, present, a.View())
	}
	if got := strings.Contains(whole, noticeAdmittedTurn); got != admitted {
		r.t.Errorf("%s: the notice of the admitted turn whole on the screen = %v, want %v:\n%s", what, got, admitted, a.View())
	}
	r.wantNotice(what, present, admitted)
}

// Deliverables 4 and 5: Enter is pressed while the opening read is
// outstanding (line 25), and the two replies, the read's and the submit's
// carrying opt_out_not_applied, are then handled with no key between them,
// as they arrive in one frame. The two notices are shown together, each
// whole, in whichever order the replies are handled, so neither goes undrawn;
// at 100 columns both fit the body, and at the smallest size the TUI draws,
// 40x10, PgDn scrolls the panel to the rest. The submit goes over the wire.
// The status line carries the phrase of the snapshot beside them.
func TestSandboxNoticesCoexistInEitherOrder(t *testing.T) {
	sizes := []struct{ w, h int }{{100, 30}, {40, 10}}
	for _, size := range sizes {
		for _, presentFirst := range []bool{true, false} {
			name := map[bool]string{true: "present state first", false: "admitted turn first"}[presentFirst]
			t.Run(name+"/"+strconv.Itoa(size.w)+"x"+strconv.Itoa(size.h), func(t *testing.T) {
				eng := newSandboxEngine(t, sandboxFeature) // openFix
				r := newSandboxRig(t, eng)
				r.resize(size.w, size.h)
				opening := r.one("the connection")
				eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, OptOutNotApplied: true})
				admitted := r.sendEnter("hello")
				// The line's phrase before the fit, which at 40 cells drops it.
				if got := r.phrases(); got != phraseChecking {
					t.Errorf("Enter while checking: the line carries %q", got)
				}
				if presentFirst {
					r.handle(opening)
					r.wantNoticesWhole("the present state", true, false)
					r.update(admitted)
					r.wantNoticesWhole("then the admitted turn", true, true)
				} else {
					r.update(admitted)
					r.wantNoticesWhole("the admitted turn", false, true)
					r.handle(opening)
					r.wantNoticesWhole("then the present state", true, true)
				}
				if rows := strings.Split(r.app.View(), "\n"); len(rows) != size.h {
					t.Errorf("%d rows, want %d", len(rows), size.h)
				}
				// The line carries the notice phrase; at 40 cells the fit drops it,
				// as it drops a notice phrase before the turn state (fitStatusLine).
				if got := r.phrases(); got != phraseNotPermitted {
					t.Errorf("the line carries %q", got)
				}
				if footer := r.footer(); cellWidth(footer) > size.w {
					t.Errorf("the status row at %d cells: %q", size.w, footer)
				}
				// The event that clears the opt-out takes the present state's
				// notice off and leaves the admitted turn's, whole.
				p := at(plainFix, 2)
				eng.reply.Store(&p)
				r.event(sandboxConv, 2, false)
				r.wantNoticesWhole("the clearing event", false, true)
				r.esc()
				r.wantNoticesWhole("dismissed", false, false)
				r.endTurn("t1")
			})
		}
	}
}

// Deliverables 4 and 5: a notice shown stays readable whole when the terminal
// is resized: the panel is wrapped to the width of each frame, so a notice
// that fit one line at 120 columns is whole at 60 and at 40x10, and whole
// again when the terminal grows; both kinds.
func TestSandboxNoticesFollowResize(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.resize(120, 30)
	r.handle(r.one("the connection"))
	r.wantNoticesWhole("the read answered at 120 columns", true, false)
	r.resize(60, 30)
	r.wantNoticesWhole("shrunk to 60 columns", true, false)
	if r.app.sandboxHeld() == nil {
		t.Fatal("the snapshot left with the resize")
	}
	r.submit("t1", "", true)
	r.wantNoticesWhole("the admitted turn at 60 columns", true, true)
	r.resize(40, 10)
	r.wantNoticesWhole("shrunk to 40x10", true, true)
	r.resize(120, 30)
	r.wantNoticesWhole("grown to 120 columns", true, true)
	r.wantPhrase("grown to 120 columns", phraseNotPermitted)
	r.endTurn("t1")
}

// Deliverables 4 and 5: with a /release confirmation awaiting its reason, a
// notice is drawn whole under the confirmation's lines, which stay with their
// warning, and the reason field stays the operator's to answer: on the plain
// reason prompt and on the Huh form alike. Esc then cancels the confirmation
// as it would have.
func TestSandboxNoticesWithReasonConfirmOpen(t *testing.T) {
	for _, huh := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain reason prompt", true: "Huh form"}[huh], func(t *testing.T) {
			eng := newSandboxEngine(t, sandboxFeature) // openFix
			r := newSandboxRigWith(t, eng, WithConversation(sandboxConv, nil), WithTerminalCapabilities(TerminalCapabilities{Color: huh}))
			r.resize(80, 30)
			opening := r.one("the connection")
			r.app.input.SetValue("/release pool-a")
			r.update(tea.KeyMsg{Type: tea.KeyEnter})
			if r.app.confirm == nil {
				t.Fatalf("no confirmation open: %q", r.app.refusal)
			}
			if got := r.app.reasonForm != nil && r.app.reasonForm.useHuh; got != huh {
				t.Fatalf("Huh form = %v, want %v", got, huh)
			}
			wantConfirm := func(what string) {
				t.Helper()
				s := r.screen()
				for _, want := range []string{"release held capacity on pool pool-a?", "dispatch to this pool may overlap it.", "reason>"} {
					if !strings.Contains(s, want) {
						t.Errorf("%s: %q is not on the screen:\n%s", what, want, r.app.View())
					}
				}
				if r.app.confirm == nil {
					t.Errorf("%s: the confirmation is no longer open", what)
				}
			}
			wantConfirm("the confirmation open")
			r.handle(opening)
			r.wantNoticesWhole("the read answered with the confirmation open", true, false)
			wantConfirm("the read answered")

			eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv, OptOutNotApplied: true})
			msg, ok := submitCmd(r.app.ctx, r.app.cl, submission{id: "sub-1", input: "hello"}, nil)().(submitMsg)
			if !ok || msg.err != nil || !msg.optOutNotApplied {
				t.Fatalf("the submit answered %+v", msg)
			}
			r.update(msg)
			r.wantNoticesWhole("the submit's reply with the confirmation open", true, true)
			wantConfirm("the submit's reply")

			r.esc()
			if r.app.confirm != nil {
				t.Fatal("esc left the confirmation open")
			}
			if v := r.app.View(); !strings.Contains(v, "release cancelled; nothing sent") {
				t.Errorf("the cancel's outcome is not shown:\n%s", v)
			}
			r.endTurn("t1")
		})
	}
}

// Deliverables 4 and 5: with a yes/no question open, the notices are drawn
// whole under the question's lines, which stay, and the question is still
// the operator's to answer.
func TestSandboxNoticesWholeWithQuestionOpen(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	r.resize(60, 30)
	opening := r.one("the connection")
	r.update(submitMsg{sub: submission{id: "s1", input: "my question"}, err: &wire.Error{Code: wire.ErrorCodeProvisional}})
	if r.app.question == nil {
		t.Fatal("no question open")
	}
	r.handle(opening)
	r.wantNotice("the read answered with the question open", true, false)
	if s := r.screen(); !strings.Contains(s, provisionalQuestionText) {
		t.Fatalf("the question is not whole:\n%s", r.app.View())
	}
	if r.app.question == nil {
		t.Fatal("the notice closed the question")
	}
	r.submit("t1", "", true)
	r.wantNotice("a reply with opt_out_not_applied, the question open", true, true)
	if s := r.screen(); !strings.Contains(s, provisionalQuestionText) {
		t.Fatalf("the question is not whole:\n%s", r.app.View())
	}
	r.wantPhrase("the question open", phraseNotPermitted)
	r.esc()
	if r.app.question != nil {
		t.Fatal("esc left the question open")
	}
	if v := r.app.View(); !strings.Contains(v, "provisional deadlines not accepted") {
		t.Errorf("the answer's outcome is not shown:\n%s", v)
	}

	// A question asked while a notice is shown keeps the notice in view
	// under its lines.
	r.submit("t2", "", true)
	r.wantNoticesWhole("a reply with opt_out_not_applied, no question", false, true)
	r.update(submitMsg{sub: submission{id: "s2", input: "again"}, err: &wire.Error{Code: wire.ErrorCodeProvisional}})
	if r.app.question == nil {
		t.Fatal("no question open")
	}
	r.wantNoticesWhole("a question asked after the notice", false, true)
	if s := r.screen(); !strings.Contains(s, provisionalQuestionText) {
		t.Fatalf("the question is not whole:\n%s", r.app.View())
	}
	r.esc()
	r.wantNotice("the question answered", false, false)
}

// withApplyTurn gives the rig's App an approved turn t1 of the open
// conversation with a change set at base in a temporary workspace, so /apply
// opens its form.
func (r *sandboxRig) withApplyTurn() {
	r.t.Helper()
	asciiProfile(r.t)
	dir := r.t.TempDir()
	for name, body := range map[string]string{"a.txt": "one\ntwo\nthree\n", "c.txt": "keep\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	a := r.app
	a.terminalCapabilities.Color = false
	a.workDir = dir
	addTurn(a, "t1", 1, "approved", "q", "answer")
	approveBy(a, "t1", "rev")
	withChangeSet(a, "t1", changeSetFixture(a, "appliable", "pending", "pending", "pending"))
	a.state.Scope.add("t1")
	a.setEntryExpanded("t1", true)
	endFirstLoad(a)
}

// Deliverables 4 and 5: with the /apply form open, the notices are drawn
// whole above the form, which the form's refresh neither replaces nor clips.
func TestSandboxNoticesWholeWithApplyFormOpen(t *testing.T) {
	const formTitle = "Apply change set cs1 of turn t1?"
	t.Run("present state", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		r := newSandboxRig(t, eng)
		opening := r.one("the connection")
		r.resize(80, 40)
		r.withApplyTurn()
		openApply(t, r.app)
		r.wantPhrase("the form open, the read not answered", phraseChecking)
		r.handle(opening)
		r.wantPhrase("the read answered", phraseNotPermitted)
		r.wantNotice("the read answered with the form open", true, false)
		if s := r.screen(); !strings.Contains(s, formTitle) {
			t.Fatalf("the form is not shown whole beside the notice:\n%s", r.app.View())
		}
		if r.app.applyForm == nil {
			t.Fatal("the notice closed the form")
		}
		// A snapshot of another state takes the notice off the form.
		p := at(plainFix, 2)
		eng.reply.Store(&p)
		r.event(sandboxConv, 2, false)
		r.wantNotice("the event, the form open", false, false)
		if s := r.screen(); !strings.Contains(s, formTitle) {
			t.Fatalf("the form left with the notice:\n%s", r.app.View())
		}
	})
	t.Run("admitted turn", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.one("the connection") // left unanswered: sandbox: checking
		r.resize(80, 40)
		r.withApplyTurn()
		openApply(t, r.app)
		eng.submit.Store(&wire.SubmitReply{TurnID: "t9", ConversationID: sandboxConv, OptOutNotApplied: true})
		msg, ok := submitCmd(r.app.ctx, r.app.cl, submission{id: "sub-1", input: "hello"}, nil)().(submitMsg)
		if !ok || msg.err != nil || !msg.optOutNotApplied {
			t.Fatalf("the submit answered %+v", msg)
		}
		r.update(msg)
		r.wantNotice("the reply handled with the form open", false, true)
		if s := r.screen(); !strings.Contains(s, formTitle) {
			t.Fatalf("the form is not shown whole beside the notice:\n%s", r.app.View())
		}
		r.wantPhrase("a turn recorded required open, no snapshot", "")
		r.esc()
		if r.app.applyForm != nil {
			t.Fatal("esc left the form open")
		}
	})
}

// Deliverable 6: holding no snapshot withholds nothing: a retry is sent while
// the status line carries sandbox: checking, it admits a new turn, and the
// reply's sandbox is what the line then follows.
func TestSandboxCheckingRetryIsSent(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature, wire.FeatureRetry)
	r := newSandboxRig(t, eng)
	r.wantPhrase("checking", phraseChecking)
	eng.submit.Store(&wire.SubmitReply{TurnID: "t1", ConversationID: sandboxConv})
	r.enter("hello")
	r.wantPhrase("a turn recorded required open, no snapshot", "")
	r.endTurn("t1")
	r.wantPhrase("the turn ended, no snapshot", phraseChecking)

	eng.submit.Store(&wire.SubmitReply{TurnID: "t2", ConversationID: sandboxConv, Sandbox: "none"})
	retry := cmdRetry(r.app, nil)
	if retry == nil {
		t.Fatalf("no retry was sent while checking: %q", r.app.refusal)
	}
	msg, ok := retry().(submitMsg)
	if !ok || msg.err != nil || msg.turnID != "t2" || msg.sandbox != "none" {
		t.Fatalf("the retry answered %+v", msg)
	}
	if got := eng.submitted(); len(got) != 2 || got[1].RetryOf != "t1" {
		t.Fatalf("submits received: %+v", got)
	}
	r.update(msg)
	r.wantPhrase("the retry's turn open, recorded none, no snapshot", phraseNoSandbox)
	if ti := r.app.state.Turns["t2"]; ti.Sandbox != "none" || ti.RetryOf != "t1" && ti.RetryOf != "" {
		t.Errorf("the retry's record: %+v", ti)
	}
	r.endTurn("t2")
	r.wantPhrase("the retry's turn ended, no snapshot", phraseChecking)
}
