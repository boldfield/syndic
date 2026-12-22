package main

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/sandbox"
)

// The check's parity with a start on the platform's own backend, its
// mechanism present and its support probe failing (v12 delta, section 8).
// The test's name begins TestReload so that it runs on each supported
// platform's CI job.

// unprobeableReadOnly is a read-only location the roster accepts and that no
// platform backend can place in a sandbox: its support probe, which builds
// the sandbox for the configured locations, fails on it.
const unprobeableReadOnly = "relative-read-only-dir"

// unprobeableExec is the exec table of a roster whose locations make the
// platform backend's support probe fail.
const unprobeableExec = "\n[tools.exec]\nread_only_paths = [\"" + unprobeableReadOnly + "\"]\n"

// platformBackends makes the check and a start build the platform's backend,
// as the daemon does, and records the capabilities and reason of each one
// built.
type platformBackends struct {
	mu      sync.Mutex
	reasons []string
	caps    []sandbox.CapSet
}

func usePlatformBackend(t *testing.T) *platformBackends {
	t.Helper()
	pb := &platformBackends{}
	old := backendConstructor
	backendConstructor = func(ctx context.Context, sup sandbox.Supervisor, sys sandbox.SystemLocations) sandbox.Backend {
		b := platformBackend(ctx, sup, sys)
		if b != nil {
			enforced, reason := b.Capabilities()
			pb.mu.Lock()
			pb.caps = append(pb.caps, enforced)
			pb.reasons = append(pb.reasons, reason)
			pb.mu.Unlock()
		}
		return b
	}
	t.Cleanup(func() { backendConstructor = old })
	return pb
}

// wantProbeFailed asserts that every backend built since the last call was
// the platform's with its mechanism present, and reported no capability
// because its support probe failed on the configured locations.
func (pb *platformBackends) wantProbeFailed(t *testing.T, builds int) {
	t.Helper()
	pb.mu.Lock()
	defer pb.mu.Unlock()
	if len(pb.reasons) < builds {
		t.Fatalf("%d platform backends built, want at least %d", len(pb.reasons), builds)
	}
	for i, reason := range pb.reasons {
		if pb.caps[i] != 0 || !strings.Contains(reason, `read-only path "`+unprobeableReadOnly+`" is not absolute`) {
			t.Fatalf("the platform backend enforces %v with reason %q, want nothing and a support probe that failed on the locations", pb.caps[i], reason)
		}
	}
	pb.reasons, pb.caps = nil, nil
}

// skipWithoutPlatformBackend skips where this build has no platform
// backend, or one whose mechanism cannot exist (macOS with cgo disabled).
// Elsewhere the test requires the mechanism: its probe must be reached.
func skipWithoutPlatformBackend(t *testing.T) {
	t.Helper()
	b := platformBackend(t.Context(), sandbox.Supervisor{}, sandbox.SystemLocations{})
	if b == nil {
		t.Skip("no platform backend on this platform")
	}
	if _, reason := b.Capabilities(); strings.Contains(reason, "cgo disabled") {
		t.Skipf("the platform backend's mechanism is absent: %s", reason)
	}
}

// shortRuntimeDir moves the daemon's runtime directory out of the test's
// temporary directory, whose path holds the test's name: the socket's path is
// bounded, and on macOS this one would pass the bound.
func shortRuntimeDir(t *testing.T, d *daemon) {
	t.Helper()
	dir, err := os.MkdirTemp("", "syp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d.runtimeDir = dir
	t.Setenv("XDG_RUNTIME_DIR", dir)
}

// TestReloadCheckProbeFailOnThePlatformBackend: on the platform's own
// backend, its mechanism present and its support probe failing, the check
// and a start give the same result: without a network_allow list both accept
// the roster (exec is unoffered), and with one both refuse it with the same
// lines, naming the platform's backend.
func TestReloadCheckProbeFailOnThePlatformBackend(t *testing.T) {
	skipWithoutPlatformBackend(t)
	t.Run("open", func(t *testing.T) {
		pb := usePlatformBackend(t)
		cs := newChatServer(t, nil)
		roster := execRosterOver(cs.URL, "") + unprobeableExec
		d := newDaemonDirs(t, roster)
		shortRuntimeDir(t, d)
		code, stdout, stderr := checkOf(t, d)
		if code != 0 || stdout != "syndic-check/1\nok "+sha256Hex(roster)+"\n" {
			t.Fatalf("check: exit %d stdout %q stderr %q", code, stdout, stderr)
		}
		pb.wantProbeFailed(t, 1)
		if code := startAndStop(t, d); code != 0 {
			t.Fatalf("start exit %d: %s", code, d.stderr.String())
		}
		pb.wantProbeFailed(t, 1)
	})
	t.Run("net", func(t *testing.T) {
		pb := usePlatformBackend(t)
		roster := execRosterOver("http://localhost:11434/v1", "network_allow = [\"example.com\"]\n") + unprobeableExec
		e := newCheckEnv(t, roster)
		code, stdout, stderr := e.run(t)
		if code != 1 || stderr != "" {
			t.Fatalf("check: exit %d stdout %q stderr %q", code, stdout, stderr)
		}
		pb.wantProbeFailed(t, 1)
		lines := checkLines(t, stdout)
		if len(lines) == 0 {
			t.Fatal("no refusal lines")
		}
		name := platformBackend(t.Context(), sandbox.Supervisor{}, sandbox.SystemLocations{}).Name()
		if !strings.Contains(strings.Join(lines, "\n"), "sandbox backend \""+name+"\" does not enforce N2") {
			t.Fatalf("the check's lines %q do not name the backend %s", lines, name)
		}
		var out, errOut threadSafeBuffer
		sig := make(chan os.Signal)
		defer close(sig)
		if startCode := run(e.args()[1:], &out, &errOut, sig); startCode == 0 {
			t.Fatal("start accepted the roster")
		}
		pb.wantProbeFailed(t, 1)
		sameLinesInOrder(t, errOut.String(), lines)
	})
}
