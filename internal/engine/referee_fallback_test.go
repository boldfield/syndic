package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// sameModelRefereeRoster names the author's model as the endpoint's referee and
// gives the author the roster figures the referee falls back on (OQ-12).
func sameModelRefereeRoster(contextTokens, bytesPerToken string) string {
	r := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3"]
referee_model = "llama2"`, 1)
	r = strings.Replace(r, `id = "author"
model = "llama2"`, `id = "author"
model = "llama2"
context_tokens = `+contextTokens+`
bytes_per_token = `+bytesPerToken+``, 1)
	return r + `
[presets.web]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read", "web"]
`
}

// recordWithoutFigures seeds the shared (endpoint, model) probe record with no
// context bound and no calibration, so only the roster can supply them.
func recordWithoutFigures() []enginetest.Option {
	return []enginetest.Option{
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithContextBound("author", 0),
		enginetest.WithCalibration("author", 0),
	}
}

// A referee whose probe record lacks the context bound and calibration takes
// them from a participant of the same endpoint and model: web and exec are
// offered, and a referee decision is reserved against the roster's bound.
func TestRefereeTakesMissingFiguresFromSameModelParticipant(t *testing.T) {
	h := enginetest.New(t, sameModelRefereeRoster("128000", "3.0"), nil, recordWithoutFigures()...)
	if r := h.Engine.WebOfferReason("local"); r != "" {
		t.Fatalf("web off reason %q, want it offered", r)
	}

	calls := []webCall{{tools.NameWebFetch, "https://example.com/"}}
	run := runReferee(t, sameModelRefereeRoster("128000", "3.0"), recordWithoutFigures(), []fake.Step{allowReply()}, nil, calls)
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	if run.errs[0] != nil || !run.outs[0].Allow {
		t.Fatalf("outcome %+v, err %v", run.outs[0], run.errs[0])
	}
	if n := len(refereeAttempts(t, run.h, run.turn)); n != 1 {
		t.Fatalf("%d referee attempts, want the decision reserved and sent", n)
	}

	// The referee's request is estimated with the roster's bytes per token:
	// a smaller figure estimates more tokens for the same bytes.
	coarse := refereeAttempts(t, run.h, run.turn)[0]
	fine := runReferee(t, sameModelRefereeRoster("128000", "1.5"), recordWithoutFigures(), []fake.Step{allowReply()}, nil, calls)
	wantEnd(t, fine.h, fine.turn, engine.StateSoloComplete, "solo_ok")
	finer := refereeAttempts(t, fine.h, fine.turn)[0]
	if coarse.EstimatedPromptTokens == nil || finer.EstimatedPromptTokens == nil || *finer.EstimatedPromptTokens <= *coarse.EstimatedPromptTokens {
		t.Fatalf("estimates %v and %v: the decision is not reserved against the roster's bytes per token", coarse.EstimatedPromptTokens, finer.EstimatedPromptTokens)
	}
}

func TestExecOfferedWithRefereeFiguresFromParticipant(t *testing.T) {
	roster := sameModelRefereeRoster("128000", "3.0") + "\n[presets.exec]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"read\", \"exec\"]\n"
	h := enginetest.New(t, roster, nil,
		execOpts(t, passingBackend(allCaps), fakeShell(t, "bash"), recordWithoutFigures()...)...)
	if r := h.Engine.ExecOfferReason("author"); r != "" {
		t.Fatalf("exec not offered: %q", r)
	}
}

// With a referee model that no participant runs, the figures stay unknown.
func TestRefereeFiguresUnknownWithoutSameModelParticipant(t *testing.T) {
	roster := strings.Replace(sameModelRefereeRoster("128000", "3.0"), `referee_model = "llama2"`, `referee_model = "refmodel"`, 1)
	roster = strings.Replace(roster, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]`, 1)
	opts := append(recordWithoutFigures(),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithContextBound("", 0),
		enginetest.WithCalibration("", 0))
	h := enginetest.New(t, roster, nil, opts...)
	if r := h.Engine.WebOfferReason("local"); r != "referee_budget_unknown" {
		t.Fatalf("web reason %q, want referee_budget_unknown", r)
	}
	roster += "\n[presets.exec]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"read\", \"exec\"]\n"
	x := enginetest.New(t, roster, nil,
		execOpts(t, passingBackend(allCaps), fakeShell(t, "bash"), opts...)...)
	if r := x.Engine.ExecOfferReason("author"); r != "referee_budget_unknown" {
		t.Fatalf("exec reason %q, want referee_budget_unknown", r)
	}
}
