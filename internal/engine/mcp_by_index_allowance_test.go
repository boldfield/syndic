package engine_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// Tests of an MCP call resolved by index under the allowance (v18 delta,
// section 3, "Which refusal a call gets", and section 9): each is run by index
// and directly, and the two must agree.

// allowanceRoster sets the result limit and the floor of mcpIndexRoster.
func allowanceRoster(roster, maxResult, floor string, maxCalls int) string {
	roster = strings.Replace(roster, "max_result_bytes = 1000", "max_result_bytes = "+maxResult, 1)
	roster = strings.Replace(roster, "[tools]\n", "[tools]\nresult_floor_bytes = "+floor+"\n", 1)
	if maxCalls > 0 {
		roster = strings.Replace(roster, "[tools]\n", "[tools]\nmax_calls_per_turn = "+strconv.Itoa(maxCalls)+"\n", 1)
	}
	return roster
}

// allowRefereeReplies is n allowing referee replies, one for each call that is sent.
func allowRefereeReplies(n int) []fake.Step {
	var out []fake.Step
	for range n {
		out = append(out, allowReply())
	}
	return out
}

func TestMCPCallByIndexSchemaRefusalUnderTheAllowance(t *testing.T) {
	for _, tc := range []struct {
		name             string
		floor            string
		bound            int
		perTurn          int
		specs            []string // the inner arguments, by call
		want             []string
		entered          []bool
		sent, used, role int
	}{
		{"above the floor", "512", 0, 0, []string{`{"q":1}`, `{"q":"ok"}`}, []string{"mcp_arguments_invalid", ""}, []bool{true, true}, 1, 1, 2},
		{"below the floor", "65536", 30000, 0, []string{`{"q":1}`, `{"q":"ok"}`}, []string{tools.ErrCodeContextLimit, tools.ErrCodeContextLimit}, []bool{false, false}, 0, 0, 0},
		{"call bound spent", "512", 0, 1, []string{`{"q":"ok"}`, `{"q":1}`}, []string{"", "call_limit"}, []bool{true, false}, 1, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const maxResult = "65536"
			var opts []enginetest.Option
			if tc.bound > 0 {
				opts = append(opts, enginetest.WithContextBound("author", tc.bound))
			}
			run := func(roster string, spec func(string) string) innerRun {
				var specs []string
				for _, in := range tc.specs {
					specs = append(specs, spec(in))
				}
				c := mcpCallHarness{roster: allowanceRoster(roster, maxResult, tc.floor, tc.perTurn), referee: allowRefereeReplies(tc.sent), opts: opts}
				return runInnerCallsWith(t, c, "mcpsolo", specs...)
			}
			got, want := run(mcpIndexRoster, byIndexSpec), run(directRoster, directSpec)
			for who, r := range map[string]innerRun{"by index": got, "direct": want} {
				wantCodes(t, r.calls, tc.want...)
				for i, c := range r.calls {
					if e := c.Result.Entered; e == nil || *e != tc.entered[i] {
						t.Errorf("%s: call %d entered %v, want %v", who, i, e, tc.entered[i])
					}
				}
				if r.seam.sent() != tc.sent || r.mcpUsed != tc.used || r.roleUsed != tc.role {
					t.Errorf("%s: sent %d, MCP count %d, call bound count %d, want %d, %d and %d", who, r.seam.sent(), r.mcpUsed, r.roleUsed, tc.sent, tc.used, tc.role)
				}
			}
		})
	}
}

// A call that fails the schema takes one call from the call bound and none from
// the MCP bound: with one MCP call allowed, it is followed by a good call that
// is sent, and then a further good call is the MCP bound's.
func TestMCPCallByIndexSchemaRefusalLeavesTheMCPBoundAndItIsThenReached(t *testing.T) {
	roster := func(r string) string {
		return strings.Replace(allowanceRoster(r, "65536", "512", 0), "max_calls = 4", "max_calls = 1", 1)
	}
	run := func(r string, spec func(string) string) innerRun {
		c := mcpCallHarness{roster: roster(r), referee: allowRefereeReplies(1)}
		return runInnerCallsWith(t, c, "mcpsolo", spec(`{"q":1}`), spec(`{"q":"ok"}`), spec(`{"q":"ok"}`))
	}
	for who, r := range map[string]innerRun{"by index": run(mcpIndexRoster, byIndexSpec), "direct": run(directRoster, directSpec)} {
		wantCodes(t, r.calls, "mcp_arguments_invalid", "", "mcp_call_limit")
		for i, c := range r.calls {
			if e := c.Result.Entered; e == nil || !*e {
				t.Errorf("%s: call %d not entered", who, i)
			}
		}
		if r.seam.sent() != 1 || r.mcpUsed != 1 || r.roleUsed != 3 {
			t.Errorf("%s: sent %d, MCP count %d, call bound count %d, want 1, 1 and 3", who, r.seam.sent(), r.mcpUsed, r.roleUsed)
		}
	}
}

// An mcp_call whose envelope is invalid has its error before anything runs,
// at most 256 bytes: one that echoes a long member name is replaced.
func TestMCPCallByIndexEnvelopeErrorIsDecidedInTheSkeleton(t *testing.T) {
	long := strings.Repeat("m", 400)
	r := runInnerCalls(t, mcpIndexRoster, allowRefereeReplies(1),
		`mcp_call|{"server":"docs","tool":"alpha","`+long+`":1}`,
		`mcp_call|{"server":"docs"}`,
		byIndexSpec(`{"q":"ok"}`))
	wantCodes(t, r.calls, tools.ErrCodeBadArguments, tools.ErrCodeBadArguments, "")
	for i := range 2 {
		if e := r.calls[i].Result.Entered; e == nil || *e {
			t.Errorf("call %d entered %v", i, e)
		}
		if text := mcpResultText(t, r.h, r.calls[i]); len(text) > tools.MaxFixedTextBytes {
			t.Errorf("call %d: %d bytes", i, len(text))
		}
	}
	if text := mcpResultText(t, r.h, r.calls[0]); !strings.Contains(text, "is not shown") {
		t.Errorf("long envelope error not replaced: %q", text)
	}
	if r.seam.sent() != 1 || r.mcpUsed != 1 {
		t.Errorf("sent %d, MCP count %d", r.seam.sent(), r.mcpUsed)
	}
}

// The skeleton prices an mcp_call whose envelope is invalid at its own capped
// answer, not at a reservation. The bound leaves room for a valid call ahead of
// a bad envelope, but not ahead of a second valid call, which is priced at its
// reservation of 256 bytes: so the valid call is entered and sent in the one
// case and refused for want of room in the other.
func TestMCPCallByIndexEnvelopeErrorIsPricedInTheSkeletonNotReserved(t *testing.T) {
	run := func(bound, referee int, specs ...string) innerRun {
		c := mcpCallHarness{
			roster:  allowanceRoster(mcpIndexRoster, "65536", "512", 0),
			referee: allowRefereeReplies(referee),
			opts:    []enginetest.Option{enginetest.WithContextBound("author", bound)},
		}
		return runInnerCallsWith(t, c, "mcpsolo", specs...)
	}
	bad := run(11400, 1, byIndexSpec(`{"q":"ok"}`), `mcp_call|{"server":"docs"}`)
	wantCodes(t, bad.calls, "", tools.ErrCodeBadArguments)
	if e := bad.calls[0].Result.Entered; e == nil || !*e || bad.seam.sent() != 1 {
		t.Errorf("valid call ahead of a bad envelope: entered %v, sent %d, want entered and 1", e, bad.seam.sent())
	}
	// An envelope whose error echoes a long member name is priced at its
	// replacement, held to 256 bytes, not at the error as first written: priced
	// uncapped it would leave the valid call ahead of it below the floor. The
	// bound is larger, for the long member the call carries into the request.
	long := run(11925, 1, byIndexSpec(`{"q":"ok"}`), `mcp_call|{"server":"docs","tool":"alpha","`+strings.Repeat("m", 400)+`":1}`)
	wantCodes(t, long.calls, "", tools.ErrCodeBadArguments)
	if e := long.calls[0].Result.Entered; e == nil || !*e || long.seam.sent() != 1 {
		t.Errorf("valid call ahead of a long bad envelope: entered %v, sent %d, want entered and 1", e, long.seam.sent())
	}
	if text := mcpResultText(t, long.h, long.calls[1]); len(text) > tools.MaxFixedTextBytes || !strings.Contains(text, "is not shown") {
		t.Errorf("long envelope error not replaced within %d bytes: %q", tools.MaxFixedTextBytes, text)
	}
	// The control: the same bound with a second valid call in place of the bad envelope.
	control := run(11400, 0, byIndexSpec(`{"q":"ok"}`), byIndexSpec(`{"q":"ok"}`))
	wantCodes(t, control.calls, tools.ErrCodeContextLimit, tools.ErrCodeContextLimit)
	if control.seam.sent() != 0 {
		t.Errorf("control: sent %d, want 0", control.seam.sent())
	}
}
