package manifest

import (
	"crypto/sha256"
	"encoding/hex"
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
	writeProbeRecordFor(t, store, profile, "m1")
}

func writeProbeRecordFor(t *testing.T, store *journal.Store, profile config.EndpointProfile, model string) {
	t.Helper()
	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             profile.Name,
		Model:                    model,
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
	pm, err := evidence.NewProbeManifest(export, profile, model, "1.0", transport.Calibration{})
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

// refereeRoster is a roster whose profile "ep1" names a referee that runs on
// "ep2", with the two dialects given.
func refereeRoster(dialect1, dialect2 string, resolved2 map[string]string) *config.Roster {
	return &config.Roster{
		Participants: []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints: []config.EndpointProfile{
			{Name: "ep1", BaseURL: "http://test", Dialect: dialect1, RefereeModel: "ref", RefereeEndpoint: "ep2"},
			{Name: "ep2", BaseURL: "http://test2", Dialect: dialect2, ResolvedReasoningEfforts: resolved2},
		},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Pools:         map[string]config.Pool{},
	}
}

func refereeRecordEffort(t *testing.T, built Built) (json.RawMessage, bool) {
	t.Helper()
	var doc struct {
		Referee map[string]map[string]json.RawMessage `json:"referee_probe_records"`
	}
	if err := json.Unmarshal(built.JSON, &doc); err != nil {
		t.Fatal(err)
	}
	rec, ok := doc.Referee["ep1"]
	if !ok {
		t.Fatalf("no referee probe record for ep1 in %s", built.JSON)
	}
	v, ok := rec["reasoning_effort"]
	return v, ok
}

func TestBuild_RefereeOnResponsesEndpointRecordsResolvedEffort(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	roster := refereeRoster(config.DialectChatCompletionsV1, config.DialectResponsesV1, map[string]string{"ref": "minimal"})
	writeProbeRecordFor(t, store, roster.Endpoints[1], "ref")
	built, err := Build(effortInput(store, roster))
	if err != nil {
		t.Fatal(err)
	}
	ref := built.Referees["ep1"]
	if !ref.Usable || ref.ReasoningEffort != "minimal" {
		t.Fatalf("referee usable=%v effort=%q detail=%q", ref.Usable, ref.ReasoningEffort, ref.Detail)
	}
	got, ok := refereeRecordEffort(t, built)
	if !ok || string(got) != `"minimal"` {
		t.Errorf("referee reasoning_effort = %s (present %v), want \"minimal\"", got, ok)
	}
	// The chat_completions_v1 participant on ep1 carries no entry.
	if built.Participants["p1"].ReasoningEffort != "" {
		t.Error("chat participant must have no effort")
	}

	// Another effort leaves the referee unprobed: no record, no entry.
	other := refereeRoster(config.DialectChatCompletionsV1, config.DialectResponsesV1, map[string]string{"ref": "high"})
	built, err = Build(effortInput(store, other))
	if err != nil {
		t.Fatal(err)
	}
	if ref := built.Referees["ep1"]; ref.Usable || ref.Detail != "fingerprint_mismatch" {
		t.Errorf("referee at another effort: usable=%v detail=%q", ref.Usable, ref.Detail)
	}
	if bytesContain(built.JSON, "referee_probe_records\":{\"ep1\"") {
		t.Error("unusable referee has a probe record in the manifest")
	}
}

func TestBuild_RefereeOnChatEndpointOmitsEffort(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	roster := refereeRoster(config.DialectResponsesV1, config.DialectChatCompletionsV1, nil)
	writeProbeRecordFor(t, store, roster.Endpoints[1], "ref")
	built, err := Build(effortInput(store, roster))
	if err != nil {
		t.Fatal(err)
	}
	if !built.Referees["ep1"].Usable {
		t.Fatalf("referee not usable: %q", built.Referees["ep1"].Detail)
	}
	if _, ok := refereeRecordEffort(t, built); ok {
		t.Error("referee on a chat_completions_v1 endpoint carries reasoning_effort")
	}
}

func TestBuild_UnusableParticipantHasNoProbeRecord(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	atLow := effortRoster(config.DialectResponsesV1, "low", map[string]string{"m1": "low"})
	writeProbeRecord(t, store, atLow.Endpoints[0])
	atHigh := effortRoster(config.DialectResponsesV1, "high", map[string]string{"m1": "high"})
	built, err := Build(effortInput(store, atHigh))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ProbeRecords map[string]json.RawMessage `json:"probe_records"`
	}
	if err := json.Unmarshal(built.JSON, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.ProbeRecords["p1"]; ok {
		t.Error("unusable participant has a probe record")
	}
}

func bytesContain(b []byte, sub string) bool { return !jsonLacks(string(b), sub) }

// TestBuild_ChatCompletionsManifestBytesPinned holds the digest of the whole
// manifest of a chat_completions_v1-only roster with a referee, computed
// before the effort entries existed.
func TestBuild_ChatCompletionsManifestBytesPinned(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	roster := refereeRoster(config.DialectChatCompletionsV1, config.DialectChatCompletionsV1, nil)
	writeProbeRecord(t, store, roster.Endpoints[0])
	writeProbeRecordFor(t, store, roster.Endpoints[1], "ref")
	built, err := Build(effortInput(store, roster))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(built.JSON)
	const wantManifestSHA256 = "c59205cada41185c0075b3d1ee094800b10f29ca68be529fe16945d4b1c51604"
	const wantRosterHash = "1491ba6f643d8acec9d3fbf9cd85609974556ef33d069aedaeed8197577b6e11"
	if got := hex.EncodeToString(sum[:]); got != wantManifestSHA256 {
		t.Errorf("manifest sha256 = %s, want %s", got, wantManifestSHA256)
	}
	if built.RosterHash != wantRosterHash {
		t.Errorf("roster hash = %s, want %s", built.RosterHash, wantRosterHash)
	}
}
