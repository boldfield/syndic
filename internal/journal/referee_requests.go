package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/boldfield/syndic/internal/transport"
)

// refereePhase is the phase of a referee attempt. With the selector's
// (PhaseSelector), it is the phase of an attempt whose request is recorded.
const refereePhase = "referee"

// WriteRefereeRequest records the request of a referee attempt (v5 addendum 2
// section 4, "The request is stored"): every message in order with every
// field it has, and the tool definitions. Contents and argument strings are
// held by SHA-256 in the content store, so a value already stored is not
// stored again.
//
// The definitions are recorded twice over, both in the content store: as the
// engine's canonical JSON (transport.CanonicalToolsJSON), whose SHA-256 is the
// hash of what was sent, and as a record of their Go values, from which
// RefereeRequest rebuilds them with the same types (an int schema bound stays
// an int, a []string stays a []string), which JSON does not carry. A request
// with no definitions records their absence. A definition holding a value of
// a type the record cannot rebuild exactly is refused.
//
// The record is written once: a second write for the same attempt is refused.
// The attempt must exist and be a referee attempt, and the request must have
// at least one message.
func (tx *Tx) WriteRefereeRequest(attemptID string, msgs []transport.Message, defs []transport.Tool) error {
	if len(msgs) == 0 {
		return fmt.Errorf("referee request of attempt %q has no messages", attemptID)
	}
	var phase string
	err := tx.tx.QueryRow(`SELECT phase FROM attempts WHERE id = ?`, attemptID).Scan(&phase)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("attempt %q not found", attemptID)
	}
	if err != nil {
		return fmt.Errorf("query attempt: %w", err)
	}
	if phase != refereePhase && phase != PhaseSelector {
		return fmt.Errorf("attempt %q is a %s attempt, not a referee attempt", attemptID, phase)
	}
	var n int
	if err := tx.tx.QueryRow(`SELECT COUNT(*) FROM referee_requests WHERE attempt_id = ?`, attemptID).Scan(&n); err != nil {
		return fmt.Errorf("query referee request: %w", err)
	}
	if n > 0 {
		return fmt.Errorf("referee request of attempt %q already written", attemptID)
	}

	var toolsSHA, valuesSHA sql.NullString
	if len(defs) > 0 {
		canonical, err := transport.CanonicalToolsJSON(defs)
		if err != nil {
			return fmt.Errorf("encode tool definitions: %w", err)
		}
		values, err := encodeToolValues(defs)
		if err != nil {
			return fmt.Errorf("record tool definitions: %w", err)
		}
		sum, err := tx.StoreContent(canonical)
		if err != nil {
			return err
		}
		toolsSHA = sql.NullString{String: sum, Valid: true}
		if sum, err = tx.StoreContent(values); err != nil {
			return err
		}
		valuesSHA = sql.NullString{String: sum, Valid: true}
	}
	if _, err := tx.tx.Exec(`
		INSERT INTO referee_requests (attempt_id, message_count, tools_sha256, tools_values_sha256, recorded_at)
		VALUES (?, ?, ?, ?, ?)
	`, attemptID, len(msgs), toolsSHA, valuesSHA, nowStamp()); err != nil {
		return fmt.Errorf("insert referee request: %w", err)
	}

	for i, m := range msgs {
		contentSHA, err := tx.StoreContent([]byte(m.Content))
		if err != nil {
			return err
		}
		var callCount sql.NullInt64
		if m.ToolCalls != nil {
			callCount = sql.NullInt64{Int64: int64(len(m.ToolCalls)), Valid: true}
		}
		if _, err := tx.tx.Exec(`
			INSERT INTO referee_request_messages (attempt_id, position, role, content_sha256, tool_call_id, tool_call_count)
			VALUES (?, ?, ?, ?, ?, ?)
		`, attemptID, i, m.Role, contentSHA, m.ToolCallID, callCount); err != nil {
			return fmt.Errorf("insert referee request message %d: %w", i, err)
		}
		for j, c := range m.ToolCalls {
			argsSHA, err := tx.StoreContent([]byte(c.Function.Arguments))
			if err != nil {
				return err
			}
			if _, err := tx.tx.Exec(`
				INSERT INTO referee_request_tool_calls (attempt_id, message_position, position, provider_call_id, type, name, arguments_sha256)
				VALUES (?, ?, ?, ?, ?, ?, ?)
			`, attemptID, i, j, c.ID, c.Type, c.Function.Name, argsSHA); err != nil {
				return fmt.Errorf("insert referee request tool call %d of message %d: %w", j, i, err)
			}
		}
	}
	return nil
}

// RefereeRequest rebuilds the request recorded for a referee attempt: the
// messages and the tool definitions, equal field for field to what was
// written. A message written with a nil ToolCalls reads back nil and one
// written with an empty, non-nil list reads back empty. A request recorded
// with no definitions reads back nil definitions.
//
// ok is false, with no error, when the attempt has no record: an attempt that
// was not a referee's, one whose request was never written, and every attempt
// of a journal written before the record existed. An unknown attempt is an
// error.
func (tx *Tx) RefereeRequest(attemptID string) (msgs []transport.Message, defs []transport.Tool, ok bool, err error) {
	var n int
	if err := tx.tx.QueryRow(`SELECT COUNT(*) FROM attempts WHERE id = ?`, attemptID).Scan(&n); err != nil {
		return nil, nil, false, fmt.Errorf("query attempt: %w", err)
	}
	if n == 0 {
		return nil, nil, false, fmt.Errorf("attempt %q not found", attemptID)
	}
	var count int
	var toolsSHA, valuesSHA sql.NullString
	err = tx.tx.QueryRow(`SELECT message_count, tools_sha256, tools_values_sha256 FROM referee_requests WHERE attempt_id = ?`,
		attemptID).Scan(&count, &toolsSHA, &valuesSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("query referee request: %w", err)
	}

	msgs, err = tx.refereeRequestMessages(attemptID, count)
	if err != nil {
		return nil, nil, false, err
	}

	if toolsSHA.Valid {
		values, err := tx.Content(valuesSHA.String)
		if err != nil {
			return nil, nil, false, err
		}
		if defs, err = decodeToolValues(values); err != nil {
			return nil, nil, false, fmt.Errorf("referee request of attempt %q: %w", attemptID, err)
		}
		canonical, err := transport.CanonicalToolsJSON(defs)
		if err != nil {
			return nil, nil, false, fmt.Errorf("encode rebuilt tool definitions: %w", err)
		}
		if computeSHA256(canonical) != toolsSHA.String {
			return nil, nil, false, fmt.Errorf("referee request of attempt %q: rebuilt tool definitions do not hash to %s", attemptID, toolsSHA.String)
		}
	}
	return msgs, defs, true, nil
}

// refereeRequestMessages reads the count messages of a recorded request with
// their tool calls, in order.
func (tx *Tx) refereeRequestMessages(attemptID string, count int) ([]transport.Message, error) {
	type messageRow struct {
		role, contentSHA, toolCallID string
		callCount                    sql.NullInt64
	}
	rows, err := tx.tx.Query(`
		SELECT role, content_sha256, tool_call_id, tool_call_count FROM referee_request_messages
		WHERE attempt_id = ? ORDER BY position
	`, attemptID)
	if err != nil {
		return nil, fmt.Errorf("query referee request messages: %w", err)
	}
	var mrows []messageRow
	for rows.Next() {
		var r messageRow
		if err := rows.Scan(&r.role, &r.contentSHA, &r.toolCallID, &r.callCount); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan referee request message: %w", err)
		}
		mrows = append(mrows, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(mrows) != count {
		return nil, fmt.Errorf("referee request of attempt %q has %d messages, want %d", attemptID, len(mrows), count)
	}

	type callRow struct {
		message                int
		id, typ, name, argsSHA string
	}
	rows, err = tx.tx.Query(`
		SELECT message_position, provider_call_id, type, name, arguments_sha256 FROM referee_request_tool_calls
		WHERE attempt_id = ? ORDER BY message_position, position
	`, attemptID)
	if err != nil {
		return nil, fmt.Errorf("query referee request tool calls: %w", err)
	}
	var crows []callRow
	for rows.Next() {
		var r callRow
		if err := rows.Scan(&r.message, &r.id, &r.typ, &r.name, &r.argsSHA); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan referee request tool call: %w", err)
		}
		crows = append(crows, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	msgs := make([]transport.Message, len(mrows))
	for i, r := range mrows {
		content, err := tx.Content(r.contentSHA)
		if err != nil {
			return nil, err
		}
		msgs[i] = transport.Message{Role: r.role, Content: string(content), ToolCallID: r.toolCallID}
		if r.callCount.Valid {
			msgs[i].ToolCalls = make([]transport.ToolCall, 0, r.callCount.Int64)
		}
	}
	for _, r := range crows {
		if r.message < 0 || r.message >= len(msgs) || msgs[r.message].ToolCalls == nil {
			return nil, fmt.Errorf("referee request of attempt %q has a tool call of message %d, which carries none", attemptID, r.message)
		}
		args, err := tx.Content(r.argsSHA)
		if err != nil {
			return nil, err
		}
		msgs[r.message].ToolCalls = append(msgs[r.message].ToolCalls, transport.ToolCall{
			ID:       r.id,
			Type:     r.typ,
			Function: transport.ToolCallFunction{Name: r.name, Arguments: string(args)},
		})
	}
	for i, r := range mrows {
		if r.callCount.Valid && int64(len(msgs[i].ToolCalls)) != r.callCount.Int64 {
			return nil, fmt.Errorf("referee request of attempt %q message %d has %d tool calls, want %d",
				attemptID, i, len(msgs[i].ToolCalls), r.callCount.Int64)
		}
	}
	return msgs, nil
}

// toolValues is the record of one definition's Go values.
type toolValues struct {
	Type        string      `json:"type"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Parameters  taggedValue `json:"parameters"`
}

// taggedValue records one value of a definition's schema with its Go type, so
// that it is rebuilt as the same type. T names the type; V holds the value,
// with numbers written as decimal strings so that none is rounded, and null
// for a nil map or slice. The untyped nil has T "nil" and no V.
type taggedValue struct {
	T string          `json:"t"`
	V json.RawMessage `json:"v,omitempty"`
}

// The type names of a tagged value.
const (
	tagNil     = "nil"
	tagString  = "string"
	tagBool    = "bool"
	tagInt     = "int"
	tagInt8    = "int8"
	tagInt16   = "int16"
	tagInt32   = "int32"
	tagInt64   = "int64"
	tagUint    = "uint"
	tagUint8   = "uint8"
	tagUint16  = "uint16"
	tagUint32  = "uint32"
	tagUint64  = "uint64"
	tagFloat32 = "float32"
	tagFloat64 = "float64"
	tagNumber  = "json.Number"
	tagMap     = "map[string]interface{}"
	tagSlice   = "[]interface{}"
	tagStrings = "[]string"
)

// encodeToolValues records defs' Go values. Map keys are written sorted, so
// equal definitions give equal bytes.
func encodeToolValues(defs []transport.Tool) ([]byte, error) {
	out := make([]toolValues, 0, len(defs))
	for i, d := range defs {
		params, err := tagValue(d.Function.Parameters)
		if err != nil {
			return nil, fmt.Errorf("definition %d (%s): %w", i, d.Function.Name, err)
		}
		out = append(out, toolValues{Type: d.Type, Name: d.Function.Name, Description: d.Function.Description, Parameters: params})
	}
	return json.Marshal(out)
}

// decodeToolValues rebuilds the definitions recorded by encodeToolValues.
func decodeToolValues(b []byte) ([]transport.Tool, error) {
	var recs []toolValues
	if err := json.Unmarshal(b, &recs); err != nil {
		return nil, fmt.Errorf("decode tool definitions: %w", err)
	}
	defs := make([]transport.Tool, 0, len(recs))
	for i, r := range recs {
		if r.Parameters.T != tagMap {
			return nil, fmt.Errorf("definition %d parameters are a %s, not a map", i, r.Parameters.T)
		}
		v, err := untagValue(r.Parameters)
		if err != nil {
			return nil, fmt.Errorf("definition %d (%s): %w", i, r.Name, err)
		}
		defs = append(defs, transport.Tool{
			Type: r.Type,
			Function: transport.ToolFunction{
				Name:        r.Name,
				Description: r.Description,
				Parameters:  v.(map[string]interface{}),
			},
		})
	}
	return defs, nil
}

func tagValue(v interface{}) (taggedValue, error) {
	marshal := func(t string, x interface{}) (taggedValue, error) {
		b, err := json.Marshal(x)
		if err != nil {
			return taggedValue{}, err
		}
		return taggedValue{T: t, V: b}, nil
	}
	switch x := v.(type) {
	case nil:
		return taggedValue{T: tagNil}, nil
	case string:
		return marshal(tagString, x)
	case bool:
		return marshal(tagBool, x)
	case int:
		return marshal(tagInt, strconv.FormatInt(int64(x), 10))
	case int8:
		return marshal(tagInt8, strconv.FormatInt(int64(x), 10))
	case int16:
		return marshal(tagInt16, strconv.FormatInt(int64(x), 10))
	case int32:
		return marshal(tagInt32, strconv.FormatInt(int64(x), 10))
	case int64:
		return marshal(tagInt64, strconv.FormatInt(x, 10))
	case uint:
		return marshal(tagUint, strconv.FormatUint(uint64(x), 10))
	case uint8:
		return marshal(tagUint8, strconv.FormatUint(uint64(x), 10))
	case uint16:
		return marshal(tagUint16, strconv.FormatUint(uint64(x), 10))
	case uint32:
		return marshal(tagUint32, strconv.FormatUint(uint64(x), 10))
	case uint64:
		return marshal(tagUint64, strconv.FormatUint(x, 10))
	case float32:
		return marshal(tagFloat32, strconv.FormatFloat(float64(x), 'g', -1, 32))
	case float64:
		return marshal(tagFloat64, strconv.FormatFloat(x, 'g', -1, 64))
	case json.Number:
		return marshal(tagNumber, string(x))
	case map[string]interface{}:
		if x == nil {
			return taggedValue{T: tagMap, V: json.RawMessage("null")}, nil
		}
		m := make(map[string]taggedValue, len(x))
		for k, item := range x {
			t, err := tagValue(item)
			if err != nil {
				return taggedValue{}, fmt.Errorf("%q: %w", k, err)
			}
			m[k] = t
		}
		return marshal(tagMap, m)
	case []interface{}:
		if x == nil {
			return taggedValue{T: tagSlice, V: json.RawMessage("null")}, nil
		}
		s := make([]taggedValue, len(x))
		for i, item := range x {
			t, err := tagValue(item)
			if err != nil {
				return taggedValue{}, fmt.Errorf("[%d]: %w", i, err)
			}
			s[i] = t
		}
		return marshal(tagSlice, s)
	case []string:
		if x == nil {
			return taggedValue{T: tagStrings, V: json.RawMessage("null")}, nil
		}
		return marshal(tagStrings, x)
	default:
		return taggedValue{}, fmt.Errorf("a value of type %T cannot be recorded exactly", v)
	}
}

func untagValue(t taggedValue) (interface{}, error) {
	isNull := string(t.V) == "null"
	var s string
	switch t.T {
	case tagNil:
		return nil, nil
	case tagString, tagInt, tagInt8, tagInt16, tagInt32, tagInt64,
		tagUint, tagUint8, tagUint16, tagUint32, tagUint64, tagFloat32, tagFloat64, tagNumber:
		if err := json.Unmarshal(t.V, &s); err != nil {
			return nil, fmt.Errorf("decode %s: %w", t.T, err)
		}
	}
	parseInt := func(bits int) (int64, error) { return strconv.ParseInt(s, 10, bits) }
	parseUint := func(bits int) (uint64, error) { return strconv.ParseUint(s, 10, bits) }
	switch t.T {
	case tagString:
		return s, nil
	case tagBool:
		var b bool
		if err := json.Unmarshal(t.V, &b); err != nil {
			return nil, fmt.Errorf("decode bool: %w", err)
		}
		return b, nil
	case tagInt:
		n, err := parseInt(strconv.IntSize)
		return int(n), err
	case tagInt8:
		n, err := parseInt(8)
		return int8(n), err
	case tagInt16:
		n, err := parseInt(16)
		return int16(n), err
	case tagInt32:
		n, err := parseInt(32)
		return int32(n), err
	case tagInt64:
		return parseInt(64)
	case tagUint:
		n, err := parseUint(strconv.IntSize)
		return uint(n), err
	case tagUint8:
		n, err := parseUint(8)
		return uint8(n), err
	case tagUint16:
		n, err := parseUint(16)
		return uint16(n), err
	case tagUint32:
		n, err := parseUint(32)
		return uint32(n), err
	case tagUint64:
		return parseUint(64)
	case tagFloat32:
		f, err := strconv.ParseFloat(s, 32)
		return float32(f), err
	case tagFloat64:
		return strconv.ParseFloat(s, 64)
	case tagNumber:
		return json.Number(s), nil
	case tagMap:
		if isNull {
			return map[string]interface{}(nil), nil
		}
		var m map[string]taggedValue
		if err := json.Unmarshal(t.V, &m); err != nil {
			return nil, fmt.Errorf("decode map: %w", err)
		}
		out := make(map[string]interface{}, len(m))
		for k, item := range m {
			v, err := untagValue(item)
			if err != nil {
				return nil, fmt.Errorf("%q: %w", k, err)
			}
			out[k] = v
		}
		return out, nil
	case tagSlice:
		if isNull {
			return []interface{}(nil), nil
		}
		var items []taggedValue
		if err := json.Unmarshal(t.V, &items); err != nil {
			return nil, fmt.Errorf("decode slice: %w", err)
		}
		out := make([]interface{}, len(items))
		for i, item := range items {
			v, err := untagValue(item)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out[i] = v
		}
		return out, nil
	case tagStrings:
		if isNull {
			return []string(nil), nil
		}
		var out []string
		if err := json.Unmarshal(t.V, &out); err != nil {
			return nil, fmt.Errorf("decode strings: %w", err)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unknown value type %q", t.T)
	}
}
