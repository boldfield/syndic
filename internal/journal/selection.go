package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// PhaseSelector is the phase of the attempt that asks the selector which
// preset a selecting turn runs under (v11 delta, section 4, "The request").
const PhaseSelector = "selector"

// EventKindModeSelected is the kind of the event that records a selection.
// It is written by LeaveSelecting, before any participant attempt of the turn.
const EventKindModeSelected = "mode_selected"

// Who made a selection.
const (
	SelectedBySelector      = "selector"
	SelectedByOnlyCandidate = "only_candidate"
	SelectedByFallback      = "fallback"
)

// selectingJournalMode is the mode a selecting turn carries until it has a
// preset. The column is not null and a turn that is not yet chosen has no
// mode of its own; review is the one that never claims less scrutiny than a
// turn has.
const selectingJournalMode = "review"

// ErrNotSelecting is returned when a turn is asked to leave selecting and it
// is not selecting: it never began, it already left, or it has ended.
var ErrNotSelecting = errors.New("turn is not selecting")

// ExcludedCandidate is a candidate the evaluation found inadmissible, with
// its refusal.
type ExcludedCandidate struct {
	Preset  string `json:"preset"`
	Refusal string `json:"refusal"`
}

// SelectionRecord is the immutable record of a turn's selection and the
// payload of its mode_selected event.
type SelectionRecord struct {
	TurnID string `json:"turn_id"`
	Preset string `json:"preset"`
	// By is selector, only_candidate or fallback; Cause says why a fallback
	// was chosen.
	By    string `json:"by"`
	Cause string `json:"cause,omitempty"`
	// Offered is the candidates listed to the selector, or evaluated as
	// admissible when none was asked; Excluded each inadmissible candidate.
	Offered  []string            `json:"offered"`
	Excluded []ExcludedCandidate `json:"excluded"`
	Fallback string              `json:"fallback"`
	// Context is the configured context and ContextSent what a request
	// carried, "none" when no request was sent.
	Context     string `json:"context"`
	ContextSent string `json:"context_sent"`
	AttemptID   string `json:"attempt_id,omitempty"`
	// ReasonSHA256 is the content reference of the selector's reason.
	ReasonSHA256 string `json:"reason_sha256,omitempty"`
}

// SelectingTurnParams is what a selected submit stores when it creates its
// turn (v11 delta, section 4, "Creation").
type SelectingTurnParams struct {
	RunID          string
	ConversationID string
	SubmissionID   string
	SubmissionHash string
	// Input is the user's input, stored as the turn's input message.
	Input       string
	ContextHash *string
	// FileTainted is the conversation's inherited taint.
	FileTainted bool
	// Candidates is the evaluation of every configured candidate, as JSON.
	Candidates json.RawMessage
	// TurnDeadline and TurnDeadlineMS are the deadline in force while
	// selecting: the fallback's, measured from creation.
	TurnDeadline   time.Time
	TurnDeadlineMS int64
	// BudgetJSON is the turn's budget record, with the interim limit.
	BudgetJSON json.RawMessage
	// SandboxState and OptOutNotApplied are the turn's recorded sandbox
	// state, as in TurnParams.
	SandboxState     string
	OptOutNotApplied bool
}

// CreateSelectingTurn creates a turn in the state selecting: no preset, with
// its submission identity, input, context hash, inherited taint, the
// candidates' evaluation, the deadline and the budget record. Duplicate
// submission ids are reported as ErrDuplicateSubmission.
func (tx *Tx) CreateSelectingTurn(p SelectingTurnParams) (string, error) {
	if len(p.Candidates) == 0 || !json.Valid(p.Candidates) {
		return "", fmt.Errorf("selecting turn: candidates evaluation must be valid JSON")
	}
	if len(p.BudgetJSON) == 0 {
		return "", fmt.Errorf("selecting turn: a budget record is required")
	}
	turnID, err := tx.CreateEngineTurn(TurnParams{
		RunID:          p.RunID,
		Mode:           selectingJournalMode,
		SubmissionID:   p.SubmissionID,
		SubmissionHash: p.SubmissionHash,
		TurnDeadlineMS: p.TurnDeadlineMS,
		TurnDeadline:   p.TurnDeadline,
		BudgetJSON:     p.BudgetJSON,
		ConversationID: p.ConversationID,
		ContextHash:    p.ContextHash,
		FileTainted:    p.FileTainted,
		Input:          p.Input,
		SandboxState:   p.SandboxState,

		OptOutNotApplied: p.OptOutNotApplied,
	})
	if err != nil {
		return "", err
	}
	if _, err := tx.tx.Exec(`
		UPDATE turns SET preset = NULL, quick_profile = NULL, began_selecting = 1, selection_candidates = ?
		WHERE id = ?
	`, string(p.Candidates), turnID); err != nil {
		return "", fmt.Errorf("mark selecting turn: %w", err)
	}
	return turnID, nil
}

// SelectingTurn is what the journal holds of a turn that began selecting.
type SelectingTurn struct {
	// Selecting is true while the turn has no selection record and no
	// terminal state. A turn that has ended without a record ended while
	// selecting; one with a record left selecting.
	Selecting bool
	// Candidates is the evaluation stored at creation.
	Candidates json.RawMessage
	// Selection is the selection record, nil until the turn has left
	// selecting for a preset.
	Selection *SelectionRecord
}

// SelectingTurn reads the selecting facts of a turn. ok is false for a turn
// that did not begin selecting.
func (tx *Tx) SelectingTurn(turnID string) (st SelectingTurn, ok bool, err error) {
	var began bool
	var terminal, candidates sql.NullString
	err = tx.tx.QueryRow(`
		SELECT began_selecting, terminal_state, selection_candidates FROM turns WHERE id = ?
	`, turnID).Scan(&began, &terminal, &candidates)
	if errors.Is(err, sql.ErrNoRows) {
		return SelectingTurn{}, false, ErrTurnNotFound
	}
	if err != nil {
		return SelectingTurn{}, false, fmt.Errorf("query selecting turn: %w", err)
	}
	if !began {
		return SelectingTurn{}, false, nil
	}
	st.Candidates = json.RawMessage(candidates.String)
	rec, found, err := tx.TurnSelection(turnID)
	if err != nil {
		return SelectingTurn{}, false, err
	}
	if found {
		st.Selection = &rec
	}
	st.Selecting = !found && !terminal.Valid
	return st, true, nil
}

// TurnSelection returns the turn's selection record, found false when it has
// none.
func (tx *Tx) TurnSelection(turnID string) (SelectionRecord, bool, error) {
	var rec SelectionRecord
	var cause, attemptID, reason sql.NullString
	var offered, excluded string
	err := tx.tx.QueryRow(`
		SELECT turn_id, preset, by, cause, offered, excluded, fallback, context, context_sent, attempt_id, reason_sha256
		FROM turn_selections WHERE turn_id = ?
	`, turnID).Scan(&rec.TurnID, &rec.Preset, &rec.By, &cause, &offered, &excluded, &rec.Fallback, &rec.Context, &rec.ContextSent, &attemptID, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return SelectionRecord{}, false, nil
	}
	if err != nil {
		return SelectionRecord{}, false, fmt.Errorf("query turn selection: %w", err)
	}
	rec.Cause, rec.AttemptID, rec.ReasonSHA256 = cause.String, attemptID.String, reason.String
	if err := json.Unmarshal([]byte(offered), &rec.Offered); err != nil {
		return SelectionRecord{}, false, fmt.Errorf("turn %s selection offered: %w", turnID, err)
	}
	if err := json.Unmarshal([]byte(excluded), &rec.Excluded); err != nil {
		return SelectionRecord{}, false, fmt.Errorf("turn %s selection excluded: %w", turnID, err)
	}
	return rec, true, nil
}

// LeaveSelectingParams is what taking a turn out of selecting for a chosen
// preset sets (v11 delta, section 4, "Leaving selecting").
type LeaveSelectingParams struct {
	TurnID string
	// Preset is the chosen preset and Mode the journal mode it runs in.
	Preset string
	Mode   string
	// The chosen preset's resolved deadlines, the turn deadline still
	// measured from the turn's creation, and its revision limits.
	AttemptDeadlineMS int64
	TurnDeadlineMS    int64
	TurnDeadline      time.Time
	MaxRoundsInEffect *int
	MaxRoundsCeiling  *int
	// FileTainted is the inherited taint together with what the chosen
	// preset's grants add. Taint is never cleared: a turn already tainted
	// stays so whatever is given.
	FileTainted bool
	// BudgetLimit replaces the record's limit; Projected, WorstCaseProjected
	// and Phases are the chosen candidate's projected figures. Every charge
	// and reservation already in the record is kept.
	BudgetLimit        int
	Projected          int
	WorstCaseProjected int
	Phases             json.RawMessage
	// Selection is the record to write; its TurnID and Preset are set from
	// the fields above. Reason, when not empty, is the selector's reason and
	// is stored in the content store, its hash becoming reason_sha256.
	Selection SelectionRecord
	Reason    string
}

// LeaveSelectingResult is what leaving selecting settled.
type LeaveSelectingResult struct {
	// Selection is the record as written.
	Selection SelectionRecord
	// BudgetExhausted is true when what the record has already charged is
	// over the chosen preset's limit: the record is marked exhausted and the
	// caller emits budget_exhausted and ends the turn budget:turn.
	BudgetExhausted bool
}

// LeaveSelecting takes a selecting turn to the first state of a chosen
// preset in the caller's transaction: it sets the preset, deadlines, taint,
// budget limit and projected figures, judges exhaustion against the new
// limit, writes the selection record and emits mode_selected. It returns
// ErrNotSelecting when the turn is not selecting, so whichever of this and a
// terminal transition commits first decides.
func (tx *Tx) LeaveSelecting(p LeaveSelectingParams) (LeaveSelectingResult, error) {
	st, ok, err := tx.SelectingTurn(p.TurnID)
	if err != nil {
		return LeaveSelectingResult{}, err
	}
	if !ok || !st.Selecting {
		return LeaveSelectingResult{}, ErrNotSelecting
	}
	rec := p.Selection
	rec.TurnID, rec.Preset = p.TurnID, p.Preset
	switch rec.By {
	case SelectedBySelector, SelectedByOnlyCandidate:
		if rec.Cause != "" {
			return LeaveSelectingResult{}, fmt.Errorf("leave selecting: only a fallback has a cause")
		}
	case SelectedByFallback:
		if rec.Cause == "" {
			return LeaveSelectingResult{}, fmt.Errorf("leave selecting: a fallback has a cause")
		}
	default:
		return LeaveSelectingResult{}, fmt.Errorf("leave selecting: unknown chooser %q", rec.By)
	}
	if p.Preset == "" || p.Mode == "" {
		return LeaveSelectingResult{}, fmt.Errorf("leave selecting: preset and mode are required")
	}
	if rec.Offered == nil {
		rec.Offered = []string{}
	}
	if rec.Excluded == nil {
		rec.Excluded = []ExcludedCandidate{}
	}
	if p.Reason != "" {
		if rec.ReasonSHA256, err = tx.StoreContent([]byte(p.Reason)); err != nil {
			return LeaveSelectingResult{}, err
		}
	}

	budget, err := tx.leaveSelectingBudget(p)
	if err != nil {
		return LeaveSelectingResult{}, err
	}

	var deadline *string
	if !p.TurnDeadline.IsZero() {
		d := p.TurnDeadline.Format(time.RFC3339Nano)
		deadline = &d
	}
	if _, err := tx.tx.Exec(`
		UPDATE turns SET preset = ?, mode = ?, whole_turn_deadline = ?, turn_deadline_ms = ?, attempt_deadline_ms = ?,
			max_rounds_in_effect = ?, max_rounds_ceiling = ?, file_tainted = (file_tainted OR ?), budget_json = ?
		WHERE id = ?
	`, p.Preset, p.Mode, deadline, p.TurnDeadlineMS, p.AttemptDeadlineMS, p.MaxRoundsInEffect, p.MaxRoundsCeiling, p.FileTainted, string(budget.json), p.TurnID); err != nil {
		return LeaveSelectingResult{}, fmt.Errorf("leave selecting: update turn: %w", err)
	}

	offered, err := json.Marshal(rec.Offered)
	if err != nil {
		return LeaveSelectingResult{}, err
	}
	excluded, err := json.Marshal(rec.Excluded)
	if err != nil {
		return LeaveSelectingResult{}, err
	}
	if _, err := tx.tx.Exec(`
		INSERT INTO turn_selections (turn_id, preset, by, cause, offered, excluded, fallback, context, context_sent, attempt_id, reason_sha256, selected_at)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?)
	`, p.TurnID, rec.Preset, rec.By, rec.Cause, string(offered), string(excluded), rec.Fallback, rec.Context, rec.ContextSent, rec.AttemptID, rec.ReasonSHA256, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return LeaveSelectingResult{}, fmt.Errorf("leave selecting: insert selection: %w", err)
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return LeaveSelectingResult{}, err
	}
	if _, err := tx.Emit(p.TurnID, EventKindModeSelected, payload); err != nil {
		return LeaveSelectingResult{}, err
	}
	return LeaveSelectingResult{Selection: rec, BudgetExhausted: budget.exhausted}, nil
}

type leftBudget struct {
	json      json.RawMessage
	exhausted bool
}

// leaveSelectingBudget returns the turn's budget record with the chosen
// preset's limit and projected figures installed. Members it does not name,
// reserved and charged among them, are kept as they are.
func (tx *Tx) leaveSelectingBudget(p LeaveSelectingParams) (leftBudget, error) {
	var current sql.NullString
	if err := tx.tx.QueryRow(`SELECT budget_json FROM turns WHERE id = ?`, p.TurnID).Scan(&current); err != nil {
		return leftBudget{}, fmt.Errorf("leave selecting: query budget: %w", err)
	}
	if !current.Valid {
		return leftBudget{}, fmt.Errorf("leave selecting: turn %s has no budget record", p.TurnID)
	}
	var rec map[string]json.RawMessage
	if err := json.Unmarshal([]byte(current.String), &rec); err != nil {
		return leftBudget{}, fmt.Errorf("leave selecting: budget record: %w", err)
	}
	var charged int
	if raw, ok := rec["charged"]; ok {
		if err := json.Unmarshal(raw, &charged); err != nil {
			return leftBudget{}, fmt.Errorf("leave selecting: budget charged: %w", err)
		}
	}
	set := func(key string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		rec[key] = raw
		return nil
	}
	exhausted := charged > p.BudgetLimit
	for key, v := range map[string]any{
		"limit":                p.BudgetLimit,
		"projected":            p.Projected,
		"worst_case_projected": p.WorstCaseProjected,
		"exhausted":            exhausted,
	} {
		if err := set(key, v); err != nil {
			return leftBudget{}, err
		}
	}
	if len(p.Phases) > 0 {
		rec["phases"] = p.Phases
	} else {
		delete(rec, "phases")
	}
	out, err := json.Marshal(rec)
	if err != nil {
		return leftBudget{}, err
	}
	return leftBudget{json: out, exhausted: exhausted}, nil
}

// PreviousTurn is the last ended turn of a conversation's line, as the
// selector's previous-mode context names it (v11 delta, section 5).
type PreviousTurn struct {
	TurnID string
	// Preset is the preset the turn ran under; empty with NoPreset set when
	// it ended while selecting.
	Preset   string
	NoPreset bool
	// State is the turn's terminal state.
	State string
}

// PreviousEndedTurn returns the last turn of the conversation's line that has
// a terminal state, found false for a conversation with none. An older turn
// is never substituted for it.
func (tx *Tx) PreviousEndedTurn(conversationID string) (PreviousTurn, bool, error) {
	var prev PreviousTurn
	var preset sql.NullString
	err := tx.tx.QueryRow(lineCTE+`
		SELECT t.id, t.preset, t.terminal_state
		FROM line l JOIN turns t ON t.rowid = l.turn_rowid
		WHERE t.terminal_state IS NOT NULL
		ORDER BY l.depth ASC, l.turn_rowid DESC
		LIMIT 1
	`, conversationID).Scan(&prev.TurnID, &preset, &prev.State)
	if errors.Is(err, sql.ErrNoRows) {
		return PreviousTurn{}, false, nil
	}
	if err != nil {
		return PreviousTurn{}, false, fmt.Errorf("query previous ended turn: %w", err)
	}
	prev.Preset = preset.String
	prev.NoPreset = !preset.Valid || preset.String == ""
	return prev, true, nil
}
