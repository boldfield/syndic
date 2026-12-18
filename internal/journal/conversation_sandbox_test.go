package journal_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func mustSetSandbox(t *testing.T, store *journal.Store, id string, optOut bool) journal.ConversationSandboxChange {
	t.Helper()
	c, err := store.ChangeConversationSandbox(id, optOut)
	if err != nil {
		t.Fatalf("change sandbox: %v", err)
	}
	return c
}

func sandboxRows(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM conversation_sandbox`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestConversationSandboxReadAndChange(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)

	got, err := store.ConversationSandbox(id)
	if err != nil || got.OptOut || got.Seq != 0 {
		t.Fatalf("fresh read = %+v, %v; want not set, seq 0", got, err)
	}
	if c := mustSetSandbox(t, store, id, false); c.Written || c.Seq != 0 {
		t.Fatalf("change to the held state = %+v; want nothing written, seq 0", c)
	}
	first := mustSetSandbox(t, store, id, true)
	if !first.Written || first.Seq == 0 {
		t.Fatalf("first change = %+v; want written", first)
	}
	if again := mustSetSandbox(t, store, id, true); again.Written || again.Seq != first.Seq {
		t.Fatalf("equal state = %+v; want no row and seq %d", again, first.Seq)
	}
	if n := sandboxRows(t, db.Conn()); n != 1 {
		t.Fatalf("rows = %d; want 1", n)
	}
	off := mustSetSandbox(t, store, id, false)
	if !off.Written || off.Seq <= first.Seq {
		t.Fatalf("clearing = %+v; want a row above seq %d", off, first.Seq)
	}
	got, err = store.ConversationSandbox(id)
	if err != nil || got.OptOut || got.Seq != off.Seq {
		t.Fatalf("read = %+v, %v; want cleared at %d", got, err, off.Seq)
	}
}

func TestConversationSandboxUnknownID(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	if _, err := store.ConversationSandbox("nope"); !errors.Is(err, journal.ErrNoSuchContent) {
		t.Fatalf("read err = %v; want ErrNoSuchContent", err)
	}
	if _, err := store.ChangeConversationSandbox("nope", true); !errors.Is(err, journal.ErrNoSuchContent) {
		t.Fatalf("change err = %v; want ErrNoSuchContent", err)
	}
	if n := sandboxRows(t, db.Conn()); n != 0 {
		t.Fatalf("rows = %d; want 0", n)
	}
}

// The newest row is the one with the greatest seq, whatever set_at says, and
// the state is the same after the journal is closed and opened again.
func TestConversationSandboxNewestBySeqAndSurvivesReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sandbox.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)
	mustSetSandbox(t, store, id, true)
	mustSetSandbox(t, store, id, false)
	if _, err := db.Conn().Exec(`DROP TRIGGER conversation_sandbox_update_prevented`); err != nil {
		t.Fatal(err)
	}
	// Equal set_at on both rows, then a third row whose set_at is earliest.
	if _, err := db.Conn().Exec(`UPDATE conversation_sandbox SET set_at = '2026-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	last := mustSetSandbox(t, store, id, true)
	if _, err := db.Conn().Exec(`UPDATE conversation_sandbox SET set_at = '2020-01-01T00:00:00Z' WHERE seq = ?`, last.Seq); err != nil {
		t.Fatal(err)
	}
	check := func(s *journal.Store) {
		t.Helper()
		got, err := s.ConversationSandbox(id)
		if err != nil || !got.OptOut || got.Seq != last.Seq {
			t.Fatalf("read = %+v, %v; want opt-out at %d", got, err, last.Seq)
		}
		page, err := s.GetConversation(id)
		if err != nil || !page.SandboxOptOut {
			t.Fatalf("conversation = %+v, %v; want SandboxOptOut", page, err)
		}
	}
	check(store)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store = journal.NewStore(db)
	check(store)
	if next := mustSetSandbox(t, store, id, false); next.Seq <= last.Seq {
		t.Fatalf("seq after reopen = %d; want above %d", next.Seq, last.Seq)
	}
}

func TestConversationSandboxTableAndTurnColumnsAreImmutable(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	id := newConversationIn(t, store, nil)
	mustSetSandbox(t, store, id, true)
	conn := db.Conn()
	if _, err := conn.Exec(`UPDATE conversation_sandbox SET opt_out = 0`); err == nil {
		t.Error("update of conversation_sandbox succeeded")
	}
	if _, err := conn.Exec(`DELETE FROM conversation_sandbox`); err == nil {
		t.Error("delete from conversation_sandbox succeeded")
	}
	if n := sandboxRows(t, conn); n != 1 {
		t.Errorf("rows = %d; want 1", n)
	}

	if _, err := conn.Exec(`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`); err != nil {
		t.Fatal(err)
	}
	var turnID string
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		turnID, err = tx.CreateEngineTurn(journal.TurnParams{RunID: "r1", Mode: "solo", SubmissionID: "s1", ConversationID: id})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	row, err := store.GetTurn(turnID)
	if err != nil || row.SandboxState != journal.TurnSandboxRequired || row.OptOutNotApplied {
		t.Fatalf("new turn = %+v, %v; want required and not applied false", row, err)
	}
	if _, err := conn.Exec(`UPDATE turns SET sandbox_state = 'none' WHERE id = ?`, turnID); err == nil {
		t.Error("sandbox_state was updated")
	}
	if _, err := conn.Exec(`UPDATE turns SET opt_out_not_applied = 1 WHERE id = ?`, turnID); err == nil {
		t.Error("opt_out_not_applied was updated")
	}
}

func TestCreatedTurnRecordsGivenSandboxState(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	if _, err := db.Conn().Exec(`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`); err != nil {
		t.Fatal(err)
	}
	create := func(sub, state string, notApplied bool) (*journal.TurnRow, error) {
		var id string
		err := store.Tx(func(tx *journal.Tx) error {
			var err error
			id, err = tx.CreateEngineTurn(journal.TurnParams{RunID: "r1", Mode: "solo", SubmissionID: sub, SandboxState: state, OptOutNotApplied: notApplied})
			return err
		})
		if err != nil {
			return nil, err
		}
		row, err := store.GetTurn(id)
		if err != nil {
			return nil, err
		}
		found, ok, err := store.FindSubmission(sub)
		if err != nil || !ok || found.SandboxState != row.SandboxState || found.OptOutNotApplied != row.OptOutNotApplied {
			t.Errorf("FindSubmission = %+v, %v, %v; want the state of %+v", found, ok, err, row)
		}
		return row, nil
	}
	row, err := create("s-none", journal.TurnSandboxNone, false)
	if err != nil || row.SandboxState != "none" {
		t.Fatalf("none turn = %+v, %v", row, err)
	}
	row, err = create("s-na", journal.TurnSandboxRequired, true)
	if err != nil || row.SandboxState != "required" || !row.OptOutNotApplied {
		t.Fatalf("not-applied turn = %+v, %v", row, err)
	}
	if _, err := create("s-bad", "unknown", false); err == nil {
		t.Fatal("a turn was created with state unknown")
	}
}
