package engine_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/candidate"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of a read call (v9 delta, section 4, steps 1 and 4, "Result" and
// "Repeatability"; section 3, "Legacy").

// mcpCallRoster configures the docs server with small bounds: 64 bytes of
// arguments, four author calls a turn, one reviewer call a round, a second's
// timeout and 100 bytes of result.
const mcpCallRoster = `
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

[presets.mcpsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs"]

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs"]
reviewer_tools = ["mcp:docs"]

[tools]
max_result_bytes = 100
`

const (
	mcpCallIdentity = "a1b2c3-identity"
	// mcpLooseJSON uses a keyword outside the supported subset.
	mcpLooseJSON = `{"name":"loose","description":"regex","inputSchema":{"type":"object","properties":{"q":{"type":"string","pattern":"^a"}}}}`
)

// mcpFanoutJSON applies 8*8*8 integer checks to each element of v through
// references, so a long array exhausts the validation bound.
func mcpFanoutJSON() string {
	refs := func(name string) string {
		return strings.TrimSuffix(strings.Repeat(`{"$ref":"#/$defs/`+name+`"},`, 8), ",")
	}
	return `{"name":"fanout","description":"deep","inputSchema":{"type":"object","properties":{"v":{"type":"array","items":{"allOf":[` + refs("x") + `]}}},` +
		`"$defs":{"z":{"type":"integer"},"y":{"allOf":[` + refs("z") + `]},"x":{"allOf":[` + refs("y") + `]}}}}`
}

// mcpSeam is the test's MCPOptions: it records every request the engine hands
// the seam, with what the journal held of the turn's MCP calls at that
// moment, and how often the preflight ran.
type mcpSeam struct {
	h *enginetest.Harness

	mu        sync.Mutex
	calls     []engine.MCPCallRequest
	journaled [][]journal.MCPCall
	preflight int
	// listings is each listing of a local server, with the state it was made
	// in, as ListFor received it.
	listings []engine.MCPListRequest
}

// listed is how many listings of a local server were made so far.
func (s *mcpSeam) listed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.listings)
}

func (s *mcpSeam) sent() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func (s *mcpSeam) record(req engine.MCPCallRequest) {
	var seen []journal.MCPCall
	_ = s.h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		seen, err = tx.MCPCallsByTurn(req.TurnID)
		return err
	})
	s.mu.Lock()
	s.calls = append(s.calls, req)
	s.journaled = append(s.journaled, seen)
	s.mu.Unlock()
}

// mcpCallHarness is the roster, scripts and seam of one run.
type mcpCallHarness struct {
	roster string
	// options are more harness options.
	options []enginetest.Option
	// wide lifts tools.max_result_bytes of mcpCallRoster to 1000, so that the
	// engine's own error texts, which a result limit of 100 replaces, are
	// delivered as written.
	wide    bool
	scripts map[string][]fake.Step
	// reply answers each call the seam receives; nil is the text "found it".
	reply func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply
	// referee scripts the referee's replies, one for each call that reaches
	// it; nil allows every call of mcpSolo.
	referee []fake.Step
	// noPreflight leaves Preflight nil, as the daemon does.
	noPreflight bool
	// preflight, when set, decides each preflight after it is counted; an
	// error it returns refuses the call.
	preflight func(ctx context.Context, req engine.MCPCallRequest) error
	scrub     *mcp.ScrubList
	revision  string
	opts      []enginetest.Option
	// endTurn is MCPOptions.EndTurn.
	endTurn func(turnID string)
	// marks journals marks before the engine starts, as an earlier run left them.
	marks func(tx *journal.Tx) error
	// stateKey is MCPOptions.StateKey.
	stateKey func(req engine.MCPCallRequest) string
	// open is MCPOptions.Open, which runs after a file-holding call's mark
	// is journaled and before the call is.
	open func(ctx context.Context, req engine.MCPCallRequest) (engine.MCPServing, error)
	// pin names the servers whose tools are pinned; nil pins docs.
	pin []string
	// alpha, when set, is the raw tool object docs/alpha is listed and
	// pinned as; empty is mcpToolJSON("alpha", "searches").
	alpha string
	// prev, when set, is crashed and the engine started on its journal, as
	// a restart after it.
	prev *enginetest.Harness
	// listed, when set, adjusts each listing the seam returns.
	listed func(engine.MCPListed) engine.MCPListed
	// noTransport leaves MCPOptions.Call nil: no transport reaches any
	// server, as the engine's own check has it.
	noTransport bool
	// unprobedReferee seeds no probe record for the endpoint's referee model,
	// so that the endpoint has no usable referee and no referee decides a
	// call; the author's own capability is still seeded.
	unprobedReferee bool
	// listErr, when set, runs before each listing of the named server; an
	// error it returns fails the listing.
	listErr func(ctx context.Context, server string) error
	// policyIdentity gives a local server's listing the identity of the policy
	// it ran under: one for an unconfined instance (a turn recorded none for
	// an instance = "turn" server, a roster with sandbox = "none" for an
	// instance = "run" server), another for a confined one. Otherwise every
	// listing has mcpCallIdentity.
	policyIdentity bool
}

func okReply(context.Context, engine.MCPCallRequest) mcp.CallReply {
	return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "found it"}}
}

// start builds the engine with the seam over the harness and starts it.
func (c mcpCallHarness) start(t *testing.T) (*enginetest.Harness, *mcpSeam) {
	t.Helper()
	if c.roster == "" {
		c.roster = mcpCallRoster
	}
	if c.wide {
		c.roster = strings.Replace(c.roster, "max_result_bytes = 100\n", "max_result_bytes = 1000\n", 1)
	}
	if c.reply == nil {
		c.reply = okReply
	}
	if c.revision == "" {
		c.revision = client2026
	}
	alpha := mcpToolJSON("alpha", "searches")
	if c.alpha != "" {
		alpha = c.alpha
	}
	seam := &mcpSeam{}
	list := func(ctx context.Context, s string, cfg config.MCPServer, o mcp.ListOptions, state string) (engine.MCPListed, error) {
		if c.listErr != nil {
			if err := c.listErr(ctx, s); err != nil {
				return engine.MCPListed{}, err
			}
		}
		l, err := mcpFakeList(c.revision, alpha, mcpFanoutJSON(), mcpLooseJSON)(ctx, s, cfg, o)
		l.Identity = mcpCallIdentity
		if c.policyIdentity && cfg.Transport == config.MCPTransportStdio {
			unconfined := state == journal.TurnSandboxNone
			if cfg.Instance == config.MCPInstanceRun {
				unconfined = strings.Contains(c.roster, `sandbox = "none"`)
			}
			l.Identity = "policy-confined"
			if unconfined {
				l.Identity = "policy-unconfined"
			}
		}
		if c.listed != nil {
			l = c.listed(l)
		}
		return l, err
	}
	opts := engine.MCPOptions{
		List: func(ctx context.Context, s string, cfg config.MCPServer, o mcp.ListOptions) (engine.MCPListed, error) {
			if cfg.Transport == config.MCPTransportStdio {
				seam.mu.Lock()
				seam.listings = append(seam.listings, engine.MCPListRequest{Server: s, Config: cfg, Options: o})
				seam.mu.Unlock()
			}
			return list(ctx, s, cfg, o, "")
		},
		ListFor: func(ctx context.Context, req engine.MCPListRequest) (engine.MCPListed, error) {
			if req.Config.Transport == config.MCPTransportStdio {
				seam.mu.Lock()
				seam.listings = append(seam.listings, req)
				seam.mu.Unlock()
			}
			return list(ctx, req.Server, req.Config, req.Options, req.SandboxState)
		},
		Scrub:    c.scrub,
		EndTurn:  c.endTurn,
		StateKey: c.stateKey,
		Open:     c.open,
	}
	if !c.noTransport {
		opts.Call = func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
			seam.record(req)
			return c.reply(ctx, req)
		}
	}
	if !c.noPreflight {
		opts.Preflight = func(ctx context.Context, req engine.MCPCallRequest) error {
			seam.mu.Lock()
			seam.preflight++
			seam.mu.Unlock()
			if c.preflight != nil {
				return c.preflight(ctx, req)
			}
			return nil
		}
	}
	// An instance an earlier run left is found by the backend, which here
	// finds nothing of it, unless a test supplies its own.
	ropts := refereeOpts()
	if c.unprobedReferee {
		ropts = []enginetest.Option{enginetest.WithToolCalls("author", transport.TriYes)}
	}
	hopts := append(ropts, enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithExec(engine.ExecOptions{Backend: sandbox.NewFake(allCaps)}),
		enginetest.WithMCP(opts), enginetest.NoStart())
	hopts = append(hopts, c.options...)
	if c.prev != nil {
		c.prev.Crash()
		hopts = append(hopts, enginetest.OnJournalOf(c.prev))
	}
	roster := refereeRoster(c.roster)
	if strings.Contains(roster, `mode = "deliberate"`) {
		// A deliberate preset's proposers are eligible as authors and reviewers.
		roster = strings.ReplaceAll(roster, `eligible_roles = ["author"]`, `eligible_roles = ["author", "reviewer"]`)
		roster = strings.ReplaceAll(roster, `eligible_roles = ["reviewer"]`, `eligible_roles = ["author", "reviewer"]`)
	}
	h := enginetest.New(t, roster, c.scripts, append(hopts, c.opts...)...)
	seam.h = h
	if c.pin == nil {
		mcpPinFile(t, h.RosterPath, alpha, mcpFanoutJSON(), mcpLooseJSON)
	} else {
		mcpPinServers(t, h.RosterPath, c.pin, alpha, mcpFanoutJSON(), mcpLooseJSON)
	}
	if c.marks != nil {
		if err := h.Store.Tx(c.marks); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return h, seam
}

// mcpAuthorCalls scripts an author that makes the calls, each written
// "name|arguments", in one step and then answers.
func mcpAuthorCalls(referee []fake.Step, specs ...string) map[string][]fake.Step {
	var tcs []transport.ToolCall
	for i, s := range specs {
		name, args, _ := strings.Cut(s, "|")
		tcs = append(tcs, call(fmt.Sprintf("c%d", i), name, args))
	}
	// The referee runs through the author's adapter, so its replies sit
	// between the tool step and the author's answer.
	steps := append([]fake.Step{toolStepWith(tcs...)}, referee...)
	return map[string][]fake.Step{"author": append(steps, enginetest.Reply(authorText))}
}

// mcpSolo runs a solo turn with the author's calls and returns its journaled
// calls.
func mcpSolo(t *testing.T, c mcpCallHarness, specs ...string) (*enginetest.Harness, *mcpSeam, string, []journal.ToolCall) {
	t.Helper()
	if c.referee == nil {
		for range specs {
			c.referee = append(c.referee, allowReply())
		}
	}
	c.scripts = mcpAuthorCalls(c.referee, specs...)
	h, seam := c.start(t)
	turn := mcpSubmit(t, h, "s1")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	return h, seam, turn, toolCalls(t, h, turn)
}

func codes(calls []journal.ToolCall) []string {
	var out []string
	for _, c := range calls {
		code := ""
		if c.Result != nil {
			code = c.Result.ErrorCode
		}
		out = append(out, code)
	}
	return out
}

func wantCodes(t *testing.T, calls []journal.ToolCall, want ...string) {
	t.Helper()
	if got := codes(calls); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("codes = %v, want %v", got, want)
	}
}

// mcpResultText is the content the model received for a journaled call.
func mcpResultText(t *testing.T, h *enginetest.Harness, c journal.ToolCall) string {
	t.Helper()
	if c.Result == nil {
		t.Fatal("call has no result")
	}
	b, err := h.Store.Content(c.Result.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// mcpCallsOf is the turn's journaled MCP calls.
func mcpCallsOf(t *testing.T, h *enginetest.Harness, turn string) []journal.MCPCall {
	t.Helper()
	var out []journal.MCPCall
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		out, err = tx.MCPCallsByTurn(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Arguments with a duplicate member name, invalid against the pinned schema,
// over the size bound, or past the call bound are refused before the
// referee, with a tool error naming the rule, and the attempt continues.
func TestMCPCallRefusedBeforeTheReferee(t *testing.T) {
	valid := `mcp_0_alpha|{"q":"a"}`
	h, seam, turn, calls := mcpSolo(t, mcpCallHarness{wide: true, referee: []fake.Step{allowReply(), allowReply(), allowReply(), allowReply()}},
		`mcp_0_alpha|{"q":"a","q":"b"}`,
		`mcp_0_alpha|{"q":1}`,
		`mcp_0_alpha|{}`,
		`mcp_0_alpha|{"q":"`+strings.Repeat("x", 100)+`"}`,
		`mcp_0_alpha|[]`,
		`mcp_0_alpha|not json`,
		valid, valid, valid, valid, valid,
	)
	wantCodes(t, calls,
		"mcp_arguments_malformed", "mcp_arguments_invalid", "mcp_arguments_invalid",
		"mcp_arguments_too_large", "mcp_arguments_malformed", "mcp_arguments_malformed",
		"", "", "", "", "mcp_call_limit")
	if seam.preflight != 4 || seam.sent() != 4 {
		t.Fatalf("preflight %d, sent %d, want 4 each: only the valid calls within the bound reach the referee", seam.preflight, seam.sent())
	}
	if got := mcpResultText(t, h, calls[0]); !strings.Contains(got, "canonical form") {
		t.Fatalf("duplicate member reason %q", got)
	}
	if got := mcpResultText(t, h, calls[1]); !strings.Contains(got, "must be of type string") {
		t.Fatalf("type reason %q", got)
	}
	if got := mcpResultText(t, h, calls[2]); !strings.Contains(got, `required member "q"`) {
		t.Fatalf("required reason %q", got)
	}
	if got := mcpResultText(t, h, calls[3]); !strings.Contains(got, "mcp.max_argument_bytes") {
		t.Fatalf("size reason %q", got)
	}
	if got := mcpResultText(t, h, calls[10]); !strings.Contains(got, "(mcp.max_calls)") {
		t.Fatalf("call bound reason %q, want it to name mcp.max_calls", got)
	}
	if n := len(mcpCallsOf(t, h, turn)); n != 4 {
		t.Fatalf("%d MCP calls journaled, want the 4 sent", n)
	}
}

// Arguments that exhaust the validation bound are refused before the
// referee, while the same tool accepts small arguments.
func TestMCPCallValidationBoundIsRefused(t *testing.T) {
	nums := make([]string, 300)
	for i := range nums {
		nums[i] = fmt.Sprint(i)
	}
	roster := strings.Replace(mcpCallRoster, "max_argument_bytes = 64", "max_argument_bytes = 16384", 1)
	h, seam, _, calls := mcpSolo(t, mcpCallHarness{roster: roster, referee: []fake.Step{allowReply()}},
		`mcp_1_fanout|{"v":[1,2,3]}`,
		`mcp_1_fanout|{"v":[`+strings.Join(nums, ",")+`]}`,
	)
	wantCodes(t, calls, "", "mcp_validation_bound")
	if seam.preflight != 1 || seam.sent() != 1 {
		t.Fatalf("preflight %d, sent %d, want 1 each", seam.preflight, seam.sent())
	}
	if got := mcpResultText(t, h, calls[1]); !strings.Contains(got, "bound on validation") {
		t.Fatalf("reason %q", got)
	}
}

// A tool whose pinned schema uses a keyword outside the supported subset is
// not offered, with that reason, and a call to it is a tool error.
func TestMCPToolWithUnsupportedSchemaIsNotOffered(t *testing.T) {
	h, seam, _, calls := mcpSolo(t, mcpCallHarness{}, `mcp_2_loose|{"q":"abc"}`)
	for _, d := range requestsOf(h, "author")[0].Tools {
		if strings.Contains(d.Function.Name, "loose") {
			t.Fatalf("offered %q", d.Function.Name)
		}
	}
	off := authorOff(t, h)
	if reason := off["docs/loose"]; !strings.HasPrefix(reason, "unsupported_schema:") || !strings.Contains(reason, `"pattern"`) {
		t.Fatalf("loose: reason %q (all: %v)", reason, off)
	}
	wantCodes(t, calls, "not_offered")
	if seam.sent() != 0 {
		t.Fatal("sent")
	}
}

// The call is journaled before it is sent, with its server identity, pin and
// revision, and is sent under the turn's revision with its canonical
// arguments; the result reaches the model and the outcome is journaled.
func TestMCPCallJournaledBeforeSent(t *testing.T) {
	h, seam, turn, calls := mcpSolo(t, mcpCallHarness{}, `mcp_0_alpha| { "q" : "a" } `)
	if seam.sent() != 1 || len(seam.journaled[0]) != 1 {
		t.Fatalf("sent %d, journaled at send %d", seam.sent(), len(seam.journaled[0]))
	}
	j := seam.journaled[0][0]
	pin := mcpDef(t, mcpToolJSON("alpha", "searches")).Pin
	if j.State != journal.MCPStateSent || j.ServerIdentity != mcpCallIdentity || j.Revision != client2026 || j.PinSHA256 != pin {
		t.Fatalf("journaled at send: %+v", j)
	}
	if j.Server != "docs" || j.Tool != "alpha" || j.Participant != "author" || j.RefereeDecision != journal.RefereeAllow {
		t.Fatalf("journaled at send: %+v", j)
	}
	req := seam.calls[0]
	if string(req.Args) != `{"q":"a"}` || req.Revision != client2026 || req.Identity != mcpCallIdentity || req.Pin != pin ||
		req.Server != "docs" || req.Tool != "alpha" || req.TurnID != turn || req.Participant != "author" ||
		req.Owner != "turn:"+turn+"/author" || req.Config.URL != "https://mcp.example.com/mcp" {
		t.Fatalf("request %+v", req)
	}
	wantCodes(t, calls, "")
	if calls[0].Result.Status != journal.ToolCallExecuted || mcpResultText(t, h, calls[0]) != "found it" {
		t.Fatalf("result %+v", calls[0].Result)
	}
	after := mcpCallsOf(t, h, turn)
	if len(after) != 1 || after[0].State != journal.MCPStateResult || after[0].ResultByteLen != int64(len("found it")) {
		t.Fatalf("after: %+v", after)
	}
	// The next author attempt carries the result as a tool message.
	reqs := requestsOf(h, "author")
	if len(reqs) != 3 || toolMessage(reqs[2], "c0") == nil || !strings.Contains(toolMessage(reqs[2], "c0").Content, "found it") {
		t.Fatalf("continuation lacks the result: %d requests", len(reqs))
	}
}

// A referee deny, timeout, adapter error and malformed reply each yield a tool
// error and send nothing. Nothing is journaled as an MCP call, and the
// referee's request is the third template with the call and no result.
func TestMCPCallRefereeFailureIsAToolErrorAndSendsNothing(t *testing.T) {
	cases := []struct {
		name  string
		step  fake.Step
		cause string
	}{
		{"deny", enginetest.Reply("deny the query is unrelated"), journal.RefereeCauseAnswer},
		{"timeout", fake.Step{Kind: fake.StepKindReply, Status: transport.StatusInterrupted, TransportStatus: transport.TransportStatusTimeout}, journal.RefereeCauseTimeout},
		{"adapter error", fake.Step{Kind: fake.StepKindError, Err: errors.New("connection broke")}, journal.RefereeCauseAdapterError},
		{"malformed", enginetest.Reply("maybe"), journal.RefereeCauseMalformed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// A timeout or an adapter error holds the caller's capacity, so
			// the turn may not end by itself; it is cancelled once the
			// decision is journaled.
			ch := mcpCallHarness{scripts: map[string][]fake.Step{
				"author": {toolStepWith(call("c0", "mcp_0_alpha", `{"q":"a"}`)), c.step, enginetest.Reply(authorText)},
			}}
			h, seam := ch.start(t)
			turn := mcpSubmit(t, h, "s1")
			waitFor(t, "the tool error", func() bool {
				calls := toolCalls(t, h, turn)
				return len(calls) == 1 && calls[0].Result != nil
			})
			calls := toolCalls(t, h, turn)
			wantCodes(t, calls, "mcp_referee_denied")
			if got := mcpResultText(t, h, calls[0]); !strings.Contains(got, c.cause) {
				t.Fatalf("reason %q, want it to name %q", got, c.cause)
			}
			if seam.sent() != 0 {
				t.Fatal("sent")
			}
			if n := len(mcpCallsOf(t, h, turn)); n != 0 {
				t.Fatalf("%d MCP calls journaled, want none", n)
			}
			evs := refereeEvents(t, h)
			if len(evs) != 1 || evs[0]["verdict"] != "deny" || evs[0]["cause"] != c.cause {
				t.Fatalf("decision events %+v", evs)
			}
			_ = h.Engine.Cancel(turn)
		})
	}
}

// An allow is journaled with the call and its reason, and the referee's
// request carries the server, the tool, the arguments and the caller's own
// earlier MCP calls, and nothing a server returned.
func TestMCPCallRefereeAllowIsJournaledWithTheCall(t *testing.T) {
	h, seam, turn, _ := mcpSolo(t, mcpCallHarness{}, `mcp_0_alpha|{"q":"first"}`, `mcp_0_alpha|{"q":"second"}`)
	if seam.sent() != 2 {
		t.Fatalf("sent %d, want 2", seam.sent())
	}
	recs := mcpCallsOf(t, h, turn)
	if len(recs) != 2 || recs[0].RefereeDecision != journal.RefereeAllow || recs[0].RefereeReason == "" {
		t.Fatalf("journaled %+v", recs)
	}
	reqs := requestsOf(h, "author")
	if len(reqs) != 4 {
		t.Fatalf("%d author requests, want the step, two referee requests and the answer", len(reqs))
	}
	first, second := reqs[1].Messages[len(reqs[1].Messages)-1].Content, reqs[2].Messages[len(reqs[2].Messages)-1].Content
	if !strings.Contains(first, `{\"q\":\"first\"}`) || strings.Contains(first, "found it") {
		t.Fatalf("first referee payload %q", first)
	}
	if !strings.Contains(second, `{\"q\":\"second\"}`) || !strings.Contains(second, `{\"q\":\"first\"}`) || strings.Contains(second, "found it") {
		t.Fatalf("second referee payload %q: want the earlier call and no result", second)
	}
}

// A call the referee denied is still among the caller's earlier calls in the
// next referee payload.
func TestMCPCallRefereeSeesEarlierDeniedCall(t *testing.T) {
	h, seam, _, _ := mcpSolo(t, mcpCallHarness{referee: []fake.Step{enginetest.Reply("deny not related"), allowReply()}},
		`mcp_0_alpha|{"q":"first"}`, `mcp_0_alpha|{"q":"second"}`)
	if seam.sent() != 1 {
		t.Fatalf("sent %d, want 1", seam.sent())
	}
	reqs := requestsOf(h, "author")
	second := reqs[2].Messages[len(reqs[2].Messages)-1].Content
	if !strings.Contains(second, `{\"q\":\"first\"}`) {
		t.Fatalf("second referee payload %q: want the denied earlier call", second)
	}
}

// A referee allow that arrives after the turn moved on is quarantined and
// authorizes nothing: the call is not sent.
func TestMCPCallLateRefereeAllowSendsNothing(t *testing.T) {
	var h *enginetest.Harness
	var once sync.Once
	// The referee's request may be answered before Submit returns to the
	// test, so the turn cancelled is the request's own, not one stored after.
	late := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		once.Do(func() {
			if err := h.Engine.Cancel(req.Envelope.TurnID); err != nil {
				t.Errorf("cancel: %v", err)
			}
		})
		return "allow it is fine"
	})
	c := mcpCallHarness{scripts: map[string][]fake.Step{
		"author": {toolStepWith(call("c0", "mcp_0_alpha", `{"q":"a"}`)), late, enginetest.Reply("never")},
	}}
	var seam *mcpSeam
	h, seam = c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateCancelled, "cancelled")
	waitFor(t, "the late decision", func() bool { return len(refereeEvents(t, h)) == 1 })
	if evs := refereeEvents(t, h); evs[0]["verdict"] != "deny" || evs[0]["cause"] != "late" {
		t.Fatalf("decision events %+v", evs)
	}
	if seam.sent() != 0 {
		t.Fatal("sent")
	}
	if n := len(mcpCallsOf(t, h, turn)); n != 0 {
		t.Fatalf("%d MCP calls journaled, want none", n)
	}
}

// A result over tools.max_result_bytes is an error, not truncated.
func TestMCPCallResultOverTheBoundIsAnError(t *testing.T) {
	reply := func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: strings.Repeat("r", 101)}}
	}
	h, seam, turn, calls := mcpSolo(t, mcpCallHarness{reply: reply}, `mcp_0_alpha|{"q":"a"}`)
	wantCodes(t, calls, "mcp_result_too_large")
	if got := mcpResultText(t, h, calls[0]); strings.Contains(got, "rrrr") || !strings.Contains(got, "tools.max_result_bytes") || !strings.Contains(got, "not truncated") {
		t.Fatalf("content %q", got)
	}
	if seam.sent() != 1 {
		t.Fatalf("sent %d", seam.sent())
	}
	if after := mcpCallsOf(t, h, turn); len(after) != 1 || after[0].State != journal.MCPStateError {
		t.Fatalf("after: %+v", after)
	}
	// Exactly the bound is not over it.
	reply = func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: strings.Repeat("r", 100)}}
	}
	_, _, _, calls = mcpSolo(t, mcpCallHarness{reply: reply}, `mcp_0_alpha|{"q":"a"}`)
	wantCodes(t, calls, "")
}

// mcpHTTPSeam sends each call to a fake server over HTTP under the current
// revision through the real client, as the daemon would: one POST per call.
func mcpHTTPSeam(srv *httptest.Server) func(context.Context, engine.MCPCallRequest) mcp.CallReply {
	var mu sync.Mutex
	var n int64
	return func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		mu.Lock()
		n++
		id := n
		mu.Unlock()
		cur := &client.CurrentHTTP{URL: srv.URL, Transport: srv.Client().Transport, Info: client.DefaultClientInfo()}
		return mcp.Call(ctx, client.CurrentHTTPCall(cur, id), req.Tool, req.Args, mcp.CallOptions{})
	}
}

// A reply asking for input, a reply deferring to a task and a malformed
// reply are each a tool error, and nothing further is sent: the server sees
// one tools/call and no other request.
func TestMCPCallUnusableRepliesSendNothingFurther(t *testing.T) {
	for name, tc := range map[string]struct {
		reply mcptest.Reply
		code  string
	}{
		"input":     {mcptest.InputRequired(), "mcp_input_required"},
		"task":      {mcptest.Task(), "mcp_task_deferred"},
		"malformed": {mcptest.Reply{Body: []byte(`{"jsonrpc":"2.0","id":1,"result":`)}, "mcp_malformed_reply"},
		"duplicate": {mcptest.Reply{Body: []byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[],"content":[]}}`)}, "mcp_malformed_reply"},
		"error":     {mcptest.ErrorReply(mcptest.CodeInvalidParams, "no"), "mcp_protocol_error"},
	} {
		t.Run(name, func(t *testing.T) {
			fs := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("alpha", "a")}, Calls: map[string][]mcptest.Reply{"alpha": {tc.reply}}})
			srv := fs.HTTP(t)
			h, seam, turn, calls := mcpSolo(t, mcpCallHarness{wide: true, reply: mcpHTTPSeam(srv)}, `mcp_0_alpha|{"q":"a"}`)
			wantCodes(t, calls, tc.code)
			if seam.sent() != 1 || fs.Count("tools/call") != 1 || len(fs.Methods()) != 1 {
				t.Fatalf("sent %d, server saw %v, want one tools/call and nothing else", seam.sent(), fs.Methods())
			}
			if after := mcpCallsOf(t, h, turn); len(after) != 1 || after[0].State != journal.MCPStateError {
				t.Fatalf("after: %+v", after)
			}
			if got := mcpResultText(t, h, calls[0]); strings.Contains(got, "task-1") || len(got) > 400 {
				t.Fatalf("content %q carries the task or is unbounded", got)
			}
		})
	}
}

// A server-marked error is rendered under its line and is a tool error.
func TestMCPCallServerErrorIsAToolError(t *testing.T) {
	fs := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("alpha", "a")}, Calls: map[string][]mcptest.Reply{"alpha": {
		{Result: map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "nope"}}}},
	}}})
	h, _, _, calls := mcpSolo(t, mcpCallHarness{reply: mcpHTTPSeam(fs.HTTP(t))}, `mcp_0_alpha|{"q":"a"}`)
	wantCodes(t, calls, "mcp_server_error")
	if got := mcpResultText(t, h, calls[0]); got != mcp.ErrorLine+"\nnope" {
		t.Fatalf("content %q", got)
	}
}

// A timed-out call is a tool error and is not sent again: the server sees
// one tools/call.
func TestMCPCallTimedOutIsNotSentAgain(t *testing.T) {
	fs := mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("alpha", "a")}, Calls: map[string][]mcptest.Reply{"alpha": {{Delay: 5 * time.Second}}}})
	srv := fs.HTTP(t)
	h, seam, turn, calls := mcpSolo(t, mcpCallHarness{reply: mcpHTTPSeam(srv)}, `mcp_0_alpha|{"q":"a"}`, `mcp_0_alpha|{"q":"b"}`)
	wantCodes(t, calls, "mcp_timeout", "mcp_timeout")
	if seam.sent() != 2 || fs.Count("tools/call") != 2 {
		t.Fatalf("sent %d, server saw %d tools/call, want one per call and no retry", seam.sent(), fs.Count("tools/call"))
	}
	if got := mcpResultText(t, h, calls[0]); !strings.Contains(got, "not sent again") {
		t.Fatalf("content %q", got)
	}
	after := mcpCallsOf(t, h, turn)
	if len(after) != 2 || after[0].State != journal.MCPStateError || after[1].State != journal.MCPStateError {
		t.Fatalf("after: %+v", after)
	}
}

// A call the seam could not send is journaled abandoned with its cause.
func TestMCPCallNotSentIsAbandoned(t *testing.T) {
	reply := func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallNotSent, Err: errors.New("token refresh failed")}
	}
	h, _, turn, calls := mcpSolo(t, mcpCallHarness{reply: reply}, `mcp_0_alpha|{"q":"a"}`)
	wantCodes(t, calls, "mcp_not_sent")
	after := mcpCallsOf(t, h, turn)
	if len(after) != 1 || after[0].State != journal.MCPStateAbandoned || after[0].Cause != "not_sent" {
		t.Fatalf("after: %+v", after)
	}
}

// Credential values never reach the journal or the model, in a result or in
// a reason that quotes one.
func TestMCPCallResultIsScrubbed(t *testing.T) {
	scrub := mcp.NewScrubList()
	scrub.Add("s3cr3t-value")
	reply := func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "token s3cr3t-value here"}}
	}
	h, _, turn, calls := mcpSolo(t, mcpCallHarness{reply: reply, scrub: scrub}, `mcp_0_alpha|{"q":"a"}`)
	if got := mcpResultText(t, h, calls[0]); strings.Contains(got, "s3cr3t") || !strings.Contains(got, "token ") {
		t.Fatalf("result %q", got)
	}
	after := mcpCallsOf(t, h, turn)
	body, err := h.Store.Content(after[0].ResultSHA256)
	if err != nil || strings.Contains(string(body), "s3cr3t") {
		t.Fatalf("journaled body %q, %v", body, err)
	}
	reply = func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallTransport, Sent: true, Err: errors.New("connection reset by s3cr3t-value")}
	}
	h, _, _, calls = mcpSolo(t, mcpCallHarness{reply: reply, scrub: scrub}, `mcp_0_alpha|{"q":"a"}`)
	wantCodes(t, calls, "mcp_transport_error")
	if got := mcpResultText(t, h, calls[0]); strings.Contains(got, "s3cr3t") {
		t.Fatalf("reason %q", got)
	}
}

// mcpLegacySeam sends each call through a legacy HTTP session held per
// owner, opened by the real client's handshake, as the daemon would: a
// session is never shared with or resumed for another owner.
func mcpLegacySeam(t *testing.T, srv *httptest.Server) func(context.Context, engine.MCPCallRequest) mcp.CallReply {
	var mu sync.Mutex
	sessions := map[string]*client.LegacyHTTP{}
	t.Cleanup(func() {
		for _, s := range sessions {
			s.Close(context.Background())
		}
	})
	return func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		mu.Lock()
		defer mu.Unlock()
		sess := sessions[req.Owner]
		if sess == nil {
			var err error
			sess, err = client.OpenLegacyHTTP(ctx, client.LegacyHTTPConfig{URL: srv.URL, Transport: srv.Client().Transport, Info: client.DefaultClientInfo()})
			if err != nil {
				return mcp.CallReply{Kind: mcp.CallNotSent, Err: err}
			}
			sessions[req.Owner] = sess
		}
		return mcp.Call(ctx, client.LegacyHTTPCall(sess), req.Tool, req.Args, mcp.CallOptions{})
	}
}

// Under the legacy revision a remote session belongs to one participant for
// one turn: the author and a reviewer calling the same server in one turn
// each own a session, so the server sees two handshakes, and the owner of
// one participant's two calls is the same.
func TestMCPLegacyRemoteSessionIsNeverSharedByTwoParticipants(t *testing.T) {
	fs := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Legacy}, SessionID: "sess", Tools: []json.RawMessage{mcptest.NewTool("alpha", "a")}})
	srv := fs.HTTP(t)
	c := mcpCallHarness{
		revision: mcptest.Legacy,
		reply:    mcpLegacySeam(t, srv),
		scripts: map[string][]fake.Step{
			"author":   {toolStepWith(call("a1", "mcp_0_alpha", `{"q":"a"}`), call("a2", "mcp_0_alpha", `{"q":"b"}`)), allowReply(), allowReply(), enginetest.Reply(authorText), allowReply()},
			"reviewer": {toolStepWith(call("r1", "mcp_0_alpha", `{"q":"c"}`)), approveStep()},
		},
	}
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")

	if seam.sent() != 3 || fs.Count("tools/call") != 3 {
		t.Fatalf("sent %d, server saw %d tools/call", seam.sent(), fs.Count("tools/call"))
	}
	if fs.Count("initialize") != 2 {
		t.Fatalf("server saw %d handshakes, want one per participant", fs.Count("initialize"))
	}
	owners := map[string]map[string]bool{}
	for _, req := range seam.calls {
		if req.Revision != mcptest.Legacy || req.TurnID != turn {
			t.Fatalf("request %+v", req)
		}
		if owners[req.Participant] == nil {
			owners[req.Participant] = map[string]bool{}
		}
		owners[req.Participant][req.Owner] = true
	}
	if len(owners["author"]) != 1 || len(owners["reviewer"]) != 1 {
		t.Fatalf("owners %v, want one per participant", owners)
	}
	for o := range owners["author"] {
		if owners["reviewer"][o] {
			t.Fatalf("author and reviewer share the owner %q", o)
		}
	}
	recorded := mcpCallsOf(t, h, turn)
	if len(recorded) != 3 {
		t.Fatalf("%d MCP calls journaled", len(recorded))
	}
	by := map[string]int{}
	for _, r := range recorded {
		by[r.Participant]++
		if r.Revision != mcptest.Legacy || r.State != journal.MCPStateResult {
			t.Fatalf("recorded %+v", r)
		}
	}
	if by["author"] != 2 || by["reviewer"] != 1 {
		t.Fatalf("by participant: %v", by)
	}
}

// A reviewer's calls are bounded by mcp.max_reviewer_calls for the round, and
// the refusal names that rule, not the author's.
func TestMCPReviewerCallBound(t *testing.T) {
	c := mcpCallHarness{scripts: map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), allowReply()},
		"reviewer": {toolStepWith(call("r1", "mcp_0_alpha", `{"q":"a"}`), call("r2", "mcp_0_alpha", `{"q":"b"}`)), approveStep()},
	}}
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls, err := h.Store.ToolCallsByTurn(reply.TurnID, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "", "mcp_call_limit")
	if got := mcpResultText(t, h, calls[1]); !strings.Contains(got, "(mcp.max_reviewer_calls)") {
		t.Fatalf("call bound reason %q, want it to name mcp.max_reviewer_calls", got)
	}
	if seam.sent() != 1 {
		t.Fatalf("sent %d", seam.sent())
	}
}

// mcpEffectRoster is mcpCallRoster with alpha classed "effect", which the
// roster allows only in a review preset and only to the author.
const mcpEffectRoster = `
[mcp]
max_argument_bytes = 64
max_calls = 4
max_reviewer_calls = 1

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "effect"
fanout = "read"
loose = "read"

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs"]

[tools]
max_result_bytes = 1000
`

// An effect tool is staged, never sent during the turn (v9 delta, section 5):
// a call by the author to a tool the operator classed "effect" reaches
// neither the referee nor the MCP Call seam and returns a staged id; at most
// mcp.max_effects may be staged, ids are not reused, and unstage_effect
// removes one.
func TestMCPEffectToolIsStagedNotSent(t *testing.T) {
	roster := strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20\nmax_effects = 3", 1)
	stage := func(id string) transport.ToolCall { return call(id, "mcp_0_alpha", `{"q":"a"}`) }
	unstage := func(id, eid string) transport.ToolCall {
		return call(id, "unstage_effect", `{"effect_id":"`+eid+`"}`)
	}
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author": {
			toolStepWith(stage("a1"), stage("a2"), stage("a3"), stage("a4"), unstage("u1", "e2"), stage("a5"), unstage("u2", "e2"), call("a6", "mcp_1_fanout", `{"v":[1]}`)),
			allowReply(), enginetest.Reply(authorText),
		},
		"reviewer": {approveStep()},
	}}
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")

	calls, err := h.Store.ToolCallsByTurn(turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "", "", "", "mcp_effect_limit", "", "", "mcp_no_such_effect", "")
	for i, want := range map[int]string{0: "Staged as e1", 1: "Staged as e2", 2: "Staged as e3", 5: "Staged as e4", 4: "e2 is removed"} {
		if got := mcpResultText(t, h, calls[i]); !strings.Contains(got, want) {
			t.Fatalf("call %d result %q, want it to contain %q", i, got, want)
		}
	}
	if got := mcpResultText(t, h, calls[0]); !strings.Contains(got, "Nothing was sent") {
		t.Fatalf("staged result %q", got)
	}
	for _, req := range seam.calls {
		if req.Tool == "alpha" {
			t.Fatalf("effect tool was sent during the turn: %+v", req)
		}
	}
	if seam.sent() != 1 || seam.preflight != 1 {
		t.Fatalf("sent %d, preflight %d, want 1 each: only the read call reaches the referee and the seam", seam.sent(), seam.preflight)
	}
	for _, r := range mcpCallsOf(t, h, turn) {
		if r.Tool == "alpha" {
			t.Fatalf("effect tool journaled as an MCP call: %+v", r)
		}
	}
}

// With file_egress = false a string value over mcp.max_string_bytes, and
// arguments carrying 16 bytes of an attachment, in a value, in a member name
// (both of which the schema here allows) or split across two values, are
// refused before the referee and the preflight; with file_egress = true the
// same calls reach the referee and are sent.
const mcpPresendRoster = `
[mcp]
max_string_bytes = 40

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
file_egress = false
[mcp.docs.tools]
alpha = "read"
`

const mcpPresendSecret = "attachment-secret-0123456789"

func mcpPresendRun(t *testing.T, roster string, specs ...string) (*enginetest.Harness, *mcpSeam, []journal.ToolCall) {
	t.Helper()
	c := mcpCallHarness{wide: true, roster: roster + mcpCallRoster[strings.Index(mcpCallRoster, "[presets.mcpsolo]"):]}
	for range specs {
		c.referee = append(c.referee, allowReply())
	}
	c.scripts = mcpAuthorCalls(c.referee, specs...)
	h, seam := c.start(t)
	dir := workspaceDir(t)
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte(mcpPresendSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	req := toolReq("s1", "mcpsolo", dir)
	req.Attachments = []string{"secret.txt"}
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	return h, seam, toolCalls(t, h, reply.TurnID)
}

func TestMCPCallPresendChecksRefuseBeforeTheReferee(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte(mcpPresendSecret))
	h, seam, calls := mcpPresendRun(t, mcpPresendRoster,
		`mcp_0_alpha|{"q":"`+strings.Repeat("x", 41)+`"}`,
		`mcp_0_alpha|{"q":"see `+mcpPresendSecret+`"}`,
		`mcp_0_alpha|{"q":"`+b64+`"}`,
		`mcp_0_alpha|{"q":"`+mcpPresendSecret[:12]+`","r":"`+mcpPresendSecret[12:]+`"}`,
		`mcp_0_alpha|{"q":"a","`+mcpPresendSecret+`":1}`,
		`mcp_0_alpha|{"q":"fine"}`,
	)
	wantCodes(t, calls, "mcp_refused", "mcp_refused", "mcp_refused", "mcp_refused", "mcp_refused", "")
	if got := mcpResultText(t, h, calls[0]); !strings.Contains(got, "mcp_shape") {
		t.Fatalf("shape reason %q", got)
	}
	for _, c := range calls[1:5] {
		if got := mcpResultText(t, h, c); !strings.Contains(got, "mcp_canary") || strings.Contains(got, mcpPresendSecret[:16]) {
			t.Fatalf("canary reason %q", got)
		}
	}
	if seam.preflight != 1 || seam.sent() != 1 {
		t.Fatalf("preflight %d, sent %d, want 1 each: only the clean call goes on", seam.preflight, seam.sent())
	}
}

func TestMCPCallFileEgressSkipsThePresendChecks(t *testing.T) {
	h, seam, calls := mcpPresendRun(t, strings.Replace(mcpPresendRoster, "file_egress = false", "file_egress = true", 1),
		`mcp_0_alpha|{"q":"`+strings.Repeat("x", 41)+`"}`,
		`mcp_0_alpha|{"q":"see `+mcpPresendSecret+`"}`,
	)
	wantCodes(t, calls, "", "")
	if seam.sent() != 2 {
		t.Fatalf("sent %d, want 2", seam.sent())
	}
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range st.Participants {
		if w.ID == "author" && (len(w.MCPFileEgress) != 1 || w.MCPFileEgress[0] != "docs") {
			t.Fatalf("author MCPFileEgress = %v, want [docs]", w.MCPFileEgress)
		}
	}
}

// Bytes the model read with a file tool are in the turn's corpus: a later MCP
// call carrying 16 of them is refused before the referee.
func TestMCPCallPresendRefusesBytesOfAFileRead(t *testing.T) {
	c := mcpCallHarness{wide: true, roster: mcpPresendRoster + strings.Replace(mcpCallRoster[strings.Index(mcpCallRoster, "[presets.mcpsolo]"):], `tools = ["mcp:docs"]`, `tools = ["read", "mcp:docs"]`, 1)}
	// The read call is not an MCP call, so only the MCP call reaches the referee.
	c.referee = []fake.Step{allowReply()}
	tcs := []transport.ToolCall{
		call("c0", "read_file", `{"path":"secret.txt"}`),
		call("c1", "mcp_0_alpha", `{"q":"`+mcpPresendSecret[:20]+`"}`),
	}
	c.scripts = map[string][]fake.Step{"author": {toolStepWith(tcs...), enginetest.Reply(authorText)}}
	h, seam := c.start(t)
	dir := workspaceDir(t)
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte(mcpPresendSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	reply, err := h.Engine.Submit(toolReq("s1", "mcpsolo", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCodes(t, calls, "", "mcp_refused")
	if seam.preflight != 0 || seam.sent() != 0 {
		t.Fatalf("preflight %d, sent %d, want none", seam.preflight, seam.sent())
	}
}

// The candidate binds the staged effects (v9 delta, section 5): the frozen
// candidate hash is the one computed with the effects document of the list
// staged in the turn, and differs from the one computed without it.
func TestMCPStagedEffectsBindCandidateHash(t *testing.T) {
	c := mcpCallHarness{roster: mcpEffectRoster, scripts: map[string][]fake.Step{
		"author":   {toolStepWith(call("a1", "mcp_0_alpha", `{"q":"a"}`)), enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	}}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")

	var frozen string
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvCandidateFrozen); ok && ev.TurnID == turn {
			frozen = p.CandidateHash
		}
	}
	calls, err := h.Store.ToolCallsByTurn(turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	row, err := h.Store.GetTurn(turn)
	if err != nil {
		t.Fatal(err)
	}
	argSum := sha256.Sum256([]byte(`{"q":"a"}`))
	id := candidate.Identity{
		ManifestHash:    *h.Engine.Hello().ManifestHash,
		TurnID:          turn,
		AuthorAttemptID: attemptsOf(h, turn, "author")[1],
		Content:         []byte(authorText),
	}
	if row.ContextHash != nil {
		id.ContextHash = *row.ContextHash
	}
	for _, r := range calls {
		if r.Result != nil && r.Result.ResultSHA256 != "" {
			id.Evidence = append(id.Evidence, candidate.EvidencePair{CallID: r.ID, ResultSHA256: r.Result.ResultSHA256})
		}
	}
	without, err := candidate.Hash(id)
	if err != nil {
		t.Fatal(err)
	}
	id.EffectsHash, err = mcp.EffectsHash([]mcp.Effect{{
		ID: "e1", Server: "docs", Identity: mcpCallIdentity, Tool: "alpha",
		Pin: mcpDef(t, mcpToolJSON("alpha", "searches")).Pin, ArgumentsSHA256: hex.EncodeToString(argSum[:]),
	}})
	if err != nil {
		t.Fatal(err)
	}
	with, err := candidate.Hash(id)
	if err != nil {
		t.Fatal(err)
	}
	if with == without {
		t.Fatal("the effects line does not change the candidate hash")
	}
	if frozen != with {
		t.Fatalf("frozen candidate hash %s, want %s (without effects: %s)", frozen, with, without)
	}
}

// Every reviewer's request carries each staged effect with its arguments and
// pinned definition, and the approved turn has an effect set with the canary
// set stored.
func TestMCPReviewerRequestCarriesEffectsAndApprovalStoresSet(t *testing.T) {
	c := mcpCallHarness{roster: mcpEffectRoster, scripts: map[string][]fake.Step{
		"author":   {toolStepWith(call("a1", "mcp_0_alpha", `{"q":"a"}`)), enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	}}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")

	reviews := h.Adapters["reviewer"].Calls()
	if len(reviews) != 1 {
		t.Fatalf("reviewer calls = %d, want 1", len(reviews))
	}
	var user string
	for _, m := range reviews[0].Request.Messages {
		if m.Role == "user" {
			user = m.Content
		}
	}
	for _, want := range []string{"BEGIN EFFECT e1 =====", "Server: docs", "Tool: alpha", `{"q":"a"}`, string(mcpDef(t, mcpToolJSON("alpha", "searches")).Bytes)} {
		if !strings.Contains(user, want) {
			t.Fatalf("reviewer request lacks %q:\n%s", want, user)
		}
	}

	var set journal.EffectSet
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		set, err = tx.EffectSet(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(set.Effects) != 1 || set.Effects[0].Tool != "alpha" || set.State() != journal.EffectSetAppliable || len(set.Canary) == 0 {
		t.Fatalf("effect set %+v", set)
	}
}

// An incomplete turn with a candidate and staged effects that is overridden
// has an effect set with the canary set stored.
func TestMCPOverriddenTurnHasEffectSet(t *testing.T) {
	c := mcpCallHarness{roster: mcpEffectRoster, scripts: map[string][]fake.Step{
		"author":   {toolStepWith(call("a1", "mcp_0_alpha", `{"q":"a"}`)), enginetest.Reply(authorText)},
		"reviewer": {blockStep("b1")},
	}}
	h, _ := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	if row := waitEnded(t, h, turn); row.TerminalState != engine.StateIncomplete {
		t.Fatalf("turn ended %q, want incomplete", row.TerminalState)
	}
	if err := h.Engine.Override(turn, "false alarm"); err != nil {
		t.Fatal(err)
	}
	var set journal.EffectSet
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		set, err = tx.EffectSet(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(set.Effects) != 1 || set.Effects[0].Tool != "alpha" || len(set.Canary) == 0 {
		t.Fatalf("effect set %+v", set)
	}
}
