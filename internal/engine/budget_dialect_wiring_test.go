package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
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

// mixedRefereeRoster is remoteRefereeRoster with the caller's endpoint ("cloud")
// and the referee's endpoint ("lan") on the given dialects, and a preset that
// grants read and web.
func mixedRefereeRoster(callerDialect, refereeDialect string) string {
	r := remoteRefereeRoster()
	const chat = `dialect = "chat_completions_v1"`
	lan := strings.Index(r, `name = "lan"`)
	cloud := strings.Index(r, `name = "cloud"`)
	if lan < 0 || cloud < 0 {
		panic("roster shape changed")
	}
	set := func(r string, from int, dialect string) string {
		i := from + strings.Index(r[from:], chat)
		return r[:i] + `dialect = "` + dialect + `"` + r[i+len(chat):]
	}
	r = set(r, cloud, callerDialect)
	r = set(r, lan, refereeDialect)
	return r + `
[tools]
file_egress_destinations = ["cloud"]

[presets.cloudcmd]
mode = "solo"
author = "cloudauthor"
required_reviewers = []
tools = ["read", "web"]
`
}

// refereeCommandEstimate is the estimate the command referee's first request
// was reserved with, and its tool definitions, when the caller's endpoint runs
// callerDialect and the endpoint its referee_endpoint names runs
// refereeDialect.
func refereeCommandEstimate(t *testing.T, callerDialect, refereeDialect string) (int, []transport.Tool) {
	t.Helper()
	est, req := refereeCommandRequest(t, callerDialect, refereeDialect)
	return est, req.Tools
}

// refereeCommandRequest is refereeCommandEstimate with the whole request the
// referee's first attempt sent, so a test can count it itself.
func refereeCommandRequest(t *testing.T, callerDialect, refereeDialect string) (int, transport.CompleteRequest) {
	t.Helper()
	run := runCommandOn(t, mixedRefereeRoster(callerDialect, refereeDialect), "cloudcmd", "cloudauthor",
		map[string][]fake.Step{"refhost": {enginetest.Reply(commandAllow)}},
		append(refereeOpts(),
			enginetest.WithToolCalls("cloudauthor", transport.TriYes),
			enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes)),
		nil, nil, "cat a.txt")
	wantEnd(t, run.h, run.turn, engine.StateSoloComplete, "solo_ok")
	attempts := refereeAttempts(t, run.h, run.turn)
	reqs := requestsOf(run.h, "refhost")
	if len(attempts) != 1 || len(reqs) != 1 || attempts[0].EstimatedPromptTokens == nil {
		t.Fatalf("%d referee attempts, %d requests on the referee's endpoint", len(attempts), len(reqs))
	}
	return *attempts[0].EstimatedPromptTokens, reqs[0]
}

// A referee's reservation is counted in the dialect of the endpoint it runs
// on, whatever the dialect of the caller's endpoint, both ways round: the
// request is the same, and the responses count is larger by two bytes for
// each tool definition.
func TestRefereeReservationUsesRefereeEndpointDialect(t *testing.T) {
	const chat, resp = config.DialectChatCompletionsV1, config.DialectResponsesV1
	base, defs := refereeCommandEstimate(t, chat, chat)
	if len(defs) == 0 {
		t.Fatal("no tool definitions in the referee's request")
	}
	both, _ := refereeCommandEstimate(t, resp, resp)
	if both <= base {
		t.Fatalf("responses estimate %d not above chat estimate %d for %d definitions", both, base, len(defs))
	}
	if got, _ := refereeCommandEstimate(t, chat, resp); got != both {
		t.Fatalf("chat caller, responses referee: estimate %d, want %d", got, both)
	}
	if got, _ := refereeCommandEstimate(t, resp, chat); got != base {
		t.Fatalf("responses caller, chat referee: estimate %d, want %d", got, base)
	}
}

// A referee on an anthropic_messages_v1 endpoint is reserved with that
// dialect's count of its request, whatever the dialect of the caller's
// endpoint, and the count differs from the chat one for the same request.
func TestRefereeReservationUsesMessagesDialect(t *testing.T) {
	const chat, msgs = config.DialectChatCompletionsV1, config.DialectAnthropicMessagesV1
	base, defs := refereeCommandEstimate(t, chat, chat)
	if len(defs) == 0 {
		t.Fatal("no tool definitions in the referee's request")
	}
	got, mdefs := refereeCommandEstimate(t, chat, msgs)
	if got == base {
		t.Fatalf("messages referee estimate %d equals the chat estimate for the same request", got)
	}
	if len(mdefs) != len(defs) {
		t.Fatalf("%d definitions on the messages referee, %d on the chat one", len(mdefs), len(defs))
	}
	// The estimate is exactly this dialect's count of the request the referee
	// sent: default overheads (8 per message, 16 per request) and the
	// engine's 3.0 bytes per token (calibration 4.0, safety 0.75).
	est, req := refereeCommandRequest(t, chat, msgs)
	o := budget.Overheads{MessageTokens: 8, RequestTokens: 16}
	if want := budget.RequestEstimateTokensFor(msgs, req.Messages, req.Tools, 3.0, o); est != want {
		t.Fatalf("messages referee estimate %d, want %d from PromptBytesFor", est, want)
	}
	if chatWant := budget.RequestEstimateTokensFor(chat, req.Messages, req.Tools, 3.0, o); chatWant == est {
		t.Fatalf("chat count %d of the same request equals the messages count", chatWant)
	}
	if again, _ := refereeCommandEstimate(t, msgs, msgs); again != got {
		t.Fatalf("messages caller, messages referee: estimate %d, want %d", again, got)
	}
	if again, _ := refereeCommandEstimate(t, msgs, chat); again != base {
		t.Fatalf("messages caller, chat referee: estimate %d, want %d", again, base)
	}
}
