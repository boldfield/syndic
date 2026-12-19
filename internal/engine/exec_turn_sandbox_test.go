package engine_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of v26 delta section 5 and section 10 lines 9, 11, 12, 14, 15 and 17:
// every command of a turn runs under the state the turn was recorded with.

const turnSandboxRoster = `
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]
reviewer_tools = ["read", "exec"]
network_allow = ["preset.example.com"]

[tools]
max_calls_per_turn = 30

[tools.exec]
conversation_opt_out = true
network_allow = ["example.com"]
kill_grace_s = 1
cleanup_deadline_s = 1
max_output_bytes = 4096
`

// authorAndReviewerBash is the steps of a review turn in which the author and
// the one reviewer each run one command. The referee answers on the author's
// adapter, in the order the calls reach it.
func authorAndReviewerBash(t *testing.T, prefix string) map[string][]fake.Step {
	t.Helper()
	args := func(c string) string {
		b, _ := json.Marshal(map[string]string{"command": c})
		return string(b)
	}
	return map[string][]fake.Step{
		"author": {
			toolStepWith(call(prefix+"a", tools.NameBash, args("echo "+prefix+"-author"))),
			enginetest.Reply(commandAllow),
			enginetest.Reply(authorText),
			enginetest.Reply(commandAllow),
		},
		"reviewer": {
			toolStepWith(call(prefix+"r", tools.NameBash, args("echo "+prefix+"-reviewer"))),
			enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
				return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
			}),
		},
	}
}

// twoRoundBash is the steps of a review turn of two rounds: the reviewer
// blocks the first candidate, the author revises, and the reviewer approves
// the second; the author and the reviewer each run one command in each round.
func twoRoundBash(t *testing.T, prefix string) map[string][]fake.Step {
	t.Helper()
	args := func(c string) string {
		b, _ := json.Marshal(map[string]string{"command": c})
		return string(b)
	}
	return map[string][]fake.Step{
		"author": {
			toolStepWith(call(prefix+"a1", tools.NameBash, args("echo "+prefix+"-author-1"))),
			enginetest.Reply(commandAllow),
			enginetest.Reply(authorText),
			enginetest.Reply(commandAllow),
			toolStepWith(call(prefix+"a2", tools.NameBash, args("echo "+prefix+"-author-2"))),
			enginetest.Reply(commandAllow),
			enginetest.Reply(revisedText),
			enginetest.Reply(commandAllow),
		},
		"reviewer": {
			toolStepWith(call(prefix+"r1", tools.NameBash, args("echo "+prefix+"-reviewer-1"))),
			blockStep("b1"),
			toolStepWith(call(prefix+"r2", tools.NameBash, args("echo "+prefix+"-reviewer-2"))),
			v2Verdict("1", "approve", "", "b1 withdrawn"),
		},
	}
}

// untilEvents blocks on the journal's event stream, checking cond before the
// first event and after each, and fails the test if the stream stops or the
// wait timeout passes first. It polls nothing and sleeps never.
func untilEvents(t *testing.T, h *enginetest.Harness, what string, cond func() bool) {
	t.Helper()
	sub, _, err := h.Hub.Subscribe(0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), enginetest.WaitTimeout)
	defer cancel()
	for !cond() {
		if _, err := sub.Next(ctx); err != nil {
			t.Fatalf("waiting for %s: %v", what, err)
		}
	}
}

// endsAs waits, on the event stream, for the turn to end and checks how.
func endsAs(t *testing.T, h *enginetest.Harness, turnID, state, reason string) {
	t.Helper()
	var row *journal.TurnRow
	untilEvents(t, h, "the turn to end", func() bool {
		r, err := h.Store.GetTurn(turnID)
		if err != nil {
			t.Fatal(err)
		}
		row = r
		return r.TerminalState != ""
	})
	if state != "" && (row.TerminalState != state || row.TerminalReason != reason) {
		t.Fatalf("turn ended %q %q, want %q %q", row.TerminalState, row.TerminalReason, state, reason)
	}
}

func reviewIn(id string, conv string) wire.SubmitRequest {
	preset := "execreview"
	return wire.SubmitRequest{SubmissionID: id, Input: "question", Preset: &preset, Workspace: "", ConversationID: &conv}
}

func hasProxyVariable(env []string) bool {
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.Contains(strings.ToUpper(name), "PROXY") {
			return true
		}
	}
	return false
}

func execHarness(t *testing.T, roster string, steps map[string][]fake.Step, conf, unconf *sandbox.Fake, extra ...enginetest.Option) *enginetest.Harness {
	t.Helper()
	opts := append(refereeOpts(), enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithExecFakes(engine.ExecOptions{
			Shells:   []string{fakeShell(t, "bash")},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir(), Network: fixtureNetwork},
			TempDir:  t.TempDir(),
		}, conf, unconf))
	return enginetest.New(t, strings.Replace(refereeRoster(roster), "max_rounds = 0", "max_rounds = 2", 1), steps, append(opts, extra...)...)
}

func submitExecReview(t *testing.T, h *enginetest.Harness, id, conv string) wire.SubmitReply {
	t.Helper()
	req := reviewIn(id, conv)
	req.Workspace = workspaceDir(t)
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	endsAs(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	return reply
}

// Lines 11 and 12: in a turn recorded none, the author's command and the
// reviewer's are started unconfined with no proxy listener and no proxy
// variable, under a roster whose network_allow is not empty; a sandboxed turn
// of the same run, submitted after it has ended, starts both confined and
// opens its listener.
func TestTurnRecordedNoneRunsEveryCommandUnconfinedAndSandboxedTurnConfined(t *testing.T) {
	scripts := append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...)
	conf := sandbox.NewFake(allCaps, append(scripts, sandbox.FakeScript{}, sandbox.FakeScript{})...)
	unconf := sandbox.NewFakeUnconfined(sandbox.FakeScript{}, sandbox.FakeScript{}, sandbox.FakeScript{}, sandbox.FakeScript{})
	steps := twoRoundBash(t, "n")
	more := authorAndReviewerBash(t, "s")
	steps["author"] = append(steps["author"], more["author"]...)
	steps["reviewer"] = append(steps["reviewer"], more["reviewer"]...)
	h := execHarness(t, turnSandboxRoster, steps, conf, unconf)
	startsAtBoot := len(conf.Starts())

	optOut := newConv(t, h.Engine, "opted")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(optOut, true)); err != nil {
		t.Fatal(err)
	}
	first := submitExecReview(t, h, "s1", optOut)
	starts := sandbox.StartsConfined(conf, unconf)[startsAtBoot:]
	if len(starts) != 4 || len(unconf.Starts()) != 4 {
		t.Fatalf("starts %+v, want the four commands of two rounds, all on the unconfined fake", starts)
	}
	for i, s := range starts {
		if s.Confined {
			t.Errorf("command %d of the turn recorded none started confined", i)
		}
		if s.Spec.Proxy != nil || hasProxyVariable(s.Spec.Env) {
			t.Errorf("command %d: proxy listener %v, env %v under a turn recorded none", i, s.Spec.Proxy, s.Spec.Env)
		}
	}
	calls, err := h.Store.ExecCallsByTurn(first.TurnID)
	if err != nil || len(calls) != 4 {
		t.Fatalf("exec calls %+v, err %v", calls, err)
	}
	for _, c := range calls {
		if c.SandboxBackend != sandbox.NoneName {
			t.Errorf("recorded backend %q, want %q", c.SandboxBackend, sandbox.NoneName)
		}
	}

	plain := newConv(t, h.Engine, "plain")
	second := submitExecReview(t, h, "s2", plain)
	if second.Sandbox != "" {
		t.Fatalf("reply sandbox %q", second.Sandbox)
	}
	if len(unconf.Starts()) != 4 {
		t.Fatalf("a sandboxed turn started %d commands unconfined", len(unconf.Starts())-4)
	}
	var confined []sandbox.FakeStart
	for _, s := range sandbox.StartsConfined(conf) {
		if strings.Contains(strings.Join(s.Spec.Argv, " "), "echo s-") {
			confined = append(confined, s)
		}
	}
	if len(confined) != 2 {
		t.Fatalf("%d commands of the sandboxed turn started confined, want 2", len(confined))
	}
	for i, s := range confined {
		if !s.Confined || s.Spec.Proxy == nil || !hasProxyVariable(s.Spec.Env) {
			t.Errorf("sandboxed command %d: confined %v, listener %v, env %v", i, s.Confined, s.Spec.Proxy, s.Spec.Env)
		}
	}
}

// Line 9, the table's last row: a stored opt-out the roster no longer permits
// leaves every command of the turn confined.
func TestStoredOptOutTheRosterNoLongerPermitsRunsConfined(t *testing.T) {
	first := execHarness(t, turnSandboxRoster, nil, sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...)...), sandbox.NewFakeUnconfined())
	conv := newConv(t, first.Engine, "c")
	if _, err := first.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	first.Crash()

	scripts := append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...)
	conf := sandbox.NewFake(allCaps, append(scripts, sandbox.FakeScript{}, sandbox.FakeScript{})...)
	unconf := sandbox.NewFakeUnconfined()
	roster := strings.Replace(turnSandboxRoster, "conversation_opt_out = true", "conversation_opt_out = false", 1)
	h := execHarness(t, roster, authorAndReviewerBash(t, "k"), conf, unconf, enginetest.OnJournalOf(first))
	reply := submitExecReview(t, h, "s1", conv)
	if reply.Sandbox != "" || !reply.OptOutNotApplied {
		t.Fatalf("reply %+v", reply)
	}
	if n := len(unconf.Starts()); n != 0 {
		t.Fatalf("%d commands started unconfined under the table's last row", n)
	}
	ran := 0
	for _, s := range sandbox.StartsConfined(conf, unconf) {
		if strings.Contains(strings.Join(s.Spec.Argv, " "), "echo k-") {
			ran++
			if !s.Confined {
				t.Error("a command started unconfined under the table's last row")
			}
		}
	}
	if ran != 2 {
		t.Fatalf("%d commands ran, want 2", ran)
	}
}

// Line 14: with the start self-test failed, exec is not offered in a sandboxed
// turn and is offered in a turn recorded none, and no self-test is run for the
// latter.
func TestStartSelfTestFailureWithholdsExecFromSandboxedTurnOnly(t *testing.T) {
	conf := sandbox.NewFake(allCaps, sandbox.FakeSelfTestScripts(sandbox.CheckLoopback, false)...)
	unconf := sandbox.NewFakeUnconfined(sandbox.FakeScript{})
	args, _ := json.Marshal(map[string]string{"command": "echo offered"})
	steps := map[string][]fake.Step{
		"author": {
			toolStepWith(call("b1", tools.NameBash, string(args))),
			enginetest.Reply(commandAllow),
			enginetest.Reply(authorText),
			toolStepWith(call("l1", "list_dir", `{"path":"."}`)),
			enginetest.Reply(authorText),
		},
		"reviewer": {
			enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
				return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
			}),
			enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
				return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
			}),
		},
	}
	var (
		mu      sync.Mutex
		h       *enginetest.Harness
		offered = map[string]string{}
	)
	hook := enginetest.WithBeforeToolEffect(func(turnID, _, name string) {
		if name == tools.NameBash || name == "list_dir" {
			r := h.Engine.ExecOffered(turnID, "author")
			mu.Lock()
			offered[turnID] = r
			mu.Unlock()
		}
	})
	roster := strings.Replace(turnSandboxRoster, "network_allow = [\"example.com\"]\n", "", 1)
	h = execHarness(t, roster, steps, conf, unconf, hook)
	if r := h.Engine.ExecOffReason(); !strings.HasPrefix(r, "self_test_failed") {
		t.Fatalf("run reason %q", r)
	}
	startsAfterBoot := len(conf.Starts())

	optOut := newConv(t, h.Engine, "opted")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(optOut, true)); err != nil {
		t.Fatal(err)
	}
	none := submitReviewNoReviewerExec(t, h, "s1", optOut)
	plain := newConv(t, h.Engine, "plain")
	sandboxed := submitReviewNoReviewerExec(t, h, "s2", plain)

	mu.Lock()
	defer mu.Unlock()
	if offered[none.TurnID] != "" {
		t.Errorf("exec not offered in the turn recorded none: %q", offered[none.TurnID])
	}
	if !strings.HasPrefix(offered[sandboxed.TurnID], "self_test_failed") {
		t.Errorf("exec in the sandboxed turn: %q", offered[sandboxed.TurnID])
	}
	if n := len(conf.Starts()); n != startsAfterBoot {
		t.Errorf("%d self-test commands ran for the turns after start", n-startsAfterBoot)
	}
	if n := len(unconf.Starts()); n != 1 {
		t.Errorf("%d commands started unconfined, want the one", n)
	}
}

// submitReviewNoReviewerExec submits the review preset and waits for the turn
// to end, whatever its end: a reviewer's own commands are not the subject.
func submitReviewNoReviewerExec(t *testing.T, h *enginetest.Harness, id, conv string) wire.SubmitReply {
	t.Helper()
	req := reviewIn(id, conv)
	req.Workspace = workspaceDir(t)
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	endsAs(t, h, reply.TurnID, "", "")
	return reply
}

// Line 15: the gate closed by a sandboxed turn's containment failure stops
// the commands of a turn recorded none that follows.
func TestGateClosedBySandboxedTurnStopsTurnRecordedNone(t *testing.T) {
	scripts := append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...)
	conf := sandbox.NewFake(allCaps, append(scripts, sandbox.FakeScript{NeverConfirm: true})...)
	unconf := sandbox.NewFakeUnconfined(sandbox.FakeScript{})
	args := func(c string) string {
		b, _ := json.Marshal(map[string]string{"command": c})
		return string(b)
	}
	steps := map[string][]fake.Step{
		"author": {
			toolStepWith(call("g1", tools.NameBash, args("sleep 100 &"))),
			enginetest.Reply(commandAllow),
			enginetest.Reply(authorText),
			toolStepWith(call("g2", tools.NameBash, args("echo later"))),
			enginetest.Reply(authorText),
		},
		"reviewer": {
			enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
				return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
			}),
			enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
				return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
			}),
		},
	}
	h := execHarness(t, turnSandboxRoster, steps, conf, unconf)
	t.Cleanup(func() {
		for _, s := range conf.Starts() {
			_ = engine.RemoveCallArea(strings.TrimSuffix(s.ScratchDir, "/scratch"))
		}
	})
	plain := newConv(t, h.Engine, "plain")
	submitReviewNoReviewerExec(t, h, "s1", plain)
	if r := h.Engine.ExecOffReason(); !strings.HasPrefix(r, "containment_unverified") {
		t.Fatalf("the gate is open after a containment failure: %q", r)
	}

	optOut := newConv(t, h.Engine, "opted")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(optOut, true)); err != nil {
		t.Fatal(err)
	}
	none := submitReviewNoReviewerExec(t, h, "s2", optOut)
	if none.Sandbox != "none" {
		t.Fatalf("reply sandbox %q", none.Sandbox)
	}
	if n := len(unconf.Starts()); n != 0 {
		t.Fatalf("%d commands of a turn recorded none started with the gate closed", n)
	}
	calls, err := h.Store.ExecCallsByTurn(none.TurnID)
	if err != nil || len(calls) != 0 {
		t.Fatalf("exec calls %+v, err %v", calls, err)
	}
}

// Line 17: an unfinished turn recorded none whose conversation's newest row
// removes the opt-out is recovered by its recorded state: what its command
// left running is found and ended through the unconfined backend.
func TestRecoveryReadsTheTurnsRecordedState(t *testing.T) {
	scripts := append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...)
	conf := sandbox.NewFake(allCaps, scripts...)
	unconf := sandbox.NewFakeUnconfined(sandbox.FakeScript{Runtime: time.Minute})
	args, _ := json.Marshal(map[string]string{"command": "sleep 100"})
	steps := map[string][]fake.Step{
		"author": {toolStepWith(call("u1", tools.NameBash, string(args))), enginetest.Reply(commandAllow)},
	}
	area := t.TempDir()
	opts := func(c, u *sandbox.Fake) enginetest.Option {
		return enginetest.WithExecFakes(engine.ExecOptions{
			Shells:   []string{fakeShell(t, "bash")},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir(), Network: fixtureNetwork},
			TempDir:  area,
		}, c, u)
	}
	h := enginetest.New(t, refereeRoster(turnSandboxRoster), steps, append(refereeOpts(), enginetest.WithToolCalls("reviewer", transport.TriYes), opts(conf, unconf))...)
	conv := newConv(t, h.Engine, "opted")
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	req := reviewIn("s1", conv)
	req.Workspace = workspaceDir(t)
	var reply wire.SubmitReply
	scratch := untilCallJournaled(t, h, area, func() {
		var err error
		if reply, err = h.Engine.Submit(req); err != nil {
			t.Fatal(err)
		}
	})
	h.Crash()
	t.Cleanup(func() { _ = engine.RemoveCallArea(strings.TrimSuffix(scratch, "/scratch")) })

	// The newest row now removes the opt-out; the turn is still recorded none.
	if _, err := h.DB.Conn().Exec(`INSERT INTO conversation_sandbox (conversation_id, opt_out, set_at) VALUES (?, 0, ?)`, conv, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	conf2 := sandbox.NewFake(allCaps, append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...)...)
	unconf2 := sandbox.NewFakeUnconfined()
	left := unconf2.AddLeftover(scratch, sandbox.FakeScript{})
	second := enginetest.New(t, refereeRoster(turnSandboxRoster), nil,
		append(refereeOpts(), opts(conf2, unconf2), enginetest.OnJournalOf(h))...)
	if left.Alive() {
		t.Error("what the unconfined command left running was not found: recovery did not use the turn's recorded state")
	}
	row, err := second.Store.GetTurn(reply.TurnID)
	if err != nil || row.SandboxState != journal.TurnSandboxNone {
		t.Fatalf("turn %+v, err %v", row, err)
	}
	if r := second.Engine.ExecOffReason(); r != "" {
		t.Errorf("exec off after a confirmed recovery: %q", r)
	}
}

// untilCallJournaled blocks until the first command's call is journaled,
// which is after its directory and marker are made, and returns the scratch
// directory the command is given in it. It waits on the engine's own hook, not
// on a poll.
func untilCallJournaled(t *testing.T, h *enginetest.Harness, area string, trigger func()) string {
	t.Helper()
	journaled := make(chan struct{})
	var once sync.Once
	h.Engine.SetExecBeforeRunHook(func() { once.Do(func() { close(journaled) }) })
	trigger()
	select {
	case <-journaled:
	case <-time.After(enginetest.WaitTimeout):
		t.Fatal("the command was never journaled")
	}
	entries, err := os.ReadDir(area)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "syndic-exec-") {
			return filepath.Join(area, e.Name(), "scratch")
		}
	}
	t.Fatal("no call directory was made")
	return ""
}

// Line 17, the other state: an unfinished turn recorded required is recovered
// through the confined backend although the roster loaded now says none, whose
// run backend is the unconfined one.
func TestRecoveryOfTurnRecordedRequiredAcrossRosterChange(t *testing.T) {
	conf := sandbox.NewFake(allCaps, append(append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...), sandbox.FakeScript{Runtime: time.Minute})...)
	unconf := sandbox.NewFakeUnconfined()
	args, _ := json.Marshal(map[string]string{"command": "sleep 100"})
	steps := map[string][]fake.Step{
		"author": {toolStepWith(call("u1", tools.NameBash, string(args))), enginetest.Reply(commandAllow)},
	}
	area := t.TempDir()
	opts := func(c, u *sandbox.Fake) enginetest.Option {
		return enginetest.WithExecFakes(engine.ExecOptions{
			Shells:   []string{fakeShell(t, "bash")},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir(), Network: fixtureNetwork},
			TempDir:  area,
		}, c, u)
	}
	h := enginetest.New(t, refereeRoster(turnSandboxRoster), steps, append(refereeOpts(), enginetest.WithToolCalls("reviewer", transport.TriYes), opts(conf, unconf))...)
	conv := newConv(t, h.Engine, "plain")
	req := reviewIn("s1", conv)
	req.Workspace = workspaceDir(t)
	var reply wire.SubmitReply
	scratch := untilCallJournaled(t, h, area, func() {
		var err error
		if reply, err = h.Engine.Submit(req); err != nil {
			t.Fatal(err)
		}
	})
	h.Crash()
	t.Cleanup(func() { _ = engine.RemoveCallArea(strings.TrimSuffix(scratch, "/scratch")) })

	none := strings.Replace(turnSandboxRoster, "[tools.exec]", "[tools.exec]\nsandbox = \"none\"", 1)
	none = strings.Replace(none, "conversation_opt_out = true\n", "", 1)
	none = strings.Replace(none, `network_allow = ["example.com"]`+"\n", "", 1)
	none = strings.Replace(none, `network_allow = ["preset.example.com"]`+"\n", "", 1)
	conf2 := sandbox.NewFake(allCaps)
	unconf2 := sandbox.NewFakeUnconfined()
	leftConfined := conf2.AddLeftover(scratch, sandbox.FakeScript{})
	second := enginetest.New(t, refereeRoster(none), nil,
		append(refereeOpts(), opts(conf2, unconf2), enginetest.OnJournalOf(h))...)
	if leftConfined.Alive() {
		t.Error("what the confined command left running was not found: recovery did not use the confined backend for a turn recorded required")
	}
	row, err := second.Store.GetTurn(reply.TurnID)
	if err != nil || row.SandboxState != journal.TurnSandboxRequired {
		t.Fatalf("turn %+v, err %v", row, err)
	}
}
