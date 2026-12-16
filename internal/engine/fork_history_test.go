package engine_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// v24 delta section 3 (amendments 2 and 3, "What does not follow a fork") and
// section 6, cases 9, 10, 17, 18, 20 and 21: a submit to a child sees its
// line, and nothing of the parent after the fork point.

// forkOf creates a child of the turn and returns its conversation id.
func forkOf(t *testing.T, h *enginetest.Harness, creationID, turnID string) string {
	t.Helper()
	reply, err := h.Engine.CreateConversation(engine.ConversationCreation{CreationID: creationID, FromTurn: &turnID})
	if err != nil {
		t.Fatalf("fork at %s: %v", turnID, err)
	}
	return reply.ConversationID
}

// soloEntry is the history entry a solo turn of soloScriptN carries.
func soloEntry(id, input, answer string) history.Turn {
	return history.Turn{ID: id, State: engine.StateSoloComplete, Input: []byte(input), Answer: []byte(answer), Label: "unreviewed (solo)"}
}

// wantHistory asserts the turn's context hash is the hash of a document built
// here from exactly the entries, that the stored document has its bytes, and
// that the author's request carried every included input and no other.
func wantHistory(t *testing.T, h *enginetest.Harness, reply wire.SubmitReply, request int, included []history.Turn, excluded ...string) {
	t.Helper()
	want := history.NewV3()
	for _, e := range included {
		if err := want.AddTurn(e); err != nil {
			t.Fatal(err)
		}
	}
	if reply.ContextHash != want.Hash() {
		t.Fatalf("context hash = %q, want %q (turns %d)", reply.ContextHash, want.Hash(), len(included))
	}
	stored, err := h.Store.HistoryDocument(reply.ContextHash)
	if err != nil || string(stored) != string(want.Bytes()) {
		t.Fatalf("stored document differs: %v\n%s\nwant\n%s", err, stored, want.Bytes())
	}
	var sent strings.Builder
	for _, m := range h.Adapters["author"].Calls()[request].Request.Messages {
		sent.WriteString(m.Content)
		sent.WriteString("\n")
	}
	for _, e := range included {
		if !strings.Contains(sent.String(), string(e.Input)) || !strings.Contains(sent.String(), string(e.Answer)) {
			t.Fatalf("author request lacks turn %s", e.ID)
		}
	}
	for _, s := range excluded {
		if strings.Contains(sent.String(), s) {
			t.Fatalf("author request holds %q", s)
		}
	}
}

// Cases 9, 10 and 20, and the nested case: a fork of a fork.
func TestForkHistoryFollowsTheLine(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("ANS-A1", "ANS-A2", "ANS-A3", "ANS-C1", "ANS-P4", "ANS-C2", "ANS-G1", "ANS-G2", "ANS-G3"))
	t1 := submitSolo(t, h, soloIn("s1", "IN-Q1", nil))
	parent := t1.ConversationID
	t2 := submitSolo(t, h, soloIn("s2", "IN-Q2", &parent))
	t3 := submitSolo(t, h, soloIn("s3", "IN-Q3", &parent))
	e1, e2, e3 := soloEntry(t1.TurnID, "IN-Q1", "ANS-A1"), soloEntry(t2.TurnID, "IN-Q2", "ANS-A2"), soloEntry(t3.TurnID, "IN-Q3", "ANS-A3")

	// Case 9: a child forked at turn 2 sees 1 and 2 and not 3.
	child := forkOf(t, h, "c", t2.TurnID)
	c1 := submitSolo(t, h, soloIn("sc1", "IN-C1", &child))
	wantHistory(t, h, c1, 3, []history.Turn{e1, e2}, "IN-Q3", "ANS-A3")
	ec1 := soloEntry(c1.TurnID, "IN-C1", "ANS-C1")

	// Case 10: the parent still sees 1, 2, 3 and not the child's turn; the
	// child's next turn sees 1, 2 and its own first.
	p4 := submitSolo(t, h, soloIn("sp4", "IN-P4", &parent))
	wantHistory(t, h, p4, 4, []history.Turn{e1, e2, e3}, "IN-C1", "ANS-C1")
	c2 := submitSolo(t, h, soloIn("sc2", "IN-C2", &child))
	wantHistory(t, h, c2, 5, []history.Turn{e1, e2, ec1}, "IN-Q3", "ANS-A3", "IN-P4")

	// Nested: a fork of the child at its first turn has the line 1, 2, c1.
	grand := forkOf(t, h, "g", c1.TurnID)
	g1 := submitSolo(t, h, soloIn("sg1", "IN-G1", &grand))
	wantHistory(t, h, g1, 6, []history.Turn{e1, e2, ec1}, "IN-C2", "IN-Q3", "IN-P4")
	eg1 := soloEntry(g1.TurnID, "IN-G1", "ANS-G1")

	// Case 20: context_from_turn names an inherited turn, at either depth, or
	// an own turn, and drops exactly the turns of the line before it.
	trim := func(id, input, from string, want []history.Turn, request int) {
		t.Helper()
		req := soloIn(id, input, &grand)
		req.ContextFromTurn = &from
		wantHistory(t, h, submitSolo(t, h, req), request, want)
	}
	trim("sg2", "IN-G2", t2.TurnID, []history.Turn{e2, ec1, eg1}, 7)
	eg2 := soloEntry(mustTurn(t, h, "sg2"), "IN-G2", "ANS-G2")
	trim("sg3", "IN-G3", c1.TurnID, []history.Turn{ec1, eg1, eg2}, 8)

	// A parent's turn after the fork point, the child's own later turn, a
	// turn of the parent's after the first fork, and an unknown id are not
	// turns of the grandchild's line.
	for _, id := range []string{t3.TurnID, p4.TurnID, c2.TurnID, "no-such-turn"} {
		before := turnCount(t, h, grand)
		req := soloIn("bad-"+id, "q", &grand)
		req.ContextFromTurn = &id
		_, err := h.Engine.Submit(req)
		we := wantRefusal(t, err, wire.ErrorCodeBadRequest)
		if we.Detail == nil || *we.Detail != "unknown_context_from_turn" {
			t.Fatalf("context_from_turn %s: detail = %v", id, we.Detail)
		}
		if turnCount(t, h, grand) != before {
			t.Fatalf("refused submit of %s wrote a turn", id)
		}
	}
	// The same refusal in the child: the parent's turn 3 is past its fork point.
	req := soloIn("bad-child", "q", &child)
	req.ContextFromTurn = &t3.TurnID
	_, err := h.Engine.Submit(req)
	if we := wantRefusal(t, err, wire.ErrorCodeBadRequest); we.Detail == nil || *we.Detail != "unknown_context_from_turn" {
		t.Fatalf("detail = %v", we.Detail)
	}
}

// Case 17: a child forked at or after a file-tainted turn has every turn
// file-tainted, whatever context_from_turn is; a child forked before the
// parent's first tainted turn is not tainted by it; and a fork of a tainted
// child is tainted.
func TestForkTaintFollowsTheLine(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2", "a3", "u1", "w1", "t1", "g1", "w2", "t2", "g2", "x1", "x2"))
	t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
	parent := t1.ConversationID
	t2 := submitSolo(t, h, soloIn("s2", "q2", &parent))
	if err := h.Store.SetTurnFileTainted(t2.TurnID, true); err != nil {
		t.Fatal(err)
	}
	t3 := submitSolo(t, h, soloIn("s3", "q3", &parent))

	// Before the first tainted turn: the tainted turn is not in the line.
	early := forkOf(t, h, "early", t1.TurnID)
	if u := submitSolo(t, h, soloIn("su", "qu", &early)); tainted(t, h, u.TurnID) {
		t.Fatal("a child forked before the first tainted turn is tainted")
	}

	// At the tainted turn, and after it, with and without a trim past it.
	for _, from := range []string{t2.TurnID, t3.TurnID} {
		child := forkOf(t, h, "late-"+from, from)
		whole := submitSolo(t, h, soloIn("w-"+from, "q", &child))
		if !tainted(t, h, whole.TurnID) {
			t.Fatalf("a child forked at %s is not tainted", from)
		}
		own := whole.TurnID
		req := soloIn("t-"+from, "q", &child)
		req.ContextFromTurn = &own
		trimmed := submitSolo(t, h, req)
		if !tainted(t, h, trimmed.TurnID) {
			t.Fatalf("context_from_turn past the tainted turn cleared the taint of a child forked at %s", from)
		}
		// A fork of the tainted child, at its own untainted-by-flag turn.
		grand := forkOf(t, h, "grand-"+from, own)
		if g := submitSolo(t, h, soloIn("g-"+from, "q", &grand)); !tainted(t, h, g.TurnID) {
			t.Fatal("a fork of a tainted child is not tainted")
		}
	}
}

// Case 17, last clause: a submit of a tainted child under a preset that v5's
// egress rule refuses is refused egress, with context_from_turn past the
// tainted turn as well, while an untainted child of the same parent is
// accepted.
func TestForkTaintedChildIsRefusedEgress(t *testing.T) {
	h := newEgressHarness(t, egressRoster(t), map[string][]fake.Step{
		"author":   {enginetest.Reply("a0"), enginetest.Reply("a1"), enginetest.Reply("a2"), enginetest.Reply("a3")},
		"reviewer": {approveStep()},
	})
	clean := submitSolo(t, h, presetIn("clean", "solo", nil))
	conv := clean.ConversationID
	read := submitSolo(t, h, presetIn("read", "reader", &conv))
	if !tainted(t, h, read.TurnID) {
		t.Fatal("a turn that ran with read is not tainted")
	}

	child := forkOf(t, h, "tainted", read.TurnID)
	own := submitSolo(t, h, presetIn("own", "solo", &child))
	whole := presetIn("whole", "review", &child)
	_, err := h.Engine.Submit(whole)
	wantEgress(t, err, "reviewer", config.EgressRouteHistory)
	trim := presetIn("trim", "review", &child)
	trim.ContextFromTurn = &own.TurnID
	_, err = h.Engine.Submit(trim)
	wantEgress(t, err, "reviewer", config.EgressRouteHistory)
	if n := turnCount(t, h, child); n != 1 {
		t.Fatalf("child turns = %d after refusals, want 1", n)
	}

	untainted := forkOf(t, h, "untainted", clean.TurnID)
	reply, err := h.Engine.Submit(presetIn("ok", "review", &untainted))
	if err != nil {
		t.Fatalf("review preset in a child forked before the tainted turn: %v", err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
}

// Case 18: a parent's change set applied after the fork reads applied in the
// child's next history, and the document stored for the child's earlier turn
// is unchanged by it.
func TestForkHistoryReadsAChangeSetAppliedAfterTheFork(t *testing.T) {
	h := enginetest.New(t, toolRoster("5"), applyScripts(approveStep(), enginetest.Reply("c1"), enginetest.Reply("c2")))
	dir := workspaceDir(t)
	src, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, src.TurnID, engine.StateApproved, "all_approved")
	child := forkOf(t, h, "c", src.TurnID)

	first := submitSolo(t, h, soloIn("sc1", "qc1", &child))
	before, err := h.Store.HistoryDocument(first.ContextHash)
	if err != nil || !strings.Contains(string(before), "not applied") {
		t.Fatalf("first document: %v\n%s", err, before)
	}
	if _, err := h.Engine.Apply(src.TurnID); err != nil {
		t.Fatal(err)
	}
	second := submitSolo(t, h, soloIn("sc2", "qc2", &child))
	after, err := h.Store.HistoryDocument(second.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "not applied") || !strings.Contains(string(after), "applied") || !strings.Contains(string(after), "n1.txt") {
		t.Fatalf("second document does not read the change set as applied:\n%s", after)
	}
	again, err := h.Store.HistoryDocument(first.ContextHash)
	if err != nil || string(again) != string(before) {
		t.Fatalf("the stored document of the earlier turn changed: %v", err)
	}
	if row, err := h.Store.GetTurn(first.TurnID); err != nil || row.ContextHash == nil || *row.ContextHash != first.ContextHash {
		t.Fatalf("earlier turn's context hash = %v, %v", row, err)
	}
}

// Case 18, second clause: an inherited incomplete turn overridden after the
// fork reads as overridden in the child's next history.
func TestForkHistoryReadsAnOverrideAfterTheFork(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply("c1"), enginetest.Reply("c2")},
		"reviewer": {blockStep("b1")},
	})
	preset := "review"
	src, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q1", Preset: &preset})
	if err != nil {
		t.Fatal(err)
	}
	if row := waitEnded(t, h, src.TurnID); row.TerminalState != engine.StateIncomplete || row.CandidateID == "" {
		t.Fatalf("source ended %q with candidate %q", row.TerminalState, row.CandidateID)
	}
	child := forkOf(t, h, "c", src.TurnID)

	first := submitSolo(t, h, soloIn("sc1", "qc1", &child))
	before, err := h.Store.HistoryDocument(first.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(before), "incomplete") {
		t.Fatalf("first document does not read the source as incomplete:\n%s", before)
	}
	if err := h.Engine.Override(src.TurnID, "false alarm"); err != nil {
		t.Fatal(err)
	}
	second := submitSolo(t, h, soloIn("sc2", "qc2", &child))
	after, err := h.Store.HistoryDocument(second.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "human override") || strings.Contains(string(after), "no approved answer (incomplete)") {
		t.Fatalf("second document does not read the source as overridden:\n%s", after)
	}
	again, err := h.Store.HistoryDocument(first.ContextHash)
	if err != nil || string(again) != string(before) {
		t.Fatalf("the stored document of the earlier turn changed: %v", err)
	}
}

// Case 21: a retry submitted to the child that names an inherited turn is
// refused as v23 refuses a source of another conversation, and writes nothing.
func TestForkRetryOfAnInheritedTurnIsRefused(t *testing.T) {
	h, _, src := retrySource(t)
	child := forkOf(t, h, "c", src.TurnID)
	counts := tableCounts(t, h)
	req := retryReq("r1", src.TurnID)
	req.ConversationID = &child
	_, err := h.Engine.Submit(req)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBadRequest, "retry_member:conversation_id")
	wantNoSubmission(t, h, "r1")
	wantUnchanged(t, h, counts)
}

// Deliverable 3: a parent's change set discarded after the fork reads as
// discarded in the child's next history; the earlier document is unchanged.
func TestForkHistoryReadsAChangeSetDiscardedAfterTheFork(t *testing.T) {
	h := enginetest.New(t, toolRoster("5"), applyScripts(approveStep(), enginetest.Reply("c1"), enginetest.Reply("c2")))
	dir := workspaceDir(t)
	src, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, src.TurnID, engine.StateApproved, "all_approved")
	child := forkOf(t, h, "c", src.TurnID)

	first := submitSolo(t, h, soloIn("sc1", "qc1", &child))
	before, err := h.Store.HistoryDocument(first.ContextHash)
	if err != nil || !strings.Contains(string(before), "not applied") {
		t.Fatalf("first document: %v\n%s", err, before)
	}
	if _, err := h.Engine.Discard(src.TurnID); err != nil {
		t.Fatal(err)
	}
	second := submitSolo(t, h, soloIn("sc2", "qc2", &child))
	after, err := h.Store.HistoryDocument(second.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) == string(before) || !strings.Contains(string(after), "changes 9\ndiscarded\n") || strings.Contains(string(before), "discarded") {
		t.Fatalf("second document does not read the change set as discarded:\n%s", after)
	}
	again, err := h.Store.HistoryDocument(first.ContextHash)
	if err != nil || string(again) != string(before) {
		t.Fatalf("the stored document of the earlier turn changed: %v", err)
	}
}

// Deliverable 5: creating a child is never refused for size; the history bound
// applies to the line when the child is submitted to.
func TestForkContextBoundAppliesToTheLineNotToCreation(t *testing.T) {
	huge := strings.Repeat("a", 40000)
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN(huge), enginetest.WithContextBound("author", 30000))
	src := submitSolo(t, h, soloIn("s1", "q1", nil))
	child := forkOf(t, h, "c", src.TurnID)
	_, err := h.Engine.Submit(soloIn("sc1", "qc1", &child))
	we := wantBudgetError(t, err, "context")
	if we.Participant == nil || *we.Participant != "author" || we.Admission == nil || we.Limit == nil || *we.Admission <= *we.Limit {
		t.Fatalf("error = %+v", we)
	}
	if n := turnCount(t, h, child); n != 0 {
		t.Fatalf("the refused submit left %d own turns", n)
	}
}

// v3 history document of a root's second turn, as the engine rendered it
// before the line was read. Fixed bytes; the turn id is normalised.
const rootHistoryGolden = "testdata/root_history_v3.golden"

// Deliverable 7: a conversation with no fork point renders as before. The
// document of a root's second turn matches the committed bytes, with the turn
// id normalised to TURN1 (the length prefix stays 32). The hash is pinned by
// TestRootHistoryHashIsTheHashOfItsBytes, which asserts context_hash is the
// sha256 of those stored bytes.
func TestRootHistoryBytesAreUnchanged(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := t1.ConversationID
	t2 := submitSolo(t, h, soloIn("s2", "q2", &conv))
	doc, err := h.Store.HistoryDocument(t2.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(string(doc), t1.TurnID, "TURN1")
	want, err := os.ReadFile(rootHistoryGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("root history changed:\n%s\nwant\n%s", got, want)
	}
}

// The context hash is the sha256 of the stored document's bytes; with the
// golden pinning those bytes, the hash is pinned too.
func TestRootHistoryHashIsTheHashOfItsBytes(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := t1.ConversationID
	t2 := submitSolo(t, h, soloIn("s2", "q2", &conv))
	doc, err := h.Store.HistoryDocument(t2.ContextHash)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(doc)
	if hex.EncodeToString(sum[:]) != t2.ContextHash {
		t.Fatalf("context hash %q is not the hash of the document", t2.ContextHash)
	}
}
