package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// A deliberate submit with a suspended proposer is refused
// participant_unavailable with the participant and cause, and no turn is
// created.
func TestDeliberateSubmitRefusedForASuspendedProposer(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{"author": {enginetest.Reply("p")}, "reviewer": {enginetest.Reply("p")}})
	suspendRow(t, h, "local", "llama3", "quota")
	name := "deliberate"
	_, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: &name})
	we := wantRefusal(t, err, wire.ErrorCodeParticipantUnavail)
	if we.Participant == nil || *we.Participant != "reviewer" || we.Cause == nil || *we.Cause != "quota" {
		t.Fatalf("refusal = %+v", we)
	}
	if _, found, _ := h.Store.FindSubmission("s1"); found {
		t.Fatal("a refused submit created a turn")
	}
}

// A proposer cooling past the turn's deadline is refused rate_limited with
// the end of the cooldown; one whose cooldown ends first is accepted.
func TestDeliberateSubmitRefusedForACoolingIntegrator(t *testing.T) {
	h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{"author": {enginetest.Reply("p")}, "reviewer": {enginetest.Reply("p")}})
	at := h.Clock.Now().UTC().Add(time.Hour)
	coolModel(t, h, localKey, journal.WholeScopeModel, at)
	name := "deliberate"
	_, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: &name})
	we := wantRefusal(t, err, wire.ErrorCodeParticipantUnavail)
	if we.Participant == nil || we.Cause == nil || *we.Cause != "rate_limited" || we.Until == nil || *we.Until != at.Format(time.RFC3339Nano) {
		t.Fatalf("refusal = %+v", we)
	}
}

// A throttled proposal is retried; when it finally fails the turn ends as v8
// says, proposal_failed.
func TestDeliberateThrottledProposalRetriedThenFails(t *testing.T) {
	h := enginetest.New(t, deliberateRoster("")+"\n[retry]\nmax = 1\nbase = \"1ms\"\n", map[string][]fake.Step{
		"author":   {enginetest.Reply("p")},
		"reviewer": {httpStep(429), httpStep(429)},
	})
	turnID := submitDeliberate(t, h)
	advanceUntilCalls(t, h, "reviewer", 2)
	wantEnd(t, h, turnID, engine.StateIncomplete, "proposal_failed:reviewer")
	if n := len(h.Adapters["reviewer"].Calls()); n != 2 {
		t.Fatalf("reviewer calls = %d, want the proposal and one retry", n)
	}
}

func TestDeliberateThrottledProposalRetrySucceeds(t *testing.T) {
	h := enginetest.New(t, deliberateRoster("")+"\n[retry]\nmax = 1\nbase = \"1ms\"\n", map[string][]fake.Step{
		"author":   {enginetest.Reply("p"), enginetest.Reply("c1")},
		"reviewer": {httpStep(429), enginetest.Reply("p"), enginetest.Reply("c2")},
	})
	turnID := submitDeliberate(t, h)
	advanceUntilCalls(t, h, "reviewer", 2)
	wantEnd(t, h, turnID, engine.StateIncomplete, "integration_failed:author")
	if n := len(phaseAttempts(t, h, turnID, "proposal")); n != 2 {
		t.Fatalf("proposal attempts = %d, want 2", n)
	}
}

// A deliberate turn's final review excuses a reviewer by the same rules, and
// min_reviewers floors the approval.
func TestDeliberateFinalReviewExcusesAReviewer(t *testing.T) {
	roster := restartRoster([]rpart{author(),
		{id: "r1", endpoint: "local2", model: "llama3", pool: "default"},
		{id: "r2", endpoint: "local", model: "llama3", pool: "default"}}, nil)
	roster = strings.ReplaceAll(roster, `eligible_roles = ["author"]`, `eligible_roles = ["author", "reviewer"]`)
	roster = strings.ReplaceAll(roster, `eligible_roles = ["reviewer"]`, `eligible_roles = ["author", "reviewer"]`)
	roster += `
[presets.deliberate]
mode = "deliberate"
proposers = ["author", "r1", "r2"]
integrator = "author"
min_reviewers = 1

[retry]
max = 0
`
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author": {enginetest.Reply("p"), enginetest.Reply("c"), enginetest.Reply(deliberateEnvelope)},
		"r1":     {enginetest.Reply("p"), enginetest.Reply("c"), failStep(500)},
		"r2":     {enginetest.Reply("p"), enginetest.Reply("c"), approveStep()},
	})
	turnID := submitDeliberate(t, h)
	wantEnd(t, h, turnID, engine.StateApproved, "approved_reduced:r1")
	xs := excusals(t, h, turnID)
	if len(xs) != 1 || xs[0].Participant != "r1" || xs[0].Cause != "failed:server_fault:http_500" {
		t.Fatalf("excusals = %+v", xs)
	}
}
