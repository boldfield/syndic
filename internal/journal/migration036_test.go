package journal_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// turnsWithoutRetryOf renders every row of turns on all columns but retry_of,
// so a journal before and after migration 036 compares on what it had.
func turnsWithoutRetryOf(t *testing.T, conn *sql.DB) string {
	t.Helper()
	var cols []string
	rows, err := conn.Query(`SELECT name FROM pragma_table_info('turns') WHERE name NOT IN ('retry_of', 'began_selecting', 'selection_candidates', 'sandbox_state', 'opt_out_not_applied') ORDER BY cid`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, `"`+c+`"`)
	}
	_ = rows.Close()
	data, err := conn.Query(`SELECT ` + strings.Join(cols, ", ") + ` FROM turns ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = data.Close() }()
	var b strings.Builder
	b.WriteString(strings.Join(cols, ","))
	for data.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := data.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "\n%#v", vals)
	}
	if err := data.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestMigration036UpgradeLeavesEveryRowAsItWasAndRetryOfEmpty seeds a
// version-35 journal, upgrades it through journal.Open, and checks that every
// existing turn has an empty retry_of, that every other table and row is byte
// for byte as it was, that turns differs only by the added column, and that
// the column is immutable.
func TestMigration036UpgradeLeavesEveryRowAsItWasAndRetryOfEmpty(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 35)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state) VALUES ('t1', 'r1', 'solo', 'c1', 'solo_complete')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t2', 'r1', 'review', 'c1')`,
		`INSERT INTO messages (id, turn_id, sender, recipient_set, phase, sequence, content, content_hash, byte_length)
			VALUES ('m1', 't1', 'user', '[]', 'author', 1, 'first input', 'h1', 11)`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, status, text)
			VALUES ('a1', 't1', 'author', 'author', 1, '2026-01-01T00:00:00Z', 'completed', 'complete', 'first answer')`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	var tables []string
	rows, err := conn.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	_ = rows.Close()
	before := dumpExistingTables(t, conn, tables)
	turnsBefore := turnsWithoutRetryOf(t, conn)
	conversationsBefore := originalConversationRows(t, conn)
	attemptsBefore := tableWithoutCacheColumns(t, conn, "attempts")
	dispatchesBefore := tableWithoutCacheColumns(t, conn, "attempt_dispatches")
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer func() { _ = db.Close() }()
	c := db.Conn()
	after := dumpExistingTables(t, c, tables)
	for _, name := range tables {
		switch name {
		case "schema_version":
			continue // gains the row for this migration
		case "conversations":
			// gains the creation columns from the later migration 038
			if a := originalConversationRows(t, c); conversationsBefore != a {
				t.Errorf("conversations changed beyond the creation columns:\nbefore: %s\nafter:  %s", conversationsBefore, a)
			}
		case "attempts", "attempt_dispatches":
			// gain the cache columns from the later migration 039
			before := map[string]string{"attempts": attemptsBefore, "attempt_dispatches": dispatchesBefore}[name]
			if a := tableWithoutCacheColumns(t, c, name); before != a {
				t.Errorf("table %s changed beyond the cache columns:\nbefore: %s\nafter:  %s", name, before, a)
			}
		case "turns":
			if a := turnsWithoutRetryOf(t, c); turnsBefore != a {
				t.Errorf("turns changed beyond retry_of and the selecting columns:\nbefore: %s\nafter:  %s", turnsBefore, a)
			}
		default:
			if before[name] != after[name] {
				t.Errorf("table %s changed:\nbefore: %s\nafter:  %s", name, before[name], after[name])
			}
		}
	}
	var n int
	if err := c.QueryRow(`SELECT COUNT(*) FROM turns WHERE retry_of IS NOT NULL`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("turns with retry_of = %d, %v; want 0", n, err)
	}
	store := journal.NewStore(db)
	for _, id := range []string{"t1", "t2"} {
		row, err := store.GetTurn(id)
		if err != nil || row.RetryOf != "" {
			t.Fatalf("turn %s retry_of = %+v, %v; want empty", id, row, err)
		}
	}
	if _, err := c.Exec(`UPDATE turns SET retry_of = 't1' WHERE id = 't2'`); err == nil {
		t.Fatal("retry_of of an upgraded turn was updated")
	}
}
