package journal_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
)

func canaryTurn(t *testing.T, store *journal.Store) string {
	t.Helper()
	runID, _, err := store.CreateRun([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	turnID, err := store.CreateTurn(runID, "solo", nil)
	if err != nil {
		t.Fatal(err)
	}
	return turnID
}

func TestAnswerCanaryWriteAndReadRoundTrip(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	turnID := canaryTurn(t, store)
	if _, err := store.AnswerCanary(turnID); !errors.Is(err, journal.ErrNoAnswerCanary) {
		t.Fatalf("before the write: %v, want no row", err)
	}
	want := journal.AnswerCanary{
		Runs:  []journal.AnswerRun{{Offset: 3, Length: 20}, {Offset: 40, Length: 16}},
		Found: [][]byte{[]byte("alpha"), {0x00, 0xff, 0x10}},
	}
	err := store.Tx(func(tx *journal.Tx) error {
		return tx.WriteAnswerCanary(turnID, want, time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.AnswerCanary(turnID)
	if err != nil || len(got.Runs) != 2 || got.Runs[0] != want.Runs[0] || got.Runs[1] != want.Runs[1] || len(got.Found) != 2 || string(got.Found[1]) != string(want.Found[1]) {
		t.Fatalf("read back %+v, %v", got, err)
	}
	// One row for a turn.
	err = store.Tx(func(tx *journal.Tx) error {
		return tx.WriteAnswerCanary(turnID, journal.AnswerCanary{}, time.Now())
	})
	if err == nil {
		t.Fatal("a second row for the turn was written")
	}
}

func TestAnswerCanaryEmptyRowStoresEmptyArrays(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	turnID := canaryTurn(t, store)
	if err := store.Tx(func(tx *journal.Tx) error {
		return tx.WriteAnswerCanary(turnID, journal.AnswerCanary{}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	var runs, found string
	if err := db.Conn().QueryRow(`SELECT runs, found FROM answer_canary WHERE turn_id = ?`, turnID).Scan(&runs, &found); err != nil || runs != "[]" || found != "[]" {
		t.Fatalf("runs %q found %q, %v; want [] and []", runs, found, err)
	}
	got, err := store.AnswerCanary(turnID)
	if err != nil || len(got.Runs) != 0 || len(got.Found) != 0 {
		t.Fatalf("read back %+v, %v", got, err)
	}
}

func TestAnswerCanaryRowIsNeverUpdatedOrDeleted(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	turnID := canaryTurn(t, store)
	if err := store.Tx(func(tx *journal.Tx) error {
		return tx.WriteAnswerCanary(turnID, journal.AnswerCanary{}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Conn().Exec(`UPDATE answer_canary SET runs = '[[0,1]]' WHERE turn_id = ?`, turnID); err == nil {
		t.Fatal("UPDATE was allowed")
	}
	if _, err := db.Conn().Exec(`DELETE FROM answer_canary WHERE turn_id = ?`, turnID); err == nil {
		t.Fatal("DELETE was allowed")
	}
	if got, err := store.AnswerCanary(turnID); err != nil || len(got.Runs) != 0 {
		t.Fatalf("row after refused changes: %+v, %v", got, err)
	}
}

// A row that cannot be read is told apart from no row and from a good row.
func TestAnswerCanaryUnreadableRowsAreToldApart(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, runs, found string }{
		{"malformed runs", `[[0,1]`, `[]`},
		{"runs not an array", `{}`, `[]`},
		{"null runs", `null`, `[]`},
		{"pair of three", `[[0,1,2]]`, `[]`},
		{"pair of one", `[[0]]`, `[]`},
		{"negative offset", `[[-1,5]]`, `[]`},
		{"fraction", `[[0,1.5]]`, `[]`},
		{"exponent", `[[0,1e1]]`, `[]`},
		{"string number", `[["0",5]]`, `[]`},
		{"descending", `[[10,5],[0,5]]`, `[]`},
		{"overlapping", `[[0,10],[5,10]]`, `[]`},
		{"malformed found", `[]`, `["a"`},
		{"found not base64", `[]`, `["!!!"]`},
		{"found not strings", `[]`, `[1]`},
		{"null found element", `[]`, `[null]`},
		{"null found", `[]`, `null`},
	}
	for _, c := range cases {
		db, cleanup := openTestDB(t)
		store := journal.NewStore(db)
		turnID := canaryTurn(t, store)
		// The triggers refuse a change, not an insert, so a row the engine
		// would never write can be placed to see how it reads.
		if _, err := db.Conn().Exec(`INSERT INTO answer_canary (turn_id, runs, found, recorded_at) VALUES (?, ?, ?, 'x')`, turnID, c.runs, c.found); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if _, err := store.AnswerCanary(turnID); !errors.Is(err, journal.ErrAnswerCanaryUnreadable) || errors.Is(err, journal.ErrNoAnswerCanary) {
			t.Errorf("%s: %v, want unreadable", c.name, err)
		}
		cleanup()
	}
	// Runs that touch end to end are readable.
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	turnID := canaryTurn(t, store)
	if _, err := db.Conn().Exec(`INSERT INTO answer_canary (turn_id, runs, found, recorded_at) VALUES (?, '[[0,5],[5,5]]', '["YQ=="]', 'x')`, turnID); err != nil {
		t.Fatal(err)
	}
	if got, err := store.AnswerCanary(turnID); err != nil || len(got.Runs) != 2 || string(got.Found[0]) != "a" {
		t.Fatalf("readable row: %+v, %v", got, err)
	}
}

// v27 acceptance line 15, at the journal: a journal upgraded from before the
// table leaves every row as it was, the table is empty, and a turn that was
// terminal before has no row.
func TestAnswerCanaryMigrationLeavesEveryRowAndTheTableEmpty(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 41)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state, terminal_reason, file_tainted) VALUES ('t1', 'r1', 'solo', 'c1', 'solo_complete', 'solo_ok', 1)`,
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
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM answer_canary`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("answer_canary rows = %d, %v; want 0", n, err)
	}
	after := dumpExistingTables(t, db.Conn(), tables)
	for _, name := range tables {
		if name != "schema_version" && before[name] != after[name] {
			t.Errorf("table %s changed:\nbefore: %s\nafter:  %s", name, before[name], after[name])
		}
	}
	if _, err := journal.NewStore(db).AnswerCanary("t1"); !errors.Is(err, journal.ErrNoAnswerCanary) {
		t.Fatalf("turn from before the table: %v, want no row", err)
	}
}

// AnswerCanaries reads several turns with one query: a turn with no row and a
// turn whose row cannot be read are absent, and the number of turns is not
// bounded by the database's variable limit.
func TestAnswerCanariesReadsSeveralTurnsAtOnce(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	withRow, bad, none := canaryTurn(t, store), canaryTurn(t, store), canaryTurn(t, store)
	err := store.Tx(func(tx *journal.Tx) error {
		if err := tx.WriteAnswerCanary(withRow, journal.AnswerCanary{Runs: []journal.AnswerRun{{Offset: 1, Length: 20}}, Found: [][]byte{[]byte("f")}}, time.Now()); err != nil {
			return err
		}
		return tx.WriteAnswerCanary(bad, journal.AnswerCanary{}, time.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Conn().Exec(`DROP TRIGGER answer_canary_update_prevented`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Conn().Exec(`UPDATE answer_canary SET runs = '{' WHERE turn_id = ?`, bad); err != nil {
		t.Fatal(err)
	}
	ids := []string{withRow, bad, none}
	for i := 0; i < 5000; i++ {
		ids = append(ids, "no-such-turn")
	}
	var got map[string]journal.AnswerCanary
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		got, err = tx.AnswerCanaries(ids)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[withRow].Runs) != 1 || got[withRow].Runs[0] != (journal.AnswerRun{Offset: 1, Length: 20}) || string(got[withRow].Found[0]) != "f" {
		t.Fatalf("rows = %+v, want only the readable one", got)
	}
}
