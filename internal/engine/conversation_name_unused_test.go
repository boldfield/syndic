package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
)

// A conversation's stored name is no input of the engine: two runs that differ
// only in the name have the same history document (so the same context_hash).
func TestConversationNameIsNotReadForHistory(t *testing.T) {
	run := func(name *string) (doc string) {
		h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
		t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
		if name != nil {
			if _, err := h.Store.ChangeConversationName(t1.ConversationID, name, nil); err != nil {
				t.Fatal(err)
			}
		}
		conv := t1.ConversationID
		t2 := submitSolo(t, h, soloIn("s2", "q2", &conv))
		raw, err := h.Store.HistoryDocument(t2.ContextHash)
		if err != nil {
			t.Fatal(err)
		}
		// Turn ids are random per run; they are the one thing that may differ.
		return strings.ReplaceAll(string(raw), t1.TurnID, "TURN-1")
	}
	name := "a \"name\" with \\ and  "
	plainDoc := run(nil)
	namedDoc := run(&name)
	if plainDoc != namedDoc {
		t.Fatalf("naming the conversation changed the history:\n%s\n---\n%s", plainDoc, namedDoc)
	}
}
