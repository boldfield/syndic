package engine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// deliberateExecRoster is the deliberate preset with the given grants, on a
// roster whose endpoint has a referee model.
func deliberateExecRoster(grants string) string {
	r := deliberateRoster(grants)
	return strings.Replace(r, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
}

// integratorFunc answers every request to the integrator's endpoint: the
// referee's decision, and the phase's text otherwise.
func integratorFunc() fake.Step {
	return enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		switch {
		case req.Model == "refmodel":
			return commandAllow
		case req.Envelope.Phase == "author":
			return deliberateEnvelope
		}
		return "text"
	})
}

func runDeliberateExec(t *testing.T, grants string, reviewerSteps []fake.Step) (*enginetest.Harness, *probeBackend, string) {
	t.Helper()
	area := t.TempDir()
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	for i := 0; i < 4; i++ {
		scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte("out\n")}}})
	}
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	waitAreaGoneAtCleanup(t, area)
	opts := append(refereeOpts(), enginetest.WithToolCalls("reviewer", transport.TriYes), enginetest.WithExec(engine.ExecOptions{
		Backend:  be,
		Shells:   []string{fakeShell(t, "bash")},
		SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
		TempDir:  area,
	}))
	h := enginetest.New(t, deliberateExecRoster(grants), map[string][]fake.Step{
		"author":   {integratorFunc(), integratorFunc(), integratorFunc(), integratorFunc(), integratorFunc()},
		"reviewer": reviewerSteps,
	}, opts...)
	ws := workspaceDir(t)
	name := "deliberate"
	rounds := 2
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: ws, MaxRounds: &rounds})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	return h, be, ws
}

// With exec in reviewer_tools every participant is offered bash in the
// proposal, critique and final review phases, and a proposer's command runs
// in its own scratch copy; the integrator is not offered it in integration.
func TestDeliberateExecReviewerTools(t *testing.T) {
	bashArgs, _ := json.Marshal(map[string]string{"command": "echo a > gen.txt"})
	h, be, ws := runDeliberateExec(t, `tools = ["read", "write"]
reviewer_tools = ["read", "exec"]

[tools]
max_calls_per_turn = 30
`, []fake.Step{toolStepWith(call("r1", tools.NameBash, string(bashArgs))), enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()})

	for id, calls := range h.Adapters {
		for i, c := range calls.Calls() {
			req := c.Request
			if req.Model == "refmodel" || len(req.Tools) == 0 {
				continue
			}
			switch phase := req.Envelope.Phase; phase {
			case "author":
				if hasTool(req, tools.NameBash) {
					t.Errorf("%s's integration offered bash", id)
				}
			default:
				if !hasTool(req, tools.NameBash) {
					t.Errorf("%s call %d (%s) offered %q, want bash", id, i, phase, defNames(req))
				}
			}
		}
	}
	for _, id := range []string{"author", "reviewer"} {
		for _, phase := range []string{"proposal", "critique"} {
			found := false
			for _, c := range h.Adapters[id].Calls() {
				if c.Request.Envelope.Phase == phase && hasTool(c.Request, tools.NameBash) {
					found = true
				}
			}
			if !found {
				t.Errorf("%s was not offered bash in %s", id, phase)
			}
		}
	}
	runs := be.seen()
	if len(runs) != 1 {
		t.Fatalf("%d commands started, want 1", len(runs))
	}
	if names := runs[0].scratchNames; len(names) != 1 || names[0] != "a.txt" {
		t.Errorf("proposer's scratch directory held %v, want a.txt", names)
	}
	if _, err := os.Stat(filepath.Join(ws, "gen.txt")); !os.IsNotExist(err) {
		t.Errorf("gen.txt reached the workspace (err %v)", err)
	}
	for _, req := range requestsOf(h, "author") {
		if req.Model != "refmodel" && strings.Contains(requestText(req), "gen.txt") {
			t.Error("the proposer's command reached the integrator")
		}
	}
}

// With exec only in tools no proposer is offered bash, and the integrator is
// offered it in integration only.
func TestDeliberateExecOnlyInTools(t *testing.T) {
	h, _, _ := runDeliberateExec(t, `tools = ["read", "write", "exec"]
reviewer_tools = ["read"]

[tools]
max_calls_per_turn = 30
`, []fake.Step{enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()})

	for id, calls := range h.Adapters {
		for i, c := range calls.Calls() {
			req := c.Request
			if req.Model == "refmodel" {
				continue
			}
			want := id == "author" && req.Envelope.Phase == "author"
			if hasTool(req, tools.NameBash) != want {
				t.Errorf("%s call %d (%s) offered %q, bash want %v", id, i, req.Envelope.Phase, defNames(req), want)
			}
		}
	}
}

// bashStep is a tool step calling bash with the command.
func bashStep(id, command string) fake.Step {
	args, _ := json.Marshal(map[string]string{"command": command})
	return toolStepWith(call(id, tools.NameBash, string(args)))
}

// runIntegratorBash runs a deliberate turn, with exec only in tools, in which
// the integrator runs one command in integration and one in the revision a
// block forces. outputs are what the two commands print. It returns the
// harness.
func runIntegratorBash(t *testing.T, outputs [2]string) *enginetest.Harness {
	t.Helper()
	area := t.TempDir()
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	for _, o := range outputs {
		scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{{Data: []byte(o)}}})
	}
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	waitAreaGoneAtCleanup(t, area)
	opts := append(refereeOpts(), enginetest.WithToolCalls("reviewer", transport.TriYes), enginetest.WithExec(engine.ExecOptions{
		Backend:  be,
		Shells:   []string{fakeShell(t, "bash")},
		SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
		TempDir:  area,
	}))
	allow := func() fake.Step { return enginetest.Reply(commandAllow) }
	h := enginetest.New(t, deliberateExecRoster(`tools = ["read", "write", "exec"]
reviewer_tools = ["read"]

[tools]
max_calls_per_turn = 30

[tools.exec]
max_output_bytes = 4096
`), map[string][]fake.Step{
		"author": {
			enginetest.Reply("p1"), enginetest.Reply("c1"),
			bashStep("i1", "echo one"), allow(), enginetest.Reply(deliberateEnvelope),
			bashStep("i2", "echo two"), allow(), enginetest.Reply(strings.Replace(deliberateEnvelope, "the answer", "the revised answer", 1)),
		},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
	}, opts...)
	name := "deliberate"
	rounds := 2
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: workspaceDir(t), MaxRounds: &rounds})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	return h
}

// The integrator, with exec in tools, is offered bash in integration and in
// the revision and no one else is; its command's output reaches the required
// reviewer verbatim in each review, and changing it changes the candidate
// hash.
func TestDeliberateIntegratorBashInIntegrationAndRevision(t *testing.T) {
	h := runIntegratorBash(t, [2]string{"OUT-ONE\n", "OUT-TWO\n"})

	var authorOffers int
	for id, calls := range h.Adapters {
		for i, c := range calls.Calls() {
			req := c.Request
			if req.Model == "refmodel" {
				continue
			}
			want := id == "author" && req.Envelope.Phase == "author"
			if hasTool(req, tools.NameBash) != want {
				t.Errorf("%s call %d (%s) offered %q, bash want %v", id, i, req.Envelope.Phase, defNames(req), want)
			}
			if want {
				authorOffers++
			}
		}
	}
	// Integration and the revision each make two requests: the tool step and
	// the answer after it.
	if authorOffers != 4 {
		t.Errorf("the integrator was offered bash %d times, want 4", authorOffers)
	}

	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 4 {
		t.Fatalf("%d reviewer requests, want 4", len(reqs))
	}
	first, second := reqs[2], reqs[3]
	if !strings.Contains(requestText(first), "OUT-ONE") {
		t.Errorf("the first review lacks the integration command's output:\n%s", requestText(first))
	}
	if !strings.Contains(requestText(second), "OUT-TWO") {
		t.Errorf("the review after the revision lacks the revision command's output:\n%s", requestText(second))
	}

	other := runIntegratorBash(t, [2]string{"OTHER-ONE\n", "OUT-TWO\n"})
	oreqs := requestsOf(other, "reviewer")
	if len(oreqs) != 4 {
		t.Fatalf("%d reviewer requests, want 4", len(oreqs))
	}
	if first.Envelope.CandidateHash == oreqs[2].Envelope.CandidateHash {
		t.Error("changing the integrator's command output did not change the candidate hash")
	}
}
