package engine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// selectorProbeRoster is probeRoster with a [selector] on the same endpoint.
func selectorProbeRoster(billing, extraEndpoint string) string {
	r := probeRoster(billing)
	r = strings.Replace(r, `"m-referee"]`, `"m-referee", "m-selector"]`+extraEndpoint, 1)
	return r + `
[selector]
model = "m-selector"
endpoint = "ep"
candidates = ["solo", "review"]
fallback = "review"
context_tokens = 4096
bytes_per_token = 4.0
`
}

func selectorStatusOf(t *testing.T, eng *engine.Engine) *wire.SelectorStatus {
	t.Helper()
	st, err := eng.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Selector == nil {
		t.Fatal("status has no selector")
	}
	return st.Selector
}

func selectorProbed(env *probeEnv) bool {
	for _, spy := range env.spies {
		for _, m := range spy.probed() {
			if m == "m-selector" {
				return true
			}
		}
	}
	return false
}

func TestStatusSelectorAbsentWithoutTable(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.start(nil)
	st, err := eng.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Selector != nil {
		t.Fatalf("selector = %+v on a roster with none", st.Selector)
	}
	for _, s := range st.ProbeSubjects {
		if s.Kind == "selector" {
			t.Fatalf("probe subject %+v", s)
		}
	}
}

func TestStartupProbeSelectorOnFlatEndpointIsUsable(t *testing.T) {
	env := newProbeEnv(t, selectorProbeRoster("flat", ""), goodCapability(), "")
	eng := env.start(nil)
	if !selectorProbed(env) {
		t.Fatal("the selector was not probed")
	}
	sel := selectorStatusOf(t, eng)
	if !sel.Present || !sel.Usable || sel.Detail != "" || sel.Endpoint != "ep" || sel.Model != "m-selector" || !sel.ReceivesSelectedInputs || sel.State != engine.ParticipantIdle {
		t.Fatalf("selector = %+v", sel)
	}
	var label string
	for l, f := range env.finishes(0) {
		if strings.HasPrefix(l, "selector:") {
			label = l
			if f.Outcome != "probed" {
				t.Fatalf("selector probe_finished = %+v", f)
			}
		}
	}
	if label != "selector:ep:m-selector" {
		t.Fatalf("no probe_finished for the selector: %v", env.finishes(0))
	}
}

func TestStatusSelectorUnprobedAndMetered(t *testing.T) {
	for _, tc := range []struct {
		name       string
		billing    string
		extra      string
		flag       bool
		wantProbed bool
		wantUsable bool
		wantDetail string
	}{
		{"unprobed on unknown billing", "unknown", "", false, false, false, "no_record"},
		{"unprobed on metered billing", "metered", "", false, false, false, "no_record"},
		{"metered without external spending control", "metered", "", true, false, false, "no_record"},
		{"metered with external control, flag", "metered", "\nspending_control = \"external\"", true, true, true, ""},
		{"unknown billing, flag", "unknown", "", true, true, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roster := selectorProbeRoster(tc.billing, "")
			if tc.extra != "" {
				roster = strings.Replace(roster, `declared_billing = "metered"`, `declared_billing = "metered"`+tc.extra, 1)
			}
			env := newProbeEnv(t, roster, goodCapability(), "")
			eng := env.start(func(o *engine.Options) { o.ProbeMissing = tc.flag })
			if selectorProbed(env) != tc.wantProbed {
				t.Fatalf("probed = %v, want %v", selectorProbed(env), tc.wantProbed)
			}
			sel := selectorStatusOf(t, eng)
			if sel.Usable != tc.wantUsable || sel.Detail != tc.wantDetail {
				t.Fatalf("selector = %+v", sel)
			}
		})
	}
}

func TestStatusSelectorLacksContextBoundOrTokenMeasure(t *testing.T) {
	for _, tc := range []struct {
		name, drop, detail string
	}{
		{"context bound", "context_tokens = 4096\n", "no_context_bound"},
		{"token measure", "bytes_per_token = 4.0\n", "no_token_measure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newProbeEnv(t, strings.Replace(selectorProbeRoster("flat", ""), tc.drop, "", 1), goodCapability(), "")
			sel := selectorStatusOf(t, env.start(nil))
			if sel.Usable || sel.Detail != tc.detail {
				t.Fatalf("selector = %+v, want unusable with %s", sel, tc.detail)
			}
		})
	}
}

func TestStatusSelectorRecordOnMeteredEndpointWithoutSpendingControl(t *testing.T) {
	// A record whose fingerprint matches the metered profile is journaled, as
	// start-time probing never writes one for a metered endpoint without
	// external control, so only the spending check can refuse the selector.
	metered := selectorProbeRoster("metered", "")
	env := newProbeEnv(t, selectorProbeRoster("flat", ""), goodCapability(), "")
	env.start(nil)
	rec, found, err := env.store.LatestProbeRecord("ep", "m-selector")
	if err != nil || !found {
		t.Fatalf("no probe record for the selector: %v", err)
	}
	pm, _, err := evidence.ParseProbeManifest(rec.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	rosterPath := filepath.Join(t.TempDir(), "metered.toml")
	if err := os.WriteFile(rosterPath, []byte(metered), 0o600); err != nil {
		t.Fatal(err)
	}
	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}
	var ep config.EndpointProfile
	for _, e := range roster.Endpoints {
		if e.Name == "ep" {
			ep = e
		}
	}
	if ep.SpendingControl == "external" || ep.DeclaredBilling != "metered" {
		t.Fatalf("endpoint = %+v", ep)
	}
	pm, err = evidence.NewProbeManifest(pm.Export, ep, "m-selector", probeAdapterVersion, transport.Calibration{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(pm)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.store.CreateRun(data); err != nil {
		t.Fatal(err)
	}
	env.rewriteRoster(metered)
	sel := selectorStatusOf(t, env.start(nil))
	if sel.Usable || sel.Detail != "spending_control_required" {
		t.Fatalf("selector = %+v, want unusable with spending_control_required", sel)
	}
}

func TestStatusSelectorUnprobedState(t *testing.T) {
	env := newProbeEnv(t, selectorProbeRoster("unknown", ""), goodCapability(), "")
	sel := selectorStatusOf(t, env.start(nil))
	if sel.State != engine.ParticipantUnprobed {
		t.Fatalf("state = %q, want unprobed", sel.State)
	}
}

func TestStartupProbeSelectorBlockedByHoldOnItsPool(t *testing.T) {
	roster := strings.Replace(selectorProbeRoster("flat", ""), "context_tokens = 4096", "pool = \"pa\"\ncontext_tokens = 4096", 1)
	env := newProbeEnv(t, roster, goodCapability(), "")
	env.spies["author"].fail = transport.ErrUncertain
	sel := selectorStatusOf(t, env.start(nil))
	if selectorProbed(env) {
		t.Fatal("the selector was probed on a held pool")
	}
	if sel.Usable || sel.Detail != "probe_failed:hold" && sel.Detail != "no_record" {
		t.Fatalf("selector = %+v", sel)
	}
}

// Health and cooling are a participant's: the endpoint's row first, then the
// member's, and a cooldown shows as rate_limited.
func TestStatusSelectorHealthAndCooling(t *testing.T) {
	setup := func(t *testing.T) (*probeEnv, *engine.Engine) {
		env := newProbeEnv(t, selectorProbeRoster("flat", ""), goodCapability(), "")
		eng := env.start(nil)
		if sel := selectorStatusOf(t, eng); !sel.Usable {
			t.Fatalf("selector = %+v", sel)
		}
		return env, eng
	}
	suspend := func(t *testing.T, env *probeEnv, model, cause string) {
		t.Helper()
		err := env.store.Tx(func(tx *journal.Tx) error {
			_, err := tx.SetHealthState("ep", model, journal.HealthSuspended, cause, env.clock.Now(), time.Minute, env.clock.Now().Add(time.Minute))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Run("member row suspended", func(t *testing.T) {
		env, eng := setup(t)
		suspend(t, env, "m-selector", "unauthorized")
		sel := selectorStatusOf(t, eng)
		if sel.State != "unauthorized" || sel.Health == nil || sel.Health.Row != "member" || sel.Health.Cause != "unauthorized" {
			t.Fatalf("selector = %+v health %+v", sel, sel.Health)
		}
	})
	t.Run("endpoint row suspended", func(t *testing.T) {
		env, eng := setup(t)
		suspend(t, env, "", "unreachable")
		sel := selectorStatusOf(t, eng)
		if sel.State != "unreachable" || sel.Health == nil || sel.Health.Row != "endpoint" {
			t.Fatalf("selector = %+v health %+v", sel, sel.Health)
		}
	})
	t.Run("cooling", func(t *testing.T) {
		env, eng := setup(t)
		now := env.clock.Now().UTC()
		err := env.store.Tx(func(tx *journal.Tx) error {
			return tx.RecordCooldown(journal.Cooldown{
				ScopeKey: "origin:http://localhost:11434|cred:", Identity: "origin:http://localhost:11434|cred:",
				Model: journal.WholeScopeModel, NotBefore: now.Add(time.Hour), Cause: "throttled", ObservedAt: now,
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		sel := selectorStatusOf(t, eng)
		if sel.State != "rate_limited" || sel.Cooling == nil || sel.Cooling.Cause != "throttled" || sel.Cooling.Until == nil {
			t.Fatalf("selector = %+v cooling %+v", sel, sel.Cooling)
		}
	})
}
