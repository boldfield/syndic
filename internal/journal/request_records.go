package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/boldfield/syndic/internal/transport"
)

// ErrRequestRecorded is returned by WriteRequestRecord for an attempt that
// already has a request record: a record is written once.
var ErrRequestRecorded = errors.New("request already recorded for attempt")

// WriteRequestRecord stores the complete request of an attempt (v5 addendum 2
// section 4): every message in order with every field, and the tool
// definitions as the SHA-256 of their canonical JSON, whose bytes go in the
// content store, or a recorded absence when there are none. Content and
// argument strings are held by SHA-256 in the content store, so a content
// already stored is not stored twice. The record is immutable.
func (tx *Tx) WriteRequestRecord(attemptID string, messages []transport.Message, tools []transport.Tool) error {
	var n int
	if err := tx.tx.QueryRow(`SELECT COUNT(*) FROM attempts WHERE id = ?`, attemptID).Scan(&n); err != nil {
		return fmt.Errorf("query attempt: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("attempt %q not found", attemptID)
	}
	if err := tx.tx.QueryRow(`SELECT COUNT(*) FROM request_records WHERE attempt_id = ?`, attemptID).Scan(&n); err != nil {
		return fmt.Errorf("query request record: %w", err)
	}
	if n > 0 {
		return fmt.Errorf("attempt %q: %w", attemptID, ErrRequestRecorded)
	}
	var toolsSHA any
	if len(tools) > 0 {
		canon, err := transport.CanonicalToolsJSON(tools)
		if err != nil {
			return fmt.Errorf("encode tool definitions: %w", err)
		}
		sum, err := tx.StoreContent(canon)
		if err != nil {
			return err
		}
		toolsSHA = sum
	}
	if _, err := tx.tx.Exec(`INSERT INTO request_records (attempt_id, tools_sha256, recorded_at) VALUES (?, ?, ?)`,
		attemptID, toolsSHA, nowStamp()); err != nil {
		return fmt.Errorf("insert request record: %w", err)
	}
	for i, m := range messages {
		content, err := tx.StoreContent([]byte(m.Content))
		if err != nil {
			return err
		}
		if _, err := tx.tx.Exec(`
			INSERT INTO request_messages (attempt_id, position, role, content_sha256, tool_call_id)
			VALUES (?, ?, ?, ?, ?)
		`, attemptID, i, m.Role, content, m.ToolCallID); err != nil {
			return fmt.Errorf("insert request message %d: %w", i, err)
		}
		for j, c := range m.ToolCalls {
			args, err := tx.StoreContent([]byte(c.Function.Arguments))
			if err != nil {
				return err
			}
			if _, err := tx.tx.Exec(`
				INSERT INTO request_message_calls (attempt_id, position, call_index, call_id, call_type, name, arguments_sha256)
				VALUES (?, ?, ?, ?, ?, ?, ?)
			`, attemptID, i, j, c.ID, c.Type, c.Function.Name, args); err != nil {
				return fmt.Errorf("insert request message %d call %d: %w", i, j, err)
			}
		}
	}
	return nil
}

// RequestRecord rebuilds the messages and tool definitions written for an
// attempt. ok is false, with no error, when the attempt has no record, as for
// every attempt journaled before migration 028. A request with no definitions
// reads back with nil tools. Definitions are returned in canonical-decoded
// form: Go cannot be recovered from JSON, so schema numbers read back as
// float64 and arrays as []interface{} whatever Go types were written. The
// contract is equality over the canonical JSON (transport.CanonicalToolsJSON),
// which is byte-identical to that of the definitions written and so has the
// same hash.
func (tx *Tx) RequestRecord(attemptID string) (messages []transport.Message, tools []transport.Tool, ok bool, err error) {
	var toolsSHA sql.NullString
	err = tx.tx.QueryRow(`SELECT tools_sha256 FROM request_records WHERE attempt_id = ?`, attemptID).Scan(&toolsSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("query request record: %w", err)
	}
	if toolsSHA.Valid {
		body, err := tx.Content(toolsSHA.String)
		if err != nil {
			return nil, nil, false, err
		}
		var defs []struct {
			Type     string `json:"type"`
			Function struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			} `json:"function"`
		}
		if err := json.Unmarshal(body, &defs); err != nil {
			return nil, nil, false, fmt.Errorf("decode tool definitions: %w", err)
		}
		for _, d := range defs {
			tools = append(tools, transport.Tool{Type: d.Type, Function: transport.ToolFunction{
				Name: d.Function.Name, Description: d.Function.Description, Parameters: d.Function.Parameters,
			}})
		}
	}

	rows, err := tx.tx.Query(`
		SELECT m.position, m.role, m.tool_call_id, c.body
		FROM request_messages m JOIN tool_content c ON c.sha256 = m.content_sha256
		WHERE m.attempt_id = ? ORDER BY m.position
	`, attemptID)
	if err != nil {
		return nil, nil, false, fmt.Errorf("query request messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pos int
		var m transport.Message
		var body []byte
		if err := rows.Scan(&pos, &m.Role, &m.ToolCallID, &body); err != nil {
			return nil, nil, false, fmt.Errorf("scan request message: %w", err)
		}
		m.Content = string(body)
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, false, fmt.Errorf("query request messages: %w", err)
	}

	calls, err := tx.tx.Query(`
		SELECT k.position, k.call_id, k.call_type, k.name, c.body
		FROM request_message_calls k JOIN tool_content c ON c.sha256 = k.arguments_sha256
		WHERE k.attempt_id = ? ORDER BY k.position, k.call_index
	`, attemptID)
	if err != nil {
		return nil, nil, false, fmt.Errorf("query request calls: %w", err)
	}
	defer func() { _ = calls.Close() }()
	for calls.Next() {
		var pos int
		var c transport.ToolCall
		var args []byte
		if err := calls.Scan(&pos, &c.ID, &c.Type, &c.Function.Name, &args); err != nil {
			return nil, nil, false, fmt.Errorf("scan request call: %w", err)
		}
		c.Function.Arguments = string(args)
		if pos < 0 || pos >= len(messages) {
			return nil, nil, false, fmt.Errorf("request call at position %d has no message", pos)
		}
		messages[pos].ToolCalls = append(messages[pos].ToolCalls, c)
	}
	if err := calls.Err(); err != nil {
		return nil, nil, false, fmt.Errorf("query request calls: %w", err)
	}
	return messages, tools, true, nil
}

// WriteRequestRecord writes the request record of an attempt in its own
// transaction.
func (s *Store) WriteRequestRecord(attemptID string, messages []transport.Message, tools []transport.Tool) error {
	return s.Tx(func(tx *Tx) error { return tx.WriteRequestRecord(attemptID, messages, tools) })
}

// RequestRecord reads the request record of an attempt in its own transaction.
func (s *Store) RequestRecord(attemptID string) (messages []transport.Message, tools []transport.Tool, ok bool, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		messages, tools, ok, txErr = tx.RequestRecord(attemptID)
		return txErr
	})
	return messages, tools, ok, err
}
