package journal_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// seedTurn makes a run and a turn in a new conversation with the given
// workspace, and returns the turn's id and its conversation's id.
func seedTurn(t *testing.T, store *journal.Store, workspace *string) (turnID, convID string) {
	t.Helper()
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		if convID, err = tx.CreateConversation(workspace); err != nil {
			return err
		}
		runID, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turnID, err = tx.CreateTurnWithConversation(runID, "solo", nil, convID)
		return err
	}); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	return turnID, convID
}

func createConv(t *testing.T, store *journal.Store, c journal.ConversationCreation) string {
	t.Helper()
	var id string
	if err := store.Tx(func(tx *journal.Tx) error {
		var err error
		id, err = tx.CreateConversationFor(c)
		return err
	}); err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return id
}

func TestCreateConversationRootWithNameAndEvent(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	ws := "/w"
	id := createConv(t, store, journal.ConversationCreation{CreationID: "c1", CreationHash: "h1", Workspace: &ws, Name: strPtr("nm")})

	var found journal.CreatedConversation
	var ok bool
	if err := store.Tx(func(tx *journal.Tx) (err error) {
		found, ok, err = tx.ConversationByCreationID("c1")
		return err
	}); err != nil || !ok || found.ID != id || found.CreationHash != "h1" || found.ForkTurnID != nil {
		t.Fatalf("lookup = %+v, %v, %v", found, ok, err)
	}
	if err := store.Tx(func(tx *journal.Tx) (err error) {
		_, ok, err = tx.ConversationByCreationID("other")
		return err
	}); err != nil || ok {
		t.Fatalf("lookup of an unknown id = %v, %v", ok, err)
	}

	row, err := store.GetConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	if row.Workspace == nil || *row.Workspace != ws || row.ForkTurnID != nil || row.ParentID != nil ||
		row.Name == nil || *row.Name != "nm" || row.TurnCount != 0 {
		t.Fatalf("row = %+v", row)
	}

	events, err := store.EventsSince(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var got []journal.Event
	for _, e := range events {
		if e.Kind == "conversation_created" {
			got = append(got, e)
		}
	}
	if len(got) != 1 {
		t.Fatalf("conversation_created events = %d; want 1", len(got))
	}
	var data map[string]string
	if err := json.Unmarshal(got[0].Data, &data); err != nil || data["conversation_id"] != id {
		t.Fatalf("event data = %s, %v", got[0].Data, err)
	}
	if _, has := data["from_turn"]; has {
		t.Fatalf("root event has from_turn: %s", got[0].Data)
	}
}

func TestCreateConversationChildTakesParentWorkspaceAndTouchesNoParentRow(t *testing.T) {
	t.Parallel()
	for _, ws := range []*string{strPtr("/parent"), nil} {
		db, cleanup := openTestDB(t)
		store := journal.NewStore(db)
		turnID, parent := seedTurn(t, store, ws)

		if _, err := store.ChangeConversationName(parent, strPtr("parent name"), nil); err != nil {
			t.Fatal(err)
		}
		// Every column of every row of turns and of the parent's per-conversation
		// tables, and every column of the parent's own row.
		snapshot := func() string {
			dump := dumpExistingTables(t, db.Conn(), []string{"turns", "runs", "messages", "attempts"})
			var parentRow string
			if err := db.Conn().QueryRow(`SELECT quote(id)||quote(created_at)||quote(workspace)||quote(fork_turn_id)||quote(creation_id)||quote(creation_hash) FROM conversations WHERE id = ?`, parent).Scan(&parentRow); err != nil {
				t.Fatal(err)
			}
			out := parentRow
			// The child's own name row is expected; the parent's must not change.
			rows, err := db.Conn().Query(`SELECT quote(seq)||quote(conversation_id)||quote(name)||quote(set_at) FROM conversation_names WHERE conversation_id = ? ORDER BY seq`, parent)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var r string
				if err := rows.Scan(&r); err != nil {
					t.Fatal(err)
				}
				out += "|" + r
			}
			_ = rows.Close()
			for _, name := range []string{"turns", "runs", "messages", "attempts"} {
				out += "|" + dump[name]
			}
			return out
		}
		before := snapshot()

		// A workspace given with a fork point is ignored: the parent's stands.
		other := "/ignored"
		id := createConv(t, store, journal.ConversationCreation{CreationID: "k", CreationHash: "h", ForkTurnID: &turnID, Workspace: &other, Name: strPtr("kid")})
		if after := snapshot(); after != before {
			t.Fatalf("creating a child changed the parent or turns:\nbefore %s\nafter  %s", before, after)
		}

		row, err := store.GetConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if (row.Workspace == nil) != (ws == nil) || (ws != nil && *row.Workspace != *ws) {
			t.Fatalf("child workspace = %v; want %v", row.Workspace, ws)
		}
		if row.ForkTurnID == nil || *row.ForkTurnID != turnID || row.ParentID == nil || *row.ParentID != parent {
			t.Fatalf("fork = %v parent = %v; want %s, %s", row.ForkTurnID, row.ParentID, turnID, parent)
		}
		if row.TurnCount != 0 || row.Running || row.Preview != "" || row.LastSubmittedAt != nil {
			t.Fatalf("child has turn data: %+v", row)
		}
		events, err := store.EventsSince(0, 100)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range events {
			if e.Kind != "conversation_created" {
				continue
			}
			var d map[string]string
			if err := json.Unmarshal(e.Data, &d); err != nil {
				t.Fatal(err)
			}
			if d["conversation_id"] == id && d["from_turn"] == turnID {
				found = true
			}
		}
		if !found {
			t.Fatal("no conversation_created event with from_turn")
		}
		cleanup()
	}
}

func TestCreateConversationUnknownForkPointWritesNothing(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	missing := "no-such-turn"
	err := store.Tx(func(tx *journal.Tx) error {
		_, err := tx.CreateConversationFor(journal.ConversationCreation{CreationID: "x", CreationHash: "h", ForkTurnID: &missing})
		return err
	})
	if !errors.Is(err, journal.ErrNoSuchContent) {
		t.Fatalf("err = %v; want ErrNoSuchContent", err)
	}
}

func TestCreateConversationAbandonedBetweenRowAndNameLeavesNothing(t *testing.T) {
	// Not parallel: the seam is a package variable.
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	crash := errors.New("stopped between the row and the name")
	var rowID string
	restore := journal.SetCreateConversationHook(func(stage string) error {
		if stage != "row" {
			t.Errorf("stage = %q", stage)
		}
		return crash
	})
	err := store.Tx(func(tx *journal.Tx) error {
		id, err := tx.CreateConversationFor(journal.ConversationCreation{CreationID: "c", CreationHash: "h", Name: strPtr("n")})
		rowID = id
		return err
	})
	restore()
	if !errors.Is(err, crash) {
		t.Fatalf("err = %v; want the seam's error", err)
	}
	_ = rowID

	var found bool
	if err := store.Tx(func(tx *journal.Tx) (err error) {
		_, found, err = tx.ConversationByCreationID("c")
		return err
	}); err != nil || found {
		t.Fatalf("after the abandoned creation: found = %v, %v; want not found", found, err)
	}
	for _, q := range []string{`SELECT COUNT(*) FROM conversations WHERE creation_id = 'c'`, `SELECT COUNT(*) FROM conversation_names`,
		`SELECT COUNT(*) FROM events WHERE event_type = 'conversation_created'`} {
		var n int
		if err := db.Conn().QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s = %d, %v; want 0", q, n, err)
		}
	}

	id := createConv(t, store, journal.ConversationCreation{CreationID: "c", CreationHash: "h", Name: strPtr("n")})
	row, err := store.GetConversation(id)
	if err != nil || row.Name == nil || *row.Name != "n" {
		t.Fatalf("after the retry: %+v, %v; want the name", row, err)
	}
}

func TestCreateConversationEqualCreationsTogetherMakeOneRow(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	const n = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	ids := make(chan string, n)
	created := make(chan bool, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := store.Tx(func(tx *journal.Tx) error {
				if c, ok, err := tx.ConversationByCreationID("same"); err != nil {
					return err
				} else if ok {
					ids <- c.ID
					created <- false
					return nil
				}
				id, err := tx.CreateConversationFor(journal.ConversationCreation{CreationID: "same", CreationHash: "h", Name: strPtr("n")})
				if err != nil {
					return err
				}
				ids <- id
				created <- true
				return nil
			})
			if err != nil {
				t.Errorf("a caller received an error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(ids)
	close(created)
	first := ""
	for id := range ids {
		if first == "" {
			first = id
		} else if id != first {
			t.Fatalf("two ids: %s and %s", first, id)
		}
	}
	made := 0
	for c := range created {
		if c {
			made++
		}
	}
	var rows int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM conversations WHERE creation_id = 'same'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if made != 1 || rows != 1 {
		t.Fatalf("%d callers created, %d rows; want 1 and 1", made, rows)
	}
}

func TestConversationsCreationColumnsAreImmutable(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	turnID, _ := seedTurn(t, store, nil)
	id := createConv(t, store, journal.ConversationCreation{CreationID: "c", CreationHash: "h", ForkTurnID: &turnID})
	for _, col := range []string{"fork_turn_id", "creation_id", "creation_hash"} {
		if _, err := db.Conn().Exec(`UPDATE conversations SET `+col+` = 'changed' WHERE id = ?`, id); err == nil {
			t.Errorf("update of %s succeeded", col)
		}
		var v sql.NullString
		if err := db.Conn().QueryRow(`SELECT `+col+` FROM conversations WHERE id = ?`, id).Scan(&v); err != nil || v.String == "changed" {
			t.Errorf("%s = %v, %v after the refused update", col, v, err)
		}
	}
	// Other columns stay writable, and a second row cannot reuse a creation_id.
	if _, err := db.Conn().Exec(`UPDATE conversations SET workspace = '/x' WHERE id = ?`, id); err != nil {
		t.Errorf("update of workspace: %v", err)
	}
	if _, err := db.Conn().Exec(`INSERT INTO conversations (id, creation_id) VALUES ('dup', 'c')`); err == nil {
		t.Error("a second row took an existing creation_id")
	}
	if _, err := db.Conn().Exec(`INSERT INTO conversations (id) VALUES ('n1'), ('n2')`); err != nil {
		t.Errorf("rows with a null creation_id collided: %v", err)
	}
}
