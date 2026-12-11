package engine_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// retrySource runs a review turn under the "review" preset with two
// attachments, one executable, to an incomplete end with a block, and returns
// the harness, the workspace and the reply.
func retrySource(t *testing.T) (*enginetest.Harness, string, wire.SubmitReply) {
	t.Helper()
	h := attachedHarness(t, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText)},
		"reviewer": {blockStep("b1"), blockStep("b2")},
	})
	dir := workspaceWith(t, map[string]string{"b.txt": "second file", "a.sh": "echo one\n"})
	if err := os.Chmod(filepath.Join(dir, "a.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	reply := submitReply(t, h, attachReq("s1", "review", dir, nil, "b.txt", "a.sh"))
	row := waitEnded(t, h, reply.TurnID)
	if row.TerminalState != engine.StateIncomplete || row.CandidateID == "" {
		t.Fatalf("source ended %q %q, candidate %q", row.TerminalState, row.TerminalReason, row.CandidateID)
	}
	return h, dir, reply
}

func retryReq(id, of string) wire.SubmitRequest {
	return wire.SubmitRequest{SubmissionID: id, RetryOf: of}
}

func ownerExec(t *testing.T, h *enginetest.Harness, turnID, path string) bool {
	t.Helper()
	var exec bool
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		exec, err = tx.ObservationOwnerExec(turnID, path)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return exec
}

// Cases 1 and 8 and the carried review lines: the retry turn has the
// source's input, conversation and the stored attachment bytes, even when the
// files changed or went; the source is as it ended.
func TestRetryTurnSubmitTakesWhatTheSourceHolds(t *testing.T) {
	h, dir, src := retrySource(t)
	before, err := h.Store.GetTurn(src.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	blocksBefore, err := h.Store.OpenBlocks(src.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "a.sh")); err != nil {
		t.Fatal(err)
	}

	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	if reply.TurnID == src.TurnID || reply.ConversationID != src.ConversationID || reply.Preset != "review" {
		t.Fatalf("reply = %+v, source %+v", reply, src)
	}
	row, err := h.Store.GetTurn(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.RetryOf != src.TurnID || row.Input == nil || *row.Input != "q s1" || row.ConversationID != src.ConversationID {
		t.Fatalf("retry row = %+v", row)
	}
	atts := attachmentsOf(t, h, reply.TurnID)
	if len(atts) != 2 || atts[0].Path != "a.sh" || string(atts[0].Content) != "echo one\n" || atts[1].Path != "b.txt" || string(atts[1].Content) != "second file" {
		t.Fatalf("attachments = %+v", atts)
	}
	if !ownerExec(t, h, reply.TurnID, "a.sh") || ownerExec(t, h, reply.TurnID, "b.txt") {
		t.Fatal("executable bits not reproduced")
	}
	var submitted *wire.EvTurnSubmitted
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvTurnSubmitted); ok && p.TurnID == reply.TurnID {
			submitted = p
		}
	}
	if submitted == nil || submitted.RetryOf != src.TurnID {
		t.Fatalf("turn_submitted = %+v", submitted)
	}
	waitEnded(t, h, reply.TurnID)

	after, err := h.Store.GetTurn(src.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	blocksAfter, err := h.Store.OpenBlocks(src.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(blocksBefore, blocksAfter) {
		t.Fatalf("the source changed: %+v -> %+v; blocks %v -> %v", before, after, blocksBefore, blocksAfter)
	}
	// A retry turn may itself be retried, and the source again.
	if _, err := h.Engine.Submit(retryReq("r2", reply.TurnID)); err != nil {
		t.Fatal(err)
	}
}

// Case 8: a replay creates nothing; another retry_of is a conflict; a submit
// without retry_of keeps its hash.
func TestRetryTurnSubmitReplayAndConflict(t *testing.T) {
	h, _, src := retrySource(t)
	first := submitReply(t, h, retryReq("r1", src.TurnID))
	waitEnded(t, h, first.TurnID)
	again := submitReply(t, h, retryReq("r1", src.TurnID))
	if !reflect.DeepEqual(first, again) {
		t.Fatalf("replay = %+v, want %+v", again, first)
	}
	if n := turnCount(t, h, src.ConversationID); n != 2 {
		t.Fatalf("%d turns", n)
	}
	_, err := h.Engine.Submit(retryReq("r1", first.TurnID))
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
}

// A retry submit never replays through the legacy hash of a row an old client
// could have written; an ordinary legacy replay still works.
func TestRetryTurnSubmitNeverReplaysThroughLegacyHash(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1"))
	req := wire.SubmitRequest{SubmissionID: "x", Preset: strRef("solo")}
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
		t.Fatalf("legacy replay = %+v, %v", again, err)
	}
	retry := req
	retry.RetryOf = first.TurnID
	_, err = h.Engine.Submit(retry)
	_ = wantRefusal(t, err, wire.ErrorCodeSubmissionConflict)
}

// Cases 5 and 6: the order of refusals, and nothing is recorded.
func TestRetryTurnSubmitRefusals(t *testing.T) {
	h, _, src := retrySource(t)
	other := submitSolo(t, h, wire.SubmitRequest{SubmissionID: "solo1", Input: "x", Preset: strRef("solo")})
	elsewhere := "some-other-conversation"
	member := func(req wire.SubmitRequest, detail string) {
		t.Helper()
		counts := tableCounts(t, h)
		_, err := h.Engine.Submit(req)
		_ = wantRefusalDetail(t, err, wire.ErrorCodeBadRequest, detail)
		wantNoSubmission(t, h, req.SubmissionID)
		wantUnchanged(t, h, counts)
	}
	notRetryable := func(req wire.SubmitRequest, code, detail string) {
		t.Helper()
		counts := tableCounts(t, h)
		_, err := h.Engine.Submit(req)
		_ = wantRefusalDetail(t, err, code, detail)
		wantNoSubmission(t, h, req.SubmissionID)
		wantUnchanged(t, h, counts)
	}
	req := retryReq("m1", src.TurnID)
	req.Input = "words"
	member(req, "retry_member:input")
	req = retryReq("m2", src.TurnID)
	req.Attachments = []string{"/abs/../bad"}
	member(req, "retry_member:attachments")
	req = retryReq("m3", src.TurnID)
	req.ConversationID = &elsewhere
	member(req, "retry_member:conversation_id")
	req = retryReq("m4", src.TurnID)
	req.ConversationID = &src.ConversationID
	if _, err := h.Engine.Submit(req); err != nil {
		t.Fatalf("own conversation: %v", err)
	}
	waitEnded(t, h, mustTurn(t, h, "m4"))

	// Combinations.
	req = retryReq("c1", "no-such-turn")
	req.Input = "words"
	member(req, "retry_member:input")
	req = retryReq("c2", "no-such-turn")
	req.ConversationID = &elsewhere
	notRetryable(req, wire.ErrorCodeNotFound, "retry_turn_unknown")
	req = retryReq("c3", other.TurnID)
	req.ConversationID = &elsewhere
	notRetryable(req, wire.ErrorCodeNotRetryable, "state:solo_complete")
	notRetryable(retryReq("c4", "no-such-turn"), wire.ErrorCodeNotFound, "retry_turn_unknown")
}

func mustTurn(t *testing.T, h *enginetest.Harness, submissionID string) string {
	t.Helper()
	row, found, err := h.Store.FindSubmission(submissionID)
	if err != nil || !found {
		t.Fatalf("submission %s: %v, %v", submissionID, found, err)
	}
	return row.ID
}

// Case 6, last line: while a turn is open every refusal is busy.
func TestRetryTurnSubmitWhileATurnIsOpenIsBusy(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}}}, enginetest.ClockStart(farFuture))
	open := submitReply(t, h, wire.SubmitRequest{SubmissionID: "o", Input: "q", Preset: strRef("solo")})
	elsewhere := "x"
	for _, req := range []wire.SubmitRequest{
		{SubmissionID: "b1", RetryOf: open.TurnID, Input: "words"},
		{SubmissionID: "b2", RetryOf: open.TurnID, Attachments: []string{"a"}},
		{SubmissionID: "b3", RetryOf: "nope"},
		{SubmissionID: "b4", RetryOf: open.TurnID},
		{SubmissionID: "b5", RetryOf: open.TurnID, ConversationID: &elsewhere},
	} {
		_, err := h.Engine.Submit(req)
		_ = wantRefusal(t, err, wire.ErrorCodeBusy)
	}
}

// Case 5: states.
func TestRetryTurnSubmitStates(t *testing.T) {
	// A source cancelled before any candidate.
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {{Kind: fake.StepKindHang}}}, enginetest.ClockStart(farFuture))
	early := submitReply(t, h, wire.SubmitRequest{SubmissionID: "e", Input: "q"})
	waitCount(t, h, wire.EventKindAttemptBegun, 1)
	if err := h.Engine.Cancel(early.TurnID); err != nil {
		t.Fatal(err)
	}
	waitEnded(t, h, early.TurnID)
	_, err := h.Engine.Submit(retryReq("r", early.TurnID))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotRetryable, "no_candidate")
	wantNoSubmission(t, h, "r")

	// Cancelled during review is retryable.
	h = enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText)},
		"reviewer": {{Kind: fake.StepKindHang}, approveStep()},
	}, enginetest.ClockStart(farFuture))
	mid := submitReply(t, h, wire.SubmitRequest{SubmissionID: "m", Input: "q"})
	waitCount(t, h, wire.EventKindAttemptBegun, 2)
	if err := h.Engine.Cancel(mid.TurnID); err != nil {
		t.Fatal(err)
	}
	row := waitEnded(t, h, mid.TurnID)
	if row.TerminalState != engine.StateCancelled || row.CandidateID == "" {
		t.Fatalf("cancelled turn = %+v", row)
	}
	retry := submitReply(t, h, retryReq("r", mid.TurnID))
	wantEnd(t, h, retry.TurnID, engine.StateApproved, "all_approved")

	// Approved.
	_, err = h.Engine.Submit(retryReq("r2", retry.TurnID))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotRetryable, "state:approved")
}

// Case 5: a source already overridden when the submit first reads it.
func TestRetryTurnSubmitSourceAlreadyOverridden(t *testing.T) {
	h, _, src := retrySource(t)
	if err := h.Engine.Override(src.TurnID, "gone"); err != nil {
		t.Fatal(err)
	}
	counts := tableCounts(t, h)
	_, err := h.Engine.Submit(retryReq("r1", src.TurnID))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotRetryable, "state:overridden")
	wantNoSubmission(t, h, "r1")
	wantUnchanged(t, h, counts)
}

// Case 9: the source is overridden between the first read and the submit
// transaction (through the test seam); the transaction's own read refuses it
// and nothing is stored.
func TestRetryTurnSubmitSourceOverriddenBeforeTransaction(t *testing.T) {
	h, _, src := retrySource(t)
	var counts map[string]int
	h.Engine.SetRetryTurnBeforeTxHook(func() {
		// The engine's lock is held here, so the override is written
		// directly through the store.
		if err := h.Store.Tx(func(tx *journal.Tx) error {
			return tx.OverrideTurn(src.TurnID, "gone")
		}); err != nil {
			t.Error(err)
		}
		// Counted after the override: the submit itself must add nothing.
		counts = tableCounts(t, h)
	})
	_, err := h.Engine.Submit(retryReq("r1", src.TurnID))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeNotRetryable, "state:overridden")
	wantNoSubmission(t, h, "r1")
	wantUnchanged(t, h, counts)
}

// Case 1: the source's state, reason, candidate, blocks and a non-empty change
// set are as they were after a retry.
func TestRetryTurnSubmitLeavesSourceChangeSet(t *testing.T) {
	author := []fake.Step{
		toolStepWith(writeCall("c1", "n1.txt", "one\n"), writeCall("c2", "n2.txt", "two\n")),
		enginetest.Reply(authorText), enginetest.Reply(revisedText),
		enginetest.Reply(authorText), enginetest.Reply(revisedText),
	}
	reviewer := []fake.Step{blockStep("b1"), v2Verdict("1", "block", "b2", "b1 maintained"), blockStep("b1"), v2Verdict("1", "block", "b2", "b1 maintained")}
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{"author": author, "reviewer": reviewer})
	one := 1
	req := toolReq("s1", "readreview", workspaceDir(t))
	req.MaxRounds = &one
	src := submitReply(t, h, req)
	before := waitEnded(t, h, src.TurnID)
	if before.TerminalState != engine.StateIncomplete || before.TerminalReason != "rounds_exhausted" || before.CandidateID == "" {
		t.Fatalf("source ended %q %q", before.TerminalState, before.TerminalReason)
	}
	csBefore, err := h.Store.ChangeSetForTurn(src.TurnID)
	if err != nil || len(csBefore.Paths) == 0 {
		t.Fatalf("change set %+v, %v", csBefore, err)
	}
	blocksBefore, err := h.Store.OpenBlocks(src.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	if reply.Preset != "readreview" {
		t.Fatalf("retry preset = %q, want the source's readreview", reply.Preset)
	}
	waitEnded(t, h, reply.TurnID)
	after, err := h.Store.GetTurn(src.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	csAfter, err := h.Store.ChangeSetForTurn(src.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	blocksAfter, err := h.Store.OpenBlocks(src.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(csBefore, csAfter) || !reflect.DeepEqual(blocksBefore, blocksAfter) {
		t.Fatalf("the source changed: %+v -> %+v; change set %+v -> %+v", before, after, csBefore, csAfter)
	}
}

// Case 7: the source's preset and quick profile are used only when the submit
// carries neither member; either member, even empty, is the submit's own.
func TestRetryTurnSubmitPresetAndProfileMembers(t *testing.T) {
	steps := func(n int, s fake.Step) []fake.Step {
		out := make([]fake.Step, n)
		for i := range out {
			out[i] = s
		}
		return out
	}
	h := enginetest.New(t, enginetest.RosterTOML+"\n[quick.rq]\npreset = \"review\"\n[quick.rq.budgets]\nreviewer_max_output_tokens = 256\n", map[string][]fake.Step{
		"author":   steps(8, enginetest.Reply(authorText)),
		"reviewer": steps(8, blockStep("b1")),
	})
	src := submitReply(t, h, wire.SubmitRequest{SubmissionID: "s", Input: "q", QuickProfile: strRef("rq")})
	if row := waitEnded(t, h, src.TurnID); row.TerminalState != engine.StateIncomplete {
		t.Fatalf("source ended %q", row.TerminalState)
	}
	profile := func(id string, preset, quick *string) *string {
		t.Helper()
		req := retryReq(id, src.TurnID)
		req.Preset, req.QuickProfile = preset, quick
		reply := submitReply(t, h, req)
		waitEnded(t, h, reply.TurnID)
		return reply.QuickProfile
	}
	if got := profile("n", nil, nil); got == nil || *got != "rq" {
		t.Fatalf("neither member: quick_profile = %v, want the source's", got)
	}
	if got := profile("e", strRef(""), nil); got != nil {
		t.Fatalf("empty preset member: quick_profile = %v, want none", *got)
	}
	if got := profile("q", nil, strRef("")); got != nil {
		t.Fatalf("empty quick_profile member: quick_profile = %v, want none", *got)
	}
	if got := profile("p", strRef("review"), nil); got != nil {
		t.Fatalf("preset member: quick_profile = %v, want none", *got)
	}
}

// Case 7: the preset.
func TestRetryTurnSubmitPreset(t *testing.T) {
	h, _, src := retrySource(t)
	// With a preset of its own, and the source's attachments checked under it.
	own := retryReq("p1", src.TurnID)
	own.Preset = strRef("solo")
	reply := submitReply(t, h, own)
	if reply.Preset != "solo" {
		t.Fatalf("preset = %q", reply.Preset)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	// An unknown preset is refused as a submit naming it is.
	bad := retryReq("p2", src.TurnID)
	bad.Preset = strRef("nope")
	_, err := h.Engine.Submit(bad)
	_ = wantRefusal(t, err, wire.ErrorCodePresetInvalid)
}

// Case 7, last line: the source's preset is gone from the roster in force.
func TestRetryTurnSubmitSourcePresetRemoved(t *testing.T) {
	h, _, src := retrySource(t)
	roster := strings.Replace(egressRoster(t, "lan"), "[presets.review]", "[presets.review2]", 1)
	roster = strings.Replace(roster, `default_preset = "review"`, `default_preset = "review2"`, 1)
	s := restart(t, h, roster, ackAll())
	_, err := s.Submit(retryReq("g1", src.TurnID))
	_ = wantRefusal(t, err, wire.ErrorCodePresetInvalid)
	wantNoSubmission(t, h, "g1")
}
