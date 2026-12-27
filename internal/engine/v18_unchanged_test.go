package engine_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// withMaxResultBytes sets tools.max_result_bytes in a roster whose [tools]
// table is the last in the file.
func withMaxResultBytes(roster string, n string) string {
	return strings.Replace(roster, "[tools]\n", "[tools]\nmax_result_bytes = "+n+"\n", 1)
}

// accountLines are the account's own differences from the golden file, which
// was written before the account gained its allowance figure: its line, and
// the clause of the reviewer's paragraph that names it. Section 9 of the v18
// delta lists only the line among the differences; whether the clause is one
// is open (OQ-27 in docs/design/open-questions.md).
var (
	accountAllowanceLine = regexp.MustCompile(`\nallowance (not-)?exhausted\n`)
	accountClause        = strings.NewReplacer("neither the evidence, `limit reached` nor `allowance exhausted` shows", "neither the evidence nor `limit reached` shows")
)

var allowanceLineInNote = regexp.MustCompile(`\nallowance: about \d+ bytes of further tool results in total`)

// withoutAllowanceLines is the requests in b, a run of JSON arrays, with the
// allowance line removed from each, and the account's allowance line and clause: the user message of its own that an author
// is sent, and the part of a reviewer's attempt-id note.
func withoutAllowanceLines(t *testing.T, b []byte) [][]map[string]any {
	t.Helper()
	var out [][]map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	for dec.More() {
		var reqs []map[string]any
		if err := dec.Decode(&reqs); err != nil {
			t.Fatal(err)
		}
		for _, r := range reqs {
			var kept []any
			for _, m := range r["Messages"].([]any) {
				msg := m.(map[string]any)
				content, _ := msg["Content"].(string)
				if msg["Role"] == "user" && strings.HasPrefix(content, "allowance: about ") {
					continue
				}
				content = allowanceLineInNote.ReplaceAllString(content, "")
				content = accountAllowanceLine.ReplaceAllString(content, "\n")
				msg["Content"] = accountClause.Replace(content)
				kept = append(kept, msg)
			}
			r["Messages"] = kept
		}
		out = append(out, reqs)
	}
	return out
}

// In a fixture where every call's allowance stays at max_result_bytes, the
// requests are those of the golden file, which the engine wrote before it
// priced results, apart from the allowance line and the account's allowance line and clause: each call is recorded with
// the configured limit and no request holds less than that file's.
func TestRequestsAtTheConfiguredBoundDifferOnlyByTheAllowanceLine(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, withMaxResultBytes(reviewerToolRoster("3", "0"), "1024"), map[string][]fake.Step{
		"author":   {toolStepWith(readCall("c1"), call("c2", "list_dir", `{"path":"."}`)), toolStepWith(readCall("c3")), enginetest.Reply(authorText)},
		"reviewer": {lookupStep(readCall("r1")), approveStep()},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, "approved", "all_approved")
	for _, p := range []string{"author", "reviewer"} {
		for _, c := range reviewerCallsOf(t, h, reply.TurnID, p) {
			wantConfiguredLimit(t, c, 1024)
		}
	}
	var got []byte
	for _, p := range []string{"author", "reviewer"} {
		got = append(got, goldenRequests(t, h, p)...)
		got = append(got, '\n')
	}
	want, err := os.ReadFile(stepAllowanceGolden)
	if err != nil {
		t.Fatal(err)
	}
	if g, w := withoutAllowanceLines(t, got), withoutAllowanceLines(t, want); !reflect.DeepEqual(g, w) {
		t.Fatal("the requests differ from the golden file by more than the allowance line")
	}
	if n := bytes.Count(got, []byte("allowance: about ")); n == 0 {
		t.Error("no request carries the allowance line")
	}
}

// With a call naming a tool not offered whose name is 300 letters, in a
// fixture where every allowance is max_result_bytes, the author's next request
// and the evidence shown to the reviewer hold the fixed text under not_offered.
func TestLongNotOfferedNameAtTheConfiguredBoundIsTheFixedText(t *testing.T) {
	long := strings.Repeat("n", 300)
	var seen []string
	reviewer := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		seen = append(seen, req.Messages[len(req.Messages)-1].Content)
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
	h := enginetest.New(t, withMaxResultBytes(toolRoster("8"), "1024"), map[string][]fake.Step{
		"author":   {toolStepWith(call("n0", long, `{}`), readCall("c1")), enginetest.Reply(authorText)},
		"reviewer": {reviewer},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, "not_offered"}, [2]string{journal.ToolCallExecuted, ""})
	wantConfiguredLimit(t, calls[1], 1024)
	fixed := mcpResultText(t, h, calls[0])
	if !strings.HasPrefix(fixed, "the call was refused; the detail is ") || strings.Contains(fixed, long) {
		t.Fatalf("journaled %q", fixed)
	}
	if got := toolMessages(h)["n0"]; !strings.Contains(got, fixed) {
		t.Errorf("the next request holds %q, want it to hold %q", got, fixed)
	}
	if len(seen) != 1 || !strings.Contains(fenced(t, seen[0], "AUTHOR EVIDENCE"), fixed) {
		t.Errorf("the evidence shown to the reviewer lacks %q", fixed)
	}
}

// No request holds less of anything it carried before: through a run of steps
// each author request is the one before with messages appended, and each
// request of a reviewer's loop keeps the calls and results of the one before;
// none offers fewer definitions.
func TestNoRequestHoldsLessThanTheOneBefore(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, reviewerToolRoster("5", "0"), map[string][]fake.Step{
		"author": {toolStepWith(readCall("c1")), toolStepWith(readCall("c2"), call("c3", "list_dir", `{"path":"."}`)), toolStepWith(readCall("c4")), enginetest.Reply(authorText)},
		"reviewer": {
			lookupStep(readCall("r1")), lookupStep(readCall("r2")), approveStep(),
		},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, "approved", "all_approved")
	for _, p := range []string{"author", "reviewer"} {
		reqs := requestsOf(h, p)
		if len(reqs) < 3 {
			t.Fatalf("%s: %d requests", p, len(reqs))
		}
		for i := 1; i < len(reqs); i++ {
			prev, cur := reqs[i-1], reqs[i]
			if len(cur.Messages) < len(prev.Messages) {
				t.Fatalf("%s request %d has %d messages, the one before %d", p, i, len(cur.Messages), len(prev.Messages))
			}
			for j, m := range prev.Messages {
				// A reviewer's request is built again for each attempt, with
				// its own delimiter and attempt id: its calls and results are
				// what it keeps.
				if p == "reviewer" && m.Role != "tool" && len(m.ToolCalls) == 0 {
					continue
				}
				if !reflect.DeepEqual(cur.Messages[j], m) {
					t.Errorf("%s request %d: message %d differs from the request before", p, i, j)
				}
			}
			if cur.Model != prev.Model || cur.MaxOutputTokens != prev.MaxOutputTokens {
				t.Errorf("%s request %d: model or output bound changed", p, i)
			}
			if len(cur.Tools) < len(prev.Tools) {
				t.Errorf("%s request %d offers %d definitions, the one before %d", p, i, len(cur.Tools), len(prev.Tools))
			}
		}
	}
}

// A request filled by history alone is refused at dispatch with budget:context:
// the first round of a turn passes the submit-time projection, and the
// author's revision request, which holds the history again and no tool result,
// does not fit.
func TestRequestFilledByHistoryIsRefusedAtDispatch(t *testing.T) {
	history := strings.Repeat("h", 3500)
	h := enginetest.New(t, revisionRoster("2"), map[string][]fake.Step{
		"author":   {enginetest.Reply(history), enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"reviewer": {approveStep(), blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	}, enginetest.WithContextBound("author", 10000))
	first, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "c1", Input: testInput})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	conv := first.ConversationID
	second, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "c2", Input: testInput, ConversationID: &conv})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateIncomplete, "budget:context:author")
	if n := len(requestsOf(h, "author")); n != 2 {
		t.Fatalf("%d author requests, want the first turn's and the second turn's first round", n)
	}
	for _, r := range requestsOf(h, "author") {
		if len(r.Tools) != 0 {
			t.Errorf("a request offers %d definitions in a turn without tools", len(r.Tools))
		}
	}
	if calls, err := h.Store.ToolCallsByTurn(second.TurnID, "author"); err != nil || len(calls) != 0 {
		t.Errorf("tool calls %v, %v", calls, err)
	}
}

// A reviewer's request shows the author's calls and results, and none of the
// allowance lines the author was sent between its steps.
func TestReviewerRequestShowsTheAuthorsCallsAndResultsWithoutTheLine(t *testing.T) {
	var seen []string
	reviewer := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		for _, m := range req.Messages {
			seen = append(seen, m.Content)
		}
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
	h := enginetest.New(t, toolRoster("8"), map[string][]fake.Step{
		"author":   {toolStepWith(readCall("c1")), toolStepWith(call("c2", "list_dir", `{"path":"."}`)), enginetest.Reply(authorText)},
		"reviewer": {reviewer},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	authorReqs := requestsOf(h, "author")
	if n := len(allowanceLines(authorReqs[len(authorReqs)-1])); n != 2 {
		t.Fatalf("the author's last request carries %d allowance lines, want 2", n)
	}
	all := strings.Join(seen, "\n")
	for _, want := range []string{"read_file", "list_dir", fileMarker} {
		if !strings.Contains(all, want) {
			t.Errorf("the reviewer's request lacks %q", want)
		}
	}
	if strings.Contains(all, allowanceLineMark) {
		t.Error("the reviewer's request carries an allowance line")
	}
}
