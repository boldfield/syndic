package journal

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// CloseOutcome is what Tx.CloseSubmission decided (v24 delta, section 2,
// "Closing").
type CloseOutcome int

const (
	// CloseAdmitted: a turn exists for the id; nothing was written.
	CloseAdmitted CloseOutcome = iota + 1
	// CloseAlreadyClosed: the id was closed before; nothing was written.
	CloseAlreadyClosed
	// CloseClosedNow: one row was written.
	CloseClosedNow
)

// CloseResult is the result of Tx.CloseSubmission. For CloseAdmitted TurnID and
// ConversationID name the turn; for CloseAlreadyClosed ClosedAt is the first
// closing's time; for CloseClosedNow it is the time written.
type CloseResult struct {
	Outcome        CloseOutcome
	TurnID         string
	ConversationID string
	ClosedAt       time.Time
}

// SubmissionStatus says what is known of a submission_id.
type SubmissionStatus int

const (
	// SubmissionUnknown: no turn and no closing.
	SubmissionUnknown SubmissionStatus = iota + 1
	// SubmissionAdmitted: a turn exists for the id.
	SubmissionAdmitted
	// SubmissionClosed: the id is closed.
	SubmissionClosed
)

// SubmissionLookup is the result of Tx.LookupSubmission.
type SubmissionLookup struct {
	Status         SubmissionStatus
	TurnID         string
	ConversationID string
	ClosedAt       time.Time
}

const closedAtLayout = time.RFC3339Nano

// SubmissionClosed reads whether submissionID is closed, and when, in the
// transaction's state.
func (tx *Tx) SubmissionClosed(submissionID string) (closedAt time.Time, closed bool, err error) {
	var s string
	err = tx.tx.QueryRow(`SELECT closed_at FROM closed_submissions WHERE submission_id = ?`, submissionID).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("query closed submission: %w", err)
	}
	closedAt, err = time.Parse(closedAtLayout, s)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("parse closed_at %q: %w", s, err)
	}
	return closedAt, true, nil
}

// submissionTurn returns the turn_id and conversation_id of the turn admitted
// under submissionID, if any.
func (tx *Tx) submissionTurn(submissionID string) (turnID, conversationID string, found bool, err error) {
	err = tx.tx.QueryRow(`SELECT id, conversation_id FROM turns WHERE submission_id = ?`, submissionID).Scan(&turnID, &conversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("query submission turn: %w", err)
	}
	return turnID, conversationID, true, nil
}

// CloseSubmission closes submissionID in the caller's transaction at now: if a
// turn exists for the id it writes nothing and returns CloseAdmitted; if the id
// is already closed it writes nothing and returns the first closing's time;
// otherwise it writes one row.
func (tx *Tx) CloseSubmission(submissionID string, now time.Time) (CloseResult, error) {
	turnID, conversationID, found, err := tx.submissionTurn(submissionID)
	if err != nil {
		return CloseResult{}, err
	}
	if found {
		return CloseResult{Outcome: CloseAdmitted, TurnID: turnID, ConversationID: conversationID}, nil
	}
	closedAt, closed, err := tx.SubmissionClosed(submissionID)
	if err != nil {
		return CloseResult{}, err
	}
	if closed {
		return CloseResult{Outcome: CloseAlreadyClosed, ClosedAt: closedAt}, nil
	}
	now = now.UTC()
	if _, err := tx.tx.Exec(`INSERT INTO closed_submissions (submission_id, closed_at) VALUES (?, ?)`,
		submissionID, now.Format(closedAtLayout)); err != nil {
		return CloseResult{}, fmt.Errorf("insert closed submission: %w", err)
	}
	return CloseResult{Outcome: CloseClosedNow, ClosedAt: now}, nil
}

// LookupSubmission says whether submissionID is admitted (with its turn's two
// ids), closed (with the time) or unknown. It writes nothing.
func (tx *Tx) LookupSubmission(submissionID string) (SubmissionLookup, error) {
	turnID, conversationID, found, err := tx.submissionTurn(submissionID)
	if err != nil {
		return SubmissionLookup{}, err
	}
	if found {
		return SubmissionLookup{Status: SubmissionAdmitted, TurnID: turnID, ConversationID: conversationID}, nil
	}
	closedAt, closed, err := tx.SubmissionClosed(submissionID)
	if err != nil {
		return SubmissionLookup{}, err
	}
	if closed {
		return SubmissionLookup{Status: SubmissionClosed, ClosedAt: closedAt}, nil
	}
	return SubmissionLookup{Status: SubmissionUnknown}, nil
}
