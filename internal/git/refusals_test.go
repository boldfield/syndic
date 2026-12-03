package git

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// requireRefusedKey checks a config_refused that names key.
func requireRefusedKey(t *testing.T, err error, key string) {
	t.Helper()
	var re *RefusedError
	if !errors.As(err, &re) || re.Code != CodeConfigRefused {
		t.Fatalf("err = %v, want config_refused", err)
	}
	if !strings.EqualFold(re.Key, key) {
		t.Errorf("refused key = %q, want %q", re.Key, key)
	}
}

// adoptAfter appends to the repository's configuration file, captures, and adopts.
func (f *configFixture) adoptAfter(t *testing.T, repoConfig string) error {
	t.Helper()
	f.appendRepoConfig(t, repoConfig)
	return f.r.Adopt(f.capture(t))
}

// git runs the fixture's git in its work tree, outside the runner, under the temporary area alone.
func (f *configFixture) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command(f.r.binary, args...)
	cmd.Dir = f.tree
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + f.home, "XDG_CONFIG_HOME=" + filepath.Join(f.home, ".config"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// commitFile writes a file of the work tree and commits it, so that it is tracked.
func (f *configFixture) commitFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(f.tree, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git(t, "add", "--", name)
	f.git(t, "commit", "-q", "-m", "add "+name)
	return p
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// Branch, acceptance: an onbranch include is config_refused.
func TestOnbranchIncludeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	inc := filepath.Join(f.home, "outside")
	if err := os.WriteFile(inc, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := f.adoptAfter(t, "[includeIf \"onbranch:feature/*\"]\n\tpath = "+inc+"\n")
	requireRefusedKey(t, err, "includeif.onbranch:feature/*.path")
}

// Branch, acceptance: an include of a tracked file is config_refused.
func TestIncludeOfTrackedFileIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	tracked := f.commitFile(t, "tracked.gitconfig", "[user]\n\tname = x\n")
	err := f.adoptAfter(t, "[include]\n\tpath = "+tracked+"\n")
	requireRefusedKey(t, err, "include.path")
	var re *RefusedError
	if errors.As(err, &re) && re.File != tracked {
		t.Errorf("file = %q, want %q", re.File, tracked)
	}
}

// Branch, acceptance: an include of a tracked file through a symbolic link outside the work tree
// is config_refused.
func TestIncludeOfTrackedFileThroughSymlinkOutsideTreeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	tracked := f.commitFile(t, "tracked.gitconfig", "[user]\n\tname = x\n")
	link := filepath.Join(f.home, "link.gitconfig")
	if err := os.Symlink(tracked, link); err != nil {
		t.Fatal(err)
	}
	err := f.adoptAfter(t, "[include]\n\tpath = "+link+"\n")
	requireRefusedKey(t, err, "include.path")
}

func TestIncludeRelativeToTheRepositoryFileThatLeadsIntoTheTreeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	f.commitFile(t, "conf/extra", "[user]\n\tname = x\n")
	// A relative include is taken from the directory of the file that holds it: .git/.
	requireRefusedKey(t, f.adoptAfter(t, "[include]\n\tpath = ../conf/extra\n"), "include.path")
}

func TestIncludeOfFileInDotGitOrOutsideTheTreeIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "")
	inGit := filepath.Join(f.tree, ".git", "extra.config")
	outside := filepath.Join(f.home, "outside")
	for _, p := range []string{inGit, outside} {
		if err := os.WriteFile(p, []byte("[user]\n\tname = x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.adoptAfter(t, "[include]\n\tpath = "+inGit+"\n\tpath = "+outside+"\n"); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
}

// Branch, acceptance: a signing program, an SSH command and a credential helper located in the
// work tree are config_refused, also when a shell runs them by another program.
func TestAuthorizedProgramInWorkTreeIsRefused(t *testing.T) {
	cases := []struct{ name, config, key string }{
		{"signing program", "[gpg]\n\tprogram = {tree}/sign\n", "gpg.program"},
		{"signing program by relative path", "[gpg]\n\tprogram = ./sign\n", "gpg.program"},
		{"signing program of a format", "[gpg \"ssh\"]\n\tprogram = {tree}/sign\n", "gpg.ssh.program"},
		{"ssh command", "[core]\n\tsshCommand = {tree}/ssh -o X=y\n", "core.sshcommand"},
		{"ssh command by relative path", "[core]\n\tsshCommand = ./ssh\n", "core.sshcommand"},
		{"ssh command through sh -c", "[core]\n\tsshCommand = sh -c ./ssh\n", "core.sshcommand"},
		{"ssh command through env", "[core]\n\tsshCommand = env X=1 ./ssh\n", "core.sshcommand"},
		{"ssh command naming a script of an interpreter", "[core]\n\tsshCommand = sh ssh\n", "core.sshcommand"},
		{"ssh option naming a program", "[core]\n\tsshCommand = ssh -oProxyCommand=./ssh\n", "core.sshcommand"},
		{"ssh option quoting a command line", "[core]\n\tsshCommand = ssh -o 'ProxyCommand sh -c ./ssh'\n", "core.sshcommand"},
		{"ssh command with an expansion", "[core]\n\tsshCommand = sh -c './ssh \"$@\"' --\n", "core.sshcommand"},
		{"ssh command with a change of directory", "[core]\n\tsshCommand = cd sub && ../ssh\n", "core.sshcommand"},
		{"ssh command with a pattern", "[core]\n\tsshCommand = ./ss?\n", "core.sshcommand"},
		{"ssh command joined from quotes", "[core]\n\tsshCommand = \"./s\"'sh'\n", "core.sshcommand"},
		{"credential helper path", "[credential]\n\thelper = {tree}/helper\n", "credential.helper"},
		{"credential helper shell", "[credential \"https://h\"]\n\thelper = !{tree}/helper get\n", "credential.https://h.helper"},
		{"credential helper through sh -c", "[credential]\n\thelper = !sh -c ./helper\n", "credential.helper"},
		{"credential helper through sh and a name", "[credential]\n\thelper = !sh helper\n", "credential.helper"},
		{"credential helper after an assignment", "[credential]\n\thelper = !X=1 {tree}/helper get\n", "credential.helper"},
		{"credential helper in a list", "[credential]\n\thelper = !true && ./helper get\n", "credential.helper"},
		{"credential helper through eval", "[credential]\n\thelper = !eval './helper get'\n", "credential.helper"},
		{"credential helper with a substitution", "[credential]\n\thelper = !`echo ./helper`\n", "credential.helper"},
		{"credential helper with a function", "[credential]\n\thelper = !f() { ./helper; }; f\n", "credential.helper"},
		{"credential helper's arguments", "[credential]\n\thelper = store --file=./helper\n", "credential.helper"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newConfigFixture(t, "")
			for _, n := range []string{"sign", "ssh", "helper"} {
				writeExecutable(t, filepath.Join(f.tree, n))
			}
			err := f.adoptAfter(t, strings.ReplaceAll(tc.config, "{tree}", f.tree))
			requireRefusedKey(t, err, tc.key)
		})
	}
}

func TestAuthorizedProgramInOperatorFileIsRefusedWhenInTheTree(t *testing.T) {
	f := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(f.tree, "ssh"))
	if err := os.WriteFile(filepath.Join(f.home, ".gitconfig"), []byte("[core]\n\tsshCommand = "+f.tree+"/ssh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireRefusedKey(t, f.r.Adopt(f.capture(t)), "core.sshcommand")
}

func TestAuthorizedProgramOutsideTreeOrInDotGitIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "")
	outside := filepath.Join(f.home, "bin", "sign")
	inGit := filepath.Join(f.tree, ".git", "bin", "ssh")
	writeExecutable(t, outside)
	writeExecutable(t, inGit)
	cfg := "[gpg]\n\tprogram = " + outside + "\n" +
		"[core]\n\tsshCommand = " + inGit + " -i ~/.ssh/id_x -o IdentitiesOnly=yes\n" +
		"[credential]\n\thelper = \n\thelper = cache --timeout=3600\n\thelper = !/usr/bin/gh auth git-credential\n"
	if err := f.adoptAfter(t, cfg); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
}

func TestProgramFoundOnPathInWorkTreeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(f.tree, "bin", "git-credential-mine"))
	writeExecutable(t, filepath.Join(f.tree, "bin", "mysign"))
	f.r.path = filepath.Join(f.tree, "bin") + string(os.PathListSeparator) + f.r.path

	requireRefusedKey(t, f.adoptAfter(t, "[credential]\n\thelper = mine\n"), "credential.helper")
	g := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(g.tree, "bin", "mysign"))
	g.r.path = filepath.Join(g.tree, "bin") + string(os.PathListSeparator) + g.r.path
	requireRefusedKey(t, g.adoptAfter(t, "[gpg]\n\tprogram = mysign\n"), "gpg.program")
}

func TestRemoteHelperInWorkTreeIsRefused(t *testing.T) {
	for _, cfg := range []string{
		"[remote \"origin\"]\n\turl = mine::somewhere\n",
		"[remote \"origin\"]\n\turl = https://h/r\n\tpushurl = mine://h/r\n",
		"[url \"mine::\"]\n\tinsteadOf = https://h/\n",
	} {
		f := newConfigFixture(t, "")
		writeExecutable(t, filepath.Join(f.tree, "bin", "git-remote-mine"))
		f.r.path = filepath.Join(f.tree, "bin") + string(os.PathListSeparator) + f.r.path
		err := f.adoptAfter(t, cfg)
		var re *RefusedError
		if !errors.As(err, &re) || re.Code != CodeConfigRefused || !strings.HasSuffix(re.File, "git-remote-mine") {
			t.Errorf("%q: Adopt = %v, want config_refused for the helper", cfg, err)
		}
	}
}

func TestPrePushHookInWorkTreeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(f.tree, "githooks", "pre-push"))
	f.appendRepoConfig(t, "[core]\n\thooksPath = githooks\n")
	c := f.capture(t)
	requireRefusedKey(t, f.r.CheckPrePushHook(c), "core.hookspath")

	// The hook of .git/hooks, as a symbolic link into the work tree.
	g := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(g.tree, "hook"))
	if err := os.Symlink(filepath.Join(g.tree, "hook"), filepath.Join(g.tree, ".git", "hooks", "pre-push")); err != nil {
		t.Fatal(err)
	}
	var re *RefusedError
	if err := g.r.CheckPrePushHook(g.capture(t)); !errors.As(err, &re) || re.Code != CodeConfigRefused {
		t.Errorf("CheckPrePushHook = %v, want config_refused", err)
	}
}

func TestPrePushHookInDotGitIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(f.tree, ".git", "hooks", "pre-push"))
	if err := f.r.CheckPrePushHook(f.capture(t)); err != nil {
		t.Fatalf("CheckPrePushHook: %v", err)
	}
}

// Branch, acceptance: core.gitProxy and a hook registered through configuration are
// config_refused; so is every other key the table refuses, in any file.
func TestKeysTheTableRefusesAreRefusedInAnyFile(t *testing.T) {
	cases := []struct{ config, key string }{
		{"[core]\n\tgitProxy = true\n", "core.gitproxy"},
		{"[core]\n\tgitProxy = \"proxy for example.com\"\n", "core.gitproxy"},
		{"[hook \"x\"]\n\tcommand = true\n\tevent = reference-transaction\n", "hook.x.command"},
		{"[hook \"x\"]\n\tevent = pre-push\n\tcommand = true\n", "hook.x.event"},
		{"[hook \"x\"]\n\tenabled = false\n", "hook.x.enabled"},
		{"[core]\n\talternateRefsCommand = true\n", "core.alternaterefscommand"},
		{"[remote \"o\"]\n\tvcs = mine\n", "remote.o.vcs"},
		{"[remote \"o\"]\n\tuploadpack = ./x\n", "remote.o.uploadpack"},
		{"[remote \"o\"]\n\treceivepack = ./x\n", "remote.o.receivepack"},
		{"[http \"https://h/\"]\n\textraHeader = X: y\n", "http.https://h/.extraheader"},
		{"[http \"https://h/\"]\n\tcurloptResolve = h:443:127.0.0.1\n", "http.https://h/.curloptresolve"},
		{"[fetch]\n\tbundleURI = https://elsewhere/b\n", "fetch.bundleuri"},
		{"[promisor]\n\tacceptFromServerUrl = https://*\n", "promisor.acceptfromserverurl"},
		{"[gpg \"ssh\"]\n\tdefaultKeyCommand = ssh-add -L\n", "gpg.ssh.defaultkeycommand"},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			// In the repository's file, and in the operator's.
			f := newConfigFixture(t, "")
			requireRefusedKey(t, f.adoptAfter(t, tc.config), tc.key)
			g := newConfigFixture(t, tc.config)
			requireRefusedKey(t, g.r.Adopt(g.capture(t)), tc.key)
		})
	}
}

// Branch, acceptance: a hook registered through configuration, for reference-transaction and for
// pre-push, is config_refused with push_hooks either way: the pre-push check of push_hooks = true
// does not lift the refusal.
func TestHookRegisteredThroughConfigurationIsRefusedUnderEverySetting(t *testing.T) {
	for _, event := range []string{"reference-transaction", "pre-push"} {
		f := newConfigFixture(t, "")
		f.appendRepoConfig(t, "[hook \"x\"]\n\tcommand = true\n\tevent = "+event+"\n")
		c := f.capture(t)
		requireRefusedKey(t, f.r.Adopt(c), "hook.x.command")
		if err := f.r.CheckPrePushHook(c); err != nil {
			t.Fatalf("CheckPrePushHook: %v", err)
		}
		requireRefusedKey(t, f.r.CheckConfiguration(c), "hook.x.command")
	}
}

func TestRefusedAdoptLeavesTheRunnerAsItWas(t *testing.T) {
	f := newConfigFixture(t, "")
	f.appendRepoConfig(t, "[core]\n\tgitProxy = true\n")
	requireRefusedKey(t, f.r.Adopt(f.capture(t)), "core.gitproxy")
	if f.r.captured != nil || f.r.operationFile != "" {
		t.Error("a refused capture was adopted")
	}
}

func TestCleanConfigurationIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "[user]\n\tname = Operator\n[core]\n\teditor = vim\n\tpager = less\n[pager]\n\tlog = true\n"+
		"[credential]\n\thelper = cache\n[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n\tprocess = git-lfs filter-process\n\trequired = true\n"+
		"[diff \"d\"]\n\ttextconv = cat\n[trace2]\n\teventTarget = /tmp/x\n")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
}

func TestShellWords(t *testing.T) {
	cases := []struct {
		line string
		want []string // nil: cannot be followed
	}{
		{"ssh -i key", []string{"ssh", "-i", "key"}},
		{"a=b c", []string{"a=b", "b", "c"}},
		{"-oX=y", []string{"-oX=y", "y", "X=y"}},
		{`"a b"'c'`, []string{"a bc", "a", "bc"}},
		{"x;y|z&&w", []string{"x", "y", "z", "w"}},
		{"echo $HOME", nil},
		{"echo `x`", nil},
		{`echo "\x"`, nil},
		{"ls *", nil},
		{"cd /tmp", nil},
		{"a # b", nil},
		{"'unclosed", nil},
	}
	for _, tc := range cases {
		got, ok := shellWords(tc.line, 0)
		if tc.want == nil {
			if ok {
				t.Errorf("%q: %q, want it refused as unreadable", tc.line, got)
			}
			continue
		}
		if !ok || strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%q: %q %v, want %q", tc.line, got, ok, tc.want)
		}
	}
}

func TestRemoteHelperName(t *testing.T) {
	for url, want := range map[string]string{
		"mine::x": "mine", "persistent-https://h/r": "persistent-https", "https://h/r": "", "ssh://h/r": "",
		"git@h:r": "", "/srv/r.git": "", "file:///srv/r": "", "ext::sh -c x": "", "C:/r": "",
	} {
		if got := remoteHelperName(url); got != want {
			t.Errorf("remoteHelperName(%q) = %q, want %q", url, got, want)
		}
	}
}
