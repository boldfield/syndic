package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// Daemon-level tests of effect calls at apply: the daemon's real
// newMCPOptions under the engine, the fake adapter, the fake sandbox backend
// and a fixture server whose tool alpha is an effect tool.

func effectRoster(roster string) string {
	roster = strings.Replace(roster, `alpha = "read"`, `alpha = "effect"`, 1)
	i := strings.Index(roster, "[presets.mcpsolo]")
	j := strings.Index(roster, "[presets.mcpreview]")
	roster = roster[:i] + roster[j:]
	roster = strings.Replace(roster, "reviewer_tools = [\"mcp:docs\"]\n", "", 1)
	return roster + "\n[mcp]\nmax_effects = 8\n"
}

// stagedAuthor stages one effect per argument string, in one tool step.
func stagedAuthor(args ...string) map[string][]fake.Step {
	var calls []transport.ToolCall
	for i, a := range args {
		calls = append(calls, toolCall("c"+string(rune('1'+i)), "mcp_0_alpha", a))
	}
	return map[string][]fake.Step{
		"author":   {callStep(calls...), enginetest.Reply(callAuthorText)},
		"reviewer": {approveVerdict()},
	}
}

// stageAndApprove runs a review turn that stages effects and is approved.
func stageAndApprove(t *testing.T, h *enginetest.Harness) (turn, workspace string) {
	t.Helper()
	workspace = t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	preset := "mcpreview"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "question", Preset: &preset, Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if row := waitTerminal(t, h, reply.TurnID); row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
	}
	return reply.TurnID, workspace
}

func effectServer(replies ...mcptest.Reply) *mcptest.Server {
	return mcptest.New(mcptest.Config{
		Revisions: []string{mcptest.Current},
		Tools:     []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls:     map[string][]mcptest.Reply{"alpha": replies},
	})
}

// applyEvents are the journal's instance and effect events, in order.
func applyEvents(t *testing.T, h *enginetest.Harness) []journal.Event {
	t.Helper()
	evs, err := h.Store.EventsSince(0, 5000)
	if err != nil {
		t.Fatal(err)
	}
	var out []journal.Event
	for _, e := range evs {
		if strings.HasPrefix(e.Kind, "mcp_instance_") || strings.HasPrefix(e.Kind, "effect") {
			out = append(out, e)
		}
	}
	return out
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// applyTrace is what the journal holds of the apply instances and the
// effects, in order: "start", "end" for an apply instance, "dispatch" and
// "outcome" for an effect.
type applyTrace struct {
	steps     []string
	started   []map[string]string
	ended     int
	runEnded  int
	otherKind map[string]int
}

func traceApply(t *testing.T, h *enginetest.Harness) applyTrace {
	t.Helper()
	tr := applyTrace{otherKind: map[string]int{}}
	apply, run := map[string]bool{}, map[string]bool{}
	for _, e := range applyEvents(t, h) {
		var data map[string]string
		_ = json.Unmarshal(e.Data, &data)
		switch e.Kind {
		case "mcp_instance_started":
			if data["kind"] == mcp.ApplyInstance {
				apply[data["instance_id"]] = true
				tr.started = append(tr.started, data)
				tr.steps = append(tr.steps, "start")
			} else {
				tr.otherKind[data["kind"]]++
				if data["kind"] == mcp.RunInstance {
					run[data["instance_id"]] = true
				}
			}
		case "mcp_instance_ended":
			if apply[data["instance_id"]] {
				tr.ended++
				tr.steps = append(tr.steps, "end")
			}
			if run[data["instance_id"]] {
				tr.runEnded++
			}
		case "effect_dispatch":
			tr.steps = append(tr.steps, "dispatch")
		case "effect_outcome":
			tr.steps = append(tr.steps, "outcome")
		}
	}
	return tr
}

// waitApplyEnded waits for every apply instance started to be journaled
// ended, and for every process of the backend to be signalled.
func waitApplyEnded(t *testing.T, h *enginetest.Harness, b *bridgeBackend) applyTrace {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var tr applyTrace
	for time.Now().Before(deadline) {
		if tr = traceApply(t, h); tr.ended == len(tr.started) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if tr.ended != len(tr.started) {
		t.Fatalf("%d apply instances started, %d ended: %v", len(tr.started), tr.ended, tr.steps)
	}
	waitTerminated(b, len(b.Starts()))
	if got := terminatedCalls(b); got != len(b.Starts()) {
		t.Fatalf("%d of %d processes ended", got, len(b.Starts()))
	}
	return tr
}

func TestDaemonApplyEffectsShareOneApplyInstance(t *testing.T) {
	srv := effectServer(mcptest.TextResult("one"), mcptest.TextResult("two"))
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	roster := effectRoster(localCallRoster(5, `state = "persistent"`))
	h := startLocal(t, srv, deps, roster, stagedAuthor(`{"q":"a"}`, `{"q":"b"}`))
	turn, workspace := stageAndApprove(t, h)
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetApplied {
		t.Fatalf("apply reply %+v", reply)
	}
	if n := srv.Count("tools/call"); n != 2 {
		t.Fatalf("fixture received %d tools/call, want 2", n)
	}
	// Ended, and no process left, by the time the apply returned.
	tr := traceApply(t, h)
	if want := []string{"start", "outcome", "outcome", "end"}; !hasOrder(tr.steps, want) || strings.Count(strings.Join(tr.steps, ","), "start") != 1 {
		t.Fatalf("journal %v, want %v", tr.steps, want)
	}
	if len(tr.started) != 1 {
		t.Fatalf("%d apply instances", len(tr.started))
	}
	in := tr.started[0]
	if in["workspace_dir"] != "" || in["owner"] != "apply:"+turn {
		t.Fatalf("apply instance %v", in)
	}
	key := func(kind, participant string) string {
		k, err := mcp.StateKey(mcp.StateRequest{Server: "docs", Kind: kind, Participant: participant, WorkspaceHash: sha256Hex(workspace)})
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	// The design keys an apply instance by the server, the staging author and
	// the workspace hash; the kind is not part of the key, so the directory is
	// the staging author's turn directory, and it is not the reviewer's.
	want, staged, other := key(mcp.ApplyInstance, "author"), key(mcp.TurnInstance, "author"), key(mcp.TurnInstance, "reviewer")
	if !strings.HasSuffix(in["state_dir"], "/"+want) || want != staged || want == other {
		t.Fatalf("state dir %q, want key %s", in["state_dir"], want)
	}
	waitApplyEnded(t, h, b)
}

// hasOrder reports whether want is a subsequence of got.
func hasOrder(got, want []string) bool {
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	return i == len(want)
}

func TestDaemonApplyUnderInstanceRunUsesTheRunInstance(t *testing.T) {
	srv := effectServer(mcptest.TextResult("one"), mcptest.TextResult("two"))
	deps, _ := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	h := startLocal(t, srv, deps, effectRoster(localCallRoster(5, `instance = "run"`)), stagedAuthor(`{"q":"a"}`, `{"q":"b"}`))
	turn, _ := stageAndApprove(t, h)
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if n := srv.Count("tools/call"); n != 2 {
		t.Fatalf("fixture received %d tools/call, want 2; effects %+v", n, reply.Effects)
	}
	tr := traceApply(t, h)
	if len(tr.started) != 0 || tr.otherKind[mcp.RunInstance] != 1 {
		t.Fatalf("apply instances %v, run instances started %d", tr.started, tr.otherKind[mcp.RunInstance])
	}
	if tr.runEnded != 0 {
		for _, e := range applyEvents(t, h) {
			t.Logf("%s %.200s", e.Kind, e.Data)
		}
		t.Fatal("the run instance ended with the apply")
	}

	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonApplyStoppedAtItsFirstEffectEndsTheApplyInstance(t *testing.T) {
	srv := effectServer(mcptest.ErrorReply(-32000, "no"), mcptest.TextResult("two"))
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	h := startLocal(t, srv, deps, effectRoster(localCallRoster(5, "")), stagedAuthor(`{"q":"a"}`, `{"q":"b"}`))
	turn, _ := stageAndApprove(t, h)
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetStopped {
		t.Fatalf("apply reply %+v", reply)
	}
	tr := traceApply(t, h)
	if !hasOrder(tr.steps, []string{"start", "outcome", "end"}) || len(tr.started) != 1 || tr.ended != 1 {
		t.Fatalf("journal %v", tr.steps)
	}
	waitApplyEnded(t, h, b)
}

func TestDaemonApplyEffectTimeoutEndsTheApplyInstanceAndTheNextStartsAnother(t *testing.T) {
	srv := effectServer(mcptest.Reply{Delay: time.Hour}, mcptest.TextResult("two"))
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	// The server's timeout also bounds the listing made at apply, which starts
	// an instance; it is long enough for that under a loaded test run, and only
	// the call that never answers reaches it.
	h := startLocal(t, srv, deps, effectRoster(localCallRoster(5, "")), stagedAuthor(`{"q":"a"}`, `{"q":"b"}`))
	turn, _ := stageAndApprove(t, h)
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetStopped || reply.Effects[0].State != journal.EffectUncertain {
		t.Fatalf("apply reply %+v; first effect %q rule %q", reply, reply.Effects[0].State, reply.Effects[0].Rule)
	}
	tr := waitApplyEnded(t, h, b)
	if len(tr.started) != 1 {
		t.Fatalf("%d apply instances after the timeout", len(tr.started))
	}
	// Continuing after the stopping effect starts a new apply instance for the
	// second effect.
	if _, err := h.Engine.ApplyAfter(turn, reply.Effects[0].EffectID); err != nil {
		t.Fatal(err)
	}
	tr = waitApplyEnded(t, h, b)
	if len(tr.started) != 2 {
		t.Fatalf("%d apply instances after the second apply, want 2: %v", len(tr.started), tr.steps)
	}
	if n := srv.Count("tools/call"); n != 2 {
		t.Fatalf("fixture received %d tools/call, want 2", n)
	}
}

func TestDaemonEngineStopDuringApplyEndsTheApplyInstance(t *testing.T) {
	srv := effectServer(mcptest.Reply{Delay: time.Hour})
	deps, b := newLocalDeps(t, srv, sandbox.Required(false), passingSelfTest)
	h := startLocal(t, srv, deps, effectRoster(localCallRoster(60, "")), stagedAuthor(`{"q":"a"}`))
	turn, _ := stageAndApprove(t, h)
	done := make(chan error, 1)
	go func() {
		_, err := h.Engine.Apply(turn)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for srv.Count("tools/call") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the effect call never reached the server")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := h.Engine.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Logf("apply after the stop: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the apply did not return after the stop")
	}
	waitApplyEnded(t, h, b)
	if tr := traceApply(t, h); len(tr.started) != 1 {
		t.Fatalf("apply instances %v", tr.started)
	}
}

type recordedCall struct{ identity, pin string }

func TestDaemonRemoteEffectCallAtApplyCarriesIdentityAndPinAndIsScrubbed(t *testing.T) {
	const secret = "s3cr3t-token-value"
	srv := effectServer(mcptest.TextResult("the token is " + secret))
	hs := srv.HTTP(t)
	opts := newMCPOptions(fixedSecrets{secret}, client.NewLoginStore(t.TempDir()), nil)
	var got []recordedCall
	inner := opts.Call
	opts.Call = func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		if req.Participant == "apply" {
			got = append(got, recordedCall{req.Identity, req.Pin})
		}
		return inner(ctx, req)
	}
	roster := effectRoster(callRoster(hs.URL, "auth = { source = \"env\", name = \"TOK\" }"))
	h := startCall(t, srv, roster, opts, stagedAuthor(`{"q":"a"}`))
	turn, _ := stageAndApprove(t, h)
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetApplied || len(got) != 1 || len(reply.Effects) != 1 {
		t.Fatalf("apply reply %+v, calls %v", reply, got)
	}
	if eff := reply.Effects[0]; got[0].identity != eff.ServerIdentity || got[0].pin != eff.Pin || got[0].identity == "" || got[0].pin == "" {
		t.Fatalf("call carried %+v, effect %s %s", got[0], eff.ServerIdentity, eff.Pin)
	}
	if n := srv.Count("tools/call"); n != 1 {
		t.Fatalf("fixture received %d tools/call, want 1", n)
	}
	r := reply.Effects[0].Result
	if r == nil || strings.Contains(r.Text, secret) || !strings.Contains(r.Text, "the token is") {
		t.Fatalf("stored reply %+v", r)
	}
}

// A legacy session opened for an effect at apply belongs to that apply: it is
// deleted when the apply ends and no later apply resumes it.
func TestDaemonRemoteLegacySessionAtApplyEndsWithTheApply(t *testing.T) {
	srv := mcptest.New(mcptest.Config{
		Revisions: []string{mcptest.Legacy}, SessionID: "sess",
		Tools: []json.RawMessage{mcptest.NewTool("alpha", "searches")},
		Calls: map[string][]mcptest.Reply{"alpha": {mcptest.ErrorReply(-32000, "no"), mcptest.TextResult("two")}},
	})
	hs := srv.HTTP(t)
	opts := newMCPOptions(noSecrets{}, nil, nil)
	roster := effectRoster(callRoster(hs.URL, protocolLine(mcptest.Legacy)))
	h := startCall(t, srv, roster, opts, stagedAuthor(`{"q":"a"}`, `{"q":"b"}`))
	turn, _ := stageAndApprove(t, h)
	// The first apply stops at its first effect.
	reply, err := h.Engine.Apply(turn)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EffectsState != journal.EffectSetStopped || srv.Count("tools/call") != 1 {
		t.Fatalf("first apply reply %+v, %d tools/call", reply, srv.Count("tools/call"))
	}
	waitSessionsClosed(t, srv)
	firstHandshakes := countMethod(srv, "initialize")
	// A second apply operation opens a session of its own: no later apply
	// resumes the first one.
	if _, err := h.Engine.ApplyAfter(turn, reply.Effects[0].EffectID); err != nil {
		t.Fatal(err)
	}
	if n := srv.Count("tools/call"); n != 2 {
		t.Fatalf("fixture received %d tools/call, want 2", n)
	}
	if n := countMethod(srv, "initialize"); n <= firstHandshakes {
		t.Fatalf("%d handshakes after the second apply, %d before: it resumed the first apply's session", n, firstHandshakes)
	}
	waitSessionsClosed(t, srv)
}

// waitSessionsClosed waits until the server has seen a session delete for
// every handshake.
func waitSessionsClosed(t *testing.T, srv *mcptest.Server) {
	t.Helper()
	handshakes := countMethod(srv, "initialize")
	deadline := time.Now().Add(5 * time.Second)
	for deletes(srv) < handshakes && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := deletes(srv); n != handshakes {
		t.Fatalf("server saw %d session deletes for %d handshakes: the apply's session must be closed", n, handshakes)
	}
}
