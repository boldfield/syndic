package engine_test

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

const (
	allowanceLineMark       = "allowance: about "
	authorAllowanceStatment = "No further tool calls are available in this turn: no allowance remains for another result. Answer from what you have."
)

// allowanceLines are the allowance lines among the user messages of req.
func allowanceLines(req transport.CompleteRequest) []string {
	var lines []string
	for _, m := range req.Messages {
		if m.Role == "user" && strings.HasPrefix(m.Content, allowanceLineMark) {
			lines = append(lines, m.Content)
		}
	}
	return lines
}

// After each step the author's next request carries the allowance line as a
// user message of its own, never in a tool message; each later request is the
// one before with messages appended, so the earlier lines stay, newest last.
func TestStepAllowanceLineAfterEachStep(t *testing.T) {
	dir := workspaceDir(t)
	const steps = 20
	script := make([]fake.Step, 0, steps+1)
	for i := 0; i < steps; i++ {
		script = append(script, toolStepWith(readCall("c"+strconv.Itoa(i))))
	}
	script = append(script, enginetest.Reply("done"))
	h := enginetest.New(t, toolRoster("30"), map[string][]fake.Step{"author": script})
	limited := observeAllowanceLimited(t, h)
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	if limited() {
		t.Errorf("the author is recorded as limited by allowance")
	}
	reqs := requestsOf(h, "author")
	if len(reqs) != steps+1 {
		t.Fatalf("%d author requests, want %d", len(reqs), steps+1)
	}
	if n := len(allowanceLines(reqs[0])); n != 0 {
		t.Errorf("the first request carries %d allowance lines", n)
	}
	for i := 1; i < len(reqs); i++ {
		lines := allowanceLines(reqs[i])
		if len(lines) != i {
			t.Fatalf("request %d carries %d allowance lines, want %d", i, len(lines), i)
		}
		last := reqs[i].Messages[len(reqs[i].Messages)-1]
		if last.Role != "user" || last.Content != lines[i-1] {
			t.Errorf("request %d does not end with its allowance line: %+v", i, last)
		}
		if !reflect.DeepEqual(reqs[i].Messages[:len(reqs[i-1].Messages)], reqs[i-1].Messages) {
			t.Errorf("request %d is not the one before with messages appended", i)
		}
		for _, m := range reqs[i].Messages {
			if m.Role == "tool" && strings.Contains(m.Content, allowanceLineMark) {
				t.Errorf("request %d: a tool message carries the line: %q", i, m.Content)
			}
		}
		fig := strings.TrimSuffix(strings.TrimPrefix(lines[i-1], allowanceLineMark), " bytes of further tool results in total")
		n, err := strconv.ParseInt(fig, 10, 64)
		if err != nil || n <= 65536 || n%1024 != 0 || len(lines[i-1]) > 96 {
			t.Errorf("request %d: line %q, want a multiple of 1,024 above max_result_bytes within 96 bytes", i, lines[i-1])
		}
		if len(reqs[i].Tools) == 0 {
			t.Errorf("request %d offers no tools", i)
		}
	}
}

// An author whose allowance runs out is sent no definitions and the allowance
// statement, without the line; if it returns calls the turn ends tool_limit.
func TestStepLimitedAuthorGetsAllowanceStatement(t *testing.T) {
	for _, calls := range []bool{false, true} {
		dir := workspaceDir(t)
		script := []fake.Step{toolStepWith(readCall("c1"))}
		if calls {
			script = append(script, toolStepWith(readCall("c2")))
		} else {
			script = append(script, enginetest.Reply("done"))
		}
		h := enginetest.New(t, toolRoster("10")+"result_floor_bytes = 65536\n", map[string][]fake.Step{"author": script}, enginetest.WithContextBound("author", 82366))
		limited := observeAllowanceLimited(t, h)
		reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
		if err != nil {
			t.Fatal(err)
		}
		if calls {
			wantEnd(t, h, reply.TurnID, engine.StateIncomplete, "tool_limit")
		} else {
			wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
		}
		if !limited() {
			t.Errorf("the author is not recorded as limited by allowance")
		}
		if !calls {
			// Limited by allowance with calls remaining: the limit is not
			// reached and the allowance is exhausted.
			wantAllowanceFigure(t, h, reply.TurnID, 1, 10, journal.AuthorToolsLimitNotReached, journal.AuthorToolsAllowanceExhausted)
		}
		reqs := requestsOf(h, "author")
		wantFinalNoTool(t, reqs[1])
		if last := reqs[1].Messages[len(reqs[1].Messages)-1]; last.Content != authorAllowanceStatment {
			t.Errorf("the limited request ends with %q", last.Content)
		}
		if n := len(allowanceLines(reqs[1])); n != 0 {
			t.Errorf("a request with the statement carries %d allowance lines", n)
		}
	}
}

// With the call bound spent as well, the call bound's statement is sent and
// no allowance line.
func TestStepCallBoundAndAllowanceBothSpentSendsTheBoundsStatement(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, toolRoster("1")+"result_floor_bytes = 65536\n", map[string][]fake.Step{"author": {
		toolStepWith(readCall("c1")),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 82366))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	wantAllowanceFigure(t, h, reply.TurnID, 1, 1, journal.AuthorToolsLimitReached, journal.AuthorToolsAllowanceExhausted)
	reqs := requestsOf(h, "author")
	wantFinalNoTool(t, reqs[1])
	if last := reqs[1].Messages[len(reqs[1].Messages)-1]; !strings.Contains(last.Content, "the bound on tool calls has been reached") {
		t.Errorf("the request ends with %q, want the call bound's statement", last.Content)
	}
	if n := len(allowanceLines(reqs[1])); n != 0 {
		t.Errorf("%d allowance lines", n)
	}
}

// observeAllowanceLimited returns a reader of whether the author of the turn's
// latest loop was limited by allowance, once the turn has ended in memory.
func observeAllowanceLimited(t *testing.T, h *enginetest.Harness) func() bool {
	t.Helper()
	ended := make(chan bool, 1)
	h.Engine.SetAllowanceHook(func(limited bool) { ended <- limited })
	return func() bool {
		t.Helper()
		select {
		case limited := <-ended:
			return limited
		case <-time.After(10 * time.Second):
			t.Fatal("the turn did not end")
			return false
		}
	}
}
