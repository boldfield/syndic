package journal

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ConversationName is a conversation's name now: the name of its newest
// conversation_names row by seq (nil when it has no row or that row removed the
// name) and that row's seq, or 0 when the conversation has no row.
type ConversationName struct {
	Name *string
	Seq  int64
}

// ConversationNameChange is what ChangeConversationName did. Seq is the seq of
// the newest row once the call returns: the new row's when Written, else the
// current one (0 when the conversation has no row).
type ConversationNameChange struct {
	Seq     int64
	Written bool
	// Declined reports that the change differed from the current name but the
	// caller's decide function refused it, so nothing was written.
	Declined bool
}

// ConversationName reads the name of the conversation whose whole id is id. An
// id that is no conversation's whole id satisfies errors.Is(err,
// ErrNoSuchContent); a prefix is not resolved.
func (s *Store) ConversationName(id string) (name ConversationName, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		name, txErr = tx.ConversationName(id)
		return txErr
	})
	return name, err
}

// ConversationName reads the name of the conversation whose whole id is id; see
// Store.ConversationName.
func (tx *Tx) ConversationName(id string) (ConversationName, error) {
	var exists bool
	if err := tx.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM conversations WHERE id = ?)`, id).Scan(&exists); err != nil {
		return ConversationName{}, fmt.Errorf("query conversation: %w", err)
	}
	if !exists {
		return ConversationName{}, fmt.Errorf("conversation %q: %w", id, ErrNoSuchContent)
	}
	return tx.currentConversationName(id)
}

func (tx *Tx) currentConversationName(id string) (ConversationName, error) {
	var cur ConversationName
	var name sql.NullString
	err := tx.tx.QueryRow(`SELECT name, seq FROM conversation_names
		WHERE conversation_id = ? ORDER BY seq DESC LIMIT 1`, id).Scan(&name, &cur.Seq)
	if errors.Is(err, sql.ErrNoRows) {
		return ConversationName{}, nil
	}
	if err != nil {
		return ConversationName{}, fmt.Errorf("query conversation name: %w", err)
	}
	if name.Valid {
		cur.Name = &name.String
	}
	return cur, nil
}

// nextConversationNameSeq is the seq the next conversation_names row will get.
// seq is AUTOINCREMENT, so it is one above the highest ever handed out, rows
// deleted or not.
func (tx *Tx) nextConversationNameSeq() (int64, error) {
	var last int64
	err := tx.tx.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = 'conversation_names'`).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("query conversation name sequence: %w", err)
	}
	return last + 1, nil
}

// ChangeConversationName sets the name of the conversation whose whole id is id
// to name, or removes it when name is nil, in one transaction. When name equals
// the current name (nil equals no name) nothing is written and the current seq
// is reported. Otherwise decide, when not nil, is called with the seq the row
// would get, before it is written; if it returns false nothing is written and
// the result is Declined. An unknown id satisfies errors.Is(err,
// ErrNoSuchContent). decide must not use the store.
func (s *Store) ChangeConversationName(id string, name *string, decide func(seq int64) bool) (change ConversationNameChange, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		change, txErr = tx.ChangeConversationName(id, name, decide)
		return txErr
	})
	return change, err
}

// ChangeConversationName is Store.ChangeConversationName inside the caller's
// transaction.
func (tx *Tx) ChangeConversationName(id string, name *string, decide func(seq int64) bool) (ConversationNameChange, error) {
	cur, err := tx.ConversationName(id)
	if err != nil {
		return ConversationNameChange{}, err
	}
	if (cur.Name == nil) == (name == nil) && (name == nil || *cur.Name == *name) {
		return ConversationNameChange{Seq: cur.Seq}, nil
	}
	next, err := tx.nextConversationNameSeq()
	if err != nil {
		return ConversationNameChange{}, err
	}
	if decide != nil && !decide(next) {
		return ConversationNameChange{Seq: cur.Seq, Declined: true}, nil
	}
	var value sql.NullString
	if name != nil {
		value = sql.NullString{String: *name, Valid: true}
	}
	res, err := tx.tx.Exec(`INSERT INTO conversation_names (conversation_id, name, set_at) VALUES (?, ?, ?)`,
		id, value, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return ConversationNameChange{}, fmt.Errorf("insert conversation name: %w", err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return ConversationNameChange{}, fmt.Errorf("conversation name seq: %w", err)
	}
	return ConversationNameChange{Seq: seq, Written: true}, nil
}
