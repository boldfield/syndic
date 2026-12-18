package journal_test

import (
	"encoding/json"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// v27 deliverable 4: the line's executed web calls come back with their
// arguments and their run, by any role; a refused, failed or abandoned call,
// a call of another tool, and a call of another conversation do not.
func TestExecutedWebCallsOfLine(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	manifest := json.RawMessage(`{"roster":{"tools":{"web":{"search":{"host":"search.test"}}}}}`)
	var conv, other string
	err := store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(manifest)
		if err != nil {
			return err
		}
		bare, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turn, err := tx.CreateTurn(run, "review", nil)
		if err != nil {
			return err
		}
		t2, err := tx.CreateTurnWithConversation(bare, "review", nil, "")
		if err != nil {
			return err
		}
		row, err := tx.GetTurn(turn)
		if err != nil {
			return err
		}
		conv = row.ConversationID
		row, err = tx.GetTurn(t2)
		if err != nil {
			return err
		}
		other = row.ConversationID
		author, err := tx.BeginAttempt(turn, "author", "author", 1, nil, "")
		if err != nil {
			return err
		}
		reviewer, err := tx.BeginAttempt(turn, "r1", "review", 1, nil, "")
		if err != nil {
			return err
		}
		stranger, err := tx.BeginAttempt(t2, "author", "author", 1, nil, "")
		if err != nil {
			return err
		}
		record := func(attempt string, idx int, name, args, status, code string) error {
			c, err := tx.RecordToolCall(attempt, idx, "p"+args, name, "web", []byte(args))
			if err != nil {
				return err
			}
			body := []byte("result")
			if status == journal.ToolCallAbandoned {
				body = nil
			}
			_, err = tx.RecordToolResultWith(c.ID, status, body, code, journal.ToolResultMembers{})
			return err
		}
		for _, c := range []struct {
			attempt      string
			idx          int
			name, args   string
			status, code string
		}{
			{author, 0, "web_fetch", `{"url":"https://a.test/ok"}`, journal.ToolCallExecuted, ""},
			{author, 1, "web_fetch", `{"url":"https://a.test/refused"}`, journal.ToolCallError, "refused"},
			{author, 2, "web_fetch", `{"url":"https://a.test/failed"}`, journal.ToolCallError, "fetch_error"},
			{author, 3, "web_fetch", `{"url":"https://a.test/abandoned"}`, journal.ToolCallAbandoned, ""},
			{author, 4, "read_file", `{"path":"x"}`, journal.ToolCallExecuted, ""},
			{reviewer, 0, "web_search", `{"query":"by a reviewer"}`, journal.ToolCallExecuted, ""},
			{stranger, 0, "web_fetch", `{"url":"https://a.test/elsewhere"}`, journal.ToolCallExecuted, ""},
		} {
			if err := record(c.attempt, c.idx, c.name, c.args, c.status, c.code); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	read := func(c string) (got []journal.LineWebCall) {
		if err := store.Tx(func(tx *journal.Tx) (err error) {
			got, err = tx.ExecutedWebCallsOfLine(c)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := read(conv)
	if len(got) != 2 || got[0].Name != "web_fetch" || string(got[0].Args) != `{"url":"https://a.test/ok"}` ||
		got[1].Name != "web_search" || string(got[1].Args) != `{"query":"by a reviewer"}` {
		t.Fatalf("line calls = %+v", got)
	}
	if got[0].RunManifest != string(manifest) || got[0].RunID == "" || got[0].RunID != got[1].RunID {
		t.Errorf("run of the calls = %q %q", got[0].RunID, got[0].RunManifest)
	}
	if o := read(other); len(o) != 1 || string(o[0].Args) != `{"url":"https://a.test/elsewhere"}` || o[0].RunManifest != "{}" {
		t.Fatalf("other conversation calls = %+v", o)
	}
}
