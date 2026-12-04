package engine

import (
	"math"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

// The line and the statements are priced at least as long as what is sent.
func TestAllowanceLineAndStatementsFitTheirPricing(t *testing.T) {
	for _, residual := range []int{0, 1023, 1024, 5000, math.MaxInt} {
		if got := allowanceLineFor(residual); len(got) > allowanceLineBytes {
			t.Errorf("the line for %d is %d bytes, priced at %d", residual, len(got), allowanceLineBytes)
		}
	}
	if got := allowanceLineFor(5000); got != "allowance: about 4096 bytes of further tool results in total" {
		t.Errorf("line = %q", got)
	}
	// The pricing counts the call bound's statement, which is the longer.
	for _, c := range []struct{ priced, sent string }{
		{toolLimitStatement, toolAllowanceStatement},
		{reviewerLimitStatement, reviewerAllowanceStatement},
		{proposalLimitStatement, proposalAllowanceStatement},
	} {
		if len(c.sent) > len(c.priced) {
			t.Errorf("%q is longer than the %d bytes it is priced at", c.sent, len(c.priced))
		}
	}
}

// An earlier attempt's note keeps its allowance line when its attempt id is
// replaced.
func TestWithCurrentAttemptIDKeepsTheLine(t *testing.T) {
	line := allowanceLineFor(8192)
	for _, prefix := range []string{"", reviewerLimitStatement + "\n"} {
		old := prefix + reviewerAttemptNote("old") + "\n" + line
		msgs := withCurrentAttemptID([]transport.Message{{Role: "user", Content: old}}, "old", "new")
		want := prefix + reviewerAttemptNote("new") + "\n" + line
		if msgs[0].Content != want {
			t.Errorf("got %q, want %q", msgs[0].Content, want)
		}
		if strings.Contains(msgs[0].Content, "old") {
			t.Errorf("still names the earlier attempt")
		}
	}
}

func messageBytes(msgs []transport.Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Content)
	}
	return n
}

// The author's next-request carrier, rendered after a step, is at least as
// large as the request sent after that step, both with the allowance line and
// with the allowance statement.
func TestAuthorCarrierPricesTheBytesSent(t *testing.T) {
	e := &Engine{}
	call := transport.ToolCall{ID: "c1", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: `{"path":"a.txt"}`}}
	req := transport.CompleteRequest{Messages: []transport.Message{{Role: "user", Content: "read it"}}}
	res := transport.CompleteResult{ToolCalls: []transport.ToolCall{call}}
	slot := toolCallOutcome{call: journal.ToolCall{Name: "read_file", ProviderCallID: "c1"}, status: journal.ToolCallExecuted, content: []byte("file content")}
	out := toolStepOutcome{results: []toolCallOutcome{slot}}
	carrier := e.authorNextCarrier(partBudget{}, "author", req, res, nil, 0)
	priced, _, err := carrier.render(out.results, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		sent string
	}{
		{"line", allowanceLineFor(math.MaxInt)},
		{"statement", toolAllowanceStatement},
		{"bound statement", toolLimitStatement},
	} {
		msgs, _, err := toolStepMessagesFrom(standInReader(standInDelimiter(nil, "file content")), req, res, out, false)
		if err != nil {
			t.Fatal(err)
		}
		sent := append(msgs, transport.Message{Role: "user", Content: c.sent})
		if got, want := messageBytes(priced), messageBytes(sent); got < want {
			t.Errorf("%s: the carrier prices %d bytes, %d are sent", c.name, got, want)
		}
	}
}

// A reviewer's attempt note is priced with a stand-in attempt id and the
// allowance line, and the statement ahead of it; what is sent is no longer.
func TestReviewerNotePricesTheBytesSent(t *testing.T) {
	id := strings.Repeat("f", len(standInToken))
	priced := reviewerAttemptNote(standInToken) + "\n" + allowanceLine()
	for name, c := range map[string]struct{ priced, sent string }{
		"line":      {priced, reviewerAttemptNote(id) + "\n" + allowanceLineFor(math.MaxInt)},
		"statement": {reviewerLimitStatement + "\n" + priced, reviewerAllowanceStatement + "\n" + reviewerAttemptNote(id)},
	} {
		if len(c.sent) > len(c.priced) {
			t.Errorf("%s: %d bytes sent, priced at %d", name, len(c.sent), len(c.priced))
		}
	}
}
