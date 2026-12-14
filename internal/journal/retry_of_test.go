package journal_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func createRetryTurn(t *testing.T, store *journal.Store, runID, sub, retryOf string) string {
	t.Helper()
	var id string
	err := store.Tx(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateEngineTurn(journal.TurnParams{
			RunID: runID, Mode: "review", SubmissionID: sub, SubmissionHash: "h", Input: "in", RetryOf: retryOf,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// dumpAllRows renders every table's rows, so a before and after can be compared.
func dumpAllRows(t *testing.T, conn *sql.DB) string {
	t.Helper()
	rows, err := conn.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	_ = rows.Close()
	var b strings.Builder
	for _, n := range names {
		r, err := conn.Query(`SELECT * FROM ` + n)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := r.Columns()
		fmt.Fprintf(&b, "[%s]\n", n)
		for r.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "%q\n", vals)
		}
		_ = r.Close()
	}
	return b.String()
}

// A turn created with retry_of records it, every read returns it, an ordinary
// turn has none, it cannot change, and creating the turn changes no row of the
// source (v23 delta, section 2).
func TestTurnRetryOfIsRecordedImmutableAndCopiesNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	runID, _, err := store.CreateEngineRun(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	source := createRetryTurn(t, store, runID, "src", "")
	if row, err := store.GetTurn(source); err != nil || row.RetryOf != "" {
		t.Fatalf("ordinary turn retry_of = %q, %v", row.RetryOf, err)
	}
	before := dumpAllRows(t, db.Conn())
	retry := createRetryTurn(t, store, runID, "retry", source)

	row, err := store.GetTurn(retry)
	if err != nil || row.RetryOf != source {
		t.Fatalf("GetTurn retry_of = %q, %v; want %q", row.RetryOf, err, source)
	}
	found, ok, err := store.FindSubmission("retry")
	if err != nil || !ok || found.RetryOf != source {
		t.Fatalf("FindSubmission retry_of = %+v, %v, %v", found, ok, err)
	}
	if got, err := store.GetTurn(source); err != nil || got.RetryOf != "" {
		t.Fatalf("source retry_of = %q, %v", got.RetryOf, err)
	}

	// The source's own rows are untouched: the only difference is the new turn.
	after := dumpAllRows(t, db.Conn())
	for _, line := range strings.Split(before, "\n") {
		if !strings.Contains(after, line+"\n") {
			t.Errorf("a row present before is gone or changed after: %s", line)
		}
	}

	for _, stmt := range []string{
		`UPDATE turns SET retry_of = 'x' WHERE id = ?`,
		`UPDATE turns SET retry_of = NULL WHERE id = ?`,
	} {
		for _, id := range []string{retry, source} {
			if _, err := db.Conn().Exec(stmt, id); err == nil || !strings.Contains(err.Error(), "immutable") {
				t.Fatalf("%s on %s: err = %v", stmt, id, err)
			}
		}
	}
}
