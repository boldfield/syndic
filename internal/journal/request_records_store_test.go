package journal_test

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

func requestRecordTools() []transport.Tool {
	return []transport.Tool{{Type: "function", Function: transport.ToolFunction{
		Name: "read_file", Description: "Read <a> & b",
		Parameters: map[string]interface{}{
			"type":     "object",
			"required": []interface{}{"path"},
			"properties": map[string]interface{}{
				"path":  map[string]interface{}{"type": "string"},
				"limit": map[string]interface{}{"type": "integer", "minimum": float64(1)},
			},
		},
	}}}
}

// writeRequestRecords opens a journal at path, writes one record per request
// for fresh attempts and returns the attempt ids.
func writeRequestRecords(t *testing.T, path string, reqs []requestRecordCase) []string {
	t.Helper()
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := journal.NewStore(db)
	var ids []string
	err = store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun([]byte(`{}`))
		if err != nil {
			return err
		}
		turn, err := tx.CreateTurn(run, "review", nil)
		if err != nil {
			return err
		}
		for _, r := range reqs {
			id, err := tx.BeginAttempt(turn, "referee", "referee", 1, nil, "")
			if err != nil {
				return err
			}
			if err := tx.WriteRequestRecord(id, r.messages, r.tools); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return ids
}

type requestRecordCase struct {
	name     string
	messages []transport.Message
	tools    []transport.Tool
}

func TestRequestRecordRoundTripAfterReopen(t *testing.T) {
	cases := []requestRecordCase{
		{name: "system and user", messages: []transport.Message{
			{Role: "system", Content: "You are a referee."},
			{Role: "user", Content: "decide\n  this "},
		}, tools: requestRecordTools()},
		{name: "empty assistant with two calls", messages: []transport.Message{
			{Role: "system", Content: "s"},
			{Role: "user", Content: "u"},
			{Role: "assistant", Content: "", ToolCalls: []transport.ToolCall{
				{ID: "call_b", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: `{ "path" :"a.go",  "limit":1 }`}},
				{ID: "call_a", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: `not json at all`}},
			}},
			{Role: "tool", Content: "fenced result a", ToolCallID: "call_b"},
			{Role: "tool", Content: "fenced result b", ToolCallID: "call_a"},
		}, tools: requestRecordTools()},
		{name: "no tool definitions", messages: []transport.Message{{Role: "user", Content: "u"}}},
	}
	path := filepath.Join(t.TempDir(), "j.db")
	ids := writeRequestRecords(t, path, cases)

	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	for i, c := range cases {
		msgs, tools, ok, err := store.RequestRecord(ids[i])
		if err != nil || !ok {
			t.Fatalf("%s: ok=%v err=%v", c.name, ok, err)
		}
		if !reflect.DeepEqual(msgs, c.messages) {
			t.Errorf("%s: messages = %#v, want %#v", c.name, msgs, c.messages)
		}
		if !reflect.DeepEqual(tools, c.tools) {
			t.Errorf("%s: tools = %#v, want %#v", c.name, tools, c.tools)
		}
	}
}

func TestRequestRecordSharedContentStoredOnce(t *testing.T) {
	shared := []transport.Message{{Role: "system", Content: "shared system text"}, {Role: "user", Content: "shared user text"}}
	path := filepath.Join(t.TempDir(), "j.db")
	ids := writeRequestRecords(t, path, []requestRecordCase{
		{messages: shared, tools: requestRecordTools()},
		{messages: shared, tools: requestRecordTools()},
	})
	db, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store := journal.NewStore(db)
	for _, id := range ids {
		msgs, tools, ok, err := store.RequestRecord(id)
		if err != nil || !ok || !reflect.DeepEqual(msgs, shared) || !reflect.DeepEqual(tools, requestRecordTools()) {
			t.Fatalf("attempt %s: %v %v %v %v", id, msgs, tools, ok, err)
		}
	}
	var n int
	for _, body := range []string{"shared system text", "shared user text"} {
		if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM tool_content WHERE body = ?`, []byte(body)).Scan(&n); err != nil || n != 1 {
			t.Errorf("content %q stored %d times, %v; want once", body, n, err)
		}
	}
	if err := db.Conn().QueryRow(`SELECT COUNT(DISTINCT tools_sha256) FROM request_records`).Scan(&n); err != nil || n != 1 {
		t.Errorf("distinct tool definition hashes = %d, %v; want 1", n, err)
	}
}

func TestRequestRecordWrittenOnceAndImmutable(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	msgs := []transport.Message{{Role: "user", Content: "u"}, {Role: "assistant", ToolCalls: []transport.ToolCall{
		{ID: "c1", Type: "function", Function: transport.ToolCallFunction{Name: "read_file", Arguments: "{}"}}}}}
	if err := store.WriteRequestRecord(f.author, msgs, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteRequestRecord(f.author, msgs, nil); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Errorf("second write error = %v, want already recorded", err)
	}
	if err := store.WriteRequestRecord("no-such-attempt", msgs, nil); err == nil {
		t.Error("write for unknown attempt succeeded")
	}
	for _, stmt := range []string{
		`UPDATE request_records SET tools_sha256 = NULL`,
		`DELETE FROM request_records`,
		`UPDATE request_messages SET role = 'x'`,
		`DELETE FROM request_messages`,
		`UPDATE request_message_calls SET name = 'x'`,
		`DELETE FROM request_message_calls`,
	} {
		if _, err := db.Conn().Exec(stmt); err == nil || !strings.Contains(err.Error(), "immutable") {
			t.Errorf("%s: err = %v, want immutable", stmt, err)
		}
	}
}

func TestRequestRecordAbsentIsNotAnError(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	f := buildToolsTurn(t, store)
	msgs, tools, ok, err := store.RequestRecord(f.author)
	if err != nil || ok || msgs != nil || tools != nil {
		t.Errorf("attempt with no record: %v %v ok=%v err=%v", msgs, tools, ok, err)
	}
}
