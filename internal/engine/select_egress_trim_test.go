package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// farSelectorRoster is the egress roster with a selector, configured with the
// history context, on an offsite endpoint that is not a file egress
// destination. A participant on the endpoint gives the selector its adapter.
func farSelectorRoster(t *testing.T) string {
	t.Helper()
	roster := egressRoster(t, "lan")
	roster = strings.Replace(roster, "[[endpoints]]\nname = \"lan\"", `[[endpoints]]
name = "far"
base_url = "http://203.0.113.9:11434/v1"
declared_location = "cloud"
declared_execution = "remote"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["fmodel"]
tokens_per_byte_max = 1.0

[[endpoints]]
name = "lan"`, 1)
	roster = strings.Replace(roster, "allowed_destinations = []", `allowed_destinations = ["far"]`, 1)
	// A participant on the endpoint gives the selector its adapter.
	roster = strings.Replace(roster, "[[endpoints]]\nname = \"far\"", "[[participants]]\nid = \"spare\"\nmodel = \"fmodel\"\nroute = \"api\"\nendpoint = \"far\"\neligible_roles = [\"reviewer\"]\npool = \"default\"\n\n[[endpoints]]\nname = \"far\"", 1)
	roster += `
[selector]
model = "fmodel"
endpoint = "far"
candidates = ["solo", "review"]
fallback = "review"
context = "history"
`
	return roster
}

// With "history", a file-tainted conversation and a selector endpoint that is
// neither local nor a file egress destination, the selector is not asked, also
// when the only tainted turns are trimmed out of view: taint is the
// conversation's, from the journal.
func TestSelectedSubmitWithholdsHistoryWhenTheTaintedTurnIsTrimmedOutOfView(t *testing.T) {
	h := enginetest.New(t, farSelectorRoster(t), map[string][]fake.Step{
		"author":   {enginetest.Reply("a1"), enginetest.Reply("a2"), enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	}, enginetest.WithToolCalls("author", transport.TriYes), enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes))
	conv, toolFree := taintedConversation(t, h)

	req := selectReq("s1", "q")
	req.ConversationID = &conv
	req.ContextFromTurn = &toolFree
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	sel := selectionOf(t, h, reply.TurnID)
	if sel.By != "fallback" || sel.Cause != "history_withheld:egress" || sel.ContextSent != "none" || sel.Preset != "review" {
		t.Fatalf("selection = %+v", sel)
	}
	if n := len(selectorRequests(h)); n != 0 {
		t.Fatalf("selector received %d requests, want none", n)
	}
}
