package tui

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// The sizes the acceptance lines name: colour on at 80×24, plain below it.
var syncSizes = []struct{ w, h int }{{80, 24}, {40, 24}}

// syncRig is applyRig on the changes tab at the size, with colour on at 80
// columns, so the apply form there is the Huh select and its styles are written.
func syncRig(t *testing.T, e *applyEngine, w, h int) *App {
	t.Helper()
	a, _ := applyRig(t, e)
	a.width, a.height = w, h
	if w >= 80 {
		a.terminalCapabilities.Color = true
		lipgloss.SetColorProfile(termenv.ANSI256) // restored by applyRig's asciiProfile
	}
	goTab(t, a, tabChanges)
	return a
}

// choose picks a choice on the open apply form as a user would: its key on the
// one-line question, or the arrows and Enter on the colour select. It returns
// the command the choice gave the app; on the colour select, the Huh commands
// that carry Enter to completion are run on the way.
func choose(t *testing.T, a *App, choice string) tea.Cmd {
	t.Helper()
	f := a.applyForm
	if f == nil {
		t.Fatal("no apply form to choose on")
	}
	if f.huhForm == nil {
		key := map[string]string{applyChoiceApply: "a", applyChoiceDiscard: "d", applyChoiceNotNow: "n"}[choice]
		_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		return cmd
	}
	keys := huhChoiceKeys(choice)
	for _, k := range keys[:len(keys)-1] {
		runCmd(t, a, press(a, k))
	}
	form := f.huhForm
	pending := []tea.Cmd{press(a, keys[len(keys)-1])}
	// Feed Huh's own messages until the select it was given completes.
	for len(pending) > 0 && form.State != huh.StateCompleted {
		c := pending[0]
		pending = pending[1:]
		if c == nil {
			continue
		}
		msg := c()
		if b, ok := msg.(tea.BatchMsg); ok {
			pending = append(pending, b...)
			continue
		}
		var next tea.Cmd
		_, next = a.Update(msg)
		if form.State == huh.StateCompleted {
			return next
		}
		pending = append(pending, next)
	}
	t.Fatalf("Enter did not complete the select on %q", choice)
	return nil
}

// recordOf is a turn record whose change set is in the state, one path applied for applied.
func recordOf(a *App, state string) *wire.TurnReply {
	out := []string{"pending", "pending", "pending"}
	if state == "applied" {
		out = []string{"applied", "applied", "applied"}
	}
	return &wire.TurnReply{State: "approved", Mode: "review", ChangeSet: changeSetFixture(a, state, out...)}
}

// landRead delivers the result of read seq.
func landRead(a *App, turn string, seq int, rec *wire.TurnReply) {
	a.Update(turnMsg{gen: a.gen, id: turn, seq: seq, turn: rec})
}

func failRead(a *App, turn string, seq int) {
	a.Update(turnMsg{gen: a.gen, id: turn, seq: seq, err: errors.New("read failed")})
}

// csEvent delivers an event of the change set of turn.
func csEvent(a *App, turn string) {
	body, _ := json.Marshal(map[string]string{"turn_id": turn})
	a.Update(eventMsg{gen: a.gen, frame: wire.Frame{Kind: wire.EventKindApplyFinished, Body: body}})
}

// sendApplyNow opens the form and chooses Apply, returning the apply's own
// command and the sequence of the read begun with it, so a test decides when
// each result arrives.
func sendApplyNow(t *testing.T, a *App) (send tea.Cmd, readSeq int) {
	t.Helper()
	openApply(t, a)
	return splitSend(t, choose(t, a, applyChoiceApply), a)
}

// sendDiscardNow types /discard.
func sendDiscardNow(t *testing.T, a *App) (send tea.Cmd, readSeq int) {
	t.Helper()
	typeRunes(a, "/discard")
	return splitSend(t, press(a, tea.KeyMsg{Type: tea.KeyEnter}), a)
}

// carriesRead runs cmd, batches included, and reports whether one of its
// messages is read seq of the turn's record. Nothing is fed back to the app.
func carriesRead(cmd tea.Cmd, turn string, seq int) bool {
	if cmd == nil {
		return false
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(2 * time.Second):
		return false
	}
	if b, ok := msg.(tea.BatchMsg); ok {
		for _, c := range b {
			if carriesRead(c, turn, seq) {
				return true
			}
		}
		return false
	}
	m, ok := msg.(turnMsg)
	return ok && m.id == turn && m.seq == seq
}

func splitSend(t *testing.T, cmd tea.Cmd, a *App) (tea.Cmd, int) {
	t.Helper()
	if cmd == nil {
		return nil, 0
	}
	b, ok := cmd().(tea.BatchMsg)
	if !ok {
		return nil, a.readSeq // only a read: nothing was sent
	}
	return b[0], a.readSeq
}

// unwrapped is the view without spaces and continuation marks: rows wrap by
// character, so a narrow terminal may break a word and mark the next row ↳.
func unwrapped(v string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(v), ""), "↳", "")
}

func wantView(t *testing.T, a *App, want ...string) {
	t.Helper()
	v := unwrapped(plainView(t, a))
	for _, w := range want {
		if !strings.Contains(v, strings.Join(strings.Fields(w), "")) {
			t.Fatalf("view lacks %q:\n%s", w, v)
		}
	}
}

// plainView is the view with the TUI's styles taken out; in plain mode it
// must have none to take.
func plainView(t *testing.T, a *App) string {
	t.Helper()
	v := a.View()
	if !a.terminalCapabilities.Color && strings.Contains(v, "\x1b") {
		t.Fatalf("plain mode wrote an escape sequence:\n%q", v)
	}
	return ansi.Strip(v)
}

func wantNotView(t *testing.T, a *App, bad string) {
	t.Helper()
	if v := unwrapped(plainView(t, a)); strings.Contains(v, strings.Join(strings.Fields(bad), "")) {
		t.Fatalf("view holds %q:\n%s", bad, v)
	}
}

func TestApplyThenRefreshingThenApplied(t *testing.T) {
	for _, sz := range syncSizes {
		e := &applyEngine{state: "applied"}
		a := syncRig(t, e, sz.w, sz.h)
		send, seq := sendApplyNow(t, a)
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		wantNotView(t, a, "of 3 applied")
		// The read begun with the command lands before its reply: still unsettled.
		landRead(a, "t1", seq, recordOf(a, "appliable"))
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		done := send()
		a.Update(done)
		wantView(t, a, "applied change set cs1 of turn t1: applied")
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		landRead(a, "t1", a.readSeq, recordOf(a, "applied"))
		wantView(t, a, "turn t1 · applied · 3 paths · 3 of 3 applied")

		// A discard now sends nothing, and says why.
		if send, _ := sendDiscardNow(t, a); send != nil {
			t.Fatal("/discard on an applied change set sent")
		}
		wantView(t, a, "change set cs1 is applied; nothing to discard")
	}
}

func TestApplyOnADiscardedChangeSetSaysSo(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{state: "applied"}, sz.w, sz.h)
		withChangeSet(a, "t1", changeSetFixture(a, "discarded", "pending", "pending", "pending"))
		typeRunes(a, "/apply")
		if cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || a.applyForm != nil {
			t.Fatal("/apply on a discarded change set did something")
		}
		wantView(t, a, "change set cs1 is discarded; nothing to apply")
	}
}

func TestAnotherClientsApplyReadsAppliedAfterItsEvent(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		csEvent(a, "t1")
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		landRead(a, "t1", a.readSeq, recordOf(a, "applied"))
		wantView(t, a, "turn t1 · applied · 3 paths · 3 of 3 applied")
	}
}

func TestRefusedDiscardSettlesAndNamesTheState(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		// The engine refuses with a detail that is not a state; the record decides.
		send, seq := sendDiscardNow(t, a)
		_ = send
		landRead(a, "t1", seq, recordOf(a, "applied"))
		detail := "state"
		a.Update(applyDoneMsg{gen: a.gen, turn: "t1", changeSet: "cs1", discard: true,
			err: &wire.Error{Code: wire.ErrorCodeNotAppliable, Detail: &detail}})
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		landRead(a, "t1", a.readSeq, recordOf(a, "applied"))
		wantView(t, a, "change set cs1 is applied; nothing to discard")
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · applied ·")
	}
}

func TestRefusedNotApprovedKeepsTheRefusal(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		sendApplyNow(t, a)
		detail := "not_approved"
		a.Update(applyDoneMsg{gen: a.gen, turn: "t1", changeSet: "cs1",
			err: &wire.Error{Code: wire.ErrorCodeNotAppliable, Detail: &detail}})
		landRead(a, "t1", a.readSeq, recordOf(a, "appliable"))
		v := flat(plainView(t, a))
		if strings.Contains(v, "is not_approved") {
			t.Fatalf("the refusal's detail was taken for a state:\n%s", v)
		}
		if !strings.Contains(v, "not_appliable") && !strings.Contains(v, "not_approved") {
			t.Fatalf("the refusal is not shown:\n%s", v)
		}
	}
}

func TestAReadBegunBeforeAnApplyDoesNotBringBackAppliable(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{state: "applied"}, sz.w, sz.h)
		openApply(t, a)
		csEvent(a, "t1")
		early := a.readSeq
		landRead(a, "t1", early, recordOf(a, "appliable"))
		send, sendSeq := splitSend(t, a.applyChoice(applyChoiceApply), a)
		a.Update(send())
		replySeq := a.readSeq
		if early >= sendSeq || sendSeq >= replySeq {
			t.Fatalf("reads not ordered by when they began: %d %d %d", early, sendSeq, replySeq)
		}
		a.panel, a.refusal = nil, ""
		landRead(a, "t1", replySeq, recordOf(a, "applied"))
		landRead(a, "t1", early, recordOf(a, "appliable"))
		landRead(a, "t1", sendSeq, recordOf(a, "appliable"))
		wantView(t, a, "turn t1 · applied · 3 paths · 3 of 3 applied")
		wantNotView(t, a, "appliable")
	}
}

func TestTwoReadsAfterOneEventLeaveTheLastBegun(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		csEvent(a, "t1")
		first := a.readSeq
		csEvent(a, "t1")
		second := a.readSeq
		landRead(a, "t1", second, recordOf(a, "applied"))
		landRead(a, "t1", first, recordOf(a, "appliable"))
		wantView(t, a, "turn t1 · applied · 3 paths · 3 of 3 applied")
	}
}

func TestAnOlderFailureLeavesTheEntrySettled(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		csEvent(a, "t1")
		first := a.readSeq
		csEvent(a, "t1")
		landRead(a, "t1", a.readSeq, recordOf(a, "applied"))
		failRead(a, "t1", first)
		wantView(t, a, "turn t1 · applied · 3 paths · 3 of 3 applied")
		wantNotView(t, a, "state unknown")
	}
}

func TestAReadFinishedBeforeItsCommandLeavesTheEntryRefreshing(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{state: "applied"}, sz.w, sz.h)
		send, seq := sendDiscardNow(t, a)
		landRead(a, "t1", seq, recordOf(a, "appliable"))
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		// A second command sends nothing.
		if again, _ := sendDiscardNow(t, a); again != nil {
			t.Fatal("a second /discard sent while the first is outstanding")
		}
		wantView(t, a, "change set cs1 is being refreshed; nothing sent")
		a.Update(send())
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		landRead(a, "t1", a.readSeq, recordOf(a, "discarded"))
		wantView(t, a, "turn t1 · discarded ·")
	}
}

func TestAFailedReadShowsStateUnknownAndNamingItReadsAgain(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		csEvent(a, "t1")
		failRead(a, "t1", a.readSeq)
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · state unknown · 3 paths")
		before := a.readSeq
		if send, _ := sendDiscardNow(t, a); send != nil {
			t.Fatal("a command was sent on a change set whose state is unknown")
		}
		wantView(t, a, "change set cs1 is being refreshed; nothing sent")
		if a.readSeq != before+1 {
			t.Fatalf("naming the entry began no read: %d, %d", before, a.readSeq)
		}
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		landRead(a, "t1", a.readSeq, recordOf(a, "appliable"))
		wantView(t, a, "turn t1 · appliable · 3 paths")
	}
}

func TestTheApplyFormDuringARefreshAndAFailedRead(t *testing.T) {
	for _, sz := range syncSizes {
		e := &applyEngine{state: "applied"}
		a := syncRig(t, e, sz.w, sz.h)
		openApply(t, a)
		if colour := a.applyForm.huhForm != nil; colour != a.terminalCapabilities.Color {
			t.Fatalf("at %d×%d the form is the Huh select: %v", sz.w, sz.h, colour)
		}
		csEvent(a, "t1")
		wantView(t, a, "state refreshing…")
		for _, choice := range []string{applyChoiceApply, applyChoiceDiscard} {
			choose(t, a, choice)
			if a.applyForm == nil || len(a.commandsOut) != 0 {
				t.Fatalf("%s during a refresh: form open %v, commands out %v", choice, a.applyForm != nil, a.commandsOut)
			}
			wantView(t, a, "change set cs1 is being refreshed; nothing sent", "state refreshing…")
		}
		if ap, di := e.sent(); len(ap)+len(di) != 0 {
			t.Fatalf("sent apply %v discard %v", ap, di)
		}
		// Scrolling works as built.
		if a.maxPanelRow() == 0 {
			t.Fatalf("the form fits the view at %d×%d; nothing to scroll", sz.w, sz.h)
		}
		before := plainView(t, a)
		press(a, tea.KeyMsg{Type: tea.KeyPgDown})
		if a.panelRow == 0 || plainView(t, a) == before {
			t.Error("the form did not scroll during a refresh")
		}
		a.panelRow = 0
		failRead(a, "t1", a.readSeq)
		wantView(t, a, "state state unknown")
		seq := a.readSeq
		if !carriesRead(choose(t, a, applyChoiceApply), "t1", seq+1) {
			t.Fatal("choosing Apply on a failed read returned no read")
		}
		if a.readSeq != seq+1 || a.recSync["t1"].status != readPending {
			t.Fatal("choosing Apply on a failed read began no read")
		}
		wantView(t, a, "change set cs1 is being refreshed; nothing sent", "state refreshing…")
		// The read lands applied: the form closes with the sentence.
		landRead(a, "t1", a.readSeq, recordOf(a, "applied"))
		if a.applyForm != nil {
			t.Fatal("the form stayed open on an applied change set")
		}
		wantView(t, a, "change set cs1 is applied; nothing to apply")
		if ap, di := e.sent(); len(ap)+len(di) != 0 {
			t.Fatalf("sent apply %v discard %v", ap, di)
		}
	}
}

func TestTheApplyFormNotNowClosesDuringARefresh(t *testing.T) {
	for _, sz := range syncSizes {
		e := &applyEngine{}
		a := syncRig(t, e, sz.w, sz.h)
		openApply(t, a)
		csEvent(a, "t1")
		choose(t, a, applyChoiceNotNow)
		if a.applyForm != nil {
			t.Fatal("Not now did not close the form")
		}
		wantView(t, a, "apply cancelled; nothing sent")
		if ap, di := e.sent(); len(ap)+len(di) != 0 {
			t.Fatalf("sent apply %v discard %v", ap, di)
		}
	}
}

func TestSwitchAwayApplyElsewhereSwitchBack(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		open := func(id string, turns ...string) {
			ids := make([]wire.ConversationTurnSummary, 0, len(turns))
			for _, t := range turns {
				ids = append(ids, wire.ConversationTurnSummary{ID: t, State: "approved"})
			}
			a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: id, Turns: ids}})
		}
		open("convB", "t1")
		landRead(a, "t1", a.readSeq, recordOf(a, "appliable"))
		csEvent(a, "t1")
		early := a.readSeq
		open("convA", "tA")
		open("convB", "t1")
		a.tab = tabChanges
		a.panel, a.refusal = nil, ""
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		landRead(a, "t1", a.readSeq, recordOf(a, "applied"))
		landRead(a, "t1", early, recordOf(a, "appliable"))
		wantView(t, a, "turn t1 · applied · 3 paths · 3 of 3 applied")
	}
}

func TestAnEventWithNoFindableTurnReadsTheWholeScope(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		addTurn(a, "t0", 0, "approved", "q0", "answer0")
		a.openConversation("convB", []string{"t0", "t1"})
		a.Update(eventMsg{gen: a.gen, frame: wire.Frame{Kind: wire.EventKindApplyFinished, Body: json.RawMessage(`{"change_set_id":"nope"}`)}})
		for _, id := range []string{"t0", "t1"} {
			if a.recSync[id].status != readPending {
				t.Fatalf("turn %s is not being read", id)
			}
		}
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		// The turn on screen is attributed nothing: its own read settles it alone.
		landRead(a, "t1", a.recSync["t1"].began, recordOf(a, "appliable"))
		wantView(t, a, "turn t1 · appliable · 3 paths")
		if a.recSync["t0"].status != readPending {
			t.Fatal("another turn's read was settled by the turn on screen's")
		}
	}
}

func TestAnEventForAnotherConversationChangesNothing(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		a.openConversation("convB", []string{"t1"})
		before := a.readSeq
		csEvent(a, "elsewhere")
		if a.readSeq != before || len(a.recSync) != 0 {
			t.Fatal("an event of a turn outside the scope began a read")
		}
		wantNotView(t, a, "refreshing…")
	}
}

func TestAFailedReadIsReadAgainWhenTheChangesTabIsSelected(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		csEvent(a, "t1")
		failRead(a, "t1", a.readSeq)
		wantView(t, a, "turn t1 · state unknown · 3 paths")
		goTab(t, a, tabChat)
		before := a.readSeq
		goTab(t, a, tabChanges)
		if a.readSeq != before+1 {
			t.Fatalf("selecting the changes tab began no read: %d, %d", before, a.readSeq)
		}
		wantView(t, a, "turn t1 · refreshing… · 3 paths")
		landRead(a, "t1", a.readSeq, recordOf(a, "appliable"))
		wantView(t, a, "turn t1 · appliable · 3 paths")
	}
}

func TestTheApplyFormStaysOpenWhenAnotherTurnBecomesCurrent(t *testing.T) {
	for _, sz := range syncSizes {
		e := &applyEngine{}
		a := syncRig(t, e, sz.w, sz.h)
		openApply(t, a)
		landRead(a, "t1", a.readSeq, recordOf(a, "appliable"))
		a.Update(eventMsg{gen: a.gen, frame: chatFrame(t, 1, wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: "t2", SubmissionID: "s2", Preset: "review", ConversationID: "conv-1"})})
		if a.state.CurrentTurn != "t2" {
			t.Fatalf("the turn on screen is %q, want t2", a.state.CurrentTurn)
		}
		if a.applyForm == nil || a.applyForm.turn != "t1" {
			t.Fatal("the form did not stay open on its own turn")
		}
		wantView(t, a, "Apply change set cs1 of turn t1?")
		a.Update(a.checkBase("t1")())
		send, _ := splitSend(t, choose(t, a, applyChoiceApply), a)
		if send == nil {
			t.Fatalf("Apply sent nothing: %q", a.refusal)
		}
		a.Update(send())
		if ap, _ := e.sent(); len(ap) != 1 || ap[0] != "t1" {
			t.Fatalf("Apply sent %v, want t1", ap)
		}
	}
}

// A read left pending on the old connection never lands: reconnecting reads
// the open turn again even when no scope names it, so its change set settles.
func TestReconnectingReadsAnOpenTurnWhoseReadWasPending(t *testing.T) {
	for _, sz := range syncSizes {
		a := syncRig(t, &applyEngine{}, sz.w, sz.h)
		a.state.Scope, a.openTurns = nil, nil
		csEvent(a, "t1")
		old := a.readSeq
		// With no scope there is no changes tab: the change set's word is checked directly.
		if w := a.changeSetWord("t1"); w != stateRefreshing {
			t.Fatalf("the change set reads %q, want %q", w, stateRefreshing)
		}
		_, cmd := a.Update(connectedMsg{gen: a.gen, cl: a.cl, status: wire.StatusReply{TurnsOpen: []string{"t1"}}})
		if r := a.recSync["t1"]; r.began <= old || r.status != readPending {
			t.Fatalf("reconnecting began no read of the open turn: %+v after %d", r, old)
		}
		if !carriesRead(cmd, "t1", a.recSync["t1"].began) {
			t.Fatal("the read of the open turn was not returned")
		}
		landRead(a, "t1", a.recSync["t1"].began, recordOf(a, "appliable"))
		if w := a.changeSetWord("t1"); w != "" || a.state.Turns["t1"].ChangeSet.State != "appliable" {
			t.Fatalf("the change set reads %q, state %q; want settled appliable", w, a.state.Turns["t1"].ChangeSet.State)
		}
	}
}
