package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// A real endpoint's raw output is the response body; the fake adapter makes it
// the text unless the step says otherwise. These tests say otherwise.

const replyTextBody = `{"id":"resp-1","choices":[{"message":{"content":"the model's answer"}}]}`

func withRawBody(step fake.Step, text string) fake.Step {
	step.Text = text
	step.RawOutput = strings.Replace(replyTextBody, "the model's answer", text, 1)
	return step
}

func TestAnswerSoloShowsReplyTextNotResponseBody(t *testing.T) {
	h := scripted(t, withRawBody(enginetest.Reply(""), "solo reply text"), approve())
	r := startAnswerRig(t, h)
	solo := "solo"
	submit(t, r, wire.SubmitRequest{SubmissionID: "s1", Input: "q", Preset: &solo})
	v := untilView(t, r, "UNREVIEWED (solo)", "solo reply text")
	if strings.Contains(v, "choices") {
		t.Fatalf("the chat shows the response body:\n%s", v)
	}

	// The transcript tab still shows the raw output of the author's attempt.
	tv := openTranscript(t, r, 2, 120, 40)
	if !strings.Contains(tv, `"choices"`) {
		t.Fatalf("the transcript lost the raw response body:\n%s", tv)
	}
}

func TestAnswerDraftShowsReplyTextNotResponseBody(t *testing.T) {
	h := scripted(t, withRawBody(enginetest.Reply(""), "draft reply text"), approve())
	release := h.Hold("reviewer")
	r := startAnswerRig(t, h)
	r.until(t, "drafts on", func(a *App) (string, bool) { a.SetDraftsEnabled(true); return "", true })
	openReviewTurn(t, r)
	v := untilView(t, r, "UNREVIEWED DRAFT", "draft reply text")
	if strings.Contains(v, "choices") {
		t.Fatalf("the draft shows the response body:\n%s", v)
	}
	release()
	v = untilView(t, r, "approved by", "draft reply text")
	if strings.Contains(v, "UNREVIEWED DRAFT") || strings.Contains(v, "choices") {
		t.Fatalf("after approval:\n%s", v)
	}
}

func TestAnswerDraftShowsRevisedText(t *testing.T) {
	roster := strings.Replace(enginetest.RosterTOML, "max_rounds = 0", "max_rounds = 2\nmax_rounds_ceiling = 5", 1)
	blocked := make(chan struct{})
	block := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		close(blocked)
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "wrong", "fix it", "wrong")
	})
	approveV2 := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictV2WithBlockStates(req.Envelope.CandidateHash, req.Envelope.AttemptID, 1, []string{"block-state: b1 withdrawn"})
	})
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author": {
			withRawBody(enginetest.Reply(""), "first candidate text"), withRawBody(enginetest.Reply(""), "revised candidate text"),
			enginetest.Reply("ok"), enginetest.Reply("ok"),
		},
		"reviewer": {block, approveV2},
	})
	release := h.Hold("reviewer")
	r := startAnswerRig(t, h)
	r.until(t, "drafts on", func(a *App) (string, bool) { a.SetDraftsEnabled(true); return "", true })
	r.typeLine("question")
	untilView(t, r, "UNREVIEWED DRAFT", "first candidate text")
	release()
	// The first review has begun, so the next reviewer call is the second round.
	<-blocked
	releaseSecondRound := h.Hold("reviewer")
	v := untilView(t, r, "UNREVIEWED DRAFT", "revised candidate text")
	if strings.Contains(v, "choices") || strings.Contains(v, "first candidate text") || strings.Contains(v, "approved by") {
		t.Fatalf("running view after the revision:\n%s", v)
	}
	releaseSecondRound()
	v = untilView(t, r, "approved by", "revised candidate text")
	if strings.Contains(v, "choices") || strings.Contains(v, "first candidate text") {
		t.Fatalf("view:\n%s", v)
	}
}

// deliberateRoster is the deliberate roster with three proposers.
func deliberateRoster() string {
	toml := strings.ReplaceAll(enginetest.RosterTOML, `eligible_roles = ["author"]`, `eligible_roles = ["author", "reviewer"]`)
	toml = strings.ReplaceAll(toml, `eligible_roles = ["reviewer"]`, `eligible_roles = ["author", "reviewer"]`)
	toml = strings.Replace(toml, "[[endpoints]]", `[[participants]]
id = "critic"
model = "llama3"
route = "api"
endpoint = "local"
eligible_roles = ["author", "reviewer"]
pool = "default"
accept_unknown_truncation = true

[[endpoints]]`, 1)
	return toml + `
[pools.default]
concurrency = 10

[presets.deliberate]
mode = "deliberate"
proposers = ["author", "reviewer", "critic"]
integrator = "author"
`
}

func TestAnswerDeliberateDraftNeverShowsResponseBody(t *testing.T) {
	const final = "=== SYNDIC ANSWER ===\nintegrated answer text\n=== SYNDIC DISPOSITION ===\nall folded in"
	scripts := map[string][]fake.Step{
		"author": {
			withRawBody(enginetest.Reply(""), "author proposal"), withRawBody(enginetest.Reply(""), "author critique"),
			withRawBody(enginetest.Reply(""), final), enginetest.Reply("ok"),
		},
	}
	for _, id := range []string{"reviewer", "critic"} {
		scripts[id] = []fake.Step{
			withRawBody(enginetest.Reply(""), id+" proposal"), withRawBody(enginetest.Reply(""), id+" critique"),
			approve(), enginetest.Reply("ok"),
		}
	}
	h := enginetest.New(t, deliberateRoster(), scripts)
	r := startAnswerRig(t, h)
	r.until(t, "drafts on", func(a *App) (string, bool) { a.SetDraftsEnabled(true); return "", true })
	deliberate := "deliberate"
	submit(t, r, wire.SubmitRequest{SubmissionID: "d1", Input: "q", Preset: &deliberate})
	var leaked string
	r.until(t, "the deliberate turn approved", func(a *App) (string, bool) {
		v := a.View()
		if strings.Contains(v, "choices") && leaked == "" {
			leaked = v
		}
		return v, strings.Contains(v, "approved by") && strings.Contains(v, "integrated answer text")
	})
	if leaked != "" {
		t.Fatalf("the chat showed a response body:\n%s", leaked)
	}
}

func TestAnswerDraftWithNoSuchContentShowsBannerOnly(t *testing.T) {
	asciiProfile(t)
	setup := func(err error) []string {
		a := chatApp(t)
		a.SetDraftsEnabled(true)
		addTurn(a, "t1", 1, "reviewers_dispatched", "q", "")
		a.state.CurrentTurn = "t1"
		a.state.Attempts["au"] = AttemptInfo{ID: "au", TurnID: "t1", Phase: "author", Status: "complete"}
		a.content.Store("text:au", "", err)
		return plainChat(a)
	}
	got := strings.Join(setup(&wire.Error{Code: wire.ErrorCodeNotFound}), "\n")
	if !strings.Contains(got, "UNREVIEWED DRAFT") || strings.Contains(got, "error:") {
		t.Errorf("no such content:\n%s", got)
	}
	got = strings.Join(setup(&wire.Error{Code: wire.ErrorCodeInternal}), "\n")
	if !strings.Contains(got, "error: ") {
		t.Errorf("other failure not shown:\n%s", got)
	}
}
