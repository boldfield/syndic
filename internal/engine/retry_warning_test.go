package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
)

func retryLines(logged string) []string {
	var out []string
	for _, l := range strings.Split(logged, "\n") {
		if strings.HasPrefix(l, "retry: ") {
			out = append(out, l)
		}
	}
	return out
}

// A roster that sets only retry.max = 0 starts, and the start log warns that
// nothing, unreachable included, is retried; the default roster logs nothing.
func TestRetryMaxZeroWarnedAtStart(t *testing.T) {
	_, logged := startLog(t, enginetest.RosterTOML+"\n[retry]\nmax = 0\n", nil)
	want := "retry: retry.max is 0, so no failed attempt is retried; unreachable then also gets no retry"
	if lines := retryLines(logged); len(lines) != 1 || lines[0] != want {
		t.Fatalf("lines = %q, want [%q]", lines, want)
	}
	if _, logged := startLog(t, enginetest.RosterTOML, nil); len(retryLines(logged)) != 0 {
		t.Fatalf("default roster logged %q", retryLines(logged))
	}
}
