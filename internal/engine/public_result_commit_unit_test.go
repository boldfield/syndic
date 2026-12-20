package engine

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
)

// v27 delta section 3, items 2 and 3, for a fetch: journalWebResult makes its
// additions only once the executed result has committed. When the commit
// fails the result is not recorded and nothing is added.
func TestJournalWebResultAddsOnlyAfterCommit(t *testing.T) {
	for _, failCommit := range []bool{false, true} {
		db, err := journal.Open(t.TempDir() + "/j.db")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		e := &Engine{store: journal.NewStore(db)}
		var callID string
		if err := e.store.Tx(func(tx *journal.Tx) error {
			run, _, err := tx.CreateRun([]byte(`{}`))
			if err != nil {
				return err
			}
			turn, err := tx.CreateTurn(run, "review", nil)
			if err != nil {
				return err
			}
			att, err := tx.BeginAttempt(turn, "author", "author", 1, nil, "")
			if err != nil {
				return err
			}
			c, err := tx.RecordToolCall(att, 0, "p0", tools.NameWebFetch, tools.GroupWeb, []byte(`{"url":"https://a.test/"}`))
			callID = c.ID
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if failCommit {
			// A deferred foreign key is checked, and violated, only at the
			// commit of the transaction that records an executed result.
			for _, q := range []string{
				`CREATE TABLE commit_fail_parent (id INTEGER PRIMARY KEY)`,
				`CREATE TABLE commit_fail_child (ref INTEGER REFERENCES commit_fail_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
				`CREATE TRIGGER commit_fail AFTER INSERT ON tool_results WHEN NEW.status = 'executed'
				 BEGIN INSERT INTO commit_fail_child (ref) VALUES (-1); END`,
			} {
				if _, err := db.Conn().Exec(q); err != nil {
					t.Fatal(err)
				}
			}
		}
		var told []string
		_, err = e.journalWebResult(callID, tools.CallLimit{}, tools.Result{Content: []byte("the page")}, nil, func(content []byte) {
			told = append(told, string(content))
		})
		if failCommit {
			if err == nil || !strings.Contains(err.Error(), "commit transaction") {
				t.Fatalf("err %v, want the commit to fail", err)
			}
			if len(told) != 0 {
				t.Fatalf("told %q of a result whose commit failed", told)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(told) != 1 || told[0] != "the page" {
			t.Fatalf("told %q, want the committed page", told)
		}
	}
}
