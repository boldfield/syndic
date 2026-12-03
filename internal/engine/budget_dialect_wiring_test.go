package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// authorEstimate is the estimate the author's first attempt of a tool turn was
// reserved with, on a roster whose endpoint runs the given dialect, and the
// tool definitions that request carried.
func authorEstimate(t *testing.T, dialect string) (int, []transport.Tool) {
	t.Helper()
	roster := strings.Replace(refereeRoster(""), `dialect = "chat_completions_v1"`, `dialect = "`+dialect+`"`, 1)
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author": {enginetest.Reply("done")},
	}, refereeOpts()...)
	reply, err := h.Engine.Submit(toolReq("s1", "web", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, "solo_complete", "solo_ok")
	rows, err := h.Store.ListAttempts(reply.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	reqs := requestsOf(h, "author")
	for _, r := range rows {
		if r.Participant == "author" && r.Phase != "referee" && len(reqs) > 0 && r.EstimatedPromptTokens != nil {
			return *r.EstimatedPromptTokens, reqs[0].Tools
		}
	}
	t.Fatal("no author attempt")
	return 0, nil
}

// A participant's reservation is counted in the dialect of its endpoint: the
// same turn on a responses_v1 endpoint reserves two bytes more for each tool
// definition than on a Chat Completions one (one token per byte here).
func TestParticipantReservationUsesEndpointDialect(t *testing.T) {
	chat, defs := authorEstimate(t, config.DialectChatCompletionsV1)
	resp, _ := authorEstimate(t, config.DialectResponsesV1)
	if len(defs) == 0 {
		t.Fatal("no tool definitions in the request")
	}
	if resp <= chat {
		t.Fatalf("responses estimate %d not above chat estimate %d for %d definitions", resp, chat, len(defs))
	}
}
