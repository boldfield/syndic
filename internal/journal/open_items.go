package journal

import (
	"database/sql"
	"errors"
	"fmt"
)

// LatestQualifyingVerdict returns the validation status, `valid` or
// `revision_request`, of the participant's most recent qualifying verdict in
// the turn. A malformed or rejected verdict row is not qualifying. found is
// false when the participant has none.
func (tx *Tx) LatestQualifyingVerdict(turnID, participant string) (status string, found bool, err error) {
	err = tx.tx.QueryRow(`
		SELECT v.validation_status
		FROM verdicts v
		JOIN attempts a ON v.attempt_id = a.id
		WHERE a.turn_id = ? AND a.participant = ? AND v.validation_status IN ('valid', 'revision_request')
		ORDER BY v.journal_seq DESC
		LIMIT 1
	`, turnID, participant).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("query latest qualifying verdict: %w", err)
	}
	return status, true, nil
}
