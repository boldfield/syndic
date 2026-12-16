package engine

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
)

// notSelectedFixture opens a journal with one conversation.
func notSelectedFixture(t *testing.T) (*journal.Store, string, string) {
	t.Helper()
	db, err := journal.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := journal.NewStore(db)
	run, _, err := store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	conv, err := store.CreateConversation(nil)
	if err != nil {
		t.Fatal(err)
	}
	return store, run, conv
}

// endSelecting creates a turn that ends while selecting, as the journal holds
// it after a cancel, an engine stop or a restart.
func endSelecting(t *testing.T, store *journal.Store, run, conv, submission, input, state, reason string) string {
	t.Helper()
	var id string
	err := store.Tx(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateSelectingTurn(journal.SelectingTurnParams{
			RunID:          run,
			ConversationID: conv,
			SubmissionID:   submission,
			SubmissionHash: "hash-" + submission,
			Input:          input,
			Candidates:     json.RawMessage(`[{"preset":"review","admissible":true}]`),
			TurnDeadline:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			TurnDeadlineMS: 60000,
			BudgetJSON:     json.RawMessage(`{"projected":10,"worst_case_projected":10,"reserved":0,"charged":0,"limit":50,"exhausted":false}`),
		})
		if err != nil {
			return err
		}
		return tx.EndTurn(id, state, reason)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func renderFor(t *testing.T, store *journal.Store, conv string) *history.Document {
	t.Helper()
	var doc *history.Document
	err := store.Tx(func(tx *journal.Tx) error {
		var err error
		doc, _, err = renderHistory(tx, conv, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// A turn that ended while selecting, by a cancel, an engine stop and a
// restart, renders a v4 document that carries its input, the missing-answer
// line and the label `not selected`, and that parses and validates.
func TestHistoryTurnEndedWhileSelectingIsNotSelectedV4(t *testing.T) {
	for _, tc := range []struct{ name, state, reason string }{
		{"cancel", "cancelled", "cancelled"},
		{"engine stop", "incomplete", "engine_stop"},
		{"restart", "incomplete", "engine_restart"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, run, conv := notSelectedFixture(t)
			id := endSelecting(t, store, run, conv, "s1", "what is the weather", tc.state, tc.reason)
			doc := renderFor(t, store, conv)
			got := string(doc.Bytes())
			if !strings.HasPrefix(got, "syndic-history/v4\n") {
				t.Fatalf("document is not v4: %q", got)
			}
			for _, want := range []string{
				"turn " + itoa(len(id)) + "\n" + id + "\n",
				"input 19\nwhat is the weather\n",
				"no approved answer (" + tc.state + ")",
				"label 12\nnot selected\n",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("document lacks %q:\n%s", want, got)
				}
			}
			parsed, err := history.Parse(doc.Bytes())
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if parsed.Hash() != doc.Hash() {
				t.Errorf("reparsed hash differs")
			}
		})
	}
}

// A conversation with no such turn renders v3, as before.
func TestHistoryWithoutSelectingTurnStaysV3(t *testing.T) {
	store, run, conv := notSelectedFixture(t)
	var id string
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateTurnWithConversation(run, "review", nil, conv)
		if err != nil {
			return err
		}
		return tx.EndTurn(id, "cancelled", "cancelled")
	}); err != nil {
		t.Fatal(err)
	}
	doc := renderFor(t, store, conv)
	want := history.NewV3()
	if err := want.AddTurn(history.Turn{ID: id, State: "cancelled", Label: "reviewed"}); err != nil {
		t.Fatal(err)
	}
	if string(doc.Bytes()) != string(want.Bytes()) || doc.Hash() != want.Hash() {
		t.Fatalf("document differs:\n%s\nwant\n%s", doc.Bytes(), want.Bytes())
	}
	if !strings.HasPrefix(string(doc.Bytes()), "syndic-history/v3\n") {
		t.Fatalf("not v3: %q", doc.Bytes())
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
