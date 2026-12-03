package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
)

func wantConfiguredLimit(t *testing.T, c journal.ToolCall, limit int64) {
	t.Helper()
	r := c.Result
	if r == nil || r.Entered == nil || !*r.Entered || r.ResultLimit == nil || *r.ResultLimit != limit ||
		r.LimitSource == nil || *r.LimitSource != journal.LimitSourceConfigured {
		t.Fatalf("call %s result members = %+v, want entered, limit %d, configured", c.Name, r, limit)
	}
}

// A file read, and a read refused as too large, record that they were entered,
// the configured limit they ran under and its source.
func TestFileToolResultsRecordTheCallLimit(t *testing.T) {
	dir := workspaceDir(t)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("z", tools.DefaultMaxResultBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	h := enginetest.New(t, toolRoster("5"), map[string][]fake.Step{
		"author": {
			toolStepWith(readCall("c1"), call("c2", tools.NameReadFile, `{"path":"big.txt"}`)),
			enginetest.Reply("final answer"),
		},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallError, tools.ErrCodeTooLarge})
	for _, c := range calls {
		wantConfiguredLimit(t, c, tools.DefaultMaxResultBytes)
	}
}

// A web fetch records the limit it ran under, too.
func TestWebFetchResultRecordsTheCallLimit(t *testing.T) {
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {toolStepWith(fetchCall("c1", "https://"+fetchHost+"/page")), allowReply(), enginetest.Reply("final answer")},
	}, okPage)
	reply, err := sh.Engine.Submit(toolReq("s1", "webonly", ""))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""})
	wantConfiguredLimit(t, calls[0], tools.DefaultMaxResultBytes)
}

// The engine's own answers (a malformed call, a tool not offered, invalid
// arguments, a call past the bound) record entered false and neither limit
// member; a call that ran records entered, the limit and its source. No
// tool_result is recorded with entered absent.
func TestEngineAnswersRecordNotEntered(t *testing.T) {
	dir := workspaceDir(t)
	malformed := call("c2", tools.NameReadFile, `{"path":"a.txt"}`)
	malformed.Type = "custom"
	h := enginetest.New(t, toolRoster("2"), map[string][]fake.Step{
		"author": {
			toolStepWith(readCall("c1"), malformed, call("c3", "no_such_tool", `{}`),
				call("c4", tools.NameReadFile, `{}`), readCall("c5"), readCall("c6")),
			enginetest.Reply("final answer"),
		},
	})
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	if len(calls) != 6 {
		t.Fatalf("%d calls journaled, want 6", len(calls))
	}
	for i, c := range calls {
		r := c.Result
		if r == nil || r.Entered == nil {
			t.Fatalf("call %d (%s): entered absent: %+v", i, c.Name, r)
		}
		if i == 0 || i == 4 {
			wantConfiguredLimit(t, c, tools.DefaultMaxResultBytes)
			continue
		}
		if *r.Entered || r.ResultLimit != nil || r.LimitSource != nil {
			t.Errorf("call %d (%s): members = %+v, want entered false and no limit", i, c.Name, r)
		}
	}
	if calls[5].Result.ErrorCode != "call_limit" {
		t.Errorf("last call code = %q, want call_limit", calls[5].Result.ErrorCode)
	}
}
