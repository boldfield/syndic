package tui

import (
	"errors"
	"reflect"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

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

// reconnectApp loses the connection and brings one up, as the run loop does.
func reconnectApp(t *testing.T, a *App) {
	t.Helper()
	a.reconnect()
	a.Update(connectedMsg{gen: a.gen, cl: dialApplyEngine(t, &applyEngine{}), status: wire.StatusReply{}})
}

// A /budget typed, sent and answered is not a read: it settles nothing, and
// the read of the last awaited turn, held, still ends the first load.
func TestFirstLoadBudgetReplySettlesNothing(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	a.state.CurrentTurn = "t2"
	typeRunes(a, "/budget")
	cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("/budget sent nothing")
	}
	runCmd(t, a, cmd)
	wantCount(t, a, 1, 2, true)
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	wantCount(t, a, 2, 2, false)
}

// Case 7: once ended, losing and regaining the connection begins nothing again.
func TestFirstLoadEndedStaysEndedAcrossReconnect(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	failRead(a, "t2", seq["t2"])
	wantCount(t, a, 2, 2, false)
	reconnectApp(t, a)
	wantCount(t, a, 2, 2, false)
	landRead(a, "t2", a.recSync["t2"].began, recordOf(a, "appliable"))
	wantCount(t, a, 2, 2, false)
	if !a.openedTurnRead("t2") {
		t.Fatal("a later read of the failed turn was not recorded")
	}
}

// Case 10: reopening a conversation whose records are already held awaits the
// new opening's own reads, not what is held.
func TestFirstLoadReopenWithRecordsHeld(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	first := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", first["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", first["t2"], recordOf(a, "appliable"))
	wantCount(t, a, 2, 2, false)
	again := openHeld(a, "convB", "t1", "t2")
	wantCount(t, a, 0, 2, true)
	if a.openedTurnRead("t1") {
		t.Fatal("a record held from the earlier opening counted as read")
	}
	landRead(a, "t1", first["t1"], recordOf(a, "appliable"))
	wantCount(t, a, 0, 2, true)
	landRead(a, "t1", again["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", again["t2"], recordOf(a, "appliable"))
	wantCount(t, a, 2, 2, false)
}

// Case 12: /new typed, and a reconnect before the held reply would have arrived.
func TestFirstLoadAbandonedByTypedNewAndReconnect(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	typeRunes(a, "/new")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.firstLoad == nil || a.firstLoad.state != firstLoadAbandoned {
		t.Fatalf("first load not recorded as abandoned: %+v", a.firstLoad)
	}
	wantCount(t, a, 0, 0, false)
	reconnectApp(t, a)
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	landRead(a, "t2", seq["t2"], recordOf(a, "appliable"))
	wantCount(t, a, 0, 0, false)
	if a.openedTurnRead("t1") {
		t.Fatal("a late reply of an abandoned first load counted")
	}
}

func TestFirstLoadAbandonedByReconnectBeforeNewOpening(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1")
	cmdNew(a, nil)
	reconnectApp(t, a)
	// The held reply of the old connection is dropped by its gen.
	a.Update(turnMsg{gen: a.gen - 1, id: "t1", seq: seq["t1"], turn: recordOf(a, "appliable")})
	wantCount(t, a, 0, 0, false)
}

// Deliverable 4: the /hide transition abandons a first load in progress.
func TestFirstLoadAbandonedByHideTransition(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	a.Update(hideReplyMsg{conv: "convB", hide: true, opening: a.opening, cl: a.cl,
		reply: wire.ConversationHiddenReply{ID: "convB", Hidden: true, Seq: 1}})
	if a.conversationID != "" {
		t.Fatalf("the hide did not leave the conversation: %q", a.conversationID)
	}
	wantCount(t, a, 0, 0, false)
	if a.firstLoad.state != firstLoadAbandoned {
		t.Fatal("first load not recorded as abandoned")
	}
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	wantCount(t, a, 0, 0, false)
}

// Cases 6 and 9 with the connection down: the connection coming up, through
// Update, begins one read per opened turn and the load ends when they land.
func TestFirstLoadConnectionDownThenUp(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	cl := a.cl
	a.cl = nil
	a.openConversation("convB", []string{"t1", "t2"})
	wantCount(t, a, 0, 2, true)
	before := a.readSeq
	a.Update(connectedMsg{gen: a.gen, cl: cl, status: wire.StatusReply{}})
	if a.readSeq-before != 2 {
		t.Fatalf("connecting began %d reads, want one per opened turn", a.readSeq-before)
	}
	landRead(a, "t1", a.recSync["t1"].began, recordOf(a, "appliable"))
	wantCount(t, a, 1, 2, true)
	landRead(a, "t2", a.recSync["t2"].began, recordOf(a, "appliable"))
	wantCount(t, a, 2, 2, false)
}

// Case 9: a new conversation with the connection down begins no first load,
// and the connection coming up begins none.
func TestFirstLoadNewConversationWithConnectionDown(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	cl := a.cl
	a.cl = nil
	typeRunes(a, "/new")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	wantCount(t, a, 0, 0, false)
	a.Update(connectedMsg{gen: a.gen, cl: cl, status: wire.StatusReply{}})
	wantCount(t, a, 0, 0, false)
}

// A reconnect partway through, after one opened turn settled, keeps it
// settled; the replacement reads settle the rest and the first read's late
// reply, of the earlier connection, counts for nothing.
func TestFirstLoadReconnectPartwayKeepsSettled(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	oldGen := a.gen
	reconnectApp(t, a)
	wantCount(t, a, 1, 2, true)
	if a.recSync["t2"].began <= seq["t2"] {
		t.Fatal("the reconnect began no replacement read of the awaited turn")
	}
	a.Update(turnMsg{gen: oldGen, id: "t2", seq: seq["t2"], turn: recordOf(a, "appliable")})
	wantCount(t, a, 1, 2, true)
	landRead(a, "t2", a.recSync["t2"].began, recordOf(a, "appliable"))
	wantCount(t, a, 2, 2, false)
}

// A failed read that fails either check, the connection's or readLands's,
// settles nothing; one that passes both settles.
func TestFirstLoadObsoleteFailureSettlesNothing(t *testing.T) {
	a := syncRig(t, &applyEngine{}, 100, 30)
	seq := openHeld(a, "convB", "t1", "t2")
	landRead(a, "t1", seq["t1"], recordOf(a, "appliable"))
	// Superseded by a later read of the same turn: readLands drops it.
	later := a.beginReadSeq("t2")
	failRead(a, "t2", seq["t2"])
	wantCount(t, a, 1, 2, true)
	// A failure of an earlier connection: the generation check drops it.
	a.Update(turnMsg{gen: a.gen - 1, id: "t2", seq: later, err: errors.New("read failed")})
	wantCount(t, a, 1, 2, true)
	failRead(a, "t2", later)
	wantCount(t, a, 2, 2, false)
}
