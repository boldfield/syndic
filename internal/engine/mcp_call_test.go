package engine_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Tests of a read call (v9 delta, section 4, steps 1 and 4, and "Result").

const mcpCallRoster = `
[mcp]
max_argument_bytes = 64
max_calls = 4

[mcp.docs]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.docs.tools]
alpha = "read"
bulk = "read"

[presets.mcpsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:docs"]

[tools]
max_result_bytes = 100
`

const (
	mcpCallIdentity = "id-1234"
	mcpBulkJSON     = `{"name":"bulk","description":"many","inputSchema":{"type":"object","properties":{"v":{"type":"array","items":{"type":"integer"},"uniqueItems":true}}}}`
)

// mcpCalled records what the fake server saw.
type mcpCalled struct {
	mu        sync.Mutex
	calls     []engine.MCPCallRequest
	preflight int
	journaled []journal.MCPCall // what the journal held when each call was sent
}

func (c *mcpCalled) sent() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

// mcpCallRun runs a solo turn whose author makes the calls, each written
// "name|arguments", against a fake server that answers with reply; allow is
// whether a preflight stands in for the referee.
func mcpCallRun(t *testing.T, reply func(ctx context.Context) mcp.CallReply, allow bool, specs ...string) (*enginetest.Harness, string, *mcpCalled) {
	t.Helper()
	return mcpCallRunWith(t, mcpCallRoster, nil, reply, allow, specs...)
}

func mcpCallRunWith(t *testing.T, rosterExtra string, scrub *mcp.ScrubList, reply func(ctx context.Context) mcp.CallReply, allow bool, specs ...string) (*enginetest.Harness, string, *mcpCalled) {
	t.Helper()
	alpha := mcpToolJSON("alpha", "searches")
	rec := &mcpCalled{}
	var h *enginetest.Harness
	opts := engine.MCPOptions{
		List: func(ctx context.Context, s string, c config.MCPServer, o mcp.ListOptions) (engine.MCPListed, error) {
			l, err := mcpFakeList(client2026, alpha, mcpBulkJSON)(ctx, s, c, o)
			l.Identity = mcpCallIdentity
			return l, err
		},
		Call: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
			var seen []journal.MCPCall
			_ = h.Store.Tx(func(tx *journal.Tx) error {
				var err error
				seen, err = tx.MCPCallsByTurn(req.TurnID)
				return err
			})
			rec.mu.Lock()
			rec.calls = append(rec.calls, req)
			rec.journaled = seen
			rec.mu.Unlock()
			return reply(ctx)
		},
		Scrub: scrub,
	}
	if allow {
		opts.Preflight = func(context.Context, engine.MCPCallRequest) error {
			rec.mu.Lock()
			rec.preflight++
			rec.mu.Unlock()
			return nil
		}
	}
	var tcs []transport.ToolCall
	for i, s := range specs {
		name, args, _ := strings.Cut(s, "|")
		tcs = append(tcs, call(fmt.Sprintf("c%d", i), name, args))
	}
	steps := []fake.Step{toolStepWith(tcs...), enginetest.Reply(authorText)}
	h = enginetest.New(t, refereeRoster(rosterExtra), map[string][]fake.Step{"author": steps},
		append(refereeOpts(), enginetest.WithMCP(opts), enginetest.NoStart())...)
	mcpPinFile(t, h.RosterPath, alpha, mcpBulkJSON)
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	turn := mcpSubmit(t, h, "s1")
	wantEnd(t, h, turn, engine.StateSoloComplete, "solo_ok")
	return h, turn, rec
}

func ok(context.Context) mcp.CallReply {
	return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "found it"}}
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

// Arguments with a duplicate member name, invalid against the pinned schema,
// over the size bound, exhausting the validation bound, or past the call bound
// are refused before the referee.
func TestMCPCallRefusedBeforeTheReferee(t *testing.T) {
	big := make([]string, 200)
	for i := range big {
		big[i] = fmt.Sprint(i)
	}
	exhaust := `{"v":[` + strings.Join(big, ",") + `]}`
	h, turn, rec := mcpCallRun(t, ok, true,
		`mcp_0_alpha|{"q":"a","q":"b"}`,
		`mcp_0_alpha|{"q":1}`,
		`mcp_0_alpha|{"q":"`+strings.Repeat("x", 100)+`"}`,
		`mcp_0_alpha|[]`,
		`mcp_1_bulk|`+exhaust,
	)
	_ = h
	calls := toolCalls(t, h, turn)
	want := []string{"mcp_arguments_malformed", "mcp_arguments_invalid", "mcp_arguments_too_large", "mcp_arguments_malformed", "mcp_arguments_too_large"}
	got := codes(calls)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("codes = %v, want %v", got, want)
	}
	if rec.preflight != 0 || rec.sent() != 0 {
		t.Fatalf("preflight %d, sent %d, want neither", rec.preflight, rec.sent())
	}
}

func TestMCPCallValidationBoundIsRefused(t *testing.T) {
	big := make([]string, 300)
	for i := range big {
		big[i] = fmt.Sprint(i)
	}
	// Within the argument bound only because this roster raises it.
	roster := strings.Replace(mcpCallRoster, "max_argument_bytes = 64", "max_argument_bytes = 16384", 1)
	h, turn, rec := mcpCallRunWith(t, roster, nil, ok, true, `mcp_1_bulk|{"v":[`+strings.Join(big, ",")+`]}`)
	if got := codes(toolCalls(t, h, turn)); len(got) != 1 || got[0] != "mcp_validation_bound" {
		t.Fatalf("codes = %v, want mcp_validation_bound", got)
	}
	if rec.preflight != 0 || rec.sent() != 0 {
		t.Fatalf("preflight %d, sent %d", rec.preflight, rec.sent())
	}
}

// A call past mcp.max_calls is refused before the referee.
func TestMCPCallPastTheCallBound(t *testing.T) {
	var specs []string
	for i := 0; i < 5; i++ {
		specs = append(specs, `mcp_0_alpha|{"q":"a"}`)
	}
	h, turn, rec := mcpCallRun(t, ok, true, specs...)
	got := codes(toolCalls(t, h, turn))
	want := []string{"", "", "", "", "mcp_call_limit"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("codes = %v, want %v", got, want)
	}
	if rec.preflight != 4 || rec.sent() != 4 {
		t.Fatalf("preflight %d, sent %d, want 4 each", rec.preflight, rec.sent())
	}
}

// The call is journaled before it is sent, with its server identity, pin and
// revision; the session owner is the participant for the turn.
func TestMCPCallJournaledBeforeSent(t *testing.T) {
	h, turn, rec := mcpCallRun(t, ok, true, `mcp_0_alpha|{"q":"a"}`)
	if rec.sent() != 1 || len(rec.journaled) != 1 {
		t.Fatalf("sent %d, journaled at send %d", rec.sent(), len(rec.journaled))
	}
	j := rec.journaled[0]
	if j.State != journal.MCPStateSent || j.ServerIdentity != mcpCallIdentity || j.Revision != client2026 || j.PinSHA256 == "" {
		t.Fatalf("journaled at send: %+v", j)
	}
	if want := mcpDef(t, mcpToolJSON("alpha", "searches")).Pin; j.PinSHA256 != want {
		t.Fatalf("pin %s, want %s", j.PinSHA256, want)
	}
	if string(rec.calls[0].Args) != `{"q":"a"}` || rec.calls[0].Owner != "turn:"+turn+"/author" {
		t.Fatalf("request %+v", rec.calls[0])
	}
	calls := toolCalls(t, h, turn)
	if calls[0].Result == nil || calls[0].Result.Status != journal.ToolCallExecuted || mcpResultText(t, h, calls[0]) != "found it" {
		t.Fatalf("result %+v", calls[0].Result)
	}
	var after []journal.MCPCall
	_ = h.Store.Tx(func(tx *journal.Tx) error {
		var err error
		after, err = tx.MCPCallsByTurn(turn)
		return err
	})
	if len(after) != 1 || after[0].State != journal.MCPStateResult {
		t.Fatalf("after: %+v", after)
	}
}

// Without a referee the production call is a tool error that sends nothing.
func TestMCPCallWithoutRefereeIsAToolError(t *testing.T) {
	h, turn, rec := mcpCallRun(t, ok, false, `mcp_0_alpha|{"q":"a"}`)
	if got := codes(toolCalls(t, h, turn)); len(got) != 1 || got[0] != "mcp_referee_unavailable" {
		t.Fatalf("codes = %v", got)
	}
	if rec.sent() != 0 {
		t.Fatal("sent")
	}
}

// A result over tools.max_result_bytes is an error, not truncated.
func TestMCPCallResultOverTheBoundIsAnError(t *testing.T) {
	reply := func(context.Context) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: strings.Repeat("r", 101)}}
	}
	h, turn, rec := mcpCallRun(t, reply, true, `mcp_0_alpha|{"q":"a"}`)
	calls := toolCalls(t, h, turn)
	if got := codes(calls); got[0] != "mcp_result_too_large" || strings.Contains(mcpResultText(t, h, calls[0]), "rrrr") {
		t.Fatalf("codes %v, content %q", got, mcpResultText(t, h, calls[0]))
	}
	if rec.sent() != 1 {
		t.Fatalf("sent %d", rec.sent())
	}
}

// A reply asking for input, one deferring to a task and a malformed one are
// each a tool error, and nothing further is sent.
func TestMCPCallUnusableRepliesAreToolErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		reply mcp.CallReply
		code  string
	}{
		"input":     {mcp.CallReply{Kind: mcp.CallInputRequired, Sent: true}, "mcp_input_required"},
		"task":      {mcp.CallReply{Kind: mcp.CallTask, Sent: true}, "mcp_task_deferred"},
		"malformed": {mcp.CallReply{Kind: mcp.CallMalformed, Sent: true, Err: mcp.ErrMalformedReply}, "mcp_malformed_reply"},
	} {
		t.Run(name, func(t *testing.T) {
			h, turn, rec := mcpCallRun(t, func(context.Context) mcp.CallReply { return tc.reply }, true, `mcp_0_alpha|{"q":"a"}`)
			if got := codes(toolCalls(t, h, turn)); got[0] != tc.code {
				t.Fatalf("codes = %v, want %s", got, tc.code)
			}
			if rec.sent() != 1 {
				t.Fatalf("sent %d, want exactly one", rec.sent())
			}
		})
	}
}

// A timed-out call is a tool error and is not sent again.
func TestMCPCallTimedOutIsNotSentAgain(t *testing.T) {
	reply := func(ctx context.Context) mcp.CallReply {
		<-ctx.Done()
		return mcp.CallReply{Kind: mcp.CallCancelled, Sent: true, Err: ctx.Err()}
	}
	h, turn, rec := mcpCallRun(t, reply, true, `mcp_0_alpha|{"q":"a"}`)
	if got := codes(toolCalls(t, h, turn)); got[0] != "mcp_timeout" {
		t.Fatalf("codes = %v", got)
	}
	if rec.sent() != 1 {
		t.Fatalf("sent %d, want exactly one", rec.sent())
	}
}

// Credential values never reach the journal or the model.
func TestMCPCallResultIsScrubbed(t *testing.T) {
	reply := func(context.Context) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "token s3cr3t-value here"}}
	}
	scrub := mcp.NewScrubList()
	scrub.Add("s3cr3t-value")
	h, turn, _ := mcpCallRunWith(t, mcpCallRoster, scrub, reply, true, `mcp_0_alpha|{"q":"a"}`)
	calls := toolCalls(t, h, turn)
	if strings.Contains(mcpResultText(t, h, calls[0]), "s3cr3t") {
		t.Fatalf("result %q", mcpResultText(t, h, calls[0]))
	}
}

// resultText is the content the model received for a journaled call.
func mcpResultText(t *testing.T, h *enginetest.Harness, c journal.ToolCall) string {
	t.Helper()
	b, err := h.Store.Content(c.Result.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
