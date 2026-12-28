package fake

import (
	"context"
	"testing"

	"github.com/boldfield/syndic/internal/transport"
)

func TestTurnScriptCursorsAreIndependent(t *testing.T) {
	a := New([]Step{{Kind: StepKindReply, Text: "S1"}}, Options{TurnScripts: map[string][]Step{
		"":   {{Kind: StepKindReply, Text: "E1"}, {Kind: StepKindReply, Text: "E2"}},
		"mk": {{Kind: StepKindReply, Text: "M1"}, {Kind: StepKindReply, Text: "M2"}},
	}})
	call := func(turn, content string) string {
		res, _ := a.Complete(context.Background(), transport.CompleteRequest{
			Envelope: transport.AttemptEnvelope{TurnID: turn},
			Messages: []transport.Message{{Role: "user", Content: content}},
		})
		return res.Text
	}
	// An empty key matches nothing; unkeyed requests take the sequential script.
	for _, c := range []struct{ turn, content, want string }{
		{"", "x", "S1"}, {"", "x", ""}, {"t", "has mk inside", "M1"}, {"t", "mk", "M2"}, {"t", "mk", ""},
	} {
		if got := call(c.turn, c.content); got != c.want {
			t.Fatalf("turn %q %q got %q, want %q", c.turn, c.content, got, c.want)
		}
	}
}
