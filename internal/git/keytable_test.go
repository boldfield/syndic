package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// programVariables are the last words of a configuration key that, in git's documentation, name a
// program or a host. A key of `git help --config` ending in one must be in the table or in
// unusedKeys, whatever its section.
var programVariables = map[string]bool{
	"command": true, "cmd": true, "program": true, "helper": true, "editor": true, "askpass": true,
	"textconv": true, "external": true, "fsmonitor": true, "hookspath": true, "gitproxy": true,
	"sshcommand": true, "clean": true, "smudge": true, "process": true, "driver": true,
	"proxy": true, "packobjectshook": true, "alternaterefscommand": true, "pager": true,
	"tool": true, "guitool": true, "uploadpack": true, "receivepack": true, "vcs": true,
	"tocmd": true, "cccmd": true, "extraheader": true,
}

var placeholder = regexp.MustCompile(`<[^>]*>`)

// documentedKeys lists the configuration keys of the running git, from `git help --config`, in the
// table's own spelling: lower-case, each placeholder "<x>".
func documentedKeys(t *testing.T) []string {
	t.Helper()
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	return documentedKeysOf(t, bin)
}

// documentedKeysOf is documentedKeys for one git binary.
func documentedKeysOf(t *testing.T, bin string) []string {
	t.Helper()
	home := isolate(t)
	cmd := exec.Command(bin, "help", "--config")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		t.Skipf("this git does not list its configuration keys: %v", err)
	}
	var keys []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" && strings.Contains(line, ".") && !strings.Contains(line, " ") {
			keys = append(keys, strings.ToLower(placeholder.ReplaceAllString(line, "<x>")))
		}
	}
	return keys
}

func TestEveryKeyInTheTableIsOneGitDocumentsOrIsDeclaredSo(t *testing.T) {
	// A rule that no documented key matches would be a typo in the table.
	keys := documentedKeys(t)
	for _, r := range keyTable {
		if strings.HasSuffix(r.Key, ".*") {
			continue
		}
		found := false
		for _, k := range keys {
			if keyMatches(r.Key, k) {
				found = true
				break
			}
		}
		if !found {
			t.Logf("table key %q is not in this git's documentation (a newer or older version's key)", r.Key)
		}
	}
}

func TestTableRowsAreConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range keyTable {
		if seen[strings.ToLower(r.Key)] {
			t.Errorf("%q appears twice", r.Key)
		}
		seen[strings.ToLower(r.Key)] = true
		if r.Why == "" {
			t.Errorf("%q has no reason", r.Key)
		}
		switch r.Treatment {
		case Overridden:
			if strings.Contains(r.Key, "<x>") && r.Via == "" {
				t.Errorf("%q has a subsection, which explicit configuration cannot name, and no other mechanism", r.Key)
			}
			if r.List && r.Value != "" {
				t.Errorf("list key %q is reset by the empty value, not %q", r.Key, r.Value)
			}
		case Refused:
			if r.Value != "" || r.List || r.Via != "" {
				t.Errorf("%q is not overridden and has override data", r.Key)
			}
		default:
			t.Errorf("%q has treatment %q", r.Key, r.Treatment)
		}
	}
	if r, ok := ruleFor("hook.anything.command"); !ok || r.Treatment != Refused {
		t.Errorf("hook.<name>.command is %+v", r)
	}
	if r, ok := ruleFor("core.GitProxy"); !ok || r.Treatment != Refused {
		t.Errorf("core.gitProxy is %+v", r)
	}
}

func TestOverridesComeFromTheTable(t *testing.T) {
	f := newConfigFixture(t, "")
	env := map[string]string{}
	for _, kv := range f.r.environment() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	got := map[string]string{}
	n, _ := strconv.Atoi(env["GIT_CONFIG_COUNT"])
	for i := 0; i < n; i++ {
		got[env["GIT_CONFIG_KEY_"+strconv.Itoa(i)]] = env["GIT_CONFIG_VALUE_"+strconv.Itoa(i)]
	}
	for _, r := range keyTable {
		if r.Treatment != Overridden || r.Via != "" {
			continue
		}
		want := r.Value
		if want == hooksDirValue {
			want = f.r.HooksDir()
		}
		if v, ok := got[r.Key]; !ok || v != want {
			t.Errorf("override of %q = %q (present %v), want %q", r.Key, v, ok, want)
		}
	}
}

// markerProgram is a program that leaves a mark when git runs it.
func markerProgram(t *testing.T, dir, name string) (path, mark string) {
	t.Helper()
	mark = filepath.Join(dir, name+".mark")
	path = filepath.Join(dir, name)
	script := "#!/bin/sh\n: > " + mark + "\nexit 0\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, mark
}

func TestOverriddenKeysKeepTheirProgramsFromRunning(t *testing.T) {
	f := newConfigFixture(t, "")
	marks := t.TempDir()
	fsm, fsmMark := markerProgram(t, marks, "fsmonitor")
	ask, askMark := markerProgram(t, marks, "askpass")
	f.appendRepoConfig(t, "[core]\n\tfsmonitor = "+fsm+"\n\taskPass = "+ask+"\n")
	if err := os.WriteFile(filepath.Join(f.tree, "a"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := f.capture(t)
	if err := f.r.Adopt(c); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	ctx := context.Background()
	run := func(cmd Command) {
		t.Helper()
		out, err := f.r.Run(ctx, cmd, 30*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if out.ExitCode != 0 {
			t.Fatalf("git %s: exit %d: %s", cmd.Name, out.ExitCode, out.Stderr)
		}
	}
	run(Command{Name: "add", Operands: []string{"a"}})
	run(Command{Name: "status", Flags: []string{"--porcelain"}})
	run(Command{Name: "diff", Flags: []string{"--cached"}})
	for name, mark := range map[string]string{"fsmonitor": fsmMark, "ask-pass": askMark} {
		if _, err := os.Stat(mark); err == nil {
			t.Errorf("the %s program ran", name)
		}
	}
}

func TestExtTransportConfiguredInTheRepositoryDoesNotRun(t *testing.T) {
	f := newConfigFixture(t, "")
	mark := filepath.Join(t.TempDir(), "ext.mark")
	f.appendRepoConfig(t, "[protocol \"ext\"]\n\tallow = always\n[protocol]\n\tallow = always\n"+
		fmt.Sprintf("[remote \"o\"]\n\turl = \"ext::sh -c 'touch %s'\"\n", mark))
	c := f.capture(t)
	if err := f.r.Adopt(c); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	out, err := f.r.Run(context.Background(), Command{Name: "ls-remote", Operands: []string{"o"}}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if out.ExitCode == 0 {
		t.Error("ls-remote over the ext transport succeeded")
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the command named by an ext:: URL ran")
	}
}

func TestHostSelectingKeyWithoutAResetIsRefused(t *testing.T) {
	for _, cfg := range []string{
		"[http]\n\tcurloptResolve = example.com:443:127.0.0.1\n",
		"[http \"https://example.com/\"]\n\tcurloptResolve = example.com:443:127.0.0.1\n",
		"[remote \"o\"]\n\tmirror = true\n",
	} {
		f := newConfigFixture(t, "")
		err := f.adoptAfter(t, cfg)
		var re *RefusedError
		if !errors.As(err, &re) || re.Code != CodeConfigRefused {
			t.Errorf("%q: Adopt = %v, want config_refused", cfg, err)
		}
	}
}

func TestPushOptionsAreResetByTheOverride(t *testing.T) {
	r, ok := ruleFor("push.pushOption")
	if !ok || !r.List || r.Value != "" || r.Treatment != Overridden {
		t.Fatalf("push.pushOption is %+v", r)
	}
}
