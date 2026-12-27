package journal_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// FX-54: the journal returns rows in the order they were recorded (rowid), not
// in the text order of their recorded_at stamps. RFC3339Nano drops trailing
// zeros, so stamps vary in width and a shorter stamp sorts after a longer one
// that shares its digits (Z sorts after every digit).

// reverseTextStamps rewrites recorded_at of the rows with the given ids, named
// in insertion order, so that their text order is the reverse of their
// insertion order (.12345Z > .123456Z > .1234567Z) while each is a valid
// RFC3339 time. It drops the table's update triggers to do so.
func reverseTextStamps(t *testing.T, db *journal.DB, table, idColumn string, ids ...string) {
	t.Helper()
	conn := db.Conn()
	rows, err := conn.Query(`SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name = ? AND name LIKE '%update_prevented'`, table)
	if err != nil {
		t.Fatal(err)
	}
	var triggers []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		triggers = append(triggers, n)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, n := range triggers {
		if _, err := conn.Exec(`DROP TRIGGER ` + n); err != nil {
			t.Fatal(err)
		}
	}
	if len(ids) > 3 {
		t.Fatal("reverseTextStamps supports at most 3 rows")
	}
	for i, id := range ids {
		stamp := "2026-01-01T00:00:05." + "1234567"[:5+i] + "Z"
		res, err := conn.Exec(`UPDATE `+table+` SET recorded_at = ? WHERE `+idColumn+` = ?`, stamp, id)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("%s %s: %d rows updated", table, id, n)
		}
	}
	// The premise of the test: text order is the reverse of insertion order.
	for i := 1; i < len(ids); i++ {
		var earlier, later string
		if err := conn.QueryRow(`SELECT (SELECT recorded_at FROM `+table+` WHERE `+idColumn+` = ?), (SELECT recorded_at FROM `+table+` WHERE `+idColumn+` = ?)`, ids[i-1], ids[i]).Scan(&earlier, &later); err != nil {
			t.Fatal(err)
		}
		if earlier <= later {
			t.Fatalf("stamps %q, %q are not out of text order", earlier, later)
		}
	}
}

func callIDs(calls []journal.ToolCall) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c.ID)
	}
	return out
}

// Two attempts whose call_index each start at zero record interleaved; the
// stamps are reversed in text. Order by call_index alone or by stamp fails.
func TestToolCallsByTurnInRecordedOrder(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	var ids []string
	err := store.Tx(func(tx *journal.Tx) error {
		for _, c := range []struct {
			attempt string
			idx     int
		}{{f.author, 0}, {f.author, 1}, {f.step["r1"], 0}} {
			call, err := tx.RecordToolCall(c.attempt, c.idx, fmt.Sprintf("p%d", c.idx), "read_file", "read", []byte(`{}`))
			if err != nil {
				return err
			}
			ids = append(ids, call.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reverseTextStamps(t, db, "tool_calls", "id", ids...)

	calls, err := store.ToolCallsByTurn(f.turn, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := callIDs(calls); !reflect.DeepEqual(got, ids) {
		t.Errorf("ToolCallsByTurn = %v, want recorded order %v", got, ids)
	}
	err = store.Tx(func(tx *journal.Tx) error {
		calls, err := tx.ToolCallsByAttempt(f.author)
		if err != nil {
			return err
		}
		if got := callIDs(calls); !reflect.DeepEqual(got, []string{ids[0], ids[1]}) {
			t.Errorf("ToolCallsByAttempt = %v, want %v", got, []string{ids[0], ids[1]})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestResolvedCallsByTurnInCallOrder(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	var ids []string
	err := store.Tx(func(tx *journal.Tx) error {
		for i := 0; i < 3; i++ {
			c, err := tx.RecordToolCall(f.author, i, fmt.Sprintf("p%d", i), "mcp_call", "read", []byte(`{"tool":"s/t","arguments":{}}`))
			if err != nil {
				return err
			}
			ids = append(ids, c.ID)
		}
		// Resolutions are written in the reverse of the calls' order.
		for i := len(ids) - 1; i >= 0; i-- {
			if _, err := tx.RecordResolvedCall(journal.ResolvedCallInput{ToolCallID: ids[i], Server: "s", Tool: "t", Args: []byte(`{}`)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reverseTextStamps(t, db, "tool_calls", "id", ids...)
	got, err := store.ResolvedCallsByTurn(f.turn, "")
	if err != nil {
		t.Fatal(err)
	}
	var gotIDs []string
	for _, r := range got {
		gotIDs = append(gotIDs, r.ToolCallID)
	}
	if !reflect.DeepEqual(gotIDs, ids) {
		t.Errorf("ResolvedCallsByTurn = %v, want call order %v", gotIDs, ids)
	}
}

func TestExecutedWebCallsOfLineInRecordedOrder(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	var ids []string
	var conv string
	err := store.Tx(func(tx *journal.Tx) error {
		row, err := tx.GetTurn(f.turn)
		if err != nil {
			return err
		}
		conv = row.ConversationID
		for _, c := range []struct {
			attempt string
			idx     int
			url     string
		}{{f.author, 0, "a"}, {f.step["r1"], 0, "b"}, {f.author, 1, "c"}} {
			call, err := tx.RecordToolCall(c.attempt, c.idx, "p"+c.url, "web_fetch", "web", []byte(`{"url":"https://`+c.url+`.test"}`))
			if err != nil {
				return err
			}
			ids = append(ids, call.ID)
			if _, err := tx.RecordToolResultWith(call.ID, journal.ToolCallExecuted, []byte("r"), "", journal.ToolResultMembers{}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reverseTextStamps(t, db, "tool_calls", "id", ids...)
	var got []string
	err = store.Tx(func(tx *journal.Tx) error {
		calls, err := tx.ExecutedWebCallsOfLine(conv)
		for _, c := range calls {
			got = append(got, string(c.Args))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`{"url":"https://a.test"}`, `{"url":"https://b.test"}`, `{"url":"https://c.test"}`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ExecutedWebCallsOfLine = %v, want %v", got, want)
	}
}

func TestMCPCallsByTurnInRecordedOrder(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	var ids []string
	err := store.Tx(func(tx *journal.Tx) error {
		for i := 0; i < 3; i++ {
			c, err := tx.RecordMCPCall(mcpInput(f.author))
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
	reverseTextStamps(t, db, "mcp_calls", "id", ids...)
	var got []string
	err = store.Tx(func(tx *journal.Tx) error {
		calls, err := tx.MCPCallsByTurn(f.turn)
		for _, c := range calls {
			got = append(got, c.ID)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, ids) {
		t.Errorf("MCPCallsByTurn = %v, want %v", got, ids)
	}
}

// Exec calls, outcomes, referee decisions and connections.
func TestExecRecordsInRecordedOrder(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)

	var calls, decisions, conns []string
	err := store.Tx(func(tx *journal.Tx) error {
		for i := 0; i < 3; i++ {
			c, err := tx.RecordToolCall(f.author, i, fmt.Sprintf("p%d", i), "bash", journal.ToolClassExec, []byte(`{"command":"ls"}`))
			if err != nil {
				return err
			}
			d, err := tx.RecordRefereeDecision(c.ID, journal.RefereeAllow, "ok", "")
			if err != nil {
				return err
			}
			if _, err := tx.RecordExecCall(journal.ExecCallInput{
				ToolCallID: c.ID, Command: []byte("ls"), TimeoutSEffective: 120, Shell: "/bin/bash",
				View:              journal.ExecView{SnapshotVersion: 3, OverlaySHA256: "ov", ModesSHA256: "md"},
				RefereeDecisionID: d.ID, SandboxBackend: "bwrap", PolicyHash: "ph",
			}); err != nil {
				return err
			}
			calls = append(calls, c.ID)
			decisions = append(decisions, d.ID)
		}
		for _, h := range []string{"a.test", "b.test", "c.test"} {
			x, err := tx.RecordExecConnection(calls[0], h, 443, true, 0)
			if err != nil {
				return err
			}
			conns = append(conns, x.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var outcomeIDs []string
	err = store.Tx(func(tx *journal.Tx) error {
		// Two outcomes on the last call; only abandoned and containment_unverified may coexist.
		for _, k := range []struct{ kind, cause string }{
			{journal.ExecAbandoned, journal.ExecCauseTurnDeadline},
			{journal.ExecContainmentUnverified, journal.ExecCauseCleanupDeadline},
		} {
			o, err := tx.RecordExecOutcome(calls[2], k.kind, k.cause)
			if err != nil {
				return err
			}
			outcomeIDs = append(outcomeIDs, o.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reverseTextStamps(t, db, "exec_calls", "tool_call_id", calls...)
	reverseTextStamps(t, db, "referee_decisions", "id", decisions...)
	reverseTextStamps(t, db, "exec_connections", "id", conns...)
	reverseTextStamps(t, db, "exec_outcomes", "id", outcomeIDs...)

	err = store.Tx(func(tx *journal.Tx) error {
		got, err := tx.ExecCallsByTurn(f.turn)
		if err != nil {
			return err
		}
		var ids []string
		for _, c := range got {
			ids = append(ids, c.ToolCallID)
		}
		if !reflect.DeepEqual(ids, calls) {
			t.Errorf("ExecCallsByTurn = %v, want %v", ids, calls)
		}
		outs, err := tx.ExecOutcomes(calls[2])
		if err != nil {
			return err
		}
		if len(outs) != 2 || outs[0].ID != outcomeIDs[0] || outs[1].ID != outcomeIDs[1] {
			t.Errorf("ExecOutcomes = %+v, want %v", outs, outcomeIDs)
		}
		ds, err := tx.RefereeDecisionsByTurn(f.turn)
		if err != nil {
			return err
		}
		var dids []string
		for _, d := range ds {
			dids = append(dids, d.ID)
		}
		if !reflect.DeepEqual(dids, decisions) {
			t.Errorf("RefereeDecisionsByTurn = %v, want %v", dids, decisions)
		}
		xs, err := tx.ExecConnections(calls[0])
		if err != nil {
			return err
		}
		var xids []string
		for _, x := range xs {
			xids = append(xids, x.ID)
		}
		if !reflect.DeepEqual(xids, conns) {
			t.Errorf("ExecConnections = %v, want %v", xids, conns)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMCPInstancesAndConnectionsInRecordedOrder(t *testing.T) {
	t.Parallel()
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	var insts, conns []string
	err := store.Tx(func(tx *journal.Tx) error {
		for i := 0; i < 3; i++ {
			in, err := tx.RecordMCPInstanceStarted(journal.MCPInstanceInput{Server: "docs", Kind: journal.MCPInstanceRun})
			if err != nil {
				return err
			}
			insts = append(insts, in.ID)
		}
		for _, h := range []string{"a.example", "b.example", "c.example"} {
			c, err := tx.RecordMCPConnection(insts[0], "", h, 443, true, 0)
			if err != nil {
				return err
			}
			conns = append(conns, c.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reverseTextStamps(t, db, "mcp_instances", "id", insts...)
	reverseTextStamps(t, db, "mcp_connections", "id", conns...)
	err = store.Tx(func(tx *journal.Tx) error {
		is, err := tx.UnresolvedMCPInstances("")
		if err != nil {
			return err
		}
		var got []string
		for _, i := range is {
			got = append(got, i.ID)
		}
		if !reflect.DeepEqual(got, insts) {
			t.Errorf("UnresolvedMCPInstances = %v, want %v", got, insts)
		}
		cs, err := tx.MCPConnections(insts[0])
		if err != nil {
			return err
		}
		got = nil
		for _, c := range cs {
			got = append(got, c.ID)
		}
		if !reflect.DeepEqual(got, conns) {
			t.Errorf("MCPConnections = %v, want %v", got, conns)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
