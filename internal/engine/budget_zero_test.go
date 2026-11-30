package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/prompt"
)

// A result built to hold predictable delimiters cannot hold the stand-in
// delimiter, and every delimiter a projection draws is that one.
func TestProjectionDelimiterSurvivesCollidingResult(t *testing.T) {
	var fills strings.Builder
	for k := 1; k <= 255; k++ {
		fills.WriteString(strings.Repeat(fmt.Sprintf("%02x", k), 16))
	}
	for _, result := range []string{"old " + strings.Repeat("0", 40) + " refs/heads/main", fills.String()} {
		doc := history.NewV2()
		err := doc.AddTurn(history.Turn{
			ID: "t1", State: "approved", Input: []byte("q"), Answer: []byte("a"), Label: "reviewed",
			EffectsState: "stopped",
			Effects: []history.Effect{{
				ID: "e1", Server: "srv", Tool: "tool", Arguments: []byte(`{}`), State: history.EffectDone,
				Result: []byte(result),
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		delim := standInDelimiter(doc, "next")
		if len(delim) != len(standInToken) || strings.Contains(string(doc.Bytes()), delim) {
			t.Fatalf("stand-in delimiter %q is the wrong length or occurs in the history", delim)
		}
		rnd := standInReader(delim)
		for range 3 {
			if d, err := prompt.NewDelimiter(rnd); err != nil || d != delim {
				t.Fatalf("drew %q, %v; want %q", d, err, delim)
			}
		}
		if _, err := prompt.AuthorWithHistory(doc, "next", standInReader(delim)); err != nil {
			t.Fatalf("projection refused a colliding result: %v", err)
		}
		if _, err := prompt.Proposal(doc, "next", standInReader(delim)); err != nil {
			t.Fatalf("proposal projection refused a colliding result: %v", err)
		}
	}
}
