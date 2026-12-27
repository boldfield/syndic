package journal_test

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

func authorToolsInput(turn string, round int) journal.AuthorToolAccountInput {
	return journal.AuthorToolAccountInput{
		TurnID: turn, Round: round, Participant: "author", Line: journal.AuthorToolsLineWithheld,
		Offered: []journal.AuthorToolOffered{
			{Name: "read_file"},
			{Name: "bash"},
			{Name: "docs/search", ProviderName: "mcp_0_search"},
			{Name: "docs/page", ByIndex: true},
		},
		Withheld: []journal.AuthorToolReason{{Name: "web_fetch", Reason: "referee_unprobed"}},
	}
}

func TestAuthorToolAccountLifecycle(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	err := store.Tx(func(tx *journal.Tx) error {
		if _, ok, err := tx.AuthorToolAccount(f.turn, 0); err != nil || ok {
			t.Errorf("account before write: ok=%v err=%v", ok, err)
		}
		if _, ok, err := tx.LatestAuthorToolAccount(f.turn); err != nil || ok {
			t.Errorf("latest before write: ok=%v err=%v", ok, err)
		}
		if err := tx.AddAuthorToolWithdrawal(f.turn, 0, "bash", "containment_unverified"); err == nil {
			t.Error("withdrawal accepted without an account")
		}
		if err := tx.WriteAuthorToolFigures(f.turn, 0, journal.AuthorToolFigures{Calls: 1, Bound: 5, Limit: "not-reached", Allowance: "not-exhausted"}); err == nil {
			t.Error("figures accepted without an account")
		}
		in := authorToolsInput(f.turn, 0)
		if err := tx.WriteAuthorToolAccount(in); err != nil {
			return err
		}
		if err := tx.WriteAuthorToolAccount(in); err == nil {
			t.Error("second account accepted")
		}
		bad := authorToolsInput(f.turn, 1)
		bad.Line = "bogus"
		if err := tx.WriteAuthorToolAccount(bad); err == nil {
			t.Error("unknown line accepted")
		}
		bad = authorToolsInput(f.turn, 1)
		bad.Withheld = []journal.AuthorToolReason{{Name: "bash", Reason: "x"}}
		if err := tx.WriteAuthorToolAccount(bad); err == nil {
			t.Error("a tool in two lists accepted")
		}

		got, ok, err := tx.AuthorToolAccount(f.turn, 0)
		if err != nil || !ok {
			t.Fatalf("read: ok=%v err=%v", ok, err)
		}
		if got.Participant != "author" || got.Line != "withheld" || got.Figures != nil ||
			!reflect.DeepEqual(got.Offered, in.Offered) || !reflect.DeepEqual(got.Withheld, in.Withheld) || len(got.Withdrawn) != 0 {
			t.Errorf("account = %+v", got)
		}

		if err := tx.AddAuthorToolWithdrawal(f.turn, 0, "web_fetch", "r"); err == nil {
			t.Error("withdrawal of a withheld tool accepted")
		}
		if err := tx.AddAuthorToolWithdrawal(f.turn, 0, "nosuch", "r"); err == nil {
			t.Error("withdrawal of an unknown tool accepted")
		}
		if err := tx.AddAuthorToolWithdrawal(f.turn, 0, "bash", "self_test_failed"); err != nil {
			return err
		}
		if err := tx.AddAuthorToolWithdrawal(f.turn, 0, "bash", "self_test_failed"); err == nil {
			t.Error("second withdrawal of one tool accepted")
		}
		got, _, err = tx.AuthorToolAccount(f.turn, 0)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got.Withdrawn, []journal.AuthorToolReason{{Name: "bash", Reason: "self_test_failed"}}) {
			t.Errorf("withdrawn = %+v", got.Withdrawn)
		}
		for _, o := range got.Offered {
			if o.Name == "bash" {
				t.Error("withdrawn tool still offered")
			}
		}
		if len(got.Offered) != 3 {
			t.Errorf("offered = %+v", got.Offered)
		}

		if err := tx.WriteAuthorToolFigures(f.turn, 0, journal.AuthorToolFigures{Calls: 1, Bound: 5, Limit: "sometimes"}); err == nil {
			t.Error("bad limit accepted")
		}
		fig := journal.AuthorToolFigures{Calls: 5, Bound: 5, Limit: journal.AuthorToolsLimitReached, Allowance: journal.AuthorToolsAllowanceNotExhausted}
		if err := tx.WriteAuthorToolFigures(f.turn, 0, fig); err != nil {
			return err
		}
		if err := tx.WriteAuthorToolFigures(f.turn, 0, fig); err == nil {
			t.Error("second figures accepted")
		}
		got, _, _ = tx.AuthorToolAccount(f.turn, 0)
		if got.Figures == nil || *got.Figures != fig {
			t.Errorf("figures = %+v", got.Figures)
		}

		// The latest round is the highest round.
		in1 := authorToolsInput(f.turn, 1)
		in1.Line = journal.AuthorToolsLineNone
		in1.Offered, in1.Withheld = nil, nil
		if err := tx.WriteAuthorToolAccount(in1); err != nil {
			return err
		}
		latest, ok, err := tx.LatestAuthorToolAccount(f.turn)
		if err != nil || !ok || latest.Round != 1 || len(latest.Offered) != 0 || len(latest.Withheld) != 0 {
			t.Errorf("latest = %+v ok=%v err=%v", latest, ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`UPDATE author_tool_accounts SET line = 'none'`, `DELETE FROM author_tool_accounts`,
		`UPDATE author_tool_withdrawals SET reason = 'x'`, `DELETE FROM author_tool_withdrawals`,
		`UPDATE author_tool_figures SET calls = 0`, `DELETE FROM author_tool_figures`,
	} {
		if _, err := db.Conn().Exec(stmt); err == nil {
			t.Errorf("%s succeeded", stmt)
		}
	}
}

func TestAuthorToolAccountOfPrecedingTurn(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	var turns []string
	err := store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		conv, err := tx.CreateConversation(nil)
		if err != nil {
			return err
		}
		other, err := tx.CreateConversation(nil)
		if err != nil {
			return err
		}
		for _, c := range []string{conv, other, conv, conv} {
			id, err := tx.CreateTurnWithConversation(run, "review", nil, c)
			if err != nil {
				return err
			}
			turns = append(turns, id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// turns[0], turns[2], turns[3] share a conversation; turns[1] does not.
	err = store.Tx(func(tx *journal.Tx) error {
		if _, ok, err := tx.PrecedingTurnAuthorToolAccount(turns[0]); err != nil || ok {
			t.Errorf("first turn has a predecessor account: ok=%v err=%v", ok, err)
		}
		if _, ok, err := tx.PrecedingTurnAuthorToolAccount(turns[2]); err != nil || ok {
			t.Errorf("predecessor without an account reported one: ok=%v err=%v", ok, err)
		}
		if err := tx.WriteAuthorToolAccount(authorToolsInput(turns[1], 0)); err != nil {
			return err
		}
		if _, ok, _ := tx.PrecedingTurnAuthorToolAccount(turns[2]); ok {
			t.Error("another conversation's account was read")
		}
		if err := tx.WriteAuthorToolAccount(authorToolsInput(turns[0], 0)); err != nil {
			return err
		}
		if err := tx.WriteAuthorToolAccount(authorToolsInput(turns[0], 1)); err != nil {
			return err
		}
		a, ok, err := tx.PrecedingTurnAuthorToolAccount(turns[2])
		if err != nil || !ok || a.TurnID != turns[0] || a.Round != 1 {
			t.Errorf("predecessor = %+v ok=%v err=%v", a, ok, err)
		}
		// Only the immediately preceding turn counts: turns[2] has none.
		if _, ok, err := tx.PrecedingTurnAuthorToolAccount(turns[3]); err != nil || ok {
			t.Errorf("a turn skipped over its predecessor: ok=%v err=%v", ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestMigration026OldJournalHasNoAccount applies migrations 1-25 by hand,
// seeds a turn, upgrades through journal.Open, and checks that the turn reads
// as having no account.
func TestMigration026OldJournalHasNoAccount(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 25)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t1', 'r1', 'review', 'c1')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t2', 'r1', 'review', 'c1')`,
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
	err = journal.NewStore(db).Tx(func(tx *journal.Tx) error {
		if _, ok, err := tx.LatestAuthorToolAccount("t1"); err != nil || ok {
			t.Errorf("old turn has an account: ok=%v err=%v", ok, err)
		}
		if _, ok, err := tx.PrecedingTurnAuthorToolAccount("t2"); err != nil || ok {
			t.Errorf("old turn's successor has a predecessor account: ok=%v err=%v", ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAuthorToolFiguresRejectAnUnknownAllowance(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	err := store.Tx(func(tx *journal.Tx) error {
		if err := tx.WriteAuthorToolAccount(authorToolsInput(f.turn, 0)); err != nil {
			return err
		}
		for _, bad := range []string{"", "sometimes"} {
			fig := journal.AuthorToolFigures{Calls: 1, Bound: 5, Limit: journal.AuthorToolsLimitNotReached, Allowance: bad}
			if err := tx.WriteAuthorToolFigures(f.turn, 0, fig); err == nil {
				t.Errorf("allowance %q accepted", bad)
			}
		}
		fig := journal.AuthorToolFigures{Calls: 1, Bound: 5, Limit: journal.AuthorToolsLimitNotReached, Allowance: journal.AuthorToolsAllowanceExhausted}
		if err := tx.WriteAuthorToolFigures(f.turn, 0, fig); err != nil {
			return err
		}
		got, _, err := tx.AuthorToolAccount(f.turn, 0)
		if err != nil {
			return err
		}
		if got.Figures == nil || *got.Figures != fig {
			t.Errorf("figures %+v, want %+v", got.Figures, fig)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
