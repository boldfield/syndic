package engine

import (
	"errors"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// operatorTarget is what an operator's request names, resolved: the endpoint,
// the model (empty for an endpoint) and whether the member row, the endpoint
// row, or both are covered.
type operatorTarget struct {
	endpoint string
	model    string
	member   bool
	endpt    bool
}

// resolveMember is the endpoint and model a participant or a member names. A
// participant that is not in the roster is no_such_participant; a member
// whose endpoint is not in the roster is no_such_endpoint, and one that is
// not a model of its endpoint is no_such_member. e.mu is held.
func (e *Engine) resolveMember(participant *string, member *wire.MemberRef) (operatorTarget, error) {
	if participant != nil {
		for _, p := range e.roster.Participants {
			if p.ID == *participant {
				return operatorTarget{endpoint: p.Endpoint, model: p.Model, member: true, endpt: true}, nil
			}
		}
		return operatorTarget{}, refusal(wire.ErrorCodeNoSuchParticipant)
	}
	if _, found := e.findEndpoint(member.Endpoint); !found {
		return operatorTarget{}, refusal(wire.ErrorCodeNoSuchEndpoint)
	}
	for _, p := range e.roster.Participants {
		if p.Endpoint == member.Endpoint && p.Model == member.Model {
			return operatorTarget{endpoint: member.Endpoint, model: member.Model, member: true, endpt: true}, nil
		}
	}
	// A referee is governed by the endpoint it runs on, not its callers'.
	for _, ref := range e.built.Referees {
		if ref.RunEndpoint == member.Endpoint && ref.Model == member.Model {
			return operatorTarget{endpoint: member.Endpoint, model: member.Model, member: true, endpt: true}, nil
		}
	}
	return operatorTarget{}, refusal(wire.ErrorCodeNoSuchMember)
}

// operatorReady is the check every operator request starts with. e.mu is held.
func (e *Engine) operatorReady() error {
	if !e.started {
		return errors.New("engine: not started")
	}
	if e.stopping {
		return refusal(wire.ErrorCodeStopping)
	}
	if e.roster == nil {
		return refusal(wire.ErrorCodeBadRequest)
	}
	return nil
}

func badRequest(detail string) *wire.Error {
	return &wire.Error{Code: wire.ErrorCodeBadRequest, Detail: &detail}
}

// Resume moves the suspended rows that stop a member, or an endpoint's row,
// to trial, and clears cooldowns when asked (v10 delta sections 3 and 4).
func (e *Engine) Resume(req wire.ResumeRequest) (wire.ResumeReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.operatorReady(); err != nil {
		return wire.ResumeReply{}, err
	}
	named := 0
	for _, set := range []bool{req.Participant != nil, req.Member != nil, req.Endpoint != nil, req.Scope != nil} {
		if set {
			named++
		}
	}
	if named != 1 {
		return wire.ResumeReply{}, badRequest("resume names exactly one of participant, member, endpoint and scope")
	}
	if req.Scope != nil && !req.ClearCooldown {
		return wire.ResumeReply{}, badRequest("scope is accepted only with clear_cooldown")
	}
	if req.Endpoint != nil && req.ClearCooldown {
		return wire.ResumeReply{}, badRequest("clear_cooldown is accepted with a participant, a member or a scope")
	}

	var target operatorTarget
	var scopeKey string
	var err error
	switch {
	case req.Scope != nil:
		scopeKey = "name:" + *req.Scope
		known := false
		for _, ep := range e.roster.Endpoints {
			known = known || config.ScopeKey(ep) == scopeKey
		}
		if !known {
			return wire.ResumeReply{}, refusal(wire.ErrorCodeNoSuchScope)
		}
	case req.Endpoint != nil:
		if _, found := e.findEndpoint(*req.Endpoint); !found {
			return wire.ResumeReply{}, refusal(wire.ErrorCodeNoSuchEndpoint)
		}
		target = operatorTarget{endpoint: *req.Endpoint, endpt: true}
	default:
		if target, err = e.resolveMember(req.Participant, req.Member); err != nil {
			return wire.ResumeReply{}, err
		}
	}

	reply := wire.ResumeReply{Rows: []wire.HealthRowRef{}}
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		reply.Rows = reply.Rows[:0]
		reply.CooldownsCleared = 0
		if req.ClearCooldown {
			n, err := e.clearCooldowns(tx, emit, target, scopeKey)
			if err != nil {
				return err
			}
			reply.CooldownsCleared = n
		}
		if req.Scope != nil {
			return nil
		}
		models := []string{}
		if target.endpt {
			models = append(models, journal.WholeEndpointModel)
		}
		if target.member {
			models = append(models, target.model)
		}
		for _, m := range models {
			row, err := tx.GetHealthRow(target.endpoint, m)
			if err != nil {
				return err
			}
			if row.State != journal.HealthSuspended {
				continue
			}
			moved, err := tx.SetHealthState(row.EndpointName, row.Model, journal.HealthTrial, row.Cause, row.Since, row.CheckInterval, row.NextCheck)
			if err != nil {
				return err
			}
			if err := emitMemberHealth(emit, moved); err != nil {
				return err
			}
			if err := e.announceHealth(tx, emit, moved.EndpointName, wholeToEmpty(moved.Model)); err != nil {
				return err
			}
			reply.Rows = append(reply.Rows, wire.HealthRowRef{Endpoint: moved.EndpointName, Model: moved.Model, State: moved.State})
		}
		return nil
	})
	if err != nil {
		return wire.ResumeReply{}, err
	}
	e.trialPending = e.trialPending || len(reply.Rows) > 0
	// A row suspended as throttled moves to trial once its cooldown has
	// passed, which clearing one may have brought about.
	e.throttlePending = e.throttlePending || reply.CooldownsCleared > 0
	e.settleHealth()
	return reply, nil
}

// clearCooldowns deletes the records that stop the target member now, or, with
// a scope key, every record of that scope, and journals each as
// cooldown_cleared. e.mu is held.
func (e *Engine) clearCooldowns(tx *journal.Tx, emit hub.Emit, target operatorTarget, scopeKey string) (int, error) {
	var rows []journal.Cooldown
	var err error
	if scopeKey != "" {
		rows, err = tx.ClearCooldownsByScope(scopeKey)
	} else {
		ep, _ := e.findEndpoint(target.endpoint)
		rows, err = tx.ClearCooldownsFor(config.ScopeKey(ep), config.DerivedIdentity(ep), target.model, e.clock.Now().UTC())
	}
	if err != nil {
		return 0, err
	}
	for _, c := range rows {
		ev := wire.EvCooldownCleared{ScopeKey: c.ScopeKey, Identity: c.Identity, Model: c.Model, By: "operator"}
		if err := emit("", wire.EventKindCooldownCleared, ev); err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

// Suspend suspends a member's row, or an endpoint's row, with cause operator
// and a new generation, even when the row is suspended already. The
// suspension is never checked and ends only by Resume.
func (e *Engine) Suspend(req wire.SuspendRequest) (wire.SuspendReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.operatorReady(); err != nil {
		return wire.SuspendReply{}, err
	}
	if req.Reason == "" {
		return wire.SuspendReply{}, refusal(wire.ErrorCodeReasonRequired)
	}
	named := 0
	for _, set := range []bool{req.Participant != nil, req.Member != nil, req.Endpoint != nil} {
		if set {
			named++
		}
	}
	if named != 1 {
		return wire.SuspendReply{}, badRequest("suspend names exactly one of participant, member and endpoint")
	}
	var target operatorTarget
	if req.Endpoint != nil {
		if _, found := e.findEndpoint(*req.Endpoint); !found {
			return wire.SuspendReply{}, refusal(wire.ErrorCodeNoSuchEndpoint)
		}
		target = operatorTarget{endpoint: *req.Endpoint, model: journal.WholeEndpointModel}
	} else {
		var err error
		if target, err = e.resolveMember(req.Participant, req.Member); err != nil {
			return wire.SuspendReply{}, err
		}
	}

	reply := wire.SuspendReply{Rows: []wire.HealthRowRef{}}
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		reply.Rows = reply.Rows[:0]
		now := e.clock.Now().UTC()
		row, err := tx.SetHealthState(target.endpoint, target.model, journal.HealthSuspended, causeOperator, now, e.suspendInterval(), now.Add(e.suspendInterval()))
		if err != nil {
			return err
		}
		if err := emitMemberHealth(emit, row); err != nil {
			return err
		}
		if err := e.announceHealth(tx, emit, row.EndpointName, wholeToEmpty(row.Model)); err != nil {
			return err
		}
		reply.Rows = append(reply.Rows, wire.HealthRowRef{Endpoint: row.EndpointName, Model: row.Model, State: row.State})
		return nil
	})
	if err != nil {
		return wire.SuspendReply{}, err
	}
	e.suspensionPending = true
	// Whatever a trial that was taken away had blocked is checked again.
	e.trialPending = true
	e.settleHealth()
	return reply, nil
}
