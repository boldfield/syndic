package engine_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// stepRun is a turn run to its end under one context bound.
type stepRun struct {
	h    *enginetest.Harness
	turn string
	row  *journal.TurnRow
}

// stepFixture is a turn whose scripts and options are rebuilt for each run, so
// that a test can run it under many bounds.
type stepFixture struct {
	roster  string
	preset  string
	scripts func() map[string][]fake.Step
	dir     func(t *testing.T) string
	// options are the harness options for a run with the given bound.
	options func(bound int) []enginetest.Option
}

func (f stepFixture) run(t *testing.T, bound int) stepRun {
	t.Helper()
	dir := ""
	if f.dir != nil {
		dir = f.dir(t)
	} else {
		dir = workspaceDir(t)
	}
	h := enginetest.New(t, f.roster, f.scripts(), f.options(bound)...)
	reply, err := h.Engine.Submit(toolReq("s1", f.preset, dir))
	if err != nil {
		// A bound too small for the projection at submission: no turn.
		if strings.Contains(err.Error(), "budget") {
			return stepRun{}
		}
		t.Fatal(err)
	}
	return stepRun{h: h, turn: reply.TurnID, row: waitEnded(t, h, reply.TurnID)}
}

// firstBound is the least context bound in (lo, hi] under which ok holds,
// given that it does not hold at lo, does at hi, and is monotone between.
func firstBound(t *testing.T, lo, hi int, ok func(bound int) bool) int {
	t.Helper()
	if ok(lo) || !ok(hi) {
		t.Fatalf("predicate must fail at %d and hold at %d", lo, hi)
	}
	for lo+1 < hi {
		mid := lo + (hi-lo)/2
		if ok(mid) {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi
}

func (r stepRun) calls(t *testing.T) []journal.ToolCall { return toolCalls(t, r.h, r.turn) }

func (r stepRun) completed() bool {
	return r.row != nil && (r.row.TerminalState == engine.StateSoloComplete || r.row.TerminalState == engine.StateApproved)
}

// wantRefusedUnentered checks that the call was answered context_limit without
// being entered and with the allowance it was refused recorded only when
// allowanceRecorded says so.
func wantRefusedUnentered(t *testing.T, c journal.ToolCall, allowanceRecorded bool) {
	t.Helper()
	r := c.Result
	if c.Status != journal.ToolCallError || r == nil || r.ErrorCode != tools.ErrCodeContextLimit {
		t.Fatalf("call %s: status %q result %+v, want context_limit", c.Name, c.Status, r)
	}
	if r.Entered == nil || *r.Entered {
		t.Errorf("call %s entered = %v, want false", c.Name, r.Entered)
	}
	if got := r.ResultLimit != nil; got != allowanceRecorded {
		t.Errorf("call %s records a result limit = %v, want %v", c.Name, got, allowanceRecorded)
	}
	if allowanceRecorded && (r.LimitSource == nil || *r.LimitSource != journal.LimitSourceAllowance) {
		t.Errorf("call %s limit source %v, want allowance", c.Name, r.LimitSource)
	}
}

func authorFixture(preset, roster string, steps func() []fake.Step) stepFixture {
	return stepFixture{
		roster:  roster,
		preset:  preset,
		scripts: func() map[string][]fake.Step { return map[string][]fake.Step{"author": steps()} },
		options: func(bound int) []enginetest.Option {
			return []enginetest.Option{enginetest.WithContextBound("author", bound)}
		},
	}
}

// A step of five calls, one malformed, one with invalid arguments and three to
// run: the engine's own answers are decided before anything runs and the three
// others are priced at 256 bytes each. Replacing the three by calls the
// engine answers itself lowers the least bound the step needs by about their
// reservations; and under one bound less than the step needs no call runs and
// the turn ends budget:context naming the caller.
func TestStepSkeletonPricesTheCallsToRun(t *testing.T) {
	malformed := transport.ToolCall{ID: "c1", Type: "other", Function: transport.ToolCallFunction{Name: tools.NameReadFile, Arguments: `{}`}}
	mk := func(third, fourth, fifth transport.ToolCall) stepFixture {
		return authorFixture("readsolo", toolRoster("10"), func() []fake.Step {
			return []fake.Step{toolStepWith(malformed, call("c2", tools.NameReadFile, `{"path":"a.txt","limit":"many"}`), third, fourth, fifth), enginetest.Reply("done")}
		})
	}
	run := mk(readCall("c3"), call("c4", tools.NameListDir, `{"path":"."}`), readCall("c5"))
	decided := mk(call("c3", "nosuchtool", `{}`), call("c4", "nosuchtool", `{}`), call("c5", "nosuchtool", `{}`))
	need := func(f stepFixture) int {
		return firstBound(t, 2000, 128000, func(b int) bool { return f.run(t, b).completed() })
	}
	withRuns, withoutRuns := need(run), need(decided)
	// 256 bytes a call at one token a byte, less the bytes of an answer the
	// engine gives itself, with the 10% context margin.
	if d := withRuns - withoutRuns; d < 400 || d > 1100 {
		t.Errorf("three calls to run need %d tokens more than three decided answers, want about their reservations (768 bytes)", d)
	}

	r := run.run(t, withRuns-1)
	if r.row.TerminalState != engine.StateIncomplete || r.row.TerminalReason != "budget:context:author" {
		t.Fatalf("turn ended %q %q, want incomplete budget:context:author", r.row.TerminalState, r.row.TerminalReason)
	}
	for _, c := range r.calls(t) {
		if c.Status == journal.ToolCallExecuted || (c.Result != nil && c.Result.Entered != nil && *c.Result.Entered) {
			t.Errorf("call %s ran though the skeleton did not fit", c.Name)
		}
	}

	// At the least bound the skeleton fits and the allowances are below the
	// floor; with room the same step runs its three calls.
	r = run.run(t, 30000)
	if !r.completed() {
		t.Fatalf("turn ended %q %q", r.row.TerminalState, r.row.TerminalReason)
	}
	wantCalls(t, r.calls(t),
		[2]string{journal.ToolCallError, "malformed_call"},
		[2]string{journal.ToolCallError, tools.ErrCodeBadArguments},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
	)
}

// A file read within the allowance is delivered whole, with the allowance as
// its source when the allowance is the lesser of the two limits.
func TestStepReadWithinAllowanceIsDeliveredWhole(t *testing.T) {
	dir := workspaceDir(t)
	body := strings.Repeat("0123456789abcdef\n", 600)
	if err := os.WriteFile(filepath.Join(dir, "mid.txt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	h := enginetest.New(t, toolRoster("10")+"result_floor_bytes = 512\n", map[string][]fake.Step{"author": {
		toolStepWith(call("c1", tools.NameReadFile, `{"path":"mid.txt"}`)),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 30000))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""})
	if r := calls[0].Result; r.LimitSource == nil || *r.LimitSource != journal.LimitSourceAllowance || r.ResultLimit == nil || *r.ResultLimit < int64(len(body)) {
		t.Errorf("result limit %v source %v, want an allowance of at least %d", r.ResultLimit, r.LimitSource, len(body))
	}
	if m := toolMessages(h)["c1"]; !strings.Contains(m, body) {
		t.Errorf("the file was not delivered whole (%d bytes of message)", len(m))
	}
}

// A search that finds more than the allowance holds reports a size of at least
// the bytes it had when it stopped.
func TestStepSearchOverAllowanceReportsAtLeast(t *testing.T) {
	dir := workspaceDir(t)
	body := strings.Repeat("a needle on every line of this file\n", 3000)
	if err := os.WriteFile(filepath.Join(dir, "hay.txt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	h := enginetest.New(t, toolRoster("10")+"result_floor_bytes = 512\n", map[string][]fake.Step{"author": {
		toolStepWith(call("c1", tools.NameSearchFiles, `{"pattern":"needle"}`)),
		enginetest.Reply("done"),
	}}, enginetest.WithContextBound("author", 30000))
	reply, err := h.Engine.Submit(toolReq("s1", "readsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeContextLimit})
	if m := toolMessages(h)["c1"]; !strings.Contains(m, "the result is at least ") || !strings.Contains(m, " and the allowance is ") {
		t.Errorf("message %q, want the size as at least and the allowance", m)
	}
	if r := calls[0].Result; r.LimitSource == nil || *r.LimitSource != journal.LimitSourceAllowance {
		t.Errorf("limit source %v, want allowance", r.LimitSource)
	}
}

// A page larger than the allowance is context_limit with its size stated as
// more than the allowance.
func TestStepWebFetchOverAllowanceReportsMoreThan(t *testing.T) {
	page := strings.Repeat("p", 60000)
	sh := newFetchHarness(t, searchRoster("\n[tools]\nresult_floor_bytes = 512\n"), map[string][]fake.Step{
		"author": {toolStepWith(fetchCall("c1", "https://"+fetchHost+"/page")), allowReply(), enginetest.Reply("final answer")},
	}, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(page)) },
		enginetest.WithContextBound("author", 30000))
	reply, err := sh.Engine.Submit(toolReq("s1", "webonly", ""))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeContextLimit})
	if got := resultText(t, sh, calls[0]); !strings.Contains(got, "the result is more than ") || !strings.Contains(got, " and the allowance is ") {
		t.Errorf("message %q, want the size as more than and the allowance", got)
	}
}

// An MCP read whose result is over the limit an allowance set is
// context_limit, not mcp_result_too_large.
func TestStepMCPReadOverAllowanceIsContextLimit(t *testing.T) {
	roster := strings.Replace(mcpCallRoster, "max_result_bytes = 100\n", "max_result_bytes = 65536\nresult_floor_bytes = 512\n", 1)
	reply := func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: strings.Repeat("r", 60000)}}
	}
	h, _, _, calls := mcpSolo(t, mcpCallHarness{roster: roster, reply: reply, opts: []enginetest.Option{enginetest.WithContextBound("author", 30000)}}, `mcp_0_alpha|{"q":"a"}`)
	wantCodes(t, calls, tools.ErrCodeContextLimit)
	if got := mcpResultText(t, h, calls[0]); !strings.Contains(got, "the allowance is ") {
		t.Errorf("message %q, want the allowance", got)
	}
	if r := calls[0].Result; r.LimitSource == nil || *r.LimitSource != journal.LimitSourceAllowance {
		t.Errorf("limit source %v, want allowance", r.LimitSource)
	}
}

// bigWorkspace is a workspace holding a.txt and big.txt of 68000 bytes.
func bigWorkspace(t *testing.T) string {
	t.Helper()
	dir := workspaceDir(t)
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("0123456789abcdef\n", 4000)), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// readRange is a read of big.txt from its first byte, limit bytes, written with
// the limit padded to five characters so that its arguments are as long
// whichever it is.
func readRange(id string, limit int) transport.ToolCall {
	return call(id, tools.NameReadFile, `{"path":"big.txt","offset":1,"limit":`+fmt.Sprintf("%-5d", limit)+`}`)
}

// allowanceOfFirstCall is the allowance the first of three reads of big.txt is
// run under at the bound, learned from a read that is over it.
func allowanceOfFirstCall(t *testing.T, roster string, bound int) int {
	t.Helper()
	f := authorFixture("readsolo", roster, func() []fake.Step {
		return []fake.Step{toolStepWith(readRange("c1", 60000), readCall("c2"), readCall("c3")), enginetest.Reply("done")}
	})
	f.dir = bigWorkspace
	r := f.run(t, bound)
	c := r.calls(t)[0]
	if c.Result == nil || c.Result.ErrorCode != tools.ErrCodeContextLimit || c.Result.ResultLimit == nil {
		t.Fatalf("probe read: %+v, want context_limit with its allowance", c.Result)
	}
	return int(*c.Result.ResultLimit)
}

// A call past the call bound with no allowance gets call_limit; with calls left
// the same call is context_limit, and so is every later one. Neither is entered.
func TestStepCallLimitOutranksNoAllowance(t *testing.T) {
	const bound = 30000
	roster := func(calls string) string { return toolRoster(calls) + "result_floor_bytes = 512\n" }
	first := allowanceOfFirstCall(t, roster("10"), bound)
	if first < 1000 || first > 60000 {
		t.Fatalf("first allowance %d, want one the read can fill", first)
	}
	// The first call fills its allowance, so the next call's is its
	// reservation, below the floor.
	steps := func() []fake.Step {
		return []fake.Step{toolStepWith(readRange("c1", first), readCall("c2"), readCall("c3")), enginetest.Reply("done")}
	}
	for _, c := range []struct {
		calls string
		want  []string
	}{
		{"1", []string{"", "call_limit", "call_limit"}},
		{"2", []string{"", tools.ErrCodeContextLimit, tools.ErrCodeContextLimit}},
	} {
		f := authorFixture("readsolo", roster(c.calls), steps)
		f.dir = bigWorkspace
		r := f.run(t, bound)
		if !r.completed() {
			t.Fatalf("calls %s: turn ended %q %q", c.calls, r.row.TerminalState, r.row.TerminalReason)
		}
		calls := r.calls(t)
		wantCodes(t, calls, c.want...)
		if e := calls[0].Result.Entered; e == nil || !*e || calls[0].Status != journal.ToolCallExecuted {
			t.Errorf("calls %s: the first call did not run whole: %q entered %v", c.calls, calls[0].Status, e)
		}
		for _, call := range calls[1:] {
			if e := call.Result.Entered; e != nil && *e {
				t.Errorf("calls %s: %s was entered", c.calls, call.Name)
			}
		}
	}
}

// reviewerBound is the reviewer's context bound of the accumulating
// fixtures: smaller than the author's, whose output bound (4096) is also not
// the reviewer's (2048).
const reviewerBound = 110000

// accumulating is a review turn whose author reads big.txt in two steps, the
// second of the given size, and then a third time. The reviewer's context is
// smaller than the author's, so what the reviewer's speculative request holds
// is what runs out first. reserveOff drops the reviewer's reserve, and the
// reviewer has no tools when noReviewerTools is set.
type accumulating struct {
	secondRead      int
	noReviewerTools bool
	reserveOff      bool
	candidate       string
	// bound is the reviewer's context bound; zero is reviewerBound.
	bound int
	// reviewerOutput is reviewer_max_output_tokens; zero leaves the default.
	reviewerOutput int
	// lastStep is the number of calls of the third step; zero is one.
	lastStep int
	// noLastStep leaves out the third step: the second leaves the author
	// limited, and its next request is the final one.
	noLastStep bool
	// secondExtra is the number of reads that follow the second step's own in
	// the same step.
	secondExtra int
	// reviewerSteps are the reviewer's scripted answers.
	reviewerSteps []fake.Step
}

func (a accumulating) fixture() stepFixture {
	roster := strings.Replace(reviewerToolRoster("3", "0"), "max_calls_per_turn = 5", "max_calls_per_turn = 10", 1) + "result_floor_bytes = 512\n"
	if a.noReviewerTools {
		roster = strings.Replace(roster, `reviewer_tools = ["read"]`, "", 1)
	}
	if a.reviewerOutput != 0 {
		roster = strings.Replace(roster, "[tools]\n", fmt.Sprintf("[presets.readreview.budgets]\nreviewer_max_output_tokens = %d\n\n[tools]\n", a.reviewerOutput), 1)
	}
	if a.reserveOff {
		roster += "reviewer_reserve_bytes = 0\n"
	}
	steps := a.reviewerSteps
	if steps == nil {
		steps = []fake.Step{approveStep()}
	}
	candidate := a.candidate
	if candidate == "" {
		candidate = authorText
	}
	lastCalls := []transport.ToolCall{readCall("c3")}
	for i := 1; i < a.lastStep; i++ {
		lastCalls = append(lastCalls, readCall(fmt.Sprintf("c%d", i+3)))
	}
	secondCalls := []transport.ToolCall{readRange("c2", a.secondRead)}
	for i := 0; i < a.secondExtra; i++ {
		secondCalls = append(secondCalls, readCall(fmt.Sprintf("c%d", i+10)))
	}
	author := []fake.Step{
		toolStepWith(readRange("c1", 2000)),
		toolStepWith(secondCalls...),
		toolStepWith(lastCalls...),
		enginetest.Reply(candidate),
	}
	if a.noLastStep {
		author = append(author[:2:2], author[3])
	}
	return stepFixture{
		roster: roster,
		preset: "readreview",
		dir:    bigWorkspace,
		scripts: func() map[string][]fake.Step {
			return map[string][]fake.Step{
				"author":   author,
				"reviewer": steps,
			}
		},
		options: func(int) []enginetest.Option {
			bound := a.bound
			if bound == 0 {
				bound = reviewerBound
			}
			return []enginetest.Option{enginetest.WithContextBound("reviewer", bound)}
		},
	}
}

// secondAllowance is the allowance the second read of the accumulating turn
// is run under, learned from a read that is over it.
func (a accumulating) secondAllowance(t *testing.T) int {
	t.Helper()
	a.secondRead = 60000
	r := a.fixture().run(t, 0)
	c := r.calls(t)[1]
	if c.Result == nil || c.Result.ErrorCode != tools.ErrCodeContextLimit || c.Result.ResultLimit == nil {
		t.Fatalf("probe read: %+v, want context_limit with its allowance", c.Result)
	}
	return int(*c.Result.ResultLimit)
}

// A turn that passes the projection at submission, with a reviewer whose
// context is smaller than the author's and different output bounds: results
// accumulate until a step's skeleton fails for the reviewer's speculative
// request while the author's own passes. No call of that step runs, each is
// context_limit, not entered and not counted; the turn does not end; the
// author's next request has no definitions. The author answers with a short
// candidate, the reviewer's actual request passes and is sent, and the turn
// completes. Without the turn's results and the reserve the same request
// passes.
func TestStepAccumulatedResultsFailTheReviewersSpeculativeRequestAlone(t *testing.T) {
	a := accumulating{noLastStep: true}
	a.secondRead = a.secondAllowance(t)
	r := a.fixture().run(t, 0)
	if r.row.TerminalState != engine.StateApproved || r.row.TerminalReason != "all_approved" {
		t.Fatalf("turn ended %q %q", r.row.TerminalState, r.row.TerminalReason)
	}
	calls := r.calls(t)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
	)
	if n := calls[1].Result.ResultByteLen; n != int64(a.secondRead) {
		t.Errorf("second read delivered %d bytes, want the whole %d", n, a.secondRead)
	}
	reqs := requestsOf(r.h, "author")
	if len(reqs) != 3 {
		t.Fatalf("%d author requests, want 3", len(reqs))
	}
	wantFinalNoTool(t, reqs[2])
	if last := reqs[2].Messages[len(reqs[2].Messages)-1]; last.Content != "No further tool calls are available in this turn: no allowance remains for another result. Answer from what you have." {
		t.Errorf("the final request ends with %q, want the allowance statement", last.Content)
	}
	if len(requestsOf(r.h, "reviewer")) != 1 {
		t.Errorf("the reviewer was sent %d requests, want its one review", len(requestsOf(r.h, "reviewer")))
	}

	// Without the reserve the same results leave room for the next step: its
	// call runs. (With no results either, the first step is the same case.)
	b := accumulating{secondRead: a.secondRead}
	b.reserveOff = true
	rb := b.fixture().run(t, 0)
	cb := rb.calls(t)
	if len(cb) != 3 || cb[2].Status != journal.ToolCallExecuted {
		t.Errorf("without the reserve the third call: %+v", cb[len(cb)-1])
	}
}

// The reviewer's actual request holds no reserve, and a candidate as long as
// the author's output bound fills it. The reviewer has no tools and a small
// output bound, so its speculative request has no reserve either; the step
// that fills the allowance, with the refused calls after its own read in the
// evidence, leaves the author limited, and the author answers at the length of
// its bound (4096 tokens at the 3 bytes a token the engine estimates). The
// speculative request priced that candidate, so the reviewer's request is not
// refused, whatever the candidate's length.
// accountBytesNotPriced is what the reviewer's request now holds that the
// allowance's speculative request does not: the account's block and the
// paragraphs that explain it (v5 addendum 1, section 3). Pricing them is the
// budget projection's work; until then the longest candidate this test sends is
// that much shorter than the author's bound.
const accountBytesNotPriced = 3000

func TestStepReviewerActualRequestFitsWhatTheAllowancePriced(t *testing.T) {
	a := accumulating{noReviewerTools: true, bound: 30000, reviewerOutput: 16, noLastStep: true, secondExtra: 2}
	a.secondRead = a.secondAllowance(t)
	for _, candidate := range []string{"", strings.Repeat("c", 4096*3-accountBytesNotPriced)} {
		a.candidate = candidate
		r := a.fixture().run(t, 0)
		if r.row.TerminalState != engine.StateApproved {
			t.Fatalf("with a candidate of %d bytes the turn ended %q %q", len(candidate), r.row.TerminalState, r.row.TerminalReason)
		}
		for _, c := range r.calls(t)[2:] {
			wantRefusedUnentered(t, c, true)
		}
		wantFinalNoTool(t, requestsOf(r.h, "author")[2])
		if n := len(requestsOf(r.h, "reviewer")); n != 1 {
			t.Errorf("the reviewer was sent %d requests, want its one review", n)
		}
	}
}

// A step of write_file then read_file whose skeleton fits, where the write's
// diff overflows a reviewer's speculative request: the write stages and is
// acknowledged, the carriers are tested again before the read, which is not
// run, is answered with the fixed text, is not entered, and the author's next
// request has no definitions. The least bound that runs the write is the one
// the skeleton just fits.
func TestStepStagedDiffStopsTheLaterCallsOfTheStep(t *testing.T) {
	content := strings.Repeat("a line of the new file\n", 90)
	f := stepFixture{
		roster: strings.Replace(reviewerToolRoster("3", "0"), "max_calls_per_turn = 5", "max_calls_per_turn = 10", 1) + "result_floor_bytes = 512\n",
		preset: "readreview",
		scripts: func() map[string][]fake.Step {
			return map[string][]fake.Step{
				"author": {
					toolStepWith(call("c1", tools.NameWriteFile, `{"path":"new.txt","content":`+strconv.Quote(content)+`}`), readCall("c2")),
					enginetest.Reply(authorText),
				},
				"reviewer": {approveStep()},
			}
		},
		options: func(bound int) []enginetest.Option {
			return []enginetest.Option{enginetest.WithContextBound("reviewer", bound)}
		},
	}
	wrote := func(r stepRun) bool {
		if r.row == nil {
			return false
		}
		calls := r.calls(t)
		return len(calls) > 0 && calls[0].Status == journal.ToolCallExecuted
	}
	bound := firstBound(t, 1000, 200000, func(b int) bool { return wrote(f.run(t, b)) })
	r := f.run(t, bound)
	if r.row.TerminalState != engine.StateApproved || r.row.TerminalReason != "all_approved" {
		t.Fatalf("turn ended %q %q", r.row.TerminalState, r.row.TerminalReason)
	}
	calls := r.calls(t)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallError, tools.ErrCodeContextLimit},
	)
	if e := calls[0].Result.Entered; e == nil || !*e {
		t.Errorf("the write entered = %v, want true", e)
	}
	wantRefusedUnentered(t, calls[1], false)
	if m := toolMessages(r.h)["c2"]; !strings.Contains(m, noAllowanceText) {
		t.Errorf("the read was answered %q, want the fixed text", m)
	}
	reqs := requestsOf(r.h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want 2", len(reqs))
	}
	wantFinalNoTool(t, reqs[1])
}

// noAllowanceText is the fixed answer of a call refused for want of room.
const noAllowanceText = "no allowance remains for a tool result; answer from what you have"

// An integrator whose first read fills the allowance has the skeleton of its
// next step fail in its repair alone (see TestSkeletonFailsInTheRepairAlone):
// the step's call is answered without running, the turn does not end, the
// integrator's next request has no definitions and the turn is approved.
func TestStepCallerRepairAloneFailsWithoutEndingTheTurn(t *testing.T) {
	steps := func(first int) stepFixture {
		return stepFixture{
			roster: strings.Replace(deliberateToolRoster("5"), "[tools]\n", "[tools]\nresult_floor_bytes = 512\n", 1),
			preset: "deliberate",
			dir:    bigWorkspace,
			scripts: func() map[string][]fake.Step {
				return map[string][]fake.Step{
					"author": {
						enginetest.Reply("p1"), enginetest.Reply("c1"),
						toolStepWith(readRange("a1", first)),
						enginetest.Reply(deliberateEnvelope),
					},
					"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
				}
			},
			options: func(int) []enginetest.Option {
				return []enginetest.Option{enginetest.WithContextBound("author", 90000)}
			},
		}
	}
	probe := steps(60000).run(t, 0)
	c := probe.calls(t)[0]
	if c.Result == nil || c.Result.ErrorCode != tools.ErrCodeContextLimit || c.Result.ResultLimit == nil {
		t.Fatalf("probe read: %+v, want context_limit with its allowance", c.Result)
	}
	allowed := int(*c.Result.ResultLimit)

	r := steps(allowed).run(t, 0)
	if r.row.TerminalState != engine.StateApproved || r.row.TerminalReason != "all_approved" {
		t.Fatalf("turn ended %q %q, want it to go on to approval", r.row.TerminalState, r.row.TerminalReason)
	}
	calls := r.calls(t)
	wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""})
	if n := calls[0].Result.ResultByteLen; n != int64(allowed) {
		t.Errorf("the first read delivered %d bytes, want the whole allowance %d", n, allowed)
	}
	reqs := requestsOf(r.h, "author")
	if len(reqs) != 4 {
		t.Fatalf("%d integrator requests, want 4", len(reqs))
	}
	if n := len(reqs[3].Tools); n != 0 {
		t.Errorf("the request after the limited step offers %d tools, want none", n)
	}
}

// The same in a reviewer's repair alone: a reviewer without tools has no
// reserve, so its repair, which carries the stand-in of its output, is the
// larger of its two carriers, and the turn goes on to approval.
func TestStepReviewerRepairAloneFailsWithoutEndingTheTurn(t *testing.T) {
	a := accumulating{noReviewerTools: true, bound: 60000, noLastStep: true}
	a.secondRead = a.secondAllowance(t)
	r := a.fixture().run(t, 0)
	if r.row.TerminalState != engine.StateApproved || r.row.TerminalReason != "all_approved" {
		t.Fatalf("turn ended %q %q, want it to go on to approval", r.row.TerminalState, r.row.TerminalReason)
	}
	calls := r.calls(t)
	wantCalls(t, calls,
		[2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""},
	)
	wantFinalNoTool(t, requestsOf(r.h, "author")[2])
}

// A reviewer's own lookup whose skeleton fails in its repair alone is refused
// the same way: it is not entered, the reviewer's next request has no
// definitions, and its verdict ends the turn approved.
func TestStepReviewerLoopRepairAloneFailsWithoutEndingTheTurn(t *testing.T) {
	steps := func(first int) stepFixture {
		return stepFixture{
			roster: strings.Replace(reviewerToolRoster("3", "0"), "[tools]\n", "[tools]\nresult_floor_bytes = 512\n", 1),
			preset: "readreview",
			dir:    bigWorkspace,
			scripts: func() map[string][]fake.Step {
				return map[string][]fake.Step{
					"author":   {enginetest.Reply(authorText)},
					"reviewer": {lookupStep(readRange("r1", first)), approveStep()},
				}
			},
			options: func(int) []enginetest.Option {
				return []enginetest.Option{enginetest.WithContextBound("reviewer", 30000)}
			},
		}
	}
	probe := steps(60000).run(t, 0)
	c := reviewerCallsOf(t, probe.h, probe.turn, "reviewer")[0]
	if c.Result == nil || c.Result.ErrorCode != tools.ErrCodeContextLimit || c.Result.ResultLimit == nil {
		t.Fatalf("probe read: %+v, want context_limit with its allowance", c.Result)
	}
	allowed := int(*c.Result.ResultLimit)

	r := steps(allowed).run(t, 0)
	if r.row.TerminalState != engine.StateApproved || r.row.TerminalReason != "all_approved" {
		t.Fatalf("turn ended %q %q, want it to go on to approval", r.row.TerminalState, r.row.TerminalReason)
	}
	calls := reviewerCallsOf(t, r.h, r.turn, "reviewer")
	wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""})
	reqs := requestsOf(r.h, "reviewer")
	if len(reqs) != 2 {
		t.Fatalf("%d reviewer requests, want 2", len(reqs))
	}
	if n := len(reqs[1].Tools); n != 0 {
		t.Errorf("the request after the limited step offers %d tools, want none", n)
	}
}
