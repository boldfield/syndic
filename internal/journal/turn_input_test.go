package journal_test

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
)

const (
	inputMarker    = "USER-INPUT-MARKER first line\nsecond line"
	proposalMarker = "PROPOSAL-TEXT-MARKER"
	critiqueMarker = "CRITIQUE-TEXT-MARKER"
	answerMarker   = "APPROVED-ANSWER-MARKER"
)

// deliberateFixture journals a deliberate turn the way the engine does (the schema's mode for it is review): the
// proposers' first requests carry the input, then critiques, then an
// integration request (phase author, sender user) carrying everything.
func deliberateFixture(t *testing.T, integrate bool) (*convFixture, string, string) {
	t.Helper()
	f := newConvFixture(t)
	runID, _, err := f.store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	conv := f.createConversation(t, nil)
	var turn string
	err = f.store.Tx(func(tx *journal.Tx) error {
		var e error
		turn, e = tx.CreateTurnWithConversation(runID, "review", nil, conv)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	add := func(phase, sender, content string) {
		t.Helper()
		if _, _, _, err := f.store.AppendMessage(turn, phase, sender, nil, []byte(content), nil); err != nil {
			t.Fatal(err)
		}
	}
	add("proposal", "user", inputMarker)
	add("proposal", "user", inputMarker)
	add("proposal", "engine", proposalMarker+" lookup")
	if integrate {
		add("critique", "user", critiqueMarker+" request "+proposalMarker)
		add("author", "user", proposalMarker+" "+critiqueMarker)
		var cand string
		err = f.store.Tx(func(tx *journal.Tx) error {
			var e error
			cand, e = tx.CreateCandidate(turn, answerMarker, "h")
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Conn().Exec(`UPDATE turns SET candidate_id = ? WHERE id = ?`, cand, turn); err != nil {
			t.Fatal(err)
		}
	}
	err = f.store.Tx(func(tx *journal.Tx) error {
		state := "approved"
		if !integrate {
			state = "incomplete"
		}
		return tx.EndTurn(turn, state, "done")
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, conv, turn
}

func checkTurnInput(t *testing.T, f *convFixture, conv, turn string) {
	t.Helper()
	var hist []journal.HistoryTurn
	err := f.store.Tx(func(tx *journal.Tx) error {
		var e error
		hist, e = tx.ConversationHistory(conv)
		return e
	})
	if err != nil || len(hist) != 1 {
		t.Fatalf("history: %v, %d turns", err, len(hist))
	}
	if hist[0].Input != inputMarker {
		t.Errorf("history input = %q, want the user's input", hist[0].Input)
	}
	for _, m := range []string{proposalMarker, critiqueMarker} {
		if strings.Contains(hist[0].Input, m) || strings.Contains(hist[0].Answer, m) {
			t.Errorf("history carries %s", m)
		}
	}
	convs, _, err := f.store.ListConversations(nil, "", 10)
	if err != nil || len(convs) != 1 {
		t.Fatalf("list: %v", err)
	}
	if convs[0].Preview != "USER-INPUT-MARKER first line" {
		t.Errorf("preview = %q", convs[0].Preview)
	}
	ref, err := f.store.TurnInputRef(turn)
	if err != nil || ref == "" {
		t.Fatalf("TurnInputRef = %q, %v", ref, err)
	}
	var content string
	if err := f.db.Conn().QueryRow(`SELECT content FROM messages WHERE id = ?`, strings.TrimPrefix(ref, "msg:")).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if content != inputMarker {
		t.Errorf("input ref content = %q", content)
	}
}

func TestDeliberateTurnInputIntegrated(t *testing.T) {
	t.Parallel()
	f, conv, turn := deliberateFixture(t, true)
	checkTurnInput(t, f, conv, turn)
	var hist []journal.HistoryTurn
	err := f.store.Tx(func(tx *journal.Tx) error {
		var e error
		hist, e = tx.ConversationHistory(conv)
		return e
	})
	if err != nil || len(hist) != 1 {
		t.Fatalf("history: %v, %d turns", err, len(hist))
	}
	if hist[0].Answer != answerMarker {
		t.Errorf("answer = %q", hist[0].Answer)
	}
}

func TestDeliberateTurnInputEndedInProposal(t *testing.T) {
	t.Parallel()
	f, conv, turn := deliberateFixture(t, false)
	checkTurnInput(t, f, conv, turn)
}

// plainTurnFixture journals a non-deliberate turn: the input, then a later
// author/user revision message that must not be taken for the input.
func plainTurnFixture(t *testing.T, mode, input string) (*convFixture, string, string) {
	t.Helper()
	f := newConvFixture(t)
	runID, _, err := f.store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	conv := f.createConversation(t, nil)
	var turn string
	err = f.store.Tx(func(tx *journal.Tx) error {
		var e error
		turn, e = tx.CreateTurnWithConversation(runID, mode, nil, conv)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	f.addMessage(t, turn, input)
	f.addMessage(t, turn, "revision request")
	if err := f.store.Tx(func(tx *journal.Tx) error { return tx.EndTurn(turn, "approved", "done") }); err != nil {
		t.Fatal(err)
	}
	return f, conv, turn
}

func TestSoloAndReviewTurnInputUnchanged(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"solo", "review"} {
		t.Run(mode, func(t *testing.T) {
			f, conv, turn := plainTurnFixture(t, mode, inputMarker)
			checkTurnInput(t, f, conv, turn)
		})
	}
}

func TestReviewOnlyHistoryHashFixed(t *testing.T) {
	t.Parallel()
	f, conv, _ := plainTurnFixture(t, "review", "review input")
	var hist []journal.HistoryTurn
	err := f.store.Tx(func(tx *journal.Tx) error {
		var e error
		hist, e = tx.ConversationHistory(conv)
		return e
	})
	if err != nil || len(hist) != 1 {
		t.Fatalf("history: %v, %d turns", err, len(hist))
	}
	doc := history.New()
	if err := doc.AddTurn(history.Turn{ID: "t", State: hist[0].State, Label: "reviewed", Input: []byte(hist[0].Input), Answer: []byte(hist[0].Answer)}); err != nil {
		t.Fatal(err)
	}
	// Fixed against the pre-change readers: the history bytes must not move.
	const want = "638a9496b52e3b46254826683ffe6290e28e4cd398d7feb769f6cb035509384d"
	if got := doc.Hash(); got != want {
		t.Errorf("history hash = %s, want %s", got, want)
	}
}
