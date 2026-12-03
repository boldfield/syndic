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
	if env["GIT_CONFIG_GLOBAL"] != os.DevNull || env["GIT_NO_REPLACE_OBJECTS"] != "1" || env["GIT_OPTIONAL_LOCKS"] != "0" {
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
	want := "--no-pager --no-replace-objects --no-optional-locks log --oneline --format=--upload-pack=evil -- --output=x -rf"
	if got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	for _, c := range []Command{
		{Name: "co"},                                   // an alias, not a command
		{Name: "-c"},                                   // an option in the command's place
		{Name: "log", Flags: []string{"--x=y"}},        // a flag carrying a value
		{Name: "log", Flags: []string{"-p"}},           // not a long flag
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
