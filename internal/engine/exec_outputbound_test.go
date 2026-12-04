package engine_test

import (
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
)

// outputBoundRoster has a floor of 512 and a configured output bound of 2,000.
const outputBoundRoster = "result_floor_bytes = 512\n\n[tools.exec]\nmax_output_bytes = 2000\n"

// outputBoundRun runs a turn in which the author calls bash once for each of
// argsJSON in one step, under the context bound (0 for the harness default).
// The referee allows and the backend has a script for each of cmdScripts.
func outputBoundRun(t *testing.T, bound int, argsJSON []string, cmdScripts []sandbox.FakeScript) (stepRun, *probeBackend) {
	t.Helper()
	area := t.TempDir()
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	scripts = append(scripts, cmdScripts...)
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	waitAreaGoneAtCleanup(t, area)
	step := make([]transport.ToolCall, 0, len(argsJSON))
	for i, a := range argsJSON {
		step = append(step, call("b"+strconv.Itoa(i), tools.NameBash, a))
	}
	author := []fake.Step{toolStepWith(step...)}
	for range cmdScripts {
		author = append(author, enginetest.Reply(commandAllow))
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
	h := enginetest.New(t, execRoster("\n[tools]\nmax_calls_per_turn = 30\n"+outputBoundRoster), map[string][]fake.Step{"author": author}, opts...)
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
	// allowance below 3,024; at it, the allowance is at least 3,024.
	r, be := outputBoundRun(t, first-1, []string{`{"command":"echo hi","max_output_bytes":2000}`}, nil)
	if !r.completed() {
		t.Fatalf("turn ended %v", r.row)
	}
	c := r.calls(t)[0]
	wantRefusedUnentered(t, c, true)
	if lim := *c.Result.ResultLimit; lim >= 3024 {
		t.Errorf("refused with an allowance of %d, want below 3024", lim)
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

	r, _ = outputBoundRun(t, first, []string{`{"command":"echo hi","max_output_bytes":2000}`}, quiet())
	c = r.calls(t)[0]
	if *c.Result.ResultLimit < 3024 || !*c.Result.Entered {
		t.Errorf("ran with limit %d entered %v, want at least 3024 and entered", *c.Result.ResultLimit, *c.Result.Entered)
	}
	recs := execRecords(t, r)
	if len(recs) != 1 || recs[0].MaxOutputBytesEffective == nil || *recs[0].MaxOutputBytesEffective != 2000 {
		t.Fatalf("command records %+v, want one with max_output_bytes_effective 2000", recs)
	}

	// Under the same bound the call asking for less runs, after one that is
	// refused: the refusal took nothing from either count.
	r, _ = outputBoundRun(t, first-1, []string{`{"command":"echo a","max_output_bytes":2000}`, `{"command":"echo b","max_output_bytes":100}`}, quiet())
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

// The bound in effect is the lesser of the argument and the configured bound,
// whatever the allowance; the rendered result gains no member for it.
func TestBashOutputBoundInEffect(t *testing.T) {
	cases := []struct {
		args      string
		output    int
		effective int
		kept      int
		truncated bool
	}{
		{`{"command":"x","max_output_bytes":2000}`, 1500, 2000, 1500, false},
		{`{"command":"x","max_output_bytes":2000}`, 50000, 2000, -1, true},
		{`{"command":"x","max_output_bytes":1}`, 10, 1, 1, true},
		{`{"command":"x","max_output_bytes":999999}`, 3000, 2000, -1, true},
		{`{"command":"x"}`, 3000, 2000, -1, true},
	}
	for _, tc := range cases {
		script := sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte(strings.Repeat("a", tc.output))}}}
		r, _ := outputBoundRun(t, 0, []string{tc.args}, []sandbox.FakeScript{script})
		recs := execRecords(t, r)
		if len(recs) != 1 || recs[0].MaxOutputBytesEffective == nil || *recs[0].MaxOutputBytesEffective != tc.effective {
			t.Fatalf("%s: records %+v, want effective %d", tc.args, recs, tc.effective)
		}
		text := mcpResultText(t, r.h, r.calls(t)[0])
		if strings.Contains(text, "max_output_bytes") {
			t.Errorf("%s: the result names max_output_bytes: %s", tc.args, text)
		}
		if !strings.Contains(text, "\ntruncated: "+strconv.FormatBool(tc.truncated)+"\n") {
			t.Errorf("%s (%d bytes): truncated want %v in %s", tc.args, tc.output, tc.truncated, text)
		}
		if tc.kept >= 0 && !strings.Contains(text, "output_bytes_kept: "+strconv.Itoa(tc.kept)+"\n") {
			t.Errorf("%s: want %d kept in %s", tc.args, tc.kept, text)
		}
		if len(text) > tc.effective+command.FramingBytes {
			t.Errorf("%s: rendered %d bytes, over %d", tc.args, len(text), tc.effective+command.FramingBytes)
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
