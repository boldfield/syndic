package journal_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
)

func i64(n int64) *int64 { return &n }

func newDispatchAttempt(t *testing.T, store *journal.Store, turnID string) string {
	t.Helper()
	id, err := store.BeginAttemptWith(journal.AttemptParams{TurnID: turnID, Participant: "author", Phase: "author", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSettleDispatchOnceAndOnlyRaises(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	_, turnID, err := createTestRunAndTurn(t, db, store)
	if err != nil {
		t.Fatal(err)
	}
	id := newDispatchAttempt(t, store, turnID)
	err = store.Tx(func(tx *journal.Tx) error {
		if err := tx.RecordSendReservation(id, 0, 500, 3, 4); err != nil {
			return err
		}
		if err := tx.RecordSendResult(id, 0, journal.SendResult{FailureClass: "throttled", ServerWaitMs: i64(2000)}); err != nil {
			return err
		}
		if ch, err := tx.SettleDispatch(id, 0, 120, i64(100), i64(20)); err != nil || !ch {
			t.Fatalf("first settle = %v, %v", ch, err)
		}
		if ch, err := tx.SettleDispatch(id, 0, 120, i64(100), i64(20)); err != nil || ch {
			t.Fatalf("same settle = %v, %v", ch, err)
		}
		if ch, err := tx.SettleDispatch(id, 0, 50, nil, nil); err != nil || ch {
			t.Fatalf("lower settle = %v, %v", ch, err)
		}
		d, ok, err := tx.GetDispatch(id, 0)
		if err != nil || !ok {
			t.Fatalf("get = %v, %v", ok, err)
		}
		if *d.Settlement != 120 || *d.ReservedTokens != 500 || *d.HealthGenerationMember != 3 || *d.HealthGenerationEndpoint != 4 ||
			d.FailureClass != "throttled" || *d.ServerWaitMs != 2000 || d.ServerWaitUnbounded || d.SettledAt == nil {
			t.Fatalf("row = %+v", d)
		}
		if ch, err := tx.SettleDispatch(id, 0, 300, i64(250), i64(50)); err != nil || !ch {
			t.Fatalf("raise = %v, %v", ch, err)
		}
		d, _, _ = tx.GetDispatch(id, 0)
		if *d.Settlement != 300 || *d.UsagePrompt != 250 {
			t.Fatalf("row after raise = %+v", d)
		}
		if err := tx.RecordSendResult(id, 0, journal.SendResult{FailureClass: "throttled", ServerWaitUnbounded: true}); err != nil {
			return err
		}
		d, _, _ = tx.GetDispatch(id, 0)
		if d.ServerWaitMs != nil || !d.ServerWaitUnbounded {
			t.Fatalf("unbounded row = %+v", d)
		}
		if _, err := tx.SettleDispatch(id, 7, 1, nil, nil); err == nil {
			t.Fatal("settling a missing dispatch succeeded")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWaitingStateAndStartListings(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	_, turnID, err := createTestRunAndTurn(t, db, store)
	if err != nil {
		t.Fatal(err)
	}
	a := newDispatchAttempt(t, store, turnID)
	b := newDispatchAttempt(t, store, turnID)
	nb := time.Now().UTC().Add(time.Minute).Truncate(time.Millisecond)
	err = store.Tx(func(tx *journal.Tx) error {
		if err := tx.MarkAttemptInFlight(a); err == nil {
			t.Fatal("in-flight attempt moved to in flight")
		}
		if err := tx.MarkAttemptWaiting(a, nb); err != nil {
			return err
		}
		w, _ := tx.WaitingAttempts()
		f, _ := tx.InFlightAttempts()
		if len(w) != 1 || w[0] != a || len(f) != 1 || f[0] != b {
			t.Fatalf("waiting %v in flight %v", w, f)
		}
		got, ok, err := tx.AttemptNotBefore(a)
		if err != nil || !ok || !got.Equal(nb) {
			t.Fatalf("not_before = %v %v %v", got, ok, err)
		}
		if err := tx.MarkAttemptInFlight(a); err != nil {
			return err
		}
		if _, ok, _ := tx.AttemptNotBefore(a); ok {
			t.Fatal("not_before kept")
		}
		f, _ = tx.InFlightAttempts()
		if len(f) != 2 {
			t.Fatalf("in flight %v", f)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestMigration030UpgradeKeepsOldRows opens a journal written at schema 29
// with an unfinished attempt and a dispatch row; they read as in flight and
// the new columns are absent.
func TestMigration030UpgradeKeepsOldRows(t *testing.T) {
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
	if err != nil || len(files) < 30 {
		t.Fatalf("migration files = %v, %v", files, err)
	}
	sort.Strings(files)
	for i, f := range files[:29] {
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
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t1', 'r1', 'review', 'c1')`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state)
			VALUES ('a1', 't1', 'author', 'author', 1, '2026-01-01T00:00:00Z', 'pending')`,
		`INSERT INTO attempt_dispatches (attempt_id, dispatch_index, dispatched_at) VALUES ('a1', 0, '2026-01-01T00:00:00Z')`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := journal.OpenUnsynced(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	err = store.Tx(func(tx *journal.Tx) error {
		f, err := tx.InFlightAttempts()
		if err != nil || len(f) != 1 || f[0] != "a1" {
			t.Fatalf("in flight = %v, %v", f, err)
		}
		d, ok, err := tx.GetDispatch("a1", 0)
		if err != nil || !ok || d.FailureClass != "" || d.Settlement != nil || d.ReservedTokens != nil || d.ServerWaitUnbounded {
			t.Fatalf("dispatch = %+v, %v, %v", d, ok, err)
		}
		if err := tx.MarkAttemptWaiting("a1", time.Now().Add(time.Second)); err != nil {
			return err
		}
		if _, err := tx.SettleDispatch("a1", 0, 10, nil, nil); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
