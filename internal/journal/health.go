package journal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// WholeEndpointModel is the model value of an endpoint row.
const WholeEndpointModel = "*"

// Health states.
const (
	HealthHealthy   = "healthy"
	HealthSuspended = "suspended"
	HealthTrial     = "trial"
)

// LastResult is what a result sent under a stale generation leaves behind.
type LastResult struct {
	Class           string    `json:"class"`
	TransportStatus string    `json:"transport_status"`
	At              time.Time `json:"at"`
}

// HealthRow is one row of member_health. CheckInterval is the interval to the
// next check; zero when unset. Since and NextCheck are zero when unset.
type HealthRow struct {
	EndpointName  string
	Model         string
	State         string
	Cause         string
	Streak        int
	Since         time.Time
	CheckInterval time.Duration
	NextCheck     time.Time
	Generation    int64
	TrialOwner    string
	LastResult    *LastResult
}

func fmtHealthTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// NextHealthGeneration takes the next value of the journal-wide generation
// counter, which only rises.
func (tx *Tx) NextHealthGeneration() (int64, error) {
	if _, err := tx.tx.Exec(`UPDATE health_counter SET last = last + 1 WHERE id = 1`); err != nil {
		return 0, fmt.Errorf("advance health generation: %w", err)
	}
	var g int64
	if err := tx.tx.QueryRow(`SELECT last FROM health_counter WHERE id = 1`).Scan(&g); err != nil {
		return 0, fmt.Errorf("read health generation: %w", err)
	}
	return g, nil
}

const healthCols = `endpoint_name, model, state, cause, streak, since, check_interval, next_check, generation, trial_owner, last_result`

func (tx *Tx) queryHealth(where string, args ...any) ([]HealthRow, error) {
	rows, err := tx.tx.Query(`SELECT `+healthCols+` FROM member_health `+where+` ORDER BY endpoint_name, model`, args...)
	if err != nil {
		return nil, fmt.Errorf("query member_health: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []HealthRow
	for rows.Next() {
		var r HealthRow
		var since, next, last string
		var interval int64
		if err := rows.Scan(&r.EndpointName, &r.Model, &r.State, &r.Cause, &r.Streak, &since, &interval,
			&next, &r.Generation, &r.TrialOwner, &last); err != nil {
			return nil, fmt.Errorf("scan member_health: %w", err)
		}
		r.CheckInterval = time.Duration(interval)
		if since != "" {
			if r.Since, err = time.Parse(time.RFC3339Nano, since); err != nil {
				return nil, fmt.Errorf("parse health since: %w", err)
			}
		}
		if next != "" {
			if r.NextCheck, err = time.Parse(time.RFC3339Nano, next); err != nil {
				return nil, fmt.Errorf("parse health next_check: %w", err)
			}
		}
		if last != "" {
			r.LastResult = &LastResult{}
			if err := json.Unmarshal([]byte(last), r.LastResult); err != nil {
				return nil, fmt.Errorf("parse health last_result: %w", err)
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetHealthRow returns the row for endpoint and model, creating it healthy
// with a new generation when it does not exist. An empty model is the
// endpoint row.
func (tx *Tx) GetHealthRow(endpoint, model string) (HealthRow, error) {
	if model == "" {
		model = WholeEndpointModel
	}
	rows, err := tx.queryHealth(`WHERE endpoint_name = ? AND model = ?`, endpoint, model)
	if err != nil {
		return HealthRow{}, err
	}
	if len(rows) > 0 {
		return rows[0], nil
	}
	gen, err := tx.NextHealthGeneration()
	if err != nil {
		return HealthRow{}, err
	}
	if _, err := tx.tx.Exec(`INSERT INTO member_health (endpoint_name, model, state, generation) VALUES (?, ?, ?, ?)`,
		endpoint, model, HealthHealthy, gen); err != nil {
		return HealthRow{}, fmt.Errorf("create member_health: %w", err)
	}
	return HealthRow{EndpointName: endpoint, Model: model, State: HealthHealthy, Generation: gen}, nil
}

// SetHealthState changes a row's state, taking a new generation, and returns
// the row as written. since, interval and next are stored as given. The
// trial owner is cleared whenever the row leaves trial, and a row set to
// trial from another state has none.
func (tx *Tx) SetHealthState(endpoint, model, state, cause string, since time.Time, interval time.Duration, next time.Time) (HealthRow, error) {
	switch state {
	case HealthHealthy, HealthSuspended, HealthTrial:
	default:
		return HealthRow{}, fmt.Errorf("set health state: unknown state %q", state)
	}
	r, err := tx.GetHealthRow(endpoint, model)
	if err != nil {
		return HealthRow{}, err
	}
	gen, err := tx.NextHealthGeneration()
	if err != nil {
		return HealthRow{}, err
	}
	owner := r.TrialOwner
	if state != HealthTrial || r.State != HealthTrial {
		owner = ""
	}
	if _, err := tx.tx.Exec(`UPDATE member_health SET state = ?, cause = ?, since = ?, check_interval = ?, next_check = ?,
		generation = ?, trial_owner = ? WHERE endpoint_name = ? AND model = ?`,
		state, cause, fmtHealthTime(since), int64(interval), fmtHealthTime(next), gen, owner, r.EndpointName, r.Model); err != nil {
		return HealthRow{}, fmt.Errorf("set health state: %w", err)
	}
	r.State, r.Cause, r.Since, r.CheckInterval, r.NextCheck, r.Generation, r.TrialOwner = state, cause, since, interval, next, gen, owner
	return r, nil
}

// SetHealthCheck sets a row's check interval and next check time. It is not a
// change of state and does not change the generation.
func (tx *Tx) SetHealthCheck(endpoint, model string, interval time.Duration, next time.Time) error {
	r, err := tx.GetHealthRow(endpoint, model)
	if err != nil {
		return err
	}
	if _, err := tx.tx.Exec(`UPDATE member_health SET check_interval = ?, next_check = ? WHERE endpoint_name = ? AND model = ?`,
		int64(interval), fmtHealthTime(next), r.EndpointName, r.Model); err != nil {
		return fmt.Errorf("set health check: %w", err)
	}
	return nil
}

// SetHealthTrialOwner sets, or with an empty owner clears, a row's trial
// owner. It does not change the generation.
func (tx *Tx) SetHealthTrialOwner(endpoint, model, owner string) error {
	r, err := tx.GetHealthRow(endpoint, model)
	if err != nil {
		return err
	}
	_, err = tx.tx.Exec(`UPDATE member_health SET trial_owner = ? WHERE endpoint_name = ? AND model = ?`,
		owner, r.EndpointName, r.Model)
	if err != nil {
		return fmt.Errorf("set trial owner: %w", err)
	}
	return nil
}

// SetHealthStreak sets a row's streak. It does not change the generation.
func (tx *Tx) SetHealthStreak(endpoint, model string, streak int) error {
	r, err := tx.GetHealthRow(endpoint, model)
	if err != nil {
		return err
	}
	if _, err := tx.tx.Exec(`UPDATE member_health SET streak = ? WHERE endpoint_name = ? AND model = ?`,
		streak, r.EndpointName, r.Model); err != nil {
		return fmt.Errorf("set health streak: %w", err)
	}
	return nil
}

// SetHealthLastResult writes a row's last_result.
func (tx *Tx) SetHealthLastResult(endpoint, model string, lr LastResult) error {
	r, err := tx.GetHealthRow(endpoint, model)
	if err != nil {
		return err
	}
	lr.At = lr.At.UTC()
	b, err := json.Marshal(lr)
	if err != nil {
		return fmt.Errorf("encode last_result: %w", err)
	}
	if _, err := tx.tx.Exec(`UPDATE member_health SET last_result = ? WHERE endpoint_name = ? AND model = ?`,
		string(b), r.EndpointName, r.Model); err != nil {
		return fmt.Errorf("set last_result: %w", err)
	}
	return nil
}

// ClearAllTrialOwners clears every trial_owner; the engine calls it at start,
// since no attempt survives a restart.
func (tx *Tx) ClearAllTrialOwners() error {
	if _, err := tx.tx.Exec(`UPDATE member_health SET trial_owner = '' WHERE trial_owner != ''`); err != nil {
		return fmt.Errorf("clear trial owners: %w", err)
	}
	return nil
}

// ListUnhealthyRows returns every row whose state is not healthy.
func (tx *Tx) ListUnhealthyRows() ([]HealthRow, error) {
	return tx.queryHealth(`WHERE state != ?`, HealthHealthy)
}

// ListHealthRows returns every row.
func (tx *Tx) ListHealthRows() ([]HealthRow, error) {
	return tx.queryHealth(``)
}

// HealthKey names one row.
type HealthKey struct{ Endpoint, Model string }

// TakeTrial writes owner to the trial_owner of every given row (one or two),
// both or neither: it takes nothing and reports false unless each row is in
// trial with no owner.
func (tx *Tx) TakeTrial(owner string, keys ...HealthKey) (bool, error) {
	if owner == "" {
		return false, errors.New("take trial: empty owner")
	}
	for _, k := range keys {
		var state, cur string
		err := tx.tx.QueryRow(`SELECT state, trial_owner FROM member_health WHERE endpoint_name = ? AND model = ?`,
			k.Endpoint, k.Model).Scan(&state, &cur)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("take trial: %w", err)
		}
		if state != HealthTrial || cur != "" {
			return false, nil
		}
	}
	for _, k := range keys {
		if _, err := tx.tx.Exec(`UPDATE member_health SET trial_owner = ? WHERE endpoint_name = ? AND model = ?`,
			owner, k.Endpoint, k.Model); err != nil {
			return false, fmt.Errorf("take trial: %w", err)
		}
	}
	return true, nil
}
