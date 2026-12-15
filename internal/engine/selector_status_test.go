package engine_test

import (
	"os"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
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
	if !sel.Present || !sel.Usable || sel.Detail != "" || sel.Endpoint != "ep" || sel.Model != "m-selector" || !sel.ReceivesSelectedInputs || sel.State != "healthy" {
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
	// The record is written while the endpoint is flat; the same record is
	// then read on an endpoint declared metered without spending control.
	env := newProbeEnv(t, selectorProbeRoster("flat", ""), goodCapability(), "")
	env.start(nil)
	metered := strings.Replace(selectorProbeRoster("flat", ""), `declared_billing = "flat"`, `declared_billing = "metered"`, 1)
	if err := os.WriteFile(env.rosterPath, []byte(metered), 0o600); err != nil {
		t.Fatal(err)
	}
	sel := selectorStatusOf(t, env.start(nil))
	if sel.Usable {
		t.Fatalf("selector usable on a metered endpoint without spending control: %+v", sel)
	}
	if sel.Detail != "spending_control_required" && sel.Detail != "fingerprint_mismatch" {
		t.Fatalf("detail = %q", sel.Detail)
	}
}
