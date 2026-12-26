package journal_test

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/journal"
)

// TestMCPProviderNamesRecordTheByIndexMark checks that a mapping recorded with
// some entries marked reads back with exactly those entries marked, and that
// the event carries no by-index member either for that mapping or for one
// with none marked.
func TestMCPProviderNamesRecordTheByIndexMark(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	marked := []journal.MCPProviderName{
		{ProviderName: "mcp_0_a", Server: "docs", Tool: "a", ByIndex: true},
		{ProviderName: "mcp_1_b", Server: "docs", Tool: "b"},
		{ProviderName: "mcp_2_c", Server: "wiki", Tool: "c", ByIndex: true},
	}
	unmarked := []journal.MCPProviderName{
		{ProviderName: "mcp_0_a", Server: "docs", Tool: "a"},
		{ProviderName: "mcp_1_b", Server: "docs", Tool: "b"},
	}
	err := store.Tx(func(tx *journal.Tx) error {
		if err := tx.RecordMCPProviderNames(f.turn, "author", marked); err != nil {
			return err
		}
		if err := tx.RecordMCPProviderNames(f.turn, "r1", unmarked); err != nil {
			return err
		}
		got, err := tx.MCPProviderNames(f.turn, "author")
		if err != nil {
			return err
		}
		var flags []bool
		for _, m := range got {
			flags = append(flags, m.ByIndex)
		}
		if want := []bool{true, false, true}; !reflect.DeepEqual(flags, want) {
			t.Errorf("marks read back = %v, want %v", flags, want)
		}
		got, err = tx.MCPProviderNames(f.turn, "r1")
		if err != nil {
			return err
		}
		for _, m := range got {
			if m.ByIndex {
				t.Errorf("unmarked entry %+v read back marked", m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	events, err := store.TurnEventsOfKinds(f.turn, []string{"mcp_provider_names"}, 0, 10)
	if err != nil || len(events) != 2 {
		t.Fatalf("events = %+v, %v; want two", events, err)
	}
	wants := []string{
		`{"names":[{"index":0,"name":"mcp_0_a","server":"docs","tool":"a"},{"index":1,"name":"mcp_1_b","server":"docs","tool":"b"},{"index":2,"name":"mcp_2_c","server":"wiki","tool":"c"}],"participant":"author"}`,
		`{"names":[{"index":0,"name":"mcp_0_a","server":"docs","tool":"a"},{"index":1,"name":"mcp_1_b","server":"docs","tool":"b"}],"participant":"r1"}`,
	}
	for i, ev := range events {
		if got := string(ev.Data); got != wants[i] {
			t.Errorf("event %d = %s\nwant %s", i, got, wants[i])
		}
	}
}

// TestMigration045UpgradeReadsOldProviderNamesAsNotByIndex seeds a version-44
// journal with provider-name rows, upgrades it, and checks that the rows read
// back unmarked and otherwise unchanged and are still immutable.
func TestMigration045UpgradeReadsOldProviderNamesAsNotByIndex(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	copyOldJournal(t, path, 44)
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t1', 'r1', 'review', 'c1')`,
		`INSERT INTO mcp_provider_names (turn_id, participant, index_k, provider_name, server, tool, recorded_at)
			VALUES ('t1', 'author', 0, 'mcp_0_a', 'docs', 'a', '2026-01-01T00:00:00Z'),
			       ('t1', 'author', 1, 'mcp_1_b', 'docs', 'b.c', '2026-01-01T00:00:00Z')`,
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
	store := journal.NewStore(db)
	err = store.Tx(func(tx *journal.Tx) error {
		got, err := tx.MCPProviderNames("t1", "author")
		if err != nil {
			return err
		}
		if len(got) != 2 {
			t.Fatalf("rows = %+v, want 2", got)
		}
		seeded := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		want := []journal.MCPProviderName{
			{TurnID: "t1", Participant: "author", Index: 0, ProviderName: "mcp_0_a", Server: "docs", Tool: "a", RecordedAt: seeded},
			{TurnID: "t1", Participant: "author", Index: 1, ProviderName: "mcp_1_b", Server: "docs", Tool: "b.c", RecordedAt: seeded},
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Conn().Exec(`UPDATE mcp_provider_names SET by_index = 1`); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Errorf("UPDATE err = %v, want refused", err)
	}
	if _, err := db.Conn().Exec(`DELETE FROM mcp_provider_names`); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Errorf("DELETE err = %v, want refused", err)
	}
	if _, err := db.Conn().Exec(`INSERT INTO mcp_provider_names (turn_id, participant, index_k, provider_name, server, tool, by_index, recorded_at)
		VALUES ('t1', 'r1', 0, 'mcp_0_a', 'docs', 'a', 2, '2026-01-01T00:00:00Z')`); err == nil {
		t.Error("by_index 2 accepted")
	}
}
