package journal_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func createStoredInputTurn(t *testing.T, store *journal.Store, runID, sub, input string) string {
	t.Helper()
	var id string
	err := store.Tx(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateEngineTurn(journal.TurnParams{
			RunID: runID, Mode: "review", SubmissionID: sub, SubmissionHash: "h", Input: input,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A turn's input is stored when it is created, including the empty input, and
// cannot be changed or cleared afterwards.
func TestStoredTurnInputIsKeptAndImmutable(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	runID, _, err := store.CreateEngineRun(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	for sub, want := range map[string]string{"s1": "never dispatched input", "s2": ""} {
		id := createStoredInputTurn(t, store, runID, sub, want)
		row, err := store.GetTurn(id)
		if err != nil {
			t.Fatal(err)
		}
		if row.Input == nil || *row.Input != want {
			t.Fatalf("stored input = %v, want %q", row.Input, want)
		}
		for _, stmt := range []string{
			`UPDATE turns SET input = 'changed' WHERE id = ?`,
			`UPDATE turns SET input = NULL WHERE id = ?`,
		} {
			if _, err := db.Conn().Exec(stmt, id); err == nil || !strings.Contains(err.Error(), "immutable") {
				t.Fatalf("%s: err = %v", stmt, err)
			}
		}
	}
}

// A turn that ended before any dispatch has no message, and its stored input
// is what history and the conversation preview carry.
func TestHistoryCarriesStoredInputOfTurnEndedBeforeDispatch(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	runID, _, err := store.CreateEngineRun(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	id := createStoredInputTurn(t, store, runID, "s1", "never dispatched input")
	row, err := store.GetTurn(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Tx(func(tx *journal.Tx) error { return tx.SetTurnTerminal(id, "incomplete") }); err != nil {
		t.Fatal(err)
	}
	var hist []journal.HistoryTurn
	err = store.Tx(func(tx *journal.Tx) error {
		var err error
		hist, err = tx.ConversationHistory(row.ConversationID)
		return err
	})
	if err != nil || len(hist) != 1 || hist[0].Input != "never dispatched input" {
		t.Fatalf("history = %+v, %v", hist, err)
	}
	convs, _, err := store.ListConversations(nil, "", 10)
	if err != nil || len(convs) != 1 || !strings.HasPrefix(convs[0].Preview, "never dispatched input") {
		t.Fatalf("conversations = %+v, %v", convs, err)
	}
}
