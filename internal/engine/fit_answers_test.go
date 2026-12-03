package engine_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// toolMessages returns the content of the tool messages of the author's
// requests, by tool call id.
func toolMessages(h *enginetest.Harness) map[string]string {
	got := map[string]string{}
	for _, r := range requestsOf(h, "author") {
		for _, m := range r.Messages {
			if m.Role == "tool" {
				got[m.ToolCallID] = m.Content
			}
		}
	}
	return got
}

// The engine's own answers, driven through a turn: a diagnostic of at most
// 256 bytes is delivered as it was, a longer one as the fixed text under the
// same code; the next request and the journal (from which the evidence shown
// to reviewers is built) hold the same bytes.
func TestOwnAnswersReachTheNextRequestAndTheJournalAsFixedText(t *testing.T) {
	long := strings.Repeat("n", 300)
	malformedLong := call("m0", tools.NameReadFile, `{"path":"a.txt"}`)
	malformedLong.Type = "custom"
	malformedLong.Function.Name = long
	malformedShort := call("m1", tools.NameReadFile, `{"path":"a.txt"}`)
	malformedShort.Type = "custom"
	h := enginetest.New(t, toolRoster("8"), map[string][]fake.Step{"author": {
		toolStepWith(
			call("n0", long, `{}`),
			call("n1", "nothere", `{}`),
			malformedLong,
			malformedShort,
			call("a0", tools.NameReadFile, `{"path":"a.txt","`+long+`":1}`),
			call("a1", tools.NameReadFile, `{"path":"a.txt","nope":1}`),
		),
		enginetest.Reply("final answer"),
	}})
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCodes(t, calls, "not_offered", "not_offered", "malformed_call", "malformed_call", tools.ErrCodeBadArguments, tools.ErrCodeBadArguments)

	sent := toolMessages(h)
	for _, c := range calls {
		journaled := mcpResultText(t, h, c)
		delivered := sent[c.ProviderCallID]
		if !strings.Contains(delivered, journaled) {
			t.Errorf("call %s: delivered %q does not hold the journaled %q", c.ID, delivered, journaled)
		}
		if c.ProviderCallID == "n0" || c.ProviderCallID == "m0" || c.ProviderCallID == "a0" {
			if !strings.HasPrefix(journaled, "the call was refused; the detail is ") || !strings.HasSuffix(journaled, " bytes and is not shown") {
				t.Errorf("call %s: %q", c.ID, journaled)
			}
		} else if len(journaled) > tools.MaxFixedTextBytes || strings.Contains(journaled, "the call was refused") {
			t.Errorf("call %s: short diagnostic changed: %q", c.ID, journaled)
		}
	}
	if got := mcpResultText(t, h, calls[3]); got != `malformed tool call: type "custom", name "read_file"; only a function call naming a tool can run` {
		t.Errorf("short malformed call: %q", got)
	}
}

// A bash call refused by its referee with a reason longer than the limit has
// one result record, holding the replacement; the author receives it.
func TestBashRefereeReasonOverTheLimitIsReplaced(t *testing.T) {
	step := enginetest.Reply("deny " + strings.Repeat("r", 3000))
	run := startBashScripts(t, []string{"echo hi"}, []sandbox.FakeScript{{}}, "max_result_bytes = 2000\n\n[tools.exec]\nmax_output_bytes = 500\n", nil, &step)
	waitFor(t, "the call's result", func() bool {
		cs, err := run.h.Store.ToolCallsByTurn(run.turn, "author")
		return err == nil && len(cs) == 1 && cs[0].Result != nil
	})
	calls := toolCalls(t, run.h, run.turn)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeTooLarge})
	want := tools.TooLargeText(2000)
	if got := mcpResultText(t, run.h, calls[0]); got != want {
		t.Fatalf("journaled %q, want %q", got, want)
	}
	if n := wantEveryResultEvent(t, run.h); n != 1 {
		t.Fatalf("%d result records, want 1", n)
	}
	waitFor(t, "the replacement in a request to the author", func() bool { return strings.Contains(toolMessages(run.h)["b0"], want) })
}

// A web fetch over the limit is answered with the one result that is
// recorded: what the author receives is what the journal holds.
func TestWebFetchOverTheLimitDeliversWhatIsRecorded(t *testing.T) {
	big := func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, strings.Repeat("p", 3000)) }
	sh := newFetchHarness(t, searchRoster("\n[tools]\nmax_result_bytes = 2000\n"), map[string][]fake.Step{
		"author": {toolStepWith(fetchCall("c1", "https://"+fetchHost+"/page")), allowReply(), enginetest.Reply("final answer")},
	}, big)
	reply, err := sh.Engine.Submit(toolReq("s1", "webonly", ""))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeTooLarge})
	got := resultText(t, sh, calls[0])
	if !strings.Contains(toolMessages(sh.Harness)["c1"], got) {
		t.Fatalf("delivered %q, journaled %q", toolMessages(sh.Harness)["c1"], got)
	}
}

// The evidence shown to a reviewer holds the same bytes as the author's next
// request: the fixed text under the original codes for a long diagnostic, the
// diagnostic as it was for a short one.
func TestOwnAnswersReachTheReviewerEvidenceAsFixedText(t *testing.T) {
	long := strings.Repeat("n", 300)
	malformedLong := call("m0", tools.NameReadFile, `{"path":"a.txt"}`)
	malformedLong.Type = "custom"
	malformedLong.Function.Name = long
	malformedShort := call("m1", tools.NameReadFile, `{"path":"a.txt"}`)
	malformedShort.Type = "custom"
	var seen []string
	reviewer := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		seen = append(seen, req.Messages[len(req.Messages)-1].Content)
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
	h := enginetest.New(t, toolRoster("8"), map[string][]fake.Step{
		"author": {
			toolStepWith(
				call("n0", long, `{}`),
				call("n1", "nothere", `{}`),
				malformedLong,
				malformedShort,
				call("a0", tools.NameReadFile, `{"path":"a.txt","`+long+`":1}`),
				call("a1", tools.NameReadFile, `{"path":"a.txt","nope":1}`),
			),
			enginetest.Reply(authorText),
		},
		"reviewer": {reviewer},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, reply.TurnID)
	wantCodes(t, calls, "not_offered", "not_offered", "malformed_call", "malformed_call", tools.ErrCodeBadArguments, tools.ErrCodeBadArguments)
	if len(seen) != 1 {
		t.Fatalf("reviewer requests = %d, want 1", len(seen))
	}
	evidence := fenced(t, seen[0], "AUTHOR EVIDENCE")
	for _, c := range calls {
		journaled := mcpResultText(t, h, c)
		if !strings.Contains(evidence, journaled) {
			t.Errorf("call %s: the evidence does not hold the journaled %q:\n%s", c.ID, journaled, evidence)
		}
		long := c.ProviderCallID == "n0" || c.ProviderCallID == "m0" || c.ProviderCallID == "a0"
		if long != strings.HasPrefix(journaled, "the call was refused; the detail is ") {
			t.Errorf("call %s: %q", c.ID, journaled)
		}
	}
	if strings.Contains(evidence, "name \""+long) {
		t.Error("the evidence holds the long diagnostic")
	}
	if want := `malformed tool call: type "custom", name "read_file"; only a function call naming a tool can run`; !strings.Contains(evidence, want) {
		t.Errorf("the evidence lacks the short malformed call text %q", want)
	}
}
