package journal_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// TestMigration041UpgradeLeavesEveryRowAsItWasAndSandboxColumnsEmpty seeds a
// version-40 journal, upgrades it through journal.Open, and checks that every
// existing row is as it was, that turns differs only by the two added
// columns, that both are empty for every existing turn, and that
// conversation_sandbox starts empty.
func TestMigration041UpgradeLeavesEveryRowAsItWasAndSandboxColumnsEmpty(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 40)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state) VALUES ('t1', 'r1', 'solo', 'c1', 'solo_complete')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id, retry_of, began_selecting, selection_candidates) VALUES ('t2', 'r1', 'review', 'c1', 't1', 1, '[{"id":"x"}]')`,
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
	turnsBefore := turnsWithoutSandboxColumns(t, conn)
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
			continue
		case "turns":
			if a := turnsWithoutSandboxColumns(t, c); turnsBefore != a {
				t.Errorf("turns changed beyond the added columns:\nbefore: %s\nafter:  %s", turnsBefore, a)
			}
		default:
			if before[name] != after[name] {
				t.Errorf("table %s changed:\nbefore: %s\nafter:  %s", name, before[name], after[name])
			}
		}
	}
	var n int
	if err := c.QueryRow(`SELECT COUNT(*) FROM turns WHERE sandbox_state IS NOT NULL OR opt_out_not_applied IS NOT NULL`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("turns with a sandbox column set = %d, %v; want 0", n, err)
	}
	if got := sandboxRows(t, c); got != 0 {
		t.Fatalf("conversation_sandbox rows = %d; want 0", got)
	}
	store := journal.NewStore(db)
	for _, id := range []string{"t1", "t2"} {
		row, err := store.GetTurn(id)
		if err != nil || row.SandboxState != "" || row.OptOutNotApplied {
			t.Fatalf("turn %s = %+v, %v; want an empty state", id, row, err)
		}
		if _, err := c.Exec(`UPDATE turns SET sandbox_state = 'required' WHERE id = ?`, id); err == nil || !strings.Contains(err.Error(), "immutable") {
			t.Fatalf("sandbox_state of an upgraded turn was updated: %v", err)
		}
	}
	// Reading a turn writes nothing.
	if _, err := store.GetTurn("t1"); err != nil {
		t.Fatal(err)
	}
	if err := c.QueryRow(`SELECT COUNT(*) FROM turns WHERE sandbox_state IS NOT NULL`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("after a read, turns with a state = %d, %v; want 0", n, err)
	}
}

// turnsWithoutSandboxColumns renders every row of turns on every column but
// the two migration 041 added, so the upgrade is compared on all that existed.
func turnsWithoutSandboxColumns(t *testing.T, conn *sql.DB) string {
	t.Helper()
	var cols []string
	rows, err := conn.Query(`SELECT name FROM pragma_table_info('turns') WHERE name NOT IN ('sandbox_state', 'opt_out_not_applied') ORDER BY cid`)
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

// TestStoreCreateTurnRecordsRequiredSandboxState checks that a turn made
// through the public Store.CreateTurn path records required and false, so no
// turn created after the migration has an empty state column.
func TestStoreCreateTurnRecordsRequiredSandboxState(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	runID, _, err := store.CreateRun([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	turnID, err := store.CreateTurn(runID, "solo", nil)
	if err != nil {
		t.Fatal(err)
	}
	row, err := store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	if row.SandboxState != journal.TurnSandboxRequired || row.OptOutNotApplied {
		t.Fatalf("turn = state %q, opt_out_not_applied %v; want required, false", row.SandboxState, row.OptOutNotApplied)
	}
}
