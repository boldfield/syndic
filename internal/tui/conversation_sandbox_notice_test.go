package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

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

// Both notices are drawn whole while the /apply form is open, at 80 columns
// where each wraps, and stay when the form is closed: the form's panel neither
// replaces nor clips them.
func TestSandboxNoticesWholeWithApplyFormOpen(t *testing.T) {
	t.Run("present state", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature) // openFix
		r := newSandboxRig(t, eng)
		opening := r.one("the connection")
		r.update(tea.WindowSizeMsg{Width: 80, Height: 40})
		r.withApplyTurn()
		openApply(t, r.app)
		r.wantPhrase("form open, read outstanding", phraseSandboxChecks)
		r.handle(opening)
		r.wantPhrase("read answered", phraseNotPermitted)
		s := r.screen()
		if !strings.Contains(s, noticeRosterWithdrew) || !strings.Contains(s, "Apply change set cs1 of turn t1?") {
			t.Fatalf("form open, the notice not whole beside it:\n%s", s)
		}
		runCmd(t, r.app, press(r.app, tea.KeyMsg{Type: tea.KeyEsc}))
		if r.app.applyForm != nil {
			t.Fatal("esc left the form open")
		}
		if s := r.screen(); !strings.Contains(s, noticeRosterWithdrew) {
			t.Errorf("the notice left with the form:\n%s", s)
		}
	})
	t.Run("admitted turn", func(t *testing.T) {
		eng := newSandboxEngine(t, sandboxFeature)
		r := newSandboxRig(t, eng)
		r.one("the connection") // left outstanding: sandbox: checking
		r.update(tea.WindowSizeMsg{Width: 80, Height: 40})
		r.withApplyTurn()
		openApply(t, r.app)
		// A replayed reply carrying opt_out_not_applied, from the fake engine.
		eng.submit.Store(&wire.SubmitReply{TurnID: "t9", ConversationID: sandboxConv, OptOutNotApplied: true})
		msg, ok := submitCmd(r.app.ctx, r.app.cl, submission{id: "sub-1", input: "hello"}, nil)().(submitMsg)
		if !ok || msg.err != nil || !msg.optOutNotApplied {
			t.Fatalf("submit answered %+v", msg)
		}
		r.update(msg)
		s := r.screen()
		if !strings.Contains(s, noticeNotApplied) || !strings.Contains(s, "Apply change set cs1 of turn t1?") {
			t.Fatalf("form open, the notice not whole beside it:\n%s", s)
		}
		r.wantPhrase("a required turn open, no snapshot", "")
		runCmd(t, r.app, press(r.app, tea.KeyMsg{Type: tea.KeyEsc}))
		if s := r.screen(); !strings.Contains(s, noticeNotApplied) {
			t.Errorf("the notice left with the form:\n%s", s)
		}
	})
}

// At 60 columns, with a question open, the present-state notice arriving is
// drawn whole beside the question, which stays, and it is still on screen
// when the question is answered.
func TestSandboxNoticeWholeBesideQuestion(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	r.update(tea.WindowSizeMsg{Width: 60, Height: 40})
	r.app.state.Status = &wire.StatusReply{RosterPath: "/r/roster.toml", DeadlinesProvisional: true}
	r.app.input.SetValue("my question")
	r.update(submitMsg{sub: submission{id: "s1", input: "my question"}, err: &wire.Error{Code: wire.ErrorCodeProvisional}})
	if r.app.question == nil {
		t.Fatal("no question open")
	}
	r.handle(opening)
	s := r.screen()
	if !strings.Contains(s, noticeRosterWithdrew) || !strings.Contains(s, strings.Join(strings.Fields(provisionalQuestionText), " ")) {
		t.Fatalf("the notice or the question is not whole:\n%s", s)
	}
	if r.app.question == nil {
		t.Fatal("the notice closed the question")
	}
	runCmd(t, r.app, press(r.app, tea.KeyMsg{Type: tea.KeyEsc}))
	if r.app.question != nil {
		t.Fatal("esc left the question open")
	}
	if s := r.screen(); !strings.Contains(s, noticeRosterWithdrew) {
		t.Errorf("the notice left with the question:\n%s", s)
	}
}

// When the connection is lost the present-state notice leaves the screen at
// once, before another connection is made, since no snapshot is held; the
// admitted turn's notice stays. The connection made after it shows the
// notice no second time for the same opening.
func TestSandboxNoticeLeavesAtDisconnect(t *testing.T) {
	eng := newSandboxEngine(t, sandboxFeature) // openFix
	r := newSandboxRig(t, eng)
	opening := r.one("the connection")
	r.update(tea.WindowSizeMsg{Width: 80, Height: 40})
	r.handle(opening)
	r.submit("t1", "", true)
	r.endTurn("t1")
	if s := r.screen(); !strings.Contains(s, noticeRosterWithdrew) || !strings.Contains(s, noticeNotApplied) {
		t.Fatalf("the notices are not on the screen:\n%s", s)
	}
	_, connect := r.app.Update(eventMsg{gen: r.app.gen, err: errors.New("connection reset")})
	if r.app.sandboxHeld() != nil {
		t.Fatal("a snapshot held with no connection")
	}
	s := r.screen()
	if !strings.Contains(s, "engine: reconnecting") || strings.Contains(s, noticeRosterWithdrew) {
		t.Errorf("before the connection is made:\n%s", s)
	}
	if !strings.Contains(s, noticeNotApplied) {
		t.Errorf("the admitted turn's notice left at the disconnect:\n%s", s)
	}
	cm, ok := connect().(connectedMsg)
	if !ok {
		t.Fatal("no connection made")
	}
	r.update(cm)
	r.wantPhrase("connected, read outstanding", phraseSandboxChecks)
	r.handle(r.one("the reconnect"))
	r.wantPhrase("read answered", phraseNotPermitted)
	if s := r.screen(); strings.Contains(s, noticeRosterWithdrew) {
		t.Errorf("the notice shown again for the same opening:\n%s", s)
	}
}
