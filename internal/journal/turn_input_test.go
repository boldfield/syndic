package journal_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func createInputTurn(t *testing.T, store *journal.Store, runID, convID, sub, input string) string {
	t.Helper()
	var id string
	err := store.Tx(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateEngineTurn(journal.TurnParams{
			RunID: runID, Mode: "review", SubmissionID: sub, SubmissionHash: "h",
			ConversationID: convID, Input: input,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A turn that ended before any dispatch has no message, and its stored input
// is what the history and the conversation preview carry.
func TestHistoryCarriesStoredInputOfTurnEndedBeforeDispatch(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	runID, _, err := store.CreateEngineRun(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	turnID := createInputTurn(t, store, runID, "", "s1", "never dispatched input")
	row, err := store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Input == nil || *row.Input != "never dispatched input" {
		t.Fatalf("stored input = %v", row.Input)
	}
	err = store.Tx(func(tx *journal.Tx) error { return tx.SetTurnTerminal(turnID, "incomplete") })
	if err != nil {
		t.Fatal(err)
	}
	var hist []journal.HistoryTurn
	err = store.Tx(func(tx *journal.Tx) error {
		var err error
		hist, err = tx.ConversationHistory(row.ConversationID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].Input != "never dispatched input" {
		t.Fatalf("history = %+v", hist)
	}
	convs, _, err := store.ListConversations(nil, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 1 || !strings.HasPrefix(convs[0].Preview, "never dispatched input") {
		t.Fatalf("conversations = %+v", convs)
	}
}

func TestTurnStoredInputCannotBeUpdated(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	runID, _, err := store.CreateEngineRun(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	turnID := createInputTurn(t, store, runID, "", "s1", "original")
	if _, err := db.Conn().Exec(`UPDATE turns SET input = 'changed' WHERE id = ?`, turnID); err == nil ||
		!strings.Contains(err.Error(), "immutable") {
		t.Fatalf("update err = %v", err)
	}
	if _, err := db.Conn().Exec(`UPDATE turns SET input = NULL WHERE id = ?`, turnID); err == nil {
		t.Fatal("clearing the input was allowed")
	}
}

// An upgraded journal's pre-migration turn has no stored input and reads as it
// did: from its first user message.
func TestUpgradedJournalPreMigrationTurnReadsFromMessage(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	runID, _, err := store.CreateEngineRun(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	turnID := createInputTurn(t, store, runID, "", "s1", "")
	row, err := store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Input != nil {
		t.Fatalf("input = %v, want none", *row.Input)
	}
	conn := db.Conn()
	for _, stmt := range []string{
		`INSERT INTO messages (id, turn_id, sender, recipient_set, phase, sequence, content, content_hash, byte_length) VALUES ('m1', '` + turnID + `', 'user', '[]', 'author', 1, 'old input', 'h', 9)`,
		`UPDATE turns SET terminal_state = 'incomplete' WHERE id = '` + turnID + `'`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	var hist []journal.HistoryTurn
	err = store.Tx(func(tx *journal.Tx) error {
		var err error
		hist, err = tx.ConversationHistory(row.ConversationID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].Input != "old input" {
		t.Fatalf("history = %+v", hist)
	}
}
