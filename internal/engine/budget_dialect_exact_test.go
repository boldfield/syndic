package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// The overheads and bytes per token the harness's engine reserves with: the
// defaults of the roster, and the harness's calibration of 4 bytes per token
// at the safety factor 0.75.
var (
	harnessOverheads     = budget.Overheads{MessageTokens: 8, RequestTokens: 16}
	harnessBytesPerToken = 3.0
)

// The reservation of a participant's request is the estimate over the count
// of its own dialect, exactly: not the other dialect's count, which differs by
// two bytes for each tool definition.
func TestParticipantReservationEqualsTheCountOfItsDialect(t *testing.T) {
	const chat, resp = config.DialectChatCompletionsV1, config.DialectResponsesV1
	reserved := map[string]int{}
	for _, dialect := range []string{chat, resp} {
		roster := strings.Replace(refereeRoster(""), `dialect = "chat_completions_v1"`, `dialect = "`+dialect+`"`, 1)
		h := enginetest.New(t, roster, map[string][]fake.Step{"author": {enginetest.Reply("done")}}, refereeOpts()...)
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
		if len(reqs) == 0 || len(reqs[0].Tools) == 0 {
			t.Fatalf("%s: the author's first request carries no tool definitions", dialect)
		}
		var got *int
		for _, r := range rows {
			if r.Participant == "author" && r.Phase != "referee" {
				got = r.EstimatedPromptTokens
				break
			}
		}
		if got == nil {
			t.Fatalf("%s: no author attempt with a reservation", dialect)
		}
		want := budget.RequestEstimateTokensFor(dialect, reqs[0].Messages, reqs[0].Tools, harnessBytesPerToken, harnessOverheads)
		if *got != want {
			t.Errorf("%s: reserved %d prompt tokens, want %d, the estimate over its own dialect's count", dialect, *got, want)
		}
		reserved[dialect] = *got
		other := chat
		if dialect == chat {
			other = resp
		}
		if wrong := budget.RequestEstimateTokensFor(other, reqs[0].Messages, reqs[0].Tools, harnessBytesPerToken, harnessOverheads); wrong == want {
			t.Fatalf("%s: the two dialects' counts agree at %d, so the test would not tell them apart", dialect, want)
		}
	}
	if reserved[resp] <= reserved[chat] {
		t.Errorf("responses reserved %d, chat %d: want the responses count larger", reserved[resp], reserved[chat])
	}
}

// The attachment variants of the bound and the estimate use the count of the
// endpoint's dialect: for a turn with tool definitions and an attachment block
// too large to admit, the refusal's admission figure differs between the two
// dialects by exactly two bytes for each definition; and a projection that
// fits grows by the same block under either dialect while staying above the
// Chat Completions one by the dialect's difference.
func TestAttachmentVariantsCountInTheEndpointsDialect(t *testing.T) {
	const chat, resp = config.DialectChatCompletionsV1, config.DialectResponsesV1
	_, defs := authorEstimate(t, chat)
	if len(defs) == 0 {
		t.Fatal("the preset offers no tool definitions")
	}
	harness := func(dialect string) *enginetest.Harness {
		roster := strings.Replace(refereeRoster(""), `dialect = "chat_completions_v1"`, `dialect = "`+dialect+`"`, 1)
		return enginetest.New(t, roster, nil, refereeOpts()...)
	}
	chatH, respH := harness(chat), harness(resp)
	input := strings.Repeat("a", 80000)

	// Refused: the attachment block alone takes the request past the bound.
	const tooBig = 200000
	refusal := func(h *enginetest.Harness) int64 {
		_, err := h.Engine.ProjectBudgetAttached("web", input, 0, tooBig)
		we := wantBudgetError(t, err, "context")
		if we.Admission == nil {
			t.Fatalf("refusal %+v names no admission figure", we)
		}
		return *we.Admission
	}
	if diff, want := refusal(respH)-refusal(chatH), int64(2*len(defs)); diff != want {
		t.Errorf("admission under responses_v1 exceeds chat_completions_v1 by %d tokens for %d definitions, want %d (two bytes each at one token per byte)", diff, len(defs), want)
	}

	// Admitted: the estimate grows by the block in both dialects, and the
	// responses estimate stays above the chat one.
	const block = 3000
	estimate := func(h *enginetest.Harness, att int) int64 {
		reply, err := h.Engine.ProjectBudgetAttached("web", "question", 0, att)
		if err != nil {
			t.Fatal(err)
		}
		return reply.EstimatedTokens
	}
	chatGrowth := estimate(chatH, block) - estimate(chatH, 0)
	respGrowth := estimate(respH, block) - estimate(respH, 0)
	if chatGrowth != respGrowth || chatGrowth < block/4 {
		t.Errorf("a %d-byte block grows the estimate by %d under chat_completions_v1 and %d under responses_v1, want the same growth", block, chatGrowth, respGrowth)
	}
	if estimate(respH, block) <= estimate(chatH, block) {
		t.Errorf("the attached estimate under responses_v1 (%d) is not above chat_completions_v1 (%d)", estimate(respH, block), estimate(chatH, block))
	}
}
