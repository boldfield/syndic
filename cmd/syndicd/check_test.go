package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
)

// checkEnv is a directory with a roster and the environment a check resolves
// its paths from.
type checkEnv struct {
	dir, roster, journal, runtime string
}

func newCheckEnv(t *testing.T, roster string) checkEnv {
	t.Helper()
	dir := t.TempDir()
	e := checkEnv{dir: dir, roster: filepath.Join(dir, "roster.toml"), journal: filepath.Join(dir, "data", "journal.db"), runtime: filepath.Join(dir, "runtime")}
	if err := os.MkdirAll(e.runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.roster, []byte(roster), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", e.runtime)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	return e
}

func (e checkEnv) args(extra ...string) []string {
	return append([]string{"-check", "--roster", e.roster, "--journal", e.journal, "--secrets-dir", filepath.Join(e.dir, "secrets")}, extra...)
}

func (e checkEnv) run(t *testing.T, extra ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	sig := make(chan os.Signal)
	defer close(sig)
	code := run(e.args(extra...), &stdout, &stderr, sig)
	return code, stdout.String(), stderr.String()
}

// listing is every path under dir with its size and contents.
func listing(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			out[p] = "dir"
			return nil
		}
		b, _ := os.ReadFile(p)
		out[p] = string(b)
		return nil
	})
	return out
}

func TestCheckValidRosterChangesNothing(t *testing.T) {
	e := newCheckEnv(t, enginetest.RosterTOML)
	tmp := t.TempDir()
	before := listing(t, e.dir)
	code, stdout, stderr := e.run(t, "-check-tmpdir", tmp)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	want := "syndic-check/1\nok " + sha256Hex(enginetest.RosterTOML) + "\n"
	if stdout != want {
		t.Fatalf("stdout %q, want %q", stdout, want)
	}
	after := listing(t, e.dir)
	if len(before) != len(after) {
		t.Fatalf("files changed: before %d after %d: %v", len(before), len(after), after)
	}
	for p, c := range before {
		if after[p] != c {
			t.Errorf("%s changed", p)
		}
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("probe temporary files remain: %v", left)
	}
}

func TestCheckSucceedsWhileAnEngineHoldsTheLock(t *testing.T) {
	e := newCheckEnv(t, enginetest.RosterTOML)
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(e.journal), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := journal.Open(e.journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	paths, err := lockfile.Resolve(func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return e.runtime
		}
		return ""
	}, os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := lockfile.Acquire(paths.Lock, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	if _, err := os.Stat(paths.Lock); err != nil {
		t.Fatalf("lock file absent: %v", err)
	}
	before := listing(t, e.dir)
	if code, stdout, stderr := e.run(t, "-check-tmpdir", tmp); code != 0 || !strings.HasPrefix(stdout, "syndic-check/1\nok ") {
		t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	after := listing(t, e.dir)
	// Reading the marks may leave the journal's own sidecar files; nothing
	// else may appear, and nothing present may change.
	for p := range after {
		if _, ok := before[p]; !ok && p != e.journal+"-wal" && p != e.journal+"-shm" {
			t.Errorf("%s was created", p)
		}
	}
	for p, c := range before {
		if after[p] != c {
			t.Errorf("%s changed", p)
		}
	}
	if _, ok := before[e.journal]; !ok {
		t.Fatal("journal main file missing from the comparison")
	}
	if _, ok := before[paths.Lock]; !ok {
		t.Fatal("lock file missing from the comparison")
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("probe temporary files remain: %v", left)
	}
}

func TestCheckFailuresThatAreNotRefusalsExitTwo(t *testing.T) {
	e := newCheckEnv(t, enginetest.RosterTOML)
	if err := os.Remove(e.roster); err != nil {
		t.Fatal(err)
	}
	if code, stdout, stderr := e.run(t); code != 2 || stdout != "" || stderr == "" {
		t.Fatalf("missing roster: exit %d stdout %q stderr %q", code, stdout, stderr)
	}

	e = newCheckEnv(t, enginetest.RosterTOML)
	if err := os.MkdirAll(filepath.Dir(e.journal), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.journal, []byte("this is not a database, and is long enough to be read as a header"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, stdout, _ := e.run(t); code != 2 || stdout != "" {
		t.Fatalf("unreadable journal: exit %d stdout %q", code, stdout)
	}

	e = newCheckEnv(t, enginetest.RosterTOML)
	if code, stdout, _ := e.run(t, "-check-tmpdir", filepath.Join(e.dir, "absent")); code != 2 || stdout != "" {
		t.Fatalf("missing tmpdir: exit %d stdout %q", code, stdout)
	}
}
