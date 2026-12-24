package journal_test

import (
	"database/sql"
	"encoding/json"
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
}

// TestResolvedCallRollsBackWithTheCall checks the record is written in the
// transaction that records the call: a rollback leaves neither.
func TestResolvedCallRollsBackWithTheCall(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	boom := errors.New("boom")
	var call string
	err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 0, "call_a", "mcp_call", "read", []byte(`{}`))
		if err != nil {
			return err
		}
		call = c.ID
		if _, err := tx.RecordResolvedCall(journal.ResolvedCallInput{ToolCallID: call, Server: "s", Tool: "t", Args: []byte(`{}`)}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Tx error = %v, want boom", err)
	}
	if _, ok, err := store.ResolvedCall(call); err != nil || ok {
		t.Errorf("rolled-back resolved record: %v, %v", ok, err)
	}
	calls, err := store.ToolCallsByTurn(f.turn, "")
	if err != nil || len(calls) != 0 {
		t.Errorf("rolled-back calls = %+v, %v", calls, err)
	}
}

// TestResolvedCallByTurnOrderAndFilter writes resolutions in the reverse of
// call order across two participants, leaves one mcp_call unresolved, and
// checks the reads give call order, filter by participant and skip the
// unresolved call.
func TestResolvedCallByTurnOrderAndFilter(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	var ids []string
	err := store.Tx(func(tx *journal.Tx) error {
		for i, attempt := range []string{f.author, f.author, f.step["r1"], f.step["r1"]} {
			c, err := tx.RecordToolCall(attempt, i, "call_"+string(rune('a'+i)), "mcp_call", "read", []byte(`{}`))
			if err != nil {
				return err
			}
			ids = append(ids, c.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// ids[1] stays unresolved; the rest are written last to first.
	for _, i := range []int{3, 2, 0} {
		in := journal.ResolvedCallInput{ToolCallID: ids[i], Server: "s", Tool: "t", Args: []byte(`{}`)}
		if err := store.Tx(func(tx *journal.Tx) error { _, err := tx.RecordResolvedCall(in); return err }); err != nil {
			t.Fatal(err)
		}
	}
	ids3 := func(rs []journal.ResolvedCall) []string {
		var out []string
		for _, r := range rs {
			out = append(out, r.ToolCallID)
		}
		return out
	}
	check := func(participant string, want ...string) {
		t.Helper()
		got, err := store.ResolvedCallsByTurn(f.turn, participant)
		if err != nil {
			t.Fatal(err)
		}
		g := ids3(got)
		if len(g) != len(want) {
			t.Fatalf("participant %q: got %v, want %v", participant, g, want)
		}
		for i := range g {
			if g[i] != want[i] {
				t.Fatalf("participant %q: got %v, want %v", participant, g, want)
			}
		}
	}
	check("", ids[0], ids[2], ids[3])
	check("author", ids[0])
	check("r1", ids[2], ids[3])
	check("r2")
}

// TestResolvedCallRefusesDanglingContent checks the argument hashes must name
// stored content.
func TestResolvedCallRefusesDanglingContent(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	var call string
	err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 0, "call_a", "mcp_call", "read", []byte(`{}`))
		call = c.ID
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	conn := db.Conn()
	const sum = "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a" // SHA-256 of "{}"
	if _, err := conn.Exec(`INSERT INTO tool_call_resolutions (tool_call_id, server, tool, args_sha256, canonical_sha256, by_index, recorded_at)
		VALUES (?, 's', 't', 'missing', NULL, 1, '2026-01-01T00:00:00Z')`, call); err == nil {
		t.Error("dangling args hash was accepted")
	}
	if _, err := conn.Exec(`INSERT INTO tool_call_resolutions (tool_call_id, server, tool, args_sha256, canonical_sha256, by_index, recorded_at)
		VALUES (?, 's', 't', ?, 'missing', 1, '2026-01-01T00:00:00Z')`, call, sum); err == nil {
		t.Error("dangling canonical hash was accepted")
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
	var other string
	if err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 1, "call_b", "mcp_call", "read", []byte(`{}`))
		other = c.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var sum string
	if err := conn.QueryRow(`SELECT args_sha256 FROM tool_call_resolutions`).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO tool_call_resolutions (tool_call_id, server, tool, args_sha256, by_index, recorded_at)
		VALUES (?, 's', 't', ?, 0, '2026-01-01T00:00:00Z')`, other, sum); err == nil {
		t.Error("by_index 0 was accepted")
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
	const sum = "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a" // SHA-256 of "{}"
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t1', 'r1', 'review', 'c1')`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, status)
			VALUES ('a1', 't1', 'author', 'author', 1, '2026-01-01T00:00:00Z', 'completed', 'tool_calls')`,
		`INSERT INTO tool_content (sha256, byte_len, body) VALUES ('` + sum + `', 2, X'7b7d')`,
		`INSERT INTO tool_calls (id, attempt_id, turn_id, participant, call_index, provider_call_id, name, class, args_sha256, recorded_at)
			VALUES ('tc1', 'a1', 't1', 'author', 0, 'call_0', 'mcp_call', 'read', '` + sum + `', '2026-01-01T00:00:01Z')`,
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
	if _, ok, err := store.ResolvedCall("tc1"); err != nil || ok {
		t.Errorf("ResolvedCall(tc1) = %v, %v; want no record", ok, err)
	}
	got, err := store.ResolvedCallsByTurn("t1", "")
	if err != nil || len(got) != 0 {
		t.Errorf("ResolvedCallsByTurn = %+v, %v; want none", got, err)
	}
	calls, err := store.ToolCallsByTurn("t1", "")
	if err != nil || len(calls) != 1 || calls[0].ID != "tc1" || calls[0].Name != "mcp_call" || calls[0].ArgsSHA256 != sum {
		t.Errorf("old call = %+v, %v; want it unchanged", calls, err)
	}
}

// TestResolvedCallEmitsAnEventWithTheCall checks that recording the resolved
// record emits tool_call_resolved in the turn, naming the call, its server and
// its tool, so that a client that replays the turn's evidence has the record.
func TestResolvedCallEmitsAnEventWithTheCall(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)

	var id string
	err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 0, "call_a", "mcp_call", "read", []byte(`{}`))
		if err != nil {
			return err
		}
		id = c.ID
		_, err = tx.RecordResolvedCall(journal.ResolvedCallInput{ToolCallID: id, Server: "s", Tool: "t", Args: []byte(`{}`)})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	events, err := store.TurnEventsOfKinds(f.turn, []string{"tool_call_resolved"}, 0, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("events = %+v, %v; want one tool_call_resolved", events, err)
	}
	var body struct {
		CallID  string `json:"call_id"`
		Server  string `json:"server"`
		Tool    string `json:"tool"`
		ByIndex bool   `json:"by_index"`
	}
	if err := json.Unmarshal(events[0].Data, &body); err != nil {
		t.Fatal(err)
	}
	if body.CallID != id || body.Server != "s" || body.Tool != "t" || !body.ByIndex {
		t.Errorf("event body = %+v", body)
	}
}
