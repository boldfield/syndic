package journal_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
)

// historyHash is the hash of the history document built from a conversation's
// turns, the way the engine builds the one a turn's context_hash names.
func historyHash(t *testing.T, turns []journal.HistoryTurn) (string, string) {
	t.Helper()
	doc := history.New()
	for _, h := range turns {
		if err := doc.AddTurn(history.Turn{ID: h.ID, State: h.State, Label: "reviewed", Input: []byte(h.Input), Answer: []byte(h.Answer)}); err != nil {
			t.Fatal(err)
		}
	}
	return doc.Hash(), string(doc.Bytes())
}

// TestMigration027UpgradeKeepsHistoryDocument seeds a version-26 journal with
// dispatched turns, which have no stored input, upgrades it through
// journal.Open, and checks that the history document and its hash are the
// same before and after, and that the column is immutable.
func TestMigration027UpgradeKeepsHistoryDocument(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`CREATE TABLE schema_version (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("migrations/0*.sql")
	if err != nil || len(files) < 27 {
		t.Fatalf("migration files = %v, %v", files, err)
	}
	sort.Strings(files)
	for i, f := range files[:26] {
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
		`INSERT INTO messages (id, turn_id, sender, recipient_set, phase, sequence, content, content_hash, byte_length)
			VALUES ('m1', 't1', 'user', '[]', 'author', 1, 'first input', 'h1', 11)`,
		`INSERT INTO messages (id, turn_id, sender, recipient_set, phase, sequence, content, content_hash, byte_length)
			VALUES ('m2', 't1', 'user', '[]', 'author', 2, 'revision request', 'h2', 16)`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, status, text)
			VALUES ('a1', 't1', 'author', 'author', 1, '2026-01-01T00:00:00Z', 'completed', 'complete', 'first answer')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id, terminal_state) VALUES ('t2', 'r1', 'solo', 'c1', 'solo_complete')`,
		`INSERT INTO messages (id, turn_id, sender, recipient_set, phase, sequence, content, content_hash, byte_length)
			VALUES ('m3', 't2', 'user', '[]', 'author', 1, 'second input', 'h3', 12)`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, status, text)
			VALUES ('a2', 't2', 'author', 'author', 1, '2026-01-01T00:00:01Z', 'completed', 'complete', 'second answer')`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	// What the readers before the migration produced for this journal.
	wantHash, wantDoc := historyHash(t, []journal.HistoryTurn{
		{ID: "t1", State: "solo_complete", Input: "first input", Answer: "first answer"},
		{ID: "t2", State: "solo_complete", Input: "second input", Answer: "second answer"},
	})

	db, err := journal.OpenUnsynced(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	var hist []journal.HistoryTurn
	err = store.Tx(func(tx *journal.Tx) error {
		var err error
		hist, err = tx.ConversationHistory("c1")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	gotHash, gotDoc := historyHash(t, hist)
	if gotHash != wantHash || gotDoc != wantDoc {
		t.Fatalf("history after the upgrade:\n%s\nhash %s, want\n%s\nhash %s", gotDoc, gotHash, wantDoc, wantHash)
	}
	convs, _, err := store.ListConversations(nil, "", 10)
	if err != nil || len(convs) != 1 || convs[0].Preview != "first input" {
		t.Fatalf("conversations = %+v, %v", convs, err)
	}
	for _, id := range []string{"t1", "t2"} {
		row, err := store.GetTurn(id)
		if err != nil || row.Input != nil {
			t.Fatalf("turn %s input = %v, %v; want none", id, row, err)
		}
	}
	if _, err := db.Conn().Exec(`UPDATE turns SET input = 'x' WHERE id = 't1'`); err == nil {
		t.Fatal("input of an upgraded turn was updated")
	}
}
