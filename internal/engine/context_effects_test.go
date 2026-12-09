package engine_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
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

// finishEffect dispatches a turn's one pending effect and records its outcome.
func finishEffect(t *testing.T, h *enginetest.Harness, turnID, state, reply string) {
	t.Helper()
	err := h.Store.Tx(func(tx *journal.Tx) error {
		set, err := tx.EffectSet(turnID)
		if err != nil {
			return err
		}
		if err := tx.DispatchEffect(set.Effects[0].ID); err != nil {
			return err
		}
		_, err = tx.RecordEffectOutcome(set.Effects[0].ID, state, []byte(reply))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// parsedTurn parses the stored document of hash and returns its turn id.
func parsedTurn(t *testing.T, h *enginetest.Harness, hash, id string) (history.Turn, string) {
	t.Helper()
	raw, err := h.Store.HistoryDocument(hash)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := history.Parse(raw)
	if err != nil {
		t.Fatalf("parse %s: %v\n%s", hash, err, raw)
	}
	for _, turn := range doc.Included() {
		if turn.ID == id {
			return turn, string(raw)
		}
	}
	t.Fatalf("turn %s is not in the document:\n%s", id, raw)
	return history.Turn{}, ""
}

// hashOfTurn is the context hash a v2 document holding only turn would have.
func hashOfTurn(t *testing.T, turn history.Turn) string {
	t.Helper()
	doc := history.NewV2()
	if err := doc.AddTurn(turn); err != nil {
		t.Fatal(err)
	}
	return doc.Hash()
}

// The same journaled turn is rendered twice, before and after its effect runs,
// so the two documents hold the same ids and differ only in the effect's state
// (and the result that state brings); their context hashes must differ.
func TestHistoryIsV2AndBindsEffectState(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2", "a3"))
	t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
	conv := t1.ConversationID
	stageEffect(t, h, t1.TurnID, `{"n":1}`, "", "")
	t2 := submitSolo(t, h, soloIn("s2", "q2", &conv))
	before, beforeDoc := parsedTurn(t, h, t2.ContextHash, t1.TurnID)
	if !strings.HasPrefix(beforeDoc, "syndic-history/v3\n") {
		t.Fatalf("document:\n%s", beforeDoc)
	}
	if len(before.Effects) != 1 || before.Effects[0].State != history.EffectNotRun || before.Effects[0].Result != nil {
		t.Fatalf("pending effect rendered as %+v", before.Effects)
	}

	finishEffect(t, h, t1.TurnID, journal.EffectDone, "the reply")
	t3 := submitSolo(t, h, soloIn("s3", "q3", &conv))
	after, afterDoc := parsedTurn(t, h, t3.ContextHash, t1.TurnID)
	if len(after.Effects) != 1 || after.Effects[0].State != history.EffectDone || string(after.Effects[0].Result) != "the reply" {
		t.Fatalf("done effect rendered as %+v", after.Effects)
	}
	if t2.ContextHash == t3.ContextHash {
		t.Fatal("changing an effect's state left context_hash unchanged")
	}
	if !strings.Contains(afterDoc, "the reply") {
		t.Fatalf("document lacks the result:\n%s", afterDoc)
	}

	// Apart from the effect's state, its result and the set state the
	// state derives, the turn is rendered identically: the hash moved with
	// the state and nothing else.
	if hashOfTurn(t, before) == hashOfTurn(t, after) {
		t.Fatal("turn hash unchanged by the effect's state")
	}
	moved := before
	moved.EffectsState = after.EffectsState
	moved.Effects = []history.Effect{before.Effects[0]}
	moved.Effects[0].State = history.EffectDone
	moved.Effects[0].Result = []byte("the reply")
	if hashOfTurn(t, moved) != hashOfTurn(t, after) {
		t.Fatalf("the turn changed beyond its effect's state:\nbefore:\n%s\nafter:\n%s", beforeDoc, afterDoc)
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

// zeroRun is an effect reply holding a run of zeros, such as a git null object
// id, longer than a delimiter: a projection whose stand-in delimiter is all
// zeros would collide with it.
var zeroRun = "old " + strings.Repeat("0", 40) + " refs/heads/main"

// fillRuns is a 256-byte effect reply, well inside max_history_result_bytes,
// holding the eight delimiters a reader filling each draw with the bytes 1
// to 8 yields: a projection that redraws a predictable delimiter at most
// eight times would collide on every draw.
var fillRuns = func() string {
	var b strings.Builder
	for k := 1; k <= 8; k++ {
		b.WriteString(strings.Repeat(fmt.Sprintf("%02x", k), 16))
	}
	return b.String()
}()

// collidingResults are effect replies built to collide with a predictable
// stand-in delimiter.
var collidingResults = map[string]string{"zero run": zeroRun, "fill runs": fillRuns}

// collidingConversation is a solo first turn whose effect replied reply; it
// returns the conversation id.
func collidingConversation(t *testing.T, h *enginetest.Harness, reply string) string {
	t.Helper()
	t1 := submitSolo(t, h, soloIn("s1", "q1", nil))
	stageEffect(t, h, t1.TurnID, `{}`, journal.EffectDone, reply)
	return t1.ConversationID
}

// The review-mode projection, its revision rounds and the round projection
// a block starts are all built over a history holding a colliding result.
func TestReviewSubmitOverCollidingResult(t *testing.T) {
	for name, result := range collidingResults {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, revisionRoster("2"), map[string][]fake.Step{
				"author":   {enginetest.Reply("a1"), enginetest.Reply(authorText), enginetest.Reply(revisedText)},
				"reviewer": {blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
			})
			conv := collidingConversation(t, h, result)
			rounds := 2
			reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "what is the answer?", ConversationID: &conv, MaxRounds: &rounds})
			if err != nil {
				t.Fatalf("submit over a colliding result: %v", err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
			if n := revisionDispatches(h, reply.TurnID); n != 1 {
				t.Fatalf("revision dispatches = %d, want 1", n)
			}
		})
	}
}

// As TestReviewSubmitOverCollidingResult, for a deliberate preset.
func TestDeliberateSubmitOverCollidingResult(t *testing.T) {
	for name, result := range collidingResults {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, deliberateRoster(""), map[string][]fake.Step{
				"author":   {enginetest.Reply("a1"), enginetest.Reply("p1"), enginetest.Reply("c1"), enginetest.Reply(deliberateEnvelope), enginetest.Reply(revisedEnvelope)},
				"reviewer": {enginetest.Reply("p2"), enginetest.Reply("c2"), blockStep("b1"), v2Verdict("1", "approve", "", "b1 withdrawn")},
			})
			conv := collidingConversation(t, h, result)
			preset, rounds := "deliberate", 2
			reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "what is the answer?", Preset: &preset, ConversationID: &conv, MaxRounds: &rounds})
			if err != nil {
				t.Fatalf("submit over a colliding result: %v", err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
		})
	}
}

// A solo submit over the same histories.
func TestSoloSubmitOverCollidingResult(t *testing.T) {
	for name, result := range collidingResults {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, soloScriptN("a1", "a2"))
			conv := collidingConversation(t, h, result)
			submitSolo(t, h, soloIn("s2", "q2", &conv))
		})
	}
}
