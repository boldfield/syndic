package engine_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// stageEffect gives a turn one effect with the given arguments, dispatched to
// the given outcome ("" leaves it pending).
func stageEffect(t *testing.T, h *enginetest.Harness, turnID, args, state, reply string) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		set, err := tx.CreateEffectSet(turnID, []byte(`[]`), []journal.EffectInput{
			{Server: "docs", ServerIdentity: "id1", Tool: "write", PinSHA256: "pin1", Args: []byte(args)},
		})
		if err != nil || state == "" {
			return err
		}
		if err := tx.DispatchEffect(set.Effects[0].ID); err != nil {
			return err
		}
		var body []byte
		if reply != "" || state != journal.EffectUncertain {
			body = []byte(reply)
		}
		_, err = tx.RecordEffectOutcome(set.Effects[0].ID, state, body)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHistoryIsV2AndBindsEffectState(t *testing.T) {
	hashFor := func(state string) (string, string) {
		h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
		t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
		conv := t1.ConversationID
		stageEffect(t, h, t1.TurnID, `{"n":1}`, state, "the reply")
		t2 := submitSolo(t, h, soloIn("s2", "q2", &conv))
		doc, err := h.Store.HistoryDocument(t2.ContextHash)
		if err != nil {
			t.Fatal(err)
		}
		return t2.ContextHash, string(doc)
	}
	doneHash, doneDoc := hashFor(journal.EffectDone)
	failedHash, _ := hashFor(journal.EffectFailed)
	if !strings.HasPrefix(doneDoc, "syndic-history/v2\n") || !strings.Contains(doneDoc, "the reply") {
		t.Fatalf("document:\n%s", doneDoc)
	}
	if doneHash == failedHash {
		t.Fatal("changing an effect's state left context_hash unchanged")
	}
}

func TestContextFromTurnLeavesEffectsOutOfDocumentNotJournal(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2", "a3"))
	t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := t1.ConversationID
	stageEffect(t, h, t1.TurnID, `{"marker":"effect-marker"}`, journal.EffectDone, "reply-marker")
	t2 := submitSolo(t, h, soloIn("s2", "q2", &conv))
	req := soloIn("s3", "q3", &conv)
	req.ContextFromTurn = &t2.TurnID
	t3 := submitSolo(t, h, req)

	full, _ := h.Store.HistoryDocument(t2.ContextHash)
	if !strings.Contains(string(full), "effect-marker") {
		t.Fatalf("untrimmed document lacks the effect:\n%s", full)
	}
	trimmed, _ := h.Store.HistoryDocument(t3.ContextHash)
	if strings.Contains(string(trimmed), "effect-marker") || strings.Contains(string(trimmed), "reply-marker") || strings.Contains(string(trimmed), "effects ") {
		t.Fatalf("trimmed document keeps effect fields:\n%s", trimmed)
	}
	err := h.Store.Tx(func(tx *journal.Tx) error {
		set, err := tx.EffectSet(t1.TurnID)
		if err != nil {
			return err
		}
		if len(set.Effects) != 1 || set.Effects[0].State != journal.EffectDone {
			t.Errorf("journal effects = %+v", set.Effects)
		}
		body, err := tx.Content(set.Effects[0].ReplySHA256)
		if err != nil || string(body) != "reply-marker" {
			t.Errorf("journal reply = %q, %v", body, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEffectFieldsOversizeHistoryRefusedWithoutTruncation(t *testing.T) {
	// As TestSubmitOversizeHistoryRefusedWithoutTruncation, with the bytes in
	// an effect's arguments, which are carried whole.
	big := `{"p":"` + strings.Repeat("x", 2600) + `"}`
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"),
		enginetest.WithContextBound("author", 10000))
	t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := t1.ConversationID
	stageEffect(t, h, t1.TurnID, big, journal.EffectDone, "ok")
	t2 := submitSolo(t, h, soloIn("s2", "q2", &conv))
	stageEffect(t, h, t2.TurnID, big, journal.EffectDone, "ok")

	_, err := h.Engine.Submit(soloIn("s3", "q3", &conv))
	we := wantRefusal(t, err, wire.ErrorCodeBudget)
	if we.Budget == nil || *we.Budget != "context" || we.Admission == nil || we.Limit == nil || *we.Admission <= *we.Limit {
		t.Fatalf("refusal = %+v", we)
	}
	if n := turnCount(t, h, conv); n != 2 {
		t.Fatalf("turns = %d: a refused submit wrote a turn", n)
	}
}
