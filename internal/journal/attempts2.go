package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// ErrNoSuchHold is returned when a hold is not found or already released.
var ErrNoSuchHold = errors.New("no such hold")

// AttemptParams contains parameters for BeginAttemptWith.
type AttemptParams struct {
	TurnID                string
	Participant           string
	Phase                 string
	Epoch                 int
	Deadline              *time.Time
	RepairOf              string
	Delimiter             string
	MaxOutputTokens       int
	EstimatedPromptTokens int
}

// GroupMember represents a member of a resource group.
type GroupMember struct {
	EndpointName string `json:"endpoint_name"`
	Model        string `json:"model"`
}

// Hold represents a capacity hold.
type Hold struct {
	AttemptID      string
	Pool           string
	EndpointName   string
	Model          string
	Group          []GroupMember
	HeldSince      time.Time
	ReleasedAt     *time.Time
	ReleasedHow    string
	ReleasedReason string
}

// BeginAttemptWith inserts a pending attempt with the given parameters.
// It also inserts the first attempt_dispatches row with dispatch_index 0.
func (tx *Tx) BeginAttemptWith(p AttemptParams) (string, error) {
	attemptID, err := generateID()
	if err != nil {
		return "", err
	}

	var deadlineStr *string
	if p.Deadline != nil {
		ds := p.Deadline.Format(time.RFC3339)
		deadlineStr = &ds
	}

	var repairOfPtr *string
	if p.RepairOf != "" {
		repairOfPtr = &p.RepairOf
	}

	dispatchedAt := time.Now().UTC().Format(time.RFC3339)

	journalSeq, err := tx.nextJournalSeq()
	if err != nil {
		return "", err
	}

	if _, err := tx.tx.Exec(`
		INSERT INTO attempts (id, turn_id, participant, phase, epoch, dispatched_at, deadline, state, repair_of, delimiter, max_output_tokens, estimated_prompt_tokens, journal_seq)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?)
	`, attemptID, p.TurnID, p.Participant, p.Phase, p.Epoch, dispatchedAt, deadlineStr, repairOfPtr, p.Delimiter, p.MaxOutputTokens, p.EstimatedPromptTokens, journalSeq); err != nil {
		return "", fmt.Errorf("insert attempt: %w", err)
	}

	// The reservation is written only once it is known: here when the caller
	// has already reserved, otherwise by SetAttemptEstimate after the grant. A
	// send the budget refuses keeps a null reservation.
	var reserved any
	if p.EstimatedPromptTokens > 0 {
		reserved = int64(p.EstimatedPromptTokens) + int64(p.MaxOutputTokens)
	}
	if _, err := tx.tx.Exec(`
		INSERT INTO attempt_dispatches (attempt_id, dispatch_index, dispatched_at, reserved_tokens)
		VALUES (?, 0, ?, ?)
	`, attemptID, dispatchedAt, reserved); err != nil {
		return "", fmt.Errorf("insert attempt dispatch: %w", err)
	}

	return attemptID, nil
}

// RecordRetryDispatch increments the retry_count and inserts the next attempt_dispatches row.
// It errors unless the attempt is in pending state.
func (tx *Tx) RecordRetryDispatch(attemptID string) (int, error) {
	var state string
	if err := tx.tx.QueryRow(`
		SELECT state FROM attempts WHERE id = ?
	`, attemptID).Scan(&state); err != nil {
		return 0, fmt.Errorf("query attempt state: %w", err)
	}

	if state != "pending" {
		return 0, fmt.Errorf("attempt not in pending state: %s", state)
	}

	var currentRetryCount int
	if err := tx.tx.QueryRow(`
		SELECT COALESCE(retry_count, 0) FROM attempts WHERE id = ?
	`, attemptID).Scan(&currentRetryCount); err != nil {
		return 0, fmt.Errorf("query retry count: %w", err)
	}

	newRetryCount := currentRetryCount + 1

	if _, err := tx.tx.Exec(`
		UPDATE attempts SET retry_count = ? WHERE id = ?
	`, newRetryCount, attemptID); err != nil {
		return 0, fmt.Errorf("update retry count: %w", err)
	}

	dispatchedAt := time.Now().UTC().Format(time.RFC3339)

	if _, err := tx.tx.Exec(`
		INSERT INTO attempt_dispatches (attempt_id, dispatch_index, dispatched_at)
		VALUES (?, ?, ?)
	`, attemptID, newRetryCount, dispatchedAt); err != nil {
		return 0, fmt.Errorf("insert retry dispatch: %w", err)
	}

	return newRetryCount, nil
}

// SetAttemptGate sets the gate_error field for an attempt.
func (tx *Tx) SetAttemptGate(attemptID, gateError string) error {
	if _, err := tx.tx.Exec(`
		UPDATE attempts SET gate_error = ? WHERE id = ?
	`, gateError, attemptID); err != nil {
		return fmt.Errorf("update gate error: %w", err)
	}
	return nil
}

// SetAttemptCommentary sets the commentary field for an attempt.
func (tx *Tx) SetAttemptCommentary(attemptID, commentary string) error {
	if _, err := tx.tx.Exec(`
		UPDATE attempts SET commentary = ? WHERE id = ?
	`, commentary, attemptID); err != nil {
		return fmt.Errorf("update commentary: %w", err)
	}
	return nil
}

// SetAttemptUsage sets the usage fields for an attempt.
// It leaves both cache figures null.
func (tx *Tx) SetAttemptUsage(attemptID string, prompt, completion int) error {
	return tx.SetAttemptUsageWithCache(attemptID, prompt, completion, nil, nil)
}

// SetAttemptUsageWithCache sets the usage fields for an attempt with the
// cache-read and cache-write figures, each null when nil.
func (tx *Tx) SetAttemptUsageWithCache(attemptID string, prompt, completion int, cacheRead, cacheWrite *int64) error {
	if _, err := tx.tx.Exec(`
		UPDATE attempts SET usage_prompt = ?, usage_completion = ?, usage_cache_read = ?, usage_cache_write = ? WHERE id = ?
	`, prompt, completion, cacheRead, cacheWrite, attemptID); err != nil {
		return fmt.Errorf("update usage: %w", err)
	}
	return nil
}

// OpenHold stores a capacity hold.
// The Group is sorted by endpoint name then model and stored as JSON.
// Opening a second hold for the same attempt or an empty group is an error.
func (tx *Tx) OpenHold(h Hold) error {
	if len(h.Group) == 0 {
		return fmt.Errorf("group cannot be empty")
	}

	var existingCount int
	if err := tx.tx.QueryRow(`
		SELECT COUNT(*) FROM capacity_holds WHERE attempt_id = ?
	`, h.AttemptID).Scan(&existingCount); err != nil {
		return fmt.Errorf("check existing hold: %w", err)
	}

	if existingCount > 0 {
		return fmt.Errorf("hold already exists for this attempt")
	}

	sorted := make([]GroupMember, len(h.Group))
	copy(sorted, h.Group)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].EndpointName != sorted[j].EndpointName {
			return sorted[i].EndpointName < sorted[j].EndpointName
		}
		return sorted[i].Model < sorted[j].Model
	})

	groupJSON, err := json.Marshal(sorted)
	if err != nil {
		return fmt.Errorf("marshal group: %w", err)
	}

	heldSince := h.HeldSince.UTC().Format(time.RFC3339)

	if _, err := tx.tx.Exec(`
		INSERT INTO capacity_holds (attempt_id, pool, endpoint_name, model, group_json, held_since)
		VALUES (?, ?, ?, ?, ?, ?)
	`, h.AttemptID, h.Pool, h.EndpointName, h.Model, string(groupJSON), heldSince); err != nil {
		return fmt.Errorf("insert hold: %w", err)
	}

	return nil
}

// HasHold reports whether the attempt has a hold row, released or not.
func (tx *Tx) HasHold(attemptID string) (bool, error) {
	var n int
	if err := tx.tx.QueryRow(`
		SELECT COUNT(*) FROM capacity_holds WHERE attempt_id = ?
	`, attemptID).Scan(&n); err != nil {
		return false, fmt.Errorf("check hold row: %w", err)
	}
	return n > 0, nil
}

// ReleaseHold releases a hold, recording how and reason.
// It errors if the hold is already released or does not exist.
// Valid values for how are: server_confirmed, late_result, operator, operator_timeout.
func (tx *Tx) ReleaseHold(attemptID, how, reason string) error {
	validHow := map[string]bool{
		"server_confirmed": true,
		"late_result":      true,
		"operator":         true,
		"operator_timeout": true,
	}

	if !validHow[how] {
		return fmt.Errorf("invalid release method: %s", how)
	}

	var currentReleasedAt sql.NullString
	if err := tx.tx.QueryRow(`
		SELECT released_at FROM capacity_holds WHERE attempt_id = ?
	`, attemptID).Scan(&currentReleasedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoSuchHold
		}
		return fmt.Errorf("query hold: %w", err)
	}

	if currentReleasedAt.Valid {
		return ErrNoSuchHold
	}

	releasedAt := time.Now().UTC().Format(time.RFC3339)

	if _, err := tx.tx.Exec(`
		UPDATE capacity_holds SET released_at = ?, released_how = ?, released_reason = ? WHERE attempt_id = ?
	`, releasedAt, how, reason, attemptID); err != nil {
		return fmt.Errorf("update hold: %w", err)
	}

	return nil
}

// UnreleasedHolds returns all holds with null released_at, oldest first.
func (tx *Tx) UnreleasedHolds() ([]Hold, error) {
	rows, err := tx.tx.Query(`
		SELECT attempt_id, pool, endpoint_name, model, group_json, held_since
		FROM capacity_holds
		WHERE released_at IS NULL
		ORDER BY held_since ASC, attempt_id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("query unreleased holds: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var holds []Hold
	for rows.Next() {
		var h Hold
		var heldSinceStr string
		var groupJSONStr string

		if err := rows.Scan(&h.AttemptID, &h.Pool, &h.EndpointName, &h.Model, &groupJSONStr, &heldSinceStr); err != nil {
			return nil, fmt.Errorf("scan hold: %w", err)
		}

		heldSince, err := parseTime(heldSinceStr)
		if err != nil {
			return nil, fmt.Errorf("parse held_since: %w", err)
		}
		h.HeldSince = heldSince

		var group []GroupMember
		if err := json.Unmarshal([]byte(groupJSONStr), &group); err != nil {
			return nil, fmt.Errorf("unmarshal group: %w", err)
		}
		h.Group = group

		holds = append(holds, h)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate holds: %w", err)
	}

	return holds, nil
}

// OpenBlockFor opens a block with an engine-generated ID and stores the reviewer's ID.
func (tx *Tx) OpenBlockFor(verdictID, reviewerBlockID, candidateHash, severity, evidence, remedy string) (string, error) {
	var parsedVerdict sql.NullString
	if err := tx.tx.QueryRow(`
		SELECT parsed_verdict FROM verdicts WHERE id = ?
	`, verdictID).Scan(&parsedVerdict); err != nil {
		return "", fmt.Errorf("query verdict: %w", err)
	}

	if !parsedVerdict.Valid || parsedVerdict.String != "block" {
		return "", fmt.Errorf("verdict is not a block")
	}

	blockID := verdictID + ":" + reviewerBlockID

	if _, err := tx.tx.Exec(`
		INSERT INTO blocks (id, verdict_id, candidate_hash, severity, evidence, remedy, state, reviewer_block_id)
		VALUES (?, ?, ?, ?, ?, ?, 'open', ?)
	`, blockID, verdictID, candidateHash, severity, evidence, remedy, reviewerBlockID); err != nil {
		return "", fmt.Errorf("insert block: %w", err)
	}

	return blockID, nil
}

// Store wrapper methods

// BeginAttemptWith wraps tx.BeginAttemptWith in a Store transaction.
func (s *Store) BeginAttemptWith(p AttemptParams) (attemptID string, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		attemptID, txErr = tx.BeginAttemptWith(p)
		return txErr
	})
	return attemptID, err
}

// RecordRetryDispatch wraps tx.RecordRetryDispatch in a Store transaction.
func (s *Store) RecordRetryDispatch(attemptID string) (retryCount int, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		retryCount, txErr = tx.RecordRetryDispatch(attemptID)
		return txErr
	})
	return retryCount, err
}

// SetAttemptGate wraps tx.SetAttemptGate in a Store transaction.
func (s *Store) SetAttemptGate(attemptID, gateError string) error {
	return s.Tx(func(tx *Tx) error {
		return tx.SetAttemptGate(attemptID, gateError)
	})
}

// SetAttemptCommentary wraps tx.SetAttemptCommentary in a Store transaction.
func (s *Store) SetAttemptCommentary(attemptID, commentary string) error {
	return s.Tx(func(tx *Tx) error {
		return tx.SetAttemptCommentary(attemptID, commentary)
	})
}

// SetAttemptUsage wraps tx.SetAttemptUsage in a Store transaction.
func (s *Store) SetAttemptUsage(attemptID string, prompt, completion int) error {
	return s.Tx(func(tx *Tx) error {
		return tx.SetAttemptUsage(attemptID, prompt, completion)
	})
}

// OpenHold wraps tx.OpenHold in a Store transaction.
func (s *Store) OpenHold(h Hold) error {
	return s.Tx(func(tx *Tx) error {
		return tx.OpenHold(h)
	})
}

// ReleaseHold wraps tx.ReleaseHold in a Store transaction.
func (s *Store) ReleaseHold(attemptID, how, reason string) error {
	return s.Tx(func(tx *Tx) error {
		return tx.ReleaseHold(attemptID, how, reason)
	})
}

// UnreleasedHolds wraps tx.UnreleasedHolds in a Store transaction.
func (s *Store) UnreleasedHolds() ([]Hold, error) {
	var holds []Hold
	err := s.Tx(func(tx *Tx) error {
		var txErr error
		holds, txErr = tx.UnreleasedHolds()
		return txErr
	})
	return holds, err
}

// OpenBlockFor wraps tx.OpenBlockFor in a Store transaction.
func (s *Store) OpenBlockFor(verdictID, reviewerBlockID, candidateHash, severity, evidence, remedy string) (blockID string, err error) {
	err = s.Tx(func(tx *Tx) error {
		var txErr error
		blockID, txErr = tx.OpenBlockFor(verdictID, reviewerBlockID, candidateHash, severity, evidence, remedy)
		return txErr
	})
	return blockID, err
}

// SetAttemptEstimate records the estimated prompt token count of an attempt
// whose messages could only be built once its row existed.
func (tx *Tx) SetAttemptEstimate(attemptID string, estimatedPromptTokens int) error {
	if _, err := tx.tx.Exec(`
		UPDATE attempts SET estimated_prompt_tokens = ? WHERE id = ?
	`, estimatedPromptTokens, attemptID); err != nil {
		return fmt.Errorf("update estimated prompt tokens: %w", err)
	}
	// The first send's reservation is the estimate plus the output bound.
	if _, err := tx.tx.Exec(`
		UPDATE attempt_dispatches
		SET reserved_tokens = ? + (SELECT COALESCE(max_output_tokens, 0) FROM attempts WHERE id = ?)
		WHERE attempt_id = ? AND dispatch_index = 0
	`, estimatedPromptTokens, attemptID, attemptID); err != nil {
		return fmt.Errorf("update first send reservation: %w", err)
	}
	return nil
}

// GetHold returns the hold of an attempt, released or not. The bool is false
// when the attempt has none.
func (s *Store) GetHold(attemptID string) (Hold, bool, error) {
	var h Hold
	var found bool
	err := s.Tx(func(tx *Tx) error {
		var heldSince, groupJSON string
		var releasedAt, how, reason sql.NullString
		err := tx.tx.QueryRow(`
			SELECT attempt_id, pool, endpoint_name, model, group_json, held_since, released_at, released_how, released_reason
			FROM capacity_holds WHERE attempt_id = ?
		`, attemptID).Scan(&h.AttemptID, &h.Pool, &h.EndpointName, &h.Model, &groupJSON, &heldSince, &releasedAt, &how, &reason)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("query hold: %w", err)
		}
		found = true
		if h.HeldSince, err = parseTime(heldSince); err != nil {
			return fmt.Errorf("parse held_since: %w", err)
		}
		if err := json.Unmarshal([]byte(groupJSON), &h.Group); err != nil {
			return fmt.Errorf("unmarshal group: %w", err)
		}
		if releasedAt.Valid {
			at, err := parseTime(releasedAt.String)
			if err != nil {
				return fmt.Errorf("parse released_at: %w", err)
			}
			h.ReleasedAt = &at
		}
		h.ReleasedHow, h.ReleasedReason = how.String, reason.String
		return nil
	})
	return h, found, err
}

// SetAttemptText sets the reply text of an attempt.
func (tx *Tx) SetAttemptText(attemptID, text string) error {
	if _, err := tx.tx.Exec(`
		UPDATE attempts SET text = ? WHERE id = ?
	`, text, attemptID); err != nil {
		return fmt.Errorf("update text: %w", err)
	}
	return nil
}

// AttemptTexts returns the reply text of each of the turn's attempts that
// has one, by attempt id.
func (s *Store) AttemptTexts(turnID string) (map[string]string, error) {
	out := map[string]string{}
	err := s.Tx(func(tx *Tx) error {
		rows, err := tx.tx.Query(`
			SELECT id, text FROM attempts WHERE turn_id = ? AND text IS NOT NULL
		`, turnID)
		if err != nil {
			return fmt.Errorf("query attempt texts: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, text string
			if err := rows.Scan(&id, &text); err != nil {
				return fmt.Errorf("scan attempt text: %w", err)
			}
			out[id] = text
		}
		return rows.Err()
	})
	return out, err
}

// ProbeAttemptParams contains parameters for BeginProbeAttempt.
type ProbeAttemptParams struct {
	RunID string
	// Participant is the roster participant the probe is for; empty for a
	// referee identity that no participant names.
	Participant string
	Endpoint    string
	Model       string
	Pool        string
	// Group is the pool's {endpoint, model} members, which an uncertain-capacity
	// hold on this request would carry.
	Group []GroupMember
	// Step is the probe step the request belongs to.
	Step string
}

// ProbeAttempt is what a probe attempt row records about the request it
// stands for.
type ProbeAttempt struct {
	AttemptID   string
	RunID       string
	Participant string
	Endpoint    string
	Model       string
	Pool        string
	Group       []GroupMember
	Step        string
}

// BeginProbeAttempt inserts a pending attempt of phase "probe" for one probe
// request. It belongs to the run rather than to a turn.
func (tx *Tx) BeginProbeAttempt(p ProbeAttemptParams) (string, error) {
	if p.RunID == "" || p.Endpoint == "" || p.Model == "" {
		return "", fmt.Errorf("probe attempt needs a run, an endpoint and a model")
	}
	attemptID, err := generateID()
	if err != nil {
		return "", err
	}
	sorted := make([]GroupMember, len(p.Group))
	copy(sorted, p.Group)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].EndpointName != sorted[j].EndpointName {
			return sorted[i].EndpointName < sorted[j].EndpointName
		}
		return sorted[i].Model < sorted[j].Model
	})
	groupJSON, err := json.Marshal(sorted)
	if err != nil {
		return "", fmt.Errorf("marshal group: %w", err)
	}
	journalSeq, err := tx.nextJournalSeq()
	if err != nil {
		return "", err
	}
	dispatchedAt := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.tx.Exec(`
		INSERT INTO attempts (id, participant, phase, epoch, dispatched_at, state, journal_seq,
			probe_run_id, probe_endpoint, probe_model, probe_pool, probe_group, probe_step)
		VALUES (?, ?, 'probe', 1, ?, 'pending', ?, ?, ?, ?, ?, ?, ?)
	`, attemptID, p.Participant, dispatchedAt, journalSeq,
		p.RunID, p.Endpoint, p.Model, p.Pool, string(groupJSON), p.Step); err != nil {
		return "", fmt.Errorf("insert probe attempt: %w", err)
	}
	if _, err := tx.tx.Exec(`
		INSERT INTO attempt_dispatches (attempt_id, dispatch_index, dispatched_at)
		VALUES (?, 0, ?)
	`, attemptID, dispatchedAt); err != nil {
		return "", fmt.Errorf("insert attempt dispatch: %w", err)
	}
	return attemptID, nil
}

// GetProbeAttempt returns what a probe attempt row records. found is false for
// an attempt that is not a probe attempt.
func (tx *Tx) GetProbeAttempt(attemptID string) (pa ProbeAttempt, found bool, err error) {
	var runID, endpoint, model, pool, group, step sql.NullString
	err = tx.tx.QueryRow(`
		SELECT participant, probe_run_id, probe_endpoint, probe_model, probe_pool, probe_group, probe_step
		FROM attempts WHERE id = ?
	`, attemptID).Scan(&pa.Participant, &runID, &endpoint, &model, &pool, &group, &step)
	if errors.Is(err, sql.ErrNoRows) {
		return ProbeAttempt{}, false, nil
	}
	if err != nil {
		return ProbeAttempt{}, false, fmt.Errorf("query probe attempt: %w", err)
	}
	if !runID.Valid {
		return ProbeAttempt{}, false, nil
	}
	pa.AttemptID = attemptID
	pa.RunID = runID.String
	pa.Endpoint = endpoint.String
	pa.Model = model.String
	pa.Pool = pool.String
	pa.Step = step.String
	if group.Valid && group.String != "" {
		if err := json.Unmarshal([]byte(group.String), &pa.Group); err != nil {
			return ProbeAttempt{}, false, fmt.Errorf("unmarshal probe group: %w", err)
		}
	}
	return pa, true, nil
}

// CompleteProbeAttempt ends a pending probe attempt whose request is settled,
// releasing its slot: the response came back, or nothing was sent. status is
// "complete" or "error"; transportStatus says why.
func (tx *Tx) CompleteProbeAttempt(attemptID, status, transportStatus string) error {
	return tx.CompleteAttempt(attemptID, "", 0, "", status, "", transportStatus)
}

// Attempt states the failure-handling journal adds to v4's. The stored value
// of an in-flight attempt is v4's "pending".
const (
	AttemptInFlight = "pending"
	AttemptWaiting  = "waiting"
)

// SendResult is what a send's dispatch row records about its result.
type SendResult struct {
	// FailureClass is the class of the result (v10 section 1).
	FailureClass string
	// ServerWaitMs is the wait the server stated; nil when it stated none.
	ServerWaitMs *int64
	// ServerWaitUnbounded marks a stated wait that has no end.
	ServerWaitUnbounded bool
}

// Dispatch is a row of attempt_dispatches.
type Dispatch struct {
	AttemptID                string
	Index                    int
	DispatchedAt             time.Time
	FailureClass             string
	ServerWaitMs             *int64
	ServerWaitUnbounded      bool
	HealthGenerationMember   *int64
	HealthGenerationEndpoint *int64
	ReservedTokens           *int64
	UsagePrompt              *int64
	UsageCompletion          *int64
	UsageCacheRead           *int64
	UsageCacheWrite          *int64
	// Settlement is the number of tokens charged for the send; nil until
	// settled, 0 for a reservation credited back in full.
	Settlement *int64
	SettledAt  *time.Time
}

func requireOneRow(res sql.Result, what string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n != 1 {
		return fmt.Errorf("%s: no such dispatch", what)
	}
	return nil
}

// RecordSendReservation records the reservation and the health generations a
// send was made under on its dispatch row.
func (tx *Tx) RecordSendReservation(attemptID string, dispatchIndex int, reservedTokens, generationMember, generationEndpoint int64) error {
	res, err := tx.tx.Exec(`
		UPDATE attempt_dispatches
		SET reserved_tokens = ?, health_generation_member = ?, health_generation_endpoint = ?
		WHERE attempt_id = ? AND dispatch_index = ?
	`, reservedTokens, generationMember, generationEndpoint, attemptID, dispatchIndex)
	if err != nil {
		return fmt.Errorf("record send reservation: %w", err)
	}
	return requireOneRow(res, "record send reservation")
}

// SetSendHealthGenerations records the generations of a send's member row and
// endpoint row on its dispatch row.
func (tx *Tx) SetSendHealthGenerations(attemptID string, dispatchIndex int, generationMember, generationEndpoint int64) error {
	res, err := tx.tx.Exec(`
		UPDATE attempt_dispatches SET health_generation_member = ?, health_generation_endpoint = ?
		WHERE attempt_id = ? AND dispatch_index = ?
	`, generationMember, generationEndpoint, attemptID, dispatchIndex)
	if err != nil {
		return fmt.Errorf("set send health generations: %w", err)
	}
	return requireOneRow(res, "set send health generations")
}

// SetSendReservation records the tokens a send reserved on its dispatch row,
// for a send whose row was written by RecordRetryDispatch.
func (tx *Tx) SetSendReservation(attemptID string, dispatchIndex int, reservedTokens int64) error {
	res, err := tx.tx.Exec(`
		UPDATE attempt_dispatches SET reserved_tokens = ? WHERE attempt_id = ? AND dispatch_index = ?
	`, reservedTokens, attemptID, dispatchIndex)
	if err != nil {
		return fmt.Errorf("set send reservation: %w", err)
	}
	return requireOneRow(res, "set send reservation")
}

// RecordSendResult records a send's failure class and server-stated wait on
// its dispatch row.
func (tx *Tx) RecordSendResult(attemptID string, dispatchIndex int, r SendResult) error {
	if r.FailureClass == "" {
		return fmt.Errorf("record send result: empty failure class")
	}
	if r.ServerWaitUnbounded && r.ServerWaitMs != nil {
		return fmt.Errorf("record send result: a wait is bounded or unbounded, not both")
	}
	res, err := tx.tx.Exec(`
		UPDATE attempt_dispatches
		SET failure_class = ?, server_wait_ms = ?, server_wait_unbounded = ?
		WHERE attempt_id = ? AND dispatch_index = ?
	`, r.FailureClass, r.ServerWaitMs, r.ServerWaitUnbounded, attemptID, dispatchIndex)
	if err != nil {
		return fmt.Errorf("record send result: %w", err)
	}
	return requireOneRow(res, "record send result")
}

// SettleDispatch settles a send's reservation: charge tokens are charged, 0
// crediting the reservation back in full, with the usage the result reported
// (nil when none). It returns whether the row changed. An unsettled row is
// settled; a settled row is left unchanged by the same values or by a lower
// charge, and a higher charge raises it, as a late result may (v10 section 2).
func (tx *Tx) SettleDispatch(attemptID string, dispatchIndex int, charge int64, usagePrompt, usageCompletion *int64) (bool, error) {
	return tx.SettleDispatchWithCache(attemptID, dispatchIndex, charge, usagePrompt, usageCompletion, nil, nil)
}

// SettleDispatchWithCache is SettleDispatch with the cache-read and
// cache-write figures, each kept as it was when nil, as the two counts are.
func (tx *Tx) SettleDispatchWithCache(attemptID string, dispatchIndex int, charge int64, usagePrompt, usageCompletion, cacheRead, cacheWrite *int64) (bool, error) {
	if charge < 0 {
		return false, fmt.Errorf("settle dispatch: negative charge %d", charge)
	}
	var settlement sql.NullInt64
	if err := tx.tx.QueryRow(`
		SELECT settlement FROM attempt_dispatches WHERE attempt_id = ? AND dispatch_index = ?
	`, attemptID, dispatchIndex).Scan(&settlement); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("settle dispatch: no such dispatch")
		}
		return false, fmt.Errorf("settle dispatch: %w", err)
	}
	if settlement.Valid && charge <= settlement.Int64 {
		return false, nil
	}
	settledAt := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.tx.Exec(`
		UPDATE attempt_dispatches
		SET settlement = ?, settled_at = ?,
			usage_prompt = COALESCE(?, usage_prompt), usage_completion = COALESCE(?, usage_completion),
			usage_cache_read = COALESCE(?, usage_cache_read), usage_cache_write = COALESCE(?, usage_cache_write)
		WHERE attempt_id = ? AND dispatch_index = ?
	`, charge, settledAt, usagePrompt, usageCompletion, cacheRead, cacheWrite, attemptID, dispatchIndex); err != nil {
		return false, fmt.Errorf("settle dispatch: %w", err)
	}
	return true, nil
}

// GetDispatch returns a send's dispatch row. found is false when there is none.
func (tx *Tx) GetDispatch(attemptID string, dispatchIndex int) (d Dispatch, found bool, err error) {
	var dispatchedAt string
	var class, settledAt sql.NullString
	var wait, gm, ge, reserved, up, uc, cacheRead, cacheWrite, settlement sql.NullInt64
	err = tx.tx.QueryRow(`
		SELECT attempt_id, dispatch_index, dispatched_at, failure_class, server_wait_ms, server_wait_unbounded,
			health_generation_member, health_generation_endpoint, reserved_tokens,
			usage_prompt, usage_completion, usage_cache_read, usage_cache_write, settlement, settled_at
		FROM attempt_dispatches WHERE attempt_id = ? AND dispatch_index = ?
	`, attemptID, dispatchIndex).Scan(&d.AttemptID, &d.Index, &dispatchedAt, &class, &wait, &d.ServerWaitUnbounded,
		&gm, &ge, &reserved, &up, &uc, &cacheRead, &cacheWrite, &settlement, &settledAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, false, nil
	}
	if err != nil {
		return Dispatch{}, false, fmt.Errorf("query dispatch: %w", err)
	}
	if d.DispatchedAt, err = parseTime(dispatchedAt); err != nil {
		return Dispatch{}, false, fmt.Errorf("parse dispatched_at: %w", err)
	}
	d.FailureClass = class.String
	ptr := func(n sql.NullInt64) *int64 {
		if !n.Valid {
			return nil
		}
		v := n.Int64
		return &v
	}
	d.ServerWaitMs, d.HealthGenerationMember, d.HealthGenerationEndpoint = ptr(wait), ptr(gm), ptr(ge)
	d.ReservedTokens, d.UsagePrompt, d.UsageCompletion, d.Settlement = ptr(reserved), ptr(up), ptr(uc), ptr(settlement)
	d.UsageCacheRead, d.UsageCacheWrite = ptr(cacheRead), ptr(cacheWrite)
	if settledAt.Valid {
		at, err := parseTime(settledAt.String)
		if err != nil {
			return Dispatch{}, false, fmt.Errorf("parse settled_at: %w", err)
		}
		d.SettledAt = &at
	}
	return d, true, nil
}

// MarkAttemptWaiting moves an in-flight attempt, or one already waiting (a
// later time replaces the earlier), to waiting, not to be sent before
// notBefore. It adds no dispatch row and leaves retry_count alone.
func (tx *Tx) MarkAttemptWaiting(attemptID string, notBefore time.Time) error {
	res, err := tx.tx.Exec(`
		UPDATE attempts SET state = 'waiting', not_before = ?
		WHERE id = ? AND state IN ('pending', 'waiting')
	`, notBefore.UTC().Format(time.RFC3339Nano), attemptID)
	if err != nil {
		return fmt.Errorf("mark attempt waiting: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("mark attempt waiting: attempt %s is not in flight or waiting", attemptID)
	}
	return nil
}

// SetWaitStatus records the transport status of the result a waiting attempt
// is retrying after, so that ending the attempt keeps it.
func (tx *Tx) SetWaitStatus(attemptID, transportStatus string) error {
	res, err := tx.tx.Exec(`
		UPDATE attempts SET transport_status = ? WHERE id = ? AND state = 'waiting'
	`, transportStatus, attemptID)
	if err != nil {
		return fmt.Errorf("set wait status: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("set wait status: attempt %s is not waiting", attemptID)
	}
	return nil
}

// EndWaitingAttempt ends a waiting attempt with status error and the
// transport status SetWaitStatus recorded. Nothing is at the server, so it
// opens no hold and is not marked unknown.
func (tx *Tx) EndWaitingAttempt(attemptID string) error {
	res, err := tx.tx.Exec(`
		UPDATE attempts SET state = 'completed', status = 'error', not_before = NULL
		WHERE id = ? AND state = 'waiting'
	`, attemptID)
	if err != nil {
		return fmt.Errorf("end waiting attempt: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("end waiting attempt: attempt %s is not waiting", attemptID)
	}
	return nil
}

// MarkAttemptInFlight moves a waiting attempt back to in flight and clears its
// not_before.
func (tx *Tx) MarkAttemptInFlight(attemptID string) error {
	res, err := tx.tx.Exec(`
		UPDATE attempts SET state = 'pending', not_before = NULL
		WHERE id = ? AND state = 'waiting'
	`, attemptID)
	if err != nil {
		return fmt.Errorf("mark attempt in flight: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("mark attempt in flight: attempt %s is not waiting", attemptID)
	}
	return nil
}

// AttemptNotBefore returns the time a waiting attempt will not be sent before.
// ok is false when the attempt has none.
func (tx *Tx) AttemptNotBefore(attemptID string) (t time.Time, ok bool, err error) {
	var s sql.NullString
	if err := tx.tx.QueryRow(`SELECT not_before FROM attempts WHERE id = ?`, attemptID).Scan(&s); err != nil {
		return time.Time{}, false, fmt.Errorf("query not_before: %w", err)
	}
	if !s.Valid {
		return time.Time{}, false, nil
	}
	t, err = parseTime(s.String)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("parse not_before: %w", err)
	}
	return t, true, nil
}

func (tx *Tx) attemptsInState(state string) ([]string, error) {
	rows, err := tx.tx.Query(`SELECT id FROM attempts WHERE state = ? ORDER BY journal_seq, id`, state)
	if err != nil {
		return nil, fmt.Errorf("query %s attempts: %w", state, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan attempt id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// WaitingAttempts lists the attempts found waiting, as the engine does at start.
func (tx *Tx) WaitingAttempts() ([]string, error) {
	return tx.attemptsInState(AttemptWaiting)
}

// InFlightAttempts lists the attempts found in flight, as the engine does at
// start: v4's pending attempts.
func (tx *Tx) InFlightAttempts() ([]string, error) {
	return tx.attemptsInState(AttemptInFlight)
}

// nullInt64Ptr returns nil for a null value and a pointer to its number otherwise.
func nullInt64Ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}
