package engine_test

import (
	"context"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// A turn that ends inside the author's tool step (v13 delta, section 4; v9
// delta, section 9): the call under way is abandoned where it stands, with
// the charges made up to that point, and every later call of the step is
// abandoned without entering. The turn is over, so no request follows in
// which a count could be read; each test here reads the author's live MCP
// count inside the call at the moment the turn is ended, and the journal
// after. The role's call of an entered call is charged in the step, whose
// count a turn that ended never adds to the author's (turn.go, the step's
// outcome is dispatched only for a step that did not end).

// ender cancels the turn once, from inside a call of the author's step, and
// records the author's live MCP count as it stood at that moment. The turn
// it cancels is the one the callback is given (the hook's, the referee
// request's or the MCP request's own turn id), never one the test goroutine
// stores after Submit returns: Submit starts the turn's goroutine before it
// returns, so a callback may run before any such store.
type ender struct {
	h    *enginetest.Harness
	once sync.Once
	// turn is the turn id the callback was given, "" until it ran.
	turn string
	// mcp is the live MCP count read just before the turn was cancelled,
	// -1 until it is.
	mcp int
}

func (x *ender) end(t *testing.T, turnID string) {
	x.once.Do(func() {
		x.turn = turnID
		x.mcp = x.h.Engine.MCPCallsUsed("author")
		if err := x.h.Engine.Cancel(turnID); err != nil {
			t.Errorf("cancel: %v", err)
		}
	})
}

// byIndexCall is the call of docs/alpha by index with the inner arguments.
func byIndexCall(id, inner string) transport.ToolCall {
	return call(id, tools.NameMCPCall, `{"server":"docs","tool":"alpha","arguments":`+inner+`}`)
}

// byIndexDescribe is the describe of docs/alpha.
func byIndexDescribe(id string) transport.ToolCall {
	return call(id, tools.NameMCPDescribe, `{"server":"docs","tool":"alpha"}`)
}

// runEnded submits c's mcpsolo turn and waits for it to end cancelled, as a
// fixture inside the step ends it through x; the turn the fixture was given
// and ended must be the one submitted.
func runEnded(t *testing.T, c mcpCallHarness, x *ender) (*enginetest.Harness, *mcpSeam, string, []journal.ToolCall) {
	t.Helper()
	if c.pin == nil {
		c.pin = []string{"docs", "wiki"}
	}
	h, seam := c.start(t)
	x.h = h
	reply, err := h.Engine.Submit(toolReq("s1", "mcpsolo", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	turn := reply.TurnID
	wantEnd(t, h, turn, engine.StateCancelled, "cancelled")
	if x.turn != turn {
		t.Fatalf("the fixture ended turn %q, want the submitted turn %q", x.turn, turn)
	}
	return h, seam, turn, toolCalls(t, h, turn)
}

// wantAbandonedFrom fails unless every call is abandoned: the first entered
// under the configured limit, each later one not entered.
func wantAbandonedFrom(t *testing.T, who string, calls []journal.ToolCall, n int) {
	t.Helper()
	if len(calls) != n {
		t.Fatalf("%s: %d calls journaled, want %d", who, len(calls), n)
	}
	for i, c := range calls {
		if c.Status != journal.ToolCallAbandoned || (c.Result != nil && c.Result.ErrorCode != "") {
			t.Fatalf("%s: call %d status %q result %+v, want abandoned", who, i, c.Status, c.Result)
		}
		if i == 0 {
			wantEntered(t, c, 1000)
		} else {
			wantNotEntered(t, c)
		}
	}
}

// A turn ended as a call by index enters its tool (the re-check after the
// hook, before the envelope is re-read or the call resolved), through either
// built-in: the call is abandoned, entered under the limit in force, with no
// MCP call charged, none journaled, nothing sent and no referee asked; the
// later call of the step is abandoned without entering; no request follows.
func TestMCPByIndexEndedAsTheCallEntersIsAbandoned(t *testing.T) {
	for _, first := range []string{tools.NameMCPDescribe, tools.NameMCPCall} {
		t.Run(first, func(t *testing.T) {
			x := &ender{mcp: -1}
			c0 := byIndexDescribe("c0")
			if first == tools.NameMCPCall {
				c0 = byIndexCall("c0", `{"q":"a"}`)
			}
			c := mcpCallHarness{
				roster: mcpIndexRoster,
				scripts: map[string][]fake.Step{"author": {
					toolStepWith(c0, byIndexCall("c1", `{"q":"b"}`)),
					enginetest.Reply("never"),
				}},
				options: []enginetest.Option{enginetest.WithBeforeToolEffect(func(turnID, _, name string) {
					if name == first {
						x.end(t, turnID)
					}
				})},
			}
			h, seam, turn, calls := runEnded(t, c, x)
			wantAbandonedFrom(t, first, calls, 2)
			if x.mcp != 0 {
				t.Fatalf("live MCP count %d as the turn ended, want 0: nothing is charged before the checks", x.mcp)
			}
			wantNoMCPCalls(t, first, h, seam, turn)
			if n := len(requestsOf(h, "author")); n != 1 {
				t.Fatalf("%d author requests, want the step alone: no referee request and no request follows", n)
			}
		})
	}
}

// A turn ended while the referee decides a call by index, whatever the
// referee answers: the call is abandoned, entered under the limit in force,
// after the charge of one MCP call (read live inside the referee's reply),
// with the preflight run, nothing sent and no MCP call journaled; the later
// calls of the step, a describe and a call, are abandoned without entering;
// no request follows the referee's. The same directly.
func TestMCPCallByIndexEndedOnItsRefereeIsAbandoned(t *testing.T) {
	for _, answer := range []string{"allow it is fine", "deny it is not"} {
		t.Run(answer, func(t *testing.T) {
			runs := map[string][]transport.ToolCall{
				"by index": {byIndexCall("c0", `{"q":"a"}`), byIndexDescribe("c1"), byIndexCall("c2", `{"q":"b"}`)},
				"direct":   {call("c0", "mcp_0_alpha", `{"q":"a"}`), call("c1", "mcp_0_alpha", `{"q":"b"}`)},
			}
			rosters := map[string]string{"by index": mcpIndexRoster, "direct": directRoster}
			for who, calls := range runs {
				x := &ender{mcp: -1}
				late := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
					x.end(t, req.Envelope.TurnID)
					return answer
				})
				c := mcpCallHarness{
					roster:  rosters[who],
					scripts: map[string][]fake.Step{"author": {toolStepWith(calls...), late, enginetest.Reply("never")}},
				}
				h, seam, turn, journaled := runEnded(t, c, x)
				wantAbandonedFrom(t, who, journaled, len(calls))
				if x.mcp != 1 {
					t.Fatalf("%s: live MCP count %d as the turn ended, want 1: the checks charged the call", who, x.mcp)
				}
				if n := len(mcpCallsOf(t, h, turn)); n != 0 || seam.sent() != 0 || seam.preflight != 1 {
					t.Fatalf("%s: %d mcp calls journaled, %d sent, %d preflights, want 0, 0 and 1", who, n, seam.sent(), seam.preflight)
				}
				if n := len(requestsOf(h, "author")); n != 2 {
					t.Fatalf("%s: %d author requests, want the step and the referee's: no request follows", who, n)
				}
			}
		})
	}
}

// A turn ended while a call by index is in flight, between the send and the
// reply: the call is abandoned, entered under the limit in force, after the
// charge of one MCP call (read live inside the seam's reply); the one MCP
// call journaled is abandoned with the cause the cancel gives, and the reply
// that came back is delivered to no one; the later call of the step is
// abandoned without entering; no request follows the referee's. The same
// directly.
func TestMCPCallByIndexEndedInFlightIsAbandoned(t *testing.T) {
	runs := map[string][]transport.ToolCall{
		"by index": {byIndexCall("c0", `{"q":"a"}`), byIndexDescribe("c1")},
		"direct":   {call("c0", "mcp_0_alpha", `{"q":"a"}`), call("c1", "mcp_0_alpha", `{"q":"b"}`)},
	}
	rosters := map[string]string{"by index": mcpIndexRoster, "direct": directRoster}
	for who, calls := range runs {
		x := &ender{mcp: -1}
		c := mcpCallHarness{
			roster: rosters[who],
			reply: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
				x.end(t, req.TurnID)
				return okReply(ctx, req)
			},
			scripts: map[string][]fake.Step{"author": {toolStepWith(calls...), allowReply(), enginetest.Reply("never")}},
		}
		h, seam, turn, journaled := runEnded(t, c, x)
		wantAbandonedFrom(t, who, journaled, len(calls))
		if x.mcp != 1 {
			t.Fatalf("%s: live MCP count %d as the turn ended, want 1: the checks charged the call", who, x.mcp)
		}
		recs := mcpCallsOf(t, h, turn)
		if len(recs) != 1 || seam.sent() != 1 || seam.preflight != 1 {
			t.Fatalf("%s: %d mcp calls journaled, %d sent, %d preflights, want 1 each", who, len(recs), seam.sent(), seam.preflight)
		}
		if recs[0].State != journal.MCPStateAbandoned || recs[0].Cause != journal.ExecCauseCancelled || recs[0].ResultSHA256 != "" {
			t.Fatalf("%s: mcp call %+v, want abandoned with cause %q and no result", who, recs[0], journal.ExecCauseCancelled)
		}
		if n := len(requestsOf(h, "author")); n != 2 {
			t.Fatalf("%s: %d author requests, want the step and the referee's: no request follows", who, n)
		}
	}
}
