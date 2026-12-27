package engine_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/candidate"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// directReviewRoster is mcpIndexRoster with nothing deferred in any preset.
var directReviewRoster = strings.ReplaceAll(mcpIndexRoster, "mcp_deferred = [\"docs\"]\n", "")

// reviewedCall is an author call, by index or direct, under the review preset
// and what the reviewer and the candidate got of it.
type reviewedCall struct {
	h      *enginetest.Harness
	turn   string
	call   journal.ToolCall
	packet string
	ids    []string
}

func reviewOneCall(t *testing.T, roster, spec string, allowed bool) reviewedCall {
	t.Helper()
	name, args, _ := strings.Cut(spec, "|")
	steps := []fake.Step{toolStepWith(call("c1", name, args))}
	if allowed {
		steps = append(steps, allowReply())
	}
	c := mcpCallHarness{
		roster: roster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author":   append(steps, enginetest.Reply(authorText)),
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	r := finishReviewedCall(t, h, submitIndexed(t, h, "mcpreview"))
	r.checkDispatchedAndFrozen(t)
	return r
}

// dispatched is the AUTHOR EVIDENCE block of the request the reviewer was sent.
func (r reviewedCall) dispatched(t *testing.T) string {
	t.Helper()
	reqs := requestsOf(r.h, "reviewer")
	if len(reqs) == 0 {
		t.Fatal("the reviewer was not called")
	}
	return fenced(t, messagesText(reqs[len(reqs)-1]), "AUTHOR EVIDENCE")
}

// checkDispatchedAndFrozen holds the evidence the reviewer's request carries
// to the one rebuilt from the journal, and the recorded candidate hash to the
// hash of an identity binding this call's id and recorded result.
func (r reviewedCall) checkDispatchedAndFrozen(t *testing.T) {
	t.Helper()
	if got := r.dispatched(t); got != strings.TrimSuffix(r.packet, "\n") {
		t.Fatalf("the reviewer was sent\n%q\nthe journal rebuilds\n%q", got, r.packet)
	}
	var changesHash string
	switch cs, err := r.h.Store.ChangeSetForTurn(r.turn); {
	case err == nil:
		changesHash = cs.ChangesHash
	case !errors.Is(err, journal.ErrNoChangeSet):
		t.Fatal(err)
	}
	turn, err := r.h.Store.GetTurn(r.turn)
	if err != nil {
		t.Fatal(err)
	}
	id := candidate.Identity{
		ManifestHash: *r.h.Engine.Hello().ManifestHash,
		TurnID:       r.turn,
		Content:      []byte(authorText),
		Evidence:     []candidate.EvidencePair{{CallID: r.call.ID, ResultSHA256: r.call.Result.ResultSHA256}},
		ChangesHash:  changesHash,
	}
	if turn.ContextHash != nil {
		id.ContextHash = *turn.ContextHash
	}
	recorded := frozenHash(t, r.h, r.turn)
	for _, c := range r.h.Adapters["author"].Calls() {
		id.AuthorAttemptID = c.Request.Envelope.AttemptID
		if got, err := candidate.Hash(id); err != nil {
			t.Fatal(err)
		} else if got == recorded {
			return
		}
	}
	t.Fatal("the frozen candidate hash does not bind the call's id and recorded result")
}

func finishReviewedCall(t *testing.T, h *enginetest.Harness, turn string) reviewedCall {
	t.Helper()
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	return readReviewedCall(t, h, turn)
}

func readReviewedCall(t *testing.T, h *enginetest.Harness, turn string) reviewedCall {
	t.Helper()
	ids, err := engine.FrozenEvidenceCallIDsForTest(h.Store, turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	packet, err := engine.PacketEvidenceForTest(h.Store, turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	calls := toolCalls(t, h, turn)
	if len(calls) != 1 {
		t.Fatalf("calls %+v", calls)
	}
	return reviewedCall{h: h, turn: turn, call: calls[0], packet: packet, ids: ids}
}

func (r reviewedCall) normalized() string { return strings.ReplaceAll(r.packet, r.call.ID, "ID") }

// A call by index is evidence as the call of its tool: the author evidence a
// reviewer receives and the results the candidate binds are byte for byte
// those of the direct call, once generated ids are set aside.
func TestMCPCallByIndexIsAuthorEvidenceAsTheDirectCall(t *testing.T) {
	const inner = `{ "q" : "x" }`
	got := reviewOneCall(t, mcpIndexRoster, byIndexSpec(inner), true)
	want := reviewOneCall(t, directReviewRoster, directSpec(inner), true)
	if got.normalized() != want.normalized() {
		t.Fatalf("author evidence\nby index %q\ndirect   %q", got.normalized(), want.normalized())
	}
	if !strings.Contains(got.packet, "mcp_0_alpha") || !strings.Contains(got.packet, "arguments:\n"+inner) || strings.Contains(got.packet, "mcp_call") {
		t.Fatalf("author evidence of a call by index: %q", got.packet)
	}
	for _, r := range []reviewedCall{got, want} {
		if len(r.ids) != 1 || r.ids[0] != r.call.ID {
			t.Fatalf("bound results %v, want the call %s", r.ids, r.call.ID)
		}
	}
}

// The schema error of an author's call by index reaches the reviewer as
// evidence, bound by the candidate, as the direct call's diagnostic with the
// one sentence about mcp_describe and no definition.
func TestMCPCallByIndexSchemaErrorIsEvidenceWithoutADefinition(t *testing.T) {
	got := reviewOneCall(t, mcpIndexRoster, byIndexSpec(`{"q":1}`), false)
	want := reviewOneCall(t, directReviewRoster, directSpec(`{"q":1}`), false)
	diag := mcpResultText(t, want.h, want.call)
	sentence := mcpResultText(t, got.h, got.call)
	if sentence != diag+" The tool mcp_describe returns the definition of the tool." {
		t.Fatalf("result %q, direct %q", sentence, diag)
	}
	if !strings.Contains(got.packet, sentence) || strings.Contains(want.packet, "mcp_describe") {
		t.Fatalf("evidence by index %q, direct %q", got.packet, want.packet)
	}
	for _, leak := range []string{"searches", "inputSchema", `"type"`} {
		if strings.Contains(got.packet, leak) {
			t.Fatalf("author evidence carries %q: %q", leak, got.packet)
		}
	}
	if len(got.ids) != 1 || got.ids[0] != got.call.ID {
		t.Fatalf("bound results %v, want the call %s", got.ids, got.call.ID)
	}
}

// The reviewers' evidence and the candidate's bound results are rebuilt from
// the journal after a restart and show a call by index as the call of the
// underlying tool.
func TestMCPCallByIndexEvidenceIsRebuiltAfterARestart(t *testing.T) {
	const inner = `{"q":"x"}`
	before := reviewOneCall(t, mcpIndexRoster, byIndexSpec(inner), true)
	c := mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"}, prev: before.h}
	h, _ := c.start(t)
	after := readReviewedCall(t, h, before.turn)
	if after.packet != before.packet {
		t.Fatalf("evidence after the restart\n%q\nbefore\n%q", after.packet, before.packet)
	}
	if !strings.Contains(after.packet, "mcp_0_alpha") || !strings.Contains(after.packet, "arguments:\n"+inner) || strings.Contains(after.packet, "mcp_call") {
		t.Fatalf("rebuilt evidence: %q", after.packet)
	}
	if len(after.ids) != 1 || after.ids[0] != before.call.ID {
		t.Fatalf("bound results %v, want the call %s", after.ids, before.call.ID)
	}
}

// Every refusal before the allowance takes one of the role's calls and none
// of mcp.max_calls, by index as directly, the validation bound included.
func TestMCPCallByIndexRefusalsTakeARoleCallAndNoMCPCall(t *testing.T) {
	nums := make([]string, 300)
	for i := range nums {
		nums[i] = "1"
	}
	roster := strings.Replace(mcpIndexRoster, "max_argument_bytes = 64", "max_argument_bytes = 16384\nmax_string_bytes = 10", 1)
	roster = strings.Replace(roster, "max_calls = 4", "max_calls = 1", 1)
	roster = strings.Replace(roster, "[tools]\n", "[tools]\nmax_calls_per_turn = 6\n", 1)
	droster := strings.Replace(directReviewRoster, "max_argument_bytes = 64", "max_argument_bytes = 16384\nmax_string_bytes = 10", 1)
	droster = strings.Replace(droster, "max_calls = 4", "max_calls = 1", 1)
	droster = strings.Replace(droster, "[tools]\n", "[tools]\nmax_calls_per_turn = 6\n", 1)
	big := `{"v":[` + strings.Join(nums, ",") + `]}`
	by := func(tool, in string) string {
		return `mcp_call|{"server":"docs","tool":"` + tool + `","arguments":` + in + `}`
	}
	run := func(roster string, specs ...string) innerRun {
		return runInnerCalls(t, roster, []fake.Step{allowReply()}, specs...)
	}
	got := run(roster, by("alpha", `null`), by("alpha", `{"q":1}`), by("alpha", `{"q":"`+strings.Repeat("x", 17000)+`"}`),
		by("fanout", big), by("alpha", `{"q":"ok"}`), by("alpha", `{"q":"ok"}`), by("alpha", `{"q":"ok"}`))
	want := run(droster, `mcp_0_alpha|null`, `mcp_0_alpha|{"q":1}`, `mcp_0_alpha|{"q":"`+strings.Repeat("x", 17000)+`"}`,
		`mcp_1_fanout|`+big, `mcp_0_alpha|{"q":"ok"}`, `mcp_0_alpha|{"q":"ok"}`, `mcp_0_alpha|{"q":"ok"}`)
	if g, w := codes(got.calls), codes(want.calls); strings.Join(g, ",") != strings.Join(w, ",") {
		t.Fatalf("codes by index %v, direct %v", g, w)
	}
	// Four refusals took four role calls and no MCP call; the fifth call is the
	// only MCP call, the sixth finds the allowance used and the seventh the
	// role's calls.
	wantCodes(t, got.calls, "mcp_arguments_malformed", "mcp_arguments_invalid", "mcp_arguments_too_large",
		"mcp_validation_bound", "", "mcp_call_limit", "call_limit")
	if got.seam.sent() != 1 || want.seam.sent() != 1 {
		t.Fatalf("sent %d, %d", got.seam.sent(), want.seam.sent())
	}
	if n := len(mcpCallsOf(t, got.h, got.turn)); n != len(mcpCallsOf(t, want.h, want.turn)) {
		t.Fatalf("mcp calls %d by index, %d direct", n, len(mcpCallsOf(t, want.h, want.turn)))
	}
	if got.mcpUsed != 1 || want.mcpUsed != 1 {
		t.Fatalf("live MCP count %d by index, %d direct, want 1", got.mcpUsed, want.mcpUsed)
	}
	if g, w := got.roleCalls(t), want.roleCalls(t); g != 6 || w != 6 {
		t.Fatalf("role calls %d by index, %d direct, want 6", g, w)
	}
	// As the model received them: the seven results, each the journaled
	// call's and the direct run's, the schema refusal with the one sentence
	// added.
	wantDeliveredAsDirect(t, got, want, 1)
}
