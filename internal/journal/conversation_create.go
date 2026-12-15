package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// createConversationHook, when set by a test, is called between the
// conversation row and its name row with "row"; an error it returns aborts the
// creation there, as a crash would.
var createConversationHook func(stage string) error

// SetCreateConversationTestHook installs h, called between the conversation
// row and its name row with "row"; an error it returns aborts the creation
// there, as a crash would. It returns a function that restores the previous
// hook. It is a seam for tests of the engine and the socket; nothing else
// sets it.
func SetCreateConversationTestHook(h func(stage string) error) (restore func()) {
	prev := createConversationHook
	createConversationHook = h
	return func() { createConversationHook = prev }
}

// CreatedConversation is a conversation found by its creation_id.
type CreatedConversation struct {
	ID           string
	CreationHash string
	// ForkTurnID is the fork point; nil for a root.
	ForkTurnID *string
}

// ConversationCreation is what Tx.CreateConversationFor writes.
type ConversationCreation struct {
	CreationID   string
	CreationHash string
	// ForkTurnID is the fork point; nil makes a root. The child's workspace is
	// the fork point's conversation's, null included, and Workspace is ignored.
	ForkTurnID *string
	// Workspace is a root's workspace; nil is null.
	Workspace *string
	// Name is the name row written with the conversation; nil writes none.
	Name *string
}

// ConversationByCreationID finds the conversation made under creationID, in
// the transaction's state.
func (tx *Tx) ConversationByCreationID(creationID string) (CreatedConversation, bool, error) {
	var c CreatedConversation
	var hash, fork sql.NullString
	err := tx.tx.QueryRow(`SELECT id, creation_hash, fork_turn_id FROM conversations WHERE creation_id = ?`,
		creationID).Scan(&c.ID, &hash, &fork)
	if errors.Is(err, sql.ErrNoRows) {
		return CreatedConversation{}, false, nil
	}
	if err != nil {
		return CreatedConversation{}, false, fmt.Errorf("query conversation by creation id: %w", err)
	}
	c.CreationHash = hash.String
	if fork.Valid {
		c.ForkTurnID = &fork.String
	}
	return c, true, nil
}

// CreateConversationFor writes, in the caller's transaction, a conversation
// with its fork point, creation_id and hash, its name row when a name is given,
// and the event conversation_created{conversation_id, from_turn?}. It copies
// and changes no turn. A fork point that is no turn satisfies errors.Is(err,
// ErrNoSuchContent). The caller looks creation_id up first in the same
// transaction (Store.Tx serialises transactions), so a second creation of an
// id finds the first's row; an error here means the transaction must be
// abandoned, which leaves nothing of it.
func (tx *Tx) CreateConversationFor(c ConversationCreation) (string, error) {
	workspace := c.Workspace
	if c.ForkTurnID != nil {
		var ws sql.NullString
		err := tx.tx.QueryRow(`SELECT c.workspace FROM turns t JOIN conversations c ON c.id = t.conversation_id
			WHERE t.id = ?`, *c.ForkTurnID).Scan(&ws)
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("fork turn %q: %w", *c.ForkTurnID, ErrNoSuchContent)
		}
		if err != nil {
			return "", fmt.Errorf("query fork turn: %w", err)
		}
		workspace = nil
		if ws.Valid {
			workspace = &ws.String
		}
	}
	id, err := generateID()
	if err != nil {
		return "", err
	}
	if _, err := tx.tx.Exec(`INSERT INTO conversations (id, workspace, fork_turn_id, creation_id, creation_hash)
		VALUES (?, ?, ?, ?, ?)`, id, workspace, c.ForkTurnID, c.CreationID, c.CreationHash); err != nil {
		return "", fmt.Errorf("insert conversation: %w", err)
	}
	if createConversationHook != nil {
		if err := createConversationHook("row"); err != nil {
			return "", err
		}
	}
	if c.Name != nil {
		if _, err := tx.tx.Exec(`INSERT INTO conversation_names (conversation_id, name, set_at) VALUES (?, ?, ?)`,
			id, *c.Name, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return "", fmt.Errorf("insert conversation name: %w", err)
		}
	}
	payload := map[string]string{"conversation_id": id}
	if c.ForkTurnID != nil {
		payload["from_turn"] = *c.ForkTurnID
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal conversation_created: %w", err)
	}
	if _, err := tx.Emit("", "conversation_created", data); err != nil {
		return "", err
	}
	return id, nil
}
