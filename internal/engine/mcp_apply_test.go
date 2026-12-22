package engine_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/boldfield/syndic/internal/config"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The effect phase of apply (v9 delta, section 5, "Apply" steps 1, 3 and 4):
// files first, then each effect in order, once, and anything but done stops
// the run.

// effectApprovedTurn runs a review turn whose author stages one effect per
// argument string and which the reviewer approves.
func effectApprovedTurn(t *testing.T, c mcpCallHarness, args ...string) (*enginetest.Harness, *mcpSeam, string) {
	t.Helper()
	var tcs []string
	for _, a := range args {
		tcs = append(tcs, "mcp_0_alpha|"+a)
	}
	if c.roster == "" {
		c.roster = strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1)
	}
	c.scripts = mcpAuthorCalls(nil, tcs...)
	c.scripts["reviewer"] = []fake.Step{approveStep()}
	return stageApproved(t, c)
}

// stageApproved starts c, submits the review turn its scripts stage effects
// in and waits for its approval.
func stageApproved(t *testing.T, c mcpCallHarness) (*enginetest.Harness, *mcpSeam, string) {
	t.Helper()
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	return h, seam, reply.TurnID
}

func effectSet(t *testing.T, h *enginetest.Harness, turn string) journal.EffectSet {
	t.Helper()
	var set journal.EffectSet
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		set, err = tx.EffectSet(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return set
}

func effectStates(set journal.EffectSet) []string {
	var out []string
	for _, e := range set.Effects {
		out = append(out, e.State)
	}
	return out
}

func wantStates(t *testing.T, set journal.EffectSet, set0 string, want ...string) {
	t.Helper()
	got := effectStates(set)
	if set.State() != set0 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("set %s %v, want %s %v", set.State(), got, set0, want)
	}
}

func TestApplySendsNothingBeforeApplyThenEffectsRunInOrder(t *testing.T) {
	var mu sync.Mutex
	var order []string
	c := mcpCallHarness{reply: func(_ context.Context, req engine.MCPCallRequest) mcp.CallReply {
		mu.Lock()
		order = append(order, string(req.Args))
		mu.Unlock()
		return okReply(context.TODO(), req)
	}}
	h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`, `{"q":"c"}`)
	if seam.sent() != 0 {
		t.Fatalf("%d calls sent before apply", seam.sent())
	}
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(order, ""); got != `{"q":"a"}{"q":"b"}{"q":"c"}` {
		t.Fatalf("order %q", got)
	}
	if reply.EffectsState != journal.EffectSetApplied || reply.State != journal.EffectSetApplied || len(reply.Effects) != 3 {
		t.Fatalf("reply %+v", reply)
	}
	// The dispatch was journaled before each send.
	wantStates(t, effectSet(t, h, turn), journal.EffectSetApplied, "done", "done", "done")
	// A second apply on an applied set sends nothing.
	if _, err := h.Engine.Apply(turn); err != nil || seam.sent() != 3 {
		t.Fatalf("second apply: err %v, sent %d", err, seam.sent())
	}
}

func TestApplyOutcomesStopTheRun(t *testing.T) {
	cases := []struct {
		name  string
		reply mcp.CallReply
		want  string
	}{
		{"server error", mcp.CallReply{Kind: mcp.CallServerError, Sent: true, Rendered: mcp.Rendered{Text: "no"}}, journal.EffectFailed},
		{"input", mcp.CallReply{Kind: mcp.CallInputRequired, Sent: true}, journal.EffectFailed},
		{"protocol", mcp.CallReply{Kind: mcp.CallProtocolError, Sent: true, Error: &mcp.AnswerError{Code: -1, Message: "x"}}, journal.EffectFailed},
		{"timeout", mcp.CallReply{Kind: mcp.CallCancelled, Sent: true, Err: context.DeadlineExceeded}, journal.EffectUncertain},
		{"dropped", mcp.CallReply{Kind: mcp.CallTransport, Sent: true, Err: errors.New("eof")}, journal.EffectUncertain},
		{"malformed", mcp.CallReply{Kind: mcp.CallMalformed, Sent: true, Err: errors.New("bad")}, journal.EffectUncertain},
		{"task", mcp.CallReply{Kind: mcp.CallTask, Sent: true}, journal.EffectUncertain},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := mcpCallHarness{reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply { return tc.reply }}
			h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`)
			reply, err := h.Engine.Apply(turn)
			if err != nil {
				t.Fatal(err)
			}
			wantStates(t, effectSet(t, h, turn), journal.EffectSetStopped, tc.want, journal.EffectPending)
			if reply.EffectsState != journal.EffectSetStopped || seam.sent() != 1 {
				t.Fatalf("reply %+v, sent %d", reply, seam.sent())
			}
			if _, err := h.Engine.Apply(turn); err != nil || seam.sent() != 1 {
				t.Fatalf("second apply: err %v, sent %d", err, seam.sent())
			}
		})
	}
}

func TestApplyStoresALargeReplyWholeAsDone(t *testing.T) {
	big := strings.Repeat("x", 5000) // over tools.max_result_bytes (1000)
	c := mcpCallHarness{reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: big}}
	}}
	h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetApplied, "done")
	var got []byte
	if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
		got, err = tx.Content(set.Effects[0].ReplySHA256)
		return err
	}); err != nil || string(got) != big {
		t.Fatalf("stored %d bytes, err %v", len(got), err)
	}
}

func TestApplyIsExclusiveDuringTheEffectPhase(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	c := mcpCallHarness{reply: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		close(entered)
		<-release
		return okReply(ctx, req)
	}}
	h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
	done := make(chan error, 1)
	go func() { _, err := h.Engine.Apply(turn); done <- err }()
	<-entered
	_, err := h.Engine.Apply(turn)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBusy, "apply")
	_, err = h.Engine.Submit(toolReq("s2", "mcpreview", workspaceDir(t)))
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBusy, "apply")
	_, err = h.Engine.Discard(turn)
	_ = wantRefusalDetail(t, err, wire.ErrorCodeBusy, "apply")
	if st := effectSet(t, h, turn).State(); st != journal.EffectSetInFlight {
		t.Fatalf("state during the send = %s", st)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestApplyResumableSetSendsTheSecondInTheSameRun(t *testing.T) {
	c := mcpCallHarness{}
	h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`)
	set := effectSet(t, h, turn)
	if err := h.Store.Tx(func(tx *journal.Tx) error {
		if err := tx.DispatchEffect(set.Effects[0].ID); err != nil {
			return err
		}
		_, err := tx.RecordEffectOutcome(set.Effects[0].ID, journal.EffectDone, []byte("ok"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetResumable, "done", "pending")
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetApplied, "done", "done")
	if seam.sent() != 1 || string(seam.calls[0].Args) != `{"q":"b"}` {
		t.Fatalf("sent %d: %+v", seam.sent(), seam.calls)
	}
}

func TestApplyEffectOnlyTurnIsDiscardedByTheSameRequest(t *testing.T) {
	h, seam, turn := effectApprovedTurn(t, mcpCallHarness{}, `{"q":"a"}`)
	reply, err := h.Engine.Discard(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetDiscarded {
		t.Fatalf("reply %+v", reply)
	}
	if _, err := h.Engine.Apply(turn); err != nil || seam.sent() != 0 {
		t.Fatalf("apply of a discarded set: err %v, sent %d", err, seam.sent())
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetDiscarded, "pending")
}

func TestApplyEffectsOnlyRunAfterTheChangeSetIsApplied(t *testing.T) {
	roster := strings.Replace(mcpEffectRoster, `tools = ["mcp:docs"]`, `tools = ["mcp:docs", "write"]`, 1)
	roster = strings.Replace(roster, "max_calls = 4", "max_calls = 20", 1)
	write := toolStepWith(writeCall("w1", "n1.txt", "one\n"), call("e1", "mcp_0_alpha", `{"q":"a"}`))
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author":   {write, enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	}}
	run := func(t *testing.T, conflict bool) (*enginetest.Harness, *mcpSeam, string, string) {
		h, seam := c.start(t)
		dir := workspaceDir(t)
		reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", dir))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		if conflict {
			if err := os.WriteFile(filepath.Join(dir, "n1.txt"), []byte("other\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return h, seam, reply.TurnID, dir
	}
	t.Run("applied", func(t *testing.T) {
		h, seam, turn, dir := run(t, false)
		reply, err := h.Engine.Apply(turn)
		if err != nil {
			t.Fatal(err)
		}
		if reply.State != journal.ChangeSetApplied || reply.EffectsState != journal.EffectSetApplied || seam.sent() != 1 {
			t.Fatalf("reply %+v, sent %d", reply, seam.sent())
		}
		fileIs(t, dir, "n1.txt", "one\n")
	})
	t.Run("not applied", func(t *testing.T) {
		h, seam, turn, _ := run(t, true)
		if _, err := h.Engine.Apply(turn); err == nil {
			t.Fatal("apply over a changed base succeeded")
		}
		if seam.sent() != 0 {
			t.Fatalf("%d effects sent although the change set is not applied", seam.sent())
		}
		wantStates(t, effectSet(t, h, turn), journal.EffectSetAppliable, "pending")
	})
}

func TestApplyStoresFailedRepliesWhole(t *testing.T) {
	long := strings.Repeat("m", 600)
	cases := []struct {
		name  string
		reply mcp.CallReply
		want  []string
	}{
		{"input", mcp.CallReply{Kind: mcp.CallInputRequired, Sent: true, Result: []byte(`{"resultType":"input_required","note":"` + long + `"}`)}, []string{long}},
		{"protocol", mcp.CallReply{Kind: mcp.CallProtocolError, Sent: true, Error: &mcp.AnswerError{Code: -32000, Message: long, Data: []byte(`{"detail":"dd"}`)}}, []string{long, `{"detail":"dd"}`, "-32000"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := mcpCallHarness{reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply { return tc.reply }}
			h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
			if _, err := h.Engine.Apply(turn); err != nil {
				t.Fatal(err)
			}
			set := effectSet(t, h, turn)
			wantStates(t, set, journal.EffectSetStopped, journal.EffectFailed)
			var got []byte
			if err := h.Store.Tx(func(tx *journal.Tx) (err error) {
				got, err = tx.Content(set.Effects[0].ReplySHA256)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			for _, w := range tc.want {
				if !strings.Contains(string(got), w) {
					t.Fatalf("stored reply lacks %.40q: %q", w, got)
				}
			}
		})
	}
}

// A failed apply-time check marks the effect skipped and sends nothing; a
// later apply re-checks it and sends it when the check now passes.
func TestApplyChecksSkipTheEffectAndALaterApplyRechecks(t *testing.T) {
	const secret = "0123456789abcdef-secret-bytes\n"
	type fix struct {
		name string
		// run breaks the check after approval and returns the repair.
		run func(t *testing.T, h *enginetest.Harness, list *func(engine.MCPListed) engine.MCPListed) func()
	}
	otherDef := mcpToolJSON("alpha", "searches differently")
	cases := []fix{
		{"server identity changed", func(t *testing.T, _ *enginetest.Harness, list *func(engine.MCPListed) engine.MCPListed) func() {
			*list = func(l engine.MCPListed) engine.MCPListed { l.Identity = "other-url-identity"; return l }
			return func() { *list = nil }
		}},
		{"tool re-pinned to its new definition", func(t *testing.T, h *enginetest.Harness, list *func(engine.MCPListed) engine.MCPListed) func() {
			*list = func(l engine.MCPListed) engine.MCPListed {
				l2, _ := mcpFakeList(client2026, otherDef)(context.Background(), "docs", config.MCPServer{}, mcp.ListOptions{})
				l2.Identity = l.Identity
				return l2
			}
			mcpPinFile(t, h.RosterPath, otherDef)
			return func() {
				*list = nil
				mcpPinFile(t, h.RosterPath, mcpToolJSON("alpha", "searches"))
			}
		}},
		{"tool no longer listed", func(t *testing.T, _ *enginetest.Harness, list *func(engine.MCPListed) engine.MCPListed) func() {
			*list = func(l engine.MCPListed) engine.MCPListed {
				l2, _ := mcpFakeList(client2026, mcpFanoutJSON())(context.Background(), "docs", config.MCPServer{}, mcp.ListOptions{})
				l2.Identity = l.Identity
				return l2
			}
			return func() { *list = nil }
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var list func(engine.MCPListed) engine.MCPListed
			c := mcpCallHarness{listed: func(l engine.MCPListed) engine.MCPListed {
				if list != nil {
					return list(l)
				}
				return l
			}}
			h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
			repair := tc.run(t, h, &list)
			reply, err := h.Engine.Apply(turn)
			if err != nil {
				t.Fatal(err)
			}
			wantStates(t, effectSet(t, h, turn), journal.EffectSetStopped, journal.EffectSkipped)
			if seam.sent() != 0 || reply.Effects[0].Rule == "" {
				t.Fatalf("sent %d, reply %+v", seam.sent(), reply)
			}
			repair()
			if _, err := h.Engine.Apply(turn); err != nil {
				t.Fatal(err)
			}
			wantStates(t, effectSet(t, h, turn), journal.EffectSetApplied, journal.EffectDone)
			if seam.sent() != 1 {
				t.Fatalf("sent %d after the check passed", seam.sent())
			}
		})
	}

	t.Run("canary", func(t *testing.T) {
		roster := strings.Replace(mcpEffectRoster, `tools = ["mcp:docs"]`, `tools = ["mcp:docs", "read"]`, 1)
		roster = strings.Replace(roster, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1)
		// The effect is staged before the file is read, so staging passes and
		// the stored canary set holds the file.
		args, _ := json.Marshal(map[string]string{"q": secret})
		step := toolStepWith(call("e1", "mcp_0_alpha", string(args)), readCall("r1"))
		c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
			"author":   {step, enginetest.Reply(authorText)},
			"reviewer": {approveStep()},
		}}
		h, seam := c.start(t)
		dir := workspaceWith(t, map[string]string{"a.txt": secret})
		reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", dir))
		if err != nil {
			t.Fatal(err)
		}
		wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		if _, err := h.Engine.Apply(reply.TurnID); err != nil {
			t.Fatal(err)
		}
		wantStates(t, effectSet(t, h, reply.TurnID), journal.EffectSetStopped, journal.EffectSkipped)
		if r := effectSet(t, h, reply.TurnID).Effects[0].SkippedRule; r != "mcp_canary" {
			t.Fatalf("rule %q", r)
		}
		if seam.sent() != 0 {
			t.Fatalf("sent %d", seam.sent())
		}
	})
}

// failFirst answers the first effect with a server error and the rest done.
func failFirst(kind mcp.CallKind) func(context.Context, engine.MCPCallRequest) mcp.CallReply {
	return func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		if string(req.Args) == `{"q":"a"}` {
			if kind == mcp.CallServerError {
				return mcp.CallReply{Kind: kind, Sent: true, Rendered: mcp.Rendered{Text: "no"}}
			}
			return mcp.CallReply{Kind: kind, Sent: true, Err: errors.New("eof")}
		}
		return okReply(ctx, req)
	}
}

func TestApplyOnAStoppedSetSendsNothingAndContinueAfterNamesTheStoppingEffect(t *testing.T) {
	for _, kind := range []mcp.CallKind{mcp.CallServerError, mcp.CallTransport} {
		c := mcpCallHarness{reply: failFirst(kind)}
		h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`, `{"q":"c"}`)
		if _, err := h.Engine.Apply(turn); err != nil {
			t.Fatal(err)
		}
		stopped := effectSet(t, h, turn)
		if stopped.State() != journal.EffectSetStopped || seam.sent() != 1 {
			t.Fatalf("set %s, sent %d", stopped.State(), seam.sent())
		}
		// Without continue_after nothing is sent and nothing after the
		// stopping effect is sent.
		if _, err := h.Engine.Apply(turn); err != nil || seam.sent() != 1 {
			t.Fatalf("second apply: err %v, sent %d", err, seam.sent())
		}
		// Any other effect is refused, and nothing is acknowledged.
		_, err := h.Engine.ApplyAfter(turn, stopped.Effects[1].ID)
		_ = wantRefusalDetail(t, err, wire.ErrorCodeNotAppliable, "continue_after")
		if _, err := h.Engine.ApplyAfter(turn, "nope"); err == nil {
			t.Fatal("unknown effect accepted")
		}
		if seam.sent() != 1 || effectSet(t, h, turn).Effects[0].Acknowledged() {
			t.Fatalf("refused continue_after changed something: sent %d", seam.sent())
		}
		reply, err := h.Engine.ApplyAfter(turn, stopped.Effects[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		set := effectSet(t, h, turn)
		wantStates(t, set, journal.EffectSetClosed, string(stopped.Effects[0].State), "done", "done")
		if !set.Effects[0].Acknowledged() || reply.EffectsState != journal.EffectSetClosed || seam.sent() != 3 {
			t.Fatalf("reply %+v, sent %d", reply, seam.sent())
		}
	}
}

func TestApplyAcknowledgedSkippedEffectIsNeverSent(t *testing.T) {
	var list func(engine.MCPListed) engine.MCPListed
	c := mcpCallHarness{listed: func(l engine.MCPListed) engine.MCPListed {
		if list != nil {
			return list(l)
		}
		return l
	}}
	h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`)
	list = func(l engine.MCPListed) engine.MCPListed { l.Identity = "other"; return l }
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectSkipped, journal.EffectPending)
	list = nil
	if _, err := h.Engine.ApplyAfter(turn, set.Effects[0].ID); err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetClosed, journal.EffectSkipped, journal.EffectDone)
	if seam.sent() != 1 || string(seam.calls[0].Args) != `{"q":"b"}` {
		t.Fatalf("sent %d: %+v", seam.sent(), seam.calls)
	}
	if _, err := h.Engine.Apply(turn); err != nil || seam.sent() != 1 {
		t.Fatalf("apply of a closed set: err %v, sent %d", err, seam.sent())
	}
}

func TestDiscardOfAStoppedSetKeepsEffectStates(t *testing.T) {
	calls := 0
	c := mcpCallHarness{reply: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		calls++
		if calls == 2 {
			return mcp.CallReply{Kind: mcp.CallServerError, Sent: true, Rendered: mcp.Rendered{Text: "no"}}
		}
		return okReply(ctx, req)
	}}
	h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`, `{"q":"c"}`)
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	reply, err := h.Engine.Discard(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetDiscarded {
		t.Fatalf("reply %+v", reply)
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetDiscarded, "done", "failed", "pending")
	if _, err := h.Engine.Apply(turn); err != nil || seam.sent() != 2 {
		t.Fatalf("apply after discard: err %v, sent %d", err, seam.sent())
	}
}

func TestApplyAndContinueAfterOnAFinalSetDispatchNothing(t *testing.T) {
	t.Run("applied", func(t *testing.T) {
		h, seam, turn := effectApprovedTurn(t, mcpCallHarness{}, `{"q":"a"}`)
		if _, err := h.Engine.Apply(turn); err != nil {
			t.Fatal(err)
		}
		finalNoop(t, h, seam, turn, journal.EffectSetApplied)
	})
	t.Run("closed", func(t *testing.T) {
		h, seam, turn := effectApprovedTurn(t, mcpCallHarness{reply: failFirst(mcp.CallServerError)}, `{"q":"a"}`)
		if _, err := h.Engine.Apply(turn); err != nil {
			t.Fatal(err)
		}
		set := effectSet(t, h, turn)
		if _, err := h.Engine.ApplyAfter(turn, set.Effects[0].ID); err != nil {
			t.Fatal(err)
		}
		finalNoop(t, h, seam, turn, journal.EffectSetClosed)
	})
	t.Run("discarded", func(t *testing.T) {
		h, seam, turn := effectApprovedTurn(t, mcpCallHarness{}, `{"q":"a"}`)
		if _, err := h.Engine.Discard(turn); err != nil {
			t.Fatal(err)
		}
		finalNoop(t, h, seam, turn, journal.EffectSetDiscarded)
	})
}

func finalNoop(t *testing.T, h *enginetest.Harness, seam *mcpSeam, turn, state string) {
	t.Helper()
	before := seam.sent()
	set := effectSet(t, h, turn)
	for _, after := range []string{"", set.Effects[0].ID, "other"} {
		reply, err := h.Engine.ApplyAfter(turn, after)
		if err != nil {
			t.Fatal(err)
		}
		if reply.EffectsState != state || seam.sent() != before {
			t.Fatalf("continue_after %q: reply %+v, sent %d", after, reply, seam.sent())
		}
	}
	if got := effectSet(t, h, turn); got.State() != state {
		t.Fatalf("set %s, want %s", got.State(), state)
	}
}

// effectRecoveryRoster is the roster effectApprovedTurn runs under.
var effectRecoveryRoster = strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1)

// crashApply runs the apply of turn with the engine stopped at point, and
// returns the harness of the restarted engine and its seam, which counts only
// the calls the restarted engine sends.
func crashApply(t *testing.T, h *enginetest.Harness, seam *mcpSeam, turn, point, continueAfter string) (*enginetest.Harness, *mcpSeam) {
	t.Helper()
	h.Engine.SetEffectCrashHook(func(p string) bool { return p == point })
	_, err := h.Engine.ApplyAfter(turn, continueAfter)
	if !errors.Is(err, engine.ErrEffectCrash) {
		t.Fatalf("apply stopped at %s: err %v", point, err)
	}
	return (mcpCallHarness{roster: effectRecoveryRoster, prev: h}).start(t)
}

func TestApplyCrashAroundTheSendRecoversUncertainAndSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		point string
		sent  int
	}{{engine.EffectCrashAfterDispatch, 0}, {engine.EffectCrashAfterSend, 1}} {
		t.Run(tc.point, func(t *testing.T) {
			h, seam, turn := effectApprovedTurn(t, mcpCallHarness{}, `{"q":"a"}`, `{"q":"b"}`)
			h2, seam2 := crashApply(t, h, seam, turn, tc.point, "")
			if seam.sent() != tc.sent || seam2.sent() != 0 {
				t.Fatalf("sent %d before the crash, %d in recovery", seam.sent(), seam2.sent())
			}
			set := effectSet(t, h2, turn)
			wantStates(t, set, journal.EffectSetStopped, journal.EffectUncertain, journal.EffectPending)
			// The next apply sends nothing: the stopping effect is uncertain.
			reply, err := h2.Engine.Apply(turn)
			if err != nil || seam2.sent() != 0 || reply.EffectsState != journal.EffectSetStopped {
				t.Fatalf("apply after recovery: %+v, err %v, sent %d", reply, err, seam2.sent())
			}
		})
	}
}

func TestApplyAFinalEffectInFlightIsNotFinalAndRecoversStopped(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	c := mcpCallHarness{reply: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		close(started)
		<-release
		return okReply(ctx, req)
	}}
	h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
	done := make(chan error, 1)
	go func() { _, err := h.Engine.Apply(turn); done <- err }()
	<-started
	inFlight := effectSet(t, h, turn)
	_, discardErr := h.Engine.Discard(turn)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if inFlight.State() != journal.EffectSetInFlight || journal.EffectSetFinal(inFlight.State()) || len(inFlight.Canary) == 0 {
		t.Fatalf("state %s, canary %q while the call was out", inFlight.State(), inFlight.Canary)
	}
	_ = wantRefusalDetail(t, discardErr, wire.ErrorCodeBusy, "apply")
	// The outcome then recorded gives applied, and no state was final before.
	wantStates(t, effectSet(t, h, turn), journal.EffectSetApplied, journal.EffectDone)
}

func TestApplyAFinalEffectCrashedInFlightRecoversUncertain(t *testing.T) {
	h, seam, turn := effectApprovedTurn(t, mcpCallHarness{}, `{"q":"a"}`)
	h.Engine.SetEffectCrashHook(func(p string) bool { return p == engine.EffectCrashAfterDispatch })
	if _, err := h.Engine.Apply(turn); !errors.Is(err, engine.ErrEffectCrash) {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	if set.State() != journal.EffectSetInFlight || len(set.Canary) == 0 {
		t.Fatalf("state %s, canary %q", set.State(), set.Canary)
	}
	if journal.EffectSetFinal(set.State()) {
		t.Fatal("an in flight set is final")
	}
	h2, seam2 := (mcpCallHarness{roster: effectRecoveryRoster, prev: h}).start(t)
	wantStates(t, effectSet(t, h2, turn), journal.EffectSetStopped, journal.EffectUncertain)
	if seam.sent() != 0 || seam2.sent() != 0 {
		t.Fatal("a call was sent")
	}
}

func TestApplyCrashBetweenEffectsRecoversResumable(t *testing.T) {
	for _, point := range []string{engine.EffectCrashAfterOutcome, engine.EffectCrashAfterAck} {
		t.Run(point, func(t *testing.T) {
			c := mcpCallHarness{}
			var first *mcp.CallReply
			if point == engine.EffectCrashAfterAck {
				// The first effect is uncertain; the human acknowledges it.
				r := mcp.CallReply{Kind: mcp.CallTransport, Sent: true, Err: errors.New("eof")}
				first = &r
				n := 0
				c.reply = func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
					n++
					if n == 1 {
						return *first
					}
					return okReply(ctx, req)
				}
			}
			h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`, `{"q":"c"}`)
			cont := ""
			if first != nil {
				if _, err := h.Engine.Apply(turn); err != nil {
					t.Fatal(err)
				}
				cont = effectSet(t, h, turn).Effects[0].ID
			}
			h2, seam2 := crashApply(t, h, seam, turn, point, cont)
			wantStates(t, effectSet(t, h2, turn), journal.EffectSetResumable, effectStates(effectSet(t, h2, turn))[0], journal.EffectPending, journal.EffectPending)
			if seam2.sent() != 0 {
				t.Fatalf("recovery sent %d calls", seam2.sent())
			}
			sentBefore := seam.sent()
			reply, err := h2.Engine.Apply(turn)
			if err != nil {
				t.Fatal(err)
			}
			if reply.EffectsState != journal.EffectSetApplied && reply.EffectsState != journal.EffectSetClosed {
				t.Fatalf("state %s", reply.EffectsState)
			}
			// Every pending effect is sent once and the first never again.
			if seam2.sent() != 2 {
				t.Fatalf("restarted engine sent %d, want 2 (first engine sent %d)", seam2.sent(), sentBefore)
			}
		})
	}
}

func TestApplyConcurrentRequestsDispatchEachEffectOnce(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	started := make(chan struct{})
	c := mcpCallHarness{reply: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		once.Do(func() { close(started) })
		<-release
		return okReply(ctx, req)
	}}
	h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`)
	first := make(chan error, 1)
	go func() { _, err := h.Engine.Apply(turn); first <- err }()
	<-started
	if _, err := h.Engine.Apply(turn); err == nil {
		t.Fatal("a second apply was not refused busy")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if seam.sent() != 2 {
		t.Fatalf("%d calls sent, want 2", seam.sent())
	}
	wantStates(t, effectSet(t, h, turn), journal.EffectSetApplied, journal.EffectDone, journal.EffectDone)
}

func TestApplyReplyCarriesEffectContentInlineOrByReference(t *testing.T) {
	big := strings.Repeat("x", wire.MaxInlineBytes+1)
	c := mcpCallHarness{reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: big}}
	}}
	h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Effects) != 1 {
		t.Fatalf("effects: %+v", reply.Effects)
	}
	e := reply.Effects[0]
	if e.Arguments == nil || e.Arguments.Text != `{"q":"a"}` || e.Arguments.Ref != "" {
		t.Fatalf("small arguments are inline: %+v", e.Arguments)
	}
	if e.Result == nil || e.Result.Text != "" || e.Result.Ref != wire.ContentRef(e.Result.SHA256) || e.Result.ByteLen <= wire.MaxInlineBytes {
		t.Fatalf("a large result is a reference: %+v", e.Result)
	}
	if e.Definition == nil || e.Definition.SHA256 != e.Pin {
		t.Fatalf("the approved definition is carried under its pin: %+v", e.Definition)
	}
}

// The apply instance is keyed by the author whose turn staged the effects,
// resolved from that turn's own run: an engine restarted on a roster that no
// longer has the preset still sends the apply call under the staging author.
func TestApplyKeysTheApplyInstanceByTheStagingAuthorAcrossARosterChange(t *testing.T) {
	h, _, turn := effectApprovedTurn(t, mcpCallHarness{}, `{"q":"a"}`)
	renamed := strings.Replace(effectRecoveryRoster, "[presets.mcpreview]", "[presets.mcprenamed]", 1)
	h2, seam2 := (mcpCallHarness{roster: renamed, prev: h}).start(t)
	if _, err := h2.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	if seam2.sent() != 1 {
		t.Fatalf("restarted engine sent %d calls, want 1", seam2.sent())
	}
	seam2.mu.Lock()
	got := seam2.calls[0]
	seam2.mu.Unlock()
	if got.Participant != "apply" || got.Author != "author" {
		t.Fatalf("apply call participant %q author %q, want apply and the staging author", got.Participant, got.Author)
	}
}

// v27 deliverable 4 and section 8: a later turn seeded from an earlier
// answer's row stores, with its effect set, a canary set that holds the found
// bytes of that row and no window of the sentence the row stands in for; the
// set is read back from the journal, and the apply that follows is the check
// against that stored set.
func TestApplyStoredCanarySetOfALaterTurnHoldsTheFoundBytesOfAnEarlierAnswer(t *testing.T) {
	const (
		sentence = "my own sentence about nothing in any file"
		quote    = "quoted-line-from-the-file-0123456789-abcdef"
	)
	roster := strings.Replace(mcpEffectRoster, `tools = ["mcp:docs"]`, `tools = ["mcp:docs", "read"]`, 1)
	roster = strings.Replace(roster, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1)
	args, _ := json.Marshal(map[string]string{"q": "a"})
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author": {
			toolStepWith(readCall("r1")), enginetest.Reply(sentence + " " + quote + " end"),
			toolStepWith(call("e1", "mcp_0_alpha", string(args))), enginetest.Reply(authorText),
		},
		"reviewer": {approveStep(), approveStep()},
	}}
	h, seam := c.start(t)
	dir := workspaceWith(t, map[string]string{"a.txt": quote + "\n"})
	first, err := h.Engine.Submit(toolReq("s1", "mcpreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	row, err := h.Store.AnswerCanary(first.TurnID)
	if err != nil || len(row.Found) == 0 {
		t.Fatalf("row of the first turn = %+v, %v", row, err)
	}
	second, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: sp("mcpreview"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateApproved, "all_approved")

	var stored []string
	if err := json.Unmarshal(effectSet(t, h, second.TurnID).Canary, &stored); err != nil {
		t.Fatal(err)
	}
	has := func(window string) bool {
		want := hex.EncodeToString([]byte(window[:16]))
		for _, w := range stored {
			if w == want {
				return true
			}
		}
		return false
	}
	if !has(string(row.Found[0])) {
		t.Errorf("the stored canary set lacks the found bytes of the earlier answer")
	}
	if has(sentence) {
		t.Errorf("the stored canary set holds a window of the sentence")
	}
	if _, err := h.Engine.Apply(second.TurnID); err != nil {
		t.Fatal(err)
	}
	wantStates(t, effectSet(t, h, second.TurnID), journal.EffectSetApplied, journal.EffectDone)
	if seam.sent() != 1 {
		t.Fatalf("sent %d", seam.sent())
	}
}

// v27 deliverable 4 and section 8, at apply: the found bytes of an earlier
// answer, which no kept run of it holds, are in the canary set stored with a
// later turn's effect set, and the apply's own check refuses an effect whose
// arguments carry them. The effects are staged while the server is
// file_egress = true, which skips the check in the turn; the engine restarted
// with file_egress = false checks them only against the stored set, which
// refuses the found bytes and allows the answer's own sentence.
func TestApplyRefusesTheFoundBytesOfAnEarlierAnswerByTheStoredCanarySet(t *testing.T) {
	const (
		sentence = "my own sentence about nothing in any file"
		line     = "line-of-the-file-0123456789-abcdef"
	)
	encoded := base64.StdEncoding.EncodeToString([]byte(line))
	// Punctuation ends the sentence, so the encoded run is the base64 alone.
	answer := sentence + ". (" + encoded + ")."
	if strings.Contains(encoded, line[:16]) || strings.Contains(sentence, line[:16]) {
		t.Fatal("fixture: the found window is in a kept run or the sentence")
	}
	roster := strings.Replace(mcpEffectRoster, `tools = ["mcp:docs"]`, `tools = ["mcp:docs", "read"]`, 1)
	roster = strings.Replace(roster, "max_calls = 4", "max_calls = 20\nmax_effects = 8", 1)
	egress := strings.Replace(roster, "timeout_s = 1\n", "timeout_s = 1\nfile_egress = true\n", 1)
	if egress == roster {
		t.Fatal("fixture: file_egress not set")
	}
	own, _ := json.Marshal(map[string]string{"q": sentence[:30]})
	leak, _ := json.Marshal(map[string]string{"q": "x " + line[2:30]})
	c := mcpCallHarness{roster: egress, scripts: map[string][]fake.Step{
		"author": {
			toolStepWith(readCall("r1")), enginetest.Reply(answer),
			toolStepWith(call("e1", "mcp_0_alpha", string(own)), call("e2", "mcp_0_alpha", string(leak))), enginetest.Reply(authorText),
		},
		"reviewer": {approveStep(), approveStep()},
	}}
	h, _ := c.start(t)
	dir := workspaceWith(t, map[string]string{"a.txt": line + "\n"})
	first, err := h.Engine.Submit(toolReq("s1", "mcpreview", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateApproved, "all_approved")
	row, err := h.Store.AnswerCanary(first.TurnID)
	if err != nil || len(row.Runs) == 0 || !bytes.Contains(bytes.Join(row.Found, nil), []byte(line[:16])) {
		t.Fatalf("row of the first turn = %+v, %v; want the encoded line kept and the line found", row, err)
	}
	for _, r := range row.Runs {
		if strings.Contains(answer[r.Offset:r.Offset+r.Length], line[:16]) {
			t.Fatal("fixture: a kept run holds the found window")
		}
	}
	second, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: sp("mcpreview"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, second.TurnID, engine.StateApproved, "all_approved")

	var stored []string
	if err := json.Unmarshal(effectSet(t, h, second.TurnID).Canary, &stored); err != nil {
		t.Fatal(err)
	}
	has := func(window string) bool {
		want := hex.EncodeToString([]byte(window[:16]))
		for _, w := range stored {
			if w == want {
				return true
			}
		}
		return false
	}
	if !has(line) || has(sentence) {
		t.Fatalf("stored canary set: found window %v (want true), sentence window %v (want false)", has(line), has(sentence))
	}

	h2, seam2 := (mcpCallHarness{roster: roster, prev: h}).start(t)
	if _, err := h2.Engine.Apply(second.TurnID); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h2, second.TurnID)
	wantStates(t, set, journal.EffectSetStopped, journal.EffectDone, journal.EffectSkipped)
	if r := set.Effects[1].SkippedRule; r != tools.RuleMCPCanary {
		t.Fatalf("rule %q, want %q", r, tools.RuleMCPCanary)
	}
	if seam2.sent() != 1 {
		t.Fatalf("sent %d, want only the sentence", seam2.sent())
	}
}
