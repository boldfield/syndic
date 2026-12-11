package tui

import (
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// openHeld opens a conversation as /switch does, with every read held; it
// returns the sequence each turn's read was begun under.
func openHeld(a *App, conv string, turns ...string) map[string]int {
	ids := make([]wire.ConversationTurnSummary, 0, len(turns))
	for _, t := range turns {
		ids = append(ids, wire.ConversationTurnSummary{ID: t, State: "approved"})
	}
	a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: conv, Turns: ids}})
	seqs := map[string]int{}
	for _, t := range turns {
		seqs[t] = a.recSync[t].began
	}
	return seqs
}

func wantCount(t *testing.T, a *App, k, n int, running bool) {
	t.Helper()
	gk, gn := a.firstLoadCount()
	if gk != k || gn != n || a.firstLoadInProgress() != running {
		t.Fatalf("first load: %d of %d in progress %v; want %d of %d, %v", gk, gn, a.firstLoadInProgress(), k, n, running)
	}
}

func TestFirstLoadCountsRepliesAndEndsOnce(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2", "t3")
	wantCount(t, a, 0, 3, true)
	if !reflect.DeepEqual(a.openedTurns(), []string{"t1", "t2", "t3"}) {
		t.Fatalf("opened turns %v", a.openedTurns())
	}
	landRead(a, "t3", seq["t3"], recordOf(a, "appliable"))
	wantCount(t, a, 1, 3, true)
	failRead(a, "t1", seq["t1"])
	wantCount(t, a, 2, 3, true)
	if a.openedTurnRead("t1") || !a.openedTurnRead("t3") {
		t.Fatal("the read of a record is decided from the result")
	}
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	wantCount(t, a, 3, 3, false)
	// A later read, success or failure, begins nothing again and only raises.
	a.beginRead("t2")
	wantCount(t, a, 3, 3, false)
	landRead(a, "t1", a.beginReadSeq("t1"), recordOf(a, "appliable"))
	wantCount(t, a, 3, 3, false)
	if !a.openedTurnRead("t1") {
		t.Fatal("a later successful read of a failed turn was not recorded")
	}
}

func TestFirstLoadLateTurnWithoutSequenceOrNonRead(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	openHeld(a, "convB", "t1")
	// /budget's request carries no read sequence and settles nothing.
	landRead(a, "t1", 0, recordOf(a, "appliable"))
	wantCount(t, a, 0, 1, true)
}

func TestFirstLoadSecondReadOfAnAwaitedTurn(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	second := a.beginReadSeq("t1")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	wantCount(t, a, 0, 2, true)
	landRead(a, "t1", second, recordOf(a, "appliable"))
	wantCount(t, a, 1, 2, true)
}

func TestFirstLoadRefreshOfASettledTurnDoesNotLowerK(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	refresh := a.beginReadSeq("t1")
	wantCount(t, a, 1, 2, true)
	landRead(a, "t1", refresh, recordOf(a, "appliable"))
	wantCount(t, a, 1, 2, true)
}

func TestFirstLoadSecondOpeningCountsOnlyItsOwnReads(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	first := openHeld(a, "convA", "t1", "t2")
	second := openHeld(a, "convB", "t2", "t3")
	wantCount(t, a, 0, 2, true)
	landRead(a, "t1", first["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", first["t2"], recordOf(a, "appliable"))
	wantCount(t, a, 0, 2, true)
	landRead(a, "t2", second["t2"], recordOf(a, "appliable"))
	wantCount(t, a, 1, 2, true)
	// Reopening the same conversation awaits that opening's own reads.
	again := openHeld(a, "convB", "t2", "t3")
	landRead(a, "t3", second["t3"], recordOf(a, "appliable"))
	wantCount(t, a, 0, 2, true)
	landRead(a, "t3", again["t3"], recordOf(a, "appliable"))
	landRead(a, "t2", again["t2"], recordOf(a, "appliable"))
	wantCount(t, a, 2, 2, false)
}

func TestFirstLoadNewConversationAbandonsAndBeginsNone(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	cmdNew(a, nil)
	wantCount(t, a, 0, 0, false)
	// The held reply arrives late.
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	wantCount(t, a, 0, 0, false)
	if a.openedTurnRead("t1") {
		t.Fatal("a late reply of an abandoned first load counted")
	}
}

func TestFirstLoadEmptyOpeningBeginsNone(t *testing.T) {
	for _, down := range []bool{false, true} {
		a := syncRig(t, &applyEngine{}, 100, 30)
		if down {
			a.cl = nil
		}
		a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "convE"}})
		wantCount(t, a, 0, 0, false)
	}
}

func TestFirstLoadOpenedWithTheConnectionDown(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	cl := a.cl
	a.cl = nil
	a.openConversation("convB", []string{"t1", "t2"})
	wantCount(t, a, 0, 2, true)
	a.cl = cl
	cmds := a.beginScopeReads()
	if len(cmds) != 2 {
		t.Fatalf("reads begun at connection: %d, want one per opened turn", len(cmds))
	}
	landRead(a, "t1", a.recSync["t1"].began, recordOf(a, "appliable"))
	wantCount(t, a, 1, 2, true)
	// A reconnect partway keeps what settled.
	a.beginScopeReads()
	wantCount(t, a, 1, 2, true)
	landRead(a, "t2", a.recSync["t2"].began, recordOf(a, "appliable"))
	wantCount(t, a, 2, 2, false)
}

// beginReadSeq begins a read of the turn and returns its sequence.
func (a *App) beginReadSeq(turn string) int {
	a.beginRead(turn)
	return a.readSeq
}
