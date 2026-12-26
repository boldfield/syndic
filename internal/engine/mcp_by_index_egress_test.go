package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Egress between participants (v13 delta, section 3, "The index is ... sent
// to no other participant", and section 5, T5: no route carries a definition
// from one participant's request into another's except the pinned definition
// of a staged effect, sent to reviewers). The check here is symmetric and
// general: in a fixture where two participants hold different deferred sets,
// every request sent to either of them, in every phase the test reaches, is
// read for the other's exclusive index lines and the pinned definitions of
// the tools those lines name.
//
// Nothing is exempt from that reading for its shape. Each of the two
// exemptions is keyed to a fact the journal records and to the recipient of
// the request it applies to:
//
//   - the pinned definition of a staged effect, in a request of the review
//     phase alone, in the block of an effect the journal's effect set for the
//     request's turn records, with the id, server and tool the record gives
//     it and the pinned bytes the record's pin names (stagedEffectsOf,
//     withoutStagedEffectPins);
//   - the pinned definition the engine embeds in a provider tool's own
//     definition, when the journal's provider-name record for the request's
//     turn and recipient maps that definition's name to a tool offered
//     directly, not by index (offeredDirectly, withoutOwnProviderPin).
//
// Every other request, the author's included, is read whole.

// mcpProviderToolLine is the first line of a provider tool's description, as
// the engine writes it for a tool a request offers directly.
var mcpProviderToolLine = regexp.MustCompile(`^MCP tool ([A-Za-z0-9_.-]+) of server ([A-Za-z0-9_.-]+)\.`)

// mcpEffectBlockHeader is the head of the block a reviewer is shown for a
// staged effect: the id in the delimiter line, then the Effect, Server and
// Tool lines.
var mcpEffectBlockHeader = regexp.MustCompile(`^=+ [0-9a-f]+ BEGIN EFFECT ([^\n]+) =+\nEffect: ([^\n]+)\nServer: ([^\n]+)\nTool: ([^\n]+)\n`)

// pinSnapshot is the pin file of the harness's roster.
func pinSnapshot(t *testing.T, h *enginetest.Harness) *mcp.Snapshot {
	t.Helper()
	snap, _, err := mcp.Load(filepath.Join(filepath.Dir(h.RosterPath), mcp.PinFileName))
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// stagedEffect is one effect of a turn's journaled effect set: the id its
// block carries, its server and tool, and the pinned definition the pin file
// holds under exactly the pin the record names, framed as the block frames
// it.
type stagedEffect struct {
	id, server, tool string
	framed           string
}

// effectPinMarker stands in for a staged effect's pinned definition once it
// is taken out of its block.
const effectPinMarker = "Pinned definition:\n<the staged effect's pinned definition>\nArguments:\n"

// stagedEffectsOf reads the turn's effect set from the journal, by the id
// each effect has in a reviewer's block: its ordinal's e1, e2 and so on. A
// turn with no effect set has none. A record whose pin the pin file does not
// hold for its tool is a failure: the exemption is of exactly the bytes the
// record names.
func stagedEffectsOf(t *testing.T, h *enginetest.Harness, snap *mcp.Snapshot, turnID string) map[string]stagedEffect {
	t.Helper()
	var set journal.EffectSet
	err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		set, err = tx.EffectSet(turnID)
		return err
	})
	if errors.Is(err, journal.ErrNoEffectSet) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]stagedEffect{}
	for _, e := range set.Effects {
		def, pin, ok := snap.Lookup(e.Server, e.Tool)
		if !ok || pin != e.PinSHA256 {
			t.Fatalf("turn %s's effect %d, %s/%s, names pin %s; the pin file holds %q (%v)", turnID, e.Ordinal, e.Server, e.Tool, e.PinSHA256, pin, ok)
		}
		id := fmt.Sprintf("e%d", e.Ordinal+1)
		out[id] = stagedEffect{id: id, server: e.Server, tool: e.Tool, framed: "Pinned definition:\n" + strings.TrimSuffix(string(def), "\n") + "\nArguments:\n"}
	}
	return out
}

// offeredDirectly reads the journal's provider-name record for the
// participant in the turn and returns, by provider name, the server and tool
// of each tool the record marks as offered directly; a tool the record marks
// by-index is not among them. A participant with no record has none.
func offeredDirectly(t *testing.T, h *enginetest.Harness, turnID, participant string) map[string]mcp.Tool {
	t.Helper()
	var names []journal.MCPProviderName
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		names, err = tx.MCPProviderNames(turnID, participant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	out := map[string]mcp.Tool{}
	for _, n := range names {
		if !n.ByIndex {
			out[n.ProviderName] = mcp.Tool{Server: n.Server, Tool: n.Tool}
		}
	}
	return out
}

// wantNoCrossEgress reads every request each named participant's adapter
// received, deliveries included where the run had them, and fails if a
// request sent to one participant carries, anywhere in a message of any role
// or in a tool definition, an index line the other participant's index has
// and its own lacks, or the pinned definition bytes of the tool that line
// names. The two exemptions are keyed to the journal and to the recipient:
// in a request of the review phase, the exact pinned definition of an effect
// the journal's effect set for that turn records, in that effect's block; and
// in a tool definition whose name the journal's provider-name record for the
// turn and recipient maps to a directly offered tool, that tool's own pinned
// definition where the engine embeds it, unless it is a tool of the other
// participant's exclusive lines. A request of any other phase, the author's
// included, is read whole, whatever its text is shaped like.
//
// want gives the directions to check as "<from>><to>" (the participant whose
// lines must not reach the other, then the recipient) with the exclusive
// lines expected in that direction, so that each test states what it covers:
// the lines of from's index that to's lacks, across every request of the
// turn, must be exactly those, and a direction with none is checked for
// nothing. Only requests whose index the engine rendered give a participant
// lines, so a participant with no deferred tool has none.
func wantNoCrossEgress(t *testing.T, h *enginetest.Harness, want map[string][]string) {
	t.Helper()
	snap := pinSnapshot(t, h)
	pinOf := func(name string) string {
		server, tool, ok := strings.Cut(name, "/")
		if !ok {
			t.Fatalf("%q is not <server>/<tool>", name)
		}
		def, _, ok := snap.Lookup(server, tool)
		if !ok {
			t.Fatalf("no pin for %s", name)
		}
		return strings.TrimSuffix(string(def), "\n")
	}

	var directions []string
	participants := map[string]bool{}
	for dir := range want {
		from, to, ok := strings.Cut(dir, ">")
		if !ok || from == "" || to == "" || from == to {
			t.Fatalf("direction %q, want <from>><to>", dir)
		}
		participants[from], participants[to] = true, true
		directions = append(directions, dir)
	}
	sort.Strings(directions)
	reqs := map[string][]transport.CompleteRequest{}
	lines := map[string]map[string]bool{}
	for p := range participants {
		reqs[p] = requestsOf(h, p)
		lines[p] = map[string]bool{}
		for _, q := range reqs[p] {
			if _, _, ls, ok := indexOf(t, q); ok {
				for _, l := range ls {
					lines[p][l] = true
				}
			}
		}
	}
	// The journal's records, read once per turn and recipient.
	staged := map[string]map[string]stagedEffect{}
	offered := map[string]map[string]mcp.Tool{}

	for _, dir := range directions {
		from, to, _ := strings.Cut(dir, ">")
		var excl []string
		for l := range lines[from] {
			if !lines[to][l] {
				excl = append(excl, l)
			}
		}
		sort.Strings(excl)
		if strings.Join(excl, "\n") != strings.Join(want[dir], "\n") {
			t.Fatalf("%s's index has the lines %q that %s's lacks, want %q", from, excl, to, want[dir])
		}
		exclusive := map[string]bool{}
		pins := map[string]string{}
		for _, l := range excl {
			name, _, _ := strings.Cut(l, " ")
			exclusive[name] = true
			pins[l] = pinOf(name)
		}
		for i, q := range reqs[to] {
			what := fmt.Sprintf("%s request %d (%s)", to, i, q.Envelope.Phase)
			turn := q.Envelope.TurnID
			// The recipient's own review alone has an exemption (a referee
			// request is the author adapter's, under the caller's name), and
			// only for the effects the journal records as staged in its turn.
			var exempt map[string]stagedEffect
			if q.Envelope.Phase == journal.PhaseReview && q.Envelope.Participant == to {
				if _, ok := staged[turn]; !ok {
					staged[turn] = stagedEffectsOf(t, h, snap, turn)
				}
				exempt = staged[turn]
			}
			for j, m := range q.Messages {
				where := fmt.Sprintf("%s, %s message %d,", what, m.Role, j)
				wantNoneOf(t, where, m.Content, from, excl, pins, withoutStagedEffectPins(m.Content, exempt))
			}
			key := turn + "\x00" + to
			if _, ok := offered[key]; !ok {
				offered[key] = offeredDirectly(t, h, turn, to)
			}
			for k, d := range q.Tools {
				where := fmt.Sprintf("%s, tool definition %d (%s),", what, k, d.Function.Name)
				text := toolDefinitionText(t, d)
				wantNoneOf(t, where, text, from, excl, pins, withoutOwnProviderPin(t, where, d, text, snap, exclusive, offered[key]))
			}
		}
	}
}

// wantNoneOf fails if text carries one of from's exclusive lines, or if
// stripped, which is text with the exempt pinned definitions taken out,
// carries the pinned definition of one of those lines' tools.
func wantNoneOf(t *testing.T, where, text, from string, excl []string, pins map[string]string, stripped string) {
	t.Helper()
	for _, l := range excl {
		if strings.Contains(text, l) {
			t.Fatalf("%s carries %s's index line %q:\n%s", where, from, l, text)
		}
		if strings.Contains(stripped, pins[l]) {
			t.Fatalf("%s carries the pinned definition of %s's %s outside a recorded staged effect's block:\n%s", where, from, l, text)
		}
	}
}

// withoutStagedEffectPins is content with, in the block of each effect that
// staged records (the block's id, its Effect line, its server and its tool
// all the record's), the exact pinned definition the record names, as the
// block frames it, replaced by a marker once. A block of an id, server or
// tool the journal does not record, a block in a request with nothing staged
// (staged nil), and any other occurrence of a pin, in a block or outside one,
// stay.
func withoutStagedEffectPins(content string, staged map[string]stagedEffect) string {
	if len(staged) == 0 {
		return content
	}
	return e2eEffectBlock.ReplaceAllStringFunc(content, func(block string) string {
		m := mcpEffectBlockHeader.FindStringSubmatch(block)
		if m == nil {
			return block
		}
		e, ok := staged[m[1]]
		if !ok || m[2] != e.id || m[3] != e.server || m[4] != e.tool {
			return block
		}
		return strings.Replace(block, e.framed, effectPinMarker, 1)
	})
}

// toolDefinitionText is the text of one tool definition: its name, its
// description, its parameters as compact JSON and every string in them,
// so that a pin or an index line placed in a parameter's value, or a pin
// parsed into the parameters, is read as the bytes it is.
func toolDefinitionText(t *testing.T, d transport.Tool) string {
	t.Helper()
	params, err := json.Marshal(d.Function.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString(d.Function.Name + "\n" + d.Function.Description + "\n" + string(params) + "\n")
	var leaves func(v any)
	leaves = func(v any) {
		switch x := v.(type) {
		case string:
			b.WriteString(x + "\n")
		case map[string]any:
			for k, e := range x {
				b.WriteString(k + "\n")
				leaves(e)
			}
		case []any:
			for _, e := range x {
				leaves(e)
			}
		}
	}
	var tree any
	if err := json.Unmarshal(params, &tree); err != nil {
		t.Fatal(err)
	}
	leaves(tree)
	return b.String()
}

// withoutOwnProviderPin is text with the pinned definition the engine embeds
// in a provider tool's description, fenced, replaced by a marker once, when
// offered, the journal's provider-name record for the request's turn and
// recipient, maps the definition's name to a tool offered directly and that
// tool is not one of the other participant's exclusive lines: that pin is the
// tool's own, whatever other tool's pin has the same bytes. A definition the
// record does not name, or names by index, is read whole. The definition's
// own first line must name the recorded tool.
func withoutOwnProviderPin(t *testing.T, where string, d transport.Tool, text string, snap *mcp.Snapshot, exclusive map[string]bool, offered map[string]mcp.Tool) string {
	t.Helper()
	ref, ok := offered[d.Function.Name]
	if !ok || exclusive[ref.Server+"/"+ref.Tool] {
		return text
	}
	if m := mcpProviderToolLine.FindStringSubmatch(d.Function.Description); m == nil || m[1] != ref.Tool || m[2] != ref.Server {
		t.Fatalf("%s is recorded as %s/%s offered directly but describes itself as %q", where, ref.Server, ref.Tool, d.Function.Description)
	}
	def, _, ok := snap.Lookup(ref.Server, ref.Tool)
	if !ok {
		t.Fatalf("%s is recorded as %s/%s, which has no pin", where, ref.Server, ref.Tool)
	}
	pin := strings.TrimSuffix(string(def), "\n")
	return strings.Replace(text, "```\n"+pin+"\n```", "```\n<the tool's own pinned definition>\n```", 1)
}

// The reviewer's direction, with the reviewer's exclusive tool in use: under
// mcprevise the reviewer alone holds docs/fanout. It describes fanout, so its
// requests carry the pinned definition, reads it by index, and blocks citing
// the read's result; the author revises. The cited result reaches the
// author's revision request, as a cited result does; fanout's index line and
// pinned definition reach no author request, the revision's feedback and the
// referee's decision included, and in the other direction the author's one
// line is the reviewer's too.
func TestMCPByIndexReviewersExclusiveToolStaysOutOfTheAuthorsRequests(t *testing.T) {
	var h *enginetest.Harness
	cite := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		calls, err := h.Store.ToolCallsByTurn(req.Envelope.TurnID, "reviewer")
		if err != nil || len(calls) != 2 || calls[1].Result == nil {
			panic(fmt.Sprintf("reviewer calls %+v, %v", calls, err))
		}
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "see "+calls[1].Result.ID, "r", "r")
	})
	c := mcpCallHarness{
		roster: mcpReviseRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author": {enginetest.Reply(authorText), allowReply(), enginetest.Reply(revisedText)},
			"reviewer": {
				toolStepWith(call("r1", "mcp_describe", `{"server":"docs","tool":"fanout"}`),
					call("r2", "mcp_call", `{"server":"docs","tool":"fanout","arguments":{"v":[1]}}`)),
				cite,
				v2Verdict("1", "approve", "", "b1 withdrawn"),
			},
		},
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "fanout-result-cited"}}
		},
	}
	h, seam := c.start(t)
	turn := submitIndexed(t, h, "mcprevise")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")
	calls, err := h.Store.ToolCallsByTurn(turn, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "", "")
	if seam.sent() != 1 || seam.calls[0].Tool != "fanout" {
		t.Fatalf("sent %d: %+v", seam.sent(), seam.calls)
	}
	// The reviewer's side holds what must not cross: its index has fanout's
	// line, and its request after the step carries fanout's pinned
	// definition as the describe's result.
	fanoutPin := strings.TrimSuffix(string(mcpDef(t, mcpFanoutJSON()).Bytes), "\n")
	rreqs := requestsOf(h, "reviewer")
	if len(rreqs) != 3 {
		t.Fatalf("%d reviewer requests, want the review, its continuation and the revision's review", len(rreqs))
	}
	if _, _, lines, ok := indexOf(t, rreqs[0]); !ok || strings.Join(lines, "\n") != "docs/alpha read: searches\ndocs/fanout read: deep" {
		t.Fatalf("the reviewer's index lines are %q (%v)", lines, ok)
	}
	if !strings.Contains(requestText(rreqs[1]), fanoutPin) {
		t.Fatal("the reviewer's continuation does not carry the describe's pinned bytes")
	}
	areqs := requestsOf(h, "author")
	if len(areqs) != 3 {
		t.Fatalf("%d author requests, want the first, the referee's and the revision", len(areqs))
	}
	if _, _, lines, ok := indexOf(t, areqs[2]); !ok || strings.Join(lines, "\n") != "docs/alpha read: searches" {
		t.Fatalf("the revision request's index lines are %q (%v)", lines, ok)
	}
	if text := requestText(areqs[2]); !strings.Contains(text, "fanout-result-cited") {
		t.Fatalf("the cited result did not reach the revision request:\n%s", text)
	}
	wantNoCrossEgress(t, h, map[string][]string{"reviewer>author": {"docs/fanout read: deep"}, "author>reviewer": nil})
}
