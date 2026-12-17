package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/sandbox"
)

// The tests of the acceptance lines of the check that need a start beside it:
// the check and a start are given the same arguments, and agree.

const holdProbeEnv = "SYNDICD_TEST_HOLD_PROBE"

// holdingBackend is the backend constructor of a test binary run as a check
// whose support probe is held: it makes the probe's temporary directory where
// os.MkdirTemp puts it and never returns.
func holdingBackend(context.Context, sandbox.Supervisor, sandbox.SystemLocations) sandbox.Backend {
	if _, err := os.MkdirTemp("", "syndic-nsprobe-"); err != nil {
		os.Exit(70)
	}
	select {}
}

// useBackend makes the check and a start build this backend; the context the
// constructor is given is sent to got when got is not nil.
func useBackend(t *testing.T, enforced sandbox.CapSet, reason string, got chan<- context.Context) {
	t.Helper()
	old := backendConstructor
	backendConstructor = func(ctx context.Context, _ sandbox.Supervisor, _ sandbox.SystemLocations) sandbox.Backend {
		if got != nil {
			got <- ctx
		}
		f := sandbox.NewFake(enforced)
		f.SetCapabilities(enforced, reason)
		return f
	}
	t.Cleanup(func() { backendConstructor = old })
}

const execPreset = "\n[presets.exec]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"read\", \"exec\"]\n"

// withReferee gives the endpoint a referee model, and the roster a web preset.
func withReferee(roster string) string {
	return strings.Replace(roster, `models = ["llama2", "llama3"]`, "models = [\"llama2\", \"llama3\", \"refmodel\"]\nreferee_model = \"refmodel\"", 1) +
		"\n[presets.web]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"read\", \"web\"]\n"
}

func execRosterOver(url, extra string) string {
	return withReferee(daemonRoster(url, "", false)) + execPreset + extra
}

// checkOf runs the check with the daemon's arguments.
func checkOf(t *testing.T, d *daemon, extra ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr threadSafeBuffer
	sig := make(chan os.Signal)
	defer close(sig)
	args := append([]string{"-check", "--roster", d.rosterPath, "--journal", d.journalPath, "--secrets-dir", d.secretsDir}, extra...)
	code := run(args, &stdout, &stderr, sig)
	return code, stdout.String(), stderr.String()
}

// startAndStop starts the daemon and stops it, and returns its exit status.
func startAndStop(t *testing.T, d *daemon) int {
	t.Helper()
	d.start()
	d.sig <- os.Interrupt
	return d.wait(10 * time.Second)
}

func checkLines(t *testing.T, stdout string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) < 2 || lines[0] != engine.CheckHeader || !strings.HasPrefix(lines[1], "refused ") {
		t.Fatalf("not a refusal report: %q", stdout)
	}
	return lines[2:]
}

// markedRoster is a roster whose reviewer is on a remote endpoint and is
// granted a server the journal marks, and drops file_egress from it.
func markedRoster() string {
	r := enginetest.RosterTOML
	r = strings.Replace(r, "id = \"reviewer\"\nmodel = \"llama3\"\nroute = \"api\"\nendpoint = \"local\"", "id = \"reviewer\"\nmodel = \"llama3\"\nroute = \"api\"\nendpoint = \"lan\"", 1)
	r = strings.Replace(r, "local_only = true", "local_only = false", 1)
	r = strings.Replace(r, "[presets.review]", `[[endpoints]]
name = "lan"
base_url = "http://192.168.1.20:11434/v1"
declared_location = "lan"
declared_execution = "remote"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["llama3"]
tokens_per_byte_max = 1.0

[presets.review]`, 1)
	return r + `
[mcp.docs]
transport = "stdio"
command = "docs-server"
args = ["--serve"]
[mcp.docs.tools]
alpha = "read"

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
reviewer_tools = ["mcp:docs"]
`
}

// TestCheckAndAStartRefuseEachListedRosterWithTheSameLines covers the
// refusals of section 8 that need more than the roster text: the roster's
// refusals that depend on the journal's marks and on the backend.
func TestCheckAndAStartRefuseEachListedRosterWithTheSameLines(t *testing.T) {
	destination := config.MCPDestination(config.MCPServer{Transport: "stdio", Command: "docs-server", Args: []string{"--serve"}})
	cases := []struct {
		name, roster, want string
		marked             bool
		enforced           sandbox.CapSet
	}{
		{name: "role eligibility", roster: strings.Replace(enginetest.RosterTOML, `required_reviewers = ["reviewer"]`, `required_reviewers = ["author"]`, 1), want: "is not eligible for reviewer role"},
		{name: "web grant without referee_model", roster: enginetest.RosterTOML + "\n[presets.web]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"read\", \"web\"]\n", want: "has no referee_model but web tools are required"},
		{name: "journal mark with file_egress dropped", roster: markedRoster(), marked: true, want: "requires file egress"},
		{name: "network_allow on a backend without the capability", roster: execRosterOver("http://localhost:11434/v1", "network_allow = [\"example.com\"]\n"), want: "does not enforce N2", enforced: sandbox.Caps(sandbox.F, sandbox.N1, sandbox.P, sandbox.D)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.enforced != 0 {
				useBackend(t, tc.enforced, "", nil)
			}
			e := newCheckEnv(t, tc.roster)
			if tc.marked {
				if err := os.MkdirAll(filepath.Dir(e.journal), 0o700); err != nil {
					t.Fatal(err)
				}
				db, err := journal.Open(e.journal)
				if err != nil {
					t.Fatal(err)
				}
				if err := journal.NewStore(db).Tx(func(tx *journal.Tx) error { return tx.RecordMCPFileHolding(destination) }); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			code, first, stderr := e.run(t)
			if code != 1 || stderr != "" {
				t.Fatalf("exit %d stderr %q stdout %q", code, stderr, first)
			}
			lines := checkLines(t, first)
			if !strings.Contains(first, tc.want) {
				t.Fatalf("stdout %q lacks %q", first, tc.want)
			}
			if _, second, _ := e.run(t); second != first {
				t.Fatalf("two runs differ:\n%q\n%q", first, second)
			}
			var out, errOut threadSafeBuffer
			sig := make(chan os.Signal)
			defer close(sig)
			if startCode := run(e.args()[1:], &out, &errOut, sig); startCode == 0 {
				t.Fatal("start accepted the roster")
			}
			for _, l := range lines {
				if !strings.Contains(errOut.String(), l) {
					t.Errorf("start stderr %q lacks check line %q", errOut.String(), l)
				}
			}
		})
	}
}

// TestCheckProbeFail: a backend whose mechanism
// exists but whose support probe fails reports no capability and a reason.
// Without a network_allow list both accept (exec is unoffered); with one both
// refuse with the same lines.
func TestCheckProbeFail(t *testing.T) {
	const reason = "fake-namespaces: cannot create the sandbox: probe failed"
	t.Run("open", func(t *testing.T) {
		useBackend(t, 0, reason, nil)
		cs := newChatServer(t, nil)
		d := newDaemonDirs(t, execRosterOver(cs.URL, ""))
		code, stdout, stderr := checkOf(t, d)
		if code != 0 || stdout != "syndic-check/1\nok "+sha256Hex(execRosterOver(cs.URL, ""))+"\n" {
			t.Fatalf("check: exit %d stdout %q stderr %q", code, stdout, stderr)
		}
		if code := startAndStop(t, d); code != 0 {
			t.Fatalf("start exit %d: %s", code, d.stderr.String())
		}
	})
	t.Run("net", func(t *testing.T) {
		useBackend(t, 0, reason, nil)
		roster := execRosterOver("http://localhost:11434/v1", "network_allow = [\"example.com\"]\n")
		e := newCheckEnv(t, roster)
		code, stdout, stderr := e.run(t)
		if code != 1 || stderr != "" {
			t.Fatalf("check: exit %d stdout %q stderr %q", code, stdout, stderr)
		}
		lines := checkLines(t, stdout)
		var out, errOut threadSafeBuffer
		sig := make(chan os.Signal)
		defer close(sig)
		if startCode := run(e.args()[1:], &out, &errOut, sig); startCode == 0 {
			t.Fatal("start accepted the roster")
		}
		if len(lines) == 0 {
			t.Fatal("no refusal lines")
		}
		for _, l := range lines {
			if !strings.Contains(errOut.String(), l) {
				t.Errorf("start stderr %q lacks check line %q", errOut.String(), l)
			}
		}
	})
}

// TestCheckRefereeUnbuilt:
// the referee identity's adapter is built at no point of the phase, so a
// refusal of it is no refusal; a start degrades, as today.
func TestCheckRefereeUnbuilt(t *testing.T) {
	var mu sync.Mutex
	refereeBuilds := 0
	adapterFailure = func(p config.Participant) error {
		if strings.HasPrefix(p.ID, "referee:") {
			mu.Lock()
			refereeBuilds++
			mu.Unlock()
			return errors.New("cannot build the referee adapter")
		}
		return nil
	}
	t.Cleanup(func() { adapterFailure = nil })
	cs := newChatServer(t, nil)
	// The referee's endpoint has no participant, so its adapter is the
	// referee identity's own.
	roster := daemonRoster(cs.URL, "", false) + "\n[[endpoints]]\nname = \"refonly\"\nbase_url = \"" + cs.URL + "\"\ndeclared_location = \"local\"\ndeclared_execution = \"local\"\ndeclared_billing = \"none\"\nnetwork_dependency = \"none\"\ndialect = \"chat_completions_v1\"\nmodels = [\"refmodel\"]\nreferee_model = \"refmodel\"\ntokens_per_byte_max = 1.0\n"
	d := newDaemonDirs(t, roster)
	code, stdout, stderr := checkOf(t, d)
	if code != 0 || stdout != "syndic-check/1\nok "+sha256Hex(roster)+"\n" {
		t.Fatalf("check: exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	mu.Lock()
	builtByCheck := refereeBuilds
	mu.Unlock()
	if builtByCheck != 0 {
		t.Fatalf("the check built the referee adapter %d times", builtByCheck)
	}
	if code := startAndStop(t, d); code != 0 {
		t.Fatalf("start exit %d: %s", code, d.stderr.String())
	}
	mu.Lock()
	builtByStart := refereeBuilds
	mu.Unlock()
	if builtByStart == 0 {
		t.Fatal("a start never attempted the referee adapter, so the failure was not exercised")
	}
}

// TestCheckSecretRef: the roster's only
// fault is a secret that does not resolve; the check passes and a start
// accepts it, which resolves nothing before it sends a request.
func TestCheckSecretRef(t *testing.T) {
	cs := newChatServer(t, nil)
	roster := daemonRoster(cs.URL, "", true)
	d := newDaemonDirs(t, roster)
	if err := os.Remove(filepath.Join(d.secretsDir, "openai.key")); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := checkOf(t, d)
	if code != 0 || stdout != "syndic-check/1\nok "+sha256Hex(roster)+"\n" {
		t.Fatalf("check: exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	if code := startAndStop(t, d); code != 0 {
		t.Fatalf("start exit %d: %s", code, d.stderr.String())
	}
}

// TestCheckBesideEngine: with an engine running, the
// check changes neither the roster nor the lock file, and leaves no probe temporary file.
func TestCheckBesideEngine(t *testing.T) {
	cs := newChatServer(t, nil)
	d := newDaemonDirs(t, daemonRoster(cs.URL, "", false))
	d.start()
	tmp := t.TempDir()
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	paths, err := lockfile.Resolve(func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return d.runtimeDir
		}
		return ""
	}, os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	lock := paths.Lock
	// The engine may write the journal; the journal's main file is compared
	// where nothing else writes (TestCheckSucceedsWhileAnEngineHoldsTheLock).
	rosterBefore := read(d.rosterPath)
	lockBefore := read(lock)
	code, stdout, stderr := checkOf(t, d, "-check-tmpdir", tmp)
	if code != 0 || !strings.HasPrefix(stdout, "syndic-check/1\nok ") {
		t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	if read(d.rosterPath) != rosterBefore {
		t.Error("the roster changed")
	}
	if read(lock) != lockBefore {
		t.Error("the lock file changed")
	}
	d.sig <- os.Interrupt
	if code := d.wait(10 * time.Second); code != 0 {
		t.Fatalf("exit %d: %s", code, d.stderr.String())
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("probe temporary files remain: %v", left)
	}
}

// TestCheckDeadlineBoundsTheSupportProbe: the backend is built with a context
// whose deadline is the check's deadline counted from the check's start, and
// with none when no deadline was given.
func TestCheckDeadlineBoundsTheSupportProbe(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deadline time.Duration
	}{{"given", time.Hour}, {"by hand", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			got := make(chan context.Context, 1)
			useBackend(t, sandbox.Caps(sandbox.F, sandbox.N1, sandbox.N2, sandbox.P, sandbox.D), "", got)
			e := newCheckEnv(t, execRosterOver("http://localhost:11434/v1", ""))
			before := time.Now()
			var extra []string
			if tc.deadline > 0 {
				extra = []string{"-check-deadline", tc.deadline.String()}
			}
			if code, stdout, stderr := e.run(t, extra...); code != 0 {
				t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
			}
			after := time.Now()
			ctx := <-got
			at, has := ctx.Deadline()
			if tc.deadline == 0 {
				if has {
					t.Fatalf("a check run by hand has deadline %v", at)
				}
				return
			}
			if !has || at.Before(before.Add(tc.deadline)) || at.After(after.Add(tc.deadline)) {
				t.Fatalf("deadline %v (has %v) outside [%v, %v]", at, has, before.Add(tc.deadline), after.Add(tc.deadline))
			}
		})
	}
}

// TestCheckKilledDuringTheSupportProbeLeavesOnlyFilesTheCallerCanRemove runs
// the check as a process whose probe is held, kills its process group while
// the probe's temporary files exist, and removes them from the directory the
// caller named.
func TestCheckKilledDuringTheSupportProbeLeavesOnlyFilesTheCallerCanRemove(t *testing.T) {
	e := newCheckEnv(t, execRosterOver("http://localhost:11434/v1", ""))
	tmp := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], e.args("-check-tmpdir", tmp)...)
	cmd.Env = append(os.Environ(), holdProbeEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	killed := false
	kill := func() {
		if !killed {
			killed = true
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}
	defer kill()
	for {
		if entries, _ := os.ReadDir(tmp); len(entries) > 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the probe never made its temporary files")
		}
		time.Sleep(10 * time.Millisecond)
	}
	kill()
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) == 0 {
		t.Fatalf("temporary files after the kill: %v, %v", entries, err)
	}
	for _, en := range entries {
		if err := os.RemoveAll(filepath.Join(tmp, en.Name())); err != nil {
			t.Fatal(err)
		}
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("files remain: %v", left)
	}
}
