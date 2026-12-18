package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
)

// Tests of v26 delta section 2 and section 7, "Start log and run manifest".

func optOutPtr(b bool) *config.ExecConfig { return &config.ExecConfig{ConversationOptOut: b} }

func buildOptOutManifest(t *testing.T, ex *config.ExecConfig) (json.RawMessage, map[string]json.RawMessage) {
	t.Helper()
	db, cleanup := openTestDB(t)
	defer cleanup()
	roster := execTestRoster(ex)
	built, err := Build(Input{
		Store:          journal.NewStore(db),
		Roster:         roster,
		RosterPath:     "/path/to/roster.toml",
		RosterFile:     []byte("content"),
		EngineVersion:  "1.0",
		StartedAt:      time.Unix(1700000000, 0),
		AdapterVersion: func(config.Participant) string { return "1.0" },
		Sandbox:        NewSandbox(roster, nil),
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(built.JSON, &top); err != nil {
		t.Fatal(err)
	}
	return built.JSON, top
}

func TestManifestConversationOptOut(t *testing.T) {
	notice, _ := json.Marshal(ConversationOptOutNotice)
	tests := []struct {
		name       string
		ex         *config.ExecConfig
		wantMember bool
		wantNotice bool
	}{
		{"true under required", &config.ExecConfig{ConversationOptOut: true}, true, true},
		{"true under none", &config.ExecConfig{Sandbox: config.ExecSandboxNone, ConversationOptOut: true}, true, false},
		{"false under required", optOutPtr(false), false, false},
		{"absent under none", &config.ExecConfig{Sandbox: config.ExecSandboxNone}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, top := buildOptOutManifest(t, tt.ex)
			v, ok := top["conversation_opt_out"]
			if ok != tt.wantMember || (ok && string(v) != "true") {
				t.Errorf("conversation_opt_out = %s, present %v; want present %v", v, ok, tt.wantMember)
			}
			n, ok := top["conversation_opt_out_notice"]
			if ok != tt.wantNotice || (ok && !bytes.Equal(n, notice)) {
				t.Errorf("conversation_opt_out_notice = %s, present %v; want present %v", n, ok, tt.wantNotice)
			}
			var sb map[string]json.RawMessage
			if err := json.Unmarshal(top["exec_sandbox"], &sb); err != nil {
				t.Fatal(err)
			}
			if _, ok := sb["conversation_opt_out"]; ok {
				t.Error("conversation_opt_out is a member of exec_sandbox")
			}
		})
	}
}

func TestManifestConversationOptOutWithoutExecGrant(t *testing.T) {
	db, cleanup := openTestDB(t)
	defer cleanup()
	roster := execTestRoster(optOutPtr(true))
	roster.Presets = map[string]config.Preset{"default": {Mode: "solo", Author: "p1"}}
	built, err := Build(Input{
		Store: journal.NewStore(db), Roster: roster, RosterPath: "/r.toml", RosterFile: []byte("c"),
		EngineVersion: "1.0", StartedAt: time.Now(),
		AdapterVersion: func(config.Participant) string { return "1.0" },
		Sandbox:        NewSandbox(roster, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(built.JSON, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["exec_sandbox"]; ok {
		t.Fatal("exec_sandbox present with no exec grant")
	}
	if string(top["conversation_opt_out"]) != "true" {
		t.Errorf("conversation_opt_out = %s", top["conversation_opt_out"])
	}
}

// Hashes of the manifests this roster built before the key existed, taken
// from the code at the parent commit. The fixed tables name their read-only
// paths, so their bytes are the same on every platform; the nil table takes
// the platform's default paths, so its hash is pinned per platform.
const (
	preChangeRequiredManifestSHA      = "d7c7073959f392f6c0fc4ff74e57c8ca550494152cbca299656fd05b7e36fdc9"
	preChangeNoneManifestSHA          = "76ee779a6b10a41b8b1f76dce6390209635a058056e952c0d83c7fce9ed1214f"
	preChangeNilExecManifestSHA       = "361742c10d5c26eb0aee74544969c482eb84dfed65868fd6d0006b530c70dd1f"
	preChangeNilExecDarwinManifestSHA = "ee9ec0a17ef0a96c9d347f1941221dc9b0fd5edc1086b1c203d8c1c45418eb8d"
)

// goldenReadOnlyPaths fixes the read-only paths of the before/after fixture.
var goldenReadOnlyPaths = []string{"/usr", "/lib", "/etc/ssl"}

// With the key absent or false the manifest's bytes are those the code built
// before the key existed.
func TestManifestBytesUnchangedWithoutOptOut(t *testing.T) {
	nilWant := preChangeNilExecManifestSHA
	if runtime.GOOS == "darwin" {
		nilWant = preChangeNilExecDarwinManifestSHA
	}
	for name, tt := range map[string]struct {
		ex   *config.ExecConfig
		want string
	}{
		"absent":         {&config.ExecConfig{ReadOnlyPaths: goldenReadOnlyPaths}, preChangeRequiredManifestSHA},
		"false":          {&config.ExecConfig{ReadOnlyPaths: goldenReadOnlyPaths, ConversationOptOut: false}, preChangeRequiredManifestSHA},
		"none, absent":   {&config.ExecConfig{Sandbox: config.ExecSandboxNone, ReadOnlyPaths: goldenReadOnlyPaths}, preChangeNoneManifestSHA},
		"none, false":    {&config.ExecConfig{Sandbox: config.ExecSandboxNone, ReadOnlyPaths: goldenReadOnlyPaths, ConversationOptOut: false}, preChangeNoneManifestSHA},
		"nil exec table": {nil, nilWant},
	} {
		got, _ := buildOptOutManifest(t, tt.ex)
		if sum := fmt.Sprintf("%x", sha256.Sum256(got)); sum != tt.want {
			t.Errorf("%s: manifest sha256 %s, want %s", name, sum, tt.want)
		}
	}
}

// Under none with the key true the manifest carries v7's notice as today.
func TestManifestNoneWithOptOutKeepsV7Notice(t *testing.T) {
	_, top := buildOptOutManifest(t, &config.ExecConfig{Sandbox: config.ExecSandboxNone, ConversationOptOut: true})
	var sb map[string]json.RawMessage
	if err := json.Unmarshal(top["exec_sandbox"], &sb); err != nil {
		t.Fatal(err)
	}
	var notice string
	if err := json.Unmarshal(sb["notice"], &notice); err != nil {
		t.Fatal(err)
	}
	if notice != SandboxNoneNotice {
		t.Errorf("exec_sandbox.notice = %q, want %q", notice, SandboxNoneNotice)
	}
}
