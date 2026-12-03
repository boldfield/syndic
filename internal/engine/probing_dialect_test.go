package engine_test

import (
	"strings"
	"testing"
)

// A record taken under responses_v1 does not satisfy a profile changed to
// chat_completions_v1: the participants are probed again (the converse of
// TestStartupProbeRecordUnderOtherDialectLeavesParticipantUnprobed, with the
// adapter version unchanged, so only the dialect differs).
func TestStartupProbeRecordUnderResponsesLeavesChatProfileUnprobed(t *testing.T) {
	chat := probeRoster("flat")
	responses := strings.Replace(chat, `dialect = "chat_completions_v1"`, `dialect = "responses_v1"`, 1)
	if responses == chat {
		t.Fatal("roster has no chat_completions_v1 dialect to change")
	}
	env := newProbeEnv(t, responses, goodCapability(), "")
	env.start(nil)
	for id, spy := range env.spies {
		if n := len(spy.probed()); n != 1 {
			t.Fatalf("%s probed %d times at first start, want 1", id, n)
		}
	}

	env.rewriteRoster(chat)
	env.start(nil)

	for id, spy := range env.spies {
		if n := len(spy.probed()); n != 2 {
			t.Fatalf("%s probed %d times after its endpoint changed to chat_completions_v1, want 2", id, n)
		}
	}
}
