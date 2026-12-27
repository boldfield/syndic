package engine_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/candidate"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of reading a call by index, resolving it and mcp_describe (v13
// delta, sections 4 and 5).

const mcpNotOfferedText = "not offered: no such tool is available to this request by index"

// A call refused at the envelope is a tool error that resolves to nothing: no
// server is contacted, no referee asked, nothing is counted and no resolved
// record is left. Each kind of refusal is made through both built-in tools;
// the mcp_call cases carry inner arguments the tool's schema accepts, so that
// only the envelope refuses them. With one tool call allowed for the turn,
// every refusal still leaves the one call for a valid describe, and the live
// counters, read after the step, hold that one role call and no MCP call.
func TestMCPByIndexEnvelopeRefusalsCountNothing(t *testing.T) {
	refused := []string{
		// A duplicate server, tool or arguments member in the outer object.
		`mcp_describe|{"server":"docs","server":"docs","tool":"alpha"}`,
		`mcp_call|{"server":"docs","server":"docs","tool":"alpha","arguments":{"q":"x"}}`,
		`mcp_describe|{"server":"docs","tool":"alpha","tool":"alpha"}`,
		`mcp_call|{"server":"docs","tool":"alpha","tool":"alpha","arguments":{"q":"x"}}`,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{"q":"x"},"arguments":{"q":"x"}}`,
		// Bytes after the object.
		`mcp_describe|{"server":"docs","tool":"alpha"} {}`,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{"q":"x"}} {}`,
		`mcp_describe|{"server":"docs","tool":"alpha"}x`,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{"q":"x"}}x`,
		// A missing member.
		`mcp_describe|{"server":"docs"}`,
		`mcp_describe|{"tool":"alpha"}`,
		`mcp_call|{"server":"docs","arguments":{"q":"x"}}`,
		`mcp_call|{"tool":"alpha","arguments":{"q":"x"}}`,
		// A server or tool that is not a string.
		`mcp_describe|{"server":1,"tool":"alpha"}`,
		`mcp_call|{"server":1,"tool":"alpha","arguments":{"q":"x"}}`,
		`mcp_describe|{"server":"docs","tool":null}`,
		`mcp_call|{"server":"docs","tool":null,"arguments":{"q":"x"}}`,
		`mcp_call|{"server":"docs","tool":["alpha"],"arguments":{"q":"x"}}`,
		// An unknown member; for mcp_describe, arguments is one.
		`mcp_describe|{"server":"docs","tool":"alpha","extra":1}`,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{"q":"x"},"extra":1}`,
		`mcp_describe|{"server":"docs","tool":"alpha","arguments":{}}`,
		// arguments that is not well-formed JSON.
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{bad}}`,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":}`,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{"q":"x"`,
		// Not an object at all.
		`mcp_describe|[]`,
		`mcp_call|[]`,
		`mcp_call|"docs"`,
		`mcp_describe|`,
		`mcp_call|`,
	}
	specs := append(append([]string{}, refused...), `mcp_describe|{"server":"docs","tool":"alpha"}`)
	r := runInnerCalls(t, strings.Replace(mcpIndexRoster, "[tools]\n", "[tools]\nmax_calls_per_turn = 1\n", 1), []fake.Step{}, specs...)
	h, seam, turn, calls := r.h, r.seam, r.turn, r.calls
	if len(calls) != len(specs) {
		t.Fatalf("%d calls journaled, want %d", len(calls), len(specs))
	}
	for i, c := range calls[:len(refused)] {
		if c.Result == nil || c.Result.Status != "error" || c.Result.ErrorCode != tools.ErrCodeBadArguments {
			t.Fatalf("call %d (%s): result %+v, want %s", i, refused[i], c.Result, tools.ErrCodeBadArguments)
		}
	}
	if last := calls[len(refused)]; last.Result == nil || last.Result.Status != "executed" {
		t.Fatalf("the valid describe after the refusals: %+v", last.Result)
	}
	if seam.sent() != 0 || seam.preflight != 0 {
		t.Fatalf("a server was contacted: sent %d, preflight %d", seam.sent(), seam.preflight)
	}
	var mcpCalls []journal.MCPCall
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		mcpCalls, err = tx.MCPCallsByTurn(turn)
		return err
	}); err != nil || len(mcpCalls) != 0 {
		t.Fatalf("mcp calls %v, %v", mcpCalls, err)
	}
	if recs, err := h.Store.ResolvedCallsByTurn(turn, ""); err != nil || len(recs) != 0 {
		t.Fatalf("resolved records %+v, %v, want none", recs, err)
	}
	for i, c := range calls[:len(refused)] {
		if _, ok, err := h.Store.ResolvedCall(c.ID); err != nil || ok {
			t.Fatalf("call %d (%s) has a resolved record: %v", i, refused[i], err)
		}
	}
	if n := len(requestsOf(h, "author")); n != 2 {
		t.Fatalf("%d author requests, want 2", n)
	}
	// As the model received them: the next request carries every result as
	// journaled, each under its own call's id, and each refusal is an error
	// of code bad_arguments through the built-in that made it.
	wantDeliveredAsJournaled(t, h, "the next request", requestsOf(h, "author")[1], calls)
	for i, d := range r.delivered(t)[:len(refused)] {
		name, _, _ := strings.Cut(refused[i], "|")
		if d.id != fmt.Sprintf("c%d", i) || d.call != name || d.status != "error" || d.code != tools.ErrCodeBadArguments {
			t.Fatalf("refusal %d (%s) was delivered as %+v, want an error of %s under c%d with code %s", i, refused[i], d, name, i, tools.ErrCodeBadArguments)
		}
	}
	// The live counters, read as the author's answer is requested, after the
	// step and every charge it could have made: the valid describe alone took
	// one of the role's calls, and nothing took an MCP call.
	if n := r.roleCalls(t); n != 1 {
		t.Fatalf("%d role calls, want 1: the valid describe alone", n)
	}
	if r.mcpUsed != 0 {
		t.Fatalf("the author's live MCP count is %d, want 0", r.mcpUsed)
	}
}

// Whatever the reason there is no such tool, a call is the same tool error:
// the code mcp_not_offered and the same bytes. It takes one of the role's
// tool calls and none of mcp.max_calls.
func TestMCPByIndexNotOfferedIsOneAnswerAndCountsOneRoleCall(t *testing.T) {
	var specs []string
	for _, target := range []string{
		`"server":"nope","tool":"alpha"`,  // an unknown server
		`"server":"docs","tool":"zzz"`,    // an unknown tool
		`"server":"wiki","tool":"alpha"`,  // a server that is not deferred
		`"server":"docs","tool":"loose"`,  // a tool not eligible for the turn
		`"server":"docs","tool":"alpha "`, // not the exact name
	} {
		specs = append(specs, `mcp_describe|{`+target+`}`, `mcp_call|{`+target+`,"arguments":{"q":"x"}}`)
	}
	// A deferred tool's derived name is not among the request's tools; it is
	// refused before anything is counted. Four direct calls of the tool that
	// is not deferred then use the whole of mcp.max_calls, which the ten
	// calls above took none of.
	specs = append(specs, `mcp_0_alpha|{"q":"x"}`)
	for range 4 {
		specs = append(specs, `mcp_2_alpha|{"q":"x"}`)
	}
	r := runInnerCalls(t, mcpIndexRoster, []fake.Step{allowReply(), allowReply(), allowReply(), allowReply()}, specs...)
	h, seam, calls := r.h, r.seam, r.calls
	for i, c := range calls[:10] {
		r := c.Result
		if r == nil || r.Status != "error" || r.ErrorCode != "mcp_not_offered" {
			t.Fatalf("call %d (%s): %+v", i, specs[i], r)
		}
		if body := resultBody(t, h, c); body != mcpNotOfferedText {
			t.Fatalf("call %d: %q", i, body)
		}
	}
	if r := calls[10].Result; r == nil || r.ErrorCode != "not_offered" {
		t.Fatalf("the derived name: %+v", r)
	}
	for i, c := range calls[11:] {
		if c.Result == nil || c.Result.Status != "executed" {
			t.Fatalf("direct call %d: %+v", i, c.Result)
		}
	}
	if seam.sent() != 4 {
		t.Fatalf("%d calls sent, want 4", seam.sent())
	}
	// As the model received them: the request after the step carries the
	// fifteen results, each under its own call's id with the journaled
	// status, code and body, and the ten unresolved calls' each the fixed
	// text under code mcp_not_offered, through whichever built-in made it.
	delivered := r.delivered(t)
	if len(delivered) != len(calls) {
		t.Fatalf("the next request carries %d tool results, want %d", len(delivered), len(calls))
	}
	for i, c := range calls {
		if want := journaledAsDelivered(t, h, c); delivered[i] != want {
			t.Fatalf("call %d was delivered as %+v, journaled %+v", i, delivered[i], want)
		}
		if i < 10 {
			name, _, _ := strings.Cut(specs[i], "|")
			want := deliveredResult{id: fmt.Sprintf("c%d", i), call: name, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText}
			if delivered[i] != want {
				t.Fatalf("call %d was delivered as %+v, want the fixed text %+v", i, delivered[i], want)
			}
		}
	}
	// The live counters, read as the author's answer is requested, after the
	// step: the ten unresolved calls and the four direct calls took a role
	// call each and the derived name none; the four direct calls alone took
	// MCP calls.
	if n := r.roleCalls(t); n != 14 {
		t.Fatalf("%d role calls, want 14", n)
	}
	if r.mcpUsed != 4 {
		t.Fatalf("the author's live MCP count is %d, want 4: the direct calls alone", r.mcpUsed)
	}
}

// resultBody is the journaled bytes of a call's result.
func resultBody(t *testing.T, h *enginetest.Harness, c journal.ToolCall) string {
	t.Helper()
	if c.Result == nil {
		t.Fatal("no result")
	}
	b, err := h.Store.Content(c.Result.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// deliveredResult is one tool result as the model received it: the tool
// message of the request that follows the step, parsed from its fence. id is
// the tool message's tool_call_id, the id of the call the result answers, so
// that a result delivered under another call's id fails a comparison. body is
// the bytes between the delimiter lines, without the line feed the fence
// adds when the result has none of its own.
type deliveredResult struct {
	id, call, status, code, body string
}

// deliveredResultHead is the head of a tool message: the note, the call's
// name, its status with an error code when it has one, and the BEGIN line.
var deliveredResultHead = regexp.MustCompile(`(?s)\A(.+)\ncall: ([^\n]*)\nstatus: ([a-z_]+)(?: \(([a-z_]+)\))?\n===== ([0-9a-f]+) BEGIN TOOL RESULT =====\n`)

// deliveredResults are the tool results the request carries, in order, each
// parsed from its tool message, with the id the message answers. A tool
// message that is not one fenced result fails the test.
func deliveredResults(t *testing.T, req transport.CompleteRequest) []deliveredResult {
	t.Helper()
	var out []deliveredResult
	for _, m := range req.Messages {
		if m.Role != "tool" {
			continue
		}
		head := deliveredResultHead.FindStringSubmatch(m.Content)
		if head == nil || !strings.Contains(head[1], "untrusted") {
			t.Fatalf("not a fenced tool result: %q", m.Content)
		}
		rest := m.Content[len(head[0]):]
		end := "===== " + head[5] + " END TOOL RESULT =====\n"
		if !strings.HasSuffix(rest, end) {
			t.Fatalf("the tool message does not end with its END line: %q", m.Content)
		}
		body := strings.TrimSuffix(strings.TrimSuffix(rest, end), "\n")
		out = append(out, deliveredResult{id: m.ToolCallID, call: head[2], status: head[3], code: head[4], body: body})
	}
	return out
}

// journaledAsDelivered is the tool result the model should have received for
// the journaled call c: the provider's id of the call, the call's name, the
// status and error code its result records, and the journaled body. A
// delivered result equal to it answers the right call with the right code
// and the right bytes.
func journaledAsDelivered(t *testing.T, h *enginetest.Harness, c journal.ToolCall) deliveredResult {
	t.Helper()
	if c.Result == nil {
		t.Fatalf("call %s has no result", c.ProviderCallID)
	}
	return deliveredResult{id: c.ProviderCallID, call: c.Name, status: c.Result.Status, code: c.Result.ErrorCode, body: strings.TrimSuffix(resultBody(t, h, c), "\n")}
}

// lastRequestOf is the last request the participant's adapter received: the
// one that carries every tool result of the conversation.
func lastRequestOf(h *enginetest.Harness, participant string) transport.CompleteRequest {
	reqs := requestsOf(h, participant)
	return reqs[len(reqs)-1]
}

// wantDeliveredAsJournaled fails unless the tool results the request carries
// are, in order, exactly the journaled calls as the model should have received
// each: the id of the call it answers, the call's name, its status, its error
// code and its body, compared whole.
func wantDeliveredAsJournaled(t *testing.T, h *enginetest.Harness, what string, req transport.CompleteRequest, calls []journal.ToolCall) {
	t.Helper()
	delivered := deliveredResults(t, req)
	if len(delivered) != len(calls) {
		t.Fatalf("%s carries %d tool results %+v, want %d", what, len(delivered), delivered, len(calls))
	}
	for i, c := range calls {
		if want := journaledAsDelivered(t, h, c); delivered[i] != want {
			t.Fatalf("%s delivers call %d (%s) as %+v, journaled %+v", what, i, c.ProviderCallID, delivered[i], want)
		}
	}
}

// wantEveryResultDeliveredAsJournaled fails unless every tool result any of
// the requests carries is, whole, the journaled call it answers as the model
// should have received it, each request's results in the calls' order, and
// unless every call's result is delivered by at least one of the requests.
// It reads a turn whose requests do not all carry every result: the phases
// of a deliberate turn, or a review turn with a revision.
func wantEveryResultDeliveredAsJournaled(t *testing.T, h *enginetest.Harness, what string, reqs []transport.CompleteRequest, calls []journal.ToolCall) {
	t.Helper()
	byID := map[string]int{}
	for i, c := range calls {
		byID[c.ProviderCallID] = i
	}
	seen := map[string]bool{}
	for i, q := range reqs {
		last := -1
		for _, d := range deliveredResults(t, q) {
			k, ok := byID[d.id]
			if !ok {
				t.Fatalf("%s: request %d delivers a result %+v of no journaled call", what, i, d)
			}
			if k <= last {
				t.Fatalf("%s: request %d delivers the results out of the calls' order: %+v", what, i, deliveredResults(t, q))
			}
			last = k
			if want := journaledAsDelivered(t, h, calls[k]); d != want {
				t.Fatalf("%s: request %d delivers call %d (%s) as %+v, journaled %+v", what, i, k, d.id, d, want)
			}
			seen[d.id] = true
		}
	}
	for i, c := range calls {
		if !seen[c.ProviderCallID] {
			t.Fatalf("%s: call %d (%s) was delivered by no request", what, i, c.ProviderCallID)
		}
	}
}

// An unresolved call takes one of the role's calls, as the last of three
// under a bound of two shows; the live counters, read after the step, hold
// the two role calls and no MCP call.
func TestMCPByIndexNotOfferedTakesARoleCall(t *testing.T) {
	r := runInnerCalls(t, strings.Replace(mcpIndexRoster, "[tools]\n", "[tools]\nmax_calls_per_turn = 2\n", 1), []fake.Step{},
		`mcp_describe|{"server":"nope","tool":"alpha"}`,
		`mcp_call|{"server":"nope","tool":"alpha"}`,
		`mcp_describe|{"server":"docs","tool":"alpha"}`)
	wantCodes(t, r.calls, "mcp_not_offered", "mcp_not_offered", "call_limit")
	// As the model received them: each result under its own call's id, the
	// two unresolved calls' the fixed text under code mcp_not_offered through
	// the built-in that made each, and the third the refusal as journaled.
	want := []deliveredResult{
		{id: "c0", call: tools.NameMCPDescribe, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
		{id: "c1", call: tools.NameMCPCall, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
		journaledAsDelivered(t, r.h, r.calls[2]),
	}
	if delivered := r.delivered(t); !slices.Equal(delivered, want) {
		t.Fatalf("the next request carries %+v, want %+v", delivered, want)
	}
	if n := r.roleCalls(t); n != 2 {
		t.Fatalf("%d role calls, want 2: the two unresolved calls, and none for the refusal at the bound", n)
	}
	if r.mcpUsed != 0 {
		t.Fatalf("the author's live MCP count is %d, want 0", r.mcpUsed)
	}
}

// Each reason a tool is not offered, through each built-in, takes one of the
// role's tool calls: under a bound of two, two unresolved calls of one
// built-in to one target leave none for a valid describe, which is refused at
// the call limit. The role's account records the two, and the author's live
// MCP count, read after them, is none.
func TestMCPByIndexNotOfferedTakesARoleCallForEachTargetAndBuiltIn(t *testing.T) {
	roster := strings.Replace(mcpIndexRoster, "[tools]\n", "[tools]\nmax_calls_per_turn = 2\n", 1)
	targets := map[string]string{
		"unknown server":      `"server":"nope","tool":"alpha"`,
		"unknown tool":        `"server":"docs","tool":"zzz"`,
		"server not deferred": `"server":"wiki","tool":"alpha"`,
		"tool not eligible":   `"server":"docs","tool":"loose"`,
		"not the exact name":  `"server":"docs","tool":"alpha "`,
	}
	builtIns := map[string]func(target string) string{
		tools.NameMCPDescribe: func(target string) string { return `mcp_describe|{` + target + `}` },
		tools.NameMCPCall:     func(target string) string { return `mcp_call|{` + target + `,"arguments":{"q":"x"}}` },
	}
	for name, target := range targets {
		for builtIn, spec := range builtIns {
			t.Run(name+"/"+builtIn, func(t *testing.T) {
				r := runInnerCalls(t, roster, []fake.Step{}, spec(target), spec(target), `mcp_describe|{"server":"docs","tool":"alpha"}`)
				wantCodes(t, r.calls, "mcp_not_offered", "mcp_not_offered", "call_limit")
				for i, c := range r.calls[:2] {
					if body := resultBody(t, r.h, c); body != mcpNotOfferedText {
						t.Fatalf("call %d: %q, want the fixed answer", i, body)
					}
				}
				// As the model received them: each result under its own
				// call's id, the two unresolved calls' the fixed text under
				// code mcp_not_offered through this built-in, and the third
				// the refusal as journaled.
				want := []deliveredResult{
					{id: "c0", call: builtIn, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
					{id: "c1", call: builtIn, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
					journaledAsDelivered(t, r.h, r.calls[2]),
				}
				if delivered := r.delivered(t); !slices.Equal(delivered, want) {
					t.Fatalf("the next request carries %+v, want %+v", delivered, want)
				}
				if n := r.roleCalls(t); n != 2 {
					t.Fatalf("%d role calls, want 2", n)
				}
				if r.mcpUsed != 0 {
					t.Fatalf("the author's live MCP count is %d, want 0", r.mcpUsed)
				}
				if r.seam.sent() != 0 || r.seam.preflight != 0 {
					t.Fatalf("%d sent and %d preflights, want none", r.seam.sent(), r.seam.preflight)
				}
			})
		}
	}
}

// A tool granted only to another set of the same participant is not offered by
// index to this one: both built-ins return the fixed answer, each takes one of
// the role's calls and none of mcp.max_calls, and no server or referee is
// contacted. Under a bound of two the two leave none for a valid describe,
// which is refused at the call limit.
func TestMCPByIndexToolOfAnotherSetIsNotOffered(t *testing.T) {
	c := mcpCallHarness{
		roster:  strings.Replace(mcpIndexRoster, "[tools]\n", "[tools]\nmax_calls_per_turn = 2\n", 1),
		pin:     []string{"docs", "wiki"},
		referee: []fake.Step{},
	}
	c.scripts = mcpAuthorCalls(nil,
		`mcp_describe|{"server":"docs","tool":"fanout"}`,
		`mcp_call|{"server":"docs","tool":"fanout","arguments":{}}`,
		`mcp_describe|{"server":"docs","tool":"alpha"}`)
	// The author's live MCP count is read as its answer is requested, after
	// both refusals and while the turn is open.
	var h *enginetest.Harness
	used := make(chan int, 1)
	author := c.scripts["author"]
	author[len(author)-1] = probed(author[len(author)-1], func(transport.CompleteRequest) { used <- h.Engine.MCPCallsUsed("author") })
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	h, seam := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, turn)
	wantCodes(t, calls, "mcp_not_offered", "mcp_not_offered", "call_limit")
	for i, c := range calls[:2] {
		if body := resultBody(t, h, c); body != mcpNotOfferedText {
			t.Fatalf("call %d: %q, want the fixed answer", i, body)
		}
	}
	// As the model received them: the request after the step carries the
	// three results, each under its own call's id: the two refusals' the
	// fixed text under code mcp_not_offered, one through each built-in, and
	// the third the call-limit refusal as journaled.
	reqs := requestsOf(h, "author")
	delivered := deliveredResults(t, reqs[len(reqs)-1])
	want := []deliveredResult{
		{id: "c0", call: tools.NameMCPDescribe, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
		{id: "c1", call: tools.NameMCPCall, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
		journaledAsDelivered(t, h, calls[2]),
	}
	if !slices.Equal(delivered, want) {
		t.Fatalf("the next request carries %+v, want %+v", delivered, want)
	}
	if acct, ok := accountOf(t, h, turn, 0); !ok || acct.Figures == nil || acct.Figures.Calls != 2 {
		t.Fatalf("account %+v, want 2 role calls", acct)
	}
	if n := <-used; n != 0 {
		t.Fatalf("the author's live MCP count is %d, want 0", n)
	}
	if seam.sent() != 0 || seam.preflight != 0 {
		t.Fatalf("%d sent and %d preflights, want none", seam.sent(), seam.preflight)
	}
}

// mcp_describe returns the pinned definition, fenced and labelled as a tool
// result, from the pin: no server is contacted and no referee is asked.
func TestMCPDescribeReturnsThePinnedDefinition(t *testing.T) {
	c := mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"}, referee: []fake.Step{}}
	h, seam, _, calls := mcpSolo(t, c, `mcp_describe|{"server":"docs","tool":"alpha"}`)
	body := resultBody(t, h, calls[0])
	if want := string(mcpDef(t, mcpToolJSON("alpha", "searches")).Bytes); body != want {
		t.Fatalf("describe result %q, want the pinned bytes %q", body, want)
	}
	if calls[0].Result.Status != "executed" || calls[0].Class != journal.ToolClassNone {
		t.Fatalf("result %+v class %q", calls[0].Result, calls[0].Class)
	}
	if seam.sent() != 0 || seam.preflight != 0 {
		t.Fatalf("a server was contacted")
	}
	// The step and the answer alone: no referee's request came between them.
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want 2: a describe asks no referee", len(reqs))
	}
	// The tool message of the next request is the one result, fenced and
	// labelled, answering the describe's own call id, whose body is exactly
	// the pinned bytes.
	delivered := deliveredResults(t, reqs[1])
	want := deliveredResult{id: "c0", call: tools.NameMCPDescribe, status: "executed", body: strings.TrimSuffix(body, "\n")}
	if len(delivered) != 1 || delivered[0] != want {
		t.Fatalf("the next request carries the tool results %+v, want exactly %+v", delivered, want)
	}
}

// A credential value in the definition is scrubbed from a describe.
func TestMCPDescribeIsScrubbed(t *testing.T) {
	scrub := mcp.NewScrubList()
	scrub.Add("searches")
	c := mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"}, scrub: scrub, referee: []fake.Step{}}
	r := runInnerCallsWith(t, c, "mcpsolo", `mcp_describe|{"server":"docs","tool":"alpha"}`)
	h, calls := r.h, r.calls
	body := resultBody(t, h, calls[0])
	if strings.Contains(body, "searches") || !strings.Contains(body, `"name":"alpha"`) {
		t.Fatalf("describe result %q", body)
	}
	// The scrubbed bytes are what the model is sent: the next request's one
	// tool result is the journaled body under the describe's own call id,
	// and the value is nowhere in the request.
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want the step and the answer", len(reqs))
	}
	delivered := deliveredResults(t, reqs[1])
	want := deliveredResult{id: "c0", call: tools.NameMCPDescribe, status: "executed", body: strings.TrimSuffix(body, "\n")}
	if len(delivered) != 1 || delivered[0] != want {
		t.Fatalf("the next request carries %+v, want exactly the scrubbed result %+v", delivered, want)
	}
	if text := requestText(reqs[1]); strings.Contains(text, "searches") {
		t.Fatalf("the credential value reaches the model:\n%s", text)
	}
	// The live counters, read as the author's answer is requested: the
	// scrubbed describe took one of the role's calls and no MCP call.
	if r.mcpUsed != 0 || r.roleUsed != 1 || r.roleCalls(t) != 1 {
		t.Fatalf("live MCP count %d and role count %d (account %d), want 0 and 1", r.mcpUsed, r.roleUsed, r.roleCalls(t))
	}
}

// A definition over tools.max_result_bytes is not delivered: the result is the
// tool error of v5's rule, in the journal and in the tool message the next
// request carries, which holds exactly the size error and no byte of the
// definition. The describe resolved, so it takes one of the role's calls and
// no MCP call, as a delivered one does.
func TestMCPDescribeOverTheResultBoundIsNotDelivered(t *testing.T) {
	run := runInnerCalls(t, strings.Replace(mcpIndexRoster, "max_result_bytes = 1000", "max_result_bytes = 60", 1), []fake.Step{},
		`mcp_describe|{"server":"docs","tool":"alpha"}`)
	h, calls := run.h, run.calls
	r := calls[0].Result
	if r == nil || r.Status != "error" || r.ErrorCode != tools.ErrCodeTooLarge {
		t.Fatalf("result %+v", r)
	}
	if body := resultBody(t, h, calls[0]); strings.Contains(body, "inputSchema") || body != tools.TooLargeText(60) {
		t.Fatalf("result %q", body)
	}
	// What the model was sent: the request after the step carries one tool
	// result, the size error under status error (too_large), and nothing of
	// the pinned definition anywhere in the request.
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want the step and the answer", len(reqs))
	}
	delivered := deliveredResults(t, reqs[1])
	want := deliveredResult{id: "c0", call: tools.NameMCPDescribe, status: "error", code: tools.ErrCodeTooLarge, body: tools.TooLargeText(60)}
	if len(delivered) != 1 || delivered[0] != want {
		t.Fatalf("the next request carries the tool results %+v, want exactly %+v", delivered, want)
	}
	pinned := string(mcpDef(t, mcpToolJSON("alpha", "searches")).Bytes)
	text := requestText(reqs[1])
	for _, leak := range []string{strings.TrimSuffix(pinned, "\n"), `"inputSchema"`, `"name":"alpha"`, `"description"`, `"properties"`} {
		if strings.Contains(text, leak) {
			t.Fatalf("the next request carries %q of the definition:\n%s", leak, text)
		}
	}
	// The live counters, read as the author's answer is requested, after the
	// size error: the resolved describe took one of the role's calls and no
	// MCP call, as the delivered definition does.
	if run.mcpUsed != 0 || run.roleUsed != 1 || run.roleCalls(t) != 1 {
		t.Fatalf("live MCP count %d and role count %d (account %d), want 0 and 1", run.mcpUsed, run.roleUsed, run.roleCalls(t))
	}
}

// After a valid envelope and a successful resolution a read tool's mcp_call
// is the call of the tool (v13 delta, section 4): it is no longer a
// placeholder, so the valid call is sent and the others are refused as the
// direct call is.
func TestMCPCallRunsAfterResolution(t *testing.T) {
	c := mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"}, referee: []fake.Step{allowReply()}}
	h, seam, _, calls := mcpSolo(t, c,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{"q":"x"}}`,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":null}`,
		`mcp_call|{"server":"docs","tool":"alpha"}`)
	wantCodes(t, calls, "", "mcp_arguments_malformed", "mcp_arguments_invalid")
	if seam.sent() != 1 {
		t.Fatalf("%d calls sent, want 1", seam.sent())
	}
	// As the model received them: the sent call's result and the two
	// refusals, each the journaled call's under its own call's id.
	wantDeliveredAsJournaled(t, h, "the next request", lastRequestOf(h, "author"), calls)
}

// In a deliberate preset, an effect granted only to the integration phase is
// not offered by index in a proposal or a critique.
func TestMCPByIndexEffectOfIntegrationOnlyIsNotOfferedInAProposal(t *testing.T) {
	// The integrator's live counts are read inside each phase, as its answer
	// is requested after the phase's refusals and before the reset between
	// phases clears the proposal's and the critique's counts.
	var h *enginetest.Harness
	counts := integratorCounts{h: &h}
	c := mcpCallHarness{
		roster: deferredDeliberateRoster,
		scripts: map[string][]fake.Step{
			"author": {
				toolStepWith(call("a1", "mcp_describe", `{"server":"docs","tool":"alpha"}`), call("a2", "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"x"}}`)),
				counts.at(enginetest.Reply("p1"), asReviewer),
				toolStepWith(call("a3", "mcp_describe", `{"server":"docs","tool":"alpha"}`)),
				counts.at(enginetest.Reply("c1"), asReviewer),
				toolStepWith(call("a4", "mcp_describe", `{"server":"docs","tool":"alpha"}`)),
				counts.at(enginetest.Reply(deliberateEnvelope), asAuthor),
			},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		},
	}
	h, _ = c.start(t)
	name := "dmcp"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls, err := h.Store.ToolCallsByTurn(reply.TurnID, "author")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "mcp_not_offered", "mcp_not_offered", "mcp_not_offered", "")
	// The effect, granted to the integrator's other set alone, is not offered
	// in a proposal or a critique: each refusal of it took one of the role's
	// tool calls in the phase's own scope and none of mcp.max_calls, through
	// mcp_describe (a1, a3) and mcp_call (a2) alike, as the live counters
	// stood before the reset that starts the next phase from zero; in
	// integration the describe that resolved took one role call and no MCP
	// call.
	counts.want(t, liveCounts{mcp: 0, role: 2}, liveCounts{mcp: 0, role: 1}, liveCounts{mcp: 0, role: 1})
	// As the model received them, in the continuation that followed each
	// phase's step: the proposal's carries a1 and a2, the critique's a3 and
	// the integration's a4, each the journaled call's under its own call's
	// id; the three refusals are the fixed text under code mcp_not_offered
	// through the built-in that made each, and a4 the pinned definition.
	var phases []transport.CompleteRequest
	for _, r := range requestsOf(h, "author") {
		if r.Envelope.Phase != "referee" {
			phases = append(phases, r)
		}
	}
	if len(phases) != 6 {
		t.Fatalf("%d author requests besides the referee's, want 6", len(phases))
	}
	wantDeliveredAsJournaled(t, h, "the proposal's continuation", phases[1], calls[:2])
	wantDeliveredAsJournaled(t, h, "the critique's continuation", phases[3], calls[2:3])
	wantDeliveredAsJournaled(t, h, "the integration's continuation", phases[5], calls[3:])
	refusals := append(deliveredResults(t, phases[1]), deliveredResults(t, phases[3])...)
	want := []deliveredResult{
		{id: "a1", call: tools.NameMCPDescribe, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
		{id: "a2", call: tools.NameMCPCall, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
		{id: "a3", call: tools.NameMCPDescribe, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
	}
	if !slices.Equal(refusals, want) {
		t.Fatalf("the proposal and the critique delivered %+v, want the fixed refusals %+v", refusals, want)
	}
	if d := deliveredResults(t, phases[5]); len(d) != 1 || d[0].id != "a4" || d[0].status != "executed" || d[0].code != "" {
		t.Fatalf("the integration delivered %+v, want a4 executed", d)
	}
}

// The result of an mcp_describe is not evidence: not in what a candidate
// binds, not in the author evidence sent to reviewers. A result of the other
// built-in tool is.
func TestMCPDescribeIsNotAuthorEvidence(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {
				toolStepWith(call("c1", "mcp_describe", `{"server":"docs","tool":"alpha"}`), call("c2", "mcp_call", `{"server":"nope","tool":"alpha"}`)),
				enginetest.Reply(authorText),
			},
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, turn)
	ids, err := engine.FrozenEvidenceCallIDsForTest(h.Store, turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != calls[1].ID {
		t.Fatalf("bound results %v, want only the call %s", ids, calls[1].ID)
	}
	packet, err := engine.PacketEvidenceForTest(h.Store, turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(packet, tools.NameMCPDescribe) || !strings.Contains(packet, tools.NameMCPCall) {
		t.Fatalf("author evidence %q", packet)
	}
	// The reviewer's request, as sent: its AUTHOR EVIDENCE block is exactly
	// the packet of the one call, and nothing of the describe, neither its
	// call nor the returned bytes, is anywhere in the request.
	describe := strings.TrimSuffix(resultBody(t, h, calls[0]), "\n")
	reviews := requestsOf(h, "reviewer")
	if len(reviews) != 1 {
		t.Fatalf("%d reviewer requests, want 1", len(reviews))
	}
	for i, q := range reviews {
		if got := fenced(t, messagesText(q), "AUTHOR EVIDENCE"); got != strings.TrimSuffix(packet, "\n") {
			t.Fatalf("reviewer request %d was sent the evidence\n%q\nwant exactly the packet\n%q", i, got, packet)
		}
		text := requestText(q)
		for _, leak := range []string{tools.NameMCPDescribe + " (id", `"inputSchema"`, describe} {
			if strings.Contains(text, leak) {
				t.Fatalf("reviewer request %d carries %q of the author's describe:\n%s", i, leak, text)
			}
		}
	}
}

// A reviewer's describe is not in its verdict evidence, and a block citing it
// is a block citing a result that does not exist: nothing of it reaches the
// author's revision request.
func TestMCPDescribeIsNotReviewerEvidence(t *testing.T) {
	var h *enginetest.Harness
	live := make(chan liveCounts, 1)
	cite := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		calls, err := h.Store.ToolCallsByTurn(req.Envelope.TurnID, "reviewer")
		if err != nil || len(calls) != 1 || calls[0].Result == nil {
			panic(fmt.Sprintf("reviewer calls %+v, %v", calls, err))
		}
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "see "+calls[0].Result.ID, "r", "r")
	})
	c := mcpCallHarness{
		roster: mcpIndexRoster + "\n[presets.mcprevise]\nmode = \"review\"\nauthor = \"author\"\nrequired_reviewers = [\"reviewer\"]\ntools = [\"mcp:docs/alpha\"]\nreviewer_tools = [\"mcp:docs\"]\nmcp_deferred = [\"docs\"]\n[presets.mcprevise.revision]\nmax_rounds = 2\n",
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {enginetest.Reply(authorText), enginetest.Reply(authorText + " revised")},
			"reviewer": {
				toolStepWith(call("r1", "mcp_describe", `{"server":"docs","tool":"alpha"}`)),
				// The reviewer's live counts are read as its verdict is
				// requested, after the describe and while the round is open.
				reviewerCountsAt(cite, &h, live),
				v2Verdict("1", "approve", "", "b1 withdrawn"),
			},
		},
	}
	h, _ = c.start(t)
	turn := submitIndexed(t, h, "mcprevise")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	// The reviewer's describe took one of its role calls in the round's
	// scope and none of mcp.max_reviewer_calls.
	if n := <-live; n.mcp != 0 || n.role != 1 {
		t.Fatalf("the reviewer's live counts are %d MCP calls and %d role calls, want 0 and 1", n.mcp, n.role)
	}
	reqs := requestsOf(h, "author")
	if len(reqs) < 2 {
		t.Fatalf("%d author requests, want a revision", len(reqs))
	}
	// The revision request, as sent: neither the schema nor the bytes the
	// reviewer's describe returned are anywhere in it.
	rcalls, err := h.Store.ToolCallsByTurn(turn, "reviewer")
	if err != nil || len(rcalls) != 1 {
		t.Fatalf("reviewer calls %+v, %v", rcalls, err)
	}
	describe := strings.TrimSuffix(resultBody(t, h, rcalls[0]), "\n")
	if text := requestText(reqs[1]); strings.Contains(text, `"inputSchema"`) || strings.Contains(text, describe) {
		t.Fatalf("the revision request carries the reviewer's describe: %q", text)
	}
	verdicts, err := h.Store.ListVerdicts(turn)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range verdicts {
		if ev, err := h.Store.GetVerdictEvidence(v.ID); err == nil && len(ev.ResultIDs) != 0 {
			t.Fatalf("verdict %s binds results %v", v.ID, ev.ResultIDs)
		}
	}
	// Fanout's line is the reviewer's alone: neither it nor fanout's pinned
	// definition is anywhere in the author's requests, the revision's
	// feedback included.
	wantNoCrossEgress(t, h, map[string][]string{"reviewer>author": {"docs/fanout read: deep"}, "author>reviewer": nil})
}

// The fixed answer to an unresolved call is delivered whatever the configured
// result limit is: it is not fitted to tools.max_result_bytes.
func TestMCPByIndexNotOfferedIsFixedUnderASmallResultLimit(t *testing.T) {
	c := mcpCallHarness{
		roster:  strings.Replace(mcpIndexRoster, "max_result_bytes = 1000", "max_result_bytes = 32", 1),
		pin:     []string{"docs", "wiki"},
		referee: []fake.Step{},
	}
	h, _, _, calls := mcpSolo(t, c,
		`mcp_describe|{"server":"nope","tool":"alpha"}`,
		`mcp_call|{"server":"docs","tool":"nope"}`)
	wantCodes(t, calls, "mcp_not_offered", "mcp_not_offered")
	for _, call := range calls {
		if body := resultBody(t, h, call); body != mcpNotOfferedText {
			t.Fatalf("result %q", body)
		}
	}
	// Delivered whole: the next request's two tool results are the fixed
	// text, each under its own call's id and code mcp_not_offered, one
	// through each built-in.
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want the step and the answer", len(reqs))
	}
	delivered := deliveredResults(t, reqs[1])
	want := []deliveredResult{
		{id: "c0", call: tools.NameMCPDescribe, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
		{id: "c1", call: tools.NameMCPCall, status: "error", code: "mcp_not_offered", body: mcpNotOfferedText},
	}
	if !slices.Equal(delivered, want) {
		t.Fatalf("the next request carries %+v, want the fixed text under each call's id %+v", delivered, want)
	}
}

// A definition that fits the allowance is delivered whole when the allowance
// is what sets the limit: a describe is not an oversized outcome.
func TestMCPDescribeWithinAnAllowanceIsDelivered(t *testing.T) {
	c := mcpCallHarness{
		roster:  strings.Replace(mcpIndexRoster, "max_result_bytes = 1000", "max_result_bytes = 65536\nresult_floor_bytes = 512", 1),
		pin:     []string{"docs", "wiki"},
		referee: []fake.Step{},
		options: []enginetest.Option{enginetest.WithContextBound("author", 30000)},
	}
	r := runInnerCallsWith(t, c, "mcpsolo", `mcp_describe|{"server":"docs","tool":"alpha"}`)
	h, calls := r.h, r.calls
	if r := calls[0].Result; r == nil || r.Status != "executed" || r.LimitSource == nil || *r.LimitSource != journal.LimitSourceAllowance {
		t.Fatalf("result %+v, want executed under an allowance-set limit", r)
	}
	pinned := string(mcpDef(t, mcpToolJSON("alpha", "searches")).Bytes)
	if resultBody(t, h, calls[0]) != pinned {
		t.Fatal("not the pinned bytes")
	}
	// As the model received it: the next request carries the pinned bytes
	// whole, under the describe's id, executed.
	want := []deliveredResult{{id: "c0", call: tools.NameMCPDescribe, status: "executed", body: strings.TrimSuffix(pinned, "\n")}}
	if delivered := deliveredResults(t, lastRequestOf(h, "author")); !slices.Equal(delivered, want) {
		t.Fatalf("the next request carries %+v, want %+v", delivered, want)
	}
	// The live counters, read as the author's answer is requested: the
	// describe delivered under the allowance took one of the role's calls
	// and no MCP call.
	if r.mcpUsed != 0 || r.roleUsed != 1 || r.roleCalls(t) != 1 {
		t.Fatalf("live MCP count %d and role count %d (account %d), want 0 and 1", r.mcpUsed, r.roleUsed, r.roleCalls(t))
	}
}

// With no mcp_deferred anywhere, mcp_describe is an unadvertised tool: the
// call is the ordinary not_offered error and its evidence, as for any other
// unadvertised tool, is what the reviewer is sent.
func TestMCPDescribeUnadvertisedWithoutDeferralKeepsOrdinaryEvidence(t *testing.T) {
	roster := strings.ReplaceAll(mcpIndexRoster, "mcp_deferred = [\"docs\"]\n", "")
	c := mcpCallHarness{
		roster: roster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {
				toolStepWith(call("c1", "mcp_describe", `{"server":"docs","tool":"alpha"}`)),
				enginetest.Reply(authorText),
			},
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, turn)
	wantCodes(t, calls, "not_offered")
	// As the model received it: the ordinary error under the call's id and
	// code not_offered, as journaled.
	wantDeliveredAsJournaled(t, h, "the author's next request", requestsOf(h, "author")[1], calls)
	if d := deliveredResults(t, requestsOf(h, "author")[1])[0]; d.id != "c1" || d.code != "not_offered" || !strings.Contains(d.body, `tool "mcp_describe" is not available to you`) {
		t.Fatalf("delivered %+v, want the ordinary not-offered error under c1", d)
	}
	ids, err := engine.FrozenEvidenceCallIDsForTest(h.Store, turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("bound results %v, want the unadvertised call's error", ids)
	}
	text := requestText(requestsOf(h, "reviewer")[0])
	if !strings.Contains(text, `tool "mcp_describe" is not available to you`) {
		t.Fatalf("the reviewer was not sent the ordinary error: %q", text)
	}
}

// A call named mcp_describe that is not a function call is refused as
// malformed before the tool is looked up, in a roster that defers nothing as
// in one that does. Its error is ordinary evidence: it is bound by the
// candidate and sent to the reviewer, as before v13.
func TestMCPDescribeMalformedWithoutDeferralKeepsOrdinaryEvidence(t *testing.T) {
	roster := strings.ReplaceAll(mcpIndexRoster, "mcp_deferred = [\"docs\"]\n", "")
	malformed := call("c1", "mcp_describe", "{}")
	malformed.Type = "custom"
	c := mcpCallHarness{
		roster: roster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {
				toolStepWith(malformed),
				enginetest.Reply(authorText),
			},
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, turn)
	wantCodes(t, calls, "malformed_call")
	ids, err := engine.FrozenEvidenceCallIDsForTest(h.Store, turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("bound results %v, want the malformed call's error", ids)
	}
	want := `malformed tool call: type "custom", name "mcp_describe"; only a function call naming a tool can run`
	// As the model received it: the ordinary malformed-call error under the
	// call's id and code malformed_call, as journaled.
	wantDeliveredAsJournaled(t, h, "the author's next request", requestsOf(h, "author")[1], calls)
	if d := deliveredResults(t, requestsOf(h, "author")[1])[0]; d.id != "c1" || d.code != "malformed_call" || !strings.Contains(d.body, want) {
		t.Fatalf("delivered %+v, want the ordinary malformed-call error under c1", d)
	}
	text := requestText(requestsOf(h, "reviewer")[0])
	if !strings.Contains(text, want) {
		t.Fatalf("the reviewer was not sent the ordinary malformed-call error: %q", text)
	}
}

// The journal's evidence filter and the reviewer carriers share one
// classification: only an outcome a call of an offered mcp_describe can have
// is a describe's result. A malformed, unoffered or abandoned call is ordinary.
func TestMCPDescribeResultClassification(t *testing.T) {
	cases := []struct {
		name, status, code string
		want               bool
	}{
		{"mcp_describe", journal.ToolCallExecuted, "", true},
		{"mcp_describe", journal.ToolCallError, "mcp_not_offered", true},
		{"mcp_describe", journal.ToolCallError, "bad_arguments", true},
		{"mcp_describe", journal.ToolCallError, "too_large", true},
		{"mcp_describe", journal.ToolCallError, "context_limit", true},
		{"mcp_describe", journal.ToolCallError, "call_limit", true},
		{"mcp_describe", journal.ToolCallError, "not_offered", false},
		{"mcp_describe", journal.ToolCallError, "malformed_call", false},
		{"mcp_describe", journal.ToolCallAbandoned, "", false},
		{"mcp_call", journal.ToolCallExecuted, "", false},
		{"read_file", journal.ToolCallExecuted, "", false},
	}
	for _, tc := range cases {
		if got := engine.IsDescribeResultForTest(tc.name, tc.status, tc.code); got != tc.want {
			t.Errorf("%s %s %q: describe result %v, want %v", tc.name, tc.status, tc.code, got, tc.want)
		}
	}
}

// The candidate hash is the same with and without a describe in the author's
// turn: the identity rebuilt from the non-describe result alone equals it.
func TestMCPDescribeLeavesTheCandidateHashUnchanged(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {
				toolStepWith(call("c1", "mcp_describe", `{"server":"docs","tool":"alpha"}`), call("c2", "mcp_call", `{"server":"nope","tool":"alpha"}`)),
				enginetest.Reply(authorText),
			},
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, turn)
	changes := ""
	if cs, err := h.Store.ChangeSetForTurn(turn); err == nil {
		changes = cs.ChangesHash
	}
	row, err := h.Store.GetTurn(turn)
	if err != nil {
		t.Fatal(err)
	}
	attempts, err := h.Store.ListAttempts(turn)
	if err != nil {
		t.Fatal(err)
	}
	authorAttempt := ""
	for _, a := range attempts {
		if a.Participant == "author" {
			authorAttempt = a.ID
		}
	}
	id := candidate.Identity{
		ManifestHash:    *h.Engine.Hello().ManifestHash,
		TurnID:          turn,
		AuthorAttemptID: authorAttempt,
		Content:         []byte(authorText),
		Evidence:        []candidate.EvidencePair{{CallID: calls[1].ID, ResultSHA256: calls[1].Result.ResultSHA256}},
		ChangesHash:     changes,
	}
	if row.ContextHash != nil {
		id.ContextHash = *row.ContextHash
	}
	got, err := candidate.Hash(id)
	if err != nil {
		t.Fatal(err)
	}
	if want := frozenHash(t, h, turn); got != want {
		t.Fatalf("hash without the describe %s, frozen %s", got, want)
	}
}

// A reviewer's describe is not carried by the speculative review or repair
// requests, so it is not bounded by their allowance: under a tight reviewer
// context bound the author's describe is delivered whole, not refused.
func TestMCPDescribeIsNotBoundedByTheReviewerCarriers(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {
				toolStepWith(call("c1", "mcp_describe", `{"server":"docs","tool":"alpha"}`)),
				enginetest.Reply(authorText),
			},
			"reviewer": {approveStep()},
		},
		options: []enginetest.Option{enginetest.WithContextBound("reviewer", 102000)},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls := toolCalls(t, h, turn)
	if r := calls[0].Result; r == nil || r.Status != "executed" {
		t.Fatalf("result %+v", r)
	}
	pinned := string(mcpDef(t, mcpToolJSON("alpha", "searches")).Bytes)
	if resultBody(t, h, calls[0]) != pinned {
		t.Fatal("not the pinned bytes")
	}
	// As the model received it: the author's next request carries the
	// pinned bytes whole, under the describe's id, executed.
	want := []deliveredResult{{id: "c1", call: tools.NameMCPDescribe, status: "executed", body: strings.TrimSuffix(pinned, "\n")}}
	if delivered := deliveredResults(t, requestsOf(h, "author")[1]); !slices.Equal(delivered, want) {
		t.Fatalf("the author's next request carries %+v, want %+v", delivered, want)
	}
}

// A deferred tool's derived provider name is refused and takes none of the
// role's calls: with two allowed for the turn, the refusal and a describe in
// one step leave a call for a describe in the next. The request after that one
// still carries the index; the request after the bound is reached is the
// tool-limit request, with neither built-in tool and no index. The live
// counters, read as that request is answered, hold the two describes and no
// MCP call.
func TestMCPByIndexDerivedNameCountsNothing(t *testing.T) {
	var h *enginetest.Harness
	used := make(chan int, 1)
	c := mcpCallHarness{
		roster: strings.Replace(mcpIndexRoster, "[tools]\n", "[tools]\nmax_calls_per_turn = 2\n", 1),
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{"author": {
			toolStepWith(call("c1", "mcp_0_alpha", `{"q":"x"}`), call("c2", "mcp_describe", `{"server":"docs","tool":"alpha"}`)),
			toolStepWith(call("c3", "mcp_describe", `{"server":"docs","tool":"alpha"}`)),
			probed(enginetest.Reply(authorText), func(transport.CompleteRequest) { used <- h.Engine.MCPCallsUsed("author") }),
		}},
	}
	h, seam := c.start(t)
	turn := submitIndexed(t, h, "mcpsolo")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, turn)
	wantCodes(t, calls, "not_offered", "", "")
	// The refusal is the one any name not in the request gets, not a by-index
	// answer: it names the tool and says it is not available.
	if body := resultBody(t, h, calls[0]); !strings.Contains(body, `tool "mcp_0_alpha" is not available to you`) || body == mcpNotOfferedText {
		t.Fatalf("the derived name's refusal %q, want the ordinary not-offered error", body)
	}
	if _, ok, err := h.Store.ResolvedCall(calls[0].ID); err != nil || ok {
		t.Fatalf("the derived name's call has a resolved record: %v", err)
	}
	for i, c := range calls[1:] {
		if c.Result == nil || c.Result.Status != "executed" {
			t.Fatalf("describe %d: %+v", i, c.Result)
		}
	}
	if seam.sent() != 0 || seam.preflight != 0 {
		t.Fatalf("a server was contacted: sent %d, preflight %d", seam.sent(), seam.preflight)
	}
	// The role's account records the two describes alone, and the author's
	// live MCP count after both steps is none: the derived name took neither.
	if acct, ok := accountOf(t, h, turn, 0); !ok || acct.Figures == nil || acct.Figures.Calls != 2 || acct.Figures.Bound != 2 {
		t.Fatalf("account %+v, want 2 role calls of 2", acct)
	}
	if n := <-used; n != 0 {
		t.Fatalf("the author's live MCP count is %d, want 0", n)
	}
	reqs := requestsOf(h, "author")
	if len(reqs) != 3 {
		t.Fatalf("%d author requests, want 3", len(reqs))
	}
	if _, _, _, ok := indexOf(t, reqs[1]); !ok || !hasTool(reqs[1], tools.NameMCPDescribe) || !hasTool(reqs[1], tools.NameMCPCall) {
		t.Fatalf("the continuation after the first step lacks the index or a built-in tool: %v", indexToolNames(reqs[1]))
	}
	_, _, lines, _ := indexOf(t, reqs[0])
	wantNeither(t, "the tool-limit request", reqs[2], lines)
	if len(reqs[2].Tools) != 0 || !strings.Contains(requestText(reqs[2]), "No further tool calls are available") {
		t.Fatalf("not a tool-limit request: %v %q", indexToolNames(reqs[2]), requestText(reqs[2]))
	}
	// As the model received them: the continuation carries the first step's
	// two results and the tool-limit request all three, each the journaled
	// call's under its own call's id, the derived name's the ordinary
	// not_offered error.
	wantDeliveredAsJournaled(t, h, "the continuation", reqs[1], calls[:2])
	wantDeliveredAsJournaled(t, h, "the tool-limit request", reqs[2], calls)
}

// A successful describe takes none of mcp.max_calls: after two, four direct
// calls of a tool that is not deferred still use the whole of it, and the live
// counters read after the step hold four MCP calls and six role calls.
func TestMCPDescribeTakesNoneOfTheMCPCalls(t *testing.T) {
	specs := []string{
		`mcp_describe|{"server":"docs","tool":"alpha"}`,
		`mcp_describe|{"server":"docs","tool":"fanout"}`,
	}
	for range 4 {
		specs = append(specs, `mcp_2_alpha|{"q":"x"}`)
	}
	r := runInnerCalls(t, mcpIndexRoster, []fake.Step{allowReply(), allowReply(), allowReply(), allowReply()}, specs...)
	seam, calls := r.seam, r.calls
	if len(calls) != len(specs) {
		t.Fatalf("%d calls journaled, want %d", len(calls), len(specs))
	}
	for i, c := range calls {
		if c.Result == nil || c.Result.Status != "executed" {
			t.Fatalf("call %d (%s): %+v", i, specs[i], c.Result)
		}
	}
	if seam.sent() != 4 {
		t.Fatalf("%d calls sent, want 4", seam.sent())
	}
	// As the model received them: the two definitions and the four results,
	// each the journaled call's under its own call's id.
	wantDeliveredAsJournaled(t, r.h, "the next request", lastRequestOf(r.h, "author"), calls)
	if n := r.roleCalls(t); n != 6 {
		t.Fatalf("%d role calls, want 6: each describe took one", n)
	}
	if r.mcpUsed != 4 {
		t.Fatalf("the author's live MCP count is %d, want 4: the describes took none", r.mcpUsed)
	}
}
