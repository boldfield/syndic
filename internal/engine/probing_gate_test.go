package engine_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

func scriptedProbe(step string, ps fake.ProbeStep) *fake.Adapter {
	return fake.New(nil, fake.Options{
		Capability: goodCapability(),
		ProbeSteps: map[string]fake.ProbeStep{step: ps},
	})
}

func waitOf(ms int64) transport.ServerWait {
	return transport.ServerWait{Kind: transport.ServerWaitDuration, Millis: ms}
}

// A probe throttled on its first request records a cooldown and sends no
// second request; the next probe on the scope is not sent at all.
func TestStartupProbeThrottledRecordsCooldownAndSendsNoMore(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.spies["author"].Adapter = scriptedProbe("models", fake.ProbeStep{HTTPStatus: 429, ServerWait: waitOf(30000)})
	eng := env.start(nil)

	if got := env.spies["author"].steps; len(got) != 1 {
		t.Fatalf("author probe sent %v, want exactly its first request", got)
	}
	if got := env.count(`SELECT COUNT(*) FROM cooldowns`); got != 1 {
		t.Fatalf("cooldowns = %d, want 1", got)
	}
	if env.count(`SELECT COUNT(*) FROM attempts WHERE participant = 'reviewer'`) != 0 {
		t.Fatal("a probe request was journaled under a cooldown")
	}
	for _, id := range []string{"author", "reviewer"} {
		if state, _ := participantDetail(t, eng, id); state != engine.ParticipantUnprobed {
			t.Fatalf("%s state %q, want unprobed", id, state)
		}
	}
	if env.count(`SELECT COUNT(*) FROM attempts WHERE state != 'completed'`) != 0 {
		t.Fatal("a settled request left its attempt pending")
	}
	if env.count(`SELECT COUNT(*) FROM capacity_holds`) != 0 {
		t.Fatal("a throttled probe reserved capacity")
	}
}

// A response that is not a failure but states a wait records a cooldown.
func TestStartupProbeStatedWaitRecordsCooldown(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.spies["author"].Adapter = scriptedProbe("max_tokens", fake.ProbeStep{HTTPStatus: 200, ServerWait: waitOf(5000)})
	env.start(nil)
	if got := env.count(`SELECT COUNT(*) FROM cooldowns`); got != 1 {
		t.Fatalf("cooldowns = %d, want 1", got)
	}
	if got := env.spies["author"].steps; len(got) != 2 {
		t.Fatalf("author probe sent %v, want two requests", got)
	}
}

// A suspended endpoint stops the probes that follow: the request is not sent.
func TestStartupProbeNotSentToSuspendedEndpoint(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.spies["author"].fail = transport.ErrUnauthorized
	eng := env.start(nil)

	if got := env.count(`SELECT COUNT(*) FROM member_health WHERE endpoint_name = 'ep' AND model = '*' AND state = 'suspended'`); got != 1 {
		t.Fatalf("suspended endpoint rows = %d, want 1", got)
	}
	if env.count(`SELECT COUNT(*) FROM attempts WHERE participant = 'reviewer'`) != 0 {
		t.Fatal("a probe request was journaled to a suspended endpoint")
	}
	if state, _ := participantDetail(t, eng, "reviewer"); state != engine.ParticipantUnprobed {
		t.Fatalf("reviewer state %q, want unprobed", state)
	}
}

// A middle step's response feeds health as a completion's does, and the next
// request passes the suspension gate: a 404 on the first step suspends the
// member and nothing more is sent.
func TestStartupProbeIntermediateResponseSuspendsBeforeNextRequest(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.spies["author"].Adapter = scriptedProbe("models", fake.ProbeStep{HTTPStatus: 404})
	env.start(nil)

	if got := env.spies["author"].steps; len(got) != 1 {
		t.Fatalf("author probe sent %v, want exactly its first request", got)
	}
	if got := env.count(`SELECT COUNT(*) FROM member_health WHERE state = 'suspended'`); got < 1 {
		t.Fatalf("suspended rows = %d, want the 404 applied to health", got)
	}
	if env.count(`SELECT COUNT(*) FROM attempts WHERE state != 'completed'`) != 0 {
		t.Fatal("a settled request left its attempt pending")
	}
}

// A response stating a zero wait records an expired cooldown and does not
// stop the probe: the gate admits the next request.
func TestStartupProbeZeroWaitDoesNotStopProbe(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.spies["author"].Adapter = scriptedProbe("max_tokens", fake.ProbeStep{HTTPStatus: 200, ServerWait: waitOf(0)})
	env.start(nil)
	if got := env.spies["author"].steps; len(got) < 2 {
		t.Fatalf("author probe sent %v, want it to continue", got)
	}
}
