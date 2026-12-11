package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

const loadingRefusal = "the conversation is loading; nothing sent"

// loadingRig is a first load of convB with t1 settled and t2 still awaited, on
// the chat tab, with the engine it talks to.
func loadingRig(t *testing.T) (*App, *applyEngine, map[string]int) {
	t.Helper()
	e := &applyEngine{state: "discarded"}
	a := syncRig(t, e, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	goTab(t, a, tabChat)
	if !a.firstLoadInProgress() || !a.settled("t1") {
		t.Fatalf("rig: first load %v, t1 settled %v", a.firstLoadInProgress(), a.settled("t1"))
	}
	return a, e, seq
}

// typed types the line and presses Enter, returning the command Enter gave.
func typed(a *App, line string) tea.Cmd {
	typeRunes(a, line)
	return press(a, tea.KeyMsg{Type: tea.KeyEnter})
}

// wantRefusedLoading asserts a command sent nothing, opened no form, began no
// read and said the conversation is loading, in the refusal and on screen.
func wantRefusedLoading(t *testing.T, a *App, e *applyEngine, what string, seq int, cmd tea.Cmd) {
	t.Helper()
	if cmd != nil {
		t.Errorf("%s: returned a command", what)
	}
	if a.refusal != loadingRefusal || !strings.Contains(flat(a.View()), loadingRefusal) {
		t.Errorf("%s: refusal %q; view lacks the refusal", what, a.refusal)
	}
	if a.applyForm != nil {
		t.Errorf("%s: opened a form", what)
	}
	if a.readSeq != seq {
		t.Errorf("%s: began %d reads", what, a.readSeq-seq)
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("%s: sent apply %v discard %v", what, ap, di)
	}
}

// Case 14: off the changes tab, on every other tab, a first load refuses both
// commands whichever turn they would name, and before every other refusal.
func TestFirstLoadRefusesApplyAndDiscardOffChangesTab(t *testing.T) {
	for _, tb := range []tab{tabChat, tabTranscript, tabParticipants} {
		for _, cmd := range []string{"/apply", "/discard"} {
			// A hidden opened turn whose change set is settled (t1) and one whose read is held (t2).
			for _, turn := range []string{"t1", "t2"} {
				a, e, _ := loadingRig(t)
				a.state.CurrentTurn = turn
				goTab(t, a, tb)
				seq := a.readSeq
				wantRefusedLoading(t, a, e, cmd+" "+turn, seq, typed(a, cmd))
			}
		}
	}
}

// Case 14, a turn submitted since the opening: it is drawn, its change set is
// settled, and the commands still refuse.
func TestFirstLoadRefusesApplyAndDiscardForASubmittedTurn(t *testing.T) {
	for _, cmd := range []string{"/apply", "/discard"} {
		a, e, _ := loadingRig(t)
		a.input.SetValue("next question")
		if _, c := a.Update(tea.KeyMsg{Type: tea.KeyEnter}); c == nil {
			t.Fatal("submit sent nothing")
		}
		var sub submission
		for id, s := range a.submitsOut {
			if s.conv != "convB" {
				t.Fatalf("the request names conversation %q", s.conv)
			}
			sub = submission{id: id, input: "next question", opening: a.opening, openingSet: true}
		}
		conv := "convB"
		sub.conversationID = &conv
		a.Update(submitMsg{sub: sub, turnID: "tnew", conversationID: "convB"})
		addTurn(a, "tnew", 9, "approved", "next question", "answer")
		approveBy(a, "tnew", "rev")
		withChangeSet(a, "tnew", changeSetFixture(a, "appliable", "pending", "pending", "pending"))
		a.state.CurrentTurn = "tnew"
		if !a.firstLoadInProgress() {
			t.Fatal("the first load ended")
		}
		wantRefusedLoading(t, a, e, cmd+" tnew", a.readSeq, typed(a, cmd))
	}
}

// The refusal comes before "engine: not connected" and before the no-turn
// refusals.
func TestFirstLoadRefusalPrecedesOtherRefusals(t *testing.T) {
	for _, cmd := range []string{"/apply", "/discard"} {
		a, e, _ := loadingRig(t)
		a.cl = nil
		wantRefusedLoading(t, a, e, cmd+" disconnected", a.readSeq, typed(a, cmd))
		a, e, _ = loadingRig(t)
		a.state.Turns = nil
		a.state.CurrentTurn = ""
		wantRefusedLoading(t, a, e, cmd+" no turn", a.readSeq, typed(a, cmd))
	}
}

// On the changes tab both commands name the selected entry, under their own
// guards, during a first load.
func TestFirstLoadChangesTabCommandsNameTheSelectedEntry(t *testing.T) {
	a, e, _ := loadingRig(t)
	goTab(t, a, tabChanges)
	if got := a.selectedEntry(); got != "t1" {
		t.Fatalf("selected entry %q", got)
	}
	a.state.CurrentTurn = "t2" // the turn on screen is not the selected one
	runCmd(t, a, typed(a, "/apply"))
	if a.applyForm == nil || a.applyForm.turn != "t1" || a.refusal == loadingRefusal {
		t.Fatalf("/apply: form %+v refusal %q", a.applyForm, a.refusal)
	}
	if !strings.Contains(flat(a.View()), "Apply change set cs1 of turn t1?") {
		t.Errorf("the form is not drawn:\n%s", a.View())
	}
	a.applyForm = nil
	runCmd(t, a, typed(a, "/discard"))
	if _, di := e.sent(); len(di) != 1 || di[0] != "t1" {
		t.Fatalf("discards %v, want one for t1", di)
	}
	if !a.firstLoadInProgress() {
		t.Fatal("the first load ended")
	}
}

// On the changes tab the commands keep their own guards: with no connection
// they say so, not that the conversation is loading.
func TestFirstLoadChangesTabKeepsItsOwnGuards(t *testing.T) {
	a, e, _ := loadingRig(t)
	goTab(t, a, tabChanges)
	a.cl = nil
	typed(a, "/apply")
	if a.refusal != "engine: not connected" || a.applyForm != nil {
		t.Fatalf("refusal %q", a.refusal)
	}
	typed(a, "/discard")
	if a.refusal != "engine: not connected" {
		t.Fatalf("refusal %q", a.refusal)
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Fatalf("sent apply %v discard %v", ap, di)
	}
}

// After the first load ends the commands work as before: /apply opens the
// form for the turn on screen and /discard sends.
func TestFirstLoadCommandsWorkAfterItEnds(t *testing.T) {
	a, e, seq := loadingRig(t)
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	if a.firstLoadInProgress() {
		t.Fatal("the first load did not end")
	}
	a.state.CurrentTurn = "t1"
	runCmd(t, a, typed(a, "/apply"))
	if a.applyForm == nil || a.applyForm.turn != "t1" {
		t.Fatalf("/apply: form %+v refusal %q", a.applyForm, a.refusal)
	}
	a.applyForm = nil
	runCmd(t, a, typed(a, "/discard"))
	if _, di := e.sent(); len(di) != 1 || di[0] != "t1" {
		t.Fatalf("discards %v, want one for t1", di)
	}
}

// After /new abandons the first load, the commands give their established
// no-turn refusals.
func TestFirstLoadCommandsAfterNew(t *testing.T) {
	for cmd, want := range map[string]string{
		"/apply":   "no turn to apply; nothing sent",
		"/discard": "no change set to discard; nothing sent",
	} {
		a, e, _ := loadingRig(t)
		typed(a, "/new")
		if a.firstLoadInProgress() {
			t.Fatal("/new left the first load in progress")
		}
		a.refusal = ""
		runCmd(t, a, typed(a, cmd))
		if a.refusal != want || a.applyForm != nil {
			t.Fatalf("%s after /new: refusal %q", cmd, a.refusal)
		}
		if ap, di := e.sent(); len(ap)+len(di) != 0 {
			t.Fatalf("sent apply %v discard %v", ap, di)
		}
	}
}

// An apply form open at an opening stays bound to its turn and keeps its own
// settlement checks: the opening does not close it, and a choice on it is
// refused as the form's checks say, not as loading.
func TestFirstLoadLeavesAnOpenApplyFormBound(t *testing.T) {
	e := &applyEngine{state: "applied"}
	a := syncRig(t, e, 100, 30)
	openApply(t, a)
	form := a.applyForm
	openHeld(a, "convB", "t1", "t2")
	if !a.firstLoadInProgress() {
		t.Fatal("no first load")
	}
	if a.applyForm != form || form.turn != "t1" {
		t.Fatalf("the form is %+v, want the one bound to t1", a.applyForm)
	}
	// Its change set is no longer the turn's: the form's own check refuses.
	cs := changeSetFixture(a, "appliable", "pending", "pending", "pending")
	cs.ID = "cs2"
	withChangeSet(a, "t1", cs)
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if v := a.View(); !strings.Contains(v, "no longer the turn's") {
		t.Errorf("a stale form is not marked:\n%s", v)
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
	if ap, _ := e.sent(); len(ap) != 0 {
		t.Errorf("apply sent for a stale form: %v", ap)
	}
	if a.applyForm == nil || a.applyForm.turn != "t1" || a.refusal == loadingRefusal {
		t.Errorf("form %+v refusal %q", a.applyForm, a.refusal)
	}
}
