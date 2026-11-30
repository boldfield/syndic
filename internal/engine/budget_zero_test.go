package engine

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/prompt"
)

func TestProjectionDelimiterSurvivesZeroRunInResult(t *testing.T) {
	doc := history.NewV2()
	err := doc.AddTurn(history.Turn{
		ID: "t1", State: "approved", Input: []byte("q"), Answer: []byte("a"), Label: "reviewed",
		EffectsState: "stopped",
		Effects: []history.Effect{{
			ID: "e1", Server: "srv", Tool: "tool", Arguments: []byte(`{}`), State: history.EffectDone,
			Result: []byte("old " + strings.Repeat("0", 40) + " refs/heads/main"),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prompt.AuthorWithHistory(doc, "next", cyclingReader()); err != nil {
		t.Fatalf("projection refused a result holding a run of zeros: %v", err)
	}
}
