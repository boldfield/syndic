package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of mcp_call of a read tool (v13 delta, sections 4 and 5): a resolved
// call is the call of that tool, so each is compared with the direct call of
// the same tool with the same arguments.

// directRoster is mcpIndexRoster with nothing deferred, so docs/alpha is
// offered as the provider tool mcp_0_alpha.
var directRoster = strings.Replace(mcpIndexRoster, "mcp_deferred = [\"docs\"]\n\n[presets.mcpplain]", "\n[presets.mcpplain]", 1)

// byIndexSpec is the call of docs/alpha by index with the inner arguments
// inner; an empty inner leaves the member out.
func byIndexSpec(inner string) string {
	if inner == "" {
		return `mcp_call|{"server":"docs","tool":"alpha"}`
	}
	return `mcp_call|{"server":"docs","tool":"alpha","arguments":` + inner + `}`
}

// directSpec is the direct call of docs/alpha with the arguments inner.
func directSpec(inner string) string { return "mcp_0_alpha|" + inner }

// inner runs the same calls both ways, by index under the deferred roster and
// directly under directRoster, with the same referee replies.
type innerRun struct {
	h        *enginetest.Harness
	seam     *mcpSeam
	turn     string
	calls    []journal.ToolCall
	payloads []string
}

func runInnerCalls(t *testing.T, roster string, referee []fake.Step, specs ...string) innerRun {
	t.Helper()
	h, seam, turn, calls := mcpSolo(t, mcpCallHarness{roster: roster, pin: []string{"docs", "wiki"}, referee: referee}, specs...)
	reqs := requestsOf(h, "author")
	var payloads []string
	for _, r := range reqs[1 : len(reqs)-1] {
		payloads = append(payloads, r.Messages[len(r.Messages)-1].Content)
	}
	return innerRun{h: h, seam: seam, turn: turn, calls: calls, payloads: payloads}
}

func (r innerRun) resolved(t *testing.T, c journal.ToolCall) (journal.ResolvedCall, bool) {
	t.Helper()
	rec, ok, err := r.h.Store.ResolvedCall(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rec, ok
}

func (r innerRun) content(t *testing.T, sha string) string {
	t.Helper()
	b, err := r.h.Store.Content(sha)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Inner arguments that are not an object, or that repeat a member at any
// depth, get the direct call's refusal, contact no server and ask no referee;
// the call is resolved: its record holds the raw arguments and no canonical
// form, and the next referee payload lists it as the direct refusal is listed.
func TestMCPCallByIndexInnerArgumentsAreRefusedAsADirectCallIs(t *testing.T) {
	inner := []string{`null`, `[]`, `"s"`, `7`, `{"q":"a","q":"b"}`, `{"q":"a","n":{"x":1,"x":2}}`}
	var byIndex, direct []string
	for _, in := range inner {
		byIndex = append(byIndex, byIndexSpec(in))
		direct = append(direct, directSpec(in))
	}
	byIndex = append(byIndex, byIndexSpec(`{"q":"ok"}`))
	direct = append(direct, directSpec(`{"q":"ok"}`))
	got := runInnerCalls(t, mcpIndexRoster, []fake.Step{allowReply()}, byIndex...)
	want := runInnerCalls(t, directRoster, []fake.Step{allowReply()}, direct...)

	if g, w := codes(got.calls), codes(want.calls); strings.Join(g, ",") != strings.Join(w, ",") {
		t.Fatalf("codes by index %v, direct %v", g, w)
	}
	for i := range inner {
		if want.calls[i].Result.ErrorCode != "mcp_arguments_malformed" {
			t.Fatalf("direct call %d: %+v", i, want.calls[i].Result)
		}
		if g, w := mcpResultText(t, got.h, got.calls[i]), mcpResultText(t, want.h, want.calls[i]); g != w {
			t.Fatalf("call %d: refusal %q by index, %q direct", i, g, w)
		}
		rec, ok := got.resolved(t, got.calls[i])
		if !ok || rec.Server != "docs" || rec.Tool != "alpha" || rec.CanonicalSHA256 != "" || !rec.ByIndex {
			t.Fatalf("call %d: resolved record %+v, %v", i, rec, ok)
		}
		if args := got.content(t, rec.ArgsSHA256); args != inner[i] {
			t.Fatalf("call %d: record holds %q, want the raw %q", i, args, inner[i])
		}
		if _, ok := want.resolved(t, want.calls[i]); ok {
			t.Fatalf("direct call %d has a resolved record", i)
		}
	}
	if got.seam.sent() != 1 || want.seam.sent() != 1 || got.seam.preflight != 1 || want.seam.preflight != 1 {
		t.Fatalf("sent %d/%d, preflight %d/%d: only the valid call reaches a server", got.seam.sent(), want.seam.sent(), got.seam.preflight, want.seam.preflight)
	}
	if len(got.payloads) != 1 || len(want.payloads) != 1 || got.payloads[0] != want.payloads[0] {
		t.Fatalf("referee payloads differ:\nby index %q\ndirect   %q", got.payloads, want.payloads)
	}
	for _, in := range inner {
		if !strings.Contains(got.payloads[0], strings.ReplaceAll(in, `"`, `\"`)) {
			t.Fatalf("payload %q does not list the refused arguments %s", got.payloads[0], in)
		}
	}
	if n := len(mcpCallsOf(t, got.h, got.turn)); n != 1 {
		t.Fatalf("%d MCP calls journaled, want 1", n)
	}
}

// arguments absent is {}: the schema's required member is missing, the
// refusal is the direct call's with the sentence about mcp_describe, and the
// definition is neither embedded nor appended. A second call with valid
// arguments succeeds.
func TestMCPCallByIndexAbsentArgumentsAndSchemaRefusal(t *testing.T) {
	got := runInnerCalls(t, mcpIndexRoster, []fake.Step{allowReply()},
		byIndexSpec(""), byIndexSpec(`{}`), byIndexSpec(`{"q":1}`), byIndexSpec(`{"q":"ok"}`))
	want := runInnerCalls(t, directRoster, []fake.Step{allowReply()},
		directSpec(`{}`), directSpec(`{}`), directSpec(`{"q":1}`), directSpec(`{"q":"ok"}`))
	wantCodes(t, got.calls, "mcp_arguments_invalid", "mcp_arguments_invalid", "mcp_arguments_invalid", "")
	for i := range 3 {
		direct := mcpResultText(t, want.h, want.calls[i])
		byIdx := mcpResultText(t, got.h, got.calls[i])
		if byIdx != direct+" The tool mcp_describe returns the definition of the tool." {
			t.Fatalf("call %d: %q, want the direct diagnostic %q and the one sentence", i, byIdx, direct)
		}
		for _, leak := range []string{"searches", "inputSchema", `"type"`} {
			if strings.Contains(byIdx, leak) {
				t.Fatalf("call %d: the refusal carries %q: %q", i, leak, byIdx)
			}
		}
	}
	rec, ok := got.resolved(t, got.calls[0])
	if !ok || got.content(t, rec.ArgsSHA256) != "{}" || got.content(t, rec.CanonicalSHA256) != "{}" {
		t.Fatalf("absent arguments: record %+v, %v", rec, ok)
	}
	if got.seam.sent() != 1 || got.seam.preflight != 1 {
		t.Fatalf("sent %d, preflight %d", got.seam.sent(), got.seam.preflight)
	}
	if len(got.payloads) != 1 || got.payloads[0] != want.payloads[0] {
		t.Fatalf("payloads\n%q\n%q", got.payloads, want.payloads)
	}
}

// Nested arrays, booleans, nulls and numbers reach the server as the same
// canonical JSON a direct call sends, and the journal holds both records.
func TestMCPCallByIndexReachesTheServerAsADirectCallDoes(t *testing.T) {
	const args = `{"z":[1,true,null,2.50],"q":"a","b":{"x":1e2}}`
	got := runInnerCalls(t, mcpIndexRoster, []fake.Step{allowReply()}, byIndexSpec(args))
	want := runInnerCalls(t, directRoster, []fake.Step{allowReply()}, directSpec(args))
	if got.seam.sent() != 1 || want.seam.sent() != 1 {
		t.Fatalf("sent %d, %d", got.seam.sent(), want.seam.sent())
	}
	g, w := got.seam.calls[0], want.seam.calls[0]
	if string(g.Args) != `{"b":{"x":100},"q":"a","z":[1,true,null,2.5]}` || string(g.Args) != string(w.Args) {
		t.Fatalf("arguments sent %s by index, %s direct", g.Args, w.Args)
	}
	g.TurnID, w.TurnID, g.Owner, w.Owner = "", "", "", ""
	if g.Server != w.Server || g.Tool != w.Tool || g.Revision != w.Revision || g.Identity != w.Identity || g.Pin != w.Pin || g.Participant != w.Participant {
		t.Fatalf("requests differ:\n%+v\n%+v", g, w)
	}
	if got.payloads[0] != want.payloads[0] {
		t.Fatalf("referee payloads\n%q\n%q", got.payloads[0], want.payloads[0])
	}
	recs := mcpCallsOf(t, got.h, got.turn)
	if len(recs) != 1 || recs[0].Server != "docs" || recs[0].Tool != "alpha" || recs[0].RefereeDecision != journal.RefereeAllow {
		t.Fatalf("mcp calls %+v", recs)
	}
	rec, ok := got.resolved(t, got.calls[0])
	if !ok || got.content(t, rec.ArgsSHA256) != args || got.content(t, rec.CanonicalSHA256) != string(g.Args) {
		t.Fatalf("resolved record %+v, %v", rec, ok)
	}
	if got.calls[0].Name != tools.NameMCPCall || got.calls[0].Class != journal.ToolClassNone || got.calls[0].Class != want.calls[0].Class {
		t.Fatalf("the provider exchange or class changed: %+v vs %+v", got.calls[0], want.calls[0])
	}
	if mcpResultText(t, got.h, got.calls[0]) != mcpResultText(t, want.h, want.calls[0]) {
		t.Fatal("results differ")
	}
}

// Counting is the direct call's: refusals before the allowance consume none of
// mcp.max_calls; a call refused by a pre-send check or denied by the referee
// consumes one; the allowance used up is refused and the counter stays.
func TestMCPCallByIndexCountsAsADirectCallDoes(t *testing.T) {
	roster := strings.Replace(mcpIndexRoster, "max_calls = 4\n", "max_calls = 4\nmax_string_bytes = 10\n", 1)
	droster := strings.Replace(directRoster, "max_calls = 4\n", "max_calls = 4\nmax_string_bytes = 10\n", 1)
	inner := []string{
		`null`, `{"q":1}`, `{"q":"` + strings.Repeat("x", 80) + `"}`, // refused before the allowance: none
		`{"q":"ok"}`,               // denied by the referee: one
		`{"q":"0123456789abcdef"}`, // refused by a pre-send check: one
		`{"q":"ok"}`, `{"q":"ok"}`, // allowed: two
		`{"q":"ok"}`, `{"q":"ok"}`, // the allowance is used up
	}
	var byIndex, direct []string
	for _, in := range inner {
		byIndex = append(byIndex, byIndexSpec(in))
		direct = append(direct, directSpec(in))
	}
	referee := []fake.Step{enginetest.Reply("deny not related"), allowReply(), allowReply()}
	got := runInnerCalls(t, roster, referee, byIndex...)
	want := runInnerCalls(t, droster, referee, direct...)
	if g, w := codes(got.calls), codes(want.calls); strings.Join(g, ",") != strings.Join(w, ",") {
		t.Fatalf("codes by index %v, direct %v", g, w)
	}
	wantCodes(t, got.calls, "mcp_arguments_malformed", "mcp_arguments_invalid", "mcp_arguments_too_large",
		"mcp_referee_denied", "mcp_refused", "", "", "mcp_call_limit", "mcp_call_limit")
	if got.seam.sent() != 2 || want.seam.sent() != 2 {
		t.Fatalf("sent %d, %d", got.seam.sent(), want.seam.sent())
	}
	// Every call that got as far as the referee is among the earlier calls of
	// the next payload, denied one included; a call refused before it is too.
	last := got.payloads[len(got.payloads)-1]
	if last != want.payloads[len(want.payloads)-1] || strings.Count(last, "docs") < 3 {
		t.Fatalf("referee payloads\n%q\n%q", got.payloads, want.payloads)
	}
}

// A call to a tool that is not read stays outside this task: it is resolved,
// has its record, and is the placeholder error.
func TestMCPCallByIndexResolvedRecordForEveryResolvedCall(t *testing.T) {
	got := runInnerCalls(t, mcpIndexRoster, []fake.Step{},
		`mcp_call|{"server":"docs","tool":"alpha","arguments":null}`,
		`mcp_call|{"server":"docs","tool":"nope","arguments":{}}`,
		`mcp_describe|{"server":"docs","tool":"alpha"}`,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{`)
	for i, want := range []bool{true, false, false, false} {
		if _, ok := got.resolved(t, got.calls[i]); ok != want {
			t.Fatalf("call %d: resolved record present %v, want %v", i, ok, want)
		}
	}
}

// The referee's earlier calls list a call by index as the call of its tool
// and list no describe and no unresolved call; direct and by-index calls
// mixed in one turn are listed in order.
func TestMCPCallByIndexRefereeListsOnlyResolvedCalls(t *testing.T) {
	got := runInnerCalls(t, mcpIndexRoster, []fake.Step{allowReply(), allowReply(), allowReply()},
		`mcp_describe|{"server":"docs","tool":"alpha"}`,
		`mcp_call|{"server":"docs","tool":"nope","arguments":{"q":"unresolved"}}`,
		byIndexSpec(`{"q":"first"}`),
		`mcp_2_alpha|{"q":"direct"}`,
		byIndexSpec(`{"q":1}`),
		byIndexSpec(`{"q":"last"}`))
	last := got.payloads[len(got.payloads)-1]
	if strings.Contains(last, "unresolved") || strings.Contains(last, "mcp_describe") {
		t.Fatalf("payload lists a describe or an unresolved call: %q", last)
	}
	order := []string{`first`, `direct`, `{\"q\":1}`}
	at := 0
	for _, s := range order {
		i := strings.Index(last[at:], s)
		if i < 0 {
			t.Fatalf("payload %q does not list %q in order", last, s)
		}
		at += i
	}
}

// A call by index is evidence as the call of its tool: the author evidence a
// reviewer receives names the tool and shows the inner arguments, as it does
// for the direct call, and the candidate binds its result.
func TestMCPCallByIndexIsAuthorEvidenceAsTheDirectCall(t *testing.T) {
	run := func(roster, spec string) (string, []string) {
		c := mcpCallHarness{
			roster: roster,
			pin:    []string{"docs", "wiki"},
			scripts: map[string][]fake.Step{
				"author":   {toolStepWith(call("c1", strings.SplitN(spec, "|", 2)[0], strings.SplitN(spec, "|", 2)[1])), allowReply(), enginetest.Reply(authorText)},
				"reviewer": {approveStep()},
			},
		}
		h, _ := c.start(t)
		turn := submitIndexed(t, h, "mcpreview")
		wantEnd(t, h, turn, engine.StateApproved, "all_approved")
		ids, err := engine.FrozenEvidenceCallIDsForTest(h.Store, turn, "author")
		if err != nil {
			t.Fatal(err)
		}
		packet, err := engine.PacketEvidenceForTest(h.Store, turn, "author")
		if err != nil {
			t.Fatal(err)
		}
		calls := toolCalls(t, h, turn)
		if len(ids) != 1 || ids[0] != calls[0].ID {
			t.Fatalf("bound results %v, want the call %s", ids, calls[0].ID)
		}
		return strings.ReplaceAll(packet, calls[0].ID, "ID"), ids
	}
	// mcpreview grants the author docs/alpha only, and defers docs.
	byIdx, _ := run(mcpIndexRoster, byIndexSpec(`{ "q" : "x" }`))
	if !strings.Contains(byIdx, "arguments:\n"+`{ "q" : "x" }`) || strings.Contains(byIdx, tools.NameMCPCall) || !strings.Contains(byIdx, "mcp_0_alpha") {
		t.Fatalf("author evidence of a call by index: %q", byIdx)
	}
}

// A reviewer with a deferred read tool calls it through mcp_call under the
// reviewer's bound, and its result is its own evidence as a direct call's is.
func TestMCPCallByIndexReviewerCallsUnderItsBound(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {enginetest.Reply(authorText), allowReply()},
			"reviewer": {toolStepWith(
				call("r1", "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`),
				call("r2", "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"b"}}`)), approveStep()},
		},
	}
	h, seam := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls, err := h.Store.ToolCallsByTurn(turn, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "", "mcp_call_limit")
	if got := mcpResultText(t, h, calls[1]); !strings.Contains(got, "(mcp.max_reviewer_calls)") {
		t.Fatalf("call bound reason %q", got)
	}
	if seam.sent() != 1 || seam.calls[0].Participant != "reviewer" || seam.calls[0].Tool != "alpha" {
		t.Fatalf("sent %d: %+v", seam.sent(), seam.calls)
	}
	verdicts, err := h.Store.ListVerdicts(turn)
	if err != nil {
		t.Fatal(err)
	}
	var bound []string
	for _, v := range verdicts {
		if ev, err := h.Store.GetVerdictEvidence(v.ID); err == nil {
			bound = append(bound, ev.ResultIDs...)
		}
	}
	if len(bound) != 2 || bound[0] != calls[0].Result.ID && bound[1] != calls[0].Result.ID {
		t.Fatalf("verdict evidence %v, want the results of the reviewer's calls", bound)
	}
}

// The next turn's history document is byte for byte what it is when the same
// read calls are made directly.
func TestMCPCallByIndexLeavesHistoryUntouched(t *testing.T) {
	history := func(roster string, specs ...string) string {
		c := mcpCallHarness{
			roster:  roster,
			pin:     []string{"docs", "wiki"},
			scripts: mcpAuthorCalls([]fake.Step{allowReply()}, specs...),
		}
		c.scripts["author"] = append(c.scripts["author"], enginetest.Reply(authorText))
		h, _ := c.start(t)
		ws := workspaceDir(t)
		preset := "mcpsolo"
		r1, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: &preset, Workspace: ws})
		if err != nil {
			t.Fatal(err)
		}
		turn := r1.TurnID
		wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
		first, err := h.Store.GetTurn(turn)
		if err != nil {
			t.Fatal(err)
		}
		conv := first.ConversationID
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: &preset, Workspace: ws, ConversationID: &conv})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := h.Store.HistoryDocument(reply.ContextHash)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(raw), turn, "TURN")
	}
	got := history(mcpIndexRoster, byIndexSpec(`{"q":"a"}`), byIndexSpec(`{"q":1}`))
	want := history(directRoster, directSpec(`{"q":"a"}`), directSpec(`{"q":1}`))
	if got != want {
		t.Fatalf("history differs:\nby index %s\ndirect   %s", got, want)
	}
	if strings.Contains(got, "mcp_call") || strings.Contains(got, "found it") {
		t.Fatalf("history carries a call or a result: %s", got)
	}
}
