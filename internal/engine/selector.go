package engine

import (
	"log"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// Why the selector is not usable (v11 delta, section 2, "Manifest and
// status"). The first is the probe record's own detail (no_record,
// fingerprint_mismatch, probe_failed:<reason>, ...).
const (
	selectorNoContextBound  = "no_context_bound"
	selectorNoTokenMeasure  = "no_token_measure"
	selectorSpendingControl = "spending_control_required"
)

// selectorUsable says whether the selector may be dispatched and, when it may
// not, why. It is the one place the engine decides: a selector with no usable
// probe record, with no context bound or no token measure, or on an endpoint
// declared metered without spending_control = "external" is never dispatched.
// A roster with no [selector] has no usable selector. e.mu is held.
func (e *Engine) selectorUsable() (bool, string) {
	sel := e.built.Selector
	if sel == nil {
		return false, "no_selector"
	}
	if !sel.Usable {
		if sel.Detail == "" {
			return false, "no_record"
		}
		return false, sel.Detail
	}
	if sel.ContextBound == nil {
		return false, selectorNoContextBound
	}
	if sel.BytesPerToken == nil {
		return false, selectorNoTokenMeasure
	}
	ep := endpointOf(e.roster, sel.Endpoint)
	if ep == nil {
		return false, "endpoint_not_found"
	}
	if ep.DeclaredBilling == "metered" && ep.SpendingControl != "external" {
		return false, selectorSpendingControl
	}
	return true, ""
}

// selectorStatus is the status reply's selector member, or nil without a
// [selector]. health is the reply's health rows. e.mu is held.
func (e *Engine) selectorStatus(health []wire.StatusHealth) *wire.SelectorStatus {
	cfg, ok := e.roster.SelectorConfig()
	if !ok {
		return nil
	}
	usable, detail := e.selectorUsable()
	st := &wire.SelectorStatus{
		Present:                true,
		Default:                cfg.Default,
		Usable:                 usable,
		Detail:                 detail,
		Endpoint:               cfg.Endpoint,
		Model:                  cfg.Model,
		State:                  journal.HealthHealthy,
		ReceivesSelectedInputs: true,
	}
	for i := range health {
		if health[i].Endpoint == cfg.Endpoint && health[i].Model == cfg.Model {
			h := health[i]
			st.Health, st.State = &h, h.State
			break
		}
	}
	return st
}

// addSelectorAdapter adds an adapter and version for the selector identity,
// under its label, as addRefereeAdapters does for a referee. An identity whose
// adapter cannot be built stays out and so has no usable record.
func (e *Engine) addSelectorAdapter(roster *config.Roster, adapters map[string]transport.Adapter, versions map[string]string) {
	sel, ok := roster.SelectorConfig()
	if !ok {
		return
	}
	a, version, err := e.refereeAdapter(roster, adapters, versions, refereeIdentity{Endpoint: sel.Endpoint, Model: sel.Model})
	if err != nil {
		log.Printf("engine: adapter for selector %s/%s: %v", sel.Endpoint, sel.Model, err)
		return
	}
	label := manifest.SelectorLabel(sel.Endpoint, sel.Model)
	adapters[label] = a
	versions[label] = version
}
