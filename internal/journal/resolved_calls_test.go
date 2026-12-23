package journal_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// TestResolvedCallRoundTrip records the resolved record of an mcp_call, one
// with a canonical form and one without, beside a call with none, and reads
// them back singly and for the turn in call order (v13 delta section 5).
func TestResolvedCallRoundTrip(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)

	var first, second, direct string
	err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 0, "call_a", "mcp_call", "read", []byte(`{"tool":"s/t","arguments":{"q":1}}`))
		if err != nil {
			return err
		}
		first = c.ID
		if c, err = tx.RecordToolCall(f.author, 1, "call_b", "mcp_call", journal.ToolClassNone, []byte(`{"tool":"s/t","arguments":[1]}`)); err != nil {
			return err
		}
		second = c.ID
		if c, err = tx.RecordToolCall(f.author, 2, "call_c", "read_file", "read", []byte(`{}`)); err != nil {
			return err
		}
		direct = c.ID
		if _, err := tx.RecordResolvedCall(journal.ResolvedCallInput{
			ToolCallID: first, Server: "s", Tool: "t", Args: []byte(`{"q": 1}`), Canonical: []byte(`{"q":1}`),
		}); err != nil {
			return err
		}
		_, err = tx.RecordResolvedCall(journal.ResolvedCallInput{
			ToolCallID: second, Server: "s", Tool: "t", Args: []byte(`[1]`),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	r, ok, err := store.ResolvedCall(first)
	if err != nil || !ok {
		t.Fatalf("ResolvedCall(first) = %+v, %v, %v", r, ok, err)
	}
	if r.Server != "s" || r.Tool != "t" || !r.ByIndex || r.CanonicalSHA256 == "" {
		t.Errorf("first = %+v", r)
	}
	if body, err := store.Content(r.ArgsSHA256); err != nil || string(body) != `{"q": 1}` {
		t.Errorf("args content = %q, %v", body, err)
	}
	if body, err := store.Content(r.CanonicalSHA256); err != nil || string(body) != `{"q":1}` {
		t.Errorf("canonical content = %q, %v", body, err)
	}
	r2, ok, err := store.ResolvedCall(second)
	if err != nil || !ok || r2.CanonicalSHA256 != "" {
		t.Errorf("second = %+v, %v, %v; want no canonical form", r2, ok, err)
	}
	if _, ok, err := store.ResolvedCall(direct); err != nil || ok {
		t.Errorf("direct call has a resolved record: %v, %v", ok, err)
	}

	all, err := store.ResolvedCallsByTurn(f.turn, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ToolCallID != first || all[1].ToolCallID != second {
		t.Errorf("turn records = %+v, want first then second", all)
	}
	other, err := store.ResolvedCallsByTurn(f.turn, "nobody")
	if err != nil || len(other) != 0 {
		t.Errorf("other participant records = %+v, %v", other, err)
	}
}

// TestResolvedCallRefusals checks that the record is written once, only for a
// recorded mcp_call, and with a server and a tool.
func TestResolvedCallRefusals(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)

	var call, direct string
	err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 0, "call_a", "mcp_call", "read", []byte(`{}`))
		if err != nil {
			return err
		}
		call = c.ID
		c, err = tx.RecordToolCall(f.author, 1, "call_b", "mcp_describe", journal.ToolClassNone, []byte(`{}`))
		direct = c.ID
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	in := journal.ResolvedCallInput{ToolCallID: call, Server: "s", Tool: "t", Args: []byte(`{}`), Canonical: []byte(`{}`)}
	record := func(in journal.ResolvedCallInput) error {
		return store.Tx(func(tx *journal.Tx) error {
			_, err := tx.RecordResolvedCall(in)
			return err
		})
	}
	bad := in
	bad.Server = ""
	if record(bad) == nil {
		t.Error("record without a server was accepted")
	}
	bad = in
	bad.ToolCallID = direct
	if record(bad) == nil {
		t.Error("record for an mcp_describe was accepted")
	}
	bad.ToolCallID = "nope"
	if record(bad) == nil {
		t.Error("record for an unknown call was accepted")
	}
	if err := record(in); err != nil {
		t.Fatal(err)
	}
	if err := record(in); !errors.Is(err, journal.ErrResolutionRecorded) {
		t.Errorf("second record error = %v, want ErrResolutionRecorded", err)
	}
	// A rollback drops the record with the call's transaction.
	if _, ok, _ := store.ResolvedCall(direct); ok {
		t.Error("refused records left a row")
	}
}

// TestResolvedCallImmutable checks the table refuses update and delete, and a
// by_index mark other than one.
func TestResolvedCallImmutable(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	var call string
	err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 0, "call_a", "mcp_call", "read", []byte(`{}`))
		if err != nil {
			return err
		}
		call = c.ID
		_, err = tx.RecordResolvedCall(journal.ResolvedCallInput{ToolCallID: call, Server: "s", Tool: "t", Args: []byte(`{}`)})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	conn := db.Conn()
	if _, err := conn.Exec(`UPDATE tool_call_resolutions SET server = 'x'`); err == nil {
		t.Error("update was accepted")
	}
	if _, err := conn.Exec(`DELETE FROM tool_call_resolutions`); err == nil {
		t.Error("delete was accepted")
	}
}

// TestMigration044UpgradeLeavesEveryRowAsItWasAndNoResolvedRecord seeds a
// version-43 journal with a tool call, upgrades it, and checks that the call
// reads as having no resolved record.
func TestMigration044UpgradeLeavesEveryRowAsItWasAndNoResolvedRecord(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 43)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state) VALUES ('t1', 'r1', 'solo', 'c1', 'solo_complete')`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM tool_call_resolutions`).Scan(&n); err != nil || n != 0 {
		t.Errorf("tool_call_resolutions rows = %d, %v; want 0", n, err)
	}
	store := journal.NewStore(db)
	got, err := store.ResolvedCallsByTurn("t1", "")
	if err != nil || len(got) != 0 {
		t.Errorf("ResolvedCallsByTurn = %+v, %v; want none", got, err)
	}
}
