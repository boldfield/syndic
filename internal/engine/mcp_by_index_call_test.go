package engine_test

import (
	"context"
	"fmt"
	"slices"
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
	// mcpUsed is the author's live MCP count, read as its answer is
	// requested, after every call and while the turn is open.
	mcpUsed int
	// roleUsed is the author's live role call count, read at the same
	// moment as mcpUsed, through AuthorCallsUsed.
	roleUsed int
}

func runInnerCalls(t *testing.T, roster string, referee []fake.Step, specs ...string) innerRun {
	t.Helper()
	return runInnerCallsWith(t, mcpCallHarness{roster: roster, pin: []string{"docs", "wiki"}, referee: referee}, "mcpsolo", specs...)
}

// runInnerCallsWith is runInnerCalls over the harness c and the solo preset
// named: c's reply, scrub, options, listing and preflight hooks apply. When c
// has no scripts the author's are built from specs with c's referee replies;
// otherwise c's own author script runs and specs are ignored. Either way the
// author's last step is probed for its live counts.
func runInnerCallsWith(t *testing.T, c mcpCallHarness, preset string, specs ...string) innerRun {
	t.Helper()
	if c.pin == nil {
		c.pin = []string{"docs", "wiki"}
	}
	if c.scripts == nil {
		c.scripts = mcpAuthorCalls(c.referee, specs...)
	}
	var h *enginetest.Harness
	used := make(chan liveCounts, 1)
	author := c.scripts["author"]
	author[len(author)-1] = probed(author[len(author)-1], func(transport.CompleteRequest) {
		select {
		case used <- liveCounts{mcp: h.Engine.MCPCallsUsed("author"), role: h.Engine.AuthorCallsUsed()}:
		default:
		}
	})
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", preset, workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, turn)
	reqs := requestsOf(h, "author")
	var payloads []string
	for _, r := range reqs[1 : len(reqs)-1] {
		payloads = append(payloads, r.Messages[len(r.Messages)-1].Content)
	}
	// The probe ran before the turn ended, or never when the script went
	// another way; -1 then fails any count a test asserts.
	run := innerRun{h: h, seam: seam, turn: turn, calls: calls, payloads: payloads, mcpUsed: -1, roleUsed: -1}
	select {
	case live := <-used:
		run.mcpUsed, run.roleUsed = live.mcp, live.role
	default:
	}
	return run
}

// delivered are the tool results the author's last request carries, in call
// order, each with the id of the call it answers, its status and code and its
// body: the results as the model received them.
func (r innerRun) delivered(t *testing.T) []deliveredResult {
	t.Helper()
	reqs := requestsOf(r.h, "author")
	return deliveredResults(t, reqs[len(reqs)-1])
}

// asByIndex is the direct run's delivered result d as the same call by index
// delivers it: the built-in's name in place of the provider tool's, which is
// what the index changes by design, with the same id, status, code and body.
func asByIndex(d deliveredResult) deliveredResult {
	d.call = tools.NameMCPCall
	return d
}

// wantDeliveredAsDirect fails unless each result the by-index run's last
// request delivers is the journaled call's, and is the direct run's delivered
// result with the built-in's name in place of the provider tool's: id,
// status, code and body alike. The calls at schemaRefused, refused against
// the tool's schema, carry the direct diagnostic with the one sentence about
// mcp_describe added, as the delta has them.
func wantDeliveredAsDirect(t *testing.T, got, want innerRun, schemaRefused ...int) {
	t.Helper()
	gd, wd := got.delivered(t), want.delivered(t)
	if len(gd) != len(got.calls) || len(wd) != len(got.calls) {
		t.Fatalf("delivered %d results by index, %d direct, want %d", len(gd), len(wd), len(got.calls))
	}
	for i := range got.calls {
		if journaled := journaledAsDelivered(t, got.h, got.calls[i]); gd[i] != journaled {
			t.Fatalf("call %d was delivered as %+v, journaled %+v", i, gd[i], journaled)
		}
		direct := asByIndex(wd[i])
		if slices.Contains(schemaRefused, i) {
			direct.body += " The tool mcp_describe returns the definition of the tool."
		}
		if gd[i] != direct {
			t.Fatalf("call %d: delivered by index %+v, direct %+v", i, gd[i], wd[i])
		}
	}
}

// roleCalls is the role calls the author's account records for the turn.
func (r innerRun) roleCalls(t *testing.T) int {
	t.Helper()
	acct, ok := accountOf(t, r.h, r.turn, 0)
	if !ok || acct.Figures == nil {
		t.Fatalf("no author tool account: %+v", acct)
	}
	return acct.Figures.Calls
}

// liveCounts are a participant's live counts, read while the turn is open.
type liveCounts struct{ mcp, role int }

// reviewerCountsAt is the reviewer's step s that, as it is answered, sends
// the reviewer's live MCP count and role call count on ch, after the
// reviewer's tool step and every charge it could have made.
func reviewerCountsAt(s fake.Step, h **enginetest.Harness, ch chan<- liveCounts) fake.Step {
	return probed(s, func(transport.CompleteRequest) {
		ch <- liveCounts{mcp: (*h).Engine.MCPCallsUsed("reviewer"), role: (*h).Engine.ReviewerCallsUsed("reviewer")}
	})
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
	// As the model received them: the request after the step carries the
	// seven results, each refusal under its own call's id with the direct
	// run's delivered id, code and body, the built-in's name apart, and
	// equal to the journaled result.
	gd, wd := got.delivered(t), want.delivered(t)
	if len(gd) != len(inner)+1 || len(wd) != len(inner)+1 {
		t.Fatalf("delivered %d results by index, %d direct, want %d", len(gd), len(wd), len(inner)+1)
	}
	for i := range inner {
		if gd[i] != asByIndex(wd[i]) || gd[i] != journaledAsDelivered(t, got.h, got.calls[i]) {
			t.Fatalf("call %d: delivered by index %+v, direct %+v", i, gd[i], wd[i])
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
	// The live counters, read as the author's answer is requested, after the
	// step: in both runs the six refusals and the valid call took a role call
	// each, and the valid call alone took an MCP call.
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		if n := r.roleCalls(t); n != len(inner)+1 {
			t.Fatalf("%s: %d role calls, want %d", who, n, len(inner)+1)
		}
		if r.mcpUsed != 1 {
			t.Fatalf("%s: live MCP count %d, want 1", who, r.mcpUsed)
		}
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
	// The refusals as the model received them: the request after the step
	// carries each journaled result as its tool result, under its call's id
	// with its status, code and body, so nothing of the definition is
	// appended on the way to the model either.
	delivered := got.delivered(t)
	if len(delivered) != len(got.calls) {
		t.Fatalf("the next request carries %d tool results, want %d", len(delivered), len(got.calls))
	}
	for i, c := range got.calls {
		if want := journaledAsDelivered(t, got.h, c); delivered[i] != want {
			t.Fatalf("call %d was delivered as %+v, want the journaled %+v", i, delivered[i], want)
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
	// The live counters after the step, in both runs: the three refusals and
	// the valid call took a role call each; the valid call alone an MCP call.
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		if n := r.roleCalls(t); n != 4 || r.mcpUsed != 1 {
			t.Fatalf("%s: %d role calls and live MCP count %d, want 4 and 1", who, n, r.mcpUsed)
		}
	}
}

// A schema refusal takes one role call and no MCP call: with one MCP call and
// two role calls allowed, a refusal and then a valid call both run, the valid
// one sent, and the turn ends with both counts used exactly.
func TestMCPCallByIndexSchemaRefusalTakesARoleCallAndNoMCPCall(t *testing.T) {
	bound := func(roster string) string {
		roster = strings.Replace(roster, "max_calls = 4", "max_calls = 1", 1)
		return strings.Replace(roster, "[tools]\n", "[tools]\nmax_calls_per_turn = 2\n", 1)
	}
	got := runInnerCalls(t, bound(mcpIndexRoster), []fake.Step{allowReply()}, byIndexSpec(`{"q":1}`), byIndexSpec(`{"q":"ok"}`))
	want := runInnerCalls(t, bound(directRoster), []fake.Step{allowReply()}, directSpec(`{"q":1}`), directSpec(`{"q":"ok"}`))
	for _, r := range []innerRun{got, want} {
		wantCodes(t, r.calls, "mcp_arguments_invalid", "")
		if r.seam.sent() != 1 || r.mcpUsed != 1 {
			t.Fatalf("sent %d, live MCP count %d, want 1 and 1", r.seam.sent(), r.mcpUsed)
		}
		if n := r.roleCalls(t); n != 2 {
			t.Fatalf("%d role calls, want 2", n)
		}
	}
	// As the model received them: the refusal and the sent call's result,
	// each the journaled call's and the direct run's, the refusal with the
	// one sentence added.
	wantDeliveredAsDirect(t, got, want, 0)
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
	// The live counters after the step, in both runs: the one call took one
	// of the role's calls and one of mcp.max_calls.
	for who, r := range map[string]innerRun{"by index": got, "direct": want} {
		if n := r.roleCalls(t); n != 1 || r.mcpUsed != 1 {
			t.Fatalf("%s: %d role calls and live MCP count %d, want 1 and 1", who, n, r.mcpUsed)
		}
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
	// The denied call, the pre-send refusal and the two sent calls use the
	// allowance of four; the two refusals past it leave the counter there.
	if got.mcpUsed != 4 || want.mcpUsed != 4 {
		t.Fatalf("live MCP count %d by index, %d direct, want 4", got.mcpUsed, want.mcpUsed)
	}
	// Each of the nine calls entered its tool and took one of the role's
	// calls, the two past the allowance included, in both runs.
	if g, w := got.roleCalls(t), want.roleCalls(t); g != 9 || w != 9 {
		t.Fatalf("role calls %d by index, %d direct, want 9", g, w)
	}
	// The payload of the last call put to the referee is the direct run's,
	// and its prior calls are exactly the six resolved calls before it, in
	// order: the three refused before the allowance (the malformed arguments
	// as given, the schema refusal and the oversized arguments), the call the
	// referee denied, the one a pre-send check refused and the one sent.
	last := got.payloads[len(got.payloads)-1]
	if len(got.payloads) != 3 || last != want.payloads[len(want.payloads)-1] {
		t.Fatalf("referee payloads\n%q\n%q", got.payloads, want.payloads)
	}
	wantPriorSection(t, last,
		[3]string{"docs", "alpha", `null`},
		[3]string{"docs", "alpha", `{"q":1}`},
		[3]string{"docs", "alpha", `{"q":"` + strings.Repeat("x", 80) + `"}`},
		[3]string{"docs", "alpha", `{"q":"ok"}`},
		[3]string{"docs", "alpha", `{"q":"0123456789abcdef"}`},
		[3]string{"docs", "alpha", `{"q":"ok"}`})
	// Each refusal is the direct call's: the call the referee denied and the
	// one a pre-send check refused carry the direct call's bytes, cause, rule
	// and reason included, as do the refusals before the allowance and past
	// it. The schema refusal alone adds the one sentence about mcp_describe.
	for i, c := range got.calls {
		g, w := mcpResultText(t, got.h, c), mcpResultText(t, want.h, want.calls[i])
		if i == 1 {
			if !strings.HasPrefix(g, w) || g == w || !strings.Contains(g, "mcp_describe") {
				t.Fatalf("schema refusal by index %q, want the direct %q and the one sentence", g, w)
			}
			continue
		}
		if g != w {
			t.Fatalf("call %d: result by index %q, direct %q", i, g, w)
		}
	}
	denied, refused := mcpResultText(t, got.h, got.calls[3]), mcpResultText(t, got.h, got.calls[4])
	if !strings.Contains(denied, "the referee did not allow the call") || !strings.Contains(refused, "the call was refused by the") || !strings.Contains(refused, "check: ") {
		t.Fatalf("denied %q, refused %q: not the direct refusals", denied, refused)
	}
	// As the model received them: the request after the step carries the
	// nine results as tool messages, and each is the direct run's delivered
	// result, id, status, code and body, the built-in's name apart and the
	// schema refusal's body with the one sentence added, and is the
	// journaled result; so the referee's denial and the pre-send refusal
	// reach the model under their own call's id with the direct call's
	// cause, rule and reason.
	gd, wd := got.delivered(t), want.delivered(t)
	if len(gd) != len(inner) || len(wd) != len(inner) {
		t.Fatalf("delivered %d results by index, %d direct, want %d", len(gd), len(wd), len(inner))
	}
	for i := range inner {
		if journaled := journaledAsDelivered(t, got.h, got.calls[i]); gd[i] != journaled {
			t.Fatalf("call %d was delivered as %+v, journaled %+v", i, gd[i], journaled)
		}
		direct := asByIndex(wd[i])
		if i == 1 {
			direct.body += " The tool mcp_describe returns the definition of the tool."
		}
		if gd[i] != direct {
			t.Fatalf("call %d: delivered by index %+v, direct %+v", i, gd[i], wd[i])
		}
	}
	if !strings.Contains(gd[3].body, "the referee did not allow the call") || !strings.Contains(gd[4].body, "the call was refused by the") || !strings.Contains(gd[4].body, "check: ") {
		t.Fatalf("delivered denied %q, refused %q: not the direct refusals", gd[3].body, gd[4].body)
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

// priorSection is the referee payload's list of the caller's earlier calls,
// as the payload renders it: the header, one line per call of server, tool
// and canonical arguments, each quoted, or the word none, and nothing after
// the last line. The payload ends with this section, so a payload that lists
// one call more or fewer, or in another order, does not end with it.
func priorSection(calls ...[3]string) string {
	var b strings.Builder
	b.WriteString("prior calls this turn:\n")
	if len(calls) == 0 {
		b.WriteString("none\n")
	}
	for _, c := range calls {
		b.WriteString(strconv.Quote(c[0]) + " " + strconv.Quote(c[1]) + " " + strconv.Quote(c[2]) + "\n")
	}
	return b.String()
}

// wantPriorSection fails unless payload ends with exactly the prior-calls
// section of calls and has no other prior-calls header.
func wantPriorSection(t *testing.T, payload string, calls ...[3]string) {
	t.Helper()
	want := priorSection(calls...)
	if !strings.HasSuffix(payload, want) || strings.Count(payload, "prior calls this turn:\n") != 1 {
		t.Fatalf("payload's prior calls are not exactly\n%s\npayload:\n%s", want, payload)
	}
}

// The referee's earlier calls list a call by index as the call of its tool
// and list no describe and no unresolved call; direct and by-index calls
// mixed in one turn are listed in order. The list is exact: the payload of
// the last call ends with the three resolved calls before it, the first by
// index, the direct one and the one the schema refused, in that order, and
// nothing else: not the describe, not the call that resolved to nothing.
func TestMCPCallByIndexRefereeListsOnlyResolvedCalls(t *testing.T) {
	got := runInnerCalls(t, mcpIndexRoster, []fake.Step{allowReply(), allowReply(), allowReply()},
		`mcp_describe|{"server":"docs","tool":"alpha"}`,
		`mcp_call|{"server":"docs","tool":"nope","arguments":{"q":"unresolved"}}`,
		byIndexSpec(`{"q":"first"}`),
		`mcp_2_alpha|{"q":"direct"}`,
		byIndexSpec(`{"q":1}`),
		byIndexSpec(`{"q":"last"}`))
	wantCodes(t, got.calls, "", "mcp_not_offered", "", "", "mcp_arguments_invalid", "")
	if len(got.payloads) != 3 {
		t.Fatalf("%d referee payloads, want 3: the schema refusal and the unresolved call asked none", len(got.payloads))
	}
	// Each payload lists exactly the resolved calls before its own.
	wantPriorSection(t, got.payloads[0])
	wantPriorSection(t, got.payloads[1], [3]string{"docs", "alpha", `{"q":"first"}`})
	wantPriorSection(t, got.payloads[2],
		[3]string{"docs", "alpha", `{"q":"first"}`},
		[3]string{"wiki", "alpha", `{"q":"direct"}`},
		[3]string{"docs", "alpha", `{"q":1}`})
	last := got.payloads[2]
	if strings.Contains(last, "unresolved") || strings.Contains(last, "mcp_describe") || strings.Contains(last, "nope") {
		t.Fatalf("payload lists a describe or an unresolved call: %q", last)
	}
	if !strings.HasPrefix(last, "user input[") || !strings.Contains(last, "\n\nproposed call:\n"+strconv.Quote("docs")+" "+strconv.Quote("alpha")+" "+strconv.Quote(`{"q":"last"}`)+"\n\nprior calls this turn:\n") {
		t.Fatalf("payload does not propose the last call: %q", last)
	}
	// As the model received them: the six results, the describe's, the
	// unresolved call's, the schema refusal and the three sent calls', each
	// the journaled call's under its own call's id.
	wantDeliveredAsJournaled(t, got.h, "the next request", lastRequestOf(got.h, "author"), got.calls)
}

// The referee payload of the call immediately after a first call by index
// lists that first call as its server, tool and inner arguments, byte for byte
// as the direct call's is listed, whether the first was sent, denied by the
// referee or refused by the schema.
func TestMCPCallByIndexNextRefereePayloadListsTheFirstCall(t *testing.T) {
	for _, tc := range []struct {
		name    string
		first   string
		referee []fake.Step
		code    string
	}{
		{"sent", `{"q":"sent"}`, []fake.Step{allowReply(), allowReply()}, ""},
		{"denied", `{"q":"denied"}`, []fake.Step{enginetest.Reply("deny not related"), allowReply()}, "mcp_referee_denied"},
		{"schema refused", `{"q":1}`, []fake.Step{allowReply()}, "mcp_arguments_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runInnerCalls(t, mcpIndexRoster, tc.referee, byIndexSpec(tc.first), byIndexSpec(`{"q":"next"}`))
			want := runInnerCalls(t, directRoster, tc.referee, directSpec(tc.first), directSpec(`{"q":"next"}`))
			wantCodes(t, got.calls, tc.code, "")
			next := got.payloads[len(got.payloads)-1]
			if next != want.payloads[len(want.payloads)-1] {
				t.Fatalf("payload by index\n%s\ndirect\n%s", next, want.payloads[len(want.payloads)-1])
			}
			// The list is exactly the first call: the payload ends with it.
			wantPriorSection(t, next, [3]string{"docs", "alpha", tc.first})
			// The first call's own payload listed nothing.
			if tc.code != "mcp_arguments_invalid" {
				wantPriorSection(t, got.payloads[0])
			}
			// As the model received them: both results, each the journaled
			// call's and the direct run's, the schema refusal with the one
			// sentence added.
			var schemaRefused []int
			if tc.code == "mcp_arguments_invalid" {
				schemaRefused = append(schemaRefused, 0)
			}
			wantDeliveredAsDirect(t, got, want, schemaRefused...)
		})
	}
}

// A reviewer with a deferred read tool calls it through mcp_call under the
// reviewer's bound, and its result is its own evidence as a direct call's is.
// The reviewer's live counts, read as its verdict is requested, hold the one
// MCP call and the two role calls.
func TestMCPCallByIndexReviewerCallsUnderItsBound(t *testing.T) {
	var h *enginetest.Harness
	live := make(chan liveCounts, 1)
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {enginetest.Reply(authorText), allowReply()},
			"reviewer": {toolStepWith(
				call("r1", "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`),
				call("r2", "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"b"}}`)), reviewerCountsAt(approveStep(), &h, live)},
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
	// As the reviewer received them: its next request carries the sent
	// call's result and the allowance refusal, each the journaled call's
	// under its own call's id.
	wantDeliveredAsJournaled(t, h, "the reviewer's next request", requestsOf(h, "reviewer")[1], calls)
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
	// The sent call took the reviewer's one MCP call; the refusal at the
	// bound took none and left the counter there. Both calls took one of the
	// reviewer's role calls, as the direct calls do.
	if n := <-live; n.mcp != 1 || n.role != 2 {
		t.Fatalf("the reviewer's live counts are %d MCP calls and %d role calls, want 1 and 2", n.mcp, n.role)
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
		// The second turn ends before the harness closes its journal.
		wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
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

// Arguments absent is {} and reaches the server as the bytes {}, as the direct
// call of a tool whose schema accepts the empty object sends them.
func TestMCPCallByIndexAbsentArgumentsReachTheServerAsAnEmptyObject(t *testing.T) {
	got := runInnerCalls(t, mcpIndexRoster, []fake.Step{allowReply()}, `mcp_call|{"server":"docs","tool":"fanout"}`)
	want := runInnerCalls(t, directRoster, []fake.Step{allowReply()}, `mcp_1_fanout|{}`)
	wantCodes(t, got.calls, "")
	if got.seam.sent() != 1 || want.seam.sent() != 1 {
		t.Fatalf("sent %d, %d", got.seam.sent(), want.seam.sent())
	}
	if g, w := string(got.seam.calls[0].Args), string(want.seam.calls[0].Args); g != "{}" || w != "{}" {
		t.Fatalf("the server received %q by index, %q direct", g, w)
	}
	if len(got.payloads) != len(want.payloads) {
		t.Fatalf("payloads %q, %q", got.payloads, want.payloads)
	}
	// As the model received it: the result, the journaled call's and the
	// direct run's, under the call's id.
	wantDeliveredAsDirect(t, got, want)
}

// Each kind of malformed inner arguments takes one of the role's calls and none
// of mcp.max_calls, by index as directly: with one MCP call allowed and the
// role allowed one more call than there are refusals plus one, the valid call
// after the refusals is sent, and the one after it finds the role's calls used.
func TestMCPCallByIndexMalformedArgumentsTakeARoleCallAndNoMCPCall(t *testing.T) {
	inner := []string{`null`, `[]`, `"s"`, `7`, `{"q":"a","q":"b"}`, `{"q":"a","n":{"x":1,"x":2}}`}
	cap := fmt.Sprintf("max_calls_per_turn = %d\n", len(inner)+1)
	tune := func(r string) string {
		r = strings.Replace(r, "max_calls = 4", "max_calls = 1", 1)
		return strings.Replace(r, "[tools]\n", "[tools]\n"+cap, 1)
	}
	var byIndex, direct []string
	for _, in := range inner {
		byIndex = append(byIndex, byIndexSpec(in))
		direct = append(direct, directSpec(in))
	}
	byIndex = append(byIndex, byIndexSpec(`{"q":"ok"}`), byIndexSpec(`{"q":"ok"}`))
	direct = append(direct, directSpec(`{"q":"ok"}`), directSpec(`{"q":"ok"}`))
	got := runInnerCalls(t, tune(mcpIndexRoster), []fake.Step{allowReply()}, byIndex...)
	want := runInnerCalls(t, tune(directRoster), []fake.Step{allowReply()}, direct...)
	exp := []string{"mcp_arguments_malformed", "mcp_arguments_malformed", "mcp_arguments_malformed",
		"mcp_arguments_malformed", "mcp_arguments_malformed", "mcp_arguments_malformed", "", "call_limit"}
	wantCodes(t, got.calls, exp...)
	wantCodes(t, want.calls, exp...)
	for _, r := range []innerRun{got, want} {
		if r.seam.sent() != 1 || len(mcpCallsOf(t, r.h, r.turn)) != 1 {
			t.Fatalf("sent %d, journaled %d: a refusal took an MCP call", r.seam.sent(), len(mcpCallsOf(t, r.h, r.turn)))
		}
		// The live counters, read as the author's answer is requested, after
		// the step: the valid call alone took the one MCP call; the six
		// refusals and the valid call took the role's seven, and the call at
		// the bound none.
		if r.mcpUsed != 1 {
			t.Fatalf("live MCP count %d, want 1", r.mcpUsed)
		}
		if n := r.roleCalls(t); n != len(inner)+1 {
			t.Fatalf("%d role calls, want %d", n, len(inner)+1)
		}
	}
	// As the model received them: the six refusals, the sent call's result
	// and the call-limit refusal, each the journaled call's and the direct
	// run's, id, status, code and body alike.
	wantDeliveredAsDirect(t, got, want)
}

// A block may cite the result of the reviewer's own call by index, as it may
// cite a direct call's: the author's revision request then carries it.
func TestMCPCallByIndexReviewerResultReachesTheAuthorWhenCited(t *testing.T) {
	var h *enginetest.Harness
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
			"author": {enginetest.Reply(authorText), allowReply(), enginetest.Reply(revisedText)},
			"reviewer": {
				toolStepWith(call("r1", "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"a"}}`)),
				cite,
				v2Verdict("1", "approve", "", "b1 withdrawn"),
			},
		},
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "cited-by-index-result"}}
		},
	}
	h, _ = c.start(t)
	turn := submitIndexed(t, h, "mcprevise")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	reqs := requestsOf(h, "author")
	if len(reqs) < 2 {
		t.Fatalf("%d author requests, want a revision", len(reqs))
	}
	if text := requestText(reqs[len(reqs)-1]); !strings.Contains(text, "cited-by-index-result") {
		t.Fatalf("the cited result did not reach the author's revision request:\n%s", text)
	}
	// The cited result reaches the author; fanout's line, the reviewer's
	// alone, and fanout's pinned definition do not.
	wantNoCrossEgress(t, h, map[string][]string{"reviewer>author": {"docs/fanout read: deep"}, "author>reviewer": nil})
}
