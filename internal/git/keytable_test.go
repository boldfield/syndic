package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTableRowsAreConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range keyTable {
		k := strings.ToLower(r.Key)
		if seen[k] {
			t.Errorf("%q appears twice", r.Key)
		}
		seen[k] = true
		if r.Why == "" {
			t.Errorf("%q has no reason", r.Key)
		}
		switch r.Treatment {
		case Overridden:
			if !r.Explicit && len(r.Flags) == 0 && len(r.Env) == 0 && r.Via == "" {
				t.Errorf("%q is overridden by nothing", r.Key)
			}
			if r.List && (!r.Explicit || (r.Value != "" && (r.Value != capturedValue || r.Reset == ""))) {
				t.Errorf("list key %q is not reset by an explicit empty value", r.Key)
			}
			if r.Reset != "" && (!r.List || r.Value != capturedValue) {
				t.Errorf("%q has a reset it does not pass", r.Key)
			}
			if !r.Explicit && r.Value != "" {
				t.Errorf("%q has a value it does not pass", r.Key)
			}
		case Refused:
			if r.Explicit || r.Value != "" || r.List || r.Reset != "" || r.Flags != nil || r.Env != nil || r.Via != "" || r.Program != "" {
				t.Errorf("refused %q has override data", r.Key)
			}
		default:
			t.Errorf("%q has treatment %q", r.Key, r.Treatment)
		}
		for name := range r.Flags {
			if !commands[name] {
				t.Errorf("%q adds options to %q, which the runner does not run", r.Key, name)
			}
		}
	}
	for _, k := range []string{"hook.x.command", "hook.x.event", "hook.x.enabled", "hook.jobs", "core.GitProxy"} {
		if r, ok := ruleFor(k); !ok || r.Treatment != Refused {
			t.Errorf("%s is %+v, want refused", k, r)
		}
	}
}

// overridesOf reads the explicit configuration of an environment.
func overridesOf(env []string) map[string]string {
	m := envMap(env)
	got := map[string]string{}
	n, _ := strconv.Atoi(m["GIT_CONFIG_COUNT"])
	for i := 0; i < n; i++ {
		got[m["GIT_CONFIG_KEY_"+strconv.Itoa(i)]] = m["GIT_CONFIG_VALUE_"+strconv.Itoa(i)]
	}
	return got
}

func TestExplicitOverridesComeFromTheTable(t *testing.T) {
	f := newConfigFixture(t, "")
	plain := overridesOf(f.r.environment())
	env := envMap(f.r.environment())
	for _, r := range keyTable {
		for k, v := range r.Env {
			if env[k] != v {
				t.Errorf("%s = %q, want %q (row %q)", k, env[k], v, r.Key)
			}
		}
		if !r.Explicit || r.Value == capturedValue || strings.Contains(r.Key, "<x>") {
			continue
		}
		want := r.Value
		if want == hooksDirValue {
			want = f.r.HooksDir()
		}
		if v, ok := plain[r.Key]; !ok || v != want {
			t.Errorf("override of %q = %q (present %v), want %q", r.Key, v, ok, want)
		}
	}

	// A key with a subsection is overridden for each subsection the capture holds.
	f.appendRepoConfig(t, "[remote \"Origin\"]\n\turl = /srv/r.git\n[filter \"lfs\"]\n\tclean = x\n[http \"https://h/\"]\n\tsslVerify = true\n")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	got := overridesOf(f.r.environment())
	for k, v := range map[string]string{
		"remote.Origin.mirror": "false", "remote.Origin.proxy": "", "remote.Origin.serverOption": "",
		"filter.lfs.clean": "", "filter.lfs.smudge": "", "filter.lfs.process": "", "filter.lfs.required": "false",
		"http.https://h/.proxy": "", "http.https://h/.cookieFile": "", "http.https://h/.saveCookies": "false",
		"http.https://h/.followRedirects": "initial", "core.hooksPath": f.r.HooksDir(), "push.pushOption": "",
	} {
		if gv, ok := got[k]; !ok || gv != v {
			t.Errorf("override of %q = %q (present %v), want %q", k, gv, ok, v)
		}
	}
	if _, ok := got["remote.origin.mirror"]; ok {
		t.Error("a subsection was passed in another case than the capture's")
	}
}

func TestCommandFlagsComeFromTheTable(t *testing.T) {
	for _, name := range tableCommands() {
		c := Command{Name: name}
		if transferCommands[name] {
			c.Operands = []string{"/srv/r.git", "refs/heads/a:refs/remotes/o/a"}
		}
		args, err := c.args()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range keyTable {
			for _, fl := range r.Flags[name] {
				if !strings.Contains(" "+strings.Join(args, " ")+" ", " "+fl+" ") {
					t.Errorf("%s lacks %s (row %q): %q", name, fl, r.Key, args)
				}
			}
		}
	}
}

func TestFetchAndPushNeedARepositoryAndARefspec(t *testing.T) {
	for _, c := range []Command{
		{Name: "fetch"}, {Name: "fetch", Operands: []string{"/srv/r.git"}},
		{Name: "push"}, {Name: "push", Operands: []string{"/srv/r.git"}},
	} {
		if _, err := c.args(); err == nil {
			t.Errorf("%s %v was accepted", c.Name, c.Operands)
		}
	}
}

// A fetch, a push and an ls-remote are given a URL, never a remote's name, so git reads no
// remote's URL (the table of keys, remote.<x>.url).
func TestFetchPushAndLsRemoteNeedAURL(t *testing.T) {
	for _, c := range []Command{
		{Name: "fetch", Operands: []string{"origin", "refs/heads/a:refs/remotes/o/a"}},
		{Name: "push", Operands: []string{"origin", "refs/heads/a:refs/heads/a"}},
		{Name: "push", Operands: []string{"./r.git", "refs/heads/a:refs/heads/a"}},
		{Name: "ls-remote"}, {Name: "ls-remote", Operands: []string{"origin"}},
	} {
		if _, err := c.args(); !errors.Is(err, ErrArgument) {
			t.Errorf("%s %v: %v, want ErrArgument", c.Name, c.Operands, err)
		}
	}
	for _, c := range []Command{
		{Name: "fetch", Operands: []string{"/srv/r.git", "refs/heads/a:refs/remotes/o/a"}},
		{Name: "push", Operands: []string{"git@host:r.git", "refs/heads/a:refs/heads/a"}},
		{Name: "ls-remote", Operands: []string{"https://host/r.git"}},
	} {
		if _, err := c.args(); err != nil {
			t.Errorf("%s %v: %v", c.Name, c.Operands, err)
		}
	}
}

// A URL that the configuration would rewrite again, or that is also the name of a configured
// remote, is refused before the process starts; the URL as resolved runs.
func TestRepositoryURLTheConfigurationWouldChangeIsRefused(t *testing.T) {
	remote := newConfigFixture(t, "")
	remote.commitFile(t, "r", "r\n")
	f := newConfigFixture(t, "")
	f.appendRepoConfig(t, "[url \"/nowhere/\"]\n\tinsteadOf = /rewritten/\n[url \"/nowhere-push/\"]\n\tpushInsteadOf = /pushed/\n"+
		"[remote \"/named\"]\n\turl = "+remote.tree+"\n")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	for _, tc := range []struct {
		c   Command
		key string
	}{
		{Command{Name: "ls-remote", Operands: []string{"/rewritten/r.git"}}, "url./nowhere/.insteadof"},
		{Command{Name: "fetch", Operands: []string{"/rewritten/r.git", "refs/heads/a:refs/remotes/o/a"}}, "url./nowhere/.insteadof"},
		{Command{Name: "push", Operands: []string{"/pushed/r.git", "refs/heads/a:refs/heads/a"}}, "url./nowhere-push/.pushinsteadof"},
		{Command{Name: "ls-remote", Operands: []string{"/named"}}, "remote./named.url"},
	} {
		_, err := f.r.Run(context.Background(), tc.c, 30*time.Second)
		var re *RefusedError
		if !errors.As(err, &re) || re.Code != CodeConfigRefused || re.Key != tc.key {
			t.Errorf("%s %v: %v, want config_refused naming %s", tc.c.Name, tc.c.Operands, err, tc.key)
		}
	}
	// The URL as resolved runs.
	f.runOK(t, Command{Name: "ls-remote", Operands: []string{remote.tree}})
}

// The keys passed as their captured values take precedence over the repository's file: a file
// changed after the hash check (the window of v14 section 8) does not change the value in effect.
func TestCapturedValuesTakePrecedenceOverTheRepositoryFile(t *testing.T) {
	f := newConfigFixture(t, "[credential]\n\thelper = from-user\n")
	marks := t.TempDir()
	captured, capturedMark := markerProgram(t, marks, "captured")
	later, laterMark := markerProgram(t, marks, "later")
	f.appendRepoConfig(t, "[core]\n\tsshCommand = ssh -o captured\n[gpg]\n\tprogram = gpg-captured\n"+
		"[gpg \"ssh\"]\n\tprogram = ssh-keygen-captured\n[protocol \"ssh\"]\n\tallow = always\n[protocol]\n\tallow = user\n"+
		"[credential]\n\thelper = !"+captured+"\n")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	window := windowStarter{t: t, file: f.gitFile, inner: f.r.starter, text: "[core]\n\tsshCommand = ssh -o later\n[gpg]\n\tprogram = gpg-later\n" +
		"[gpg \"ssh\"]\n\tprogram = ssh-keygen-later\n[protocol \"ssh\"]\n\tallow = never\n[protocol]\n\tallow = always\n" +
		"[credential]\n\thelper = \n\thelper = !" + later + "\n"}
	f.r.starter = window
	for key, want := range map[string]string{
		"core.sshCommand": "ssh -o captured", "gpg.program": "gpg-captured", "gpg.ssh.program": "ssh-keygen-captured",
		"protocol.ssh.allow": "always", "protocol.allow": "user",
	} {
		out, err := f.run(t, "--get", key)
		if got := strings.TrimSpace(string(out.Stdout)); err != nil || got != want {
			t.Errorf("%s = %q (%v), want %q", key, got, err, want)
		}
	}

	// Each credential helper is passed again after the documented reset, so the one written in
	// the window is not run, and the captured one is run once. No password is given, so git asks
	// every helper; with prompts off the fill then fails.
	f.r.starter = argsStarter{inner: window, args: []string{"credential", "fill"}, stdin: "protocol=https\nhost=example.invalid\n\n"}
	if _, err := f.r.Run(context.Background(), Command{Name: "status"}, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if marked(laterMark) {
		t.Error("the credential helper written after the capture ran")
	}
	if got, _ := os.ReadFile(capturedMark); strings.Count(string(got), "get") != 1 {
		t.Errorf("the captured credential helper ran %d times, want once", strings.Count(string(got), "get"))
	}
}

// A key passed as its captured value but written without a value cannot be passed explicitly, so
// it is refused.
func TestCapturedKeyWithoutAValueIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	f.appendRepoConfig(t, "[core]\n\tsshCommand\n")
	err := f.r.Adopt(f.capture(t))
	var re *RefusedError
	if !errors.As(err, &re) || re.Code != CodeConfigRefused || re.Key != "core.sshcommand" {
		t.Errorf("Adopt: %v, want config_refused naming core.sshcommand", err)
	}
}

// windowStarter appends text to the repository's configuration file after the hash check and
// before git starts, the window of v14 section 8, and puts the file back after git ends.
type windowStarter struct {
	t     *testing.T
	file  string
	text  string
	inner Starter
}

func (w windowStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	before, err := os.ReadFile(w.file)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.file, append(append([]byte{}, before...), w.text...), 0o644); err != nil {
		w.t.Fatal(err)
	}
	defer func() {
		if err := os.WriteFile(w.file, before, 0o644); err != nil {
			w.t.Error(err)
		}
	}()
	return w.inner.Start(ctx, p)
}

// markerProgram is a program that leaves a mark when git runs it and copies its input to its
// output.
func markerProgram(t *testing.T, dir, name string) (path, mark string) {
	t.Helper()
	mark = filepath.Join(dir, name+".mark")
	path = filepath.Join(dir, name)
	script := "#!/bin/sh\necho \"$@\" >> '" + mark + "'\ncat\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, mark
}

func marked(mark string) bool {
	_, err := os.Stat(mark)
	return err == nil
}

// runOK runs c under the fixture's runner and requires success.
func (f *configFixture) runOK(t *testing.T, c Command) Outcome {
	t.Helper()
	out, err := f.r.Run(context.Background(), c, 30*time.Second)
	if err != nil {
		t.Fatalf("git %s: %v", c.Name, err)
	}
	if out.ExitCode != 0 {
		t.Fatalf("git %s: exit %d: %s", c.Name, out.ExitCode, out.Stderr)
	}
	return out
}

// Everything else git could run is off (v14 section 8): the filesystem monitor, filters, external
// diff and text conversion. Each program is first shown to run under plain git.
func TestFsmonitorFiltersExternalDiffAndTextConversionDoNotRun(t *testing.T) {
	f := newConfigFixture(t, "")
	marks := t.TempDir()
	fsm, fsmMark := markerProgram(t, marks, "fsmonitor")
	clean, cleanMark := markerProgram(t, marks, "clean")
	smudge, smudgeMark := markerProgram(t, marks, "smudge")
	ext, extMark := markerProgram(t, marks, "external")
	cmd, cmdMark := markerProgram(t, marks, "command")
	conv, convMark := markerProgram(t, marks, "textconv")
	all := map[string]string{"fsmonitor": fsmMark, "clean": cleanMark, "smudge": smudgeMark, "external diff": extMark, "diff command": cmdMark, "textconv": convMark}
	write := func(content string) {
		t.Helper()
		for _, name := range []string{"a.txt", "b.bin"} {
			if err := os.WriteFile(filepath.Join(f.tree, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	// History in which both files change, before any program is configured.
	f.commitFile(t, ".gitattributes", "*.txt filter=f diff=d\n*.bin diff=e\n")
	f.commitFile(t, "a.txt", "one\n")
	f.commitFile(t, "b.bin", "one\n")
	write("two\n")
	f.git(t, "add", "a.txt", "b.bin")
	f.git(t, "commit", "-q", "-m", "two")
	head := strings.TrimSpace(f.git(t, "rev-parse", "HEAD"))
	parent := strings.TrimSpace(f.git(t, "rev-parse", "HEAD~1"))
	f.appendRepoConfig(t, fmt.Sprintf(
		"[core]\n\tfsmonitor = %s\n[filter \"f\"]\n\tclean = %s\n\tsmudge = %s\n\trequired = true\n"+
			"[diff]\n\texternal = %s\n[diff \"d\"]\n\ttextconv = %s\n[diff \"e\"]\n\tcommand = %s\n",
		fsm, clean, smudge, ext, conv, cmd))

	// Plain git runs every one of them.
	write("three\n")
	f.git(t, "status", "--porcelain")
	f.git(t, "diff", head+"~1", head)
	f.git(t, "show", "--no-ext-diff", head)
	f.git(t, "add", "a.txt")
	f.git(t, "read-tree", "-u", "--reset", head)
	for name, m := range all {
		if !marked(m) {
			t.Fatalf("control: plain git did not run the %s program", name)
		}
		if err := os.Remove(m); err != nil {
			t.Fatal(err)
		}
	}

	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	write("four\n")
	f.runOK(t, Command{Name: "status", Flags: []string{"--porcelain"}})
	f.runOK(t, Command{Name: "diff"})
	f.runOK(t, Command{Name: "diff", Revisions: []string{parent, head}})
	f.runOK(t, Command{Name: "log", Flags: []string{"--patch"}, Revisions: []string{head}})
	f.runOK(t, Command{Name: "show", Revisions: []string{head}})
	f.runOK(t, Command{Name: "diff-tree", Flags: []string{"--patch"}, Revisions: []string{head}})
	f.runOK(t, Command{Name: "add", Operands: []string{"a.txt", "b.bin"}})
	// The only command of the runner that writes the work tree from objects; -u has no long form,
	// so the starter puts the command in place, keeping the runner's environment.
	saved := f.r.starter
	f.r.starter = argsStarter{inner: ExecStarter{}, args: []string{"read-tree", "-u", "--reset", head}}
	f.runOK(t, Command{Name: "status"})
	f.r.starter = saved
	if got, _ := os.ReadFile(filepath.Join(f.tree, "a.txt")); string(got) != "two\n" {
		t.Fatalf("read-tree -u did not write the file: %q", got)
	}
	for name, m := range all {
		if marked(m) {
			t.Errorf("the %s program ran", name)
		}
	}
}

// A signed commit: the signature verification program runs for log.showSignature under plain git,
// and not under the runner.
func TestSignatureVerificationDoesNotRun(t *testing.T) {
	f := newConfigFixture(t, "")
	marks := t.TempDir()
	verify, mark := markerProgram(t, marks, "gpg")
	f.commitFile(t, "a", "a\n")
	tree := strings.TrimSpace(f.git(t, "rev-parse", "HEAD^{tree}"))
	body := "tree " + tree + "\nauthor a <a@example.com> 1 +0000\ncommitter a <a@example.com> 1 +0000\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\n \n AAAA\n -----END PGP SIGNATURE-----\n\nsigned\n"
	cmd := filepath.Join(marks, "body")
	if err := os.WriteFile(cmd, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(f.git(t, "hash-object", "-t", "commit", "-w", cmd))
	f.appendRepoConfig(t, "[log]\n\tshowSignature = true\n[gpg]\n\tprogram = "+verify+"\n")

	f.git(t, "log", "-1", id)
	if !marked(mark) {
		t.Fatal("control: plain git did not verify the signature")
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	f.runOK(t, Command{Name: "log", Options: []Option{{Name: "--max-count", Value: "1"}}, Revisions: []string{id}})
	f.runOK(t, Command{Name: "show", Revisions: []string{id}})
	if marked(mark) {
		t.Error("the signature verification program ran")
	}
}

// A credential that needs a prompt runs the repository's ask-pass program under plain git, and
// not under the runner.
func TestAskPassDoesNotRun(t *testing.T) {
	f := newConfigFixture(t, "")
	askpass, mark := markerProgram(t, t.TempDir(), "askpass")
	f.appendRepoConfig(t, "[core]\n\taskPass = "+askpass+"\n")
	fill := func(t *testing.T, r *Runner) {
		t.Helper()
		saved := r.starter
		defer func() { r.starter = saved }()
		r.starter = argsStarter{inner: ExecStarter{}, args: []string{"credential", "fill"}, stdin: "protocol=https\nhost=example.invalid\n\n"}
		if _, err := r.Run(context.Background(), Command{Name: "status"}, 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	// Plain git: only the fixed environment, with the override taken out.
	plain, err := NewRunner(Config{Binary: f.r.binary, WorkTree: f.tree, Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = plain.Close() }()
	ctrl := argsStarter{inner: envDropStarter{drop: "core.askPass"}, args: []string{"credential", "fill"}, stdin: "protocol=https\nhost=example.invalid\n\n"}
	plain.starter = ctrl
	if _, err := plain.Run(context.Background(), Command{Name: "status"}, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if !marked(mark) {
		t.Fatal("control: git without the override did not run the ask-pass program")
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}

	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	fill(t, f.r)
	if marked(mark) {
		t.Error("the ask-pass program ran")
	}
}

// envDropStarter removes one explicit override from the environment, for a control run.
type envDropStarter struct{ drop string }

func (s envDropStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	var env []string
	idx := ""
	for _, kv := range p.Env {
		if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_CONFIG_KEY_") && v == s.drop {
			idx = strings.TrimPrefix(k, "GIT_CONFIG_KEY_")
		}
	}
	for _, kv := range p.Env {
		k, _, _ := strings.Cut(kv, "=")
		if idx != "" && (k == "GIT_CONFIG_KEY_"+idx || k == "GIT_CONFIG_VALUE_"+idx) {
			continue
		}
		env = append(env, kv)
	}
	if idx != "" {
		// An index left empty would end git's reading of the explicit configuration there; give
		// it a harmless key instead.
		env = append(env, "GIT_CONFIG_KEY_"+idx+"=syndic.test", "GIT_CONFIG_VALUE_"+idx+"=1")
	}
	p.Env = env
	return ExecStarter{}.Start(ctx, p)
}

// makeLooseObjectsIn17 writes loose objects until two land in objects/17, which is where git's
// automatic garbage collection counts; with gc.auto = 1 that is more than its threshold.
func (f *configFixture) makeLooseObjectsIn17(t *testing.T) {
	t.Helper()
	dir := filepath.Join(f.tree, ".git", "objects", "17")
	tmp := filepath.Join(t.TempDir(), "blob")
	for i := 0; ; i++ {
		if entries, _ := os.ReadDir(dir); len(entries) > 1 {
			return
		}
		if err := os.WriteFile(tmp, []byte(strconv.Itoa(i)), 0o644); err != nil {
			t.Fatal(err)
		}
		f.git(t, "hash-object", "-w", tmp)
	}
}

// Automatic maintenance and commit-graph writing are off: a commit that would start automatic
// garbage collection under plain git packs nothing, and a fetch writes no commit-graph.
// maintenance.strategy = gc keeps the control on the gc task: from git 2.52 the default strategy
// is geometric, whose automatic run does not look at gc.auto.
func TestAutomaticMaintenanceAndCommitGraphWritingAreOff(t *testing.T) {
	cfg := "[user]\n\tname = a\n\temail = a@example.com\n[gc]\n\tauto = 1\n\tautoDetach = false\n" +
		"[maintenance]\n\tauto = true\n\tstrategy = gc\n[fetch]\n\twriteCommitGraph = true\n\tunpackLimit = 1\n"
	packs := func(f *configFixture) int {
		entries, _ := os.ReadDir(filepath.Join(f.tree, ".git", "objects", "pack"))
		return len(entries)
	}

	ctl := newConfigFixture(t, "")
	ctl.appendRepoConfig(t, cfg)
	ctl.makeLooseObjectsIn17(t)
	ctl.git(t, "commit", "-q", "--allow-empty", "-m", "x")
	if packs(ctl) == 0 {
		t.Fatal("control: plain git ran no automatic maintenance")
	}

	f := newConfigFixture(t, "")
	f.commitFile(t, "a", "a\n")
	f.appendRepoConfig(t, cfg)
	f.makeLooseObjectsIn17(t)
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	f.runOK(t, Command{Name: "commit", Flags: []string{"--allow-empty"}, Options: []Option{{Name: "--message", Value: "m"}}})
	if packs(f) != 0 {
		t.Error("automatic maintenance ran")
	}

	remote := newConfigFixture(t, "")
	remote.commitFile(t, "r", "r\n")
	graph := newConfigFixture(t, "")
	graph.commitFile(t, "a", "a\n")
	graph.appendRepoConfig(t, "[fetch]\n\twriteCommitGraph = true\n\tunpackLimit = 1\n")
	graph.git(t, "fetch", remote.tree, "refs/heads/*:refs/remotes/o/*")
	if !hasCommitGraph(graph) {
		t.Fatal("control: plain git wrote no commit-graph")
	}
	f.runOK(t, Command{Name: "fetch", Operands: []string{remote.tree, "refs/heads/*:refs/remotes/o/*"}})
	if hasCommitGraph(f) {
		t.Error("a fetch wrote a commit-graph")
	}
	// The fetch's own pack is the only one, and the loose objects that would start garbage
	// collection are still loose. (Index and reverse-index files beside it vary by version.)
	matches, _ := filepath.Glob(filepath.Join(f.tree, ".git", "objects", "pack", "*.pack"))
	loose, _ := os.ReadDir(filepath.Join(f.tree, ".git", "objects", "17"))
	if len(matches) > 1 || len(loose) < 2 {
		t.Error("automatic maintenance ran after the fetch")
	}
}

// hasCommitGraph reports a commit-graph file, or a chain of them.
func hasCommitGraph(f *configFixture) bool {
	for _, name := range []string{"commit-graph", "commit-graphs"} {
		if _, err := os.Stat(filepath.Join(f.tree, ".git", "objects", "info", name)); err == nil {
			return true
		}
	}
	return false
}

// The ext transport runs a command that the URL names. A repository that allows it does not get
// it run.
func TestExtTransportConfiguredInTheRepositoryDoesNotRun(t *testing.T) {
	f := newConfigFixture(t, "")
	mark := filepath.Join(t.TempDir(), "ext.mark")
	url := "ext::sh -c touch% " + mark
	f.appendRepoConfig(t, "[protocol \"ext\"]\n\tallow = always\n[protocol]\n\tallow = always\n")
	ctl := exec.Command(f.r.binary, "ls-remote", url)
	ctl.Dir = f.tree
	ctl.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	_ = ctl.Run() // The command is not a git server; only its mark matters.
	if !marked(mark) {
		t.Fatal("control: plain git did not run the ext command")
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	out, err := f.r.Run(context.Background(), Command{Name: "ls-remote", Operands: []string{url}}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if out.ExitCode == 0 {
		t.Error("ls-remote over the ext transport succeeded")
	}
	if marked(mark) {
		t.Error("the command named by an ext:: URL ran")
	}
}

// A fetch writes only the remote-tracking refs its refspec names: the configured refspecs, tag
// following and pruning add nothing. Plain git, with the same configuration, does each.
func TestConfiguredFetchEffectsAreOverridden(t *testing.T) {
	remote := newConfigFixture(t, "")
	remote.commitFile(t, "r", "r\n")
	remote.git(t, "tag", "v1")
	main := strings.TrimSpace(remote.git(t, "symbolic-ref", "--short", "HEAD"))
	cfg := "[remote \"o\"]\n\turl = " + remote.tree + "\n\tfetch = +refs/heads/*:refs/heads/elsewhere/*\n" +
		"\ttagOpt = --tags\n\tprune = true\n\tpruneTags = true\n\tfollowRemoteHEAD = always\n" +
		"[fetch]\n\tprune = true\n\tpruneTags = true\n\trecurseSubmodules = yes\n"
	refspec := "refs/heads/*:refs/remotes/o/*"
	setup := func() *configFixture {
		f := newConfigFixture(t, "")
		f.commitFile(t, "a", "a\n")
		f.git(t, "update-ref", "refs/remotes/o/stale", strings.TrimSpace(f.git(t, "rev-parse", "HEAD")))
		f.appendRepoConfig(t, cfg)
		return f
	}

	ctl := setup()
	ctl.git(t, "fetch", "o", refspec)
	refs := ctl.git(t, "for-each-ref", "--format=%(refname)")
	for _, want := range []string{"refs/heads/elsewhere/" + main + "\n", "refs/tags/v1\n"} {
		if !strings.Contains(refs, want) {
			t.Fatalf("control: plain git did not write %s:\n%s", want, refs)
		}
	}
	if strings.Contains(refs, "refs/remotes/o/stale\n") {
		t.Fatalf("control: plain git did not prune:\n%s", refs)
	}

	f := setup()
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	if _, err := f.r.Run(context.Background(), Command{Name: "fetch", Operands: []string{"o", refspec}}, 30*time.Second); !errors.Is(err, ErrArgument) {
		t.Fatalf("a fetch of a remote's name: %v, want ErrArgument", err)
	}
	f.runOK(t, Command{Name: "fetch", Operands: []string{remote.tree, refspec}})
	refs = f.git(t, "for-each-ref", "--format=%(refname)")
	for _, bad := range []string{"refs/heads/elsewhere/", "refs/tags/v1", "refs/remotes/o/HEAD"} {
		if strings.Contains(refs, bad) {
			t.Errorf("the fetch wrote %s:\n%s", bad, refs)
		}
	}
	for _, want := range []string{"refs/remotes/o/" + main, "refs/remotes/o/stale"} {
		if !strings.Contains(refs, want+"\n") {
			t.Errorf("%s is missing after the fetch:\n%s", want, refs)
		}
	}
}

// A push sends only what its refspec names: a mirror remote, tag following and push options add
// nothing. Plain git, with the same configuration, refuses the push.
func TestConfiguredPushEffectsAreOverridden(t *testing.T) {
	remote := newConfigFixture(t, "")
	f := newConfigFixture(t, "")
	f.commitFile(t, "a", "a\n")
	f.git(t, "tag", "-a", "-m", "t", "v1")
	f.git(t, "branch", "other")
	f.appendRepoConfig(t, "[remote \"o\"]\n\turl = "+remote.tree+"\n\tmirror = true\n\tpush = refs/heads/*:refs/heads/*\n"+
		"[push]\n\tfollowTags = true\n\tpushOption = x\n\trecurseSubmodules = check\n\tautoSetupRemote = true\n")
	head := strings.TrimSpace(f.git(t, "rev-parse", "HEAD"))

	ctl := exec.Command(f.r.binary, "push", "o", head+":refs/heads/sent")
	ctl.Dir = f.tree
	ctl.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	if out, err := ctl.CombinedOutput(); err == nil {
		t.Fatalf("control: plain git pushed:\n%s", out)
	}

	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	if _, err := f.r.Run(context.Background(), Command{Name: "push", Operands: []string{"o", head + ":refs/heads/sent"}}, 30*time.Second); !errors.Is(err, ErrArgument) {
		t.Fatalf("a push to a remote's name: %v, want ErrArgument", err)
	}
	f.runOK(t, Command{Name: "push", Operands: []string{remote.tree, head + ":refs/heads/sent"}})
	refs := remote.git(t, "for-each-ref", "--format=%(refname)")
	if strings.TrimSpace(refs) != "refs/heads/sent" {
		t.Errorf("the remote holds:\n%s\nwant only refs/heads/sent", refs)
	}
}
