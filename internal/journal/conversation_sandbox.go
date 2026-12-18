package journal

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Turn sandbox states a turn created now is recorded with (v26 delta, section
// 4). A turn created before the migration has neither: its column is empty.
const (
	TurnSandboxRequired = "required"
	TurnSandboxNone     = "none"
)

// DefaultTurnSandboxState is what every creating caller passes until the
// engine decides a turn's state.
const DefaultTurnSandboxState = TurnSandboxRequired

// ConversationSandbox is whether a conversation has the sandbox opt-out now:
// whether its newest conversation_sandbox row by seq says so (false with no
// row), and that row's seq, or 0 when the conversation has no row.
type ConversationSandbox struct {
	OptOut bool
	Seq    int64
}

// ConversationSandboxChange is what ChangeConversationSandbox did. Seq is the
// seq of the newest row once the call returns: the new row's when Written,
// else the current one (0 when the conversation has no row).
type ConversationSandboxChange struct {
	Seq     int64
	Written bool
}

// ConversationSandbox reads the opt-out of the conversation whose whole id is
// id. An id that is no conversation's whole id satisfies errors.Is(err,
// ErrNoSuchContent); a prefix is not resolved.
func (s *Store) ConversationSandbox(id string) (state ConversationSandbox, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		state, txErr = tx.ConversationSandbox(id)
		return txErr
	})
	return state, err
}

// ConversationSandbox is Store.ConversationSandbox in the transaction's state.
func (tx *Tx) ConversationSandbox(id string) (ConversationSandbox, error) {
	var exists bool
	if err := tx.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM conversations WHERE id = ?)`, id).Scan(&exists); err != nil {
		return ConversationSandbox{}, fmt.Errorf("query conversation: %w", err)
	}
	if !exists {
		return ConversationSandbox{}, fmt.Errorf("conversation %q: %w", id, ErrNoSuchContent)
	}
	var cur ConversationSandbox
	err := tx.tx.QueryRow(`SELECT opt_out, seq FROM conversation_sandbox
		WHERE conversation_id = ? ORDER BY seq DESC LIMIT 1`, id).Scan(&cur.OptOut, &cur.Seq)
	if errors.Is(err, sql.ErrNoRows) {
		return ConversationSandbox{}, nil
	}
	if err != nil {
		return ConversationSandbox{}, fmt.Errorf("query conversation sandbox: %w", err)
	}
	return cur, nil
}

// ChangeConversationSandbox sets the opt-out of the conversation whose whole id
// is id in one transaction. When optOut equals the state held nothing is
// written and the current seq is reported. An unknown id satisfies
// errors.Is(err, ErrNoSuchContent).
func (s *Store) ChangeConversationSandbox(id string, optOut bool) (change ConversationSandboxChange, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		change, txErr = tx.ChangeConversationSandbox(id, optOut)
		return txErr
	})
	return change, err
}

// ChangeConversationSandbox is Store.ChangeConversationSandbox inside the
// caller's transaction.
func (tx *Tx) ChangeConversationSandbox(id string, optOut bool) (ConversationSandboxChange, error) {
	cur, err := tx.ConversationSandbox(id)
	if err != nil {
		return ConversationSandboxChange{}, err
	}
	if cur.OptOut == optOut {
		return ConversationSandboxChange{Seq: cur.Seq}, nil
	}
	res, err := tx.tx.Exec(`INSERT INTO conversation_sandbox (conversation_id, opt_out, set_at) VALUES (?, ?, ?)`,
		id, optOut, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return ConversationSandboxChange{}, fmt.Errorf("insert conversation sandbox: %w", err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return ConversationSandboxChange{}, fmt.Errorf("conversation sandbox seq: %w", err)
	}
	return ConversationSandboxChange{Seq: seq, Written: true}, nil
}
