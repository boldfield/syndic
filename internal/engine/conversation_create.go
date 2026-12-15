package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// ConversationCreation is a conversation_create request whose form has been
// judged (v24 delta, section 3, step 1). A nil member is absent; a non-nil one
// is a well-formed string as decoded, before any judging or normalising.
type ConversationCreation struct {
	CreationID string
	FromTurn   *string
	Name       *string
	Workspace  *string
}

// CreationHash is the hash by which a replay of a creation_id is told from a
// conflict (v24 delta, section 3). It is the hex SHA-256 of the three members
// from_turn, name and workspace, in that order, each encoded as one byte, 0
// when the member is absent and 1 when it is present, and, when present, the
// string's length in bytes as an 8-byte big-endian integer followed by its
// bytes as decoded. The length prefix makes the encoding unambiguous, so no
// two different triples hash the same input; present-and-empty (1, length 0)
// differs from absent (0). Nothing else enters it: not the creation_id, not
// the order of members or how a string was escaped, not an unknown member.
func CreationHash(fromTurn, name, workspace *string) string {
	h := sha256.New()
	for _, member := range []*string{fromTurn, name, workspace} {
		if member == nil {
			h.Write([]byte{0})
			continue
		}
		h.Write([]byte{1})
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(*member)))
		h.Write(n[:])
		h.Write([]byte(*member))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CreateConversation serves conversation_create after its form has passed
// (v24 delta, section 3, steps 2 and 3). The replay test and the write are one
// transaction under the engine's lock, so of two equal requests that arrive
// together one creates and the other is answered as a replay. It takes no
// turn's exclusivity and changes nothing of the parent.
func (e *Engine) CreateConversation(req ConversationCreation) (wire.ConversationCreateReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	hash := CreationHash(req.FromTurn, req.Name, req.Workspace)
	var reply wire.ConversationCreateReply
	create := func(tx *journal.Tx) error {
		stored, found, err := tx.ConversationByCreationID(req.CreationID)
		if err != nil {
			return err
		}
		if found {
			if stored.CreationHash != hash {
				conflict := refusal(wire.ErrorCodeCreationConflict)
				conflict.ConversationID = strPtr(stored.ID)
				return conflict
			}
			reply = wire.ConversationCreateReply{ConversationID: stored.ID}
			if stored.ForkTurnID != nil {
				reply.Parent, err = creationParent(tx, *stored.ForkTurnID)
				return err
			}
			return nil
		}
		switch {
		case e.stopping:
			return refusal(wire.ErrorCodeStopping)
		case !e.started && e.runState == "probing":
			return refusal(wire.ErrorCodeProbing)
		}
		var name *string
		if req.Name != nil {
			quoted, err := json.Marshal(*req.Name)
			if err != nil {
				return err
			}
			text, remove, reason := wire.JudgeName(quoted)
			if reason != "" || remove {
				invalid := refusal(wire.ErrorCodeInvalidName)
				if reason != "" {
					invalid.Reason = strPtr(reason)
				}
				return invalid
			}
			name = &text
		}
		var workspace *string
		if req.FromTurn != nil {
			row, err := tx.GetTurn(*req.FromTurn)
			switch {
			case errors.Is(err, journal.ErrTurnNotFound):
				unknown := refusal(wire.ErrorCodeNotFound)
				unknown.Detail = strPtr("fork_turn_unknown")
				return unknown
			case err != nil:
				return err
			case row.TerminalState == "":
				open := refusal(wire.ErrorCodeNotForkable)
				open.Detail = strPtr("state:open")
				return open
			}
		} else if req.Workspace != nil && *req.Workspace != "" {
			// As submit has it, an empty workspace is none.
			workspace = req.Workspace
		}
		id, err := tx.CreateConversationFor(journal.ConversationCreation{
			CreationID:   req.CreationID,
			CreationHash: hash,
			ForkTurnID:   req.FromTurn,
			Workspace:    workspace,
			Name:         name,
		})
		if err != nil {
			return err
		}
		reply = wire.ConversationCreateReply{ConversationID: id, Created: true}
		if req.FromTurn != nil {
			reply.Parent, err = creationParent(tx, *req.FromTurn)
		}
		return err
	}
	var err error
	if e.stopping {
		// Nothing is written while stopping, and a replay is still answered
		// once the journal is closed to events.
		err = e.store.Tx(create)
	} else {
		err = e.tx(func(tx *journal.Tx, _ hub.Emit) error { return create(tx) })
	}
	if err != nil {
		return wire.ConversationCreateReply{}, err
	}
	return reply, nil
}

// creationParent names the parent of a child forked at turnID.
func creationParent(tx *journal.Tx, turnID string) (*wire.ConversationParent, error) {
	row, err := tx.GetTurn(turnID)
	if err != nil {
		return nil, err
	}
	return &wire.ConversationParent{ConversationID: row.ConversationID, TurnID: turnID}, nil
}
