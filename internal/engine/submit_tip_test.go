package engine_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the lines of section 5 of docs/design/v28-delta-submit-tip.md that
// TP-04 owns: the tip test of a submit that is not a retry, and require_tip in
// the request identity.

func tipReq(id, input string, conv, tip *string) wire.SubmitRequest {
	req := soloIn(id, input, conv)
	req.RequireTip = tip
	return req
}

func wantTipChanged(t *testing.T, err error, tip string) {
	t.Helper()
	we := wantRefusal(t, err, wire.ErrorCodeTipChanged)
	switch {
	case tip == "" && we.Tip != nil:
		t.Fatalf("tip_changed names tip %q, want none", *we.Tip)
	case tip != "" && (we.Tip == nil || *we.Tip != tip):
		t.Fatalf("tip_changed names tip %v, want %s", we.Tip, tip)
	}
}

// Lines 1, 2, 3, 4, 11 and 14, and line 7 for the refusals: each refusal
// writes nothing and dispatches nothing.
func TestSubmitTipAdmitsAndRefuses(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2", "a3", "a4", "a5"))

	// Line 2, first case: the empty string with no conversation_id.
	first := submitSolo(t, h, tipReq("s1", "q1", nil, strRef("")))
	conv := first.ConversationID

	refused := func(name string, req wire.SubmitRequest, tip string) {
		t.Helper()
		counts, calls := tableCounts(t, h), dispatchCount(h)
		_, err := h.Engine.Submit(req)
		wantTipChanged(t, err, tip)
		wantUnchanged(t, h, counts)
		wantNoSubmission(t, h, req.SubmissionID)
		if dispatchCount(h) != calls {
			t.Fatalf("%s: a refused submit dispatched", name)
		}
	}
	// Line 2, second case.
	refused("empty with a turn", tipReq("r1", "q", &conv, strRef("")), first.TurnID)
	// Line 3: no turn at all.
	refused("no turn", tipReq("r2", "q", &conv, strRef("no-such-turn")), first.TurnID)
	// Line 10: U+FFFD passes the tests of form and is refused.
	refused("fffd", tipReq("r3", "q", &conv, strRef("�")), first.TurnID)
	// Line 4: a new conversation has no tip.
	refused("new conversation", tipReq("r4", "q", nil, strRef(first.TurnID)), "")
	// Selected submit takes the test before submitSelected.
	sel := tipReq("r5", "q", &conv, strRef("stale"))
	sel.Preset, sel.Select = nil, true
	refused("selected", sel, first.TurnID)

	// Line 1, with line 14: the history holds T and no turn after it.
	second, err := h.Engine.Submit(tipReq("s2", "q2", &conv, strRef(first.TurnID)))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, second.TurnID)
	wantHistory(t, h, second, 1, []history.Turn{soloEntry(first.TurnID, "q1", "a1")})
	if id, has := tipOfConversation(t, h, conv); !has || id != second.TurnID {
		t.Fatalf("tip = %q, %v; want the new turn", id, has)
	}

	// Line 3: a turn that is in the conversation and is not its last.
	refused("not last", tipReq("r6", "q", &conv, strRef(first.TurnID)), second.TurnID)

	// Another conversation's turn.
	other := submitSolo(t, h, soloIn("o1", "q", nil))
	refused("other conversation", tipReq("r7", "q", &conv, strRef(other.TurnID)), second.TurnID)

	// Line 11: an unknown conversation is not_found, as without the member.
	unknown := "no-such-conversation"
	counts := tableCounts(t, h)
	_, err = h.Engine.Submit(tipReq("u1", "q", &unknown, strRef("x")))
	if we := wantRefusal(t, err, wire.ErrorCodeNotFound); we.Detail == nil || *we.Detail != "conversation_unknown" {
		t.Fatalf("detail = %v", we.Detail)
	}
	wantUnchanged(t, h, counts)
}

func tipOfConversation(t *testing.T, h *enginetest.Harness, conv string) (id string, has bool) {
	t.Helper()
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		id, has, err = tx.ConversationTip(conv)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id, has
}

// Line 5: a child with no turn of its own has its fork point as its tip, and a
// child's turns are not in its parent's line.
func TestSubmitTipOfAChild(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2", "a3"))
	first := submitSolo(t, h, soloIn("s1", "q1", nil))
	child := forkOf(t, h, "c1", first.TurnID)

	counts := tableCounts(t, h)
	_, err := h.Engine.Submit(tipReq("r1", "q", &child, strRef("")))
	wantTipChanged(t, err, first.TurnID)
	wantUnchanged(t, h, counts)

	submitSoloIn := func(req wire.SubmitRequest) wire.SubmitReply {
		t.Helper()
		reply, err := h.Engine.Submit(req)
		if err != nil {
			t.Fatal(err)
		}
		waitEnded(t, h, reply.TurnID)
		return reply
	}
	inChild := submitSoloIn(tipReq("c2", "q2", &child, strRef(first.TurnID)))
	submitSoloIn(tipReq("p2", "q3", &first.ConversationID, strRef(first.TurnID)))
	if id, _ := tipOfConversation(t, h, child); id != inChild.TurnID {
		t.Fatalf("child tip = %s", id)
	}
}

// Line 6: the test is of identity and nothing else; an open tip named is then
// refused busy, and the turn before it is tip_changed naming the open turn.
func TestSubmitTipOpenTip(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	release := h.Hold("author")
	first, err := h.Engine.Submit(soloIn("s1", "q1", nil))
	if err != nil {
		t.Fatal(err)
	}
	conv := first.ConversationID

	_, err = h.Engine.Submit(tipReq("b1", "q", &conv, strRef(first.TurnID)))
	we := wantRefusal(t, err, wire.ErrorCodeBusy)
	if we.Detail == nil || *we.Detail != "turn" {
		t.Fatalf("busy detail = %v", we.Detail)
	}
	_, err = h.Engine.Submit(tipReq("b2", "q", &conv, strRef("before")))
	wantTipChanged(t, err, first.TurnID)
	release()
	waitEnded(t, h, first.TurnID)
}

// Line 8: the tests before the tip test win, and neither reply carries tip.
func TestSubmitTipOrder(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	first := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := first.ConversationID

	if _, err := h.Engine.CloseSubmission("gone"); err != nil {
		t.Fatal(err)
	}
	_, err := h.Engine.Submit(tipReq("gone", "q", &conv, strRef("stale")))
	if we := wantRefusal(t, err, wire.ErrorCodeSubmissionClosed); we.Tip != nil {
		t.Fatalf("submission_closed carries tip %q", *we.Tip)
	}

	req := tipReq("m1", "q", &conv, strRef("stale"))
	req.RequireManifestHash = strRef("sha256:other")
	_, err = h.Engine.Submit(req)
	if we := wantRefusal(t, err, wire.ErrorCodeConfigChanged); we.Tip != nil {
		t.Fatalf("configuration_changed carries tip %q", *we.Tip)
	}

	// The test comes before the validation of attachment paths and the
	// workspace test.
	bad := tipReq("a1", "q", &conv, strRef("stale"))
	bad.Attachments = []string{"../escape"}
	_, err = h.Engine.Submit(bad)
	wantTipChanged(t, err, first.TurnID)
}

// Deliverable 3: a conversation bound to another workspace takes the tip test
// first and workspace_mismatch after.
func TestSubmitTipBeforeWorkspaceMismatch(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	bound := soloIn("s1", "q1", nil)
	bound.Workspace = "/bound"
	first := submitSolo(t, h, bound)
	conv := first.ConversationID

	stale := tipReq("w1", "q", &conv, strRef("stale"))
	stale.Workspace = "/somewhere/else"
	counts := tableCounts(t, h)
	_, err := h.Engine.Submit(stale)
	wantTipChanged(t, err, first.TurnID)
	wantUnchanged(t, h, counts)

	match := tipReq("w2", "q", &conv, strRef(first.TurnID))
	match.Workspace = "/somewhere/else"
	_, err = h.Engine.Submit(match)
	_ = wantRefusal(t, err, wire.ErrorCodeWorkspaceMismatch)
	wantUnchanged(t, h, counts)
}

// Line 9 and the request identity: the member is in the hash; a request
// without it hashes as on main before this task.
func TestSubmitTipIdentityAndReplay(t *testing.T) {
	plain := soloIn("p1", "q", nil)
	got, err := engine.SubmissionHash(plain)
	if err != nil {
		t.Fatal(err)
	}
	const onMain = "f4ee26d523cb43d93006fefac4ad3b2e2892c6e6117255c215903f39def0690e"
	if got != onMain {
		t.Fatalf("hash without the member = %s, want %s", got, onMain)
	}
	withEmpty := plain
	withEmpty.RequireTip = strRef("")
	if h2, _ := engine.SubmissionHash(withEmpty); h2 == got {
		t.Fatal("the empty member does not change the hash")
	}
	legacyHash, err := engine.LegacySubmissionHash(plain)
	if err != nil {
		t.Fatal(err)
	}
	if legacyHash == got {
		t.Fatal("the legacy hash equals the full hash; the test below would prove nothing")
	}
	if ok, err := engine.ReplaysLegacy(plain, legacyHash); err != nil || !ok {
		t.Fatalf("replaysLegacy without the member = %v, %v; want true", ok, err)
	}
	// With the member the request is not the legacy one, even when the stored
	// hash is exactly the legacy hash of its other four members.
	if ok, err := engine.ReplaysLegacy(withEmpty, legacyHash); err != nil || ok {
		t.Fatalf("replaysLegacy with the member = %v, %v", ok, err)
	}

	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2", "a3"))
	req := tipReq("t1", "q1", nil, strRef(""))
	first := submitSolo(t, h, req)
	conv := first.ConversationID
	later, err := h.Engine.Submit(tipReq("t2", "q2", &conv, strRef(first.TurnID)))
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, later.TurnID)

	again, err := h.Engine.Submit(req)
	if err != nil || !reflect.DeepEqual(again, first) {
		t.Fatalf("replay = %+v, %v; want %+v", again, err, first)
	}
	// t2 replayed with its original conversation and its now-stale named tip.
	secondReq := tipReq("t2", "q2", &conv, strRef(first.TurnID))
	againLater, err := h.Engine.Submit(secondReq)
	if err != nil || !reflect.DeepEqual(againLater, later) {
		t.Fatalf("replay of t2 = %+v, %v; want %+v", againLater, err, later)
	}
	changed, removed := req, req
	changed.RequireTip = strRef("x")
	removed.RequireTip = nil
	for name, r := range map[string]wire.SubmitRequest{"changed": changed, "removed": removed} {
		_, err := h.Engine.Submit(r)
		if we := wantRefusal(t, err, wire.ErrorCodeSubmissionConflict); we.TurnID == nil || *we.TurnID != first.TurnID {
			t.Fatalf("%s: conflict = %+v", name, we)
		}
	}
	// Added to a replay of a submit made without it (line 15's second half:
	// a mis-cased member is no member, so it is the same request).
	noMember := soloIn("t3", "q3", nil)
	third := submitSolo(t, h, noMember)
	if again, err := h.Engine.Submit(noMember); err != nil || again.TurnID != third.TurnID {
		t.Fatalf("replay without the member = %+v, %v", again, err)
	}
	noMember.RequireTip = strRef("")
	_, err = h.Engine.Submit(noMember)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
}

// Deliverable 4: the second read of the tip, immediately before the insert,
// refuses tip_changed and writes nothing. Under the engine's lock it cannot
// be taken; the hook moves the tip inside the transaction to take it.
func TestSubmitTipIsReadAgainBeforeTheInsert(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
	first := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := first.ConversationID
	row, err := h.Store.GetTurn(first.TurnID)
	if err != nil {
		t.Fatal(err)
	}

	var intruder string
	h.Engine.SetTipBeforeInsertHook(func(tx *journal.Tx) {
		var err error
		intruder, err = tx.CreateEngineTurn(journal.TurnParams{RunID: row.RunID, Mode: "solo", Preset: "solo", SubmissionID: "intruder", SubmissionHash: "h", ConversationID: conv})
		if err != nil {
			t.Error(err)
		}
	})
	counts, calls := tableCounts(t, h), dispatchCount(h)
	_, err = h.Engine.Submit(tipReq("r1", "q", &conv, strRef(first.TurnID)))
	if intruder == "" {
		t.Fatal("the hook did not run")
	}
	wantTipChanged(t, err, intruder)
	wantUnchanged(t, h, counts)
	wantNoSubmission(t, h, "r1")
	if dispatchCount(h) != calls {
		t.Fatal("a refused submit dispatched")
	}
}

// Line 17: an earlier incomplete turn overridden between a client's read and
// its submit naming the unchanged tip is admitted, and its history carries
// the candidate. The tip test reads nothing but the line.
func TestSubmitTipDoesNotCoverAnOverride(t *testing.T) {
	h, s, turnID := incompleteWithBlock(t, ackAll())
	row, err := h.Store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	conv := row.ConversationID
	tip, has := tipOfConversation(t, h, conv)
	if !has || tip != turnID {
		t.Fatalf("tip = %q, %v", tip, has)
	}
	if err := s.Override(turnID, "the block is a false alarm"); err != nil {
		t.Fatal(err)
	}
	if after, _ := tipOfConversation(t, h, conv); after != turnID {
		t.Fatalf("the override moved the tip to %s", after)
	}
	reply, err := s.Submit(wire.SubmitRequest{SubmissionID: "next", Input: "again", ConversationID: &conv, RequireTip: &turnID})
	if err != nil {
		t.Fatalf("submit naming the unchanged tip: %v", err)
	}
	doc, err := h.Store.HistoryDocument(reply.ContextHash)
	if err != nil || !strings.Contains(string(doc), authorText) {
		t.Fatalf("history lacks the candidate %q: %v\n%s", authorText, err, doc)
	}
}

// Line 9 against a row stored under the four-member legacy hash: a replay
// without the member is the same request; adding the member, the empty string
// included, is submission_conflict and not a legacy match.
func TestSubmitTipAgainstLegacyHashedRows(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1"))
	req := soloIn("l1", "q", nil)
	first := submitSolo(t, h, req)
	legacy, err := engine.LegacySubmissionHash(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DB.Conn().Exec(`UPDATE turns SET submission_hash = ? WHERE id = ?`, legacy, first.TurnID); err != nil {
		t.Fatal(err)
	}
	again, err := h.Engine.Submit(req)
	if err != nil || again.TurnID != first.TurnID {
		t.Fatalf("legacy replay without the member = %+v, %v", again, err)
	}
	for name, tip := range map[string]string{"empty": "", "stale": "x"} {
		with := req
		with.RequireTip = strRef(tip)
		_, err := h.Engine.Submit(with)
		if we := wantRefusal(t, err, wire.ErrorCodeSubmissionConflict); we.TurnID == nil || *we.TurnID != first.TurnID {
			t.Fatalf("%s: conflict = %+v", name, we)
		}
	}
}
