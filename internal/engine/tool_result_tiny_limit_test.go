package engine_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// With max_result_bytes of 1, 100, 255 and 256, each with a large allowance:
// an ordinary result within the setting is delivered and one over it is not;
// an oversized error, a size error that echoes a long path, is replaced by the
// fixed text, which is delivered without being compared with the setting and
// at a setting of 1 is longer than it; each call has exactly one result record,
// holding the replacement; result_limit equals the setting and limit_source is
// configured.
func TestMaxResultBytesOfOneToTwoFiftySixThroughTheEngine(t *testing.T) {
	for _, n := range []int{1, 100, 255, 256} {
		dir := t.TempDir()
		seg := strings.Repeat("d", 100)
		longName := seg + "/" + seg + "/" + seg + ".txt"
		if err := os.MkdirAll(filepath.Join(dir, seg, seg), 0o700); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{"in.txt": "x", "out.txt": strings.Repeat("x", n+1), longName: strings.Repeat("x", n+1)} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		h := enginetest.New(t, withMaxResultBytes(toolRoster("5"), strconv.Itoa(n)), map[string][]fake.Step{"author": {
			toolStepWith(
				call("c1", tools.NameReadFile, `{"path":"in.txt"}`),
				call("c2", tools.NameReadFile, `{"path":"out.txt"}`),
				call("c3", tools.NameReadFile, `{"path":"`+longName+`"}`),
			),
			enginetest.Reply("final answer"),
		}})
		reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
		if err != nil {
			t.Fatalf("limit %d: %v", n, err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		calls := toolCalls(t, h, reply.TurnID)
		wantCalls(t, calls,
			[2]string{journal.ToolCallExecuted, ""},
			[2]string{journal.ToolCallError, tools.ErrCodeTooLarge},
			[2]string{journal.ToolCallError, tools.ErrCodeTooLarge},
		)
		for _, c := range calls {
			wantConfiguredLimit(t, c, int64(n))
		}
		sent := toolMessages(h)
		if !strings.Contains(sent["c1"], "\nx\n") {
			t.Errorf("limit %d: the ordinary result was not delivered: %q", n, sent["c1"])
		}
		for i, id := range []string{"c2", "c3"} {
			text := mcpResultText(t, h, calls[i+1])
			if len(text) > tools.MaxFixedTextBytes || !strings.Contains(sent[id], text) {
				t.Errorf("limit %d: %s journaled %q, delivered %q", n, id, text, sent[id])
			}
			if strings.Contains(sent[id], strings.Repeat("x", n+1)) {
				t.Errorf("limit %d: %s delivered the over-limit content", n, id)
			}
		}
		fixed := tools.TooLargeText(n)
		if got := mcpResultText(t, h, calls[2]); got != fixed {
			t.Errorf("limit %d: the long path's error is %q, want the fixed text %q", n, got, fixed)
		}
		if n == 1 && len(fixed) <= n {
			t.Errorf("the fixed text %q is not longer than the setting", fixed)
		}
		if got := wantEveryResultEvent(t, h); got != len(calls) {
			t.Errorf("limit %d: %d result records for %d calls", n, got, len(calls))
		}
	}
}
