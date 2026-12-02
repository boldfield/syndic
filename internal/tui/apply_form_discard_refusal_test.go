package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func TestApplyFormDiscardNamesTheChangeSetStateWhenItIsNoLongerDiscardable(t *testing.T) {
	e := &applyEngine{}
	a, _ := applyRig(t, e)
	openApply(t, a)
	ti := a.state.Turns["t1"]
	ti.ChangeSet.State = "applied"
	a.state.Turns["t1"] = ti

	if cmd := a.applyChoice(applyChoiceDiscard); cmd != nil {
		t.Error("Discard sent a request for a change set that is applied")
	}
	if want := "change set cs1 is applied; nothing to discard"; a.refusal != want {
		t.Errorf("refusal = %q, want %q", a.refusal, want)
	}
	if a.applyForm != nil {
		t.Error("the form is still open")
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("sent apply %v discard %v", ap, di)
	}
}

func TestApplyFormDiscardNamesTheEffectSetStateWhenItIsNoLongerDiscardable(t *testing.T) {
	e := &applyEngine{}
	a, _ := applyRig(t, e)
	openApply(t, a)
	ti := a.state.Turns["t1"]
	ti.ChangeSet = nil
	ti.Effects = []wire.EffectResult{{EffectID: "e1", State: "applied"}}
	ti.EffectsState = "applied"
	a.state.Turns["t1"] = ti
	a.applyForm.changeSet = changeSetID(ti)

	if cmd := a.applyChoice(applyChoiceDiscard); cmd != nil {
		t.Error("Discard sent a request for an effect set that is applied")
	}
	if want := "effect set is applied; nothing to discard"; a.refusal != want {
		t.Errorf("refusal = %q, want %q", a.refusal, want)
	}
	if a.applyForm != nil {
		t.Error("the form is still open")
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("sent apply %v discard %v", ap, di)
	}
}

func TestApplyFormDiscardSentBeforeTheAppliedStateArrivedShowsTheEnginesRefusalInWords(t *testing.T) {
	e := &applyEngine{refuseDiscard: "applied"}
	a, _ := applyRig(t, e)
	openApply(t, a)

	send, seq := splitSend(t, a.applyChoice(applyChoiceDiscard), a)
	if send == nil {
		t.Fatalf("Discard sent nothing; refusal %q", a.refusal)
	}
	msg := send()
	if _, di := e.sent(); len(di) != 1 {
		t.Fatalf("discards sent = %v, want one", di)
	}
	landRead(a, "t1", seq, recordOf(a, "applied"))
	a.Update(msg)
	// "Refusals in words": the sentence comes from the record once it settles,
	// not from the refusal's detail.
	landRead(a, "t1", a.readSeq, recordOf(a, "applied"))
	if got := flat(strings.Join(a.panel, " ") + " " + a.refusal); !strings.Contains(got, "change set cs1 is applied; nothing to discard") {
		t.Errorf("refusal %q, panel %q lacks the state in words", a.refusal, a.panel)
	}
}
