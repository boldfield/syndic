package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/boldfield/syndic/internal/referee"
	"github.com/boldfield/syndic/internal/tools"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

func TestBuild_CalibrationSafety_Default(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	safety := 0.75
	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{CalibrationSafety: &safety},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 4.0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	p := built.Participants["p1"]
	if !p.Usable {
		t.Error("participant should be usable")
	}

	if p.BytesPerToken == nil {
		t.Fatal("BytesPerToken should not be nil")
	}

	expected := 3.0
	if *p.BytesPerToken != expected {
		t.Errorf("expected %v, got %v", expected, *p.BytesPerToken)
	}
	if p.BytesPerTokenSource != "probe" {
		t.Errorf("expected source probe, got %q", p.BytesPerTokenSource)
	}
}

func TestBuild_CalibrationSafety_NonDefault(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	safety := 0.5
	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{CalibrationSafety: &safety},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 4.0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	p := built.Participants["p1"]
	if !p.Usable {
		t.Error("participant should be usable")
	}

	if p.BytesPerToken == nil {
		t.Fatal("BytesPerToken should not be nil")
	}

	expected := 2.0
	if *p.BytesPerToken != expected {
		t.Errorf("expected %v, got %v", expected, *p.BytesPerToken)
	}
	if p.BytesPerTokenSource != "probe" {
		t.Errorf("expected source probe, got %q", p.BytesPerTokenSource)
	}
}

func TestBuild_ContextBoundProbeWinsRoster(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	contextTokens := 2000
	roster := &config.Roster{
		Participants: []config.Participant{{
			ID:            "p1",
			Endpoint:      "ep1",
			Model:         "m1",
			ContextTokens: &contextTokens,
		}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRunWithContext(t, store, "ep1", "m1", 4000)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	p := built.Participants["p1"]
	if p.ContextBound == nil || *p.ContextBound != 4000 {
		t.Errorf("expected context bound 4000, got %v", p.ContextBound)
	}
	if p.ContextSource != "probe" {
		t.Errorf("expected source probe, got %q", p.ContextSource)
	}
}

func TestBuild_SharedEndpointModel(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants: []config.Participant{
			{ID: "p1", Endpoint: "ep1", Model: "m1"},
			{ID: "p2", Endpoint: "ep1", Model: "m1"},
		},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if !built.Participants["p1"].Usable {
		t.Error("p1 should be usable")
	}
	if !built.Participants["p2"].Usable {
		t.Error("p2 should be usable")
	}

	if built.Participants["p1"].Expected.ReportedModel != built.Participants["p2"].Expected.ReportedModel {
		t.Error("shared participants should have same expected model")
	}
}

func TestBuild_ManifestJSON_TopLevelKeys(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	var manifest_out map[string]interface{}
	err = json.Unmarshal(built.JSON, &manifest_out)
	if err != nil {
		t.Fatalf("failed to unmarshal manifest: %v", err)
	}

	expectedKeys := map[string]bool{
		"kind":                  true,
		"engine_version":        true,
		"started_at":            true,
		"roster":                true,
		"roster_path":           true,
		"roster_file_sha256":    true,
		"probe_records":         true,
		"expected":              true,
		"tool_definitions_hash": true,
	}

	for key := range manifest_out {
		if !expectedKeys[key] {
			t.Errorf("unexpected key in manifest: %s", key)
		}
		delete(expectedKeys, key)
	}

	if len(expectedKeys) > 0 {
		for key := range expectedKeys {
			t.Errorf("missing key in manifest: %s", key)
		}
	}

	if manifest_out["kind"] != "engine" {
		t.Errorf("expected kind=engine, got %v", manifest_out["kind"])
	}
}

func TestBuild_UnusableParticipantsOmitted(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants: []config.Participant{
			{ID: "p1", Endpoint: "ep1", Model: "m1"},
			{ID: "p2", Endpoint: "ep2", Model: "m2"},
		},
		Endpoints: []config.EndpointProfile{
			{Name: "ep1", BaseURL: "http://test"},
			{Name: "ep2", BaseURL: "http://test2"},
		},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if !built.Participants["p1"].Usable {
		t.Fatalf("p1 should be usable, detail: %s", built.Participants["p1"].Detail)
	}

	if built.Participants["p2"].Usable {
		t.Fatal("p2 should not be usable")
	}
	if built.Participants["p2"].Detail != "no_record" {
		t.Errorf("p2 detail should be no_record, got %q", built.Participants["p2"].Detail)
	}

	var manifest_out map[string]interface{}
	err = json.Unmarshal(built.JSON, &manifest_out)
	if err != nil {
		t.Fatalf("failed to unmarshal manifest: %v", err)
	}

	probeRecords := manifest_out["probe_records"].(map[string]interface{})
	if _, ok := probeRecords["p1"]; !ok {
		t.Error("usable p1 should be in probe_records")
	}
	if _, ok := probeRecords["p2"]; ok {
		t.Error("unusable p2 should not be in probe_records")
	}

	expectedMap := manifest_out["expected"].(map[string]interface{})
	if _, ok := expectedMap["p1"]; !ok {
		t.Error("usable p1 should be in expected")
	}
	if _, ok := expectedMap["p2"]; ok {
		t.Error("unusable p2 should not be in expected")
	}
}

func TestBuild_DeterministicManifest(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	now := time.Now().Truncate(time.Second)

	in1 := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      now,
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built1, err := Build(in1)
	if err != nil {
		t.Fatalf("first Build failed: %v", err)
	}

	in2 := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      now,
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built2, err := Build(in2)
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}

	if string(built1.JSON) != string(built2.JSON) {
		t.Error("identical builds should produce identical JSON")
	}
	if built1.RosterHash != built2.RosterHash {
		t.Error("identical rosters should produce identical hash")
	}
}

func TestBuild_DifferentStartedAt_SameRosterHash(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	now := time.Now().Truncate(time.Second)

	in1 := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      now,
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built1, err := Build(in1)
	if err != nil {
		t.Fatalf("first Build failed: %v", err)
	}

	in2 := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      now.Add(time.Hour),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built2, err := Build(in2)
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}

	if string(built1.JSON) == string(built2.JSON) {
		t.Error("different StartedAt should produce different JSON")
	}
	if built1.RosterHash != built2.RosterHash {
		t.Error("same roster should produce same hash regardless of StartedAt")
	}
}

func TestRosterFileChanged(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "roster.toml")
	content := []byte("original content")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatalf("failed to write file: %v", err)
	}

	hash := sha256hash(content)

	changed, err := RosterFileChanged(path, hash)
	if err != nil {
		t.Fatalf("RosterFileChanged failed: %v", err)
	}
	if changed {
		t.Error("same file should not be reported as changed")
	}

	modifiedContent := []byte("original content\n# comment")
	if err := os.WriteFile(path, modifiedContent, 0600); err != nil {
		t.Fatalf("failed to write modified file: %v", err)
	}

	changed, err = RosterFileChanged(path, hash)
	if err != nil {
		t.Fatalf("RosterFileChanged failed: %v", err)
	}
	if !changed {
		t.Error("modified file should be reported as changed")
	}

	if err := os.Remove(path); err != nil {
		t.Fatalf("failed to remove file: %v", err)
	}

	changed, err = RosterFileChanged(path, hash)
	if err != nil {
		t.Fatalf("RosterFileChanged failed: %v", err)
	}
	if !changed {
		t.Error("removed file should be reported as changed")
	}

	// Restore the file and verify it's not reported as changed
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatalf("failed to restore file: %v", err)
	}

	changed, err = RosterFileChanged(path, hash)
	if err != nil {
		t.Fatalf("RosterFileChanged failed: %v", err)
	}
	if changed {
		t.Error("restored file should not be reported as changed")
	}
}

func TestBuild_ExpectedValues(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	seedIdentity, err := transport.NewDigestIdentity("sha256:abcdef0123456789", "m1")
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	createTestProbeRunWithIdentity(t, store, "ep1", "m1", seedIdentity)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	p := built.Participants["p1"]
	if !p.Usable {
		t.Error("participant should be usable")
	}

	if p.Expected.ReportedModel != "test-model" {
		t.Errorf("expected reported model test-model, got %q", p.Expected.ReportedModel)
	}
	wantIdentity, err := transport.NewDigestIdentity("sha256:abcdef0123456789", "m1")
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	if p.Expected.Identity != wantIdentity {
		t.Errorf("expected identity %+v, got %+v", wantIdentity, p.Expected.Identity)
	}

	var manifest_out map[string]interface{}
	err = json.Unmarshal(built.JSON, &manifest_out)
	if err != nil {
		t.Fatalf("failed to unmarshal manifest: %v", err)
	}

	expectedMap := manifest_out["expected"].(map[string]interface{})
	if expectedMap["p1"] == nil {
		t.Fatal("p1 should be in expected")
	}

	expectedObj := expectedMap["p1"].(map[string]interface{})
	if expectedObj["reported_model"] != "test-model" {
		t.Errorf("expected reported_model test-model, got %v", expectedObj["reported_model"])
	}
	idObj, ok := expectedObj["identity"].(map[string]interface{})
	if !ok {
		t.Fatal("expected identity should be in manifest")
	}
	if idObj["Kind"] != string(wantIdentity.Kind) || idObj["Value"] != wantIdentity.Value {
		t.Errorf("manifest identity = %v, want %+v", idObj, wantIdentity)
	}
}

func TestBuild_NoFingerprint(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants: []config.Participant{
			{ID: "p1", Endpoint: "ep1", Model: "m1"},
			{ID: "p2", Endpoint: "ep2", Model: "m2"},
		},
		Endpoints: []config.EndpointProfile{
			{Name: "ep1", BaseURL: "http://test"},
			{Name: "ep2", BaseURL: "http://test2"},
		},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)
	createTestProbeRunWithoutFingerprint(t, store, "ep2", "m2")

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if built.Participants["p2"].Usable {
		t.Error("p2 without fingerprint should not be usable")
	}
	if built.Participants["p2"].Detail != "no_fingerprint" {
		t.Errorf("p2 detail should be no_fingerprint, got %q", built.Participants["p2"].Detail)
	}
}

func TestBuild_FingerprintMismatchBaseURL(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants: []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints: []config.EndpointProfile{{
			Name:    "ep1",
			BaseURL: "http://changed-url",
		}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if built.Participants["p1"].Usable {
		t.Error("p1 with mismatched base URL should not be usable")
	}
	if built.Participants["p1"].Detail != "fingerprint_mismatch" {
		t.Errorf("p1 detail should be fingerprint_mismatch, got %q", built.Participants["p1"].Detail)
	}
}

func TestBuild_FingerprintMismatchAdapterVersion(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "2.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if built.Participants["p1"].Usable {
		t.Error("p1 with mismatched adapter version should not be usable")
	}
	if built.Participants["p1"].Detail != "fingerprint_mismatch" {
		t.Errorf("p1 detail should be fingerprint_mismatch, got %q", built.Participants["p1"].Detail)
	}
}

func TestBuild_ContextBoundRosterFallback(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	contextTokens := 2000
	roster := &config.Roster{
		Participants: []config.Participant{{
			ID:            "p1",
			Endpoint:      "ep1",
			Model:         "m1",
			ContextTokens: &contextTokens,
		}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRunWithoutContext(t, store, "ep1", "m1")

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	p := built.Participants["p1"]
	if p.ContextBound == nil || *p.ContextBound != 2000 {
		t.Errorf("expected context bound 2000, got %v", p.ContextBound)
	}
	if p.ContextSource != "roster" {
		t.Errorf("expected source roster, got %q", p.ContextSource)
	}
}

func TestBuild_BytesPerTokenRosterFallback(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	bytesPerToken := 2.5
	roster := &config.Roster{
		Participants: []config.Participant{{
			ID:            "p1",
			Endpoint:      "ep1",
			Model:         "m1",
			BytesPerToken: &bytesPerToken,
		}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRunWithoutCalibration(t, store, "ep1", "m1")

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	p := built.Participants["p1"]
	if p.BytesPerToken == nil || *p.BytesPerToken != 2.5 {
		t.Errorf("expected bytes per token 2.5, got %v", p.BytesPerToken)
	}
	if p.BytesPerTokenSource != "roster" {
		t.Errorf("expected source roster, got %q", p.BytesPerTokenSource)
	}
}

func TestBuild_ModelChangesRosterHash(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster1 := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	roster2 := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m2"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	now := time.Now().Truncate(time.Second)

	in1 := Input{
		Store:          store,
		Roster:         roster1,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      now,
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built1, err := Build(in1)
	if err != nil {
		t.Fatalf("first Build failed: %v", err)
	}

	in2 := Input{
		Store:          store,
		Roster:         roster2,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      now,
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built2, err := Build(in2)
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}

	if built1.RosterHash == built2.RosterHash {
		t.Error("different model should produce different roster hash")
	}
}

func TestBuild_NewerMismatchingRecordOverridesOlder(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://changed-url"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	// Create an older record that matches the roster (with changed-url)
	createTestProbeRunWithBaseURL(t, store, "ep1", "m1", 0, "http://changed-url")
	// Create a newer record that doesn't match (with test URL)
	createTestProbeRunWithBaseURL(t, store, "ep1", "m1", 0, "http://test")

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if built.Participants["p1"].Usable {
		t.Error("p1 should not be usable when newer record has fingerprint mismatch")
	}
	if built.Participants["p1"].Detail != "fingerprint_mismatch" {
		t.Errorf("p1 detail should be fingerprint_mismatch, got %q", built.Participants["p1"].Detail)
	}

	// Now test that an older matching record is used when there's no newer record
	roster2 := &config.Roster{
		Participants:  []config.Participant{{ID: "p2", Endpoint: "ep1", Model: "m2"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://changed-url"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p2"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRunWithBaseURL(t, store, "ep1", "m2", 0, "http://changed-url")

	in2 := Input{
		Store:          store,
		Roster:         roster2,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built2, err := Build(in2)
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}

	if !built2.Participants["p2"].Usable {
		t.Errorf("p2 should be usable with matching record, detail: %s", built2.Participants["p2"].Detail)
	}
}

func TestBuild_FingerprintMismatchAuthReference(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants: []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints: []config.EndpointProfile{{
			Name:    "ep1",
			BaseURL: "http://test",
			Auth: &config.SecretRef{
				Source: "env",
				Name:   "CHANGED_API_KEY",
			},
		}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if built.Participants["p1"].Usable {
		t.Error("p1 with mismatched auth reference should not be usable")
	}
	if built.Participants["p1"].Detail != "fingerprint_mismatch" {
		t.Errorf("p1 detail should be fingerprint_mismatch, got %q", built.Participants["p1"].Detail)
	}
}

func TestBuild_ContextBoundNil(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRunWithoutContext(t, store, "ep1", "m1")

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	p := built.Participants["p1"]
	if p.ContextBound != nil {
		t.Errorf("expected context bound to be nil, got %v", p.ContextBound)
	}
	if p.ContextSource != "" {
		t.Errorf("expected empty context source, got %q", p.ContextSource)
	}
}

func TestBuild_BytesPerTokenNil(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	createTestProbeRunWithoutCalibration(t, store, "ep1", "m1")

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	p := built.Participants["p1"]
	if p.BytesPerToken != nil {
		t.Errorf("expected bytes per token to be nil, got %v", p.BytesPerToken)
	}
	if p.BytesPerTokenSource != "" {
		t.Errorf("expected empty bytes per token source, got %q", p.BytesPerTokenSource)
	}
}

func TestBuild_SecretReferenceSafety(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants: []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints: []config.EndpointProfile{{
			Name:    "ep1",
			BaseURL: "http://test",
			Auth: &config.SecretRef{
				Source: "env",
				Name:   "TEST_API_KEY",
			},
		}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}

	const sentinel = "RESOLVED_SECRET_VALUE"
	t.Setenv("TEST_API_KEY", sentinel)
	if got, err := config.NewEnvFileResolver("").Resolve(*roster.Endpoints[0].Auth); err != nil || got != sentinel {
		t.Fatalf("resolver precondition: got %q, err %v", got, err)
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	manifestStr := string(built.JSON)

	// The manifest should contain the reference name
	if !strings.Contains(manifestStr, "env:TEST_API_KEY") {
		t.Error("manifest should contain the secret reference name 'env:TEST_API_KEY'")
	}

	if strings.Contains(manifestStr, sentinel) {
		t.Error("manifest should not contain resolved secret values")
	}
}

func openTestDB(t *testing.T) (*journal.DB, func()) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "test.db")

	db, err := journal.Open(dbPath)
	if err != nil {
		t.Fatalf("failed to open journal: %v", err)
	}

	return db, func() {
		if err := db.Close(); err != nil {
			t.Logf("failed to close db: %v", err)
		}
	}
}

func createTestProbeRun(t *testing.T, store *journal.Store, endpoint, model string, calibration float64) {
	profile := config.EndpointProfile{
		Name:    endpoint,
		BaseURL: "http://test",
	}

	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             endpoint,
		DeclaredLocation:         "local",
		DeclaredExecution:        "local",
		DeclaredBilling:          "none",
		NetworkDependency:        "none",
		Model:                    model,
		AuthMode:                 "api-key",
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

	cal := transport.Calibration{}
	if calibration > 0 {
		cal.Available = true
		cal.BytesPerToken = calibration
	}

	manifest, err := evidence.NewProbeManifest(export, profile, model, "1.0", cal)
	if err != nil {
		t.Fatalf("failed to create probe manifest: %v", err)
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("failed to marshal manifest: %v", err)
	}

	_, _, err = store.CreateRun(data)
	if err != nil {
		t.Fatalf("failed to create probe run: %v", err)
	}
}

func createTestProbeRunWithIdentity(t *testing.T, store *journal.Store, endpoint, model string, id transport.ModelIdentity) {
	t.Helper()
	profile := config.EndpointProfile{Name: endpoint, BaseURL: "http://test"}
	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             endpoint,
		DeclaredLocation:         "local",
		DeclaredExecution:        "local",
		DeclaredBilling:          "none",
		NetworkDependency:        "none",
		Model:                    model,
		AuthMode:                 "api-key",
		Identity:                 id,
		ReportedModel:            "test-model",
		Streaming:                transport.TriUnknown,
		CancelObservable:         transport.TriUnknown,
		UsageAvailable:           transport.TriUnknown,
		ModelsEndpoint:           transport.TriUnknown,
		ModelListed:              transport.TriUnknown,
		SystemRoleHonored:        transport.TriUnknown,
		EligibleRequiredReviewer: transport.TriUnknown,
	}
	m, err := evidence.NewProbeManifest(export, profile, model, "1.0", transport.Calibration{})
	if err != nil {
		t.Fatalf("failed to create probe manifest: %v", err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("failed to marshal manifest: %v", err)
	}
	if _, _, err := store.CreateRun(data); err != nil {
		t.Fatalf("failed to create probe run: %v", err)
	}
}

func createTestProbeRunWithContext(t *testing.T, store *journal.Store, endpoint, model string, contextBound int) {
	profile := config.EndpointProfile{
		Name:    endpoint,
		BaseURL: "http://test",
	}

	cb := contextBound
	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             endpoint,
		DeclaredLocation:         "local",
		DeclaredExecution:        "local",
		DeclaredBilling:          "none",
		NetworkDependency:        "none",
		Model:                    model,
		AuthMode:                 "api-key",
		Identity:                 transport.NewUnknownIdentity(),
		ReportedModel:            "test-model",
		ContextBound:             &cb,
		Streaming:                transport.TriUnknown,
		CancelObservable:         transport.TriUnknown,
		UsageAvailable:           transport.TriUnknown,
		ModelsEndpoint:           transport.TriUnknown,
		ModelListed:              transport.TriUnknown,
		SystemRoleHonored:        transport.TriUnknown,
		EligibleRequiredReviewer: transport.TriUnknown,
	}

	cal := transport.Calibration{}
	manifest, err := evidence.NewProbeManifest(export, profile, model, "1.0", cal)
	if err != nil {
		t.Fatalf("failed to create probe manifest: %v", err)
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("failed to marshal manifest: %v", err)
	}

	_, _, err = store.CreateRun(data)
	if err != nil {
		t.Fatalf("failed to create probe run: %v", err)
	}
}

func createTestProbeRunWithoutContext(t *testing.T, store *journal.Store, endpoint, model string) {
	profile := config.EndpointProfile{
		Name:    endpoint,
		BaseURL: "http://test",
	}

	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             endpoint,
		DeclaredLocation:         "local",
		DeclaredExecution:        "local",
		DeclaredBilling:          "none",
		NetworkDependency:        "none",
		Model:                    model,
		AuthMode:                 "api-key",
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

	cal := transport.Calibration{}
	manifest, err := evidence.NewProbeManifest(export, profile, model, "1.0", cal)
	if err != nil {
		t.Fatalf("failed to create probe manifest: %v", err)
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("failed to marshal manifest: %v", err)
	}

	_, _, err = store.CreateRun(data)
	if err != nil {
		t.Fatalf("failed to create probe run: %v", err)
	}
}

func createTestProbeRunWithoutCalibration(t *testing.T, store *journal.Store, endpoint, model string) {
	profile := config.EndpointProfile{
		Name:    endpoint,
		BaseURL: "http://test",
	}

	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             endpoint,
		DeclaredLocation:         "local",
		DeclaredExecution:        "local",
		DeclaredBilling:          "none",
		NetworkDependency:        "none",
		Model:                    model,
		AuthMode:                 "api-key",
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

	cal := transport.Calibration{}
	manifest, err := evidence.NewProbeManifest(export, profile, model, "1.0", cal)
	if err != nil {
		t.Fatalf("failed to create probe manifest: %v", err)
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("failed to marshal manifest: %v", err)
	}

	_, _, err = store.CreateRun(data)
	if err != nil {
		t.Fatalf("failed to create probe run: %v", err)
	}
}

func createTestProbeRunWithBaseURL(t *testing.T, store *journal.Store, endpoint, model string, calibration float64, baseURL string) {
	profile := config.EndpointProfile{
		Name:    endpoint,
		BaseURL: baseURL,
	}

	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             endpoint,
		DeclaredLocation:         "local",
		DeclaredExecution:        "local",
		DeclaredBilling:          "none",
		NetworkDependency:        "none",
		Model:                    model,
		AuthMode:                 "api-key",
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

	cal := transport.Calibration{}
	if calibration > 0 {
		cal.Available = true
		cal.BytesPerToken = calibration
	}

	manifest, err := evidence.NewProbeManifest(export, profile, model, "1.0", cal)
	if err != nil {
		t.Fatalf("failed to create probe manifest: %v", err)
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("failed to marshal manifest: %v", err)
	}

	_, _, err = store.CreateRun(data)
	if err != nil {
		t.Fatalf("failed to create probe run: %v", err)
	}
}

func createTestProbeRunWithoutFingerprint(t *testing.T, store *journal.Store, endpoint, model string) {
	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             endpoint,
		DeclaredLocation:         "local",
		DeclaredExecution:        "local",
		DeclaredBilling:          "none",
		NetworkDependency:        "none",
		Model:                    model,
		AuthMode:                 "api-key",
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

	bareJSON, err := json.Marshal(export)
	if err != nil {
		t.Fatalf("failed to marshal bare export: %v", err)
	}

	_, _, err = store.CreateRun(bareJSON)
	if err != nil {
		t.Fatalf("failed to create probe run: %v", err)
	}
}

func sha256hash(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func TestBuild_SubSecondStartedAtDiffers(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)
	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Budgets:       config.Budgets{},
		Pools:         map[string]config.Pool{},
	}
	createTestProbeRun(t, store, "ep1", "m1", 0)

	base := time.Date(2026, 11, 18, 12, 0, 0, 100, time.UTC)
	build := func(ts time.Time) Built {
		b, err := Build(Input{
			Store:          store,
			Roster:         roster,
			RosterPath:     "/path/to/roster.toml",
			RosterFile:     []byte("content"),
			EngineVersion:  "1.0",
			StartedAt:      ts,
			AdapterVersion: func(p config.Participant) string { return "1.0" },
		})
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		return b
	}
	b1 := build(base)
	b2 := build(base.Add(time.Nanosecond))
	if string(b1.JSON) == string(b2.JSON) {
		t.Error("manifests for StartedAt differing by 1ns should differ")
	}
	if b1.RosterHash != b2.RosterHash {
		t.Error("RosterHash must not depend on StartedAt")
	}
}

func TestBuild_ToolsAndRefereeDefinitionsFrozen(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	allowWeb := false
	fetches, calls, revCalls, resBytes, refTokens := 7, 8, 9, 1234, 32
	floorBytes, reserveBytes := 600, 700
	roster := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test", RefereeModel: "referee-model", RefereeEndpoint: "local-ref"}},
		DefaultPreset: "default",
		Presets: map[string]config.Preset{
			"default": {
				Mode:             "solo",
				Author:           "p1",
				Tools:            []string{"read", "write"},
				ReviewerTools:    []string{"read", "web"},
				AllowWebWithRead: &allowWeb,
			},
		},
		Tools: &config.ToolsConfig{
			AllowWebWithRead:       &allowWeb,
			ProtectedPaths:         []string{".git/", "secret/**"},
			FileEgressDestinations: []string{"ep1"},
			MaxFetchesPerTurn:      &fetches,
			MaxCallsPerTurn:        &calls,
			MaxReviewerCalls:       &revCalls,
			MaxResultBytes:         &resBytes,
			ResultFloorBytes:       &floorBytes,
			ReviewerReserveBytes:   &reserveBytes,
			Web:                    &config.WebConfig{AllowedHosts: []string{"example.com", "*.example.org"}},
			Referee:                &config.RefereeConfig{MaxOutputTokens: &refTokens},
		},
		Budgets: config.Budgets{},
		Pools:   map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	in := Input{
		Store:          store,
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built, err := Build(in)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	var manifest_out map[string]interface{}
	err = json.Unmarshal(built.JSON, &manifest_out)
	if err != nil {
		t.Fatalf("failed to unmarshal manifest: %v", err)
	}

	rosterObj := manifest_out["roster"].(map[string]interface{})

	// Check that tools are frozen in the manifest
	toolsObj, ok := rosterObj["tools"].(map[string]interface{})
	if !ok {
		t.Fatal("tools should be in manifest")
	}

	if toolsObj["allow_web_with_read"] != false {
		t.Errorf("allow_web_with_read should be false in manifest, got %v", toolsObj["allow_web_with_read"])
	}

	// Check that preset tools are frozen
	presetsObj := rosterObj["presets"].(map[string]interface{})
	presetDefault := presetsObj["default"].(map[string]interface{})

	if tools, ok := presetDefault["tools"].([]interface{}); !ok || len(tools) != 2 {
		t.Errorf("preset tools not properly frozen in manifest")
	}

	if presetDefault["allow_web_with_read"] != false {
		t.Errorf("preset allow_web_with_read should be false in manifest, got %v", presetDefault["allow_web_with_read"])
	}

	// Check that referee model is frozen in endpoints
	endpointsObj := rosterObj["endpoints"].([]interface{})
	endpointDefault := endpointsObj[0].(map[string]interface{})

	if endpointDefault["referee_mcp_template_hash"] != referee.MCPTemplateHash() {
		t.Errorf("referee_mcp_template_hash should be frozen in manifest, got %v", endpointDefault["referee_mcp_template_hash"])
	}
	if endpointDefault["referee_command_template_hash"] != referee.CommandTemplateHash() {
		t.Errorf("referee_command_template_hash should be frozen in manifest, got %v", endpointDefault["referee_command_template_hash"])
	}
	if endpointDefault["referee_template_hash"] != referee.TemplateHash() {
		t.Errorf("referee_template_hash should be frozen in manifest, got %v", endpointDefault["referee_template_hash"])
	}
	// The tool definitions hash is frozen at the top level, whatever the
	// presets enable; it equals the hash of the canonical definitions, so a
	// change of one byte in any definition changes the manifest.
	if manifest_out["tool_definitions_hash"] != tools.DefinitionsHash() {
		t.Errorf("tool_definitions_hash should be frozen in manifest, got %v", manifest_out["tool_definitions_hash"])
	}
	if endpointDefault["referee_model"] != "referee-model" {
		t.Errorf("referee_model should be frozen in manifest, got %v", endpointDefault["referee_model"])
	}
	if endpointDefault["referee_endpoint"] != "local-ref" {
		t.Errorf("referee_endpoint should be frozen in manifest, got %v", endpointDefault["referee_endpoint"])
	}
	if rt, ok := presetDefault["reviewer_tools"].([]interface{}); !ok || len(rt) != 2 {
		t.Errorf("reviewer_tools not frozen: %v", presetDefault["reviewer_tools"])
	}
	wantList := func(name string, got interface{}, want ...string) {
		l, ok := got.([]interface{})
		if !ok || len(l) != len(want) {
			t.Errorf("%s = %v, want %v", name, got, want)
			return
		}
		for i := range want {
			if l[i] != want[i] {
				t.Errorf("%s = %v, want %v", name, got, want)
			}
		}
	}
	wantList("protected_paths", toolsObj["protected_paths"], ".git/", "secret/**")
	wantList("file_egress_destinations", toolsObj["file_egress_destinations"], "ep1")
	for k, v := range map[string]float64{"max_fetches_per_turn": 7, "max_calls_per_turn": 8, "max_reviewer_calls": 9, "max_result_bytes": 1234, "result_floor_bytes": 600, "reviewer_reserve_bytes": 700} {
		if toolsObj[k] != v {
			t.Errorf("%s = %v, want %v", k, toolsObj[k], v)
		}
	}
	wantList("allowed_hosts", toolsObj["web"].(map[string]interface{})["allowed_hosts"], "example.com", "*.example.org")
	if toolsObj["referee"].(map[string]interface{})["max_output_tokens"] != float64(32) {
		t.Errorf("referee max_output_tokens not frozen: %v", toolsObj["referee"])
	}
}

func TestBuild_AllowWebWithReadDifferenceAffectsRosterHash(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)

	allowWeb := true
	disallowWeb := false

	roster1 := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets: map[string]config.Preset{
			"default": {
				Mode:             "solo",
				Author:           "p1",
				AllowWebWithRead: &allowWeb,
			},
		},
		Budgets: config.Budgets{},
		Pools:   map[string]config.Pool{},
	}

	roster2 := &config.Roster{
		Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
		Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
		DefaultPreset: "default",
		Presets: map[string]config.Preset{
			"default": {
				Mode:             "solo",
				Author:           "p1",
				AllowWebWithRead: &disallowWeb,
			},
		},
		Budgets: config.Budgets{},
		Pools:   map[string]config.Pool{},
	}

	createTestProbeRun(t, store, "ep1", "m1", 0)

	now := time.Now().Truncate(time.Second)

	in1 := Input{
		Store:          store,
		Roster:         roster1,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      now,
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built1, err := Build(in1)
	if err != nil {
		t.Fatalf("first Build failed: %v", err)
	}

	in2 := Input{
		Store:          store,
		Roster:         roster2,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      now,
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	}

	built2, err := Build(in2)
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}

	if built1.RosterHash == built2.RosterHash {
		t.Error("different allow_web_with_read should produce different roster hash")
	}
}

func TestBuild_DeliberatePresetAffectsRosterHash(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()

	store := journal.NewStore(db)
	createTestProbeRun(t, store, "ep1", "m1", 0)
	now := time.Now().Truncate(time.Second)

	hash := func(proposers []string, integrator string) string {
		roster := &config.Roster{
			Participants: []config.Participant{
				{ID: "a", Endpoint: "ep1", Model: "m1"},
				{ID: "b", Endpoint: "ep1", Model: "m1"},
				{ID: "c", Endpoint: "ep1", Model: "m1"},
			},
			Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
			DefaultPreset: "d",
			Presets: map[string]config.Preset{
				"d": {Mode: config.ModeDeliberate, Proposers: proposers, Integrator: integrator},
			},
			Budgets: config.Budgets{},
			Pools:   map[string]config.Pool{},
		}
		built, err := Build(Input{
			Store:          store,
			Roster:         roster,
			RosterPath:     "/path/to/roster.toml",
			RosterFile:     []byte("content"),
			EngineVersion:  "1.0",
			StartedAt:      now,
			AdapterVersion: func(p config.Participant) string { return "1.0" },
		})
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		return built.RosterHash
	}

	base := hash([]string{"a", "b"}, "a")
	if base == hash([]string{"a", "b"}, "b") {
		t.Error("different integrator should produce different roster hash")
	}
	if base == hash([]string{"a", "b", "c"}, "a") {
		t.Error("different proposers should produce different roster hash")
	}
}

// A referee is read from its probe record as a participant on its endpoint
// would be: the one an endpoint names runs on the endpoint or on its
// referee_endpoint, its record and the template hash are in the manifest, and
// a referee with no record is built unusable with the reason.
func TestBuild_Referees(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	roster := &config.Roster{
		Participants: []config.Participant{{ID: "p1", Endpoint: "cloud", Model: "m1"}, {ID: "p2", Endpoint: "plain", Model: "m2"}},
		Endpoints: []config.EndpointProfile{
			{Name: "cloud", BaseURL: "http://cloud", RefereeModel: "ref", RefereeEndpoint: "lan"},
			{Name: "lan", BaseURL: "http://test"},
			{Name: "plain", BaseURL: "http://plain", RefereeModel: "unprobed"},
		},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
		Pools:         map[string]config.Pool{},
	}
	createTestProbeRun(t, store, "lan", "ref", 4.0)

	built, err := Build(Input{
		Store: store, Roster: roster, RosterPath: "/r.toml", RosterFile: []byte("x"), EngineVersion: "1.0", StartedAt: time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(built.Referees) != 2 {
		t.Fatalf("referees %+v, want one per endpoint naming a referee model", built.Referees)
	}
	cloud := built.Referees["cloud"]
	if !cloud.Usable || cloud.RunEndpoint != "lan" || cloud.Model != "ref" || cloud.TemplateHash != referee.TemplateHash() || cloud.CommandTemplateHash != referee.CommandTemplateHash() || cloud.MCPTemplateHash != referee.MCPTemplateHash() || cloud.BytesPerToken == nil {
		t.Fatalf("cloud referee %+v", cloud)
	}
	plain := built.Referees["plain"]
	if plain.Usable || plain.Detail != "no_record" || plain.RunEndpoint != "plain" || plain.CommandTemplateHash != referee.CommandTemplateHash() {
		t.Fatalf("plain referee %+v", plain)
	}

	var m map[string]json.RawMessage
	if err := json.Unmarshal(built.JSON, &m); err != nil {
		t.Fatal(err)
	}
	var records map[string]json.RawMessage
	if err := json.Unmarshal(m["referee_probe_records"], &records); err != nil || len(records) != 1 || records["cloud"] == nil {
		t.Fatalf("referee_probe_records = %s, err %v; want the usable record by endpoint", m["referee_probe_records"], err)
	}
}

func TestRosterToMap_QuickProfileDeliberateBounds(t *testing.T) {
	p, c, i := 111, 222, 333
	roster := &config.Roster{
		Quick: map[string]config.QuickProfile{
			"fast": {Preset: "x", Budgets: &config.Budgets{
				ProposerMaxOutputTokens:   &p,
				CritiqueMaxOutputTokens:   &c,
				IntegratorMaxOutputTokens: &i,
			}},
		},
	}
	m, err := rosterToMap(roster)
	if err != nil {
		t.Fatal(err)
	}
	b, ok := m["quick"].(map[string]map[string]interface{})["fast"]["budgets"].(map[string]interface{})
	if !ok {
		t.Fatal("quick profile budgets not serialized")
	}
	for k, want := range map[string]int{
		"proposer_max_output_tokens":   111,
		"critique_max_output_tokens":   222,
		"integrator_max_output_tokens": 333,
	} {
		if b[k] != want {
			t.Errorf("%s = %v, want %d", k, b[k], want)
		}
	}
}

// createRefereeFigureRun stores a probe record for the roster's endpoint
// profile, as the engine would, with the context bound the record reports (nil
// for none).
func createRefereeFigureRun(t *testing.T, store *journal.Store, roster *config.Roster, endpoint, model string, contextBound *int) {
	t.Helper()
	profile := *findEndpoint(roster, endpoint)
	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             endpoint,
		DeclaredLocation:         "local",
		DeclaredExecution:        "local",
		DeclaredBilling:          "none",
		NetworkDependency:        "none",
		Model:                    model,
		AuthMode:                 "api-key",
		Identity:                 transport.NewUnknownIdentity(),
		ReportedModel:            "test-model",
		Streaming:                transport.TriUnknown,
		CancelObservable:         transport.TriUnknown,
		UsageAvailable:           transport.TriUnknown,
		ModelsEndpoint:           transport.TriUnknown,
		ModelListed:              transport.TriUnknown,
		SystemRoleHonored:        transport.TriUnknown,
		EligibleRequiredReviewer: transport.TriUnknown,
		ContextBound:             contextBound,
	}
	m, err := evidence.NewProbeManifest(export, profile, model, "1.0", transport.Calibration{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CreateRun(data); err != nil {
		t.Fatal(err)
	}
}

func refereeFigureRoster(refereeModel string, participants ...config.Participant) *config.Roster {
	return &config.Roster{
		Participants:  participants,
		Endpoints:     []config.EndpointProfile{{Name: "ep", BaseURL: "http://test", RefereeModel: refereeModel}, {Name: "other", BaseURL: "http://other"}},
		DefaultPreset: "default",
		Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: participants[0].ID}},
		Pools:         map[string]config.Pool{},
	}
}

func buildRefereeFigures(t *testing.T, store *journal.Store, roster *config.Roster) Referee {
	t.Helper()
	built, err := Build(Input{
		Store: store, Roster: roster, RosterPath: "/r.toml", RosterFile: []byte("x"), EngineVersion: "1.0", StartedAt: time.Now(),
		AdapterVersion: func(p config.Participant) string { return "1.0" },
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	return built.Referees["ep"]
}

func intPtr(v int) *int           { return &v }
func floatPtr(v float64) *float64 { return &v }

// A referee whose record reports no context bound takes it from a same-model
// participant's roster entry, and the smaller of several figures is used.
func TestBuild_RefereeTakesFiguresFromSameModelParticipant(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	roster := refereeFigureRoster("ref",
		config.Participant{ID: "a", Endpoint: "ep", Model: "ref", ContextTokens: intPtr(8000), BytesPerToken: floatPtr(3.5)},
		config.Participant{ID: "b", Endpoint: "ep", Model: "ref", ContextTokens: intPtr(4000), BytesPerToken: floatPtr(4.0)},
		config.Participant{ID: "c", Endpoint: "ep", Model: "ref", ContextTokens: intPtr(2000)},
		config.Participant{ID: "d", Endpoint: "other", Model: "ref", ContextTokens: intPtr(10), BytesPerToken: floatPtr(1)},
	)
	createRefereeFigureRun(t, store, roster, "ep", "ref", nil)
	createRefereeFigureRun(t, store, roster, "ep", "m1", nil)
	ref := buildRefereeFigures(t, store, roster)
	if ref.ContextBound == nil || *ref.ContextBound != 2000 || ref.ContextSource != "roster" {
		t.Fatalf("context %v (%s), want the smallest roster figure 2000", ref.ContextBound, ref.ContextSource)
	}
	if ref.BytesPerToken == nil || *ref.BytesPerToken != 3.5 || ref.BytesPerTokenSource != "roster" {
		t.Fatalf("bytes per token %v (%s), want 3.5 from the roster", ref.BytesPerToken, ref.BytesPerTokenSource)
	}
}

func TestBuild_RefereeFiguresStayUnknownWithoutSameModelParticipant(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	roster := refereeFigureRoster("ref", config.Participant{ID: "a", Endpoint: "ep", Model: "m1", ContextTokens: intPtr(8000), BytesPerToken: floatPtr(3.5)})
	createRefereeFigureRun(t, store, roster, "ep", "ref", nil)
	createRefereeFigureRun(t, store, roster, "ep", "m1", nil)
	ref := buildRefereeFigures(t, store, roster)
	if ref.ContextBound != nil || ref.BytesPerToken != nil {
		t.Fatalf("referee %+v, want no figures", ref)
	}
}

// Each figure comes from its own source: a figure the record supplies is
// never replaced.
func TestBuild_RefereeKeepsRecordFigures(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	roster := refereeFigureRoster("ref", config.Participant{ID: "a", Endpoint: "ep", Model: "ref", ContextTokens: intPtr(8000), BytesPerToken: floatPtr(3.5)})
	createRefereeFigureRun(t, store, roster, "ep", "ref", intPtr(32000))
	ref := buildRefereeFigures(t, store, roster)
	if ref.ContextBound == nil || *ref.ContextBound != 32000 || ref.ContextSource != "probe" {
		t.Fatalf("context %v (%s), want the record's 32000", ref.ContextBound, ref.ContextSource)
	}
	if ref.BytesPerToken == nil || *ref.BytesPerToken != 3.5 || ref.BytesPerTokenSource != "roster" {
		t.Fatalf("bytes per token %v (%s), want 3.5 from the roster", ref.BytesPerToken, ref.BytesPerTokenSource)
	}
}

// A referee on a referee_endpoint takes the figure from that endpoint's
// participants, not the caller's.
func TestBuild_RefereeEndpointFiguresFromThatEndpoint(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	roster := refereeFigureRoster("ref",
		config.Participant{ID: "a", Endpoint: "ep", Model: "ref", ContextTokens: intPtr(100), BytesPerToken: floatPtr(1)},
		config.Participant{ID: "b", Endpoint: "other", Model: "ref", ContextTokens: intPtr(9000), BytesPerToken: floatPtr(3)},
	)
	roster.Endpoints[0].RefereeEndpoint = "other"
	createRefereeFigureRun(t, store, roster, "other", "ref", nil)
	createRefereeFigureRun(t, store, roster, "ep", "x", nil)
	ref := buildRefereeFigures(t, store, roster)
	if ref.ContextBound == nil || *ref.ContextBound != 9000 || ref.BytesPerToken == nil || *ref.BytesPerToken != 3 {
		t.Fatalf("referee %+v, want the figures of the participant on other", ref)
	}
}

// A roster that does not hit the fallback builds the same manifest bytes as
// before; the hash is fixed here.
func TestBuild_RefereeFallbackLeavesManifestUnchanged(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	hitRoster := refereeFigureRoster("ref", config.Participant{ID: "a", Endpoint: "ep", Model: "ref", ContextTokens: intPtr(8000)})
	missRoster := refereeFigureRoster("ref", config.Participant{ID: "a", Endpoint: "ep", Model: "m1"})
	createRefereeFigureRun(t, store, hitRoster, "ep", "ref", nil)
	createRefereeFigureRun(t, store, missRoster, "ep", "m1", nil)
	build := func(roster *config.Roster) Built {
		built, err := Build(Input{
			Store: store, Roster: roster, RosterPath: "/r.toml", RosterFile: []byte("x"), EngineVersion: "1.0", StartedAt: at,
			AdapterVersion: func(p config.Participant) string { return "1.0" },
		})
		if err != nil {
			t.Fatal(err)
		}
		return built
	}
	// The fallback changes no manifest byte: the roster figure it uses is
	// already in the roster section.
	with := build(hitRoster)
	if with.Referees["ep"].ContextBound == nil {
		t.Fatal("fallback not hit")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(with.JSON, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["referee_figures"]; ok {
		t.Fatal("manifest gained a key")
	}
	const want = "3c30a5368000a745bf3d93e75fa99576393cf5bbdb5ca2d91016ff24d6c1b9b1"
	got := build(missRoster).RosterHash
	if got != want {
		t.Fatalf("roster hash %s, want %s", got, want)
	}
	sum := sha256.Sum256(build(missRoster).JSON)
	// The pinned manifest hash includes referee_earlier_inputs_max_bytes (v5
	// addendum 2, section 5), which a roster with a referee now records.
	const wantManifest = "7bedd186ac09bb7ea7c39c5b6b7efff11876dc9760b966d3c64b5b4200c0bc43"
	if hex.EncodeToString(sum[:]) != wantManifest {
		t.Fatalf("manifest hash %x, want %s", sum, wantManifest)
	}
}

// The manifest records the effective earlier_inputs_max_bytes once; a roster
// with no referee records nothing.
func TestBuild_RefereeEarlierInputsMaxBytes(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)

	build := func(refereeModel string, bytes *int) Built {
		roster := &config.Roster{
			Participants:  []config.Participant{{ID: "p1", Endpoint: "e", Model: "m1"}},
			Endpoints:     []config.EndpointProfile{{Name: "e", BaseURL: "http://e", RefereeModel: refereeModel}},
			DefaultPreset: "default",
			Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
			Pools:         map[string]config.Pool{},
		}
		if bytes != nil {
			roster.Tools = &config.ToolsConfig{Referee: &config.RefereeConfig{EarlierInputsMaxBytes: bytes}}
		}
		built, err := Build(Input{
			Store: store, Roster: roster, RosterPath: "/r.toml", RosterFile: []byte("x"), EngineVersion: "1.0", StartedAt: time.Unix(0, 0),
			AdapterVersion: func(p config.Participant) string { return "1.0" },
		})
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		return built
	}
	value := func(b Built) (int, bool) {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b.JSON, &m); err != nil {
			t.Fatal(err)
		}
		raw, ok := m["referee_earlier_inputs_max_bytes"]
		var n int
		if ok {
			if err := json.Unmarshal(raw, &n); err != nil {
				t.Fatal(err)
			}
		}
		return n, ok
	}

	four := 4096
	def := build("ref", nil)
	small := build("ref", &four)
	if n, ok := value(def); !ok || n != 8192 {
		t.Errorf("default = %d, %v; want 8192 recorded", n, ok)
	}
	if n, ok := value(small); !ok || n != 4096 {
		t.Errorf("4096 = %d, %v; want 4096 recorded", n, ok)
	}
	if string(def.JSON) == string(small.JSON) {
		t.Error("manifests of 8192 and 4096 are equal")
	}
	if _, ok := value(build("", &four)); ok {
		t.Error("a roster with no referee records earlier_inputs_max_bytes")
	}
}

func TestBuild_RetryMaxAffectsRosterHash(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	store := journal.NewStore(db)
	createTestProbeRun(t, store, "ep1", "m1", 0)
	now := time.Now().Truncate(time.Second)

	build := func(max int) Built {
		roster := &config.Roster{
			Participants:  []config.Participant{{ID: "p1", Endpoint: "ep1", Model: "m1"}},
			Endpoints:     []config.EndpointProfile{{Name: "ep1", BaseURL: "http://test"}},
			DefaultPreset: "default",
			Presets:       map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}},
			Pools:         map[string]config.Pool{},
		}
		roster.ApplyDefaults()
		roster.Retry.Max = &max
		b, err := Build(Input{
			Store: store, Roster: roster, RosterPath: "/path/to/roster.toml", RosterFile: []byte("content"),
			EngineVersion: "1.0", StartedAt: now, AdapterVersion: func(p config.Participant) string { return "1.0" },
		})
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		return b
	}
	a, again, other := build(3), build(3), build(4)
	if a.RosterHash != again.RosterHash {
		t.Error("the same roster built twice gave different hashes")
	}
	if a.RosterHash == other.RosterHash {
		t.Error("rosters differing only in retry.max gave the same hash")
	}
}
