package engine

import (
	"math"
	"strings"
	"testing"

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
