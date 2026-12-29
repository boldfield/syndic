package engine_test

import (
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The callbacks armed for a turn act on that turn because the registry holds
// it, not because e.open names it. Each test below runs a real turn with the
// fake adapter, takes e.open away while the turn stays in the registry, and
// fires the armed callback through the fake clock. A callback that asked
// e.open would do nothing and the test would fail.

// The turn deadline ends a registered turn that e.open does not name.
func TestTurnDeadlineEndsTheRegisteredTurn(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	h := enginetest.New(t, schedRoster("100s", "100s", []reviewer{{"r1", "p"}}, nil, ""), approvers("r1"))
	release := h.Hold("r1")
	turnID := submitReview(t, h, "s1")
	waitCount(t, h, wire.EventKindAttemptBegun, 2)

	h.Engine.ForgetOpenPointer()
	if ids, open := h.Engine.OpenRegistry(); len(ids) != 1 || ids[0] != turnID || open != "" {
		t.Fatalf("registry %v, e.open %q, want [%s] and none", ids, open, turnID)
	}
	h.Clock.Advance(101 * time.Second)
	wantEnd(t, h, turnID, engine.StateIncomplete, "deadline:turn")
	if ids, open := h.Engine.OpenRegistry(); len(ids) != 0 || open != "" {
		t.Fatalf("after the end: registry %v, e.open %q, want both empty", ids, open)
	}
	release()
}

// The attempt deadline ends a registered turn that e.open does not name.
func TestAttemptDeadlineEndsTheRegisteredTurn(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	scripts := map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}
	h := enginetest.New(t, schedRoster("60s", "900s", []reviewer{{"r1", "p"}}, nil, ""), scripts)
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	attemptID := attemptsOf(h, reply.TurnID, "author")[0]

	h.Engine.ForgetOpenPointer()
	h.Clock.Advance(61 * time.Second)
	wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "deadline:attempt:"+attemptID)
	release()
}

// The tick reports the remaining time of a registered turn that e.open does
// not name, and arms the next report.
func TestTickReportsTheRegisteredTurn(t *testing.T) {
	t.Cleanup(engine.DisableDelivery())
	scripts := map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}
	h := enginetest.New(t, schedRoster("60s", "900s", []reviewer{{"r1", "p"}}, nil, ""), scripts)
	release := h.Hold("author")
	reply, err := h.Engine.Submit(soloReq("s1"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)

	h.Engine.ForgetOpenPointer()
	before := countEvents(h, wire.EventKindDeadline)
	h.Clock.Advance(time.Second)
	first := countEvents(h, wire.EventKindDeadline)
	if first <= before {
		t.Fatalf("deadline events %d after the tick, want more than %d", first, before)
	}
	h.Clock.Advance(time.Second)
	if second := countEvents(h, wire.EventKindDeadline); second <= first {
		t.Fatalf("deadline events %d after the second tick, want more than %d: the tick was not re-armed", second, first)
	}
	if row, err := h.Store.GetTurn(reply.TurnID); err != nil || row.TerminalState != "" {
		t.Fatalf("turn ended: %+v, err %v", row, err)
	}
	release()
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
}

// The selector's deadline chooses the fallback for a registered turn that
// e.open does not name.
func TestSelectorDeadlineChoosesTheFallbackForTheRegisteredTurn(t *testing.T) {
	scripts := withSelectorSteps(reviewScripts(approveStep()), selectorAnswer("solo", "late but valid"))
	h := enginetest.New(t, selectorRoster("", ""), scripts, enginetest.CancelUnconfirmed())
	release := h.Hold("author")
	reply, err := h.Engine.Submit(selectReq("s1", "q"))
	if err != nil {
		t.Fatal(err)
	}
	waitCount(t, h, wire.EventKindAttemptBegun, 1)

	h.Engine.ForgetOpenPointer()
	h.Clock.Advance(9 * time.Second)
	waitFor(t, "the fallback", func() bool { return hasSelection(t, h, reply.TurnID) })
	sel := selectionOf(t, h, reply.TurnID)
	if sel.Preset != "review" || sel.By != "fallback" || sel.Cause != "deadline" {
		t.Fatalf("selection = %+v, want the fallback with the cause deadline", sel)
	}
	release()
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
}
