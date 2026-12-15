package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// Start-time probing (v5 delta section 1a). It runs between the two commits
// of Start: after run_opened and before the manifest is written. Probes run
// one at a time, every request of a probe is a dispatch with its own attempt
// row, pool slot and, when its outcome is unknown, capacity hold. Nothing here
// stops the engine: a probe that fails leaves its participant unprobed.

// probeTimeout is the timeout of each probe request, as for `syndic probe`.
const probeTimeout = 60 * time.Second

// Outcomes of probe_finished, and the reasons a probe failed. The detail of an
// unprobed participant is probeFailedPrefix plus the reason.
const (
	probeOutcomeProbed = "probed"
	probeOutcomeFailed = "probe_failed"

	probeFailedPrefix = "probe_failed:"

	probeReasonUnreachable      = "unreachable"
	probeReasonUnauthorized     = "unauthorized"
	probeReasonModelUnavailable = "model_unavailable"
	probeReasonHold             = "hold"
	probeReasonIncomplete       = "incomplete"
)

// refereeIdentity is an endpoint and model that the roster uses as a referee
// (v5 delta section 6) without any participant naming it.
type refereeIdentity struct {
	Endpoint string
	Model    string
}

// probeTarget is one {endpoint, model} identity to probe. Participants lists
// the roster participants that stay unprobed without it; it is empty for a
// referee identity no participant names.
type probeTarget struct {
	participants []string
	endpoint     config.EndpointProfile
	model        string
	pool         string
	contextLen   int
	adapter      transport.Adapter
	// kind is the label prefix of an identity no participant names:
	// "referee" when empty, or "selector".
	kind string
}

// subjects is the key each result map holds for the target: its participants,
// or the referee label when no participant names the identity.
func (t *probeTarget) subjects() []string {
	if len(t.participants) > 0 {
		return t.participants
	}
	return t.labels()
}

// label names the target in probe events: its participants, or the referee.
func (t *probeTarget) labels() []string {
	if len(t.participants) > 0 {
		return t.participants
	}
	if t.kind == "selector" {
		return []string{manifest.SelectorLabel(t.endpoint.Name, t.model)}
	}
	return []string{"referee:" + t.endpoint.Name + ":" + t.model}
}

// probeFailureDetail records why a probe failed for a participant.
type probeFailureDetail struct {
	reason      string
	failingStep *string
	serverStat  *string
}

// probeResult is what start-time probing decided for the participants that
// needed a probe. failed maps each to detailed failure info; wrote reports
// that a usable record was journaled, so the manifest must be rebuilt.
// probed lists participants successfully probed at start.
type probeResult struct {
	failed map[string]probeFailureDetail
	probed map[string]bool
	wrote  bool
}

// runStartupProbes probes every participant and referee identity with no
// usable record that the endpoint's billing and the recovered holds allow. It
// never returns an error: every failure is the participant's probe_failed
// detail. built is the manifest state before any probe. progress, when set,
// is called after each target is settled with the result so far and whether
// that target journaled a usable record, so reads during probing can report
// records as they stand.
func (e *Engine) runStartupProbes(ctx context.Context, roster *config.Roster, built manifest.Built, adapters map[string]transport.Adapter, versions map[string]string, progress func(res probeResult, wrote bool)) probeResult {
	res := probeResult{failed: map[string]probeFailureDetail{}, probed: map[string]bool{}}
	if e.noStartupProbes {
		return res
	}
	targets := e.probeTargets(roster, built, adapters, versions)
	if len(targets) == 0 {
		return res
	}

	blocked, orphaned, err := e.holdBlocks(roster)
	if err != nil {
		// Fail closed: with the holds unreadable no pool can be shown clear.
		log.Printf("engine: read holds before probing: %v", err)
		orphaned = true
	}

	slots := map[string]int{}
	for i := range targets {
		t := &targets[i]
		wrote := false
		if orphaned || blocked[t.pool] {
			e.finishBlocked(t, &res)
		} else {
			wrote = e.probeOne(ctx, roster, t, slots, blocked, &res)
		}
		if progress != nil {
			progress(res, wrote)
		}
	}
	return res
}

// probeTargets selects what needs a probe, in roster order: participants
// with no usable record on an endpoint that is probed automatically or by
// --probe-missing, then referee identities without a usable record. A usable
// record is never probed, and an identity shared by several participants is
// probed once.
func (e *Engine) probeTargets(roster *config.Roster, built manifest.Built, adapters map[string]transport.Adapter, versions map[string]string) []probeTarget {
	var targets []probeTarget
	index := map[string]int{}
	for _, p := range roster.Participants {
		if built.Participants[p.ID].Usable {
			continue
		}
		ep := endpointOf(roster, p.Endpoint)
		if ep == nil || !probeAllowed(*ep, e.probeMissing) {
			continue
		}
		key := p.Endpoint + "\x00" + p.Model
		if i, ok := index[key]; ok {
			targets[i].participants = append(targets[i].participants, p.ID)
			continue
		}
		index[key] = len(targets)
		ctxLen := 0
		if p.ContextTokens != nil {
			ctxLen = *p.ContextTokens
		}
		targets = append(targets, probeTarget{
			participants: []string{p.ID},
			endpoint:     *ep,
			model:        p.Model,
			pool:         poolName(p),
			contextLen:   ctxLen,
			adapter:      adapters[p.ID],
		})
	}

	for _, r := range refereeIdentities(roster) {
		ep := endpointOf(roster, r.Endpoint)
		if ep == nil || !probeAllowed(*ep, e.probeMissing) {
			continue
		}
		key := r.Endpoint + "\x00" + r.Model
		if _, ok := index[key]; ok {
			continue // a participant on the same identity is probed already
		}
		// A participant of the roster on this identity with a usable record
		// settles it, whatever its pool.
		covered := false
		for _, p := range roster.Participants {
			if p.Endpoint == r.Endpoint && p.Model == r.Model && built.Participants[p.ID].Usable {
				covered = true
			}
		}
		if covered {
			continue
		}
		pool, version, adapter := defaultPool, "", transport.Adapter(nil)
		for _, p := range roster.Participants {
			if p.Endpoint == r.Endpoint {
				pool, version, adapter = poolName(p), versions[p.ID], adapters[p.ID]
				break
			}
		}
		if adapter == nil {
			a, v, err := e.newAdapter(config.Participant{ID: "referee:" + r.Endpoint + ":" + r.Model, Endpoint: r.Endpoint, Model: r.Model, Route: "api"}, *ep)
			if err != nil {
				log.Printf("engine: adapter for referee %s/%s: %v", r.Endpoint, r.Model, err)
				continue
			}
			adapter, version = a, v
		}
		usable, err := e.recordUsable(*ep, r.Model, version)
		if err != nil {
			log.Printf("engine: referee record %s/%s: %v", r.Endpoint, r.Model, err)
		}
		if usable {
			continue
		}
		index[key] = len(targets)
		targets = append(targets, probeTarget{endpoint: *ep, model: r.Model, pool: pool, adapter: adapter})
	}

	if t, ok := e.selectorProbeTarget(roster, built, adapters, versions, index); ok {
		targets = append(targets, t)
	}
	return targets
}

// selectorProbeTarget is the selector's probe target (v11 delta section 2),
// selected as a referee identity is: only where billing allows, and not when
// a participant, a referee or a usable record already settles the identity.
func (e *Engine) selectorProbeTarget(roster *config.Roster, built manifest.Built, adapters map[string]transport.Adapter, versions map[string]string, index map[string]int) (probeTarget, bool) {
	sel, ok := roster.SelectorConfig()
	if !ok || (built.Selector != nil && built.Selector.Usable) {
		return probeTarget{}, false
	}
	ep := endpointOf(roster, sel.Endpoint)
	if ep == nil || !probeAllowed(*ep, e.probeMissing) {
		return probeTarget{}, false
	}
	if _, ok := index[sel.Endpoint+"\x00"+sel.Model]; ok {
		return probeTarget{}, false // probed already under another subject
	}
	adapter, version := transport.Adapter(nil), ""
	for _, p := range roster.Participants {
		if p.Endpoint == sel.Endpoint && adapters[p.ID] != nil {
			adapter, version = adapters[p.ID], versions[p.ID]
			break
		}
	}
	if adapter == nil {
		a, v, err := e.newAdapter(config.Participant{ID: manifest.SelectorLabel(sel.Endpoint, sel.Model), Endpoint: sel.Endpoint, Model: sel.Model, Route: "api"}, *ep)
		if err != nil {
			log.Printf("engine: adapter for selector %s/%s: %v", sel.Endpoint, sel.Model, err)
			return probeTarget{}, false
		}
		adapter, version = a, v
	}
	if usable, err := e.recordUsable(*ep, sel.Model, version); err != nil {
		log.Printf("engine: selector record %s/%s: %v", sel.Endpoint, sel.Model, err)
	} else if usable {
		return probeTarget{}, false
	}
	ctxLen := 0
	if sel.ContextTokens != nil {
		ctxLen = *sel.ContextTokens
	}
	return probeTarget{endpoint: *ep, model: sel.Model, pool: sel.Pool, contextLen: ctxLen, adapter: adapter, kind: "selector"}, true
}

// probeAllowed reports whether start-time probing may probe a participant on
// the endpoint: automatically on `none` or `flat`, on `metered` or `unknown`
// only under --probe-missing. An endpoint with a spending_control of
// "external" is still `metered` here; the setting does not lift the flag.
// A metered endpoint without that spending control is never probed, flag or
// not, as `syndic probe` refuses it.
func probeAllowed(ep config.EndpointProfile, probeMissing bool) bool {
	switch ep.DeclaredBilling {
	case "none", "flat":
		return true
	case "metered":
		return probeMissing && ep.SpendingControl == "external"
	case "unknown":
		return probeMissing
	}
	return false
}

func endpointOf(roster *config.Roster, name string) *config.EndpointProfile {
	for i := range roster.Endpoints {
		if roster.Endpoints[i].Name == name {
			return &roster.Endpoints[i]
		}
	}
	return nil
}

// recordUsable reports whether the journal holds a record for the identity
// whose fingerprint matches the endpoint's current profile, as manifest.Build
// decides for a participant.
func (e *Engine) recordUsable(ep config.EndpointProfile, model, adapterVersion string) (bool, error) {
	rec, found, err := e.store.LatestProbeRecord(ep.Name, model)
	if err != nil || !found {
		return false, err
	}
	pm, hasFingerprint, err := evidence.ParseProbeManifest(rec.Manifest)
	if err != nil || !hasFingerprint {
		return false, err
	}
	fp, err := evidence.ConfigFingerprint(ep, model, adapterVersion)
	if err != nil {
		return false, err
	}
	return pm.ConfigFingerprint == fp, nil
}

// holdBlocks reads the recovered holds. blocked is every current pool holding
// an ordinary hold; orphaned is true when a hold has no current pool
// containing a member of its group, which blocks every probe.
func (e *Engine) holdBlocks(roster *config.Roster) (blocked map[string]bool, orphaned bool, err error) {
	holds, err := e.store.UnreleasedHolds()
	if err != nil {
		return nil, false, err
	}
	blocked = map[string]bool{}
	index := poolMembers(roster)
	for _, h := range holds {
		pools := appliedPools(index, h.Group)
		if len(pools) == 0 {
			orphaned = true
		}
		for _, pool := range pools {
			blocked[pool] = true
		}
	}
	return blocked, orphaned, nil
}

// finishBlocked reports a target a hold keeps from probing: probe_started is
// not sent, probe_finished carries probe_failed with detail hold.
func (e *Engine) finishBlocked(t *probeTarget, res *probeResult) {
	for _, label := range t.labels() {
		e.emitProbe(wire.EventKindProbeFinished, wire.EvProbeFinished{
			Participant: label,
			Outcome:     probeOutcomeFailed,
			Detail:      strPtr(probeReasonHold),
		})
	}
	for _, id := range t.subjects() {
		res.failed[id] = probeFailureDetail{reason: probeReasonHold}
	}
}

// emitProbe emits one probe event in its own Tx. A failed write is logged:
// it must not stop the engine.
func (e *Engine) emitProbe(kind string, payload any) {
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error { return emit("", kind, payload) })
	if err != nil {
		log.Printf("engine: emit %s: %v", kind, err)
	}
}

// probeDispatch is the dispatch bookkeeping of one probe: the attempt row of
// the request in flight and the slot it holds.
type probeDispatch struct {
	e       *Engine
	roster  *config.Roster
	t       *probeTarget
	runID   string
	pool    string
	group   []journal.GroupMember
	limit   int
	slots   map[string]int
	current string // attempt id of the request in flight, "" when none

	// genEndpoint and genMember are the generations of the endpoint row and
	// the member row at the latest send, for the generation rule of v10
	// section 4. cooled holds the steps whose cooldown is recorded.
	genEndpoint, genMember int64
	cooled                 map[string]bool
	// applied: the request in flight got its response, which was applied to
	// health. closed: its attempt was closed, as a request that got a response
	// the next request followed.
	applied, closed bool
}

// scope is the endpoint name and model the probe's requests are governed by.
func (d *probeDispatch) scope() (endpoint, model string) {
	return d.t.endpoint.Name, d.t.model
}

// refuseSend is the gate before every probe request, read in the Tx that
// precedes the send (v10 section 3, "What it stops"; section 4, "Effect"): the
// member is not suspended and its scope is not cooling. A request that may not
// be sent is not sent: the adapter reports the error as ErrNotSent. e.mu is
// held.
func (d *probeDispatch) refuseSend(tx *journal.Tx) error {
	endpoint, model := d.scope()
	if _, suspended, err := d.e.suspendedRow(tx, endpoint, model); err != nil {
		return err
	} else if suspended {
		return errMemberSuspended
	}
	if _, cooling, err := d.e.coolingUntil(tx, endpoint, model); err != nil {
		return err
	} else if cooling {
		return errScopeCooling
	}
	return nil
}

// sendGenerations reads the generations of the rows the next request is
// governed by, creating either row when it does not exist. e.mu is held.
func (d *probeDispatch) sendGenerations(tx *journal.Tx) (endpoint, member int64, err error) {
	if d.e.roster == nil {
		return 0, 0, nil
	}
	name, model := d.scope()
	if _, found := d.e.findEndpoint(name); !found {
		return 0, 0, nil
	}
	whole, err := tx.GetHealthRow(name, "")
	if err != nil {
		return 0, 0, err
	}
	m, err := tx.GetHealthRow(name, model)
	if err != nil {
		return 0, 0, err
	}
	return whole.Generation, m.Generation, nil
}

// afterResponse is the probe's AfterResponse hook. In one Tx it closes the
// request's attempt, applies the response to the health rows under the
// generations read at its send, and records the cooldown it requires, all
// before the probe's next request (v10 section 6). It reports whether the
// next request may be sent: false when the gate would refuse it.
func (d *probeDispatch) afterResponse(r transport.ProbeResponse) bool {
	d.e.mu.Lock()
	defer d.e.mu.Unlock()
	f := &failure{class: r.FailureClass, serverWait: r.ServerWait, httpStatus: r.Status}
	allowed := true
	err := d.e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := d.applyHealth(tx, emit, d.healthFailure(f)); err != nil {
			return err
		}
		if f.statesCooldown() && !d.cooled[r.Step] {
			if err := d.cooldownTx(tx, emit, f); err != nil {
				return err
			}
		}
		allowed = d.refuseSend(tx) == nil
		return nil
	})
	if err != nil {
		log.Printf("engine: probe response %s: %v", r.Step, err)
		return false
	}
	d.applied = true
	if f.statesCooldown() {
		if d.cooled == nil {
			d.cooled = map[string]bool{}
		}
		d.cooled[r.Step] = true
	}
	return allowed
}

// healthFailure is the failure a response is applied to health as: nil for
// one that is not a failure.
func (d *probeDispatch) healthFailure(f *failure) *failure {
	if f.class == transport.FailureClassNone {
		return nil
	}
	return f
}

// cooldownTx records the cooldown f requires in tx. e.mu is held.
func (d *probeDispatch) cooldownTx(tx *journal.Tx, emit hub.Emit, f *failure) error {
	now := d.e.clock.Now().UTC()
	notBefore, unbounded, ok := d.e.cooldownUntil(now, f, 1)
	if !ok {
		return nil
	}
	endpoint, model := d.scope()
	return d.e.recordCooldownFor(tx, emit, endpoint, model, f, now, notBefore, unbounded)
}

// recordCooldown records the cooldown the response of step requires, once for
// a step, in its own Tx. e.mu is held.
func (d *probeDispatch) recordCooldown(step string, f *failure) error {
	if d.cooled[step] {
		return nil
	}
	err := d.e.tx(func(tx *journal.Tx, emit hub.Emit) error { return d.cooldownTx(tx, emit, f) })
	if err != nil {
		return err
	}
	if d.cooled == nil {
		d.cooled = map[string]bool{}
	}
	d.cooled[step] = true
	return nil
}

// recordHealth applies the settled error of the probe's last request.
func (d *probeDispatch) recordHealth(tx *journal.Tx, emit hub.Emit, err error, transportStatus string) error {
	var f *failure
	if err != nil && !errors.Is(err, transport.ErrIncompleteProbe) {
		f = &failure{transportStatus: transportStatus}
		var pe *transport.ProbeStepError
		if errors.As(err, &pe) {
			f.class, f.httpStatus = pe.FailureClass, pe.Status
		}
		if errors.Is(err, transport.ErrProbeStopped) && f.class == transport.FailureClassNone {
			f = nil // a response that stated a wait but was not a failure
		}
	}
	return d.applyHealth(tx, emit, f)
}

// applyHealth applies one request's result (f nil: a success) to the health
// rows by the table of v10 section 4, under the generation rule: the result
// changes a row only if it was sent under the row's present generation. A
// probe owns no trial, so a row in trial is left to the attempt that does.
// e.mu is held.
func (d *probeDispatch) applyHealth(tx *journal.Tx, emit hub.Emit, f *failure) error {
	if d.e.roster == nil {
		return nil
	}
	endpoint, model := d.scope()
	if _, found := d.e.findEndpoint(endpoint); !found {
		return nil
	}
	res := transport.CompleteResult{TransportStatus: transport.TransportStatusOK}
	endpointEffect, memberEffect := healthEffects(res, f)
	last := journal.LastResult{TransportStatus: transport.TransportStatusOK, At: d.e.clock.Now().UTC()}
	if f != nil {
		last.Class, last.TransportStatus = string(effectiveClass(f)), f.transportStatus
	}
	for _, t := range []struct {
		model  string
		gen    int64
		effect healthEffect
	}{
		{"", d.genEndpoint, endpointEffect},
		{model, d.genMember, memberEffect},
	} {
		if t.effect.kind == effectNone {
			continue
		}
		if err := d.e.applyHealth(tx, emit, "", endpoint, t.model, t.gen, t.effect, last); err != nil {
			return err
		}
	}
	return nil
}

// beforeSend is the probe's BeforeSend hook. It settles the previous request
// (its response came back, or the next could not have been sent), then, in one
// Tx, writes the next request's attempt row and takes a slot in the pool. A
// failure sends nothing: the adapter reports it as ErrNotSent.
func (d *probeDispatch) beforeSend(req *transport.ProbeRequest) error {
	d.e.mu.Lock()
	defer d.e.mu.Unlock()
	// The previous request was sent and answered, whether or not the next may
	// be sent: its attempt is closed in a Tx of its own, ahead of the gate.
	if d.current != "" && !d.closed {
		err := d.e.tx(func(tx *journal.Tx, _ hub.Emit) error {
			return tx.CompleteProbeAttempt(d.current, string(transport.StatusComplete), transport.TransportStatusOK)
		})
		if err != nil {
			return err
		}
		d.closed = true
	}
	var next string
	var genEndpoint, genMember int64
	err := d.e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := d.refuseSend(tx); err != nil {
			return err
		}
		if d.current == "" && d.slots[d.pool] >= d.limit {
			return fmt.Errorf("pool %q has no free slot", d.pool)
		}
		id, err := tx.BeginProbeAttempt(journal.ProbeAttemptParams{
			RunID:       d.runID,
			Participant: firstOr(d.t.participants, ""),
			Endpoint:    d.t.endpoint.Name,
			Model:       d.t.model,
			Pool:        d.pool,
			Group:       d.group,
			Step:        req.Step,
		})
		next = id
		if err != nil {
			return err
		}
		genEndpoint, genMember, err = d.sendGenerations(tx)
		return err
	})
	if err != nil {
		return err
	}
	if d.current == "" {
		d.slots[d.pool]++
	}
	d.current = next
	d.applied, d.closed = false, false
	d.genEndpoint, d.genMember = genEndpoint, genMember
	return nil
}

// settle ends the probe's last request after the adapter returned err. A
// request that provably reached no server (ErrNotSent), or got a response,
// completes its attempt and frees the slot; every other failure after a
// possible send opens an uncertain-capacity hold on the pool, which keeps the
// slot taken, so a restart never resends. Classified failures keep their
// transport status for reporting. It reports whether a hold was opened.
func (d *probeDispatch) settle(err error) (held bool) {
	d.e.mu.Lock()
	defer d.e.mu.Unlock()
	if d.current == "" {
		return false
	}
	// The last response's cooldown is recorded even where the adapter did
	// not tell AfterResponse of it.
	var pe *transport.ProbeStepError
	if errors.As(err, &pe) {
		if f := (&failure{class: pe.FailureClass, serverWait: pe.ServerWait, httpStatus: pe.Status}); f.statesCooldown() {
			if cerr := d.recordCooldown(pe.Step, f); cerr != nil {
				log.Printf("engine: record probe cooldown: %v", cerr)
			}
		}
	}
	if d.closed {
		// The attempt was closed by the response the next request followed;
		// that request was refused and sent nothing.
		d.current, d.applied, d.closed = "", false, false
		d.slots[d.pool]--
		if d.e.suspensionPending || d.e.trialPending || d.e.throttlePending {
			d.e.settleHealth()
		}
		return false
	}
	id, applied := d.current, d.applied
	d.current, d.applied = "", false
	status, transportStatus, hold := string(transport.StatusComplete), transport.TransportStatusOK, false
	switch {
	case err == nil, errors.Is(err, transport.ErrIncompleteProbe), errors.Is(err, transport.ErrProbeStopped):
	case errors.Is(err, transport.ErrNotSent):
		status, transportStatus = string(transport.StatusError), statusNotSentPrefix+err.Error()
	case errors.Is(err, transport.ErrUnreachable):
		status, transportStatus, hold = string(transport.StatusError), transport.TransportStatusUnreachable, true
	case errors.Is(err, transport.ErrUnauthorized):
		status, transportStatus, hold = string(transport.StatusError), transport.TransportStatusUnauthorized, true
	case errors.Is(err, transport.ErrModelUnavailable):
		status, transportStatus, hold = string(transport.StatusError), transport.TransportStatusModelUnavailable, true
	default:
		// ErrUncertain and anything unclassified: the request may have been
		// processed, so its slot stays held.
		status, transportStatus, hold = string(transport.StatusInterrupted), statusAdapterErrPrefix+err.Error(), true
	}
	txErr := d.e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := tx.CompleteProbeAttempt(id, status, transportStatus); err != nil {
			return err
		}
		if !applied {
			if err := d.recordHealth(tx, emit, err, transportStatus); err != nil {
				return err
			}
		}
		if !hold {
			return nil
		}
		if err := tx.OpenHold(journal.Hold{
			AttemptID:    id,
			Pool:         d.pool,
			EndpointName: d.t.endpoint.Name,
			Model:        d.t.model,
			Group:        d.group,
			HeldSince:    d.e.clock.Now().UTC(),
		}); err != nil {
			return err
		}
		return emit("", wire.EventKindCapacity, wire.EvCapacity{Pool: d.pool, HeldByAttempt: id, State: capacityUncertain})
	})
	if txErr != nil {
		// The outcome could not be journaled. The attempt stays pending, so the
		// next start recovers it as unknown and holds the pool.
		log.Printf("engine: settle probe attempt %s: %v", id, txErr)
		return true
	}
	if !hold {
		d.slots[d.pool]--
	}
	if d.e.suspensionPending || d.e.trialPending || d.e.throttlePending {
		d.e.settleHealth()
	}
	return hold
}

// probeOne runs one probe and records what came of it. It reports whether a
// usable record was journaled.
func (e *Engine) probeOne(ctx context.Context, roster *config.Roster, t *probeTarget, slots map[string]int, blocked map[string]bool, res *probeResult) bool {
	for _, label := range t.labels() {
		e.emitProbe(wire.EventKindProbeStarted, wire.EvProbeStarted{Participant: label})
	}

	fail := func(reason string, failingStep, serverStatus *string) {
		for _, label := range t.labels() {
			e.emitProbe(wire.EventKindProbeFinished, wire.EvProbeFinished{
				Participant: label,
				Outcome:     probeOutcomeFailed,
				Detail:      strPtr(reason),
			})
		}
		for _, id := range t.subjects() {
			res.failed[id] = probeFailureDetail{
				reason:      reason,
				failingStep: failingStep,
				serverStat:  serverStatus,
			}
		}
	}

	if t.adapter == nil {
		fail(probeReasonUnreachable, nil, nil)
		return false
	}
	limit, _ := roster.PoolFor(t.pool)
	if limit < 1 {
		limit = 1
	}
	d := &probeDispatch{
		e: e, roster: roster, t: t, runID: e.runID, pool: t.pool,
		group: probeGroup(roster, t), limit: limit, slots: slots,
	}

	opts := transport.ProbeOptions{
		Timeout:           e.probeTimeout,
		AssumedContextLen: t.contextLen,
		BeforeSend:        d.beforeSend,
		AfterResponse:     d.afterResponse,
	}
	record, err := t.adapter.Probe(ctx, t.endpoint.Name, t.model, opts)
	err = stoppedReason(err)
	held := d.settle(err)
	if held {
		blocked[t.pool] = true
	}

	incomplete := errors.Is(err, transport.ErrIncompleteProbe)
	if err != nil && !incomplete {
		step, status := probeFailureInfo(err)
		fail(probeFailureReason(err, held), step, status)
		return false
	}

	// A probe that captured no reported model or no working max-tokens field
	// is a failed probe: raw record and export for diagnosis, no usable record.
	// Evidence that could not be written leaves no usable record either.
	exp, expErr := e.writeProbeEvidence(record, t.endpoint)
	if expErr != nil {
		log.Printf("engine: probe evidence for %s/%s: %v", t.endpoint.Name, t.model, expErr)
	}
	if incomplete || record.ReportedModel == "" || record.MaxTokensField == "" || expErr != nil {
		fail(probeReasonIncomplete, nil, nil)
		return false
	}

	pm, err := evidence.NewProbeManifest(exp, t.endpoint, t.model, record.AdapterVersion, record.Calibration)
	var data []byte
	if err == nil {
		data, err = json.Marshal(pm)
	}
	if err == nil {
		err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
			if _, _, err := tx.CreateProbeRun(data); err != nil {
				return err
			}
			for _, label := range t.labels() {
				if err := emit("", wire.EventKindProbeFinished, wire.EvProbeFinished{
					Participant: label,
					Outcome:     probeOutcomeProbed,
				}); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil {
		// Nothing was committed, so the identity stays unprobed.
		log.Printf("engine: record probe %s/%s: %v", t.endpoint.Name, t.model, err)
		fail(probeReasonIncomplete, nil, nil)
		return false
	}
	res.wrote = true
	// Mark participants as successfully probed
	for _, id := range t.subjects() {
		res.probed[id] = true
	}
	return true
}

// writeProbeEvidence redacts the record into its export and writes the raw
// record and the export where the engine has directories for them, as
// `syndic probe` does: a raw directory inside a git worktree is refused. A
// refusal or write failure is returned with the export, and a probe whose
// evidence was not written leaves no usable record.
func (e *Engine) writeProbeEvidence(record transport.CapabilityRecord, ep config.EndpointProfile) (evidence.Export, error) {
	exp, err := evidence.Redact(record, ep)
	if err != nil {
		return evidence.Export{}, err
	}
	var errs []error
	if e.probeRawDir != "" {
		if evidence.InsideGitWorktree(e.probeRawDir) {
			errs = append(errs, fmt.Errorf("raw record dir %s is inside a git worktree", e.probeRawDir))
		} else if _, err := evidence.WriteRaw(record, e.probeRawDir); err != nil {
			errs = append(errs, err)
		}
	}
	if e.probeExportDir != "" {
		if _, err := evidence.WriteExport(exp, e.probeExportDir); err != nil {
			errs = append(errs, err)
		}
	}
	return exp, errors.Join(errs...)
}

// stoppedReason gives a probe the gate stopped after a configuration rejection
// the error v5 section 1a classes that response by: 401 and 403 are
// unauthorized, 404 is model unavailable.
func stoppedReason(err error) error {
	var pe *transport.ProbeStepError
	if !errors.Is(err, transport.ErrProbeStopped) || !errors.As(err, &pe) {
		return err
	}
	reason := transport.ErrUnauthorized
	switch pe.Status {
	case 401, 403:
	case 404:
		reason = transport.ErrModelUnavailable
	default:
		return err
	}
	stepErr := *pe
	stepErr.Err = reason
	return &stepErr
}

// probeFailureReason is the reason a probe error leaves in probe_failed:<reason>.
func probeFailureReason(err error, held bool) string {
	switch {
	case errors.Is(err, transport.ErrUnauthorized):
		return probeReasonUnauthorized
	case errors.Is(err, transport.ErrModelUnavailable):
		return probeReasonModelUnavailable
	case errors.Is(err, transport.ErrIncompleteProbe):
		return probeReasonIncomplete
	case errors.Is(err, transport.ErrUnreachable):
		return probeReasonUnreachable
	case held:
		return probeReasonHold
	}
	return probeReasonUnreachable
}

// probeGroup is the {endpoint, model} members of the target's pool in the
// roster, plus the probed identity, sorted: the group of a hold on the pool.
func probeGroup(roster *config.Roster, t *probeTarget) []journal.GroupMember {
	seen := map[journal.GroupMember]bool{}
	var group []journal.GroupMember
	add := func(m journal.GroupMember) {
		if !seen[m] {
			seen[m] = true
			group = append(group, m)
		}
	}
	for _, p := range roster.Participants {
		if poolName(p) == t.pool {
			add(journal.GroupMember{EndpointName: p.Endpoint, Model: p.Model})
		}
	}
	add(journal.GroupMember{EndpointName: t.endpoint.Name, Model: t.model})
	sort.Slice(group, func(i, j int) bool {
		if group[i].EndpointName != group[j].EndpointName {
			return group[i].EndpointName < group[j].EndpointName
		}
		return group[i].Model < group[j].Model
	})
	return group
}

func firstOr(s []string, def string) string {
	if len(s) > 0 {
		return s[0]
	}
	return def
}

// probeFailureInfo reads the step and HTTP status the adapter reported for a
// failed probe. It returns nil pointers for whatever the adapter did not
// report; nothing is inferred from other steps.
func probeFailureInfo(err error) (*string, *string) {
	var pe *transport.ProbeStepError
	if !errors.As(err, &pe) {
		return nil, nil
	}
	step := pe.Step
	if pe.Status == 0 {
		return &step, nil
	}
	return &step, strPtr("HTTP " + strconv.Itoa(pe.Status))
}

// probeTimeoutOf is the per-request probe timeout an Options value asks for.
func probeTimeoutOf(d time.Duration) time.Duration {
	if d <= 0 {
		return probeTimeout
	}
	return d
}

// withProbeFailures returns b with each participant that failed its start-time
// probe and has no usable record carrying its probe_failed detail plus failing
// step and server status. b is not modified, since readers may hold it.
func withProbeFailures(b manifest.Built, failed map[string]probeFailureDetail) manifest.Built {
	if len(failed) == 0 {
		return b
	}
	parts := make(map[string]manifest.Participant, len(b.Participants))
	for id, mp := range b.Participants {
		if detail, ok := failed[id]; ok && !mp.Usable {
			mp.Detail = probeFailedPrefix + detail.reason
			mp.FailingStep = detail.failingStep
			mp.ServerStatus = detail.serverStat
		}
		parts[id] = mp
	}
	b.Participants = parts
	// A referee that failed its probe carries the failure the same way.
	refs := make(map[string]manifest.Referee, len(b.Referees))
	for name, r := range b.Referees {
		if detail, ok := failed[manifest.RefereeLabel(r.RunEndpoint, r.Model)]; ok && !r.Usable {
			r.Detail = probeFailedPrefix + detail.reason
			r.FailingStep = detail.failingStep
			r.ServerStatus = detail.serverStat
		}
		refs[name] = r
	}
	b.Referees = refs
	// So does the selector; a probe shared with a participant or a referee
	// on the identity reports under that subject's label.
	if b.Selector != nil && !b.Selector.Usable {
		sel := *b.Selector
		if detail, ok := failed[manifest.SelectorLabel(sel.Endpoint, sel.Model)]; ok {
			sel.Detail = probeFailedPrefix + detail.reason
			sel.FailingStep = detail.failingStep
			sel.ServerStatus = detail.serverStat
		}
		b.Selector = &sel
	}
	return b
}
