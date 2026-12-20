package journal_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// TestCanaryPublicMemberRoundTrip records a result with canary_public and one
// without (v27 delta, section 6): the row reads back true or null, and the
// event carries the member only where it was recorded. A false value is
// refused, so a row holds true or null.
func TestCanaryPublicMemberRoundTrip(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildExecCall(t, store)

	yes, no := true, false
	var other string
	err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 1, "call_1", "zzz", journal.ToolClassNone, []byte(`{}`))
		if err != nil {
			return err
		}
		other = c.ID
		if _, err = tx.RecordToolResult(f.call, journal.ToolCallExecuted, []byte("x"), ""); err != nil {
			return err
		}
		_, err = tx.RecordToolResultWith(other, journal.ToolCallAbandoned, nil, "", journal.ToolResultMembers{CanaryPublic: &yes})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	calls, err := store.ToolCallsByTurn(f.turn, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		switch c.ID {
		case f.call:
			if c.Result == nil || c.Result.CanaryPublic != nil {
				t.Errorf("plain result reads back %+v, want the member null", c.Result)
			}
		case other:
			if c.Result == nil || c.Result.CanaryPublic == nil || !*c.Result.CanaryPublic {
				t.Errorf("recorded result reads back %+v, want canary_public true", c.Result)
			}
		}
	}
	err = store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(other, journal.ToolCallAbandoned, nil, "", journal.ToolResultMembers{CanaryPublic: &no})
		return err
	})
	if err == nil {
		t.Fatal("a canary_public of false was recorded")
	}
}

// TestMigration043LeavesEveryEarlierResultNull upgrades a journal at version
// 42 holding a result: the result reads back with the member null and the
// column holds no value (v27 delta, section 6; the migration touches no row).
func TestMigration043LeavesEveryEarlierResultNull(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 42)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	const sum = "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a" // SHA-256 of "{}"
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t1', 'r1', 'review', 'c1')`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, status)
			VALUES ('a1', 't1', 'author', 'author', 1, '2026-01-01T00:00:00Z', 'completed', 'tool_calls')`,
		`INSERT INTO tool_content (sha256, byte_len, body) VALUES ('` + sum + `', 2, X'7b7d')`,
		`INSERT INTO tool_calls (id, attempt_id, turn_id, participant, call_index, provider_call_id, name, class, args_sha256, recorded_at)
			VALUES ('tc1', 'a1', 't1', 'author', 0, 'call_0', 'web_fetch', 'read', '` + sum + `', '2026-01-01T00:00:01Z')`,
		`INSERT INTO tool_results (id, tool_call_id, status, result_sha256, result_byte_len, journal_seq, recorded_at)
			VALUES ('tr1', 'tc1', 'executed', '` + sum + `', 2, 9, '2026-01-01T00:00:02Z')`,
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
	calls, err := journal.NewStore(db).ToolCallsByTurn("t1", "")
	if err != nil || len(calls) != 1 || calls[0].Result == nil || calls[0].Result.CanaryPublic != nil {
		t.Fatalf("old result = %+v, %v; want it read back with canary_public absent", calls, err)
	}
	var filled int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM tool_results WHERE canary_public IS NOT NULL`).Scan(&filled); err != nil || filled != 0 {
		t.Fatalf("filled canary_public = %d, %v", filled, err)
	}
}
