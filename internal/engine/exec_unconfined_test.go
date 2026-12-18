package engine_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// authoredCommand is the one command the author runs; no self-test uses it.
const authoredCommand = "echo cs03-authored"

// runReviewedCommand runs one bash call of the author in a review preset, on
// the two fakes, and returns what they recorded together.
func runReviewedCommand(t *testing.T, sandboxSetting string, conf, unconf *sandbox.Fake) []sandbox.FakeStart {
	t.Helper()
	bashArgs, _ := json.Marshal(map[string]string{"command": authoredCommand})
	author := []fake.Step{
		toolStepWith(call("b1", tools.NameBash, string(bashArgs))),
		enginetest.Reply(commandAllow),
		enginetest.Reply(authorText),
	}
	reviewer := []fake.Step{enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})}
	roster := refereeRoster(`
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]

[tools]
max_calls_per_turn = 30

[tools.exec]
sandbox = "` + sandboxSetting + `"
`)
	opts := append(refereeOpts(), enginetest.WithExecFakes(engine.ExecOptions{
		Shells:   []string{fakeShell(t, "bash")},
		SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
		TempDir:  t.TempDir(),
	}, conf, unconf))
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": author, "reviewer": reviewer}, opts...)
	reply, err := h.Engine.Submit(toolReq("s1", "execreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	return sandbox.StartsConfined(conf, unconf)
}

// Under sandbox = "required" a command's start is recorded as confined, on the
// confined fake, and nothing starts on the unconfined one.
func TestCommandStartRecordedConfinedUnderRequired(t *testing.T) {
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	conf := sandbox.NewFake(allCaps, append(scripts, sandbox.FakeScript{})...)
	unconf := sandbox.NewFakeUnconfined(sandbox.FakeScript{})
	starts := runReviewedCommand(t, "required", conf, unconf)
	if len(unconf.Starts()) != 0 {
		t.Fatalf("%d starts on the unconfined fake under required", len(unconf.Starts()))
	}
	authored := 0
	for _, s := range starts {
		if slices.Contains(s.Spec.Argv, authoredCommand) {
			authored++
			if !s.Confined {
				t.Error("the authored command was recorded unconfined under required")
			}
		}
	}
	if authored != 1 {
		t.Fatalf("the authored command started %d times in %+v, want once", authored, starts)
	}
	for i, s := range starts {
		if !s.Confined {
			t.Errorf("start %d recorded unconfined under required", i)
		}
	}
}

// Under sandbox = "none" with the seam set, the command starts on the supplied
// fake and is recorded as unconfined.
func TestCommandStartRecordedUnconfinedUnderNone(t *testing.T) {
	conf := sandbox.NewFake(allCaps)
	unconf := sandbox.NewFakeUnconfined(sandbox.FakeScript{})
	starts := runReviewedCommand(t, "none", conf, unconf)
	if len(starts) != 1 || starts[0].Confined {
		t.Fatalf("starts %+v, want exactly one, unconfined", starts)
	}
	if n := len(conf.Starts()); n != 0 {
		t.Fatalf("%d starts on the confined fake under none", n)
	}
}
