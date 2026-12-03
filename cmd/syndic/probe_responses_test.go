package main

import (
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
)

// TestProbeResponsesEndpointUsesResolvedEffort probes a responses_v1 endpoint
// for a model a participant names at `low`, for the endpoint's referee model,
// which no participant names, at the endpoint's referee effort, and for one
// the roster names no participant and no referee for, which is probed at
// `high`.
func TestProbeResponsesEndpointUsesResolvedEffort(t *testing.T) {
	for _, tc := range []struct {
		name, model, wantEffort string
	}{
		{"named model uses the roster's effort", "named-model", "low"},
		{"referee-only model uses the referee effort", "referee-model", "minimal"},
		{"unnamed model uses high", "unnamed-model", "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			rawDir := filepath.Join(tmpDir, "raw")
			exportDir := filepath.Join(tmpDir, "export")
			secretsDir := filepath.Join(tmpDir, "secrets")
			rosterPath := filepath.Join(tmpDir, "roster.toml")
			journalPath := filepath.Join(tmpDir, "journal.sqlite")
			if err := os.MkdirAll(filepath.Join(tmpDir, "runtime"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(secretsDir, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", tmpDir)
			t.Setenv("XDG_DATA_HOME", filepath.Join(tmpDir, "data"))
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))
			t.Setenv("XDG_RUNTIME_DIR", filepath.Join(tmpDir, "runtime"))

			var mu sync.Mutex
			var efforts []string
			var chatRequests int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/models"):
					_, _ = io.WriteString(w, `{"data":[{"id":"named-model"},{"id":"referee-model"},{"id":"unnamed-model"}]}`)
				case strings.HasSuffix(r.URL.Path, "/responses"):
					raw, _ := io.ReadAll(r.Body)
					var req map[string]any
					_ = json.Unmarshal(raw, &req)
					reasoning, _ := req["reasoning"].(map[string]any)
					effort, _ := reasoning["effort"].(string)
					mu.Lock()
					efforts = append(efforts, effort)
					mu.Unlock()
					tokens := 5
					if items, _ := req["input"].([]any); len(items) > 0 {
						last, _ := items[len(items)-1].(map[string]any)
						if content, _ := last["content"].(string); len(content) > 100 {
							tokens += len(content) / 4
						}
					}
					body, _ := json.Marshal(map[string]any{
						"model":  tc.model,
						"status": "completed",
						"output": []any{map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "PING"}}}},
						"usage":  map[string]any{"input_tokens": tokens, "output_tokens": 3},
					})
					_, _ = w.Write(body)
				default:
					mu.Lock()
					chatRequests++
					mu.Unlock()
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			roster := fmt.Sprintf(`
default_preset = "test-preset"

[[participants]]
id = "author"
model = "named-model"
route = "api"
endpoint = "test-endpoint"
eligible_roles = ["author"]
pool = "default"
reasoning_effort = "low"

[[participants]]
id = "reviewer"
model = "named-model"
route = "api"
endpoint = "test-endpoint"
eligible_roles = ["reviewer"]
pool = "default"
reasoning_effort = "low"

[[endpoints]]
name = "test-endpoint"
base_url = %q
dialect = "responses_v1"
models = ["named-model", "referee-model", "unnamed-model"]
referee_model = "referee-model"
referee_reasoning_effort = "minimal"
declared_location = "local"
declared_execution = "remote"
declared_billing = "none"
network_dependency = "none"
tokens_per_byte_max = 1.0

[presets.test-preset]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
`, server.URL)
			if err := os.WriteFile(rosterPath, []byte(roster), 0o600); err != nil {
				t.Fatal(err)
			}

			oldStdout, oldStderr := os.Stdout, os.Stderr
			r, w, _ := os.Pipe()
			os.Stdout, os.Stderr = w, w
			exitCode := cmdProbe(flag.NewFlagSet("probe", flag.ContinueOnError), []string{
				"--roster", rosterPath,
				"--endpoint", "test-endpoint",
				"--model", tc.model,
				"--raw-dir", rawDir,
				"--export-dir", exportDir,
				"--journal", journalPath,
				"--secrets-dir", secretsDir,
			})
			_ = w.Close()
			os.Stdout, os.Stderr = oldStdout, oldStderr
			output, _ := io.ReadAll(r)
			if exitCode != 0 {
				t.Fatalf("exit code %d\n%s", exitCode, output)
			}

			mu.Lock()
			defer mu.Unlock()
			if len(efforts) == 0 {
				t.Fatal("the probe sent no /responses request")
			}
			for i, e := range efforts {
				if e != tc.wantEffort {
					t.Errorf("request %d carried effort %q, want %q", i, e, tc.wantEffort)
				}
			}
			if chatRequests != 0 {
				t.Errorf("%d requests went to another path than /models and /responses", chatRequests)
			}

			rawFiles, err := os.ReadDir(rawDir)
			if err != nil || len(rawFiles) != 1 {
				t.Fatalf("raw dir: %v, %d files", err, len(rawFiles))
			}
			rawData, err := os.ReadFile(filepath.Join(rawDir, rawFiles[0].Name()))
			if err != nil {
				t.Fatal(err)
			}
			var record transport.CapabilityRecord
			if err := json.Unmarshal(rawData, &record); err != nil {
				t.Fatal(err)
			}
			if record.AdapterVersion != "openai-responses-v1" {
				t.Errorf("record adapter version %q", record.AdapterVersion)
			}

			loaded, err := config.Load(rosterPath)
			if err != nil {
				t.Fatal(err)
			}
			profile := loaded.Endpoints[0]
			wantFingerprint, err := evidence.ConfigFingerprint(profile, tc.model, "openai-responses-v1")
			if err != nil {
				t.Fatal(err)
			}
			// The same profile with the effort stated outright must give the
			// same fingerprint: the record was taken at that effort.
			profile.ResolvedReasoningEfforts = map[string]string{tc.model: tc.wantEffort}
			atEffort, err := evidence.ConfigFingerprint(profile, tc.model, "openai-responses-v1")
			if err != nil {
				t.Fatal(err)
			}
			if wantFingerprint != atEffort {
				t.Fatalf("roster resolves %q to another effort than %q", tc.model, tc.wantEffort)
			}
			db, err := journal.Open(journalPath)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			var runManifest sql.NullString
			if err := db.Conn().QueryRow("SELECT manifest FROM runs").Scan(&runManifest); err != nil {
				t.Fatal(err)
			}
			var manifest evidence.ProbeManifest
			if err := json.Unmarshal([]byte(runManifest.String), &manifest); err != nil {
				t.Fatal(err)
			}
			if manifest.ConfigFingerprint != wantFingerprint {
				t.Errorf("manifest fingerprint %q, want the one at effort %q (%q)", manifest.ConfigFingerprint, tc.wantEffort, wantFingerprint)
			}
		})
	}
}
