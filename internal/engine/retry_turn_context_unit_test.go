package engine

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// Case 14: a web request holding a line of the context's diff is stopped by
// the canary the context seeds.
func TestRetryTurnCanaryStopsALineOfTheContext(t *testing.T) {
	line := "+secret_value_that_is_long_enough"
	ctx := &retryTurnContext{Answer: "answer text", Note: "Note on an earlier attempt.\n\n" + line + "\n"}
	s := tools.NewURLScreener(0)
	if v := s.Screen("https://example.com/?q=" + line[1:]); !v.Allowed {
		t.Fatalf("unseeded screener refused: %+v", v)
	}
	seedRetryTurnCanary(s, ctx)
	if v := s.Screen("https://example.org/?q=" + line[1:]); v.Allowed || v.Rule != tools.RuleCanary {
		t.Fatalf("verdict = %+v, want a canary refusal", v)
	}
	seedRetryTurnCanary(s, nil)
}

// applyTo places the two messages after the request and swaps the system
// paragraph; a nil context changes nothing.
func TestRetryTurnContextApplyTo(t *testing.T) {
	msgs := []transport.Message{{Role: "system", Content: "s"}, {Role: "user", Content: "request"}}
	if got := (*retryTurnContext)(nil).applyTo(msgs); len(got) != 2 {
		t.Fatalf("nil context changed the messages: %v", got)
	}
	c := &retryTurnContext{Answer: "ans", Note: "note"}
	got := c.applyTo(msgs)
	if len(got) != 4 || got[2].Role != "assistant" || got[2].Content != "ans" || got[3].Role != "user" || got[3].Content != "note" || !strings.HasSuffix(got[1].Content, "request") {
		t.Fatalf("got %v", got)
	}
}
