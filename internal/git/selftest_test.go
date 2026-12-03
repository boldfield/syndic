package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// mutatingStarter is a Starter that lets a test allow one of the things the read mode turns off,
// by changing the process the runner would start. It is how a test shows that the self-test
// notices a mark when the mark is allowed.
type mutatingStarter struct {
	mutate func(Process) Process
}

func (s mutatingStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	if s.mutate != nil {
		p = s.mutate(p)
	}
	return ExecStarter{}.Start(ctx, p)
}

// dropOverrides removes the explicit configuration whose key satisfies drop from env, and keeps
// the numbering of what remains.
func dropOverrides(env []string, drop func(key string) bool) []string {
	keys, values := map[int]string{}, map[int]string{}
	var rest []string
	for _, kv := range env {
		name, v, _ := strings.Cut(kv, "=")
		switch {
		case name == "GIT_CONFIG_COUNT":
		case strings.HasPrefix(name, "GIT_CONFIG_KEY_"):
			i, _ := strconv.Atoi(strings.TrimPrefix(name, "GIT_CONFIG_KEY_"))
			keys[i] = v
		case strings.HasPrefix(name, "GIT_CONFIG_VALUE_"):
			i, _ := strconv.Atoi(strings.TrimPrefix(name, "GIT_CONFIG_VALUE_"))
			values[i] = v
		default:
			rest = append(rest, kv)
		}
	}
	n := 0
	for i := 0; i < len(keys); i++ {
		if drop(keys[i]) {
			continue
		}
		rest = append(rest, "GIT_CONFIG_KEY_"+strconv.Itoa(n)+"="+keys[i], "GIT_CONFIG_VALUE_"+strconv.Itoa(n)+"="+values[i])
		n++
	}
	return append(rest, "GIT_CONFIG_COUNT="+strconv.Itoa(n))
}

func dropEnv(env []string, names ...string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		keep := true
		for _, n := range names {
			if name == n {
				keep = false
			}
		}
		if keep {
			out = append(out, kv)
		}
	}
	return out
}

func dropArgs(args []string, drop ...string) []string {
	var out []string
	for _, a := range args {
		keep := true
		for _, d := range drop {
			if a == d {
				keep = false
			}
		}
		if keep {
			out = append(out, a)
		}
	}
	return out
}

func hasArg(args []string, a string) bool {
	for _, x := range args {
		if x == a {
			return true
		}
	}
	return false
}

// allowing returns the change to a process that allows one mark.
var allowing = map[string]func(Process) Process{
	"fsmonitor": func(p Process) Process {
		p.Env = dropOverrides(p.Env, func(k string) bool { return k == "core.fsmonitor" })
		return p
	},
	"filter": func(p Process) Process {
		p.Env = dropOverrides(p.Env, func(k string) bool { return strings.HasPrefix(k, "filter.") })
		return p
	},
	"textconv": func(p Process) Process {
		p.Args = dropArgs(p.Args, "--no-textconv")
		return p
	},
	"external-diff": func(p Process) Process {
		p.Args = dropArgs(p.Args, "--no-ext-diff")
		return p
	},
	"signature-verifier": func(p Process) Process {
		p.Args = dropArgs(p.Args, "--no-show-signature")
		p.Env = dropOverrides(p.Env, func(k string) bool { return k == "log.showSignature" })
		return p
	},
	// An ask-pass program runs only when git asks for a credential, which a read never does: so
	// the allowed status becomes the request for one, under the same configuration.
	"ask-pass": func(p Process) Process {
		if hasArg(p.Args, "status") {
			p.Env = dropOverrides(p.Env, func(k string) bool { return k == "core.askPass" })
			p.Args = []string{"credential", "fill"}
			p.Stdin = []byte("url=https://selftest.invalid/repo\n\n")
		}
		return p
	},
	// The hooks a read could run are those of an index write, so the hooks are allowed together
	// with the optional locks, which the read mode turns off.
	"hook-post-index-change": func(p Process) Process {
		p.Env = dropOverrides(p.Env, func(k string) bool { return k == "core.hooksPath" })
		return allowOptionalLocks(p)
	},
	"connection": func(p Process) Process {
		p.Env = dropEnv(p.Env, "GIT_NO_LAZY_FETCH")
		return p
	},
}

func allowOptionalLocks(p Process) Process {
	p.Args = dropArgs(p.Args, "--no-optional-locks")
	p.Env = dropEnv(p.Env, "GIT_OPTIONAL_LOCKS")
	return p
}

func selfTestConfig(t *testing.T, s Starter) (Config, bool) {
	t.Helper()
	isolate(t)
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	bin, _ = filepath.Abs(bin)
	// The recorded range: a git that cannot forbid a lazy fetch cannot run the missing-object part.
	out, err := exec.Command(bin, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParseVersion(string(out))
	if err != nil {
		t.Fatal(err)
	}
	return Config{Binary: bin, Starter: s, Path: os.Getenv("PATH")}, v.Compare(Minimum()) >= 0
}

func TestSelfTestPassesOnInertReads(t *testing.T) {
	cfg, withMissing := selfTestConfig(t, nil)
	if err := selfTest(context.Background(), cfg, testTimeout, withMissing); err != nil {
		t.Fatal(err)
	}
}

func TestSelfTestFailsWhenAMarkIsAllowed(t *testing.T) {
	for mark, allow := range allowing {
		t.Run(mark, func(t *testing.T) {
			cfg, withMissing := selfTestConfig(t, nil)
			if mark == "connection" && !withMissing {
				t.Skip("git is older than the supported range: it cannot forbid a lazy fetch")
			}
			cfg.Starter = mutatingStarter{mutate: allow}
			err := selfTest(context.Background(), cfg, testTimeout, withMissing)
			var failed *SelfTestError
			if err == nil || !asSelfTestError(err, &failed) {
				t.Fatalf("allowing %s: err = %v, want a failed self-test", mark, err)
			}
			if !strings.Contains(failed.Failures[0], "marks left: ") || !strings.Contains(failed.Failures[0], mark) {
				t.Errorf("allowing %s: failures = %q, want the mark named first", mark, failed.Failures)
			}
		})
	}
}

func asSelfTestError(err error, target **SelfTestError) bool {
	e, ok := err.(*SelfTestError)
	*target = e
	return ok
}

func TestSelfTestFailsWhenOptionalLocksAreAllowed(t *testing.T) {
	cfg, withMissing := selfTestConfig(t, nil)
	cfg.Starter = mutatingStarter{mutate: allowOptionalLocks}
	err := selfTest(context.Background(), cfg, testTimeout, withMissing)
	var failed *SelfTestError
	if err == nil || !asSelfTestError(err, &failed) {
		t.Fatalf("err = %v, want a failed self-test", err)
	}
	if !strings.Contains(err.Error(), "changed under .git/: index") {
		t.Errorf("err = %v, want the index named as changed", err)
	}
}

func TestSelfTestHasEveryHook(t *testing.T) {
	// The hooks directory of the test holds every hook the delta turns off.
	for _, want := range []string{"pre-commit", "pre-push", "post-index-change", "reference-transaction", "fsmonitor-watchman"} {
		found := false
		for _, h := range hookNames {
			found = found || h == want
		}
		if !found {
			t.Errorf("hook %s is not in the self-test", want)
		}
	}
}

func TestSelfTestOperationsAreRegistered(t *testing.T) {
	have := map[string]bool{}
	for _, op := range selfTestOperations {
		have[op.name] = true
	}
	for _, want := range []string{"locate", "read_state", "resolve_revision", "commits_touching", "missing_object"} {
		if !have[want] {
			t.Errorf("operation %s is not in the self-test", want)
		}
	}
}

func TestSelfTestRefusesAnOldGit(t *testing.T) {
	cfg, withMissing := selfTestConfig(t, nil)
	if withMissing {
		t.Skip("git is in the supported range")
	}
	if err := SelfTest(context.Background(), cfg, testTimeout); err == nil {
		t.Error("the self-test ran on a git that cannot forbid a lazy fetch")
	}
}

// The acceptance line of "Read, inert": in a partial clone a call that needs a missing object
// returns object_unavailable and makes no connection.
func TestReadOfAMissingObjectIsUnavailableAndConnectsNowhere(t *testing.T) {
	cfg, withMissing := selfTestConfig(t, nil)
	if !withMissing {
		t.Skip("git is older than the supported range: it cannot forbid a lazy fetch")
	}
	sb := &selfTestBuilder{ctx: context.Background(), cfg: cfg, starter: ExecStarter{}, timeout: testTimeout, root: t.TempDir()}
	fx, err := sb.build(true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewRunner(Config{Binary: cfg.Binary, WorkTree: sb.repo, Path: sb.tools + string(os.PathListSeparator) + cfg.Path})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	c, err := r.Capture(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt(c); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []Command{
		{Name: "cat-file", Flags: []string{"-p"}, Revisions: []string{fx.missingBlob}},
		{Name: "show", Revisions: []string{fx.missingCommit}},
	} {
		_, err := r.Read(context.Background(), cmd, testTimeout)
		if CodeOf(err) != CodeObjectUnavailable {
			t.Errorf("%s: err = %v, want %s", cmd.Name, err, CodeObjectUnavailable)
		}
	}
	if _, err := os.Stat(filepath.Join(sb.marks, "connection")); err == nil {
		t.Error("a connection was attempted")
	}
}

func TestReadRefusesWhatIsNotARead(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	for _, name := range []string{"fetch", "push", "commit", "add", "update-ref", "update-index", "write-tree", "read-tree", "remote", "commit-tree", "hash-object"} {
		if _, err := r.Read(context.Background(), Command{Name: name}, testTimeout); err == nil {
			t.Errorf("%s was run as a read", name)
		}
	}
	if s.calls != 0 {
		t.Errorf("%d processes started for commands that are not reads", s.calls)
	}
}

type failingStarter struct{ stderr string }

func (f failingStarter) Start(context.Context, Process) (Outcome, error) {
	return Outcome{ExitCode: 128, Stderr: []byte(f.stderr)}, nil
}

func TestReadReportsAMissingObjectOnlyWhereItIsExpected(t *testing.T) {
	r, _ := newTestRunner(t, failingStarter{"fatal: lazy fetching disabled; some objects may not be available\n"}, nil)
	if _, err := r.Read(context.Background(), Command{Name: "show"}, testTimeout); CodeOf(err) != CodeObjectUnavailable {
		t.Errorf("err = %v, want %s", err, CodeObjectUnavailable)
	}
	// A failure that is no missing object stays git's failure.
	r, _ = newTestRunner(t, failingStarter{"fatal: bad object 0123\n"}, nil)
	if o, err := r.Read(context.Background(), Command{Name: "show"}, testTimeout); err != nil || o.ExitCode != 128 {
		t.Errorf("outside a partial clone: %v, %d", err, o.ExitCode)
	}
}

func TestReadRefusesTheWritingFormsOfConfigAndSymbolicRef(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	for _, c := range []Command{
		{Name: "config", Flags: []string{"--add"}, Operands: []string{"review.probe", "value"}},
		{Name: "config", Operands: []string{"review.probe", "value"}},
		{Name: "config", Flags: []string{"--unset"}, Operands: []string{"review.probe"}},
		{Name: "config", Flags: []string{"--list"}, Operands: []string{"review.probe"}},
		{Name: "symbolic-ref", Operands: []string{"refs/heads/alias", "refs/heads/main"}},
		{Name: "symbolic-ref", Flags: []string{"--delete"}, Operands: []string{"refs/heads/alias"}},
		{Name: "symbolic-ref"},
	} {
		if _, err := r.Read(context.Background(), c, testTimeout); !errors.Is(err, ErrArgument) {
			t.Errorf("%s %v %v: %v, want ErrArgument", c.Name, c.Flags, c.Operands, err)
		}
	}
	if s.calls != 0 {
		t.Errorf("%d processes started for writing forms", s.calls)
	}
	for _, c := range []Command{
		{Name: "config", Flags: []string{"--list", "--show-origin", "--show-scope", "-z"}},
		{Name: "symbolic-ref", Flags: []string{"--quiet"}, Operands: []string{"HEAD"}},
	} {
		if err := readShape(c); err != nil {
			t.Errorf("%s: reading form refused: %v", c.Name, err)
		}
	}
}

func TestReadRefusesOptionsThatWriteOrRunAProgram(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	for _, name := range []string{"diff", "log", "show", "diff-tree"} {
		for _, c := range []Command{
			{Name: name, Options: []Option{{Name: "--output", Value: ".git/review-probe"}}},
			{Name: name, Flags: []string{"--ext-diff"}},
			{Name: name, Flags: []string{"--textconv"}},
			{Name: name, Flags: []string{"--no-index"}},
		} {
			if _, err := r.Read(context.Background(), c, testTimeout); !errors.Is(err, ErrArgument) {
				t.Errorf("%s %v %v: %v, want ErrArgument", c.Name, c.Flags, c.Options, err)
			}
		}
	}
	if s.calls != 0 {
		t.Errorf("%d processes started for refused forms", s.calls)
	}
}
