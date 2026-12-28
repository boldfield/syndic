package fake

import (
	"context"
	"testing"

	"github.com/boldfield/syndic/internal/transport"
)

func replyStep(text string) Step {
	return Step{Kind: StepKindReply, Text: text, Status: transport.StatusComplete, TransportStatus: transport.TransportStatusOK}
}

func inTurn(turnID string) transport.CompleteRequest {
	return transport.CompleteRequest{Envelope: transport.AttemptEnvelope{TurnID: turnID}}
}

func answer(t *testing.T, a *Adapter, req transport.CompleteRequest) string {
	t.Helper()
	res, err := a.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.TransportStatus != transport.TransportStatusOK {
		return res.TransportStatus
	}
	return res.Text
}

// Each turn's requests take their own turn's steps in order, whichever turn
// sends first and however the two interleave.
func TestTurnScriptsAnswerEachTurnWhateverTheInterleaving(t *testing.T) {
	for _, order := range [][]string{
		{"A", "B", "A", "B"},
		{"B", "A", "B", "A"},
		{"A", "A", "B", "B"},
		{"B", "B", "A", "A"},
	} {
		a := New(nil, Options{TurnScripts: map[string][]Step{
			"A": {replyStep("A1"), replyStep("A2")},
			"B": {replyStep("B1"), replyStep("B2")},
		}})
		n := map[string]int{}
		for _, turn := range order {
			n[turn]++
			want := turn + string(rune('0'+n[turn]))
			if got := answer(t, a, inTurn(turn)); got != want {
				t.Fatalf("order %v: turn %s answer %d = %q, want %q", order, turn, n[turn], got, want)
			}
		}
	}
}

// A request outside every turn script takes the sequential script, and a used
// up turn script answers script_exhausted without touching it. A request with
// no turn id belongs to no turn, so an entry keyed by the empty id answers
// nothing and leaves the sequential cursor alone.
func TestTurnScriptsLeaveTheSequentialScriptToOtherRequests(t *testing.T) {
	a := New([]Step{replyStep("S1"), replyStep("S2"), replyStep("S3")}, Options{TurnScripts: map[string][]Step{
		"A": {replyStep("A1")},
		"":  {replyStep("E1"), replyStep("E2")},
	}})
	for i, c := range []struct{ turn, want string }{
		{"", "S1"},
		{"A", "A1"},
		{"other", "S2"},
		{"A", "script_exhausted"},
		{"", "S3"},
		{"", "script_exhausted"},
	} {
		if got := answer(t, a, inTurn(c.turn)); got != c.want {
			t.Fatalf("call %d (turn %q) = %q, want %q", i, c.turn, got, c.want)
		}
	}
	if got := len(a.Calls()); got != 6 {
		t.Fatalf("recorded %d calls, want 6", got)
	}
}

// A TurnKey replaces the envelope's turn id as the key, so steps can be keyed
// by something the test chose; a request it gives no key, or a key with no
// entry, takes the sequential script. The key it gives empty is a key like
// any other, with its own cursor.
func TestTurnKeyChoosesTheTurnScript(t *testing.T) {
	keys := map[string]string{"t1": "mark-A", "t2": "mark-A", "t3": "", "t4": "mark-none"}
	a := New([]Step{replyStep("S1"), replyStep("S2")}, Options{
		TurnScripts: map[string][]Step{
			"mark-A": {replyStep("A1"), replyStep("A2")},
			"":       {replyStep("E1"), replyStep("E2")},
		},
		TurnKey: func(req transport.CompleteRequest) (string, bool) {
			k, ok := keys[req.Envelope.TurnID]
			return k, ok
		},
	})
	for i, c := range []struct{ turn, want string }{
		{"t2", "A1"},
		{"t3", "E1"},
		{"t5", "S1"},
		{"t1", "A2"},
		{"t4", "S2"},
		{"t3", "E2"},
		{"t3", "script_exhausted"},
	} {
		if got := answer(t, a, inTurn(c.turn)); got != c.want {
			t.Fatalf("call %d (turn %q) = %q, want %q", i, c.turn, got, c.want)
		}
	}
}
