package manifest

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

func effortRoster(dialect, participantEffort string, resolved map[string]string) *config.Roster {
	return &config.Roster{
		Participants: []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1", ReasoningEffort: participantEffort}},
		Endpoints: []config.EndpointProfile{{
			Name:                     "ep1",
			BaseURL:                  "http://test",
			Dialect:                  dialect,
			ResolvedReasoningEfforts: resolved,
		}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Pools:         map[string]config.Pool{},
	}
}

func effortInput(store *journal.Store, roster *config.Roster) Input {
	return Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Unix(1700000000, 0),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}
}

func writeProbeRecord(t *testing.T, store *journal.Store, profile config.EndpointProfile) {
	t.Helper()
	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             profile.Name,
		Model:                    "m1",
		Identity:                 transport.NewUnknownIdentity(),
		ReportedModel:            "test-model",
		Streaming:                transport.TriUnknown,
		CancelObservable:         transport.TriUnknown,
		UsageAvailable:           transport.TriUnknown,
		ModelsEndpoint:           transport.TriUnknown,
		ModelListed:              transport.TriUnknown,
		SystemRoleHonored:        transport.TriUnknown,
		EligibleRequiredReviewer: transport.TriUnknown,
	}
	pm, err := evidence.NewProbeManifest(export, profile, "m1", "1.0", transport.Calibration{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(pm)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CreateRun(data); err != nil {
		t.Fatal(err)
	}
}

func TestBuild_ResponsesEffortChangeLeavesParticipantUnprobed(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	atLow := effortRoster(config.DialectResponsesV1, "low", map[string]string{"m1": "low"})
	writeProbeRecord(t, store, atLow.Endpoints[0])

	built, err := Build(effortInput(store, atLow))
	if err != nil {
		t.Fatal(err)
	}
	p := built.Participants["p1"]
	if !p.Usable || p.ReasoningEffort != "low" {
		t.Fatalf("at the probed effort: usable=%v effort=%q detail=%q", p.Usable, p.ReasoningEffort, p.Detail)
	}
	var doc struct {
		ProbeRecords map[string]map[string]json.RawMessage `json:"probe_records"`
	}
	if err := json.Unmarshal(built.JSON, &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc.ProbeRecords["p1"]["reasoning_effort"]); got != `"low"` {
		t.Errorf("manifest reasoning_effort = %s, want \"low\"", got)
	}

	atHigh := effortRoster(config.DialectResponsesV1, "high", map[string]string{"m1": "high"})
	built, err = Build(effortInput(store, atHigh))
	if err != nil {
		t.Fatal(err)
	}
	p = built.Participants["p1"]
	if p.Usable || p.Detail != "fingerprint_mismatch" {
		t.Errorf("at another effort: usable=%v detail=%q, want fingerprint_mismatch", p.Usable, p.Detail)
	}
	if p.ReasoningEffort != "high" {
		t.Errorf("effective effort = %q, want high", p.ReasoningEffort)
	}
}

func TestBuild_ChatCompletionsRosterHasNoEffort(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	roster := effortRoster(config.DialectChatCompletionsV1, "", nil)
	writeProbeRecord(t, store, roster.Endpoints[0])
	built, err := Build(effortInput(store, roster))
	if err != nil {
		t.Fatal(err)
	}
	if built.Participants["p1"].ReasoningEffort != "" {
		t.Error("chat participant must have no effort")
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(built.JSON, &doc); err != nil {
		t.Fatal(err)
	}
	var recs map[string]map[string]json.RawMessage
	if err := json.Unmarshal(doc["probe_records"], &recs); err != nil {
		t.Fatal(err)
	}
	if _, ok := recs["p1"]["reasoning_effort"]; ok {
		t.Error("chat probe record must not carry reasoning_effort")
	}
	if got := string(built.JSON); !jsonLacks(got, "reasoning_effort") {
		t.Error("chat manifest mentions reasoning_effort")
	}

	const wantRosterHash = "189c6f47d553db48d52dc2816c9ac052e7d20179e30abc764d51e52d8d372a26"
	if built.RosterHash != wantRosterHash {
		t.Errorf("roster hash = %s, want %s", built.RosterHash, wantRosterHash)
	}
}

func jsonLacks(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return false
		}
	}
	return true
}

func TestRosterToMap_WritesEffortOnlyWhenSet(t *testing.T) {
	r := effortRoster(config.DialectResponsesV1, "low", nil)
	r.Endpoints[0].RefereeReasoningEffort = "none"
	m, err := rosterToMap(r)
	if err != nil {
		t.Fatal(err)
	}
	if m["participants"].([]map[string]interface{})[0]["reasoning_effort"] != "low" {
		t.Error("participant reasoning_effort missing")
	}
	if m["endpoints"].([]map[string]interface{})[0]["referee_reasoning_effort"] != "none" {
		t.Error("endpoint referee_reasoning_effort missing")
	}
	h1, _ := computeRosterHash(m)
	r.Participants[0].ReasoningEffort = "high"
	m2, _ := rosterToMap(r)
	h2, _ := computeRosterHash(m2)
	if h1 == h2 {
		t.Error("roster hash did not follow a changed effort")
	}

	plain, _ := rosterToMap(effortRoster(config.DialectChatCompletionsV1, "", nil))
	if _, ok := plain["participants"].([]map[string]interface{})[0]["reasoning_effort"]; ok {
		t.Error("unset reasoning_effort written")
	}
	if _, ok := plain["endpoints"].([]map[string]interface{})[0]["referee_reasoning_effort"]; ok {
		t.Error("unset referee_reasoning_effort written")
	}
}
