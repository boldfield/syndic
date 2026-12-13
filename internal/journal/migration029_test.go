package journal_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
)

// TestMigration029UpgradeLeavesOldRowsAbsent seeds a version-28 database with
// a tool result and a command record, upgrades it through journal.Open, and
// checks that the old rows read back with every new member absent, that the
// append-only triggers still refuse an update or a delete of an old row and of
// a new one, and that the constraints on the new columns hold.
func TestMigration029UpgradeLeavesOldRowsAbsent(t *testing.T) {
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
	if err != nil || len(files) < 29 {
		t.Fatalf("migration files = %v, %v", files, err)
	}
	sort.Strings(files)
	for i, f := range files[:28] {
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
	const sum = "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a" // SHA-256 of "{}"
	for _, stmt := range []string{
		`INSERT INTO runs (id, manifest, manifest_hash) VALUES ('r1', '{}', 'mh')`,
		`INSERT INTO conversations (id, workspace) VALUES ('c1', '/ws')`,
		`INSERT INTO turns (id, run_id, mode, conversation_id) VALUES ('t1', 'r1', 'review', 'c1')`,
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, status)
			VALUES ('a1', 't1', 'author', 'author', 1, '2026-01-01T00:00:00Z', 'completed', 'tool_calls')`,
		`INSERT INTO tool_content (sha256, byte_len, body) VALUES ('` + sum + `', 2, X'7b7d')`,
		`INSERT INTO tool_calls (id, attempt_id, turn_id, participant, call_index, provider_call_id, name, class, args_sha256, recorded_at)
			VALUES ('tc1', 'a1', 't1', 'author', 0, 'call_0', 'read_file', 'read', '` + sum + `', '2026-01-01T00:00:01Z')`,
		`INSERT INTO tool_calls (id, attempt_id, turn_id, participant, call_index, provider_call_id, name, class, args_sha256, recorded_at)
			VALUES ('tc2', 'a1', 't1', 'author', 1, 'call_1', 'bash', 'exec', '` + sum + `', '2026-01-01T00:00:01Z')`,
		`INSERT INTO tool_results (id, tool_call_id, status, result_sha256, result_byte_len, journal_seq, recorded_at)
			VALUES ('tr1', 'tc1', 'executed', '` + sum + `', 2, 9, '2026-01-01T00:00:02Z')`,
		`INSERT INTO referee_decisions (id, tool_call_id, decision, reason, recorded_at)
			VALUES ('rd1', 'tc2', 'allow', 'ok', '2026-01-01T00:00:02Z')`,
		`INSERT INTO exec_calls (tool_call_id, command_sha256, timeout_s_effective, shell, snapshot_version,
				overlay_sha256, modes_sha256, referee_decision_id, sandbox_backend, policy_hash, recorded_at)
			VALUES ('tc2', '` + sum + `', 120, '/bin/bash', 0, 'ov', 'md', 'rd1', 'bwrap', 'ph', '2026-01-01T00:00:03Z')`,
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
		t.Fatalf("upgrade: %v", err)
	}
	defer func() { _ = db.Close() }()
	c := db.Conn()
	var version int
	if err := c.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&version); err != nil || version != 36 {
		t.Fatalf("version = %d, %v; want 35", version, err)
	}

	store := journal.NewStore(db)
	calls, err := store.ToolCallsByTurn("t1", "")
	if err != nil || len(calls) != 2 {
		t.Fatalf("tool calls = %+v, %v", calls, err)
	}
	for _, call := range calls {
		if call.ID != "tc1" {
			continue
		}
		r := call.Result
		if r == nil || r.ID != "tr1" || r.Entered != nil || r.ResultLimit != nil || r.LimitSource != nil {
			t.Fatalf("old result = %+v", r)
		}
	}
	execs, err := store.ExecCallsByTurn("t1")
	if err != nil || len(execs) != 1 || execs[0].TimeoutSEffective != 120 || execs[0].MaxOutputBytesEffective != nil {
		t.Fatalf("old exec call = %+v, %v", execs, err)
	}
	var filled int
	if err := c.QueryRow(`SELECT (SELECT COUNT(*) FROM tool_results WHERE entered IS NOT NULL OR result_limit IS NOT NULL OR limit_source IS NOT NULL)
		+ (SELECT COUNT(*) FROM exec_calls WHERE max_output_bytes_effective IS NOT NULL)`).Scan(&filled); err != nil || filled != 0 {
		t.Fatalf("filled values = %d, %v", filled, err)
	}

	// A row written after the migration.
	for _, stmt := range []string{
		`INSERT INTO tool_calls (id, attempt_id, turn_id, participant, call_index, provider_call_id, name, class, args_sha256, recorded_at)
			VALUES ('tc3', 'a1', 't1', 'author', 2, 'call_2', 'read_file', 'read', '` + sum + `', '2026-01-01T00:00:04Z')`,
		`INSERT INTO tool_results (id, tool_call_id, status, result_sha256, result_byte_len, journal_seq, recorded_at, entered, result_limit, limit_source)
			VALUES ('tr3', 'tc3', 'executed', '` + sum + `', 2, 10, '2026-01-01T00:00:05Z', 1, 4096, 'allowance')`,
	} {
		if _, err := c.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, id := range []string{"tr1", "tr3"} {
		for _, stmt := range []string{
			`UPDATE tool_results SET status = 'error' WHERE id = '` + id + `'`,
			`UPDATE tool_results SET entered = 0 WHERE id = '` + id + `'`,
			`DELETE FROM tool_results WHERE id = '` + id + `'`,
		} {
			if _, err := c.Exec(stmt); err == nil {
				t.Errorf("accepted: %s", stmt)
			}
		}
	}
	for _, stmt := range []string{
		`UPDATE exec_calls SET max_output_bytes_effective = 5 WHERE tool_call_id = 'tc2'`,
		`DELETE FROM exec_calls WHERE tool_call_id = 'tc2'`,
	} {
		if _, err := c.Exec(stmt); err == nil {
			t.Errorf("accepted: %s", stmt)
		}
	}

	// Constraints: null is admitted; other values are not.
	const insertResult = `INSERT INTO tool_results (id, tool_call_id, status, result_sha256, result_byte_len, journal_seq, recorded_at, entered, result_limit, limit_source)
		VALUES (?, ?, 'executed', '` + sum + `', 2, ?, 'now', ?, ?, ?)`
	for i, tc := range []struct {
		entered, limit, source any
		ok                     bool
	}{
		{nil, nil, nil, true},
		{0, 1, "configured", true},
		{1, 4096, "other", false},
		{1, 0, "configured", false},
		{1, -1, "allowance", false},
		{2, 1, "allowance", false},
	} {
		id := string(rune('A' + i))
		if _, err := c.Exec(`INSERT INTO tool_calls (id, attempt_id, turn_id, participant, call_index, provider_call_id, name, class, args_sha256, recorded_at)
			VALUES (?, 'a1', 't1', 'author', ?, ?, 'read_file', 'read', '`+sum+`', 'now')`, id, 10+i, "p"+id); err != nil {
			t.Fatal(err)
		}
		_, err := c.Exec(insertResult, "r"+id, id, 100+i, tc.entered, tc.limit, tc.source)
		if (err == nil) != tc.ok {
			t.Errorf("case %d (%v %v %v): err = %v, want ok = %v", i, tc.entered, tc.limit, tc.source, err, tc.ok)
		}
	}
	for i, tc := range []struct {
		maxOutput any
		ok        bool
	}{
		{nil, true},
		{1, true},
		{65536, true},
		{0, false},
		{-1, false},
	} {
		id := fmt.Sprintf("x%d", i)
		for _, stmt := range []string{
			`INSERT INTO tool_calls (id, attempt_id, turn_id, participant, call_index, provider_call_id, name, class, args_sha256, recorded_at)
				VALUES ('` + id + `', 'a1', 't1', 'author', ` + fmt.Sprint(30+i) + `, 'p` + id + `', 'bash', 'exec', '` + sum + `', 'now')`,
			`INSERT INTO referee_decisions (id, tool_call_id, decision, reason, recorded_at)
				VALUES ('rd` + id + `', '` + id + `', 'allow', 'ok', 'now')`,
		} {
			if _, err := c.Exec(stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
		_, err := c.Exec(`INSERT INTO exec_calls (tool_call_id, command_sha256, timeout_s_effective, shell, snapshot_version,
				overlay_sha256, modes_sha256, referee_decision_id, sandbox_backend, policy_hash, recorded_at, max_output_bytes_effective)
			VALUES (?, '`+sum+`', 1, 's', 0, 'o', 'm', ?, 'b', 'p', 'now', ?)`, id, "rd"+id, tc.maxOutput)
		if (err == nil) != tc.ok {
			t.Errorf("max_output_bytes_effective %v: err = %v, want ok = %v", tc.maxOutput, err, tc.ok)
		}
	}
}

// TestToolRoomMembersRoundTrip records a result and a command with the new
// members and one of each without, and checks the rows read back and the
// events carry the members only where they were recorded.
func TestToolRoomMembersRoundTrip(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildExecCall(t, store)

	entered, limit, source := true, int64(8192), journal.LimitSourceAllowance
	var plain, with journal.ToolResult
	var other string
	err := store.Tx(func(tx *journal.Tx) error {
		c, err := tx.RecordToolCall(f.author, 1, "call_1", "zzz", journal.ToolClassNone, []byte(`{}`))
		if err != nil {
			return err
		}
		other = c.ID
		if plain, err = tx.RecordToolResult(f.call, journal.ToolCallExecuted, []byte("x"), ""); err != nil {
			return err
		}
		with, err = tx.RecordToolResultWith(other, journal.ToolCallError, []byte("e"), "context_limit",
			journal.ToolResultMembers{Entered: &entered, ResultLimit: &limit, LimitSource: &source})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Entered != nil || plain.ResultLimit != nil || plain.LimitSource != nil {
		t.Fatalf("plain result = %+v", plain)
	}
	if with.Entered == nil || !*with.Entered || with.ResultLimit == nil || *with.ResultLimit != limit || with.LimitSource == nil || *with.LimitSource != source {
		t.Fatalf("recorded result = %+v", with)
	}
	calls, err := store.ToolCallsByTurn(f.turn, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		switch c.ID {
		case f.call:
			if r := c.Result; r == nil || r.Entered != nil || r.ResultLimit != nil || r.LimitSource != nil {
				t.Errorf("plain read back = %+v", r)
			}
		case other:
			if r := c.Result; r == nil || r.Entered == nil || !*r.Entered || r.ResultLimit == nil || *r.ResultLimit != limit ||
				r.LimitSource == nil || *r.LimitSource != source {
				t.Errorf("recorded read back = %+v", r)
			}
		}
	}

	bad := journal.LimitSourceAllowance + "x"
	err = store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(other, journal.ToolCallAbandoned, nil, "", journal.ToolResultMembers{LimitSource: &bad})
		return err
	})
	if err == nil {
		t.Error("unknown limit source accepted")
	}

	maxOut := 2000
	err = store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordExecCall(journal.ExecCallInput{
			ToolCallID: f.call, Command: []byte("ls"), TimeoutSEffective: 120, MaxOutputBytesEffective: &maxOut, Shell: "/bin/bash",
			View:              journal.ExecView{SnapshotVersion: 3, OverlaySHA256: "ov", ModesSHA256: "md"},
			RefereeDecisionID: f.decision, SandboxBackend: "bwrap", PolicyHash: "ph",
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	execs, err := store.ExecCallsByTurn(f.turn)
	if err != nil || len(execs) != 1 || execs[0].MaxOutputBytesEffective == nil || *execs[0].MaxOutputBytesEffective != 2000 {
		t.Fatalf("exec calls = %+v, %v", execs, err)
	}

	events, err := store.EventsSince(0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		var m map[string]any
		if err := json.Unmarshal(e.Data, &m); err != nil {
			t.Fatal(err)
		}
		switch {
		case e.Kind == "tool_result" && m["call_id"] == other:
			if m["entered"] != true || m["result_limit"] != float64(8192) || m["limit_source"] != "allowance" {
				t.Errorf("tool_result event = %s", e.Data)
			}
		case e.Kind == "tool_result":
			for _, k := range []string{"entered", "result_limit", "limit_source"} {
				if _, ok := m[k]; ok {
					t.Errorf("plain tool_result event has %s: %s", k, e.Data)
				}
			}
		case e.Kind == "exec_call":
			if m["max_output_bytes_effective"] != float64(2000) {
				t.Errorf("exec_call event = %s", e.Data)
			}
		}
	}
}

// A command recorded without the bound has no such member in its row or event.
func TestExecCallWithoutBoundHasNoMember(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildExecCall(t, store)
	recordExec(t, store, f)
	execs, err := store.ExecCallsByTurn(f.turn)
	if err != nil || len(execs) != 1 || execs[0].MaxOutputBytesEffective != nil {
		t.Fatalf("exec calls = %+v, %v", execs, err)
	}
	events, err := store.EventsSince(0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind != "exec_call" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(e.Data, &m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["max_output_bytes_effective"]; ok {
			t.Errorf("exec_call event has the member: %s", e.Data)
		}
	}
}
