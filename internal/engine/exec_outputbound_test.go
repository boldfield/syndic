package engine_test

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/command"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// outputBoundRoster has a floor of 512 and a configured output bound of 2,000.
const outputBoundRoster = "\n[tools.exec]\nmax_output_bytes = 2000\n"

// outputBoundRun runs a turn in which the author calls bash once for each of
// argsJSON in one step, under the context bound (0 for the harness default).
// The referee allows and the backend has a script for each of cmdScripts.
func outputBoundRun(t *testing.T, bound int, argsJSON []string, cmdScripts []sandbox.FakeScript) (stepRun, *probeBackend) {
	t.Helper()
	return outputBoundRunWith(t, bound, "max_calls_per_turn = 30\n", "", argsJSON, cmdScripts)
}

// outputBoundRunWith is outputBoundRun over a roster with toolsTable added to
// its [tools] table and execTable to its [tools.exec] table.
func outputBoundRunWith(t *testing.T, bound int, toolsTable, execTable string, argsJSON []string, cmdScripts []sandbox.FakeScript) (stepRun, *probeBackend) {
	t.Helper()
	return outputBoundSteps(t, bound, toolsTable, execTable, [][]string{argsJSON}, []int{len(cmdScripts)}, cmdScripts)
}

// outputBoundSteps is outputBoundRunWith for an author whose tool steps are
// steps, the referee allowing allows[i] commands in step i; cmdScripts are the
// backend's scripts for the commands that run, in order.
func outputBoundSteps(t *testing.T, bound int, toolsTable, execTable string, steps [][]string, allows []int, cmdScripts []sandbox.FakeScript) (stepRun, *probeBackend) {
	t.Helper()
	area := t.TempDir()
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	scripts = append(scripts, cmdScripts...)
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	waitAreaGoneAtCleanup(t, area)
	var author []fake.Step
	id := 0
	for i, argsJSON := range steps {
		calls := make([]transport.ToolCall, 0, len(argsJSON))
		for _, a := range argsJSON {
			calls = append(calls, call("b"+strconv.Itoa(id), tools.NameBash, a))
			id++
		}
		author = append(author, toolStepWith(calls...))
		for range allows[i] {
			author = append(author, enginetest.Reply(commandAllow))
		}
	}
	author = append(author, enginetest.Reply("final answer"))
	opts := append(refereeOpts(), enginetest.WithExec(engine.ExecOptions{
		Backend:  be,
		Shells:   []string{fakeShell(t, "bash")},
		SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
		TempDir:  area,
	}))
	if bound > 0 {
		opts = append(opts, enginetest.WithContextBound("author", bound))
	}
	h := enginetest.New(t, execRoster("\n[tools]\nresult_floor_bytes = 512\n"+toolsTable+outputBoundRoster+execTable), map[string][]fake.Step{"author": author}, opts...)
	reply, err := h.Engine.Submit(toolReq("s1", "exec", workspaceDir(t)))
	if err != nil {
		if strings.Contains(err.Error(), "budget") {
			return stepRun{}, be
		}
		t.Fatal(err)
	}
	return stepRun{h: h, turn: reply.TurnID, row: waitEnded(t, h, reply.TurnID)}, be
}

func quiet() []sandbox.FakeScript {
	return []sandbox.FakeScript{{Chunks: []sandbox.FakeChunk{{Data: []byte("out\n")}}}}
}

// execRecords is the command records of the turn.
func execRecords(t *testing.T, r stepRun) []journal.ExecCall {
	t.Helper()
	cs, err := r.h.Store.ExecCallsByTurn(r.turn)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// A call is run only when its allowance holds the bound in effect plus 1,024.
// Below that it is refused: nothing is begun, the refusal records the allowance
// and not entered, and it names the argument. A smaller bound then runs under
// the same allowance, and a refusal counts against no call bound.
func TestBashOutputBoundAllowanceTest(t *testing.T) {
	ran := func(b int) bool {
		r, _ := outputBoundRun(t, b, []string{`{"command":"echo hi","max_output_bytes":2000}`}, quiet())
		if !r.completed() {
			return false
		}
		cs := r.calls(t)
		return len(cs) == 1 && cs[0].Status == journal.ToolCallExecuted
	}
	first := firstBound(t, 3000, 128000, ran)

	// Under the least bound at which it runs the call is refused, with an
	// allowance of 3,023; at it, the allowance is 3,024.
	r, be := outputBoundRun(t, first-1, []string{`{"command":"echo hi","max_output_bytes":2000}`}, nil)
	if !r.completed() {
		t.Fatalf("turn ended %v", r.row)
	}
	c := r.calls(t)[0]
	wantRefusedUnentered(t, c, true)
	if lim := *c.Result.ResultLimit; lim != 3023 {
		t.Errorf("refused with an allowance of %d, want 3023 (one below the bound in effect plus 1,024)", lim)
	}
	text := mcpResultText(t, r.h, c)
	if !strings.HasPrefix(text, "the command's output may be 2000 bytes and the allowance is ") || !strings.HasSuffix(text, "; the command was not run; ask for less with max_output_bytes") {
		t.Errorf("refusal text %q", text)
	}
	if n := len(execRecords(t, r)); n != 0 {
		t.Errorf("%d command records for a refused call", n)
	}
	if got := len(be.seen()); got != 0 {
		t.Errorf("%d commands started", got)
	}
	wantNothingBuilt(t, r)

	r, _ = outputBoundRun(t, first, []string{`{"command":"echo hi","max_output_bytes":2000}`}, quiet())
	c = r.calls(t)[0]
	if *c.Result.ResultLimit != 3024 || !*c.Result.Entered {
		t.Errorf("ran with limit %d entered %v, want exactly 3024 and entered", *c.Result.ResultLimit, *c.Result.Entered)
	}
	recs := execRecords(t, r)
	if len(recs) != 1 || recs[0].MaxOutputBytesEffective == nil || *recs[0].MaxOutputBytesEffective != 2000 {
		t.Fatalf("command records %+v, want one with max_output_bytes_effective 2000", recs)
	}

	// Under the same bound the call asking for less runs, after one that is
	// refused: the refusal took nothing from either count, both being one.
	r, _ = outputBoundRunWith(t, first-1, "max_calls_per_turn = 1\n", "max_calls = 1\n", []string{`{"command":"echo a","max_output_bytes":2000}`, `{"command":"echo b","max_output_bytes":100}`}, quiet())
	cs := r.calls(t)
	if len(cs) != 2 {
		t.Fatalf("%d calls", len(cs))
	}
	wantRefusedUnentered(t, cs[0], true)
	if cs[1].Status != journal.ToolCallExecuted {
		t.Fatalf("second call status %q: %s", cs[1].Status, mcpResultText(t, r.h, cs[1]))
	}
	recs = execRecords(t, r)
	if len(recs) != 1 || *recs[0].MaxOutputBytesEffective != 100 {
		t.Errorf("command records %+v, want one with 100", recs)
	}
}

// wantNothingBuilt asserts that a turn's scratch was never built and no
// referee was asked: the journal holds no observation and no decision.
func wantNothingBuilt(t *testing.T, r stepRun) {
	t.Helper()
	err := r.h.Store.Tx(func(tx *journal.Tx) error {
		obs, err := tx.Observations(r.turn)
		if err != nil || len(obs) != 0 {
			t.Errorf("observations %d, err %v: the scratch was built", len(obs), err)
		}
		ds, err := tx.RefereeDecisionsByTurn(r.turn)
		if err != nil || len(ds) != 0 {
			t.Errorf("referee decisions %d, err %v", len(ds), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Without the argument the bound in effect is the configured one: a call below
// that plus 1,024 is refused naming the argument, with no scratch directory,
// no referee request and no command record; at it, the call runs as today.
func TestBashOutputBoundAllowanceTestWithoutArgument(t *testing.T) {
	args := []string{`{"command":"echo hi"}`}
	ran := func(b int) bool {
		r, _ := outputBoundRun(t, b, args, quiet())
		return r.completed() && r.calls(t)[0].Status == journal.ToolCallExecuted
	}
	first := firstBound(t, 3000, 128000, ran)

	r, be := outputBoundRun(t, first-1, args, nil)
	if !r.completed() {
		t.Fatalf("turn ended %v", r.row)
	}
	c := r.calls(t)[0]
	wantRefusedUnentered(t, c, true)
	if lim := *c.Result.ResultLimit; lim != 3023 {
		t.Errorf("refused with an allowance of %d, want 3023", lim)
	}
	if text := mcpResultText(t, r.h, c); !strings.Contains(text, "may be 2000 bytes") || !strings.HasSuffix(text, "ask for less with max_output_bytes") {
		t.Errorf("refusal text %q", text)
	}
	if n := len(execRecords(t, r)); n != 0 {
		t.Errorf("%d command records for a refused call", n)
	}
	if got := len(be.seen()); got != 0 {
		t.Errorf("%d commands started", got)
	}
	if es, err := os.ReadDir(be.area); err != nil || len(es) != 0 {
		t.Errorf("engine temporary area holds %v after the refused call, err %v", es, err)
	}
	wantNothingBuilt(t, r)
	if n := len(requestsOf(r.h, "author")); n != 2 {
		t.Errorf("%d author requests, want the step and the answer, with no referee request", n)
	}

	r, _ = outputBoundRun(t, first, args, quiet())
	if c := r.calls(t)[0]; *c.Result.ResultLimit != 3024 || !*c.Result.Entered {
		t.Errorf("ran with limit %d entered %v, want exactly 3024 and entered", *c.Result.ResultLimit, *c.Result.Entered)
	}
}

// With the bound on bash calls spent, a call whose allowance holds the floor
// but not the bound in effect plus 1,024 gets exec_call_limit. (A call below
// the floor gets rule 1's context_limit; a caller left with no allowance by a
// step is limited, so it can no longer be asked for in a later step.)
func TestBashOutputBoundCallLimitBeforeAllowanceTest(t *testing.T) {
	// The first call spends the one bash call; its output grows the context, so
	// the second call, asked for in the same step, has the smaller allowance
	// (a caller left with none is limited and asks for no further step).
	first := `{"command":"echo a","max_output_bytes":1500}`
	second := `{"command":"echo b"}`
	big := sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte(strings.Repeat("a", 1500))}}}
	run := func(b int) (stepRun, bool) {
		r, _ := outputBoundSteps(t, b, "max_calls_per_turn = 5\n", "max_calls = 1\n", [][]string{{first, second}}, []int{1}, []sandbox.FakeScript{big})
		if !r.completed() {
			return r, false
		}
		cs := r.calls(t)
		return r, len(cs) == 2 && cs[0].Status == journal.ToolCallExecuted
	}
	ok := func(b int) bool {
		r, ran := run(b)
		return ran && r.calls(t)[1].Result.ErrorCode == "exec_call_limit"
	}
	least := firstBound(t, 3000, 128000, ok)
	r, _ := run(least)
	c := r.calls(t)[1]
	if c.Result.ErrorCode != "exec_call_limit" {
		t.Errorf("the second call: %+v, want exec_call_limit", c.Result)
	}
	if lim := *c.Result.ResultLimit; lim < 512 {
		t.Errorf("exec_call_limit with an allowance of %d, want at least the floor of 512", lim)
	}
	if n := len(execRecords(t, r)); n != 1 {
		t.Errorf("%d command records, want the first call's only", n)
	}
}

// The bound in effect is the lesser of the argument and the configured bound,
// whatever the allowance; the rendered result gains no member for it, and the
// command's journal row and its exec_call event carry the bound.
func TestBashOutputBoundInEffect(t *testing.T) {
	cases := []struct {
		args      string
		output    string
		effective int
		kept      int
		truncated bool
	}{
		{`{"command":"x","max_output_bytes":2000}`, strings.Repeat("a", 1500), 2000, 1500, false},
		{`{"command":"x","max_output_bytes":2000}`, strings.Repeat("a", 50000), 2000, -1, true},
		{`{"command":"x","max_output_bytes":1}`, strings.Repeat("a", 10), 1, 1, true},
		{`{"command":"x","max_output_bytes":1}`, "\xff\xfeabc", 1, 0, true},
		{`{"command":"x","max_output_bytes":1}`, "\u00e9abc", 1, 0, true},
		{`{"command":"x","max_output_bytes":999999}`, strings.Repeat("a", 3000), 2000, -1, true},
		{`{"command":"x"}`, strings.Repeat("a", 3000), 2000, -1, true},
	}
	for _, tc := range cases {
		script := sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte(tc.output)}}}
		r, _ := outputBoundRun(t, 0, []string{tc.args}, []sandbox.FakeScript{script})
		recs := execRecords(t, r)
		if len(recs) != 1 || recs[0].MaxOutputBytesEffective == nil || *recs[0].MaxOutputBytesEffective != tc.effective {
			t.Fatalf("%s: records %+v, want effective %d", tc.args, recs, tc.effective)
		}
		var event map[string]any
		for _, ev := range evidenceOf(t, r.h, r.turn, 100) {
			if ev.Kind == wire.EventKindExecCall {
				if err := json.Unmarshal(ev.Data, &event); err != nil {
					t.Fatal(err)
				}
			}
		}
		if event["max_output_bytes_effective"] != float64(tc.effective) {
			t.Errorf("%s: exec_call event %v, want max_output_bytes_effective %d", tc.args, event, tc.effective)
		}
		text := mcpResultText(t, r.h, r.calls(t)[0])
		if strings.Contains(text, "max_output_bytes") {
			t.Errorf("%s: the result names max_output_bytes: %s", tc.args, text)
		}
		if !strings.Contains(text, "\ntruncated: "+strconv.FormatBool(tc.truncated)+"\n") {
			t.Errorf("%s (%d bytes): truncated want %v in %s", tc.args, len(tc.output), tc.truncated, text)
		}
		if !strings.Contains(text, "output_bytes_total: "+strconv.Itoa(len(tc.output))+"\n") {
			t.Errorf("%s: want %d total in %s", tc.args, len(tc.output), text)
		}
		if tc.kept >= 0 {
			if !strings.Contains(text, "output_bytes_kept: "+strconv.Itoa(tc.kept)+"\n") {
				t.Errorf("%s: want %d kept in %s", tc.args, tc.kept, text)
			}
			if want := "output_sha256: " + sha256Hex(tc.output[:tc.kept]) + "\n"; !strings.Contains(text, want) {
				t.Errorf("%s: want %q in %s", tc.args, want, text)
			}
		}
		if len(text) > tc.effective+command.FramingBytes {
			t.Errorf("%s: rendered %d bytes, over %d", tc.args, len(text), tc.effective+command.FramingBytes)
		}
		if tc.output == strings.Repeat("a", 50000) {
			// The kept prefix is the longest whose rendering is within 2,000:
			// the output after the view line fills the bound, so one more
			// byte of this ASCII output would not fit.
			_, out, _ := strings.Cut(text[strings.Index(text, "\nview: ")+1:], "\n")
			if len(out) != 2000 || !strings.Contains(text, "output_bytes_kept: 2000\n") {
				t.Errorf("%s: kept %d bytes of output, want exactly 2000", tc.args, len(out))
			}
		}
	}
}

// The referee is given the command and not the argument: its request for a call
// with max_output_bytes is byte for byte the request without it.
func TestBashOutputBoundRefereeRequestUnchanged(t *testing.T) {
	refereeRequest := func(args string) string {
		r, _ := outputBoundRun(t, 0, []string{args}, quiet())
		reqs := requestsOf(r.h, "author")
		if len(reqs) != 3 {
			t.Fatalf("%s: %d author requests, want the step, the referee's and the answer", args, len(reqs))
		}
		req := reqs[1]
		b, err := json.Marshal(struct {
			Model    string
			Messages []transport.Message
			Max      int
			Tools    []transport.Tool
		}{req.Model, req.Messages, req.MaxOutputTokens, req.Tools})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	without := refereeRequest(`{"command":"echo hi"}`)
	for _, args := range []string{`{"command":"echo hi","max_output_bytes":300}`, `{"command":"echo hi","max_output_bytes":999999}`} {
		if with := refereeRequest(args); with != without {
			t.Errorf("%s: referee request differs:\n%s\n%s", args, with, without)
		}
	}
}

// An argument of 0, a negative number or a fraction is an invalid argument.
func TestBashOutputBoundInvalidArguments(t *testing.T) {
	r, _ := outputBoundRun(t, 0, []string{`{"command":"x","max_output_bytes":0}`, `{"command":"x","max_output_bytes":-5}`, `{"command":"x","max_output_bytes":1.5}`}, nil)
	for _, c := range r.calls(t) {
		if c.Result == nil || c.Result.ErrorCode != tools.ErrCodeBadArguments {
			t.Errorf("call %s result %+v, want bad_arguments", c.ProviderCallID, c.Result)
		}
	}
	if n := len(execRecords(t, r)); n != 0 {
		t.Errorf("%d command records", n)
	}
}
