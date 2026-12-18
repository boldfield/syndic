package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// execNoneRosterTOML grants exec in a review preset under sandbox = "none";
// exec in a solo preset is refused under it.
func execNoneRosterTOML() string {
	r := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
	return r + `
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]

[tools.exec]
sandbox = "none"
`
}

// lineSignal is a start's standard output: it closes seen when what has been
// written contains marker.
type lineSignal struct {
	threadSafeBuffer
	marker string
	seen   chan struct{}
	once   sync.Once
}

func (w *lineSignal) Write(p []byte) (int, error) {
	n, err := w.threadSafeBuffer.Write(p)
	if strings.Contains(w.String(), w.marker) {
		w.once.Do(func() { close(w.seen) })
	}
	return n, err
}

// startStderr starts syndicd on roster with the fake adapter and the fake
// sandbox backend, waits for the startup line on standard output, which
// comes after the start log, stops it and returns the log.
func startStderr(t *testing.T, roster string) string {
	t.Helper()
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.WriteFile(rosterPath, []byte(roster), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	seedProbeRecords(t, journal.NewStore(db), loaded)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	useBackend(t, sandbox.Caps(sandbox.F, sandbox.N1, sandbox.N2, sandbox.P, sandbox.D), "", nil)
	adapterHook = func(transport.Adapter) transport.Adapter {
		return fake.New(nil, fake.Options{DefaultReportedModel: enginetest.DefaultReportedModel})
	}
	t.Cleanup(func() { adapterHook = nil })

	sigChan := make(chan os.Signal, 2)
	stdout := &lineSignal{marker: rosterPath, seen: make(chan struct{})}
	var stderr threadSafeBuffer
	done := make(chan int, 1)
	go func() {
		done <- run([]string{
			"--roster", rosterPath,
			"--journal", journalPath,
			"--secrets-dir", filepath.Join(dir, "secrets"),
		}, stdout, &stderr, sigChan)
	}()
	select {
	case <-stdout.seen:
	case code := <-done:
		t.Fatalf("exit code %d before the startup line; stderr: %s", code, stderr.String())
	case <-time.After(10 * time.Second):
		t.Fatalf("no startup line; stderr: %s", stderr.String())
	}
	sigChan <- os.Interrupt
	if code := <-done; code != 0 {
		t.Fatalf("exit code %d; stderr: %s", code, stderr.String())
	}
	return stderr.String()
}

func TestStartLogCarriesSandboxNoneLine(t *testing.T) {
	const line = "exec: sandbox none; filesystem and network confinement are unenforced"
	if got := startStderr(t, execNoneRosterTOML()); !strings.Contains(got, line+"\n") {
		t.Fatalf("start log lacks %q: %q", line, got)
	}
}

func TestStartLogOmitsSandboxNoneLineUnderRequired(t *testing.T) {
	const line = "exec: sandbox none"
	if got := startStderr(t, enginetest.RosterTOML); strings.Contains(got, line) {
		t.Fatalf("start log carries %q without sandbox = \"none\": %q", line, got)
	}
}

// fileWebRosterTOML gives one preset both read and web, which the roster
// allows by default.
func fileWebRosterTOML() string {
	r := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
	return r + `
[presets.webfile]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read", "web"]
`
}

func TestStartLogStatesFileWebExposure(t *testing.T) {
	const line = "web with file content: author can send file content to the web"
	if got := startStderr(t, fileWebRosterTOML()); !strings.Contains(got, line+"\n") {
		t.Fatalf("start log lacks %q: %q", line, got)
	}
}

func TestStartLogOmitsFileWebLineWithoutTheCombination(t *testing.T) {
	const line = "web with file content"
	if got := startStderr(t, enginetest.RosterTOML); strings.Contains(got, line) {
		t.Fatalf("start log carries %q without the combination: %q", line, got)
	}
}

const conversationOptOutLine = "exec: conversations may opt out of the sandbox; a conversation that has runs unconfined"

// optOutRosterTOML is the base roster with an exec grant and a [tools.exec] table: the
// referee model is seeded with the participants, so start probes nothing.
func optOutRosterTOML(sandbox, optOut string) string {
	r := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1) + `
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]
` + "\n[tools.exec]\nsandbox = \"" + sandbox + "\"\n"
	if optOut != "" {
		r += "conversation_opt_out = " + optOut + "\n"
	}
	return r
}

func TestStartLogConversationOptOutLine(t *testing.T) {
	if got := startStderr(t, optOutRosterTOML("required", "true")); !strings.Contains(got, conversationOptOutLine+"\n") {
		t.Fatalf("start log lacks %q: %q", conversationOptOutLine, got)
	}
	for name, roster := range map[string]string{
		"key false":  optOutRosterTOML("required", "false"),
		"key absent": enginetest.RosterTOML,
		"none":       optOutRosterTOML("none", "true"),
	} {
		if got := startStderr(t, roster); strings.Contains(got, conversationOptOutLine) {
			t.Errorf("%s: start log carries the opt-out line: %q", name, got)
		}
	}
}

func TestStartLogNoneKeepsV7LineWithOptOut(t *testing.T) {
	const line = "exec: sandbox none; filesystem and network confinement are unenforced"
	if got := startStderr(t, optOutRosterTOML("none", "true")); !strings.Contains(got, line+"\n") {
		t.Fatalf("start log lacks %q: %q", line, got)
	}
}
