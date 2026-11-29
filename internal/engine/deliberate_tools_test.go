package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// deliberateToolRoster gives the integrator read and write, every
// participant read in the proposal, critique and final review phases, and the
// given bound on each participant's lookups per phase and round.
func deliberateToolRoster(reviewerCalls string) string {
	r := deliberateRoster(`tools = ["read", "write"]
reviewer_tools = ["read"]

[tools]
max_reviewer_calls = ` + reviewerCalls + `
`)
	return r
}

func submitDeliberateTools(t *testing.T, h *enginetest.Harness, dir string) string {
	t.Helper()
	name := "deliberate"
	rounds := 2
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name, Workspace: dir, MaxRounds: &rounds})
	if err != nil {
		t.Fatal(err)
	}
	return reply.TurnID
}

func defNames(req transport.CompleteRequest) string {
	var names []string
	for _, d := range req.Tools {
		names = append(names, d.Function.Name)
	}
	return strings.Join(names, ",")
}

func hasTool(req transport.CompleteRequest, name string) bool {
	for _, n := range strings.Split(defNames(req), ",") {
		if n == name {
			return true
		}
	}
	return false
}

func requestText(req transport.CompleteRequest) string {
	var b strings.Builder
	for _, m := range req.Messages {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

// Every participant's proposal, critique and review requests carry the
// definitions of reviewer_tools and never a write tool; only the integrator's
// integration request carries tools.
func TestDeliberateToolsByPhase(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, deliberateToolRoster("5"), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
	})
	turnID := submitDeliberateTools(t, h, dir)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")

	for id, calls := range h.Adapters {
		for i, c := range calls.Calls() {
			req := c.Request
			phase := req.Envelope.Phase
			switch phase {
			case "author":
				if !hasTool(req, tools.NameWriteFile) || !hasTool(req, tools.NameReadFile) {
					t.Errorf("%s's integration offered %q, want read and write", id, defNames(req))
				}
			default:
				if !hasTool(req, tools.NameReadFile) {
					t.Errorf("%s call %d (%s) offered %q, want reviewer_tools", id, i, phase, defNames(req))
				}
				for _, w := range []string{tools.NameWriteFile, tools.NameEditFile, tools.NameUnstage, tools.NameBash, tools.NameUnstageEffect} {
					if hasTool(req, w) {
						t.Errorf("%s call %d (%s) offered %s", id, i, phase, w)
					}
				}
			}
		}
	}
}

// A tool result of the proposal or critique phase reaches no other
// participant and is not carried into its own later requests; the lookup
// itself is carried into the continuation of the same attempt only.
func TestDeliberateProposalAndCritiqueResultsStayPrivate(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, deliberateToolRoster("5"), map[string][]fake.Step{
		"author": {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {
			lookupStep(readCall("r1")), enginetest.Reply("p2"),
			lookupStep(readCall("r2")), enginetest.Reply("c2"),
			approveStep(),
		},
	})
	turnID := submitDeliberateTools(t, h, dir)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 5 {
		t.Fatalf("%d reviewer requests, want 5", len(reqs))
	}
	if toolMessage(reqs[1], "r1") == nil || !strings.Contains(requestText(reqs[1]), fileMarker) {
		t.Fatal("the proposal's continuation does not carry its own result")
	}
	for i, req := range reqs[2:] {
		if i == 1 { // the critique's continuation carries the critique's own
			if toolMessage(req, "r2") == nil {
				t.Fatal("the critique's continuation does not carry its own result")
			}
		}
		if toolMessage(req, "r1") != nil {
			t.Fatalf("request %d carries the proposal's lookup", i+2)
		}
	}
	if toolMessage(reqs[4], "r2") != nil || strings.Contains(requestText(reqs[4]), fileMarker) {
		t.Fatal("the review request carries a lookup of an earlier phase")
	}
	if requestsContain(requestsOf(h, "author"), fileMarker) || requestsContain(requestsOf(h, "author"), stepNote) {
		t.Fatal("the reviewer's lookups reached the integrator")
	}
}

// The bound on a participant's lookups starts again in the critique, in the
// first review and in the review of a revision.
func TestDeliberateReviewerBoundResetsPerPhaseAndRound(t *testing.T) {
	dir := workspaceDir(t)
	h := enginetest.New(t, deliberateToolRoster("1"), map[string][]fake.Step{
		"author": {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope)},
		"reviewer": {
			lookupStep(readCall("r1")), enginetest.Reply("p2"),
			lookupStep(readCall("r2")), enginetest.Reply("c2"),
			lookupStep(readCall("r3")), blockStep("b1"),
			lookupStep(readCall("r4")), v2Verdict("1", "approve", "", "b1 withdrawn"),
		},
	})
	turnID := submitDeliberateTools(t, h, dir)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 8 {
		t.Fatalf("%d reviewer requests, want 8", len(reqs))
	}
	for i, req := range reqs {
		want := i%2 == 0
		if (len(req.Tools) > 0) != want {
			t.Errorf("request %d (%s) offered %d tools, want definitions: %v", i, req.Envelope.Phase, len(req.Tools), want)
		}
	}
	wantCalls(t, reviewerCallsOf(t, h, turnID, "reviewer"),
		[2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallExecuted, ""},
		[2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallExecuted, ""})
}

// A block's citation of a result of the reviewer's own call in that review
// carries the result into the integrator's revision request.
func TestDeliberateCitedReviewResultReachesRevision(t *testing.T) {
	dir := workspaceDir(t)
	var h *enginetest.Harness
	cite := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		calls := reviewerCallsOf(t, h, req.Envelope.TurnID, "reviewer")
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "see "+calls[len(calls)-1].Result.ID, "r", "r")
	})
	h = enginetest.New(t, deliberateToolRoster("5"), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope)},
		"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), lookupStep(readCall("r1")), cite, v2Verdict("1", "approve", "", "b1 withdrawn")},
	})
	turnID := submitDeliberateTools(t, h, dir)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "author")
	if len(reqs) != 4 {
		t.Fatalf("%d integrator requests, want 4", len(reqs))
	}
	if requestsContain(reqs[:3], fileMarker) {
		t.Fatal("the reviewer's lookup reached the integrator before it was cited")
	}
	if n := strings.Count(requestText(reqs[3]), fileMarker); n != 1 {
		t.Fatalf("the cited result appears %d times in the revision request, want once", n)
	}
}

// A final-review block citing a result of the reviewer's proposal is refused
// as v5 refuses a citation it cannot resolve: nothing of the result reaches
// the integrator.
func TestDeliberateCitationOfEarlierPhaseRefused(t *testing.T) {
	dir := workspaceDir(t)
	var h *enginetest.Harness
	cite := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		calls := reviewerCallsOf(t, h, req.Envelope.TurnID, "reviewer")
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "see "+calls[0].Result.ID, "r", "r")
	})
	h = enginetest.New(t, deliberateToolRoster("5"), map[string][]fake.Step{
		"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope)},
		"reviewer": {lookupStep(readCall("r1")), enginetest.Reply("p2"), enginetest.Reply("c2"), cite, v2Verdict("1", "approve", "", "b1 withdrawn")},
	})
	turnID := submitDeliberateTools(t, h, dir)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
	if requestsContain(requestsOf(h, "author"), fileMarker) {
		t.Fatal("a result of the proposal phase reached the integrator through a citation")
	}
}

// Two proposers that read one path are served the same bytes, though the file
// changes between their reads: the second is served the turn's one recorded
// observation.
func TestDeliberateProposersServedSameBytes(t *testing.T) {
	dir := workspaceDir(t)
	rewrite := enginetest.ReplyFunc(func(transport.CompleteRequest) string {
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("CHANGED-AFTER-FIRST-READ\n"), 0o600); err != nil {
			t.Error(err)
		}
		return "p1"
	})
	h := enginetest.New(t, deliberateToolRoster("5"), map[string][]fake.Step{
		"author":   {toolStepWith(readCall("a1")), rewrite, enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {enginetest.Reply("p2"), toolStepWith(readCall("r1")), enginetest.Reply("c2"), approveStep()},
	})
	turnID := submitDeliberateTools(t, h, dir)
	wantEnd(t, h, turnID, engine.StateApproved, "all_approved")

	reqs := requestsOf(h, "reviewer")
	if len(reqs) != 4 {
		t.Fatalf("%d reviewer requests, want 4", len(reqs))
	}
	got := toolMessage(reqs[2], "r1")
	if got == nil || !strings.Contains(got.Content, fileMarker) || strings.Contains(got.Content, "CHANGED") {
		t.Fatalf("the second reader was not served the recorded bytes: %+v", got)
	}
}

// The integrator's read result reaches every reviewer verbatim with the
// candidate, and changing it changes the candidate hash.
func TestDeliberateIntegratorResultBindsCandidate(t *testing.T) {
	hashFor := func(content string) (string, string) {
		dir := workspaceDir(t)
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		h := enginetest.New(t, deliberateToolRoster("5"), map[string][]fake.Step{
			"author":   {enginetest.Reply("p1"), enginetest.Reply("c1"), toolStepWith(readCall("a1")), enginetest.Reply(deliberateEnvelope)},
			"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), approveStep()},
		})
		turnID := submitDeliberateTools(t, h, dir)
		wantEnd(t, h, turnID, engine.StateApproved, "all_approved")
		reqs := requestsOf(h, "reviewer")
		return reqs[2].Envelope.CandidateHash, requestText(reqs[2])
	}
	h1, text1 := hashFor("integrator-saw-one\n")
	h2, _ := hashFor("integrator-saw-two\n")
	if !strings.Contains(text1, "integrator-saw-one") {
		t.Fatalf("the reviewer's request lacks the integrator's result:\n%s", text1)
	}
	if h1 == h2 {
		t.Fatal("changing the integrator's result did not change the candidate hash")
	}
}

// A bound set per turn is shared by every phase: the one fetch the turn
// allows, spent in a proposal, is spent in the critique too.
func TestDeliberatePerTurnBoundHoldsAcrossPhases(t *testing.T) {
	r := reviewerSearchRoster(t)
	r = strings.ReplaceAll(r, `eligible_roles = ["author"]`, `eligible_roles = ["author", "reviewer"]`)
	r = strings.ReplaceAll(r, `eligible_roles = ["reviewer"]`, `eligible_roles = ["author", "reviewer"]`)
	r = strings.Replace(r, "[presets.review]", `[presets.dweb]
mode = "deliberate"
proposers = ["author", "reviewer"]
integrator = "author"
reviewer_tools = ["web"]

[presets.review]`, 1)
	r = strings.Replace(r, "[tools]\n", "[tools]\nmax_fetches_per_turn = 1\n", 1)
	sh := newFetchHarness(t, r, map[string][]fake.Step{
		"author": {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope)},
		"reviewer": {
			toolStepWith(fetchCall("r1", "https://"+fetchHost+"/one")), allowReply(), enginetest.Reply("p2"),
			toolStepWith(fetchCall("r2", "https://"+fetchHost+"/two")), enginetest.Reply("c2"),
			approveStep(),
		},
	}, okPage)
	name := "dweb"
	reply, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "what is the answer?", Preset: &name})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateApproved, "all_approved")
	calls := reviewerCallsOf(t, sh.Harness, reply.TurnID, "reviewer")
	wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	if text := resultText(t, sh, calls[1]); !strings.Contains(text, tools.RuleTurnCount) {
		t.Fatalf("refusal %q, want the count rule", text)
	}
}

// A block opened in a later review round that names a result from an earlier
// round is refused as an unresolvable citation: nothing of the result reaches
// the integrator's second revision.
func TestDeliberateCitationOfEarlierRoundRefused(t *testing.T) {
	dir := workspaceDir(t)
	var h *enginetest.Harness
	cite := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		calls := reviewerCallsOf(t, h, req.Envelope.TurnID, "reviewer")
		return strings.Join([]string{"VERDICT v2", "candidate: " + req.Envelope.CandidateHash, "attempt: " + req.Envelope.AttemptID, "round: 1",
			"block-state: b1 withdrawn", "verdict: block", "severity: high", "block_id: b2", "evidence: see " + calls[0].Result.ID, "remedy: r", "reason: r", "END VERDICT"}, "\n")
	})
	h = enginetest.New(t, deliberateToolRoster("5"), map[string][]fake.Step{
		"author": {enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope), enginetest.Reply(revisedEnvelope)},
		"reviewer": {
			enginetest.Reply("p2"), enginetest.Reply("c2"),
			lookupStep(readCall("r1")), blockStep("b1"),
			cite, v2Verdict("2", "approve", "", "b2 withdrawn"),
		},
	})
	turnID := submitDeliberateTools(t, h, dir)
	waitEnded(t, h, turnID)
	reqs := requestsOf(h, "author")
	if len(reqs) < 5 {
		t.Fatalf("%d integrator requests, want 5", len(reqs))
	}
	if strings.Contains(requestText(reqs[4]), fileMarker) {
		t.Fatal("a round-1 result reached the second revision through a round-2 citation")
	}
}
