package journal

import (
	"database/sql"
	"fmt"
)

// Excusal is one row of turn_excusals: a reviewer left out of a round.
// AttemptID is nil when no attempt was created.
type Excusal struct {
	TurnID      string
	Round       int
	Participant string
	Cause       string
	AttemptID   *string
	// Position is the reviewer's place in the roster; it orders a round.
	Position int
}

// RecordExcusal stores x. A reviewer is excused at most once in a round.
func (tx *Tx) RecordExcusal(x Excusal) error {
	var attempt sql.NullString
	if x.AttemptID != nil {
		attempt = sql.NullString{String: *x.AttemptID, Valid: true}
	}
	if _, err := tx.tx.Exec(`INSERT INTO turn_excusals (turn_id, round, participant, cause, attempt_id, position)
		VALUES (?, ?, ?, ?, ?, ?)`, x.TurnID, x.Round, x.Participant, x.Cause, attempt, x.Position); err != nil {
		return fmt.Errorf("record excusal: %w", err)
	}
	return nil
}

// TurnExcusals returns the turn's excusals for every round, in round order and
// then in roster order.
func (tx *Tx) TurnExcusals(turnID string) ([]Excusal, error) {
	rows, err := tx.tx.Query(`SELECT round, participant, cause, attempt_id FROM turn_excusals
		WHERE turn_id = ? ORDER BY round, position, rowid`, turnID)
	if err != nil {
		return nil, fmt.Errorf("query excusals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Excusal
	for rows.Next() {
		x := Excusal{TurnID: turnID}
		var attempt sql.NullString
		if err := rows.Scan(&x.Round, &x.Participant, &x.Cause, &attempt); err != nil {
			return nil, fmt.Errorf("scan excusal: %w", err)
		}
		if attempt.Valid {
			a := attempt.String
			x.AttemptID = &a
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
