package engine

import (
	"testing"
	"time"
)

// The registry holds the turns that are open in submission order: a turn
// enters it when it opens and leaves it when it closes.
func TestRegistryFollowsOpen(t *testing.T) {
	e := &Engine{}
	a := &openTurn{id: "a"}
	if e.isOpen(nil) || e.isOpen(a) {
		t.Fatal("open before it entered the registry")
	}
	e.openLocked(a)
	if !e.isOpen(a) || len(e.turns) != 1 {
		t.Fatalf("after open: isOpen %v, %d entries", e.isOpen(a), len(e.turns))
	}
	e.closeLocked(a)
	if e.isOpen(a) || len(e.turns) != 0 {
		t.Fatalf("after close: isOpen %v, %d entries", e.isOpen(a), len(e.turns))
	}
}

// isOpen looks up its own turn in the registry: with two turns open both
// are open, and closing one leaves the other open.
func TestIsOpenAsksForItsOwnTurn(t *testing.T) {
	e := &Engine{}
	a, b := &openTurn{id: "a"}, &openTurn{id: "b"}
	e.openLocked(a)
	e.openLocked(b)
	if !e.isOpen(a) || !e.isOpen(b) {
		t.Fatalf("isOpen(a) %v, isOpen(b) %v, want both", e.isOpen(a), e.isOpen(b))
	}
	e.closeLocked(a)
	if e.isOpen(a) || !e.isOpen(b) {
		t.Fatalf("after closing a: isOpen(a) %v, isOpen(b) %v", e.isOpen(a), e.isOpen(b))
	}
	if len(e.turns) != 1 || e.turns[0] != b {
		t.Fatalf("registry = %v, want [b]", e.turns)
	}
}

// A deadline or tick callback armed for a turn that is no longer open does
// nothing, while another turn is open: it neither ends nor reports that
// turn, nor arms its next tick, and the selector's deadline leaves its timer
// alone.
func TestCallbacksActOnlyOnTheirTurn(t *testing.T) {
	e := &Engine{}
	// a is past its deadline, with attempt x pending past its own, and its
	// selector's deadline timer still armed.
	armed := true
	a := &openTurn{
		id:        "a",
		pending:   map[string]time.Time{"x": {}},
		selecting: &selection{stopDeadline: func() bool { armed = false; return true }},
	}
	b := &openTurn{id: "b"}
	e.openLocked(b)
	e.onTurnDeadline(a)
	e.onAttemptDeadline(a, "x")
	e.onTick(a)
	e.onSelectorDeadline(a)
	if a.stopTick != nil {
		t.Fatal("a tick was armed for a turn that is not open")
	}
	if a.selecting.stopDeadline == nil || !armed {
		t.Fatal("the selector deadline of a turn that is not open was handled")
	}
	if !e.isOpen(b) {
		t.Fatal("b is no longer open")
	}
}

// openByID finds a turn in the registry by its id, and finds nothing for a
// turn that has left it or was never in it.
func TestOpenByIDFindsOnlyRegisteredTurns(t *testing.T) {
	e := &Engine{}
	a, b := &openTurn{id: "a"}, &openTurn{id: "b"}
	e.openLocked(a)
	e.openLocked(b)
	if e.openByID("a") != a || e.openByID("b") != b {
		t.Fatalf("openByID(a) = %v, openByID(b) = %v", e.openByID("a"), e.openByID("b"))
	}
	if got := e.openByID("c"); got != nil {
		t.Fatalf("openByID(c) = %v, want nil", got)
	}
	e.closeLocked(a)
	if got := e.openByID("a"); got != nil {
		t.Fatalf("openByID(a) after close = %v, want nil", got)
	}
	if e.openByID("b") != b {
		t.Fatal("closing a lost b")
	}
}

// Closing a turn clears the slot it leaves in the registry's backing array,
// so an ended turn is not kept alive while the engine is idle.
func TestRegistryCloseReleasesTheTurn(t *testing.T) {
	e := &Engine{}
	a, b := &openTurn{id: "a"}, &openTurn{id: "b"}
	e.openLocked(a)
	e.openLocked(b)
	backing := e.turns[:cap(e.turns)]
	e.closeLocked(a)
	e.closeLocked(b)
	for i, o := range backing {
		if o != nil {
			t.Fatalf("backing array slot %d still holds %q", i, o.id)
		}
	}
}

// onlyOpen is the registry's only turn, and nothing when the registry is
// empty or holds more than one turn.
func TestOnlyOpenNamesTheOnlyTurn(t *testing.T) {
	e := &Engine{}
	if got := e.onlyOpen(); got != nil {
		t.Fatalf("onlyOpen of an empty registry = %v, want nil", got)
	}
	a, b := &openTurn{id: "a"}, &openTurn{id: "b"}
	e.openLocked(a)
	if got := e.onlyOpen(); got != a {
		t.Fatalf("onlyOpen with a open = %v, want a", got)
	}
	e.openLocked(b)
	if got := e.onlyOpen(); got != nil {
		t.Fatalf("onlyOpen with two open = %v, want nil", got)
	}
	e.closeLocked(a)
	if got := e.onlyOpen(); got != b {
		t.Fatalf("onlyOpen after closing a = %v, want b", got)
	}
}
