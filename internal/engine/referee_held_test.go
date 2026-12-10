package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of a referee request under uncertain-capacity holds: it is refused for
// held capacity only when the holds on the caller's pool whose requests have
// returned leave the pool no slot. Each runs an author whose one tool step
// makes calls of one kind, web_fetch, bash or an MCP read, through the
// engine: the referee's replies are scripted on the author's adapter, a
// referee timeout opens a hold, and each test checks what reached the
// referee, what the call itself sent and the decisions recorded.

// heldKind is a kind of call that needs the referee.
type heldKind struct {
	name   string
	preset string
	call   func(i int) transport.ToolCall
}

func heldKinds() []heldKind {
	return []heldKind{
		{"web_fetch", "webonly", func(i int) transport.ToolCall {
			return fetchCall("c"+strconv.Itoa(i), "https://"+fetchHost+"/page"+strconv.Itoa(i))
		}},
		{"bash", "exec", func(i int) transport.ToolCall {
			args, _ := json.Marshal(map[string]string{"command": "echo " + strconv.Itoa(i)})
			return call("c"+strconv.Itoa(i), tools.NameBash, string(args))
		}},
		{"mcp read", "mcpsolo", func(i int) transport.ToolCall {
			return call("c"+strconv.Itoa(i), "mcp_0_alpha", fmt.Sprintf(`{"q":"%d"}`, i))
		}},
	}
}

func timedOutStep() fake.Step {
	return fake.Step{Kind: fake.StepKindReply, Status: transport.StatusInterrupted, TransportStatus: transport.TransportStatusTimeout}
}

// allowFor is the referee's allow for a call of the kind.
func allowFor(k heldKind) fake.Step {
	if k.name == "bash" {
		return enginetest.Reply(commandAllow)
	}
	return allowReply()
}

// heldRoster is the roster of every kind: the referee on the local endpoint,
// the MCP docs server, and presets webonly, exec and mcpsolo for the author,
// beside the harness's review preset with the reviewer in reviewerPool. pools
// is the pools' sections.
func heldRoster(reviewerPool, pools string) string {
	// The MCP roster's small result bound is dropped: bash needs the default.
	mcpRoster := strings.Replace(mcpCallRoster, "[tools]\nmax_result_bytes = 100\n", "", 1)
	r := refereeRoster(strings.Replace(mcpRoster, "max_calls = 4", "max_calls = 8", 1) + `
[presets.webonly]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["web"]

[presets.exec]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read", "exec"]
` + pools)
	return strings.Replace(r, "pool = \"default\"\naccept_unknown_truncation", "pool = \""+reviewerPool+"\"\naccept_unknown_truncation", 1)
}

// heldHarness is an engine whose author can fetch, run commands and call the
// docs server, each recorded where it would leave the engine.
type heldHarness struct {
	*enginetest.Harness
	be *probeBackend
	// area is the directory the engine makes its calls' areas in.
	area string
	net  *searchNet
	seam *mcpSeam
}

// heldSetup is what one engine of a test is built with.
type heldSetup struct {
	reviewerPool string
	pools        string
	scripts      map[string][]fake.Step
	opts         []enginetest.Option
	// prev, when set, is crashed and the engine started on its journal, as a
	// restart after it.
	prev *enginetest.Harness
}

func startHeld(t *testing.T, s heldSetup) *heldHarness {
	t.Helper()
	if s.reviewerPool == "" {
		s.reviewerPool = "default"
	}
	ts := httptest.NewTLSServer(http.HandlerFunc(okPage))
	t.Cleanup(ts.Close)
	hh := &heldHarness{seam: &mcpSeam{}}
	hh.net = &searchNet{server: &providerServer{ts: ts}, addrs: []string{searchAddr}}
	area := t.TempDir()
	// The backend answers the self-tests of engine start and of the turn,
	// then the one command a test lets run.
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte("out\n")}}})
	hh.area = area
	hh.be = &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	alpha := mcpToolJSON("alpha", "searches")
	mcpOpts := engine.MCPOptions{
		List: func(ctx context.Context, name string, cfg config.MCPServer, o mcp.ListOptions) (engine.MCPListed, error) {
			l, err := mcpFakeList(client2026, alpha, mcpFanoutJSON(), mcpLooseJSON)(ctx, name, cfg, o)
			l.Identity = mcpCallIdentity
			return l, err
		},
		Call: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
			hh.seam.record(req)
			return okReply(ctx, req)
		},
	}
	opts := append(refereeOpts(),
		enginetest.CancelUnconfirmed(),
		enginetest.WithSearchNetwork(hh.net.network()),
		enginetest.WithSecrets(&recordingSecrets{}),
		enginetest.WithMCP(mcpOpts),
		enginetest.WithExec(engine.ExecOptions{
			Backend:  hh.be,
			Shells:   []string{fakeShell(t, "bash")},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
			TempDir:  area,
		}),
		enginetest.NoStart())
	if s.prev != nil {
		s.prev.Crash()
		opts = append(opts, enginetest.OnJournalOf(s.prev))
	}
	hh.Harness = enginetest.New(t, heldRoster(s.reviewerPool, s.pools), s.scripts, append(opts, s.opts...)...)
	hh.seam.h = hh.Harness
	hh.net.h = hh.Harness
	mcpPinFile(t, hh.RosterPath, alpha, mcpFanoutJSON(), mcpLooseJSON)
	if err := hh.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return hh
}

// settle waits for the turn to end and for the area of every command the
// engine started to be gone from disk. A test that returns before that leaves
// a command's directories, some of them locked, for the cleanup of its
// temporary directory to trip over.
func (hh *heldHarness) settle(t *testing.T, turnID string) {
	t.Helper()
	waitEnded(t, hh.Harness, turnID)
	waitAreaGone(t, hh.area)
}

// submit starts a turn of the kind's preset.
func (hh *heldHarness) submit(t *testing.T, k heldKind, id string) string {
	t.Helper()
	reply, err := hh.Engine.Submit(toolReq(id, k.preset, workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	return reply.TurnID
}

// sent is how many calls of the kind left the engine: pages dialled, commands
// started on the sandbox backend, or MCP calls handed to the seam.
func (hh *heldHarness) sent(k heldKind) int {
	switch k.name {
	case "web_fetch":
		_, dials := hh.net.counts()
		return dials
	case "bash":
		return len(hh.be.seen())
	}
	return hh.seam.sent()
}

// heldDecision is a recorded referee decision on a call.
type heldDecision struct{ verdict, cause, reason string }

// decisions are the turn's recorded decisions in order: the decision records
// of bash calls, the web_referee_decision events of web and MCP calls.
func (hh *heldHarness) decisions(t *testing.T, k heldKind, turnID string) []heldDecision {
	t.Helper()
	var out []heldDecision
	if k.name == "bash" {
		ds, err := hh.Store.RefereeDecisionsByTurn(turnID)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			out = append(out, heldDecision{d.Decision, d.Cause, d.Reason})
		}
		return out
	}
	calls, err := hh.Store.ToolCallsByTurn(turnID, "author")
	if err != nil {
		t.Fatal(err)
	}
	ofTurn := map[string]bool{}
	for _, c := range calls {
		ofTurn[c.ID] = true
	}
	for _, ev := range refereeEvents(t, hh.Harness) {
		if !ofTurn[ev["call_id"]] {
			continue
		}
		reason, err := hh.Store.Content(ev["reason_sha256"])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, heldDecision{ev["verdict"], ev["cause"], string(reason)})
	}
	return out
}

// heldCall is what one call of a step is expected to come to.
type heldCall int

const (
	callTimedOut heldCall = iota // the referee timed out: a deny that opens a hold
	callAllowed                  // the request was sent, allowed, and the call ran
	callHeld                     // refused for held capacity, with nothing sent
)

// stepScript is the author's script for a step of n calls of the kind
// expecting want: the step, the referee's reply to each call that reaches
// it, and the author's answer. before are the author's replies of earlier
// turns.
func stepScript(k heldKind, want []heldCall, before ...fake.Step) []fake.Step {
	var calls []transport.ToolCall
	for i := range want {
		calls = append(calls, k.call(i))
	}
	script := append(before, toolStepWith(calls...))
	for _, w := range want {
		switch w {
		case callTimedOut:
			script = append(script, timedOutStep())
		case callAllowed:
			script = append(script, allowFor(k))
		}
	}
	return append(script, enginetest.Reply("final answer"))
}

// wantStep waits for the step's calls of the turn to be decided and checks
// each against want: the referee requests sent, the recorded decisions, the
// calls' results, and the calls that left the engine. sentBefore is how many
// calls of the kind left the engine before the turn.
func wantStep(t *testing.T, hh *heldHarness, k heldKind, turnID string, sentBefore int, want []heldCall) {
	t.Helper()
	waitFor(t, "every decision", func() bool { return len(hh.decisions(t, k, turnID)) == len(want) })
	calls := toolCalls(t, hh.Harness, turnID)
	if len(calls) != len(want) {
		t.Fatalf("%d calls journaled, want %d", len(calls), len(want))
	}
	ds := hh.decisions(t, k, turnID)
	requests, allowed := 0, 0
	for i, w := range want {
		d, c := ds[i], calls[i]
		switch w {
		case callTimedOut:
			requests++
			if d.verdict != journal.RefereeDeny || d.cause != journal.RefereeCauseTimeout || c.Status != journal.ToolCallError {
				t.Errorf("call %d: decision %+v, status %s: want a timeout deny", i, d, c.Status)
			}
		case callAllowed:
			requests++
			allowed++
			if d.verdict != journal.RefereeAllow || d.cause != "" || c.Status != journal.ToolCallExecuted {
				t.Errorf("call %d: decision %+v, status %s: want an allow that ran the call", i, d, c.Status)
			}
		case callHeld:
			cause := "pool_held"
			if k.name == "bash" {
				// A command decision records a held pool as an adapter error.
				cause = journal.RefereeCauseAdapterError
			}
			if d.verdict != journal.RefereeDeny || d.cause != cause || d.reason != "capacity is held" || c.Status != journal.ToolCallError {
				t.Errorf("call %d: decision %+v, status %s: want a deny for held capacity", i, d, c.Status)
			}
		}
	}
	if n := len(refereeAttempts(t, hh.Harness, turnID)); n != requests {
		t.Errorf("%d referee requests sent, want %d", n, requests)
	}
	if n := hh.sent(k) - sentBefore; n != allowed {
		t.Errorf("%d calls sent on, want %d", n, allowed)
	}
}

// unreleased is the number of the journal's unreleased holds.
func unreleased(t *testing.T, h *enginetest.Harness) int {
	t.Helper()
	holds, err := h.Store.UnreleasedHolds()
	if err != nil {
		t.Fatal(err)
	}
	return len(holds)
}

const twoSlots = "\n[pools.default]\nconcurrency = 2\n"

// A pool of two slots with one hold whose request has returned leaves a slot:
// the next call's referee request is sent and its allow runs the call. Two
// such holds fill the pool, as one fills a pool of one: the call is denied for
// held capacity and nothing is sent to the referee or on.
func TestRefereeRefusedForHeldCapacityOnlyWhenHoldsFillPool(t *testing.T) {
	cases := []struct {
		name  string
		pools string
		want  []heldCall
		// fills is whether the holds fill the pool, which keeps the
		// author's next attempt back as well.
		fills bool
	}{
		{"concurrency 2, one hold", twoSlots, []heldCall{callTimedOut, callAllowed}, false},
		{"concurrency 2, two holds", twoSlots, []heldCall{callTimedOut, callTimedOut, callHeld}, true},
		{"concurrency 1, one hold", "", []heldCall{callTimedOut, callHeld}, true},
	}
	for _, k := range heldKinds() {
		for _, c := range cases {
			t.Run(k.name+"/"+c.name, func(t *testing.T) {
				hh := startHeld(t, heldSetup{pools: c.pools, scripts: map[string][]fake.Step{"author": stepScript(k, c.want)}})
				turn := hh.submit(t, k, "s1")
				wantStep(t, hh, k, turn, 0, c.want)
				holds := 0
				for _, w := range c.want {
					if w == callTimedOut {
						holds++
					}
				}
				if n := unreleased(t, hh.Harness); n != holds {
					t.Fatalf("%d holds, want %d", n, holds)
				}
				if !c.fills {
					wantEnd(t, hh.Harness, turn, engine.StateSoloComplete, "solo_ok")
					hh.settle(t, turn)
					return
				}
				if err := hh.Engine.Cancel(turn); err != nil {
					t.Fatal(err)
				}
				hh.settle(t, turn)
			})
		}
	}
}

// A hold whose request is still in flight does not count: its slot is counted
// as running. With a pool of two slots, the reviewer's request of a cancelled
// review stays in flight under a hold, and the author's next turn has one
// timed-out referee request of its own; its next request is still sent and
// its allow runs the call.
func TestRefereeHeldCapacityLeavesOutHoldsInFlight(t *testing.T) {
	for _, k := range heldKinds() {
		t.Run(k.name, func(t *testing.T) {
			want := []heldCall{callTimedOut, callAllowed}
			hh := startHeld(t, heldSetup{pools: twoSlots, scripts: map[string][]fake.Step{
				"author":   stepScript(k, want, enginetest.Reply(authorText)),
				"reviewer": {approveStep()},
			}})
			hh.Hold("reviewer")
			review := submitReview(t, hh.Harness, "s0")
			waitCount(t, hh.Harness, wire.EventKindAttemptBegun, 2)
			if err := hh.Engine.Cancel(review); err != nil {
				t.Fatal(err)
			}
			reviewer := attemptsOf(hh.Harness, review, "reviewer")[0]
			waitHold(t, hh.Harness, reviewer, false)
			waitEnded(t, hh.Harness, review)
			if s := participantState(t, hh.Harness, "reviewer"); s == engine.ParticipantIdle {
				t.Fatalf("reviewer is %s while its request is in flight", s)
			}

			turn := hh.submit(t, k, "s1")
			wantStep(t, hh, k, turn, 0, want)
			if n := unreleased(t, hh.Harness); n != 2 {
				t.Fatalf("%d holds, want the reviewer's and the referee's", n)
			}
			if err := hh.Engine.Cancel(turn); err != nil {
				t.Fatal(err)
			}
			hh.settle(t, turn)
		})
	}
}

// A hold on another pool than the caller's does not count: the reviewer's
// timed-out request holds the only slot of pool other, and the author's
// referee request on its pool of one slot is sent and its allow runs the
// call.
func TestRefereeHeldCapacityLeavesOutOtherPools(t *testing.T) {
	for _, k := range heldKinds() {
		t.Run(k.name, func(t *testing.T) {
			want := []heldCall{callAllowed}
			hh := startHeld(t, heldSetup{reviewerPool: "other", pools: "\n[pools.other]\nconcurrency = 1\n", scripts: map[string][]fake.Step{
				"author":   stepScript(k, want, enginetest.Reply(authorText)),
				"reviewer": {timedOutStep()},
			}})
			review := submitReview(t, hh.Harness, "s0")
			waitEnded(t, hh.Harness, review)
			reviewer := attemptsOf(hh.Harness, review, "reviewer")[0]
			if hold := waitHold(t, hh.Harness, reviewer, false); hold.Pool != "other" {
				t.Fatalf("hold %+v, want it on pool other", hold)
			}

			turn := hh.submit(t, k, "s1")
			wantStep(t, hh, k, turn, 0, want)
			wantEnd(t, hh.Harness, turn, engine.StateSoloComplete, "solo_ok")
			hh.settle(t, turn)
			if holds := poolHolds(t, hh.Harness, "other"); len(holds) != 1 {
				t.Fatalf("pool other shows %d holds, want 1", len(holds))
			}
		})
	}
}

// After the operator's release of one of two holds on a pool of two slots,
// the next referee request is sent and its allow runs the call.
func TestRefereeRequestSentAfterReleaseOfOneOfTwoHolds(t *testing.T) {
	for _, k := range heldKinds() {
		t.Run(k.name, func(t *testing.T) {
			want := []heldCall{callTimedOut, callTimedOut, callHeld, callAllowed}
			var (
				hh       *heldHarness
				mu       sync.Mutex
				effects  int
				released []string
			)
			// Before the fourth call's effect, the operator releases the
			// first hold.
			hook := func(_, _, _ string) {
				mu.Lock()
				defer mu.Unlock()
				effects++
				if effects != len(want) {
					return
				}
				holds, err := hh.Store.UnreleasedHolds()
				if err != nil || len(holds) != 2 {
					t.Errorf("holds %+v, err %v: want two before the release", holds, err)
					return
				}
				rel, err := hh.Engine.Release(wire.ReleaseRequest{Pool: "default", AttemptID: &holds[0].AttemptID, Reason: "operator checked"})
				if err != nil {
					t.Error(err)
					return
				}
				released = rel.Released
			}
			hh = startHeld(t, heldSetup{pools: twoSlots, scripts: map[string][]fake.Step{"author": stepScript(k, want)},
				opts: []enginetest.Option{enginetest.WithBeforeToolEffect(hook)}})
			turn := hh.submit(t, k, "s1")
			wantStep(t, hh, k, turn, 0, want)
			mu.Lock()
			n := len(released)
			mu.Unlock()
			if n != 1 {
				t.Fatalf("released %d holds, want 1", n)
			}
			if n := unreleased(t, hh.Harness); n != 1 {
				t.Fatalf("%d holds, want the one not released", n)
			}
			wantEnd(t, hh.Harness, turn, engine.StateSoloComplete, "solo_ok")
			hh.settle(t, turn)
		})
	}
}

// A hold recovered at start that applies to the caller's pool through its
// group counts as one in that pool. The reviewer, alone in pool p1, is
// pending when the engine dies; after the restart it is in the author's pool
// of two slots, so the hold on its group applies there. The author's first
// referee request is sent and allowed; once its second times out, the two
// holds fill the pool and the third call is refused with nothing sent.
func TestRefereeHeldCapacityCountsHoldRecoveredThroughGroup(t *testing.T) {
	for _, k := range heldKinds() {
		t.Run(k.name, func(t *testing.T) {
			first := startHeld(t, heldSetup{reviewerPool: "p1", pools: twoSlots + "\n[pools.p1]\nconcurrency = 1\n", scripts: map[string][]fake.Step{
				"author":   {enginetest.Reply(authorText)},
				"reviewer": {{Kind: fake.StepKindHang}},
			}, opts: []enginetest.Option{enginetest.ClockStart(farFuture)}})
			review := submitReview(t, first.Harness, "s0")
			waitCount(t, first.Harness, wire.EventKindAttemptBegun, 2)
			reviewer := attemptsOf(first.Harness, review, "reviewer")[0]

			want := []heldCall{callAllowed, callTimedOut, callHeld}
			hh := startHeld(t, heldSetup{pools: twoSlots, prev: first.Harness, opts: []enginetest.Option{enginetest.ClockStart(farFuture)}, scripts: map[string][]fake.Step{"author": stepScript(k, want)}})
			holds := poolHolds(t, hh.Harness, "default")
			if len(holds) != 1 || holds[0].AttemptID != reviewer {
				t.Fatalf("pool default shows holds %+v, want the reviewer's recovered hold", holds)
			}
			if hold, _ := getHold(t, hh.Harness, reviewer); hold.Pool != "p1" {
				t.Fatalf("hold %+v, want it taken on pool p1", hold)
			}

			turn := hh.submit(t, k, "s1")
			wantStep(t, hh, k, turn, 0, want)
			if err := hh.Engine.Cancel(turn); err != nil {
				t.Fatal(err)
			}
			hh.settle(t, turn)
		})
	}
}

// A referee whose member row or endpoint row is suspended is not sent a
// request: the call is denied, nothing reaches the referee and the call does
// not run.
func TestNoRefereeRequestToASuspendedMember(t *testing.T) {
	// The endpoint row is shared with the author, whose own sends it stops,
	// so the member row of the referee's model is suspended here.
	for _, row := range []string{"refmodel"} {
		for _, k := range heldKinds() {
			hh := startHeld(t, heldSetup{scripts: map[string][]fake.Step{
				"author": stepScript(k, []heldCall{callHeld}),
			}})
			suspendRow(t, hh.Harness, "local", row, "operator")
			turnID := hh.submit(t, k, "s1")
			hh.settle(t, turnID)
			ds := hh.decisions(t, k, turnID)
			if len(ds) != 1 || ds[0].verdict != journal.RefereeDeny || ds[0].reason != "referee_unavailable" {
				t.Fatalf("%s row %q: decisions %+v, want one deny with reason referee_unavailable", k.name, row, ds)
			}
			if n := len(refereeAttempts(t, hh.Harness, turnID)); n != 0 {
				t.Fatalf("%s row %q: %d referee requests sent to a suspended member", k.name, row, n)
			}
			if n := hh.sent(k); n != 0 {
				t.Fatalf("%s row %q: %d calls ran", k.name, row, n)
			}
		}
	}
}
