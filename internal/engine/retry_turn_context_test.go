package engine_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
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
	h.Engine.SetBeforeStartHook(func(string) {
		// Runs with the engine lock held, on the retry turn's first dispatch
		// only: the source has ended.
		if before[0] != "" {
			return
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
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvMessageAppended); ok && (p.SHA256 == sha(before[0]) || p.SHA256 == sha(before[1])) {
			t.Fatalf("a retry message was announced: %+v", p)
		}
	}
}

// A retry turn cancelled before its first dispatch leaves no retry-message
// row and no event for one.
func TestRetryTurnContextCancelledBeforeDispatchJournalsNothing(t *testing.T) {
	h, _, src := retrySource(t)
	var kept [2]string
	h.Engine.SetBeforeStartHook(func(string) {
		if kept[0] == "" {
			kept[0], kept[1], _ = h.Engine.OpenRetryContextHeld()
		}
	})
	reply := submitReply(t, h, retryReq("r1", src.TurnID))
	_ = h.Engine.Cancel(reply.TurnID)
	waitEnded(t, h, reply.TurnID)
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvMessageAppended); ok && p.TurnID == reply.TurnID && kept[0] != "" && (p.SHA256 == sha(kept[0]) || p.SHA256 == sha(kept[1])) {
			t.Fatalf("event for a retry message: %+v", p)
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

// Case 13, deliberate mode: the estimate grows by the context once for each
// proposer and not for any other phase.
func TestRetryTurnContextProjectionDeliberate(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), nil)
	plain, err := h.Engine.ProjectBudget("deliberate", testInput)
	if err != nil {
		t.Fatal(err)
	}
	answer, note := strings.Repeat("a", 3000), strings.Repeat("n", 2000)
	with, err := h.Engine.ProjectBudgetRetry("deliberate", testInput, answer, note)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain.Phases) != len(with.Phases) || len(plain.Phases) == 0 {
		t.Fatalf("phases %d vs %d", len(plain.Phases), len(with.Phases))
	}
	proposers := 0
	for i, p := range with.Phases {
		grew := with.Phases[i].EstimatedTokens - plain.Phases[i].EstimatedTokens
		if p.Phase == "proposal" {
			proposers++
			if grew <= 0 {
				t.Fatalf("proposal %s grew by %d", p.Participant, grew)
			}
			continue
		}
		if grew != 0 {
			t.Fatalf("%s %s grew by %d, it carries no retry context", p.Phase, p.Participant, grew)
		}
	}
	if proposers < 2 {
		t.Fatalf("%d proposers", proposers)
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
