package journal

import (
	"database/sql"
	"errors"
	"fmt"
)

// QualifyingVerdict is a reviewer's verdict recorded `valid` or
// `revision_request`, with the reply text of the attempt that produced it.
type QualifyingVerdict struct {
	VerdictID string
	AttemptID string
	Status    string
	// Text is the attempt's reply text, as the revision dispatch holds it.
	Text string
}

// QualifyingVerdictOn returns the participant's most recent verdict on the
// candidate hash that was recorded `valid` or `revision_request`. A malformed,
// rejected or tool-step attempt has no such verdict, so a repair that
// succeeded is returned and the malformed original is not. found is false when
// the participant has none on that hash.
func (tx *Tx) QualifyingVerdictOn(turnID, participant, candidateHash string) (q QualifyingVerdict, found bool, err error) {
	err = tx.tx.QueryRow(`
		SELECT v.id, v.attempt_id, v.validation_status, COALESCE(a.text, '')
		FROM verdicts v
		JOIN attempts a ON v.attempt_id = a.id
		WHERE a.turn_id = ? AND a.participant = ? AND v.candidate_hash = ?
			AND v.validation_status IN ('valid', 'revision_request')
		ORDER BY v.journal_seq DESC
		LIMIT 1
	`, turnID, participant, candidateHash).Scan(&q.VerdictID, &q.AttemptID, &q.Status, &q.Text)
	if errors.Is(err, sql.ErrNoRows) {
		return QualifyingVerdict{}, false, nil
	}
	if err != nil {
		return QualifyingVerdict{}, false, fmt.Errorf("query qualifying verdict: %w", err)
	}
	return q, true, nil
}

// CandidateContent returns the answer text of a candidate, exactly as stored.
func (tx *Tx) CandidateContent(candidateID string) (string, error) {
	var content string
	if err := tx.tx.QueryRow(`SELECT content FROM candidates WHERE id = ?`, candidateID).Scan(&content); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("candidate not found: %w", ErrNoSuchContent)
		}
		return "", fmt.Errorf("query candidate content: %w", err)
	}
	return content, nil
}
