package journal

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Resolved records (v13 delta section 5, "Two records of one call"). The tool
// call is journaled as the provider made it; beside it, for an mcp_call that
// resolved, the resolved record names the server and tool it stands for, its
// inner arguments as received and in canonical form when they have one, and
// that the call arrived by index. It is written in the transaction that
// records the call, once, and is immutable. It emits tool_call_resolved.

// ToolNameMCPCall is the name of the built-in tool that calls an MCP tool by
// index. Only a call of this name has a resolved record.
const ToolNameMCPCall = "mcp_call"

// ErrResolutionRecorded is returned for a second resolved record of one call.
var ErrResolutionRecorded = errors.New("tool call already has a resolved record")

// ResolvedCallInput is the resolved record of one mcp_call. Args are the inner
// arguments as received; Canonical is their canonical form and is nil when
// they have none.
type ResolvedCallInput struct {
	ToolCallID string
	Server     string
	Tool       string
	Args       []byte
	Canonical  []byte
}

// ResolvedCall is the resolved record of a tool call. CanonicalSHA256 is empty
// when the inner arguments have no canonical form. ByIndex is always true.
type ResolvedCall struct {
	ToolCallID      string
	Server          string
	Tool            string
	ArgsSHA256      string
	CanonicalSHA256 string
	ByIndex         bool
	RecordedAt      time.Time
}

// RecordResolvedCall journals the resolved record of an mcp_call. The call
// must be recorded already, in this transaction or an earlier one, and be
// named mcp_call; a second record for it is refused with
// ErrResolutionRecorded.
func (tx *Tx) RecordResolvedCall(in ResolvedCallInput) (ResolvedCall, error) {
	if in.Server == "" || in.Tool == "" {
		return ResolvedCall{}, fmt.Errorf("resolved call needs a server and a tool")
	}
	var name, turnID string
	err := tx.tx.QueryRow(`SELECT name, turn_id FROM tool_calls WHERE id = ?`, in.ToolCallID).Scan(&name, &turnID)
	if errors.Is(err, sql.ErrNoRows) {
		return ResolvedCall{}, fmt.Errorf("tool call %q not found", in.ToolCallID)
	}
	if err != nil {
		return ResolvedCall{}, fmt.Errorf("query tool call: %w", err)
	}
	if name != ToolNameMCPCall {
		return ResolvedCall{}, fmt.Errorf("tool call %q is a call of %q, not %q", in.ToolCallID, name, ToolNameMCPCall)
	}
	var recorded bool
	if err := tx.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM tool_call_resolutions WHERE tool_call_id = ?)`, in.ToolCallID).Scan(&recorded); err != nil {
		return ResolvedCall{}, fmt.Errorf("query resolved call: %w", err)
	}
	if recorded {
		return ResolvedCall{}, fmt.Errorf("%w: call %q", ErrResolutionRecorded, in.ToolCallID)
	}
	argsSHA, err := tx.StoreContent(in.Args)
	if err != nil {
		return ResolvedCall{}, err
	}
	var canonicalSHA any
	var canonical string
	if in.Canonical != nil {
		if canonical, err = tx.StoreContent(in.Canonical); err != nil {
			return ResolvedCall{}, err
		}
		canonicalSHA = canonical
	}
	at := nowStamp()
	if _, err := tx.tx.Exec(`
		INSERT INTO tool_call_resolutions (tool_call_id, server, tool, args_sha256, canonical_sha256, by_index, recorded_at)
		VALUES (?, ?, ?, ?, ?, 1, ?)
	`, in.ToolCallID, in.Server, in.Tool, argsSHA, canonicalSHA, at); err != nil {
		return ResolvedCall{}, fmt.Errorf("insert resolved call: %w", err)
	}
	if err := tx.emitTools(turnID, "tool_call_resolved", map[string]any{
		"call_id": in.ToolCallID, "server": in.Server, "tool": in.Tool, "by_index": true,
	}); err != nil {
		return ResolvedCall{}, err
	}
	recordedAt, _ := parseTime(at)
	return ResolvedCall{
		ToolCallID: in.ToolCallID, Server: in.Server, Tool: in.Tool,
		ArgsSHA256: argsSHA, CanonicalSHA256: canonical, ByIndex: true, RecordedAt: recordedAt,
	}, nil
}

const resolvedCallSelect = `
	SELECT r.tool_call_id, r.server, r.tool, r.args_sha256, r.canonical_sha256, r.recorded_at
	FROM tool_call_resolutions r JOIN tool_calls c ON c.id = r.tool_call_id`

func scanResolvedCall(sc interface{ Scan(...any) error }) (ResolvedCall, error) {
	var r ResolvedCall
	var canonical sql.NullString
	var at string
	if err := sc.Scan(&r.ToolCallID, &r.Server, &r.Tool, &r.ArgsSHA256, &canonical, &at); err != nil {
		return ResolvedCall{}, err
	}
	r.CanonicalSHA256 = canonical.String
	r.ByIndex = true
	var err error
	if r.RecordedAt, err = parseTime(at); err != nil {
		return ResolvedCall{}, fmt.Errorf("parse recorded_at: %w", err)
	}
	return r, nil
}

// ResolvedCall returns the resolved record of one tool call, and false when
// the call has none: it did not resolve, it is not an mcp_call, or its journal
// was written before the record existed.
func (tx *Tx) ResolvedCall(toolCallID string) (ResolvedCall, bool, error) {
	r, err := scanResolvedCall(tx.tx.QueryRow(resolvedCallSelect+` WHERE r.tool_call_id = ?`, toolCallID))
	if errors.Is(err, sql.ErrNoRows) {
		return ResolvedCall{}, false, nil
	}
	if err != nil {
		return ResolvedCall{}, false, fmt.Errorf("query resolved call: %w", err)
	}
	return r, true, nil
}

// ResolvedCallsByTurn returns the resolved records of a turn's calls, all
// participants when participant is empty, in the order ToolCallsByTurn returns
// the calls.
func (tx *Tx) ResolvedCallsByTurn(turnID, participant string) ([]ResolvedCall, error) {
	where := ` WHERE c.turn_id = ?`
	args := []any{turnID}
	if participant != "" {
		where += ` AND c.participant = ?`
		args = append(args, participant)
	}
	rows, err := tx.tx.Query(resolvedCallSelect+where+` ORDER BY c.recorded_at, c.call_index, c.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("query resolved calls: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ResolvedCall
	for rows.Next() {
		r, err := scanResolvedCall(rows)
		if err != nil {
			return nil, fmt.Errorf("scan resolved call: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate resolved calls: %w", err)
	}
	return out, nil
}

// ResolvedCall returns the resolved record of one tool call, if it has one.
func (s *Store) ResolvedCall(toolCallID string) (r ResolvedCall, ok bool, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		r, ok, txErr = tx.ResolvedCall(toolCallID)
		return txErr
	})
	return r, ok, err
}

// ResolvedCallsByTurn returns the resolved records of a turn's calls.
func (s *Store) ResolvedCallsByTurn(turnID, participant string) (out []ResolvedCall, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		out, txErr = tx.ResolvedCallsByTurn(turnID, participant)
		return txErr
	})
	return out, err
}
