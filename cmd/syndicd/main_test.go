package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/openai"
)

// threadSafeBuffer wraps a bytes.Buffer with a mutex for thread-safe access
type threadSafeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *threadSafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *threadSafeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestVersion(t *testing.T) {
	var stdout, stderr threadSafeBuffer
	sigChan := make(chan os.Signal)
	defer close(sigChan)

	exitCode := run([]string{"--version"}, &stdout, &stderr, sigChan)

	if exitCode != 0 {
		t.Fatalf("want exit code 0, got %d", exitCode)
	}

	output := stdout.String()
	if !strings.Contains(output, "syndicd version") {
		t.Fatalf("want 'syndicd version', got %q", output)
	}
}

func TestNormalStart(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(rosterPath, []byte(enginetest.RosterTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.Close()
	}()

	store := journal.NewStore(db)

	// Seed probe records
	seedProbeRecords(t, store, roster)

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Start syndicd in a goroutine
	sigChan := make(chan os.Signal, 2)
	var stdout, stderr threadSafeBuffer
	done := make(chan int, 1)

	go func() {
		done <- run(
			[]string{
				"--roster", rosterPath,
				"--journal", journalPath,
				"--secrets-dir", filepath.Join(dir, "secrets"),
			},
			&stdout,
			&stderr,
			sigChan,
		)
	}()

	// Wait for the daemon to print its socket path; a loaded host can take
	// well over a second to start it.
	var socketPath, runID string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		parts := strings.Fields(stdout.String())
		if len(parts) >= 3 {
			socketPath = parts[0]
			runID = parts[1]
			break
		}
	}

	if socketPath == "" {
		t.Fatalf("want socket path, got empty")
	}

	if !strings.Contains(socketPath, "engine.sock") {
		t.Fatalf("want socket path to contain 'engine.sock', got %q", socketPath)
	}

	if runID == "" {
		t.Fatal("want non-empty run ID")
	}

	// Connect with client and verify status
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	c, err := client.Dial(ctx, socketPath, "test", "1.0")
	if err != nil {
		sigChan <- os.Interrupt
		exitCode := <-done
		t.Fatalf("dial socket: %v (exit code %d)", err, exitCode)
	}
	defer func() {
		_ = c.Close()
	}()

	status, err := c.Status(ctx)
	if err != nil {
		sigChan <- os.Interrupt
		exitCode := <-done
		t.Fatalf("get status: %v (exit code %d)", err, exitCode)
	}

	// Verify that participants are listed
	if len(status.Participants) == 0 {
		t.Fatal("want non-empty participants list")
	}

	// Close the client and send signal to stop
	_ = c.Close()
	sigChan <- os.Interrupt
	exitCode := <-done

	if exitCode != 0 {
		t.Fatalf("want exit code 0, got %d; stderr: %s", exitCode, stderr.String())
	}
}

func TestSecondRun(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(rosterPath, []byte(enginetest.RosterTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.Close()
	}()

	store := journal.NewStore(db)

	// Seed probe records
	seedProbeRecords(t, store, roster)

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.Setenv("XDG_RUNTIME_DIR", runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_DATA_HOME", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		t.Fatal(err)
	}

	// Start first instance
	sigChan1 := make(chan os.Signal, 2)
	var stdout1, stderr1 bytes.Buffer

	firstDone := make(chan int, 1)
	go func() {
		exitCode := run(
			[]string{
				"--roster", rosterPath,
				"--journal", journalPath,
				"--secrets-dir", filepath.Join(dir, "secrets"),
			},
			&stdout1,
			&stderr1,
			sigChan1,
		)
		firstDone <- exitCode
	}()

	// Give the first instance time to start
	time.Sleep(500 * time.Millisecond)

	// Try to start a second instance
	sigChan2 := make(chan os.Signal)
	var stdout2, stderr2 bytes.Buffer

	exitCode := run(
		[]string{
			"--roster", rosterPath,
			"--journal", journalPath,
			"--secrets-dir", filepath.Join(dir, "secrets"),
		},
		&stdout2,
		&stderr2,
		sigChan2,
	)

	if exitCode != 3 {
		t.Fatalf("want exit code 3, got %d", exitCode)
	}

	// Check that stderr mentions PID
	if !strings.Contains(stderr2.String(), "PID") {
		t.Fatalf("want stderr to mention PID, got %q", stderr2.String())
	}

	// Stop the first instance
	sigChan1 <- os.Interrupt
	firstExitCode := <-firstDone

	if firstExitCode != 0 {
		t.Fatalf("first instance: want exit code 0, got %d; stderr: %s", firstExitCode, stderr1.String())
	}
}

func TestBadRoster(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}

	// Write an invalid roster (bad default_preset)
	badRoster := strings.Replace(
		enginetest.RosterTOML,
		`default_preset = "review"`,
		`default_preset = "nope"`,
		1,
	)

	if err := os.WriteFile(rosterPath, []byte(badRoster), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Setenv("XDG_RUNTIME_DIR", runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_DATA_HOME", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		t.Fatal(err)
	}

	sigChan := make(chan os.Signal)
	defer close(sigChan)

	var stdout, stderr threadSafeBuffer

	exitCode := run(
		[]string{
			"--roster", rosterPath,
			"--journal", journalPath,
			"--secrets-dir", filepath.Join(dir, "secrets"),
		},
		&stdout,
		&stderr,
		sigChan,
	)

	if exitCode != 2 {
		t.Fatalf("want exit code 2, got %d", exitCode)
	}

	// Check that validation errors were printed
	if stderr.String() == "" {
		t.Fatal("want stderr with validation errors")
	}

	// Check that lock can be acquired
	paths, err := lockfile.Resolve(func(key string) string {
		switch key {
		case "XDG_RUNTIME_DIR":
			return runtimeDir
		default:
			return ""
		}
	}, os.Getenv("HOME"))
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}

	lock, err := lockfile.Acquire(paths.Lock, time.Now())
	if err != nil {
		t.Fatalf("want lock to be free after bad roster, but could not acquire: %v", err)
	}
	_ = lock.Release()

	// Check that no engine run was written
	db, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.Close()
	}()

	var runs int
	if err := db.Conn().QueryRow(`SELECT COUNT(*) FROM runs WHERE kind = 'engine'`).Scan(&runs); err != nil {
		t.Fatal(err)
	}

	if runs != 0 {
		t.Fatalf("want 0 engine runs, got %d", runs)
	}
}

func TestCliParticipantFails(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}

	// Create a roster with a CLI participant that has a binary field
	cliRoster := strings.Replace(
		enginetest.RosterTOML,
		`route = "api"`,
		`route = "cli"
binary = "/usr/bin/cli"`,
		1,
	)
	// Also remove the endpoint reference since CLI participants don't have endpoints
	cliRoster = strings.Replace(
		cliRoster,
		`endpoint       = "openai"`,
		``,
		1,
	)

	if err := os.WriteFile(rosterPath, []byte(cliRoster), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Setenv("XDG_RUNTIME_DIR", runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_DATA_HOME", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		t.Fatal(err)
	}

	sigChan := make(chan os.Signal)
	defer close(sigChan)

	var stdout, stderr threadSafeBuffer

	exitCode := run(
		[]string{
			"--roster", rosterPath,
			"--journal", journalPath,
			"--secrets-dir", filepath.Join(dir, "secrets"),
		},
		&stdout,
		&stderr,
		sigChan,
	)

	// v12 section 2, step 5: a route this build does not serve is a refusal
	// of the roster, so the start ends with the roster-refusal status.
	if exitCode != 2 {
		t.Fatalf("want exit code 2, got %d; stderr: %s", exitCode, stderr.String())
	}

	stderrOutput := stderr.String()
	if !strings.Contains(stderrOutput, "unsupported route") {
		t.Fatalf("want stderr to mention unsupported route, got %q", stderrOutput)
	}
}

func TestSignalWithNoTurn(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(rosterPath, []byte(enginetest.RosterTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.Close()
	}()

	store := journal.NewStore(db)
	seedProbeRecords(t, store, roster)

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.Setenv("XDG_RUNTIME_DIR", runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_DATA_HOME", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		t.Fatal(err)
	}

	sigChan := make(chan os.Signal, 2)
	var stdout, stderr threadSafeBuffer
	done := make(chan int, 1)

	go func() {
		done <- run(
			[]string{
				"--roster", rosterPath,
				"--journal", journalPath,
				"--secrets-dir", filepath.Join(dir, "secrets"),
			},
			&stdout,
			&stderr,
			sigChan,
		)
	}()

	// Give the daemon time to start
	time.Sleep(500 * time.Millisecond)

	// Get the socket path from stdout (with retry to handle race)
	var socketPath string
	for i := 0; i < 10; i++ {
		output := stdout.String()
		parts := strings.Fields(output)
		if len(parts) >= 1 {
			socketPath = parts[0]
			break
		}
		if i < 9 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if socketPath == "" {
		t.Fatalf("want socket path, got empty")
	}

	// Verify socket accepts connections before signal
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	c, err := client.Dial(ctx, socketPath, "test", "1.0")
	cancel()
	if err != nil {
		sigChan <- os.Interrupt
		<-done
		t.Fatalf("dial socket before signal: %v", err)
	}
	_ = c.Close()

	// Send signal with no turn in progress
	sigChan <- os.Interrupt
	exitCode := <-done

	if exitCode != 0 {
		t.Fatalf("want exit code 0, got %d", exitCode)
	}

	// Verify socket no longer accepts connections
	ctx, cancel = context.WithTimeout(context.Background(), 1*time.Second)
	_, err = client.Dial(ctx, socketPath, "test", "1.0")
	cancel()
	if err == nil {
		t.Fatal("want socket to be closed after signal, but dial succeeded")
	}

	// Verify lock is free
	paths, err := lockfile.Resolve(func(key string) string {
		switch key {
		case "XDG_RUNTIME_DIR":
			return runtimeDir
		default:
			return ""
		}
	}, os.Getenv("HOME"))
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}

	lock, err := lockfile.Acquire(paths.Lock, time.Now())
	if err != nil {
		t.Fatalf("want lock to be free, but could not acquire: %v", err)
	}
	_ = lock.Release()
}

func TestStaleSocket(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(rosterPath, []byte(enginetest.RosterTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.Close()
	}()

	store := journal.NewStore(db)
	seedProbeRecords(t, store, roster)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Create a stale socket file
	syndirPath := filepath.Join(runtimeDir, "syndic")
	if err := os.MkdirAll(syndirPath, 0700); err != nil {
		t.Fatal(err)
	}
	staleSocket := filepath.Join(syndirPath, "engine.sock")
	if err := os.WriteFile(staleSocket, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Setenv("XDG_RUNTIME_DIR", runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_DATA_HOME", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		t.Fatal(err)
	}

	sigChan := make(chan os.Signal, 2)
	var stdout, stderr threadSafeBuffer

	done := make(chan int, 1)
	go func() {
		exitCode := run(
			[]string{
				"--roster", rosterPath,
				"--journal", journalPath,
				"--secrets-dir", filepath.Join(dir, "secrets"),
			},
			&stdout,
			&stderr,
			sigChan,
		)
		done <- exitCode
	}()

	// Give the daemon time to start and create the socket
	time.Sleep(500 * time.Millisecond)

	// Stop the daemon
	sigChan <- os.Interrupt

	exitCode := <-done

	if exitCode != 0 {
		t.Fatalf("want exit code 0, got %d; stderr: %s", exitCode, stderr.String())
	}

	// Just verify the stale socket was handled without error
	// The socket will be recreated during start
}

func TestLogExternalSpendingControl(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}

	// Set up isolated environment for the daemon
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)

	// Create roster with external spending control on a metered endpoint
	rosterWithExternal := strings.Replace(
		enginetest.RosterTOML,
		`declared_billing = "none"`,
		`declared_billing = "metered"
spending_control = "external"`,
		1,
	)

	if err := os.WriteFile(rosterPath, []byte(rosterWithExternal), 0o600); err != nil {
		t.Fatal(err)
	}

	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.Close()
	}()

	store := journal.NewStore(db)
	seedProbeRecords(t, store, roster)

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Start syndicd in a goroutine
	sigChan := make(chan os.Signal, 2)
	var stdout, stderr threadSafeBuffer
	done := make(chan int, 1)

	go func() {
		done <- run(
			[]string{
				"--roster", rosterPath,
				"--journal", journalPath,
				"--secrets-dir", filepath.Join(dir, "secrets"),
			},
			&stdout,
			&stderr,
			sigChan,
		)
	}()

	// Poll for the log message indicating daemon is ready and has logged external spending control
	var stderrOutput string
	var hasMeteredExternal bool
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stderrOutput = stderr.String()
		hasMeteredExternal = strings.Contains(stderrOutput, "external spending control:") &&
			strings.Contains(stderrOutput, "(metered)")
		if hasMeteredExternal {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Stop the daemon
	sigChan <- os.Interrupt
	exitCode := <-done

	if exitCode != 0 {
		t.Fatalf("want exit code 0, got %d; stderr: %s", exitCode, stderr.String())
	}

	if !hasMeteredExternal {
		t.Fatalf("want stderr to contain 'external spending control: ... (metered)', got: %q", stderrOutput)
	}
}

func TestLogExternalSpendingControlSharedEndpoint(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	journalPath := filepath.Join(dir, "journal.db")
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)

	// Create roster with multiple participants on same metered endpoint with external spending control
	rosterWithExternal := strings.Replace(
		enginetest.RosterTOML,
		`declared_billing = "none"`,
		`declared_billing = "metered"
spending_control = "external"`,
		1,
	)

	if err := os.WriteFile(rosterPath, []byte(rosterWithExternal), 0o600); err != nil {
		t.Fatal(err)
	}

	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatal(err)
	}

	db, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.Close()
	}()

	store := journal.NewStore(db)
	seedProbeRecords(t, store, roster)

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	sigChan := make(chan os.Signal, 2)
	var stdout, stderr threadSafeBuffer
	done := make(chan int, 1)

	go func() {
		done <- run(
			[]string{
				"--roster", rosterPath,
				"--journal", journalPath,
				"--secrets-dir", filepath.Join(dir, "secrets"),
			},
			&stdout,
			&stderr,
			sigChan,
		)
	}()

	// Poll for the log message indicating daemon is ready
	var stderrOutput string
	var foundLog bool
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		stderrOutput = stderr.String()
		foundLog = strings.Contains(stderrOutput, "external spending control:")
		if foundLog {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	sigChan <- os.Interrupt
	exitCode := <-done

	if exitCode != 0 {
		t.Fatalf("want exit code 0, got %d; stderr: %s", exitCode, stderr.String())
	}

	if !foundLog {
		t.Fatalf("want stderr to contain 'external spending control:', got: %q", stderrOutput)
	}

	// Count occurrences of the log message per endpoint to ensure deduplication
	for _, endpoint := range roster.Endpoints {
		if endpoint.DeclaredBilling == "metered" {
			searchStr := fmt.Sprintf("external spending control: %s (metered)", endpoint.Name)
			count := strings.Count(stderrOutput, searchStr)
			if count != 1 {
				t.Fatalf("want exactly 1 log entry for endpoint %s, got %d (stderr: %q)", endpoint.Name, count, stderrOutput)
			}
		}
	}
}

// adjust, when given, changes each record before it is journaled.
func seedProbeRecords(t *testing.T, store *journal.Store, roster *config.Roster, adjust ...func(*evidence.Export)) {
	t.Helper()
	seeded := map[[2]string]bool{}
	for _, p := range roster.Participants {
		if p.Route != "api" {
			continue
		}

		key := [2]string{p.Endpoint, p.Model}
		if seeded[key] {
			continue
		}
		seeded[key] = true

		var profile config.EndpointProfile
		for _, ep := range roster.Endpoints {
			if ep.Name == p.Endpoint {
				profile = ep
				break
			}
		}
		seedProbeRecord(t, store, profile, p.Model, openai.AdapterVersion, adjust...)
	}
	// A referee model is probed at start like a participant model.
	for _, ep := range roster.Endpoints {
		if ep.RefereeModel == "" {
			continue
		}
		run := ep.RefereeExecutionEndpoint()
		key := [2]string{run, ep.RefereeModel}
		if seeded[key] {
			continue
		}
		seeded[key] = true
		for _, exec := range roster.Endpoints {
			if exec.Name == run {
				seedProbeRecord(t, store, exec, ep.RefereeModel, openai.AdapterVersion, adjust...)
				break
			}
		}
	}
}

// seedProbeRecord journals a usable probe record of the model on the
// endpoint, made by the adapter of the given version.
func seedProbeRecord(t *testing.T, store *journal.Store, profile config.EndpointProfile, model, adapterVersion string, adjust ...func(*evidence.Export)) {
	t.Helper()
	export := evidence.Export{
		Redacted:                 true,
		RedactionRule:            "redaction/v1",
		EndpointName:             profile.Name,
		DeclaredLocation:         profile.DeclaredLocation,
		DeclaredExecution:        profile.DeclaredExecution,
		DeclaredBilling:          profile.DeclaredBilling,
		NetworkDependency:        profile.NetworkDependency,
		Model:                    model,
		AuthMode:                 "none",
		Identity:                 transport.NewUnknownIdentity(),
		ReportedModel:            enginetest.DefaultReportedModel,
		Streaming:                transport.TriUnknown,
		CancelObservable:         transport.TriUnknown,
		UsageAvailable:           transport.TriUnknown,
		ModelsEndpoint:           transport.TriUnknown,
		ModelListed:              transport.TriUnknown,
		SystemRoleHonored:        transport.TriUnknown,
		EligibleRequiredReviewer: transport.TriUnknown,
		AdapterVersion:           adapterVersion,
		ObservedAt:               time.Date(2026, time.November, 18, 12, 0, 0, 0, time.UTC),
	}

	contextBound := enginetest.DefaultContextBound
	export.ContextBound = &contextBound
	for _, f := range adjust {
		f(&export)
	}

	calibration := transport.Calibration{Available: true, BytesPerToken: enginetest.DefaultCalibration}

	pm, err := evidence.NewProbeManifest(export, profile, model, adapterVersion, calibration)
	if err != nil {
		t.Fatalf("probe manifest for %s/%s: %v", profile.Name, model, err)
	}

	data, err := json.Marshal(pm)
	if err != nil {
		t.Fatalf("marshal probe manifest for %s/%s: %v", profile.Name, model, err)
	}

	if _, _, err := store.CreateRun(data); err != nil {
		t.Fatalf("seed probe record for %s/%s: %v", profile.Name, model, err)
	}
}

// TestProbeEvidenceDirDefaults checks that start-time probes write their raw
// record and export where `syndic probe` does unless told otherwise.
func TestProbeEvidenceDirDefaults(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/xdg/data")
	if got, want := resolveProbeRawDir(""), filepath.Join("/xdg/data", "syndic", "evidence-raw"); got != want {
		t.Fatalf("raw dir default = %q, want %q", got, want)
	}
	if got, want := resolveProbeExportDir(""), filepath.Join("/xdg/data", "syndic", "evidence"); got != want {
		t.Fatalf("export dir default = %q, want %q", got, want)
	}
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "/home/op")
	if got, want := resolveProbeRawDir(""), filepath.Join("/home/op", ".local", "share", "syndic", "evidence-raw"); got != want {
		t.Fatalf("raw dir without XDG_DATA_HOME = %q, want %q", got, want)
	}
	if got, want := resolveProbeExportDir(""), filepath.Join("/home/op", ".local", "share", "syndic", "evidence"); got != want {
		t.Fatalf("export dir without XDG_DATA_HOME = %q, want %q", got, want)
	}
	if got := resolveProbeRawDir("/r"); got != "/r" {
		t.Fatalf("explicit raw dir = %q", got)
	}
	if got := resolveProbeExportDir("/e"); got != "/e" {
		t.Fatalf("explicit export dir = %q", got)
	}
}

// probeStubRoster writes a roster with one api participant on an endpoint
// served by a local stub, and returns the roster path. The participant has
// no probe record, so the first start of the engine probes it.
func probeStubRoster(t *testing.T, dir string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"object": "list",
				"data":   []map[string]string{{"id": "test-model", "object": "model"}},
			})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":      "chatcmpl-123",
				"object":  "chat.completion",
				"model":   "test-model",
				"choices": []map[string]interface{}{{"message": map[string]string{"role": "assistant", "content": "test"}, "finish_reason": "stop"}},
				"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	rosterPath := filepath.Join(dir, "roster.toml")
	content := fmt.Sprintf(`
default_preset = "test-preset"

[[endpoints]]
name = "test-endpoint"
base_url = "%s"
dialect = "chat_completions_v1"
models = ["test-model"]
declared_location = "local"
declared_execution = "remote"
declared_billing = "none"
network_dependency = "none"
max_tokens_field = "max_tokens"
tokens_per_byte_max = 1.0

[[participants]]
id = "author"
model = "test-model"
route = "api"
endpoint = "test-endpoint"
eligible_roles = ["author"]
pool = "default"

[[participants]]
id = "reviewer"
model = "test-model"
route = "api"
endpoint = "test-endpoint"
eligible_roles = ["reviewer"]
pool = "default"

[presets.test-preset]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
`, server.URL)
	if err := os.WriteFile(rosterPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return rosterPath
}

// startDaemonProbing starts the engine in a temporary working directory
// against a stub endpoint with no probe record, waits until the start-time
// probe has written an export to waitDir, then stops it. It returns the
// engine's stderr.
func startDaemonProbing(t *testing.T, waitDir string, extra ...string) string {
	t.Helper()
	dir := t.TempDir()
	rosterPath := probeStubRoster(t, dir)
	return startDaemonOnce(t, waitDir, dir, rosterPath, extra...)
}

func startDaemonOnce(t *testing.T, waitDir, dir, rosterPath string, extra ...string) string {
	t.Helper()
	runtimeDir := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)

	sigChan := make(chan os.Signal, 2)
	var stdout, stderr threadSafeBuffer
	done := make(chan int, 1)
	args := append([]string{
		"--roster", rosterPath,
		"--journal", filepath.Join(dir, "journal.db"),
		"--secrets-dir", filepath.Join(dir, "secrets"),
	}, extra...)
	go func() { done <- run(args, &stdout, &stderr, sigChan) }()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if entries, err := os.ReadDir(waitDir); err == nil && len(entries) > 0 {
			break
		}
		select {
		case code := <-done:
			t.Fatalf("engine exited with %d before probing; stderr: %s", code, stderr.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	sigChan <- os.Interrupt
	if code := <-done; code != 0 {
		t.Fatalf("exit code %d; stderr: %s", code, stderr.String())
	}
	return stderr.String()
}

func requireEntries(t *testing.T, dir string, want int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	if len(entries) != want {
		t.Fatalf("want %d entries in %s, got %d", want, dir, len(entries))
	}
}

func TestStartProbeWritesToXDGDataHome(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)

	exportDir := filepath.Join(xdg, "syndic", "evidence")
	stderr := startDaemonProbing(t, exportDir)
	requireEntries(t, exportDir, 1)
	requireEntries(t, filepath.Join(xdg, "syndic", "evidence-raw"), 1)
	requireEntries(t, cwd, 0)
	if got := strings.Count(stderr, exportDir); got != 1 {
		t.Fatalf("want export directory %q named once, got %d; stderr: %s", exportDir, got, stderr)
	}
}

func TestStartProbeWritesToHomeWithoutXDGDataHome(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", home)

	share := filepath.Join(home, ".local", "share", "syndic")
	startDaemonProbing(t, filepath.Join(share, "evidence"))
	requireEntries(t, filepath.Join(share, "evidence"), 1)
	requireEntries(t, filepath.Join(share, "evidence-raw"), 1)
	requireEntries(t, cwd, 0)
}

func TestStartProbeExplicitExportDirIsUsed(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)

	explicit := filepath.Join(t.TempDir(), "committed")
	startDaemonProbing(t, explicit, "--probe-export-dir", explicit)
	requireEntries(t, explicit, 1)
	if _, err := os.Stat(filepath.Join(xdg, "syndic", "evidence")); !os.IsNotExist(err) {
		t.Fatalf("default export directory should not exist, stat err: %v", err)
	}
	requireEntries(t, cwd, 0)
}

// TestStartTwiceLeavesWorkingDirectoryClean starts the engine twice from a
// temporary working directory, the first start running a real probe, and
// checks that it writes nothing there.
func TestStartTwiceLeavesWorkingDirectoryClean(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)

	dir := t.TempDir()
	rosterPath := probeStubRoster(t, dir)
	exportDir := filepath.Join(xdg, "syndic", "evidence")
	for i := 0; i < 2; i++ {
		stderr := startDaemonOnce(t, exportDir, dir, rosterPath)
		if got := strings.Count(stderr, exportDir); got != 1 {
			t.Fatalf("start %d: want export directory %q named once, got %d; stderr: %s", i+1, exportDir, got, stderr)
		}
	}
	requireEntries(t, exportDir, 1)
	requireEntries(t, filepath.Join(xdg, "syndic", "evidence-raw"), 1)
	requireEntries(t, cwd, 0)
}

// The daemon injects the Brave web_search provider.
func TestDaemonSearchProvidersIncludeBrave(t *testing.T) {
	for _, p := range searchProviders() {
		if p.Name() == "brave" {
			return
		}
	}
	t.Fatal("the daemon's search providers do not include brave")
}
