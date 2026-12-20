package journal

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrNoAnswerCanary is returned for a turn that has no answer_canary row: one
// that became terminal before the table existed, or without a file-tainted
// answer the history carries, or when the engine did not hold its corpus.
var ErrNoAnswerCanary = errors.New("journal: turn has no answer canary row")

// ErrAnswerCanaryUnreadable is returned for a row that cannot be read: its JSON
// is malformed, a pair is not two non-negative whole numbers, or the runs are
// not ascending and disjoint. A caller treats it as no row.
var ErrAnswerCanaryUnreadable = errors.New("journal: answer canary row cannot be read")

// AnswerRun is a kept run of an answer: an offset and a length in its bytes.
type AnswerRun struct {
	Offset, Length int
}

// AnswerCanary is what a turn's row holds: the kept runs of its answer, in
// ascending order, and the found bytes, each distinct string once.
type AnswerCanary struct {
	Runs  []AnswerRun
	Found [][]byte
}

// WriteAnswerCanary writes the turn's row. A second row for the turn is an
// error: the table is one row for a turn and never updated.
func (tx *Tx) WriteAnswerCanary(turnID string, c AnswerCanary, at time.Time) error {
	pairs := make([][2]int, len(c.Runs))
	for i, r := range c.Runs {
		pairs[i] = [2]int{r.Offset, r.Length}
	}
	runs, err := json.Marshal(pairs)
	if err != nil {
		return fmt.Errorf("encode answer canary runs: %w", err)
	}
	enc := make([]string, len(c.Found))
	for i, f := range c.Found {
		enc[i] = base64.StdEncoding.EncodeToString(f)
	}
	found, err := json.Marshal(enc)
	if err != nil {
		return fmt.Errorf("encode answer canary found: %w", err)
	}
	if _, err := tx.tx.Exec(`INSERT INTO answer_canary (turn_id, runs, found, recorded_at) VALUES (?, ?, ?, ?)`,
		turnID, string(runs), string(found), at.UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("write answer canary: %w", err)
	}
	return nil
}

// AnswerCanary reads the turn's row. It returns ErrNoAnswerCanary for a turn
// with none and ErrAnswerCanaryUnreadable for a row that cannot be read.
func (s *Store) AnswerCanary(turnID string) (c AnswerCanary, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		c, txErr = tx.AnswerCanary(turnID)
		return txErr
	})
	return c, err
}

// AnswerCanary reads the turn's row; see Store.AnswerCanary.
func (tx *Tx) AnswerCanary(turnID string) (AnswerCanary, error) {
	var runs, found string
	err := tx.tx.QueryRow(`SELECT runs, found FROM answer_canary WHERE turn_id = ?`, turnID).Scan(&runs, &found)
	if errors.Is(err, sql.ErrNoRows) {
		return AnswerCanary{}, ErrNoAnswerCanary
	}
	if err != nil {
		return AnswerCanary{}, fmt.Errorf("read answer canary: %w", err)
	}
	return parseAnswerCanary(runs, found)
}

func parseAnswerCanary(runs, found string) (AnswerCanary, error) {
	bad := func(what string) (AnswerCanary, error) {
		return AnswerCanary{}, fmt.Errorf("%w: %s", ErrAnswerCanaryUnreadable, what)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(runs), &raw); err != nil || raw == nil {
		return bad("runs is not a JSON array")
	}
	out := AnswerCanary{Runs: make([]AnswerRun, 0, len(raw))}
	end := 0
	for _, r := range raw {
		var pair []json.RawMessage
		if err := json.Unmarshal(r, &pair); err != nil || len(pair) != 2 {
			return bad("a run is not a pair")
		}
		var v [2]int
		for i, n := range pair {
			x, err := wholeNumber(string(n))
			if err != nil {
				return bad("a run holds " + string(n))
			}
			v[i] = x
		}
		if v[1] == 0 || v[0] < end {
			return bad("runs are not ascending and disjoint")
		}
		end = v[0] + v[1]
		if end < v[0] {
			return bad("a run overflows")
		}
		out.Runs = append(out.Runs, AnswerRun{Offset: v[0], Length: v[1]})
	}
	var strs []json.RawMessage
	if err := json.Unmarshal([]byte(found), &strs); err != nil || strs == nil {
		return bad("found is not a JSON array of strings")
	}
	out.Found = make([][]byte, 0, len(strs))
	for _, raw := range strs {
		var s string
		if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
			return bad("a found element is not a string")
		}
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return bad("a found string is not base64")
		}
		out.Found = append(out.Found, b)
	}
	return out, nil
}

// wholeNumber reads a non-negative whole number that fits an int.
func wholeNumber(s string) (int, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || int64(int(n)) != n {
		return 0, errors.New("not a non-negative whole number")
	}
	return int(n), nil
}

// TurnAnswer is the answer the history document carries for a turn once it is
// terminal: its candidate's content, else the text of its newest author
// attempt, else empty. It is the same read ConversationHistory makes.
func (tx *Tx) TurnAnswer(turnID string) (string, error) {
	var answer string
	if err := tx.tx.QueryRow(`
		SELECT COALESCE((SELECT c.content FROM candidates c WHERE c.id = t.candidate_id),
			(SELECT a.text FROM attempts a
				WHERE a.turn_id = t.id AND a.phase = 'author' AND a.text IS NOT NULL
				ORDER BY a.rowid DESC LIMIT 1), '')
		FROM turns t WHERE t.id = ?`, turnID).Scan(&answer); err != nil {
		return "", fmt.Errorf("read turn answer: %w", err)
	}
	return answer, nil
}

// AnswerCanaries reads the rows of several turns with one query. A turn with
// no row is absent from the result; a turn whose row cannot be read maps to
// ErrAnswerCanaryUnreadable in the second map, which a caller treats as no row.
func (tx *Tx) AnswerCanaries(turnIDs []string) (map[string]AnswerCanary, map[string]error, error) {
	rows := map[string]AnswerCanary{}
	bad := map[string]error{}
	if len(turnIDs) == 0 {
		return rows, bad, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(turnIDs)), ",")
	args := make([]any, len(turnIDs))
	for i, id := range turnIDs {
		args[i] = id
	}
	r, err := tx.tx.Query(`SELECT turn_id, runs, found FROM answer_canary WHERE turn_id IN (`+marks+`)`, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("read answer canaries: %w", err)
	}
	defer func() { _ = r.Close() }()
	for r.Next() {
		var id, runs, found string
		if err := r.Scan(&id, &runs, &found); err != nil {
			return nil, nil, fmt.Errorf("read answer canaries: %w", err)
		}
		c, perr := parseAnswerCanary(runs, found)
		if perr != nil {
			bad[id] = perr
			continue
		}
		rows[id] = c
	}
	if err := r.Err(); err != nil {
		return nil, nil, fmt.Errorf("read answer canaries: %w", err)
	}
	return rows, bad, nil
}
