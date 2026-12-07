package journal

import (
	"fmt"
	"time"
)

// WholeScopeModel is the model value of a cooldown that covers every model.
const WholeScopeModel = "*"

const cooldownTimeFormat = time.RFC3339Nano

// Cooldown is one row of the cooldowns table.
type Cooldown struct {
	ScopeKey   string
	Identity   string
	Model      string
	NotBefore  time.Time
	Unbounded  bool
	Cause      string
	ObservedAt time.Time
}

// later reports whether c outlasts o: an unbounded cooldown outlasts any
// bounded one; otherwise the later not_before does.
func (c Cooldown) later(o Cooldown) bool {
	if c.Unbounded != o.Unbounded {
		return c.Unbounded
	}
	if c.Unbounded {
		return false
	}
	return c.NotBefore.After(o.NotBefore)
}

func (c Cooldown) expired(now time.Time) bool {
	return !c.Unbounded && !c.NotBefore.After(now)
}

// RecordCooldown stores c. It replaces the row with the same scope key,
// identity and model only if c is later; an empty Model is the whole scope.
func (tx *Tx) RecordCooldown(c Cooldown) error {
	_, err := tx.RecordCooldownReport(c)
	return err
}

// RecordCooldownReport is RecordCooldown and reports whether a row was
// written, that is, whether c was recorded or extended an existing row.
func (tx *Tx) RecordCooldownReport(c Cooldown) (bool, error) {
	if c.Model == "" {
		c.Model = WholeScopeModel
	}
	existing, ok, err := tx.getCooldown(c.ScopeKey, c.Identity, c.Model)
	if err != nil {
		return false, err
	}
	if ok && !c.later(existing) {
		return false, nil
	}
	_, err = tx.tx.Exec(`INSERT INTO cooldowns (scope_key, identity, model, not_before, unbounded, cause, observed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(scope_key, identity, model) DO UPDATE SET
			not_before = excluded.not_before, unbounded = excluded.unbounded,
			cause = excluded.cause, observed_at = excluded.observed_at`,
		c.ScopeKey, c.Identity, c.Model, c.NotBefore.UTC().Format(cooldownTimeFormat), c.Unbounded, c.Cause,
		c.ObservedAt.UTC().Format(cooldownTimeFormat))
	if err != nil {
		return false, fmt.Errorf("record cooldown: %w", err)
	}
	return true, nil
}

func (tx *Tx) getCooldown(scopeKey, identity, model string) (Cooldown, bool, error) {
	rows, err := tx.queryCooldowns(`WHERE scope_key = ? AND identity = ? AND model = ?`, scopeKey, identity, model)
	if err != nil || len(rows) == 0 {
		return Cooldown{}, false, err
	}
	return rows[0], true, nil
}

func (tx *Tx) queryCooldowns(where string, args ...any) ([]Cooldown, error) {
	rows, err := tx.tx.Query(`SELECT scope_key, identity, model, not_before, unbounded, cause, observed_at
		FROM cooldowns `+where+` ORDER BY scope_key, identity, model`, args...)
	if err != nil {
		return nil, fmt.Errorf("query cooldowns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Cooldown
	for rows.Next() {
		var c Cooldown
		var nb, obs string
		if err := rows.Scan(&c.ScopeKey, &c.Identity, &c.Model, &nb, &c.Unbounded, &c.Cause, &obs); err != nil {
			return nil, fmt.Errorf("scan cooldown: %w", err)
		}
		if c.NotBefore, err = time.Parse(cooldownTimeFormat, nb); err != nil {
			return nil, fmt.Errorf("parse cooldown not_before: %w", err)
		}
		if c.ObservedAt, err = time.Parse(cooldownTimeFormat, obs); err != nil {
			return nil, fmt.Errorf("parse cooldown observed_at: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// purgeExpiredCooldowns deletes every bounded row whose not_before has passed.
func (tx *Tx) purgeExpiredCooldowns(now time.Time) error {
	rows, err := tx.queryCooldowns(`WHERE unbounded = 0`)
	if err != nil {
		return err
	}
	for _, c := range rows {
		if !c.expired(now) {
			continue
		}
		if err := tx.deleteCooldown(c); err != nil {
			return err
		}
	}
	return nil
}

func (tx *Tx) deleteCooldown(c Cooldown) error {
	if _, err := tx.tx.Exec(`DELETE FROM cooldowns WHERE scope_key = ? AND identity = ? AND model = ?`,
		c.ScopeKey, c.Identity, c.Model); err != nil {
		return fmt.Errorf("delete cooldown: %w", err)
	}
	return nil
}

// matching returns the unexpired rows that stop a send to model on an
// endpoint with the given scope key and identity.
func (tx *Tx) matching(scopeKey, identity, model string, now time.Time) ([]Cooldown, error) {
	if err := tx.purgeExpiredCooldowns(now); err != nil {
		return nil, err
	}
	return tx.queryCooldowns(`WHERE (model = ? OR model = ?) AND (scope_key = ? OR identity = ?)`,
		WholeScopeModel, model, scopeKey, identity)
}

// MatchCooldown returns the cooldown in force for a send to model on an
// endpoint with the given scope key and identity: the latest not_before among
// the matching unexpired rows, an unbounded one outlasting all, with its
// cause. ok is false when nothing stops the send. Expired rows are deleted.
func (tx *Tx) MatchCooldown(scopeKey, identity, model string, now time.Time) (Cooldown, bool, error) {
	rows, err := tx.matching(scopeKey, identity, model, now)
	if err != nil || len(rows) == 0 {
		return Cooldown{}, false, err
	}
	best := rows[0]
	for _, c := range rows[1:] {
		if c.later(best) {
			best = c
		}
	}
	return best, true, nil
}

// ClearCooldownsFor deletes every record that stops a send to model on the
// endpoint now, by the matching rule, and returns the rows deleted.
func (tx *Tx) ClearCooldownsFor(scopeKey, identity, model string, now time.Time) ([]Cooldown, error) {
	rows, err := tx.matching(scopeKey, identity, model, now)
	if err != nil {
		return nil, err
	}
	for _, c := range rows {
		if err := tx.deleteCooldown(c); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// ClearCooldownsByScope deletes every record whose scope key is scopeKey and
// returns the rows deleted.
func (tx *Tx) ClearCooldownsByScope(scopeKey string) ([]Cooldown, error) {
	rows, err := tx.queryCooldowns(`WHERE scope_key = ?`, scopeKey)
	if err != nil {
		return nil, err
	}
	for _, c := range rows {
		if err := tx.deleteCooldown(c); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// ListCooldowns returns every unexpired row; expired ones are deleted first.
func (tx *Tx) ListCooldowns(now time.Time) ([]Cooldown, error) {
	if err := tx.purgeExpiredCooldowns(now); err != nil {
		return nil, err
	}
	return tx.queryCooldowns(``)
}
