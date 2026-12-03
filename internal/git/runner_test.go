package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type recordingStarter struct {
	got   []Process
	calls int
}

func (s *recordingStarter) Start(_ context.Context, p Process) (Outcome, error) {
	s.calls++
	s.got = append(s.got, p)
	return Outcome{}, nil
}

func newTestRunner(t *testing.T, s Starter, agents map[string]string) (*Runner, string) {
	t.Helper()
	isolate(t)
	tree := t.TempDir()
	r, err := NewRunner(Config{Binary: "/usr/bin/git", WorkTree: tree, Starter: s, Path: "/usr/bin:/bin", Agents: agents})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, tree
}

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func TestEnvironmentInheritsNothing(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, map[string]string{"SSH_AUTH_SOCK": "/run/agent", "NOT_AN_AGENT": "x"})
	for _, k := range []string{"GIT_SSH_COMMAND", "GIT_ASKPASS", "GIT_DIR", "GIT_CONFIG_PARAMETERS", "GIT_INDEX_FILE", "GIT_TRACE", "GIT_EXEC_PATH", "SSH_ASKPASS", "GIT_PROXY_COMMAND"} {
		t.Setenv(k, "inherited")
	}
	t.Setenv("SSH_AUTH_SOCK", "inherited")
	if _, err := r.Run(context.Background(), Command{Name: "status"}, time.Second); err != nil {
		t.Fatal(err)
	}
	env := envMap(s.got[0].Env)
	for _, k := range []string{"GIT_SSH_COMMAND", "GIT_ASKPASS", "GIT_DIR", "GIT_CONFIG_PARAMETERS", "GIT_INDEX_FILE", "GIT_TRACE", "GIT_EXEC_PATH", "SSH_ASKPASS", "GIT_PROXY_COMMAND", "NOT_AN_AGENT"} {
		if _, ok := env[k]; ok {
			t.Errorf("%s is set: %q", k, env[k])
		}
	}
	if env["SSH_AUTH_SOCK"] != "/run/agent" {
		t.Errorf("agent variable = %q, want the caller's value", env["SSH_AUTH_SOCK"])
	}
	if env["LC_ALL"] != "C" || env["GIT_TERMINAL_PROMPT"] != "0" || env["GIT_PAGER"] != "cat" || env["GIT_EDITOR"] != ":" {
		t.Errorf("fixed values missing: %v", env)
	}
	if env["GIT_CONFIG_GLOBAL"] != os.DevNull || env["GIT_NO_REPLACE_OBJECTS"] != "1" || env["GIT_GRAFT_FILE"] != os.DevNull || env["GIT_OPTIONAL_LOCKS"] != "0" {
		t.Errorf("configuration/object variables wrong: %v", env)
	}
	if env["GIT_CONFIG_KEY_0"] != "core.hooksPath" || env["GIT_CONFIG_VALUE_0"] != r.HooksDir() {
		t.Errorf("hooks path not passed explicitly: %v", env)
	}
	if s.got[0].Dir == "" || s.got[0].Timeout != time.Second {
		t.Errorf("dir/timeout not passed: %+v", s.got[0])
	}
	if len(AgentVariables()) == 0 {
		t.Error("agent variable list is empty")
	}
}

func TestArgumentRules(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	_, err := r.Run(context.Background(), Command{
		Name:     "log",
		Flags:    []string{"--oneline"},
		Options:  []Option{{Name: "--format", Value: "--upload-pack=evil"}},
		Operands: []string{"--output=x", "-rf"},
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(s.got[0].Args, " ")
	// The table of keys' options follow the engine's, so that none of the engine's can undo one.
	want := "--no-pager --literal-pathspecs --no-replace-objects --no-optional-locks log --oneline --format=--upload-pack=evil " +
		"--no-show-signature --no-ext-diff --no-textconv --submodule=short -- --output=x -rf"
	if got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	for _, c := range []Command{
		{Name: "co"},                                   // an alias, not a command
		{Name: "-c"},                                   // an option in the command's place
		{Name: "log", Flags: []string{"--x=y"}},        // a flag carrying a value
		{Name: "log", Flags: []string{"-x"}},           // not a long flag, not an engine short flag
		{Name: "log", Options: []Option{{Name: "-m"}}}, // not a long option
		{Name: "log", Options: []Option{{Name: "--a b"}}},
	} {
		if _, err := r.Run(context.Background(), c, time.Second); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
	if _, err := r.Run(context.Background(), Command{Name: "status"}, 0); err == nil {
		t.Error("zero timeout accepted")
	}
	if s.calls != 1 {
		t.Errorf("%d processes started, want only the valid one", s.calls)
	}
}

func TestHooksDirectoryIsEmptyAndOwned(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	if entries, err := os.ReadDir(r.HooksDir()); err != nil || len(entries) != 0 {
		t.Fatalf("hooks dir = %v, %v", entries, err)
	}
	if err := os.WriteFile(filepath.Join(r.HooksDir(), "pre-push"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), Command{Name: "status"}, time.Second); err == nil {
		t.Error("a non-empty hooks directory was accepted")
	}
	dir := r.HooksDir()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("hooks dir remains after Close: %v", err)
	}
}

// realRunner is a Runner on the real git, in a fresh repository.
func realRunner(t *testing.T) (*Runner, string) {
	t.Helper()
	isolate(t)
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	bin, _ = filepath.Abs(bin)
	tree := t.TempDir()
	init := exec.Command(bin, "init", "-q", tree)
	init.Env = os.Environ()
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	r, err := NewRunner(Config{Binary: bin, WorkTree: tree, Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, tree
}

func TestInheritedGitVariablesHaveNoEffect(t *testing.T) {
	r, tree := realRunner(t)
	other := t.TempDir()
	home := os.Getenv("HOME")
	cfg := filepath.Join(home, "inherited-config")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = Inherited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_DIR", filepath.Join(other, "nowhere"))
	t.Setenv("GIT_SSH_COMMAND", "/bin/false")
	t.Setenv("GIT_ASKPASS", "/bin/false")

	out, err := r.Run(context.Background(), Command{Name: "rev-parse", Flags: []string{"--show-toplevel"}}, 30*time.Second)
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("rev-parse: %v %+v %s", err, out, out.Stderr)
	}
	resolved, _ := filepath.EvalSymlinks(tree)
	if got := strings.TrimSpace(string(out.Stdout)); got != resolved {
		t.Errorf("GIT_DIR had an effect: toplevel %q, want %q", got, resolved)
	}
	out, err = r.Run(context.Background(), Command{Name: "config", Flags: []string{"--list", "--show-origin"}}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 0 || !strings.Contains(string(out.Stdout), "core.bare") || strings.Contains(string(out.Stdout), "Inherited") {
		t.Errorf("GIT_CONFIG_GLOBAL had an effect: %s", out.Stdout)
	}
}

func TestHooksDoNotRun(t *testing.T) {
	r, tree := realRunner(t)
	mark := filepath.Join(t.TempDir(), "mark")
	hook := "#!/bin/sh\ntouch '" + mark + "'\n"
	if err := os.WriteFile(filepath.Join(tree, ".git", "hooks", "pre-commit"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[user]\n\tname = T\n\temail = t@example.com\n"
	f, err := os.OpenFile(filepath.Join(tree, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(cfg)
	_ = f.Close()
	out, err := r.Run(context.Background(), Command{
		Name: "commit", Flags: []string{"--allow-empty"}, Options: []Option{{Name: "--message", Value: "m"}},
	}, 30*time.Second)
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("commit: %v %+v %s", err, out, out.Stderr)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("a hook of the repository's hooks directory ran")
	}
}

func TestLockFailsAsGitFailsAndIsNotRetried(t *testing.T) {
	r, tree := realRunner(t)
	if err := os.WriteFile(filepath.Join(tree, ".git", "index.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := r.Run(context.Background(), Command{Name: "add", Operands: []string{"f"}}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if out.ExitCode == 0 || !strings.Contains(string(out.Stderr), "index.lock") {
		t.Errorf("exit %d, stderr %q; want git's own lock failure", out.ExitCode, out.Stderr)
	}
}

func TestTimeoutIsPassedPerProcess(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	for _, d := range []time.Duration{time.Second, 3 * time.Minute} {
		if _, err := r.Run(context.Background(), Command{Name: "status"}, d); err != nil {
			t.Fatal(err)
		}
	}
	if s.got[0].Timeout != time.Second || s.got[1].Timeout != 3*time.Minute {
		t.Errorf("timeouts %v %v", s.got[0].Timeout, s.got[1].Timeout)
	}
}

func TestRevisionsAndShortFlags(t *testing.T) {
	s := &recordingStarter{}
	r, _ := newTestRunner(t, s, nil)
	id := strings.Repeat("a", 40)
	_, err := r.Run(context.Background(), Command{
		Name: "commit-tree", Flags: []string{"-z"}, Parents: []string{id}, Revisions: []string{id + ".." + "refs/heads/main"},
		Operands: []string{id},
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(s.got[0].Args[4:], " ")
	if want := "commit-tree -z -p " + id + " " + id + "..refs/heads/main -- " + id; got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	for _, c := range []Command{
		{Name: "log", Revisions: []string{"HEAD"}},
		{Name: "log", Revisions: []string{"--output=x"}},
		{Name: "log", Revisions: []string{"refs/../x"}},
		{Name: "log", Revisions: []string{"-" + id}},
		{Name: "log", Revisions: []string{"refs/heads/a b"}},
		{Name: "commit-tree", Parents: []string{"--evil"}},
	} {
		if _, err := r.Run(context.Background(), c, time.Second); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
}

func TestOperandsAreLiteralPaths(t *testing.T) {
	r, tree := realRunner(t)
	for _, f := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(tree, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(c Command) string {
		t.Helper()
		out, err := r.Run(context.Background(), c, 30*time.Second)
		if err != nil || out.ExitCode != 0 {
			t.Fatalf("%+v: %v %+v %s", c, err, out, out.Stderr)
		}
		return string(out.Stdout)
	}
	if out, err := r.Run(context.Background(), Command{Name: "add", Operands: []string{"*"}}, 30*time.Second); err != nil || out.ExitCode == 0 {
		t.Errorf("a glob matched files: %v %+v", err, out)
	}
	if got := run(Command{Name: "ls-files", Flags: []string{"-z"}}); got != "" {
		t.Errorf("a glob staged files: %q", got)
	}
	if got := run(Command{Name: "ls-files", Operands: []string{":(top)*.txt"}}); got != "" {
		t.Errorf("pathspec magic matched: %q", got)
	}
	run(Command{Name: "add", Operands: []string{"a.txt"}})
	if got := run(Command{Name: "ls-files", Flags: []string{"-z"}}); got != "a.txt\x00" {
		t.Errorf("ls-files -z = %q", got)
	}
}

func TestRevisionBeforeEndOfOptionsIsNotAPath(t *testing.T) {
	r, tree := realRunner(t)
	f, err := os.OpenFile(filepath.Join(tree, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("[user]\n\tname = T\n\temail = t@example.com\n")
	_ = f.Close()
	out, err := r.Run(context.Background(), Command{
		Name: "commit", Flags: []string{"--allow-empty"}, Options: []Option{{Name: "--message", Value: "m"}},
	}, 30*time.Second)
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("commit: %v %s", err, out.Stderr)
	}
	ref, err := r.Run(context.Background(), Command{Name: "symbolic-ref", Operands: []string{"HEAD"}}, 30*time.Second)
	if err != nil || ref.ExitCode != 0 {
		t.Fatalf("symbolic-ref: %v %s", err, ref.Stderr)
	}
	log, err := r.Run(context.Background(), Command{
		Name: "log", Flags: []string{"--oneline"}, Revisions: []string{strings.TrimSpace(string(ref.Stdout))},
	}, 30*time.Second)
	if err != nil || len(strings.Fields(string(log.Stdout))) == 0 {
		t.Errorf("log of a revision: %v %q %s", err, log.Stdout, log.Stderr)
	}
}

func TestInheritedSSHAndAskPassPrograms(t *testing.T) {
	r, _ := realRunner(t)
	dir := t.TempDir()
	mark := filepath.Join(dir, "mark")
	script := filepath.Join(dir, "marker.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+mark+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", script)
	t.Setenv("GIT_SSH", script)
	t.Setenv("GIT_ASKPASS", script)
	t.Setenv("SSH_ASKPASS", script)
	// A PATH with no ssh: git cannot start one, so only an inherited GIT_SSH_COMMAND could run.
	r.path = t.TempDir()
	out, err := r.Run(context.Background(), Command{Name: "ls-remote", Operands: []string{"ssh://example.invalid/x"}}, 30*time.Second)
	if err != nil || out.ExitCode == 0 {
		t.Fatalf("ls-remote: %v %+v", err, out)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("an inherited ssh program ran")
	}
	// A credential that needs a prompt would run GIT_ASKPASS; run credential fill under the
	// runner's own process description, with prompts off.
	r.path = os.Getenv("PATH")
	r.starter = argsStarter{inner: ExecStarter{}, args: []string{"credential", "fill"}, stdin: "protocol=https\nhost=example.invalid\n\n"}
	out, err = r.Run(context.Background(), Command{Name: "status"}, 30*time.Second)
	if err != nil || out.ExitCode == 0 {
		t.Fatalf("credential fill: %v %+v", err, out)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("an inherited askpass program ran")
	}
}

// argsStarter keeps the runner's environment and global options but swaps the command.
type argsStarter struct {
	inner Starter
	args  []string
	stdin string
}

func (a argsStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	i := 0
	for i < len(p.Args) && strings.HasPrefix(p.Args[i], "--") {
		i++
	}
	p.Args = append(append([]string{}, p.Args[:i]...), a.args...)
	p.Stdin = []byte(a.stdin)
	return a.inner.Start(ctx, p)
}

func TestExecStarterSurfacesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ExecStarter{}.Start(ctx, Process{Path: "/bin/sleep", Args: []string{"5"}, Dir: t.TempDir(), Timeout: time.Minute})
	if err == nil {
		t.Error("a cancelled context was reported as an ordinary exit")
	}
}

func TestRevisionIsNotAmbiguousWithAWorkTreeFile(t *testing.T) {
	r, tree := realRunner(t)
	f, err := os.OpenFile(filepath.Join(tree, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("[user]\n\tname = T\n\temail = t@example.com\n")
	_ = f.Close()
	run := func(c Command) Outcome {
		t.Helper()
		out, err := r.Run(context.Background(), c, 30*time.Second)
		if err != nil || out.ExitCode != 0 {
			t.Fatalf("%+v: %v %+v %s", c, err, out, out.Stderr)
		}
		return out
	}
	run(Command{Name: "commit", Flags: []string{"--allow-empty"}, Options: []Option{{Name: "--message", Value: "m"}}})
	ref := strings.TrimSpace(string(run(Command{Name: "symbolic-ref", Operands: []string{"HEAD"}}).Stdout))
	id := strings.TrimSpace(string(run(Command{Name: "for-each-ref", Options: []Option{{Name: "--format", Value: "%(objectname)"}}}).Stdout))
	// A change set can write files named after the commit id and the ref.
	if err := os.WriteFile(filepath.Join(tree, id), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tree, filepath.Dir(ref)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, ref), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rev := range []string{id, ref} {
		out := run(Command{Name: "log", Flags: []string{"--oneline"}, Revisions: []string{rev}})
		if len(strings.Fields(string(out.Stdout))) == 0 {
			t.Errorf("log %s printed nothing", rev)
		}
	}
}

func TestHashObjectWritesABlob(t *testing.T) {
	r, _ := realRunner(t)
	out, err := r.Run(context.Background(), Command{
		Name: "hash-object", Flags: []string{"-w", "--stdin", "--no-filters"}, Stdin: []byte("hello\n"),
	}, 30*time.Second)
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("hash-object: %v %+v %s", err, out, out.Stderr)
	}
	id := strings.TrimSpace(string(out.Stdout))
	chk, err := r.Run(context.Background(), Command{Name: "cat-file", Flags: []string{"-e"}, Revisions: []string{id}}, 30*time.Second)
	if err != nil || chk.ExitCode != 0 {
		t.Errorf("the blob %s was not written: %v %s", id, err, chk.Stderr)
	}
	if _, err := r.Run(context.Background(), Command{Name: "add", Flags: []string{"-w"}}, time.Second); err == nil {
		t.Error("-w accepted for add")
	}
}
