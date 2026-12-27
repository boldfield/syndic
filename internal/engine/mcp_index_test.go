package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the set of a request, the index and the two built-in tools in
// requests (v13 delta, sections 2 to 4).

const mcpIndexRoster = `
[mcp]
max_argument_bytes = 64
max_calls = 4
max_reviewer_calls = 1

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "read"
fanout = "read"
loose = "read"

[mcp.wiki]
transport = "http"
url = "https://wiki.example.com/mcp"
timeout_s = 1
[mcp.wiki.tools]
alpha = "read"

[presets.mcpsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs", "mcp:wiki"]
mcp_deferred = ["docs"]

[presets.mcpplain]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs", "mcp:wiki"]

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs/alpha"]
reviewer_tools = ["mcp:docs", "mcp:wiki"]
mcp_deferred = ["docs"]

[tools]
max_result_bytes = 1000
`

var mcpIndexBlock = regexp.MustCompile(`(?s)===== ([0-9a-f]{32}) BEGIN MCP TOOL INDEX =====\n(.*?)\n===== ([0-9a-f]{32}) END MCP TOOL INDEX =====`)

// indexOf returns the index message of a request, the delimiter and the lines
// it carries, and whether it has one. The message is user-role, and no
// system-role message holds the label; when the request carries the index,
// its lines are in the fenced block alone: no message of any role (the index
// message outside its block included) and no tool definition holds one of
// the actual lines, or a bare line in the index's form.
func indexOf(t *testing.T, req transport.CompleteRequest) (msg transport.Message, delimiter string, lines []string, ok bool) {
	t.Helper()
	at := -1
	for i, m := range req.Messages {
		sub := mcpIndexBlock.FindStringSubmatch(m.Content)
		if sub == nil {
			continue
		}
		if ok {
			t.Fatalf("two index messages in one request")
		}
		if m.Role != "user" {
			t.Fatalf("index message %d has role %q", i, m.Role)
		}
		if sub[1] != sub[3] {
			t.Fatalf("delimiters differ: %q, %q", sub[1], sub[3])
		}
		msg, delimiter, lines, ok, at = m, sub[1], strings.Split(sub[2], "\n"), true, i
	}
	for i, m := range req.Messages {
		if m.Role == "system" && strings.Contains(m.Content, "MCP TOOL INDEX") {
			t.Fatalf("a system-role message holds the index: %q", m.Content)
		}
		if !ok {
			continue
		}
		content := m.Content
		if i == at {
			content = mcpIndexBlock.ReplaceAllLiteralString(content, "")
		}
		wantNoIndexLinesIn(t, fmt.Sprintf("%s message %d, outside the index's block,", m.Role, i), content, lines)
	}
	if ok {
		wantNoIndexLinesIn(t, "the tool definitions", toolsJSON(t, req), lines)
	}
	return
}

// wantNoIndexLinesIn fails if text holds one of lines, the actual index lines
// of the fixture, anywhere in it, or a bare line in the index's form.
func wantNoIndexLinesIn(t *testing.T, what, text string, lines []string) {
	t.Helper()
	for _, line := range lines {
		if line != "" && strings.Contains(text, line) {
			t.Fatalf("%s carries the index line %q:\n%s", what, line, text)
		}
	}
	if m := mcpIndexLine.FindString(text); m != "" {
		t.Fatalf("%s carries the index line %q:\n%s", what, m, text)
	}
}

// toolsJSON is the request's complete tool definitions as JSON: name,
// description and parameters alike.
func toolsJSON(t *testing.T, req transport.CompleteRequest) string {
	t.Helper()
	b, err := json.Marshal(req.Tools)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func submitIndexed(t *testing.T, h *enginetest.Harness, preset string) string {
	t.Helper()
	reply, err := h.Engine.Submit(toolReq("s1", preset, workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	return reply.TurnID
}

func indexToolNames(req transport.CompleteRequest) []string {
	var out []string
	for _, d := range req.Tools {
		out = append(out, d.Function.Name)
	}
	return out
}

// With one server deferred and one not, the request carries provider tools for
// the second only, under the names they have with nothing deferred, the two
// built-in tools, and the index as a user-role block of its own, first among
// the engine-written user content. Its lines are the same in every request of
// the turn and the delimiter is each attempt's. A resolved mcp_describe is answered and a
// resolved mcp_call of a read tool is the call of that tool, which the referee decides.
func TestMCPIndexRequestCarriesIndexAndBuiltInTools(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{"author": {
			toolStepWith(call("c1", "mcp_describe", `{"server":"docs","tool":"alpha"}`), call("c2", "mcp_0_alpha", `{"q":"x"}`)),
			toolStepWith(call("c3", "mcp_call", `{"server":"docs","tool":"alpha","arguments":{"q":"x"}}`)),
			allowReply(),
			enginetest.Reply(authorText),
		}},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpsolo")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")

	reqs := requestsOf(h, "author")
	if len(reqs) != 4 {
		t.Fatalf("%d author requests, want 4", len(reqs))
	}
	// The third is the referee's decision on the call by index, which carries
	// neither the index nor tools.
	reqs = append(reqs[:2:2], reqs[3])
	// docs (alpha, fanout) are mapped at 0 and 1, wiki's alpha at 2 whatever is
	// deferred.
	want := []string{"mcp_2_alpha", tools.NameMCPDescribe, tools.NameMCPCall}
	var firstLines []string
	var delimiters []string
	for i, req := range reqs {
		if got := indexToolNames(req); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("request %d tools %v, want %v", i, got, want)
		}
		msg, delim, lines, ok := indexOf(t, req)
		if !ok {
			t.Fatalf("request %d has no index", i)
		}
		// First among the engine-written user content: the message after the
		// system messages.
		first := 0
		for req.Messages[first].Role == "system" {
			first++
		}
		if req.Messages[first].Content != msg.Content {
			t.Fatalf("request %d: the index is not the first user-role message", i)
		}
		if strings.Contains(msg.Content, "mcp_0_alpha") {
			t.Fatalf("the derived name is advertised in the index")
		}
		if !strings.Contains(msg.Content, "untrusted") || !strings.Contains(msg.Content, tools.NameMCPDescribe) || !strings.Contains(msg.Content, tools.NameMCPCall) {
			t.Fatalf("the engine-written line does not label the index or name the tools: %q", msg.Content)
		}
		if i == 0 {
			firstLines = lines
		} else if strings.Join(lines, "\n") != strings.Join(firstLines, "\n") {
			t.Fatalf("request %d lines %q differ from the first request's %q", i, lines, firstLines)
		}
		delimiters = append(delimiters, delim)
	}
	// The unsupported-schema tool has no line; the others are sorted.
	if strings.Join(firstLines, "\n") != "docs/alpha read: searches\ndocs/fanout read: deep" {
		t.Fatalf("index lines %q", firstLines)
	}
	if delimiters[0] == delimiters[1] || delimiters[1] == delimiters[2] {
		t.Fatalf("delimiters %v repeat between attempts", delimiters)
	}
	// The wiki tool is a provider tool with its full definition.
	if d := reqs[0].Tools[0].Function.Description; !strings.Contains(d, "MCP tool alpha of server wiki.") {
		t.Fatalf("provider definition %q", d)
	}

	calls := toolCalls(t, h, turn)
	if len(calls) != 3 {
		t.Fatalf("%d calls", len(calls))
	}
	if calls[0].Result == nil || calls[0].Result.Status != "executed" || calls[0].Result.ErrorCode != "" {
		t.Fatalf("mcp_describe result %+v", calls[0].Result)
	}
	// A deferred tool's derived name is not among the request's tools.
	if calls[1].Result == nil || calls[1].Result.ErrorCode != "not_offered" {
		t.Fatalf("derived-name call result %+v, want not_offered", calls[1].Result)
	}
	if calls[2].Result == nil || calls[2].Result.Status != "executed" || calls[2].Result.ErrorCode != "" {
		t.Fatalf("mcp_call result %+v", calls[2].Result)
	}
	// As the model received them: the last request carries the three
	// results, each the journaled call's under its own call's id, with the
	// call's name, status, code and body.
	wantDeliveredAsJournaled(t, h, "the author's last request", reqs[2], calls)
}

// A set that holds no deferred tool carries neither the index nor the two
// tools, and a preset that defers nothing builds its requests as before.
func TestMCPIndexAbsentWithoutADeferredTool(t *testing.T) {
	c := mcpCallHarness{
		roster:  mcpIndexRoster,
		pin:     []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{"author": {enginetest.Reply(authorText)}},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpplain")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	req := requestsOf(h, "author")[0]
	// Neither the index, as its block, its label or any of the lines docs's
	// tools would have, in any message of any role or in the tool
	// definitions, nor either built-in tool.
	wantNeither(t, "the request of a preset deferring nothing", req, mcpIndexRosterLines)
	if got := strings.Join(indexToolNames(req), ","); got != "mcp_0_alpha,mcp_1_fanout,mcp_2_alpha" {
		t.Fatalf("tools %s", got)
	}
}

// The request after the call bound is reached is the tool-limit request: it
// carries no tool definitions, so neither built-in tool, and no index, as its
// fenced block or as a bare line anywhere in its messages.
func TestMCPIndexToolLimitRequestCarriesNeither(t *testing.T) {
	c := mcpCallHarness{
		roster: strings.Replace(mcpIndexRoster, "[tools]\n", "[tools]\nmax_calls_per_turn = 1\n", 1),
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{"author": {
			toolStepWith(call("c1", "mcp_describe", `{"server":"docs","tool":"alpha"}`)),
			enginetest.Reply(authorText),
		}},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpsolo")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	_, _, lines, ok := indexOf(t, reqs[0])
	if !ok {
		t.Fatal("the first request has no index")
	}
	wantNeither(t, "the tool-limit request", reqs[1], lines)
	if len(reqs[1].Tools) != 0 {
		t.Fatalf("the tool-limit request carries %v", indexToolNames(reqs[1]))
	}
	if !strings.Contains(requestText(reqs[1]), "No further tool calls are available") {
		t.Fatalf("not a tool-limit request: %q", requestText(reqs[1]))
	}
}

// A credential value in a description is scrubbed from the index.
func TestMCPIndexScrubsDescriptions(t *testing.T) {
	scrub := mcp.NewScrubList()
	scrub.Add("search")
	c := mcpCallHarness{
		roster:  mcpIndexRoster,
		pin:     []string{"docs", "wiki"},
		scrub:   scrub,
		scripts: map[string][]fake.Step{"author": {enginetest.Reply(authorText)}},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpsolo")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	msg, _, lines, ok := indexOf(t, requestsOf(h, "author")[0])
	if !ok {
		t.Fatal("no index")
	}
	if strings.Contains(msg.Content, "search") {
		t.Fatalf("the credential value is in the index: %q", lines)
	}
	// The lines as sent, whole: the value replaced by the marker in alpha's
	// summary, fanout's unchanged.
	if want := "docs/alpha read: " + transport.ScrubMarker + "es\ndocs/fanout read: deep"; strings.Join(lines, "\n") != want {
		t.Fatalf("index lines %q, want %q", lines, want)
	}
}

// A reviewer holds the deferred read tools in reviewer_tools, the author a
// different set: each request's index has the lines of its own set.
func TestMCPIndexLinesAreThoseOfTheRequestsSet(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText)},
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	_, _, lines, ok := indexOf(t, requestsOf(h, "author")[0])
	if !ok || strings.Join(lines, "\n") != "docs/alpha read: searches" {
		t.Fatalf("author index %q (%v)", lines, ok)
	}
	rreq := requestsOf(h, "reviewer")[0]
	_, _, lines, ok = indexOf(t, rreq)
	if !ok || strings.Join(lines, "\n") != "docs/alpha read: searches\ndocs/fanout read: deep" {
		t.Fatalf("reviewer index %q (%v)", lines, ok)
	}
	if got := strings.Join(indexToolNames(rreq), ","); got != "mcp_2_alpha,"+tools.NameMCPDescribe+","+tools.NameMCPCall {
		t.Fatalf("reviewer tools %s", got)
	}
	// Between the sets: fanout's line is the reviewer's alone, and neither it
	// nor fanout's pinned definition is anywhere in the author's request; the
	// author's one line is also the reviewer's.
	wantNoCrossEgress(t, h, map[string][]string{"reviewer>author": {"docs/fanout read: deep"}, "author>reviewer": nil})
}

// deferredDeliberateRoster is a deliberate preset whose integrator holds a
// deferred read tool in reviewer_tools and a deferred effect tool in tools.
const deferredDeliberateRoster = `
[mcp]
max_argument_bytes = 64
max_calls = 20
max_effects = 4
max_reviewer_calls = 1

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "effect"
fanout = "read"

[presets.dmcp]
mode = "deliberate"
proposers = ["author", "reviewer"]
integrator = "author"
tools = ["mcp:docs"]
reviewer_tools = ["mcp:docs/fanout"]
mcp_deferred = ["docs"]

[tools]
max_result_bytes = 1000
`

// In a deliberate preset the integrator's indexes while proposing and
// critiquing have no line for the effect; the integration request's has it,
// and offers unstage_effect although every effect tool is deferred.
func TestMCPIndexByPhaseInDeliberatePreset(t *testing.T) {
	c := mcpCallHarness{
		roster: deferredDeliberateRoster,
		scripts: map[string][]fake.Step{
			"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		},
	}
	h, _ := c.start(t)
	name := "dmcp"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	areqs := requestsOf(h, "author")
	if len(areqs) != 3 {
		t.Fatalf("%d author requests", len(areqs))
	}
	readOnly := "docs/fanout read: deep"
	both := "docs/alpha effect: searches\ndocs/fanout read: deep"
	for i, want := range []string{readOnly, readOnly, both} {
		_, _, lines, ok := indexOf(t, areqs[i])
		if !ok || strings.Join(lines, "\n") != want {
			t.Fatalf("author request %d (%s) index %q, want %q", i, areqs[i].Envelope.Phase, lines, want)
		}
		if got := hasTool(areqs[i], tools.NameUnstageEffect); got != (i == 2) {
			t.Fatalf("author request %d: unstage_effect offered = %v", i, got)
		}
	}
	for i, req := range requestsOf(h, "reviewer") {
		_, _, lines, ok := indexOf(t, req)
		if !ok || strings.Join(lines, "\n") != readOnly {
			t.Fatalf("reviewer request %d index %q", i, lines)
		}
		if hasTool(req, tools.NameUnstageEffect) {
			t.Fatalf("reviewer request %d offers unstage_effect", i)
		}
	}
	// The effect's line is the integrator's alone: across the other
	// proposer's proposal, critique and review, neither it nor alpha's
	// pinned definition appears anywhere.
	wantNoCrossEgress(t, h, map[string][]string{"author>reviewer": {"docs/alpha effect: searches"}, "reviewer>author": nil})
}

// bigRoster is a preset granting ninety tools of 1,000-byte definitions: each
// listed tool's canonical definition, name, description and schema together,
// is exactly bigDefinitionBytes, which bigHarnessWith asserts of every pin.
// bigRosterWith adds unlisted tools: pinned and granted, but of a schema the
// turn's listing does not offer, so no request holds them.
func bigRosterWith(deferred bool, unlisted int) (roster string, raws []string) {
	const n = 90
	var toolList strings.Builder
	for i := range n {
		name := "t" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		raws = append(raws, mcpToolJSON(name, strings.Repeat("d", bigDescriptionBytes)))
		toolList.WriteString(name + " = \"read\"\n")
	}
	for i := range unlisted {
		name := "u" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		raws = append(raws, strings.Replace(mcpLooseJSON, `"loose"`, `"`+name+`"`, 1))
		toolList.WriteString(name + " = \"read\"\n")
	}
	roster = `
[mcp]
max_argument_bytes = 64
max_calls = 4

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
` + toolList.String() + `
[presets.big]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs"]
`
	if deferred {
		roster += "mcp_deferred = [\"docs\"]\n"
	}
	return roster + "\n[tools]\nmax_result_bytes = 1000\n", raws
}

func bigHarness(t *testing.T, deferred bool, bound int) *enginetest.Harness {
	t.Helper()
	return bigHarnessWith(t, deferred, 0, bound)
}

// bigDefinitionBytes is the size of each listed tool's canonical definition
// in the big preset, as section 10's Size line states it; bigDescriptionBytes
// is the description length that gives it, the three-byte name and the
// schema making up the rest.
const bigDefinitionBytes, bigDescriptionBytes = 1000, 883

func bigHarnessWith(t *testing.T, deferred bool, unlisted, bound int) *enginetest.Harness {
	t.Helper()
	roster, raws := bigRosterWith(deferred, unlisted)
	// Every one of the ninety listed tools' pinned definitions is exactly
	// 1,000 canonical bytes; the fixture is of the Size line's.
	for i, raw := range raws[:90] {
		if n := len(mcpDef(t, raw).Bytes); n != bigDefinitionBytes {
			t.Fatalf("listed tool %d's canonical definition is %d bytes, want %d", i, n, bigDefinitionBytes)
		}
	}
	h := enginetest.New(t, refereeRoster(roster),
		map[string][]fake.Step{"author": {enginetest.Reply(authorText)}},
		append(refereeOpts(), enginetest.WithContextBound("author", bound),
			enginetest.WithMCP(engine.MCPOptions{List: mcpFakeList(client2026, raws...)}), enginetest.NoStart())...)
	mcpPinFile(t, h.RosterPath, raws...)
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return h
}

// The rendered request of a set of ninety deferred tools is smaller than the
// same set's with nothing deferred by at least the definitions' bytes less the
// index's and the two built-in definitions'.
func TestMCPIndexRenderedRequestIsSmaller(t *testing.T) {
	size := func(deferred bool) (total, defs int, req transport.CompleteRequest) {
		h := bigHarness(t, deferred, 200000)
		turn := submitIndexed(t, h, "big")
		wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
		req = requestsOf(h, "author")[0]
		m, _ := json.Marshal(req.Messages)
		d, _ := json.Marshal(req.Tools)
		return len(m) + len(d), len(d), req
	}
	plain, plainDefs, _ := size(false)
	deferred, _, dreq := size(true)
	msg, _, lines, ok := indexOf(t, dreq)
	if !ok || len(lines) != 90 {
		t.Fatalf("index has %d lines (%v), want 90", len(lines), ok)
	}
	builtin, _ := json.Marshal(tools.DeferredDefinitions())
	idx, _ := json.Marshal(msg)
	// One more element in the messages array, one separator.
	saved := plainDefs - len(idx) - len(builtin) - 1
	if saved <= 0 {
		t.Fatalf("no saving to assert: %d", saved)
	}
	if plain-deferred < saved {
		t.Fatalf("deferred request is %d bytes smaller, want at least %d", plain-deferred, saved)
	}
}

// Admission and the projection meter what is rendered: a bound the full
// definitions exceed admits the index, and a bound the index itself exceeds
// refuses the submission, with no line dropped and nothing dispatched.
func TestMCPIndexAdmissionAndProjection(t *testing.T) {
	const middle, tiny = 40000, 5000
	plain := bigHarness(t, false, middle)
	wantEnd(t, plain, submitIndexed(t, plain, "big"), engine.StateIncomplete, "budget:context:author")
	h := bigHarness(t, true, middle)
	turn := submitIndexed(t, h, "big")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	// Admitted whole: the dispatched request's index has every line.
	if _, _, lines, ok := indexOf(t, requestsOf(h, "author")[0]); !ok || len(lines) != 90 {
		t.Fatalf("the admitted request's index has %d lines (%v), want 90: no line is dropped to fit", len(lines), ok)
	}

	small := bigHarness(t, true, tiny)
	if _, err := small.Engine.Submit(toolReq("s1", "big", workspaceDir(t))); err == nil {
		t.Fatal("an index over the bound was admitted")
	}
	if n := len(requestsOf(small, "author")); n != 0 {
		t.Fatalf("%d requests dispatched", n)
	}
}

// A repair request carries neither the index, as its fenced block or as a
// bare line anywhere in its messages, nor the two tools, though the request
// it repairs carried both: the repair of a first-round verdict, and the
// repair of a revision-round verdict, which is built from the revision's
// review input.
func TestMCPIndexRepairRequestCarriesNeither(t *testing.T) {
	t.Run("first round", func(t *testing.T) {
		c := mcpCallHarness{
			roster: mcpIndexRoster,
			pin:    []string{"docs", "wiki"},
			scripts: map[string][]fake.Step{
				"author":   {enginetest.Reply(authorText)},
				"reviewer": {enginetest.Reply("not a verdict"), approveStep()},
			},
		}
		h, _ := c.start(t)
		turn := submitIndexed(t, h, "mcpreview")
		wantEnd(t, h, turn, engine.StateApproved, "all_approved")
		reqs := requestsOf(h, "reviewer")
		if len(reqs) != 2 {
			t.Fatalf("%d reviewer requests, want the review and its repair", len(reqs))
		}
		_, _, lines, ok := indexOf(t, reqs[0])
		if !ok || !hasTool(reqs[0], tools.NameMCPCall) {
			t.Fatal("the review carries no index")
		}
		wantNeither(t, "the repair", reqs[1], lines)
		if len(reqs[1].Tools) != 0 {
			t.Fatalf("the repair carries tools: %v", indexToolNames(reqs[1]))
		}
		// The review and its repair carry nothing of the author's that the
		// reviewer's index lacks (nothing: the author's line is the
		// reviewer's too), and the author's request nothing of fanout.
		wantNoCrossEgress(t, h, map[string][]string{"reviewer>author": {"docs/fanout read: deep"}, "author>reviewer": nil})
	})
	t.Run("revision round", func(t *testing.T) {
		c := mcpCallHarness{
			roster: mcpReviseRoster,
			pin:    []string{"docs", "wiki"},
			scripts: map[string][]fake.Step{
				"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText + " revised")},
				"reviewer": {blockStep("b1"), enginetest.Reply("not a verdict"), v2Verdict("1", "approve", "", "b1 withdrawn")},
			},
		}
		h, _ := c.start(t)
		turn := submitIndexed(t, h, "mcprevise")
		wantEnd(t, h, turn, engine.StateApproved, "all_approved")
		reqs := requestsOf(h, "reviewer")
		if len(reqs) != 3 {
			t.Fatalf("%d reviewer requests, want the review, the revision's review and its repair", len(reqs))
		}
		var lines []string
		for i, req := range reqs[:2] {
			var ok bool
			if _, _, lines, ok = indexOf(t, req); !ok || !hasTool(req, tools.NameMCPCall) {
				t.Fatalf("reviewer request %d carries no index", i)
			}
		}
		wantNeither(t, "the revision round's repair", reqs[2], lines)
		if len(reqs[2].Tools) != 0 {
			t.Fatalf("the revision round's repair carries tools: %v", indexToolNames(reqs[2]))
		}
		// Across both rounds, the revision request and the repair: fanout's
		// line and pinned definition, the reviewer's alone, reach no author
		// request.
		wantNoCrossEgress(t, h, map[string][]string{"reviewer>author": {"docs/fanout read: deep"}, "author>reviewer": nil})
	})
}

// mcpDirectOnlyRoster adds, to the index roster, a preset that defers docs but
// grants the reviewer only the wiki server: its set holds no deferred tool.
const mcpDirectOnlyRoster = mcpIndexRoster + `
[presets.mcpdirect]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs", "mcp:wiki"]
reviewer_tools = ["mcp:wiki"]
mcp_deferred = ["docs"]
`

// mcpIndexLine is the form of one line of the index, `<server>/<tool>
// <class>: <summary>`, at the start of a line: a bare line, outside the
// index's fence, is a leak as much as the block is.
var mcpIndexLine = regexp.MustCompile(`(?m)^[a-z]+/[a-z]+ (?:read|effect): `)

// mcpIndexRosterLines are the lines docs's deferred tools have in the index
// under mcpIndexRoster: what a request of a set that defers nothing, or of a
// roster that defers nothing, would carry if it leaked the index.
var mcpIndexRosterLines = []string{"docs/alpha read: searches", "docs/fanout read: deep"}

// wantNeither fails if the request carries the index, as its fenced block,
// its label, one of lines (the actual index lines of the fixture: those of
// the request that carries the index, or those the roster would give) or a
// bare line in the index's form, in any message of any role or in its tool
// definitions, or either built-in tool. lines must be given.
func wantNeither(t *testing.T, what string, req transport.CompleteRequest, lines []string) {
	t.Helper()
	if len(lines) == 0 {
		t.Fatalf("no index lines to check %s against", what)
	}
	text := requestText(req)
	if _, _, _, ok := indexOf(t, req); ok || strings.Contains(text, "MCP TOOL INDEX") {
		t.Fatalf("%s carries the index", what)
	}
	for i, m := range req.Messages {
		wantNoIndexLinesIn(t, fmt.Sprintf("%s, %s message %d,", what, m.Role, i), m.Content, lines)
	}
	wantNoIndexLinesIn(t, what+", the tool definitions,", toolsJSON(t, req), lines)
	if hasTool(req, tools.NameMCPDescribe) || hasTool(req, tools.NameMCPCall) {
		t.Fatalf("%s carries a built-in tool: %v", what, indexToolNames(req))
	}
}

// wantMessages fails unless the request's messages are exactly want, role and
// content alike, in order.
func wantMessages(t *testing.T, what string, req transport.CompleteRequest, want []transport.Message) {
	t.Helper()
	if len(req.Messages) != len(want) {
		t.Fatalf("%s carries %d messages, want %d:\n%s", what, len(req.Messages), len(want), requestText(req))
	}
	for i, m := range req.Messages {
		if m.Role != want[i].Role || m.Content != want[i].Content {
			t.Fatalf("%s message %d is %s:\n%s\nwant %s:\n%s", what, i, m.Role, m.Content, want[i].Role, want[i].Content)
		}
	}
}

// deliveryLeaks are the bytes of docs's definitions and of the two built-in
// tools that no delivery may carry: a delivery is the terminal record, with
// no tool of any kind.
var deliveryLeaks = []string{"MCP TOOL INDEX", `"inputSchema"`, "searches", "deep", `"name":"alpha"`, `"name":"fanout"`, `"description"`, "mcp_describe", "mcp_call"}

// wantDeliveryCarriesNothingOf fails if the delivery carries any of the
// author's index lines, a bare index line of any form, or a definition.
func wantDeliveryCarriesNothingOf(t *testing.T, what string, req transport.CompleteRequest, authorLines []string) {
	t.Helper()
	if len(authorLines) == 0 {
		t.Fatalf("no author index lines to check %s against", what)
	}
	wantNeither(t, what, req, authorLines)
	if len(req.Tools) != 0 {
		t.Fatalf("%s carries tools %v", what, indexToolNames(req))
	}
	text := requestText(req)
	for _, line := range authorLines {
		if strings.Contains(text, line) {
			t.Fatalf("%s carries the author's index line %q:\n%s", what, line, text)
		}
	}
	for _, leak := range deliveryLeaks {
		if strings.Contains(text, leak) {
			t.Fatalf("%s carries %q:\n%s", what, leak, text)
		}
	}
}

// In a preset that defers a server, a set holding only tools of the servers
// not deferred carries neither the index nor the two tools, and its provider
// tools are the ones it has with nothing deferred.
func TestMCPIndexAbsentFromASetWithNoDeferredTool(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpDirectOnlyRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText)},
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpdirect")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	_, _, authorLines, ok := indexOf(t, requestsOf(h, "author")[0])
	if !ok {
		t.Fatal("the author's set holds deferred tools and carries no index")
	}
	reqs := requestsOf(h, "reviewer")
	if len(reqs) == 0 {
		t.Fatal("no reviewer request")
	}
	for i, req := range reqs {
		wantNeither(t, "reviewer request "+string(rune('0'+i)), req, authorLines)
		if got := strings.Join(indexToolNames(req), ","); got != "mcp_0_alpha" {
			t.Fatalf("reviewer request %d tools %s, want its provider tool", i, got)
		}
	}
	// Both of the author's lines are its alone; neither they nor docs's
	// pinned definitions are anywhere in the reviewer's request, whose own
	// wiki tool embeds a definition of the same bytes as docs/alpha's.
	wantNoCrossEgress(t, h, map[string][]string{"author>reviewer": authorLines, "reviewer>author": nil})
}

// The referee's request, and a delivery, carry neither the index nor the two
// tools, though the request around them carries both.
func TestMCPIndexRefereeAndDeliveryCarryNeither(t *testing.T) {
	h, _, _, _ := mcpSolo(t, mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"}}, `mcp_2_alpha|{"q":"x"}`)
	reqs := requestsOf(h, "author")
	if len(reqs) != 3 {
		t.Fatalf("%d author requests, want the step, the referee and the answer", len(reqs))
	}
	var lines []string
	for _, i := range []int{0, 2} {
		var ok bool
		if _, _, lines, ok = indexOf(t, reqs[i]); !ok || !hasTool(reqs[i], tools.NameMCPCall) {
			t.Fatalf("author request %d carries no index", i)
		}
	}
	wantNeither(t, "the referee's request", reqs[1], lines)
	if len(reqs[1].Tools) != 0 {
		t.Fatalf("the referee's request carries tools %v", indexToolNames(reqs[1]))
	}

	// The deliveries, with the author holding the deferred docs and the
	// reviewer wiki alone, so that no request of the reviewer's carries an
	// index line: a line of the author's in either delivery is a leak. Each
	// delivery is read whole, as the adapter received it, and must be exactly
	// the terminal record the delivery renders from the turn's outcome and
	// the reviewer's one verdict; nothing of the author's index or of docs's
	// definitions is anywhere in it.
	t.Cleanup(engine.EnableDelivery())
	c := mcpCallHarness{
		roster: mcpDirectOnlyRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText), ack()},
			"reviewer": {approveStep(), ack()},
		},
	}
	dh, _ := c.start(t)
	turn := submitIndexed(t, dh, "mcpdirect")
	wantEnd(t, dh, turn, engine.StateApproved, "all_approved")
	waitDeliveries(t, dh, turn, 2)
	_, _, authorLines, ok := indexOf(t, requestsOf(dh, "author")[0])
	if !ok || strings.Join(authorLines, "\n") != "docs/alpha read: searches\ndocs/fanout read: deep" {
		t.Fatalf("the author's index lines are %q (%v)", authorLines, ok)
	}
	reviews := requestsOf(dh, "reviewer")
	if len(reviews) != 2 {
		t.Fatalf("%d reviewer requests, want the review and the delivery", len(reviews))
	}
	wantNeither(t, "the reviewer's review request", reviews[0], authorLines)
	for _, id := range []string{"author", "reviewer"} {
		reqs := deliveryCalls(dh, id)
		if len(reqs) != 1 {
			t.Fatalf("%s received %d deliveries", id, len(reqs))
		}
		d := reqs[0]
		if d.Envelope.CandidateHash == "" {
			t.Fatalf("%s's delivery names no candidate", id)
		}
		want := prompt.Delivery(prompt.DeliveryInput{
			TerminalState:   engine.StateApproved,
			TerminalReason:  "all_approved",
			CandidateHash:   d.Envelope.CandidateHash,
			ReviewerOutputs: []prompt.ReviewerOutput{{Participant: "reviewer", Output: fake.VerdictApprove(reviews[0].Envelope.CandidateHash, reviews[0].Envelope.AttemptID)}},
		})
		wantMessages(t, id+"'s delivery", d, want)
		wantDeliveryCarriesNothingOf(t, id+"'s delivery", d, authorLines)
	}
	// The review request and both deliveries, read as every request the
	// reviewer's adapter received: nothing of the author's two lines or of
	// docs's pinned definitions.
	wantNoCrossEgress(t, dh, map[string][]string{"author>reviewer": authorLines, "reviewer>author": nil})
}

// The integration's repair carries neither, though the integration request
// carries both.
func TestMCPIndexIntegrationRepairCarriesNeither(t *testing.T) {
	c := mcpCallHarness{
		roster: deferredDeliberateRoster,
		scripts: map[string][]fake.Step{
			"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply("no markers"), enginetest.Reply(deliberateEnvelope)},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		},
	}
	h, _ := c.start(t)
	name := "dmcp"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	reqs := requestsOf(h, "author")
	if len(reqs) != 4 {
		t.Fatalf("%d author requests", len(reqs))
	}
	_, _, lines, ok := indexOf(t, reqs[2])
	if !ok {
		t.Fatal("the integration request carries no index")
	}
	wantNeither(t, "the integration repair", reqs[3], lines)
	// The effect's line is the integrator's alone: it and alpha's pinned
	// definition reach none of the other proposer's requests.
	wantNoCrossEgress(t, h, map[string][]string{"author>reviewer": {"docs/alpha effect: searches"}, "reviewer>author": nil})
}

// mcpReviseRoster adds, to the index roster, a review preset with one revision
// round whose author holds docs/alpha and whose reviewer holds all of docs.
const mcpReviseRoster = mcpIndexRoster + "\n[presets.mcprevise]\nmode = \"review\"\nauthor = \"author\"\nrequired_reviewers = [\"reviewer\"]\ntools = [\"mcp:docs/alpha\"]\nreviewer_tools = [\"mcp:docs\"]\nmcp_deferred = [\"docs\"]\n[presets.mcprevise.revision]\nmax_rounds = 2\n"

// A revision request of the author carries the index with the lines of the
// author's own set.
func TestMCPIndexRevisionRequestCarriesTheSetsLines(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpReviseRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText + " revised")},
			"reviewer": {blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcprevise")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	reqs := requestsOf(h, "author")
	if len(reqs) < 2 {
		t.Fatalf("%d author requests, want a revision", len(reqs))
	}
	_, _, lines, ok := indexOf(t, reqs[1])
	if !ok || strings.Join(lines, "\n") != "docs/alpha read: searches" || !hasTool(reqs[1], tools.NameMCPCall) {
		t.Fatalf("revision index %q (%v)", lines, ok)
	}
	// The reviewer's index has fanout's line, which the author's lacks: it
	// and fanout's pinned definition are nowhere in the author's requests,
	// the revision request and its feedback included.
	wantNoCrossEgress(t, h, map[string][]string{"reviewer>author": {"docs/fanout read: deep"}, "author>reviewer": nil})
}

// bigIndexLines are the lines the index of the big preset's set is projected
// to carry with this many unlisted tools pinned, written from the fixture
// and not from the engine: one line per tool, sorted by name, the listed
// tools' descriptions cut to 160 and the unlisted tools' one word.
func bigIndexLines(unlisted int) []string {
	var lines []string
	for i := range 90 {
		lines = append(lines, "docs/t"+string(rune('a'+i/26))+string(rune('a'+i%26))+" read: "+strings.Repeat("d", 160))
	}
	for i := range unlisted {
		lines = append(lines, "docs/u"+string(rune('a'+i/26))+string(rune('a'+i%26))+" read: regex")
	}
	return lines
}

// zeroReader draws a delimiter of the drawn length whose every byte is zero.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// The projection counts the index, with a line for every pinned tool the
// roster grants the set, those the turn's listing will not offer included.
// The projected first request is computed here from the fixture alone: the
// author's prompt, the index of the ninety listed tools' lines and the forty
// unlisted tools' with a delimiter of the drawn length, and the two built-in
// definitions; its admission at the roster's rates plus the author's output
// bound gives the smallest context bound that admits it. The submission is
// refused one token below that bound, with that admission figure and that
// bound's usable limit, and nothing is dispatched; at the bound it is
// admitted and the turn completes, and the dispatched request's index holds
// the ninety listed tools' lines alone. The index the projection builds, read
// from the engine, is exactly the hundred and thirty lines with the two
// built-in definitions, and is of the computed message's size. A projection
// that left out any one pinned tool's line would admit a smaller bound,
// report a smaller admission and build a shorter list.
func TestMCPIndexProjectionCountsTheIndex(t *testing.T) {
	const unlisted = 40
	const margin, authorOut = 0.10, 4096 // the roster's defaults
	lines := bigIndexLines(unlisted)
	block, err := prompt.MCPIndex(lines, zeroReader{})
	if err != nil {
		t.Fatal(err)
	}
	author := prompt.Author("question")
	projected := []transport.Message{author[0], block, author[1]}
	defs := tools.DeferredDefinitions()
	adm := budget.RequestAdmissionTokens(projected, defs, testTokensPerByte, testOverheads)
	bound := adm + authorOut
	for !budget.Fits(adm, authorOut, budget.UsableBound(bound, margin)) {
		bound++
	}
	// The forty unlisted lines alone put the bound above what the ninety
	// listed tools' lines need; a check that the figure is of the index.
	if listed := budget.RequestAdmissionTokens([]transport.Message{author[0], mustIndex(t, lines[:90]), author[1]}, defs, testTokensPerByte, testOverheads); adm-listed < 40*len("docs/uaa read: regex\n") {
		t.Fatalf("the unlisted lines add %d admission tokens, want at least their %d bytes at one token a byte", adm-listed, 40*len("docs/uaa read: regex\n"))
	}

	refused := bigHarnessWith(t, true, unlisted, bound-1)
	_, err = refused.Engine.Submit(toolReq("s1", "big", workspaceDir(t)))
	we := wantBudgetError(t, err, "context")
	if we.Participant == nil || *we.Participant != "author" || we.Admission == nil || *we.Admission != int64(adm+authorOut) || we.Limit == nil || *we.Limit != int64(budget.UsableBound(bound-1, margin)) {
		t.Fatalf("refused one token below the bound as %+v, want admission %d (the projected request's %d and the output bound %d) against the limit %d", we, adm+authorOut, adm, authorOut, budget.UsableBound(bound-1, margin))
	}
	if n := len(requestsOf(refused, "author")); n != 0 {
		t.Fatalf("%d requests dispatched for a refused submission", n)
	}

	admitted := bigHarnessWith(t, true, unlisted, bound)
	turn := submitIndexed(t, admitted, "big")
	wantEnd(t, admitted, turn, engine.StateSoloComplete, "solo_ok")
	reqs := requestsOf(admitted, "author")
	if len(reqs) != 1 {
		t.Fatalf("%d author requests, want 1", len(reqs))
	}
	if _, _, got, ok := indexOf(t, reqs[0]); !ok || strings.Join(got, "\n") != strings.Join(lines[:90], "\n") {
		t.Fatalf("the dispatched request's index is %d lines (%v), want the ninety listed tools' lines", len(got), ok)
	}

	// The projection's own index, as the engine builds it from the pins.
	msg, extra, err := admitted.Engine.ProjectedIndex("big")
	if err != nil || msg == nil {
		t.Fatalf("projected index: %v, %v", msg, err)
	}
	_, _, got, ok := indexOf(t, transport.CompleteRequest{Messages: []transport.Message{*msg}})
	if !ok || strings.Join(got, "\n") != strings.Join(lines, "\n") {
		t.Fatalf("the projection's index is %d lines (%v):\n%s\nwant the %d lines of every pinned tool", len(got), ok, strings.Join(got, "\n"), len(lines))
	}
	if len(msg.Content) != len(block.Content) {
		t.Fatalf("the projection's index is %d bytes, the computed one %d", len(msg.Content), len(block.Content))
	}
	if g, w := string(mustJSON(t, extra)), string(mustJSON(t, defs)); g != w {
		t.Fatalf("the projection's definitions are %s, want the two built-in tools %s", g, w)
	}
}

// mustIndex is the index message of lines with a delimiter of the drawn
// length.
func mustIndex(t *testing.T, lines []string) transport.Message {
	t.Helper()
	block, err := prompt.MCPIndex(lines, zeroReader{})
	if err != nil {
		t.Fatal(err)
	}
	return block
}

// Dispatch admission meters what is rendered: every attempt of the turn is
// reserved at the estimate of its messages, the index among them, and its
// definitions, and the index adds exactly its own message's estimate.
func TestMCPIndexDispatchMetersTheRenderedRequest(t *testing.T) {
	h := bigHarness(t, true, 200000)
	turn := submitIndexed(t, h, "big")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	reqs := requestsOf(h, "author")
	if len(reqs) == 0 {
		t.Fatal("no author request")
	}
	for i, req := range reqs {
		msg, _, _, ok := indexOf(t, req)
		if !ok {
			t.Fatalf("request %d has no index", i)
		}
		row := getAttempt(t, h, req.Envelope.AttemptID)
		want := estimate(req.Messages) + definitionsEstimate(req.Tools)
		if row.EstimatedPromptTokens == nil || *row.EstimatedPromptTokens != want {
			t.Fatalf("request %d estimate = %v, want %d", i, row.EstimatedPromptTokens, want)
		}
		bare := estimate(withoutMessage(req.Messages, msg.Content)) + definitionsEstimate(req.Tools)
		if adds := budget.EstimateTokens([]transport.Message{msg}, testBytesPerToken, budget.Overheads{MessageTokens: testOverheads.MessageTokens}); *row.EstimatedPromptTokens-bare != adds {
			t.Fatalf("request %d: the index adds %d tokens to the estimate %d, want its %d", i, *row.EstimatedPromptTokens-bare, *row.EstimatedPromptTokens, adds)
		}
	}
}

func withoutMessage(msgs []transport.Message, content string) []transport.Message {
	var out []transport.Message
	for _, m := range msgs {
		if m.Content != content {
			out = append(out, m)
		}
	}
	return out
}

// The index's lines are the same bytes in every request of the turn while the
// scrub list gains a credential value that occurs in no description.
func TestMCPIndexLinesAreStableThroughTheTurn(t *testing.T) {
	scrub := mcp.NewScrubList()
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scrub:  scrub,
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			scrub.Add("unrelated-secret")
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "found it"}}
		},
	}
	h, _, _, _ := mcpSolo(t, c, `mcp_2_alpha|{"q":"x"}`)
	reqs := requestsOf(h, "author")
	if len(reqs) < 2 {
		t.Fatalf("%d author requests, want the first and its continuation", len(reqs))
	}
	_, _, first, ok := indexOf(t, reqs[0])
	if !ok {
		t.Fatal("no index")
	}
	_, _, last, ok := indexOf(t, reqs[len(reqs)-1])
	if !ok || strings.Join(first, "\n") != strings.Join(last, "\n") {
		t.Fatalf("lines changed through the turn: %q then %q", first, last)
	}
	if strings.Join(first, "\n") != "docs/alpha read: searches\ndocs/fanout read: deep" {
		t.Fatalf("lines %q", first)
	}
}

// When the scrub list gains, during the turn, a credential value that occurs
// in the index's lines, the next request of the set can carry neither the
// earlier lines, which hold the value, nor scrubbed lines, which differ from
// the earlier ones: it is refused, nothing is sent, and the value reaches no
// request.
func TestMCPIndexRefusesARequestWhoseLinesTheScrubWouldChange(t *testing.T) {
	scrub := mcp.NewScrubList()
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scrub:  scrub,
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			scrub.Add("deep")
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "found it"}}
		},
	}
	c.referee = []fake.Step{allowReply()}
	c.scripts = mcpAuthorCalls(c.referee, `mcp_2_alpha|{"q":"x"}`)
	h, _ := c.start(t)
	turn := mcpSubmit(t, h, "s1")
	wantEnd(t, h, turn, engine.StateIncomplete, "author_failed:error")
	// The referee runs through the author's adapter: the first request and
	// the referee's are sent, the continuation is not.
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d requests on the author's adapter, want the first and the referee's: the continuation is not sent", len(reqs))
	}
	if strings.Contains(fmt.Sprint(reqs[1]), "deep") {
		t.Fatal("the referee's request holds the value")
	}
	_, _, first, ok := indexOf(t, reqs[0])
	if !ok || strings.Join(first, "\n") != "docs/alpha read: searches\ndocs/fanout read: deep" {
		t.Fatalf("first request's lines %q", first)
	}
}

// A selector's request carries neither the index nor the two tools, though the
// preset it chooses, which defers a server, carries both.
func TestMCPIndexSelectorRequestCarriesNeither(t *testing.T) {
	roster := mcpIndexRoster + `
[selector]
model = "llama3"
endpoint = "local"
candidates = ["mcpsolo", "review"]
fallback = "review"
`
	c := mcpCallHarness{
		roster: roster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{"author": {
			selectorAnswer("mcpsolo", "needs tools"),
			enginetest.Reply(authorText),
		}},
	}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(selectReq("s1", "question"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	reqs := requestsOf(h, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d requests on the author's adapter, want the selector's and the author's", len(reqs))
	}
	_, _, lines, ok := indexOf(t, reqs[1])
	if !ok || !hasTool(reqs[1], tools.NameMCPCall) {
		t.Fatal("the chosen preset's request carries no index")
	}
	wantNeither(t, "the selector's request", reqs[0], lines)
	if len(reqs[0].Tools) != 0 {
		t.Fatalf("the selector's request carries tools %v", indexToolNames(reqs[0]))
	}
}

// A speculative render of a set's request, which prices it and is never sent,
// does not fix the set's lines: when the scrub list gains a value before the
// set's first request is sent, that request carries lines scrubbed of it, and
// is not refused.
func TestMCPIndexSpeculativeRenderDoesNotFixTheLines(t *testing.T) {
	roster := mcpIndexRoster + `
[presets.mcplate]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:wiki"]
reviewer_tools = ["mcp:docs"]
mcp_deferred = ["docs"]
`
	scrub := mcp.NewScrubList()
	c := mcpCallHarness{
		roster: roster,
		pin:    []string{"docs", "wiki"},
		scrub:  scrub,
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			scrub.Add("deep")
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "found it"}}
		},
	}
	c.scripts = mcpAuthorCalls([]fake.Step{allowReply()}, `mcp_0_alpha|{"q":"x"}`)
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcplate")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 1 {
		t.Fatalf("%d reviewer requests, want one", len(reqs))
	}
	_, _, lines, ok := indexOf(t, reqs[0])
	if !ok {
		t.Fatal("the reviewer's request carries no index")
	}
	// The author's set holds wiki alone: its requests carry neither the
	// index nor any of the reviewer's lines.
	for i, req := range requestsOf(h, "author") {
		wantNeither(t, "author request "+string(rune('0'+i)), req, lines)
	}
	if strings.Contains(requestText(reqs[0]), "deep") {
		t.Fatalf("the reviewer's request holds the value: lines %q", lines)
	}
	if len(lines) != 2 || lines[0] != "docs/alpha read: searches" || !strings.HasPrefix(lines[1], "docs/fanout read: ") {
		t.Fatalf("lines %q", lines)
	}
	// Every line is the reviewer's alone: neither the lines nor docs's
	// pinned definitions are anywhere in the author's requests, the
	// referee's included, though the author's wiki tool embeds a definition
	// of the same bytes as docs/alpha's.
	wantNoCrossEgress(t, h, map[string][]string{"reviewer>author": lines, "author>reviewer": nil})
}

// Two tool sets that defer the same tools are still two sets: the lines the
// author's set sent fix nothing for the reviewer's. When the scrub list gains
// a value after the author's request is sent, the reviewer's first request
// carries lines scrubbed of it, and is not refused.
func TestMCPIndexDistinctSetsWithTheSameDeferredToolsDoNotShareLines(t *testing.T) {
	roster := mcpIndexRoster + `
[presets.mcpshared]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs"]
reviewer_tools = ["mcp:docs", "mcp:wiki"]
mcp_deferred = ["docs"]
`
	scrub := mcp.NewScrubList()
	c := mcpCallHarness{
		roster: roster,
		pin:    []string{"docs", "wiki"},
		scrub:  scrub,
		scripts: map[string][]fake.Step{
			"author": {enginetest.ReplyFunc(func(transport.CompleteRequest) string {
				scrub.Add("deep")
				return authorText
			})},
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpshared")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	authorReqs := requestsOf(h, "author")
	if len(authorReqs) != 1 {
		t.Fatalf("%d author requests, want one", len(authorReqs))
	}
	_, _, authorLines, ok := indexOf(t, authorReqs[0])
	if !ok || strings.Join(authorLines, "\n") != "docs/alpha read: searches\ndocs/fanout read: deep" {
		t.Fatalf("the author's lines %q", authorLines)
	}
	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 1 {
		t.Fatalf("%d reviewer requests, want one", len(reqs))
	}
	_, _, lines, ok := indexOf(t, reqs[0])
	if !ok {
		t.Fatal("the reviewer's request carries no index")
	}
	if strings.Contains(requestText(reqs[0]), "deep") {
		t.Fatalf("the reviewer's request holds the value: lines %q", lines)
	}
	if len(lines) != 2 || lines[0] != "docs/alpha read: searches" || !strings.HasPrefix(lines[1], "docs/fanout read: ") {
		t.Fatalf("lines %q", lines)
	}
}

// The integrator's tool-limit request, after a describe reaches the author's
// bound in the integration, carries neither the index, as its block or as a
// bare line, nor the two tools, and delivers the describe's pinned bytes under
// the describe's own call id.
func TestMCPIndexIntegratorToolLimitRequestCarriesNeither(t *testing.T) {
	// The integrator's live counts are read as the tool-limit request is
	// answered, inside the integration.
	var h *enginetest.Harness
	counts := integratorCounts{h: &h}
	c := mcpCallHarness{
		roster: strings.Replace(deferredDeliberateRoster, "[tools]\n", "[tools]\nmax_calls_per_turn = 1\n", 1),
		scripts: map[string][]fake.Step{
			"author": {enginetest.Reply("p1"), enginetest.Reply("c1"),
				toolStepWith(call("i1", "mcp_describe", `{"server":"docs","tool":"fanout"}`)), counts.at(enginetest.Reply(deliberateEnvelope), asAuthor)},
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
	calls := toolCalls(t, h, reply.TurnID)
	if len(calls) != 1 || calls[0].Result == nil || calls[0].Result.Status != "executed" {
		t.Fatalf("calls %+v, want the one describe executed", calls)
	}
	// The describe took the author's one tool call of the turn and none of
	// mcp.max_calls.
	counts.want(t, liveCounts{mcp: 0, role: 1})
	reqs := requestsOf(h, "author")
	if len(reqs) != 4 {
		t.Fatalf("%d author requests, want the proposal, the critique, the integration and its tool-limit request", len(reqs))
	}
	_, _, lines, ok := indexOf(t, reqs[2])
	if !ok || !hasTool(reqs[2], tools.NameMCPDescribe) {
		t.Fatal("the integration request carries no index")
	}
	limit := reqs[3]
	wantNeither(t, "the integrator's tool-limit request", limit, lines)
	if len(limit.Tools) != 0 || !strings.Contains(requestText(limit), "No further tool calls are available") {
		t.Fatalf("not the integrator's tool-limit request: %v %q", indexToolNames(limit), requestText(limit))
	}
	delivered := deliveredResults(t, limit)
	want := deliveredResult{id: "i1", call: tools.NameMCPDescribe, status: "executed", body: strings.TrimSuffix(resultBody(t, h, calls[0]), "\n")}
	if len(delivered) != 1 || delivered[0] != want {
		t.Fatalf("the tool-limit request carries the tool results %+v, want exactly %+v", delivered, want)
	}
	// The effect's line, the integrator's alone, and alpha's pinned
	// definition reach none of the other proposer's requests.
	wantNoCrossEgress(t, h, map[string][]string{"author>reviewer": {"docs/alpha effect: searches"}, "reviewer>author": nil})
}

// A reviewer's tool-limit request, after its bound of one lookup is reached by
// a describe, carries neither the index nor the two tools, though the review
// request carried both; so does a proposer's in a deliberate preset.
func TestMCPIndexReviewerAndProposerToolLimitRequestsCarryNeither(t *testing.T) {
	t.Run("reviewer", func(t *testing.T) {
		c := mcpCallHarness{
			roster: strings.Replace(mcpIndexRoster, "[tools]\n", "[tools]\nmax_reviewer_calls = 1\n", 1),
			pin:    []string{"docs", "wiki"},
			scripts: map[string][]fake.Step{
				"author":   {enginetest.Reply(authorText)},
				"reviewer": {toolStepWith(call("r1", "mcp_describe", `{"server":"docs","tool":"alpha"}`)), approveStep()},
			},
		}
		h, _ := c.start(t)
		turn := submitIndexed(t, h, "mcpreview")
		wantEnd(t, h, turn, engine.StateApproved, "all_approved")
		rcalls := reviewerCallsOf(t, h, turn, "reviewer")
		wantCodes(t, rcalls, "")
		reqs := requestsOf(h, "reviewer")
		if len(reqs) != 2 {
			t.Fatalf("%d reviewer requests, want the review and its tool-limit request", len(reqs))
		}
		_, _, lines, ok := indexOf(t, reqs[0])
		if !ok || !hasTool(reqs[0], tools.NameMCPCall) {
			t.Fatal("the review request carries no index")
		}
		wantNeither(t, "the reviewer's tool-limit request", reqs[1], lines)
		if len(reqs[1].Tools) != 0 || !strings.Contains(requestText(reqs[1]), "No further lookups are available for this review") {
			t.Fatalf("not the reviewer's tool-limit request: %v %q", indexToolNames(reqs[1]), requestText(reqs[1]))
		}
		// The tool-limit request delivers the describe as journaled, under
		// its own call's id.
		wantDeliveredAsJournaled(t, h, "the reviewer's tool-limit request", reqs[1], rcalls)
	})
	t.Run("proposer", func(t *testing.T) {
		// The proposer's live counts are read as its tool-limit request is
		// answered, inside the proposal and before the critique's reset.
		var h *enginetest.Harness
		counts := integratorCounts{h: &h}
		c := mcpCallHarness{
			roster: strings.Replace(deferredDeliberateRoster, "[tools]\n", "[tools]\nmax_reviewer_calls = 1\n", 1),
			scripts: map[string][]fake.Step{
				"author":   {toolStepWith(call("a1", "mcp_describe", `{"server":"docs","tool":"fanout"}`)), counts.at(enginetest.Reply("p1"), asReviewer), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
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
		// The describe took the proposal's one lookup and none of
		// mcp.max_reviewer_calls.
		counts.want(t, liveCounts{mcp: 0, role: 1})
		reqs := requestsOf(h, "author")
		if len(reqs) != 4 {
			t.Fatalf("%d author requests, want the proposal, its tool-limit request, the critique and the integration", len(reqs))
		}
		_, _, lines, ok := indexOf(t, reqs[0])
		if !ok || !hasTool(reqs[0], tools.NameMCPCall) {
			t.Fatal("the proposal request carries no index")
		}
		wantNeither(t, "the proposer's tool-limit request", reqs[1], lines)
		if len(reqs[1].Tools) != 0 || !strings.Contains(requestText(reqs[1]), "No further lookups are available in this phase") {
			t.Fatalf("not the proposer's tool-limit request: %v %q", indexToolNames(reqs[1]), requestText(reqs[1]))
		}
		// The tool-limit request delivers the describe as journaled, under
		// its own call's id.
		wantDeliveredAsJournaled(t, h, "the proposer's tool-limit request", reqs[1], toolCalls(t, h, reply.TurnID))
		// The critique, a fresh phase, carries both again.
		if _, _, _, ok := indexOf(t, reqs[2]); !ok || !hasTool(reqs[2], tools.NameMCPCall) {
			t.Fatal("the critique request carries no index")
		}
	})
}
