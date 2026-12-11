package engine_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The context is built once at submit from the journal: the open turn keeps
// the answer and the note, and an override of the source before the first
// dispatch changes nothing of them. Nothing is journaled for them at submit.
func TestRetryTurnContextKeptUnchangedAfterOverride(t *testing.T) {
	h, _, src := retrySource(t)
	var before, after [2]string
	h.Engine.SetBeforeStartHook(func(turnID string) {
		// Runs with the engine lock held, on the retry turn's first dispatch
		// only: the source has ended.
		if before[0] != "" {
			return
		}
		// Nothing of the context is announced at submit.
		for _, ev := range h.Events() {
			if p, ok := ev.Payload.(*wire.EvMessageAppended); ok && p.TurnID == turnID && p.Sender != "user" {
				t.Errorf("a retry message was announced before the first dispatch: %+v", p)
			}
		}
		a, n, ok := h.Engine.OpenRetryContextHeld()
		if !ok {
			t.Error("open retry turn keeps no context")
		}
		before = [2]string{a, n}
		if err := h.Store.Tx(func(tx *journal.Tx) error { return tx.OverrideTurn(src.TurnID, "gone") }); err != nil {
			t.Error(err)
		}
		a, n, _ = h.Engine.OpenRetryContextHeld()
		after = [2]string{a, n}
	})
	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	waitEnded(t, h, reply.TurnID)

	if before[0] != authorText || !strings.HasPrefix(before[1], prompt.RetryNotePrefix) {
		t.Fatalf("context = %q", before)
	}
	if before != after {
		t.Fatalf("context changed after the override: %q -> %q", before, after)
	}
	// The context is exactly what the journal gave at submit.
	answer, in, err := engine.RetryContextInputs(h.Store, src.TurnID)
	if err != nil || answer != before[0] || len(in.Reviewers) == 0 {
		t.Fatalf("inputs = %q %+v, %v", answer, in, err)
	}
}

// A retry turn cancelled before its first dispatch leaves no retry-message
// row and no event for one. The turn's goroutine is held after the submit
// returned and before it schedules the first dispatch; the cancel lands there.
func TestRetryTurnContextCancelledBeforeDispatchJournalsNothing(t *testing.T) {
	h, _, src := retrySource(t)
	sent := len(h.Adapters["author"].Calls())
	release := make(chan struct{})
	h.Engine.SetBeforeRunTurnHook(func() { <-release })
	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	turnID := reply.TurnID
	answer, note, ok := h.Engine.OpenRetryContext()
	if !ok || answer != authorText || !strings.HasPrefix(note, prompt.RetryNotePrefix) {
		t.Fatalf("context = %q %q, %v", answer, note, ok)
	}
	if err := h.Engine.Cancel(turnID); err != nil {
		t.Fatal(err)
	}
	close(release)
	row := waitEnded(t, h, turnID)
	if row.TerminalState != engine.StateCancelled {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	if got := len(h.Adapters["author"].Calls()); got != sent {
		t.Fatalf("author called %d times for the cancelled retry turn", got-sent)
	}
	// What the turn holds is the request as for any turn; no row or event
	// carries the answer or the note.
	var rows int
	if err := h.DB.Conn().QueryRow(`SELECT COUNT(*) FROM messages WHERE turn_id = ? AND (content_hash IN (?, ?) OR NOT (sender = 'user' AND phase = 'author'))`, turnID, sha(answer), sha(note)).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("retry-message rows = %d, %v", rows, err)
	}
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvMessageAppended); ok && p.TurnID == turnID && (p.Sender != "user" || p.SHA256 == sha(answer) || p.SHA256 == sha(note)) {
			t.Fatalf("message event for a cancelled retry turn: %+v", p)
		}
	}
}

// Case 13, review mode: a context that takes the author's first request past
// its bound is refused as an oversized request is, and nothing is stored.
func TestRetryTurnContextOversizedFirstRequestIsRefused(t *testing.T) {
	big := fake.VerdictBlock
	h := attachedHarness(t, map[string][]fake.Step{
		"author": {enginetest.Reply("a"), enginetest.Reply("b")},
		"reviewer": {enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
			return big(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", strings.Repeat("e", 40000), "remedy", "reason")
		})},
	})
	zero := 0
	first := presetIn("s1", "review", nil)
	first.Input = strings.Repeat("i", 70000)
	first.MaxRounds = &zero
	src := submitReply(t, h, first)
	row := waitEnded(t, h, src.TurnID)
	if row.CandidateID == "" {
		t.Fatalf("source ended %q %q without a candidate", row.TerminalState, row.TerminalReason)
	}
	turns := turnCount(t, h, src.ConversationID)
	calls := len(h.Adapters["author"].Calls())

	_, err := h.Engine.Submit(retryReq("r1", src.TurnID))
	we := wantBudgetError(t, err, "context")
	if we.Participant == nil || *we.Participant != "author" || *we.Admission <= *we.Limit {
		t.Fatalf("refusal = %+v", we)
	}
	wantNoSubmission(t, h, "r1")
	if n := turnCount(t, h, src.ConversationID); n != turns {
		t.Fatalf("%d turns, want %d", n, turns)
	}
	if got := len(h.Adapters["author"].Calls()); got != calls {
		t.Fatalf("author dispatched after the refusal")
	}
}

// Case 13, review mode, at the boundary: the same request in the same
// conversation fits its author without the context, and the retry, whose
// author request carries the context, is refused for the author as an
// oversized request is. Nothing is stored for the refusal.
func TestRetryTurnContextRefusedWhereTheRequestAloneFits(t *testing.T) {
	answer := strings.Repeat("a", 120000)
	h := attachedHarness(t, map[string][]fake.Step{
		"author":   {enginetest.Reply(answer), enginetest.Reply("b")},
		"reviewer": {blockStep("b1")},
	})
	zero := 0
	first := presetIn("s1", "review", nil)
	first.MaxRounds = &zero
	src := submitReply(t, h, first)
	row := waitEnded(t, h, src.TurnID)
	if row.CandidateID == "" {
		t.Fatalf("source ended %q %q without a candidate", row.TerminalState, row.TerminalReason)
	}
	turns := turnCount(t, h, src.ConversationID)
	calls := len(h.Adapters["author"].Calls())

	_, err := h.Engine.Submit(retryReq("r1", src.TurnID))
	we := wantBudgetError(t, err, "context")
	if we.Participant == nil || *we.Participant != "author" || *we.Admission <= *we.Limit {
		t.Fatalf("refusal = %+v", we)
	}
	wantNoSubmission(t, h, "r1")
	if n := turnCount(t, h, src.ConversationID); n != turns {
		t.Fatalf("%d turns, want %d", n, turns)
	}
	if got := len(h.Adapters["author"].Calls()); got != calls {
		t.Fatalf("author dispatched after the refusal")
	}

	// Without the context the same request, in the same conversation and
	// under the same preset, is admitted.
	plain := presetIn("p1", "review", nil)
	plain.Input = first.Input
	plain.ConversationID = &src.ConversationID
	plain.MaxRounds = &zero
	reply, err := h.Engine.Submit(plain)
	if err != nil {
		t.Fatalf("the request without the context was refused: %v", err)
	}
	_ = h.Engine.Cancel(reply.TurnID)
	waitEnded(t, h, reply.TurnID)
}

// Case 14, canary: the retry turn's screener is seeded with the whole context
// at submit, so the first web request of the turn that carries a line of it is
// refused by the canary before anything is sent.
func TestRetryTurnContextSeedsCanaryAtSubmit(t *testing.T) {
	sh := newSearchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			enginetest.Reply(longLine),
			toolStepWith(searchCall("c1", longLine)),
			enginetest.Reply("final answer"),
		},
		"reviewer": {blockStep("b1")},
	})
	zero := 0
	first := presetIn("s1", "review", nil)
	first.MaxRounds = &zero
	src := submitReply(t, sh.Harness, first)
	row := waitEnded(t, sh.Harness, src.TurnID)
	if row.CandidateID == "" || row.FileTainted {
		t.Fatalf("source ended %q %q, candidate %q, tainted %v", row.TerminalState, row.TerminalReason, row.CandidateID, row.FileTainted)
	}
	preset := "webonly"
	req := retryReq("r1", src.TurnID)
	req.Preset = &preset
	reply, err := sh.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	text, err := sh.Store.Content(calls[0].Result.ResultSHA256)
	if err != nil || !strings.Contains(string(text), tools.RuleCanary) {
		t.Fatalf("refusal text %q err %v, want the canary rule named", text, err)
	}
	sh.wantNothingSent(t, reply.TurnID)
}

// Case 14, canary, the change set: the source wrote a file, so the note holds
// its diff. The retry runs under a preset that gives web to a file-tainted
// conversation; a web request carrying a line of that diff is refused by the
// canary, a line only the note holds (the answer does not).
func TestRetryTurnContextCanaryStopsALineOfTheSourceDiff(t *testing.T) {
	diffLine := "a line only the written file holds, long enough"
	roster := searchRoster(searchTable + `
[presets.webtainted]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["web"]
allow_web_with_read = true
`)
	sh := newSearchHarness(t, roster, map[string][]fake.Step{
		"author": {
			toolStepWith(writeCall("c1", "n.txt", diffLine+"\n")), enginetest.Reply(authorText),
			toolStepWith(searchCall("c2", diffLine)), enginetest.Reply("final answer"),
		},
		"reviewer": {blockStep("b1")},
	})
	zero := 0
	first := toolReq("s1", "webreview", workspaceDir(t))
	first.MaxRounds = &zero
	src := submitReply(t, sh.Harness, first)
	row := waitEnded(t, sh.Harness, src.TurnID)
	if row.CandidateID == "" || !row.FileTainted {
		t.Fatalf("source ended %q %q, candidate %q, tainted %v", row.TerminalState, row.TerminalReason, row.CandidateID, row.FileTainted)
	}
	if cs, err := sh.Store.ChangeSetForTurn(src.TurnID); err != nil || len(cs.Paths) == 0 {
		t.Fatalf("source change set %+v, %v", cs, err)
	}
	preset := "webtainted"
	req := retryReq("r1", src.TurnID)
	req.Preset = &preset
	reply, err := sh.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, note, ok := sh.Engine.OpenRetryContext(); !ok || !strings.Contains(note, diffLine) {
		t.Fatalf("the note holds no line of the source's diff: %q, open %v", note, ok)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	text, err := sh.Store.Content(calls[0].Result.ResultSHA256)
	if err != nil || !strings.Contains(string(text), tools.RuleCanary) {
		t.Fatalf("refusal text %q err %v, want the canary rule named", text, err)
	}
	sh.wantNothingSent(t, reply.TurnID)
}

// Case 13, deliberate mode: the context is priced once for each proposer and
// for no other request, so a context that fits every proposer is admitted
// where it would not fit beside the integrator's own request.
func TestRetryTurnContextDeliberateAdmitsWhatFitsEveryProposer(t *testing.T) {
	roster := func(proposerOut int) string {
		return deliberateRoster(withBudgets("", "integrator_max_output_tokens = 1000",
			fmt.Sprintf("proposer_max_output_tokens = %d", proposerOut), fmt.Sprintf("critique_max_output_tokens = %d", proposerOut)))
	}
	// The largest proposer output the plain integration request still fits.
	fits := func(out int) bool {
		_, err := enginetest.New(t, roster(out), nil).Engine.ProjectBudget("deliberate", testInput)
		return err == nil
	}
	lo, hi := 1000, 20000
	if !fits(lo) || fits(hi) {
		t.Fatalf("bounds do not bracket the integration limit")
	}
	for hi-lo > 1 {
		if mid := (lo + hi) / 2; fits(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	// Past the limit by a margin far smaller than the context: the integration
	// request, with the context beside it, would not fit.
	if fits(lo + 300) {
		t.Fatal("integration request has room beyond the margin")
	}

	h := enginetest.New(t, roster(lo-50), map[string][]fake.Step{
		"author": {
			enginetest.Reply(strings.Repeat("c", 30000)),
			enginetest.Reply("author proposal"), enginetest.Reply("author critique"), enginetest.Reply(deliberateEnvelope),
		},
		"reviewer": {
			enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
				return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "e", "remedy", "reason")
			}),
			enginetest.Reply("reviewer proposal"), enginetest.Reply("reviewer critique"), approveStep(),
		},
	})
	zero := 0
	first := presetIn("s1", "review", nil)
	first.MaxRounds = &zero
	src := submitReply(t, h, first)
	if row := waitEnded(t, h, src.TurnID); row.CandidateID == "" {
		t.Fatalf("source ended %q %q without a candidate", row.TerminalState, row.TerminalReason)
	}
	plain, err := h.Engine.ProjectBudget("deliberate", first.Input)
	if err != nil {
		t.Fatal(err)
	}
	preset := "deliberate"
	req := retryReq("r1", src.TurnID)
	req.Preset = &preset
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatalf("a context that fits every proposer was refused: %v", err)
	}
	// Let the turn run: the real proposer requests, with the context, are
	// admitted and sent, as the projection says.
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	for _, role := range []string{"author", "reviewer"} {
		reqs := requestsOf(h, role)
		if len(reqs) != 4 || !hasRetryContext(reqs[1]) {
			t.Fatalf("%s: %d requests, the proposer's request carries the context = %v", role, len(reqs), len(reqs) > 1 && hasRetryContext(reqs[1]))
		}
	}
	if len(reply.Phases) != len(plain.Phases) {
		t.Fatalf("phases %d vs %d", len(reply.Phases), len(plain.Phases))
	}
	// The conversation's earlier turn adds a little to every request; the
	// context, some thousands of tokens, to the proposers' alone.
	var growth, others []int64
	for i, p := range reply.Phases {
		grew := p.EstimatedTokens - plain.Phases[i].EstimatedTokens
		if p.Phase == "proposal" {
			growth = append(growth, grew)
		} else {
			others = append(others, grew)
		}
	}
	for _, g := range others {
		if g > 300 {
			t.Fatalf("a request that carries no retry context grew by %d: %+v", g, reply.Phases)
		}
	}
	if len(growth) < 2 || growth[0] <= 0 {
		t.Fatalf("proposal growth = %v", growth)
	}
	if growth[0] < 5000 {
		t.Fatalf("proposal growth %v is not the context's", growth)
	}
	for _, g := range growth {
		if g != growth[0] {
			t.Fatalf("proposers priced unequally: %v", growth)
		}
	}
}

// Case 14: a retry whose conversation is file-tainted is refused, as a
// tainted submit is, under a preset that grants the web tools.
func TestRetryTurnContextTaintedSourceRefusedForWebPreset(t *testing.T) {
	h, _, src := retrySource(t)
	row, err := h.Store.GetTurn(src.TurnID)
	if err != nil || !row.FileTainted {
		t.Fatalf("source tainted = %v, %v", row.FileTainted, err)
	}
	preset := "webreview"
	req := retryReq("r1", src.TurnID)
	req.Preset = &preset
	_, err = h.Engine.Submit(req)
	_ = wantRefusal(t, err, wire.ErrorCodeEgress)
	wantNoSubmission(t, h, "r1")

	// Admitted under another preset, the retry turn is itself tainted.
	ok := submitReply(t, h, retryReq("r2", src.TurnID))
	if !tainted(t, h, ok.TurnID) {
		t.Fatal("retry turn of a tainted source is not tainted")
	}
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
