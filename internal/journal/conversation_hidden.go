package journal

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ConversationHidden is whether a conversation is hidden now: whether its
// newest conversation_hidden row by seq says so (false with no row), and that
// row's seq, or 0 when the conversation has no row.
type ConversationHidden struct {
	Hidden bool
	Seq    int64
}

// ConversationHiddenChange is what ChangeConversationHidden did. Seq is the seq
// of the newest row once the call returns: the new row's when Written, else the
// current one (0 when the conversation has no row).
type ConversationHiddenChange struct {
	Seq     int64
	Written bool
	// Declined reports that the change differed from the current state but the
	// caller's decide function refused it, so nothing was written.
	Declined bool
}

// WorkspaceHiddenChange is what ChangeWorkspaceHidden did. Changed is how many
// rows were written, or, when Declined, how many would have been.
type WorkspaceHiddenChange struct {
	Changed  int
	Declined bool
}

// ConversationHidden reads whether the conversation whose whole id is id is
// hidden. An id that is no conversation's whole id satisfies errors.Is(err,
// ErrNoSuchContent); a prefix is not resolved.
func (s *Store) ConversationHidden(id string) (hidden ConversationHidden, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		hidden, txErr = tx.ConversationHidden(id)
		return txErr
	})
	return hidden, err
}

// ConversationHidden reads whether the conversation whose whole id is id is
// hidden, in the transaction's state; see Store.ConversationHidden. It is the
// read an admitting transaction or a page of a listing makes.
func (tx *Tx) ConversationHidden(id string) (ConversationHidden, error) {
	var exists bool
	if err := tx.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM conversations WHERE id = ?)`, id).Scan(&exists); err != nil {
		return ConversationHidden{}, fmt.Errorf("query conversation: %w", err)
	}
	if !exists {
		return ConversationHidden{}, fmt.Errorf("conversation %q: %w", id, ErrNoSuchContent)
	}
	return tx.currentConversationHidden(id)
}

func (tx *Tx) currentConversationHidden(id string) (ConversationHidden, error) {
	var cur ConversationHidden
	err := tx.tx.QueryRow(`SELECT hidden, seq FROM conversation_hidden
		WHERE conversation_id = ? ORDER BY seq DESC LIMIT 1`, id).Scan(&cur.Hidden, &cur.Seq)
	if errors.Is(err, sql.ErrNoRows) {
		return ConversationHidden{}, nil
	}
	if err != nil {
		return ConversationHidden{}, fmt.Errorf("query conversation hidden: %w", err)
	}
	return cur, nil
}

// nextConversationHiddenSeq is the seq the next conversation_hidden row will
// get: one above the highest ever handed out.
func (tx *Tx) nextConversationHiddenSeq() (int64, error) {
	var last int64
	err := tx.tx.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = 'conversation_hidden'`).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("query conversation hidden sequence: %w", err)
	}
	return last + 1, nil
}

func (tx *Tx) insertConversationHidden(id string, hidden bool) (int64, error) {
	res, err := tx.tx.Exec(`INSERT INTO conversation_hidden (conversation_id, hidden, set_at) VALUES (?, ?, ?)`,
		id, hidden, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, fmt.Errorf("insert conversation hidden: %w", err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("conversation hidden seq: %w", err)
	}
	return seq, nil
}

// ChangeConversationHidden hides or shows the conversation whose whole id is id
// in one transaction. When hidden equals the current state nothing is written
// and the current seq is reported. decide, when not nil, is called with the seq
// the row would get (the current seq when nothing is written), before any row
// is written; if it returns false
// nothing is written and the result is Declined. An unknown id satisfies
// errors.Is(err, ErrNoSuchContent). decide must not use the store.
func (s *Store) ChangeConversationHidden(id string, hidden bool, decide func(seq int64) bool) (change ConversationHiddenChange, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		change, txErr = tx.ChangeConversationHidden(id, hidden, decide)
		return txErr
	})
	return change, err
}

// ChangeConversationHidden is Store.ChangeConversationHidden inside the
// caller's transaction.
func (tx *Tx) ChangeConversationHidden(id string, hidden bool, decide func(seq int64) bool) (ConversationHiddenChange, error) {
	cur, err := tx.ConversationHidden(id)
	if err != nil {
		return ConversationHiddenChange{}, err
	}
	if cur.Hidden == hidden {
		if decide != nil && !decide(cur.Seq) {
			return ConversationHiddenChange{Seq: cur.Seq, Declined: true}, nil
		}
		return ConversationHiddenChange{Seq: cur.Seq}, nil
	}
	next, err := tx.nextConversationHiddenSeq()
	if err != nil {
		return ConversationHiddenChange{}, err
	}
	if decide != nil && !decide(next) {
		return ConversationHiddenChange{Seq: cur.Seq, Declined: true}, nil
	}
	seq, err := tx.insertConversationHidden(id, hidden)
	if err != nil {
		return ConversationHiddenChange{}, err
	}
	return ConversationHiddenChange{Seq: seq, Written: true}, nil
}

// ChangeWorkspaceHidden hides or shows, in one transaction, every conversation
// whose recorded workspace is now workspace byte for byte, or that has none
// when workspace is nil. A row is written for each not already in the state
// asked for. Before any row is kept, decide, when not nil, is called with the
// number of rows that would be written; if it returns false nothing is written
// and the result is Declined. Every row is written or none. decide must not
// use the store.
func (s *Store) ChangeWorkspaceHidden(workspace *string, hidden bool, decide func(changed int) bool) (change WorkspaceHiddenChange, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		change, txErr = tx.ChangeWorkspaceHidden(workspace, hidden, decide)
		return txErr
	})
	return change, err
}

// ChangeWorkspaceHidden is Store.ChangeWorkspaceHidden inside the caller's
// transaction.
func (tx *Tx) ChangeWorkspaceHidden(workspace *string, hidden bool, decide func(changed int) bool) (WorkspaceHiddenChange, error) {
	var ws sql.NullString
	if workspace != nil {
		ws = sql.NullString{String: *workspace, Valid: true}
	}
	rows, err := tx.tx.Query(`SELECT c.id,
		COALESCE((SELECT ch.hidden FROM conversation_hidden ch WHERE ch.conversation_id = c.id ORDER BY ch.seq DESC LIMIT 1), 0)
		FROM conversations c
		WHERE (?1 IS NULL AND c.workspace IS NULL) OR (?1 IS NOT NULL AND c.workspace = CAST(?1 AS TEXT))
		ORDER BY c.id`, ws)
	if err != nil {
		return WorkspaceHiddenChange{}, fmt.Errorf("query workspace conversations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		var cur bool
		if err := rows.Scan(&id, &cur); err != nil {
			return WorkspaceHiddenChange{}, fmt.Errorf("scan workspace conversation: %w", err)
		}
		if cur != hidden {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return WorkspaceHiddenChange{}, fmt.Errorf("scan workspace conversations: %w", err)
	}
	_ = rows.Close()

	if decide != nil && !decide(len(ids)) {
		return WorkspaceHiddenChange{Changed: len(ids), Declined: true}, nil
	}
	for _, id := range ids {
		if _, err := tx.insertConversationHidden(id, hidden); err != nil {
			return WorkspaceHiddenChange{}, err
		}
	}
	return WorkspaceHiddenChange{Changed: len(ids)}, nil
}
