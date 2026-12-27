package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// The display states of an author tool account (v5 addendum 1 section 5).
const (
	AuthorToolsLineWithheld        = "withheld"
	AuthorToolsLineNothingWithheld = "nothing_withheld"
	AuthorToolsLineNone            = "none"
)

// The limit figure of a completed account.
const (
	AuthorToolsLimitReached    = "reached"
	AuthorToolsLimitNotReached = "not-reached"
)

// The allowance figure of a completed account (v18 delta, change C6).
const (
	AuthorToolsAllowanceExhausted    = "exhausted"
	AuthorToolsAllowanceNotExhausted = "not-exhausted"
)

// AuthorToolOffered is one offered tool. ProviderName is set for a direct MCP
// tool; ByIndex marks a tool v13 defers.
type AuthorToolOffered struct {
	Name         string `json:"name"`
	ProviderName string `json:"provider_name,omitempty"`
	ByIndex      bool   `json:"by_index,omitempty"`
}

// AuthorToolReason is a withheld or withdrawn tool with its reason. Reasons
// are stored as given.
type AuthorToolReason struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// AuthorToolFigures are the figures written once the candidate is frozen.
type AuthorToolFigures struct {
	Calls int
	Bound int
	Limit string
	// Allowance is AuthorToolsAllowanceExhausted or ...NotExhausted; it is
	// empty on figures written before the figure existed.
	Allowance string
}

// AuthorToolAccountInput is what is written at a round's first author request.
type AuthorToolAccountInput struct {
	TurnID      string
	Round       int
	Participant string
	Line        string
	Offered     []AuthorToolOffered
	Withheld    []AuthorToolReason
}

// AuthorToolAccount is an account with its withdrawals applied: a withdrawn
// tool is in Withdrawn and not in Offered. Figures is nil until written.
type AuthorToolAccount struct {
	TurnID      string
	Round       int
	Participant string
	Line        string
	Offered     []AuthorToolOffered
	Withdrawn   []AuthorToolReason
	Withheld    []AuthorToolReason
	Figures     *AuthorToolFigures
}

// WriteAuthorToolAccount writes the account of a turn and round. It is
// written once; a second write for the same turn and round is an error.
func (tx *Tx) WriteAuthorToolAccount(in AuthorToolAccountInput) error {
	if in.Participant == "" {
		return fmt.Errorf("an author tool account needs a participant")
	}
	if in.Round < 0 {
		return fmt.Errorf("author tool account round %d is negative", in.Round)
	}
	switch in.Line {
	case AuthorToolsLineWithheld, AuthorToolsLineNothingWithheld, AuthorToolsLineNone:
	default:
		return fmt.Errorf("author tool account line %q is not a display state", in.Line)
	}
	offered, withheld := in.Offered, in.Withheld
	if offered == nil {
		offered = []AuthorToolOffered{}
	}
	if withheld == nil {
		withheld = []AuthorToolReason{}
	}
	seen := map[string]bool{}
	for _, o := range offered {
		if o.Name == "" || seen[o.Name] {
			return fmt.Errorf("offered tool %q is empty or repeated", o.Name)
		}
		seen[o.Name] = true
	}
	for _, w := range withheld {
		if w.Name == "" || seen[w.Name] {
			return fmt.Errorf("withheld tool %q is empty or also listed elsewhere", w.Name)
		}
		seen[w.Name] = true
	}
	var n int
	if err := tx.tx.QueryRow(`SELECT COUNT(*) FROM turns WHERE id = ?`, in.TurnID).Scan(&n); err != nil {
		return fmt.Errorf("query turn: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("turn %q not found", in.TurnID)
	}
	if err := tx.tx.QueryRow(`SELECT COUNT(*) FROM author_tool_accounts WHERE turn_id = ? AND round = ?`,
		in.TurnID, in.Round).Scan(&n); err != nil {
		return fmt.Errorf("query author tool account: %w", err)
	}
	if n > 0 {
		return fmt.Errorf("author tool account for turn %q round %d already written", in.TurnID, in.Round)
	}
	offeredJSON, err := json.Marshal(offered)
	if err != nil {
		return fmt.Errorf("marshal offered: %w", err)
	}
	withheldJSON, err := json.Marshal(withheld)
	if err != nil {
		return fmt.Errorf("marshal withheld: %w", err)
	}
	if _, err := tx.tx.Exec(`
		INSERT INTO author_tool_accounts (turn_id, round, participant, line, offered, withheld, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, in.TurnID, in.Round, in.Participant, in.Line, string(offeredJSON), string(withheldJSON), nowStamp()); err != nil {
		return fmt.Errorf("insert author tool account: %w", err)
	}
	return nil
}

// AddAuthorToolWithdrawal records that a tool offered in the account of a turn
// and round is no longer offered. It is refused when the account is absent,
// when the tool is not in the account's offered list, and when the tool is
// already withdrawn.
func (tx *Tx) AddAuthorToolWithdrawal(turnID string, round int, tool, reason string) error {
	if tool == "" {
		return fmt.Errorf("a withdrawal needs a tool name")
	}
	acct, ok, err := tx.AuthorToolAccount(turnID, round)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("turn %q round %d has no author tool account", turnID, round)
	}
	offered := false
	for _, o := range acct.Offered {
		if o.Name == tool {
			offered = true
		}
	}
	if !offered {
		for _, w := range acct.Withdrawn {
			if w.Name == tool {
				return fmt.Errorf("tool %q already withdrawn on turn %q round %d", tool, turnID, round)
			}
		}
		return fmt.Errorf("tool %q is not offered in the account of turn %q round %d", tool, turnID, round)
	}
	if _, err := tx.tx.Exec(`
		INSERT INTO author_tool_withdrawals (turn_id, round, tool_name, reason, recorded_at)
		VALUES (?, ?, ?, ?, ?)
	`, turnID, round, tool, reason, nowStamp()); err != nil {
		return fmt.Errorf("insert author tool withdrawal: %w", err)
	}
	return nil
}

// WriteAuthorToolFigures writes the figures of a turn and round once. It is
// refused when the account row is absent and when figures are already written.
func (tx *Tx) WriteAuthorToolFigures(turnID string, round int, f AuthorToolFigures) error {
	if f.Calls < 0 || f.Bound < 0 {
		return fmt.Errorf("author tool figures cannot be negative")
	}
	if f.Limit != AuthorToolsLimitReached && f.Limit != AuthorToolsLimitNotReached {
		return fmt.Errorf("author tool limit %q is neither reached nor not-reached", f.Limit)
	}
	if f.Allowance != AuthorToolsAllowanceExhausted && f.Allowance != AuthorToolsAllowanceNotExhausted {
		return fmt.Errorf("author tool allowance %q is neither exhausted nor not-exhausted", f.Allowance)
	}
	_, ok, err := tx.AuthorToolAccount(turnID, round)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("turn %q round %d has no author tool account", turnID, round)
	}
	var n int
	if err := tx.tx.QueryRow(`SELECT COUNT(*) FROM author_tool_figures WHERE turn_id = ? AND round = ?`,
		turnID, round).Scan(&n); err != nil {
		return fmt.Errorf("query author tool figures: %w", err)
	}
	if n > 0 {
		return fmt.Errorf("author tool figures for turn %q round %d already written", turnID, round)
	}
	if _, err := tx.tx.Exec(`
		INSERT INTO author_tool_figures (turn_id, round, calls, bound, call_limit, allowance, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, turnID, round, f.Calls, f.Bound, f.Limit, f.Allowance, nowStamp()); err != nil {
		return fmt.Errorf("insert author tool figures: %w", err)
	}
	return nil
}

// AuthorToolAccount reads the account of a turn and round with its
// withdrawals applied and its figures when present. ok is false when the turn
// has no account for that round.
func (tx *Tx) AuthorToolAccount(turnID string, round int) (acct *AuthorToolAccount, ok bool, err error) {
	var offeredJSON, withheldJSON string
	a := &AuthorToolAccount{TurnID: turnID, Round: round}
	err = tx.tx.QueryRow(`
		SELECT participant, line, offered, withheld FROM author_tool_accounts WHERE turn_id = ? AND round = ?
	`, turnID, round).Scan(&a.Participant, &a.Line, &offeredJSON, &withheldJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("query author tool account: %w", err)
	}
	var built []AuthorToolOffered
	if err := json.Unmarshal([]byte(offeredJSON), &built); err != nil {
		return nil, false, fmt.Errorf("decode offered: %w", err)
	}
	a.Withheld = []AuthorToolReason{}
	if err := json.Unmarshal([]byte(withheldJSON), &a.Withheld); err != nil {
		return nil, false, fmt.Errorf("decode withheld: %w", err)
	}

	rows, err := tx.tx.Query(`
		SELECT tool_name, reason FROM author_tool_withdrawals WHERE turn_id = ? AND round = ? ORDER BY id
	`, turnID, round)
	if err != nil {
		return nil, false, fmt.Errorf("query author tool withdrawals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	a.Withdrawn = []AuthorToolReason{}
	gone := map[string]bool{}
	for rows.Next() {
		var w AuthorToolReason
		if err := rows.Scan(&w.Name, &w.Reason); err != nil {
			return nil, false, fmt.Errorf("scan author tool withdrawal: %w", err)
		}
		a.Withdrawn = append(a.Withdrawn, w)
		gone[w.Name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate author tool withdrawals: %w", err)
	}
	a.Offered = []AuthorToolOffered{}
	for _, o := range built {
		if !gone[o.Name] {
			a.Offered = append(a.Offered, o)
		}
	}

	var f AuthorToolFigures
	var allowance sql.NullString
	err = tx.tx.QueryRow(`
		SELECT calls, bound, call_limit, allowance FROM author_tool_figures WHERE turn_id = ? AND round = ?
	`, turnID, round).Scan(&f.Calls, &f.Bound, &f.Limit, &allowance)
	switch {
	case err == nil:
		f.Allowance = allowance.String
		a.Figures = &f
	case !errors.Is(err, sql.ErrNoRows):
		return nil, false, fmt.Errorf("query author tool figures: %w", err)
	}
	return a, true, nil
}

// LatestAuthorToolAccount reads the account of a turn's latest round. ok is
// false when the turn has no account.
func (tx *Tx) LatestAuthorToolAccount(turnID string) (*AuthorToolAccount, bool, error) {
	var round int
	err := tx.tx.QueryRow(`SELECT MAX(round) FROM author_tool_accounts WHERE turn_id = ?`, turnID).Scan(&round)
	if err != nil {
		// MAX over no rows is NULL, which does not scan into an int.
		var n int
		if cerr := tx.tx.QueryRow(`SELECT COUNT(*) FROM author_tool_accounts WHERE turn_id = ?`, turnID).Scan(&n); cerr == nil && n == 0 {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("query latest author tool round: %w", err)
	}
	return tx.AuthorToolAccount(turnID, round)
}

// PrecedingTurnAuthorToolAccount reads the latest-round account of the turn
// that precedes turnID in its conversation in journal order. ok is false when
// there is no preceding turn or that turn has no account; the next turn after
// a turn journaled before the account existed therefore has no predecessor
// account.
func (tx *Tx) PrecedingTurnAuthorToolAccount(turnID string) (*AuthorToolAccount, bool, error) {
	var prev string
	err := tx.tx.QueryRow(`
		SELECT p.id FROM turns t JOIN turns p ON p.conversation_id = t.conversation_id AND p.rowid < t.rowid
		WHERE t.id = ? ORDER BY p.rowid DESC LIMIT 1
	`, turnID).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("query preceding turn: %w", err)
	}
	return tx.LatestAuthorToolAccount(prev)
}
