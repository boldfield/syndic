package journal_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func admitWebFile(store *journal.Store, run, sub string, atts []journal.AttachmentContent, web bool) (string, error) {
	var turn string
	err := store.Tx(func(tx *journal.Tx) error {
		var err error
		turn, err = tx.CreateEngineTurn(journal.TurnParams{RunID: run, Mode: "solo", SubmissionID: sub, SubmissionHash: "h", Attachments: atts, WebFileAllowed: web})
		return err
	})
	return turn, err
}

// The web + file content fact is committed with the turn, only for a turn
// with attachments, and is fixed afterwards.
func TestTurnWebFileAllowedRoundTripAndFixed(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "j.db")
	db, store := openAttachStore(t, path)
	run := newAttachRun(t, store)
	atts := []journal.AttachmentContent{{Path: "a.txt", Content: []byte("hello")}}
	yes, err := admitWebFile(store, run, "s1", atts, true)
	if err != nil {
		t.Fatal(err)
	}
	attOnly, err := admitWebFile(store, run, "s2", atts, false)
	if err != nil {
		t.Fatal(err)
	}
	// A turn without attachments never records the combination.
	bare, err := admitWebFile(store, run, "s3", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, store = openAttachStore(t, path)
	defer func() { _ = db.Close() }()
	for turn, want := range map[string]bool{yes: true, attOnly: false, bare: false} {
		row, err := store.GetTurn(turn)
		if err != nil || row.WebFileAllowed != want {
			t.Fatalf("turn %s WebFileAllowed = %v, %v; want %v", turn, row, err, want)
		}
	}
	if row, found, err := store.FindSubmission("s1"); err != nil || !found || !row.WebFileAllowed {
		t.Fatalf("FindSubmission = %+v, %v, %v", row, found, err)
	}

	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	for _, id := range []string{yes, attOnly} {
		if _, err := raw.Exec(`UPDATE turns SET web_file_allowed = 1 - web_file_allowed WHERE id = ?`, id); err == nil {
			t.Fatalf("web_file_allowed of %s was rewritten", id)
		}
	}
}
