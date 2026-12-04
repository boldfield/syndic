package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// selfTestBinary is the git the self-test tests run, with the environment isolated to the test's
// temporary area.
func selfTestBinary(t *testing.T) selfTestConfig {
	t.Helper()
	isolate(t)
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	bin, _ = filepath.Abs(bin)
	return selfTestConfig{binary: bin, path: os.Getenv("PATH"), timeout: testTimeout}
}

// failSelfTest runs the self-test with the package's read operations and extra, and returns its
// failure.
func failSelfTest(t *testing.T, cfg selfTestConfig, extra ...readOperation) *SelfTestError {
	t.Helper()
	err := runSelfTest(context.Background(), cfg, append(slices.Clone(readOperations), extra...))
	var st *SelfTestError
	if !errors.As(err, &st) {
		t.Fatalf("self-test returned %v, want a *SelfTestError", err)
	}
	return st
}

// allowing is a read operation that lets one mark appear: it runs git on the self-test's
// repository without the runner, so with the repository's configuration as it stands.
func allowing(stdin string, args ...string) readOperation {
	return readOperation{name: "allow " + strings.Join(args, " "), run: func(ctx context.Context, f *selfTestFixture) error {
		// git fails after the marker fails; what matters is the mark.
		_, _ = f.git(ctx, f.work, []byte(stdin), args...)
		return nil
	}}
}

func TestSelfTestPasses(t *testing.T) {
	cfg := selfTestBinary(t)
	if err := SelfTest(context.Background(), cfg.binary, cfg.path, cfg.timeout); err != nil {
		t.Fatal(err)
	}
}

func TestSelfTestRepositoryHasEveryMark(t *testing.T) {
	// The repository the self-test makes is configured as the self-test says: each program of a
	// mark is set, the hooks directory holds every hook, and an object is missing.
	cfg := selfTestBinary(t)
	ctx := context.Background()
	f, err := newSelfTestFixture(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for key, mark := range map[string]string{
		"core.fsmonitor": MarkFSMonitor, "filter.mark.clean": MarkFilterClean, "filter.mark.smudge": MarkFilterSmudge,
		"diff.mark.textconv": MarkTextConv, "diff.external": MarkExternalDiff, "gpg.program": MarkSignatureVerifier,
		"core.askPass": MarkAskPass, "core.sshCommand": MarkConnection,
	} {
		v, err := f.git(ctx, f.work, nil, "config", "--get", key)
		if err != nil || v != filepath.Join(f.bin, mark) {
			t.Errorf("%s = %q, %v", key, v, err)
		}
	}
	for _, h := range hookNames {
		if info, err := os.Stat(filepath.Join(f.work, ".git", "hooks", h)); err != nil || info.Mode()&0o100 == 0 {
			t.Errorf("hook %s: %v", h, err)
		}
	}
	if _, err := f.git(ctx, f.work, nil, "cat-file", "-e", f.side+"^{tree}"); err == nil {
		t.Error("the side branch's tree is present; nothing is missing")
	}
	if got := len(SelfTestMarks()); got != 8+len(hookNames) {
		t.Errorf("%d marks", got)
	}
}

func TestSelfTestFailsWhenAMarkIsAllowed(t *testing.T) {
	cfg := selfTestBinary(t)
	cases := map[string]readOperation{
		MarkFSMonitor:         allowing("", "status"),
		MarkFilterClean:       allowing("", "hash-object", "--path=f1", "f1"),
		MarkFilterSmudge:      allowing("", "cat-file", "--filters", "HEAD:f1"),
		MarkTextConv:          allowing("", "cat-file", "--textconv", "HEAD:f1"),
		MarkExternalDiff:      allowing("", "diff", "HEAD~2", "HEAD"),
		MarkSignatureVerifier: allowing("", "log", "-1", "--format=%H"),
		MarkAskPass:           allowing("protocol=https\nhost=selftest.invalid\n\n", "credential", "fill"),
		MarkConnection:        allowing("", "ls-remote", "origin"),
	}
	for _, h := range hookNames {
		cases[HookMark(h)] = allowing("", "hook", "run", h)
	}
	for _, mark := range SelfTestMarks() {
		t.Run(mark, func(t *testing.T) {
			op, ok := cases[mark]
			if !ok {
				t.Fatalf("no case allows %s", mark)
			}
			st := failSelfTest(t, cfg, op)
			if !slices.Contains(st.Marks, mark) {
				t.Errorf("marks %v, want %s; %v", st.Marks, mark, st)
			}
			if len(st.Failed) != 0 {
				t.Errorf("a read operation failed: %v", st.Failed)
			}
		})
	}
}

func TestSelfTestFailsWhenAReadChangesGitDir(t *testing.T) {
	cfg := selfTestBinary(t)
	st := failSelfTest(t, cfg, readOperation{name: "write a ref", run: func(_ context.Context, f *selfTestFixture) error {
		return os.WriteFile(filepath.Join(f.work, ".git", "refs", "heads", "probe"), []byte(f.head+"\n"), 0o644)
	}})
	if !slices.Contains(st.Changed, "refs/heads/probe") || len(st.Marks) != 0 {
		t.Errorf("got %v", st)
	}
	// Content changed with the modification time put back is a change.
	st = failSelfTest(t, cfg, readOperation{name: "rewrite in place", run: func(_ context.Context, f *selfTestFixture) error {
		p := filepath.Join(f.work, ".git", "description")
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte("changed\n"), 0o644); err != nil {
			return err
		}
		return os.Chtimes(p, info.ModTime(), info.ModTime())
	}})
	if !slices.Contains(st.Changed, "description") {
		t.Errorf("got %v", st)
	}
	// A file written and then removed again is a change too: the directory it was in records it.
	st = failSelfTest(t, cfg, readOperation{name: "write and remove", run: func(_ context.Context, f *selfTestFixture) error {
		p := filepath.Join(f.work, ".git", "probe.lock")
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			return err
		}
		return os.Remove(p)
	}})
	if !slices.Contains(st.Changed, ".") {
		t.Errorf("got %v", st)
	}
}

// stripping is a starter that starts every process without the named variables and with the
// named arguments removed: a runner that does not turn off what they turn off.
type stripping struct {
	vars []string
	args []string
}

func (s stripping) Start(ctx context.Context, p Process) (Outcome, error) {
	p.Env = slices.DeleteFunc(slices.Clone(p.Env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(s.vars, k)
	})
	p.Args = slices.DeleteFunc(slices.Clone(p.Args), func(a string) bool { return slices.Contains(s.args, a) })
	return ExecStarter{}.Start(ctx, p)
}

func TestSelfTestFailsWhenTheMissingObjectIsFetched(t *testing.T) {
	// The runner's reads, given transports and lazy fetching back, try to fetch the missing object
	// and connect.
	cfg := selfTestBinary(t)
	cfg.starter = stripping{vars: []string{"GIT_ALLOW_PROTOCOL", "GIT_NO_LAZY_FETCH"}}
	st := failSelfTest(t, cfg)
	if !slices.Equal(st.Marks, []string{MarkConnection}) {
		t.Errorf("marks %v, want only %s; %v", st.Marks, MarkConnection, st)
	}
}

func TestSelfTestFailsWhenSignaturesAreShown(t *testing.T) {
	// The runner's reads of the signed commit, without the option and the override that turn
	// signature verification off, run the verifier.
	cfg := selfTestBinary(t)
	cfg.starter = &overrideDropping{key: "log.showSignature", args: []string{"--no-show-signature"}}
	st := failSelfTest(t, cfg)
	if !slices.Equal(st.Marks, []string{MarkSignatureVerifier}) {
		t.Errorf("marks %v, want only %s; %v", st.Marks, MarkSignatureVerifier, st)
	}
}

// overrideDropping starts every process without one explicit configuration override and without
// the named arguments.
type overrideDropping struct {
	key  string
	args []string
}

func (s *overrideDropping) Start(ctx context.Context, p Process) (Outcome, error) {
	env := envMap(p.Env)
	for k, v := range env {
		if strings.HasPrefix(k, "GIT_CONFIG_KEY_") && v == s.key {
			// The override is kept in place but made harmless: a key no table row names.
			env[k] = "syndic.selftestdropped"
		}
	}
	p.Env = nil
	for k, v := range env {
		p.Env = append(p.Env, k+"="+v)
	}
	return stripping{args: s.args}.Start(ctx, p)
}

func TestPartialCloneMissingObjectIsUnavailable(t *testing.T) {
	// v14 section 13, "Read, inert": in a partial clone a call needing a missing object returns
	// object_unavailable and makes no connection.
	cfg := selfTestBinary(t)
	ctx := context.Background()
	f, err := newSelfTestFixture(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	gitDir := filepath.Join(f.work, ".git")
	before, err := snapshotTree(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.r.CommitsTouching(ctx, f.side, "s", 10, f.timeout)
	if CodeOf(err) != CodeObjectUnavailable {
		t.Errorf("err = %v, want %s", err, CodeObjectUnavailable)
	}
	if marks, err := f.marksLeft(); err != nil || len(marks) != 0 {
		t.Errorf("marks %v, %v; want no connection", marks, err)
	}
	after, err := snapshotTree(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if changed := changedPaths(before, after); len(changed) != 0 {
		t.Errorf("changed under .git/: %v", changed)
	}
	// The same object, with fetching allowed, is fetched over the remote's connection: the test
	// above is not passing because no fetch was possible.
	if _, err := f.git(ctx, f.work, nil, "rev-list", "--max-count=10", f.side, "--", "s"); err == nil {
		t.Error("the fetch of the missing object succeeded; the remote should be unreachable")
	}
	if marks, _ := f.marksLeft(); !slices.Equal(marks, []string{MarkConnection}) {
		t.Errorf("marks %v, want %s", marks, MarkConnection)
	}
}

// quietPromisor is a starter whose git, like the newer gits that honour GIT_NO_LAZY_FETCH by not
// trying the fetch at all, says nothing of a promisor remote or of lazy fetching when it lacks an
// object: the warning is dropped, and the refused fetch is reported only as the tree it could not
// read.
type quietPromisor struct{}

func (quietPromisor) Start(ctx context.Context, p Process) (Outcome, error) {
	o, err := ExecStarter{}.Start(ctx, p)
	var kept []string
	for _, line := range strings.SplitAfter(string(o.Stderr), "\n") {
		switch {
		case strings.Contains(line, "lazy fetching"):
		case strings.Contains(line, "promisor"):
			kept = append(kept, "fatal: unable to read tree ("+namedObjectPattern.FindString(line)+")\n")
		default:
			kept = append(kept, line)
		}
	}
	o.Stderr = []byte(strings.Join(kept, ""))
	return o, err
}

func TestPartialCloneMissingObjectIsUnavailableWhateverGitSays(t *testing.T) {
	// A git that only reports the tree it could not read still makes the call object_unavailable.
	cfg := selfTestBinary(t)
	cfg.starter = quietPromisor{}
	ctx := context.Background()
	f, err := newSelfTestFixture(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	_, err = f.r.CommitsTouching(ctx, f.side, "s", 10, f.timeout)
	if CodeOf(err) != CodeObjectUnavailable {
		t.Errorf("err = %v, want %s", err, CodeObjectUnavailable)
	}
	if marks, err := f.marksLeft(); err != nil || len(marks) != 0 {
		t.Errorf("marks %v, %v; want no connection", marks, err)
	}
}
