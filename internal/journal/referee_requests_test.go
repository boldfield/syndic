package journal_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// refereeRequest is one request as written and as it must read back.
type refereeRequest struct {
	msgs []transport.Message
	defs []transport.Tool
}

// beginRefereeAttempts creates a turn with n referee attempts.
func beginRefereeAttempts(t *testing.T, store *journal.Store, n int) []string {
	t.Helper()
	var ids []string
	err := store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turn, err := tx.CreateTurn(run, "review", nil)
		if err != nil {
			return err
		}
		for i := 0; i < n; i++ {
			id, err := tx.BeginAttempt(turn, "author", "referee", 1, nil, "")
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// reopen closes db and opens the journal at path again.
func reopen(t *testing.T, db *journal.DB, path string) (*journal.DB, *journal.Store) {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, journal.NewStore(db)
}

func readRefereeRequest(t *testing.T, store *journal.Store, attemptID string) (refereeRequest, bool) {
	t.Helper()
	var got refereeRequest
	var ok bool
	err := store.Tx(func(tx *journal.Tx) error {
		var err error
		got.msgs, got.defs, ok, err = tx.RefereeRequest(attemptID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got, ok
}

// TestRefereeRequestRoundTripAcrossReopen writes the requests of section 5's
// "Recording" cases, closes and reopens the journal, and checks that each
// reads back equal, field for field, to what was written.
func TestRefereeRequestRoundTripAcrossReopen(t *testing.T) {
	readDefs, err := tools.ForGroups([]string{tools.GroupRead}, false)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]refereeRequest{
		"system and user": {
			msgs: []transport.Message{
				{Role: "system", Content: "You judge one proposed call.\n"},
				{Role: "user", Content: "earlier input 1 of 1[5]:\nhello\n\ninput[5]:\nretry\n"},
			},
		},
		"assistant with two calls and two tool messages": {
			msgs: []transport.Message{
				{Role: "system", Content: "You judge one command."},
				{Role: "user", Content: "command[7]:\nmake ok"},
				{Role: "assistant", Content: "", ToolCalls: []transport.ToolCall{
					{ID: "call_b", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: `{ "path" :"Makefile",  "limit":10 }`}},
					{ID: "call_a", Type: "function", Function: transport.ToolCallFunction{Name: "list_dir", Arguments: `{"path":"."}`}},
				}},
				{Role: "tool", ToolCallID: "call_b", Content: "<<fence-1f2e>>\nall:\n<<fence-1f2e>>"},
				{Role: "tool", ToolCallID: "call_a", Content: "<<fence-9a0b>>\nMakefile\n<<fence-9a0b>>"},
			},
			defs: readDefs,
		},
		"every engine definition": {
			msgs: []transport.Message{{Role: "user", Content: "x"}},
			defs: tools.All(),
		},
		"empty call list kept apart from none": {
			msgs: []transport.Message{
				{Role: "assistant", Content: "thinking", ToolCalls: []transport.ToolCall{}},
				{Role: "user", Content: ""},
			},
		},
	}
	names := make([]string, 0, len(cases))
	for name := range cases {
		names = append(names, name)
	}
	sort.Strings(names)

	path := filepath.Join(t.TempDir(), "referee.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := journal.NewStore(db)
	ids := beginRefereeAttempts(t, store, len(names))
	err = store.Tx(func(tx *journal.Tx) error {
		for i, name := range names {
			if err := tx.WriteRefereeRequest(ids[i], cases[name].msgs, cases[name].defs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	_, store = reopen(t, db, path)
	for i, name := range names {
		want := cases[name]
		got, ok := readRefereeRequest(t, store, ids[i])
		if !ok {
			t.Fatalf("%s: no record", name)
		}
		if !reflect.DeepEqual(got.msgs, want.msgs) {
			t.Errorf("%s: messages\n%#v\nwant\n%#v", name, got.msgs, want.msgs)
		}
		if !reflect.DeepEqual(got.defs, want.defs) {
			t.Errorf("%s: definitions\n%#v\nwant\n%#v", name, got.defs, want.defs)
		}
	}

	// The engine's definitions carry Go types JSON does not: an int bound and
	// a []string of required names. They read back as those types.
	got, _ := readRefereeRequest(t, store, ids[indexOf(names, "every engine definition")])
	readFile := got.defs[0].Function.Parameters
	if _, isInt := readFile["properties"].(map[string]interface{})["offset"].(map[string]interface{})["minimum"].(int); !isInt {
		t.Errorf("read_file offset minimum is %T, want int", readFile["properties"].(map[string]interface{})["offset"].(map[string]interface{})["minimum"])
	}
	if _, isStrings := readFile["required"].([]string); !isStrings {
		t.Errorf("read_file required is %T, want []string", readFile["required"])
	}
	// What is hashed is the engine's canonical JSON of the definitions.
	canonical, err := transport.CanonicalToolsJSON(got.defs)
	if err != nil || string(canonical) != string(tools.CanonicalJSON()) {
		t.Errorf("canonical JSON of the rebuilt definitions differs from the engine's: %v", err)
	}
}

func indexOf(xs []string, x string) int {
	for i, s := range xs {
		if s == x {
			return i
		}
	}
	return -1
}

// TestRefereeRequestNoDefinitions checks that a request with no tool
// definitions records their absence and reads back with none.
func TestRefereeRequestNoDefinitions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "referee.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := journal.NewStore(db)
	ids := beginRefereeAttempts(t, store, 2)
	msgs := []transport.Message{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}}
	err = store.Tx(func(tx *journal.Tx) error {
		if err := tx.WriteRefereeRequest(ids[0], msgs, nil); err != nil {
			return err
		}
		return tx.WriteRefereeRequest(ids[1], msgs, []transport.Tool{})
	})
	if err != nil {
		t.Fatal(err)
	}
	db, store = reopen(t, db, path)
	for _, id := range ids {
		got, ok := readRefereeRequest(t, store, id)
		if !ok || got.defs != nil || !reflect.DeepEqual(got.msgs, msgs) {
			t.Fatalf("request = %#v, ok %v; want the messages and no definitions", got, ok)
		}
		var toolsSHA, valuesSHA sql.NullString
		if err := db.Conn().QueryRow(`SELECT tools_sha256, tools_values_sha256 FROM referee_requests WHERE attempt_id = ?`, id).
			Scan(&toolsSHA, &valuesSHA); err != nil {
			t.Fatal(err)
		}
		if toolsSHA.Valid || valuesSHA.Valid {
			t.Errorf("absence not recorded: %v, %v", toolsSHA, valuesSHA)
		}
	}
}

// TestRefereeRequestSharedContentStoredOnce writes two attempts whose
// requests share their contents, arguments and definitions, and checks that
// each distinct value is held once in the content store and both read back.
func TestRefereeRequestSharedContentStoredOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "referee.db")
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := journal.NewStore(db)
	ids := beginRefereeAttempts(t, store, 2)
	system := "a system prompt shared by both attempts"
	args := `{"path": "shared"}`
	msgs := []transport.Message{
		{Role: "system", Content: system},
		{Role: "assistant", ToolCalls: []transport.ToolCall{{ID: "c1", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: args}}}},
		{Role: "tool", ToolCallID: "c1", Content: system},
	}
	defs := tools.All()
	err = store.Tx(func(tx *journal.Tx) error {
		for _, id := range ids {
			if err := tx.WriteRefereeRequest(id, msgs, defs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	db, store = reopen(t, db, path)
	for _, id := range ids {
		got, ok := readRefereeRequest(t, store, id)
		if !ok || !reflect.DeepEqual(got.msgs, msgs) || !reflect.DeepEqual(got.defs, defs) {
			t.Fatalf("attempt %s request = %#v, ok %v", id, got, ok)
		}
	}
	// system, "" (the assistant's content), args, the canonical definitions
	// and the record of their values: five distinct values.
	var held, refs int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM tool_content`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 5 {
		t.Errorf("content store holds %d values, want 5", held)
	}
	for _, body := range []string{system, args, string(tools.CanonicalJSON())} {
		if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM tool_content WHERE sha256 = ?`, shaBytes([]byte(body))).Scan(&refs); err != nil || refs != 1 {
			t.Errorf("%.30q held %d times, %v; want once", body, refs, err)
		}
	}
	var toolsSHA string
	if err := db.Conn().QueryRow(`SELECT DISTINCT tools_sha256 FROM referee_requests`).Scan(&toolsSHA); err != nil {
		t.Fatal(err)
	}
	if toolsSHA != tools.DefinitionsHash() {
		t.Errorf("tools_sha256 = %s, want the definitions hash %s", toolsSHA, tools.DefinitionsHash())
	}
}

// TestRefereeRequestWrittenOnceAndImmutable checks that a second record for
// an attempt is refused, that the rows cannot be changed or removed, and that
// only a referee attempt takes a record.
func TestRefereeRequestWrittenOnceAndImmutable(t *testing.T) {
	db, err := journal.Open(filepath.Join(t.TempDir(), "referee.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	ids := beginRefereeAttempts(t, store, 1)
	msgs := []transport.Message{
		{Role: "user", Content: "u"},
		{Role: "assistant", ToolCalls: []transport.ToolCall{{ID: "c", Type: "function", Function: transport.ToolCallFunction{Name: "n", Arguments: "{}"}}}},
	}
	if err := store.Tx(func(tx *journal.Tx) error { return tx.WriteRefereeRequest(ids[0], msgs, tools.All()) }); err != nil {
		t.Fatal(err)
	}
	err = store.Tx(func(tx *journal.Tx) error { return tx.WriteRefereeRequest(ids[0], msgs[:1], nil) })
	if err == nil || !strings.Contains(err.Error(), "already written") {
		t.Fatalf("second write = %v; want refused", err)
	}
	for _, stmt := range []string{
		`UPDATE referee_requests SET message_count = 3`,
		`DELETE FROM referee_requests`,
		`UPDATE referee_request_messages SET role = 'system'`,
		`DELETE FROM referee_request_messages`,
		`UPDATE referee_request_tool_calls SET name = 'other'`,
		`DELETE FROM referee_request_tool_calls`,
	} {
		if _, err := db.Conn().Exec(stmt); err == nil || !strings.Contains(err.Error(), "immutable") {
			t.Errorf("%s: %v; want refused as immutable", stmt, err)
		}
	}
	if got, ok := readRefereeRequest(t, store, ids[0]); !ok || !reflect.DeepEqual(got.msgs, msgs) {
		t.Fatalf("record changed: %#v, %v", got, ok)
	}

	err = store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turn, err := tx.CreateTurn(run, "review", nil)
		if err != nil {
			return err
		}
		author, err := tx.BeginAttempt(turn, "author", "author", 1, nil, "")
		if err != nil {
			return err
		}
		if err := tx.WriteRefereeRequest(author, msgs, nil); err == nil {
			t.Error("an author attempt took a referee request record")
		}
		if err := tx.WriteRefereeRequest("no-such-attempt", msgs, nil); err == nil {
			t.Error("an unknown attempt took a referee request record")
		}
		if _, _, ok, err := tx.RefereeRequest(author); err != nil || ok {
			t.Errorf("author attempt record: ok=%v err=%v; want none", ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestRefereeRequestRefusesInexactValue checks that a definition holding a
// value the record cannot rebuild with its type is refused, not narrowed.
func TestRefereeRequestRefusesInexactValue(t *testing.T) {
	db, err := journal.Open(filepath.Join(t.TempDir(), "referee.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	ids := beginRefereeAttempts(t, store, 1)
	defs := []transport.Tool{{Type: "function", Function: transport.ToolFunction{
		Name:       "odd",
		Parameters: map[string]interface{}{"enum": []int{1, 2}},
	}}}
	err = store.Tx(func(tx *journal.Tx) error {
		return tx.WriteRefereeRequest(ids[0], []transport.Message{{Role: "user", Content: "u"}}, defs)
	})
	if err == nil || !strings.Contains(err.Error(), "cannot be recorded exactly") {
		t.Fatalf("write = %v; want refused", err)
	}
	if _, ok := readRefereeRequest(t, store, ids[0]); ok {
		t.Fatal("a refused write left a record")
	}
}

// TestMigration028OldJournalHasNoRefereeRequest applies migrations 1-27 by
// hand, seeds a referee attempt, upgrades through journal.Open, and checks
// that the attempt reads as having no record, without an error.
func TestMigration028OldJournalHasNoRefereeRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`CREATE TABLE schema_version (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("migrations/0*.sql")
	if err != nil || len(files) < 28 {
		t.Fatalf("migration files = %v, %v", files, err)
	}
	sort.Strings(files)
	for i, f := range files[:27] {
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
		`INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, state, status, text)
			VALUES ('a1', 't1', 'author', 'referee', 1, '2026-01-01T00:00:00Z', 'completed', 'complete', 'ALLOW')`,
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
	got, ok := readRefereeRequest(t, journal.NewStore(db), "a1")
	if ok || got.msgs != nil || got.defs != nil {
		t.Fatalf("old attempt has a record: %#v", got)
	}
}
