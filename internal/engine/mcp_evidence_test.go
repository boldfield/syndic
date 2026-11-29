package engine_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Tests of an MCP result as evidence and of a call in flight (v9 delta,
// section 4 "As evidence" and section 9).

// mcpEvidenceRun runs a review turn whose author makes one MCP call that
// returns result, and returns what the reviewer was sent and the frozen
// candidate hash.
func mcpEvidenceRun(t *testing.T, result string) (seen, hash string) {
	t.Helper()
	reviewer := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		seen = req.Messages[len(req.Messages)-1].Content
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
	c := mcpCallHarness{
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: result}}
		},
		scripts: map[string][]fake.Step{
			"author":   {toolStepWith(call("c0", "mcp_0_alpha", `{"q":"a"}`)), allowReply(), enginetest.Reply(authorText)},
			"reviewer": {reviewer},
		},
	}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	return seen, frozenHash(t, h, reply.TurnID)
}

// An author's MCP result reaches every reviewer verbatim and changing it
// changes the candidate hash.
func TestMCPAuthorResultIsEvidenceBoundByTheCandidate(t *testing.T) {
	seenA, hashA := mcpEvidenceRun(t, "the docs say alpha")
	if !strings.Contains(seenA, "result (executed):\nthe docs say alpha\n") {
		t.Fatalf("reviewer request lacks the result verbatim:\n%s", seenA)
	}
	seenB, hashB := mcpEvidenceRun(t, "the docs say beta")
	if !strings.Contains(seenB, "the docs say beta") || strings.Contains(seenB, "say alpha") {
		t.Fatalf("reviewer request %q", seenB)
	}
	if hashA == "" || hashA == hashB {
		t.Fatalf("candidate hashes %q and %q: changing the result must change the hash", hashA, hashB)
	}
}

// A call in flight when the turn is cancelled is journaled abandoned,
// delivers no result and is not sent again; the turn's remote sessions end.
func TestMCPCallInFlightIsAbandonedWhenTheTurnIsCancelled(t *testing.T) {
	var h *enginetest.Harness
	var turn string
	var mu sync.Mutex
	ended := map[string]bool{}
	c := mcpCallHarness{
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			if err := h.Engine.Cancel(turn); err != nil {
				t.Errorf("cancel: %v", err)
			}
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "too late"}}
		},
		scripts: mcpAuthorCalls([]fake.Step{allowReply()}, `mcp_0_alpha|{"q":"a"}`),
		endTurn: func(id string) {
			mu.Lock()
			ended[id] = true
			mu.Unlock()
		},
	}
	var seam *mcpSeam
	h, seam = c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn = reply.TurnID
	wantEnd(t, h, turn, engine.StateCancelled, "cancelled")
	if seam.sent() != 1 {
		t.Fatalf("sent %d", seam.sent())
	}
	waitFor(t, "the call's outcome", func() bool {
		after := mcpCallsOf(t, h, turn)
		return len(after) == 1 && after[0].State != journal.MCPStateSent
	})
	after := mcpCallsOf(t, h, turn)
	if len(after) != 1 || after[0].State != journal.MCPStateAbandoned || after[0].Cause != journal.ExecCauseCancelled || after[0].ResultSHA256 != "" {
		t.Fatalf("calls %+v", after)
	}
	for _, tc := range toolCalls(t, h, turn) {
		if tc.Result != nil && tc.Result.ResultSHA256 != "" {
			t.Fatalf("an abandoned call delivered a result: %+v", tc.Result)
		}
	}
	waitFor(t, "the turn's session to end", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return ended[turn]
	})
}
