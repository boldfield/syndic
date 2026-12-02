package journal_test

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// TestRequestRecordEngineToolDefinitionsReadBackCanonically writes the
// definitions the engine really sends, which hold int numbers and []string
// arrays, and checks that after reopening they read back with the same
// canonical JSON, and so the same hash, as what was written.
func TestRequestRecordEngineToolDefinitionsReadBackCanonically(t *testing.T) {
	sent := tools.All()
	path := filepath.Join(t.TempDir(), "j.db")
	ids := writeRequestRecords(t, path, []requestRecordCase{{
		messages: []transport.Message{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}},
		tools:    sent,
	}})
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	_, got, ok, err := journal.NewStore(db).RequestRecord(ids[0])
	if err != nil || !ok {
		t.Fatalf("read back: ok=%v err=%v", ok, err)
	}
	want, err := transport.CanonicalToolsJSON(sent)
	if err != nil {
		t.Fatal(err)
	}
	have, err := transport.CanonicalToolsJSON(got)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(sent) || !bytes.Equal(want, have) {
		t.Errorf("canonical definitions differ after reopen:\nwant %s\nhave %s", want, have)
	}
}

// TestMigration028UpgradeReadsNoRecord builds a version-27 journal holding an
// attempt, upgrades it, and checks the attempt reads as having no record.
func TestMigration028UpgradeReadsNoRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`CREATE TABLE schema_version (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("migrations/0*.sql")
	if err != nil || len(files) < 28 {
		t.Fatalf("migration files = %v, %v", files, err)
	}
	sort.Strings(files)
	for i, f := range files[:27] {
		content, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(string(content)); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
		if _, err := conn.Exec(`INSERT INTO schema_version (version) VALUES (?)`, i+1); err != nil {
			t.Fatal(err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state) VALUES ('t1', 'r1', 'solo', 'c1', 'solo_complete')`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, status, text)
			VALUES ('a1', 't1', 'referee', 'referee', 1, '2026-01-01T00:00:00Z', 'completed', 'complete', 'answer')`,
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
	msgs, defs, ok, err := journal.NewStore(db).RequestRecord("a1")
	if err != nil || ok || msgs != nil || defs != nil {
		t.Errorf("pre-migration attempt: %v %v ok=%v err=%v", msgs, defs, ok, err)
	}
}
