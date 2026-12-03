package engine

import (
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/transport"
)

func dialectTools(n int) []transport.Tool {
	tools := make([]transport.Tool, n)
	for i := range tools {
		tools[i] = transport.Tool{Type: "function", Function: transport.ToolFunction{
			Name: "tool", Description: "d", Parameters: map[string]interface{}{"type": "object"},
		}}
	}
	return tools
}

// The two dialects differ by two bytes for each tool definition, and a
// partBudget counts in the dialect of the endpoint it was built from.
func TestPartBudgetCountsInItsDialect(t *testing.T) {
	msgs := []transport.Message{{Role: "user", Content: "hello"}}
	tools := dialectTools(3)
	chatBytes := budget.PromptBytes(msgs, tools)
	respBytes := budget.PromptBytesFor(config.DialectResponsesV1, msgs, tools)
	if respBytes-chatBytes != 2*len(tools) {
		t.Fatalf("responses %d vs chat %d: want a difference of %d", respBytes, chatBytes, 2*len(tools))
	}

	// One token per byte, no overheads: the admission bound is the byte count.
	chat := partBudget{tokensPerByteMax: 1, bytesPerToken: 1, dialect: config.DialectChatCompletionsV1, contextBound: 1000}
	resp := chat
	resp.dialect = config.DialectResponsesV1
	if got := chat.admission(msgs, tools); got != chatBytes {
		t.Fatalf("chat admission = %d, want %d", got, chatBytes)
	}
	if got := resp.admission(msgs, tools); got != respBytes {
		t.Fatalf("responses admission = %d, want %d", got, respBytes)
	}
	if got := resp.estimate(msgs, tools); got != respBytes {
		t.Fatalf("responses estimate = %d, want %d", got, respBytes)
	}
	if got := resp.admissionPlus(msgs, tools, 7); got != respBytes+7 {
		t.Fatalf("responses admissionPlus = %d, want %d", got, respBytes+7)
	}
	if got := resp.estimatePlus(msgs, tools, 7); got != respBytes+7 {
		t.Fatalf("responses estimatePlus = %d, want %d", got, respBytes+7)
	}
}

// One byte under the bound is admitted, one over is refused, with the
// boundary placed by the responses count; the chat count would misplace it.
func TestResponsesAdmissionBoundary(t *testing.T) {
	tools := dialectTools(3)
	base := []transport.Message{{Role: "user", Content: ""}}
	fixed := budget.PromptBytesFor(config.DialectResponsesV1, base, tools)
	const maxOut = 10
	pb := partBudget{tokensPerByteMax: 1, bytesPerToken: 1, dialect: config.DialectResponsesV1, contextBound: fixed + maxOut + 5}
	// The usable bound is the context bound less margin; place the prompt at it.
	room := pb.usable() - maxOut
	if room <= fixed {
		t.Fatalf("test setup: room %d not above fixed %d", room, fixed)
	}
	at := func(p partBudget, content int) bool {
		msgs := []transport.Message{{Role: "user", Content: string(make([]byte, content))}}
		return budget.Fits(p.admission(msgs, tools), maxOut, p.usable())
	}
	n := room - fixed
	if !at(pb, n) || at(pb, n+1) {
		t.Fatalf("responses boundary not at %d content bytes", n)
	}
	// Under the chat count the same request is two bytes per definition
	// smaller, so it admits content the responses count refuses.
	chat := pb
	chat.dialect = config.DialectChatCompletionsV1
	if !at(chat, n+2*len(tools)) || at(chat, n+2*len(tools)+1) {
		t.Fatalf("chat boundary not at %d content bytes", n+2*len(tools))
	}
	if at(pb, n+2*len(tools)) {
		t.Fatal("responses count admitted a request the chat count's boundary would")
	}
}

// budgetConstants takes the dialect from the profile it is given, which for a
// referee is the profile of the endpoint it runs on, whatever the dialect of
// the caller's endpoint.
func TestBudgetConstantsTakeDialectFromProfile(t *testing.T) {
	zero := 0
	zeroF := 0.0
	one := 1.0
	ctx := 1000
	eff := config.Effective{}
	eff.Budgets.MessageOverheadTokens = &zero
	eff.Budgets.RequestOverheadTokens = &zero
	eff.Budgets.ContextMargin = &zeroF
	mp := manifest.Participant{ContextBound: &ctx, BytesPerToken: &one}
	msgs := []transport.Message{{Role: "user", Content: "hello"}}
	tools := dialectTools(3)

	for _, dialect := range []string{config.DialectChatCompletionsV1, config.DialectResponsesV1} {
		ep := config.EndpointProfile{Dialect: dialect, TokensPerByteMax: &one}
		pb, missing := budgetConstants(eff, "x", mp, ep)
		if missing != "" {
			t.Fatalf("%s: lacks %s", dialect, missing)
		}
		if pb.dialect != dialect {
			t.Fatalf("dialect %q, want %q", pb.dialect, dialect)
		}
		want := budget.PromptBytesFor(dialect, msgs, tools)
		if got := pb.admission(msgs, tools); got != want {
			t.Fatalf("%s admission %d, want %d", dialect, got, want)
		}
	}
}
