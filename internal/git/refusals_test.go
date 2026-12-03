package git

import (
	"errors"
	"os"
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

func (f *configFixture) adoptAfter(t *testing.T, repoConfig string) error {
	t.Helper()
	f.appendRepoConfig(t, repoConfig)
	return f.r.Adopt(f.capture(t))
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

func TestOnbranchIncludeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	inc := filepath.Join(f.home, "outside")
	if err := os.WriteFile(inc, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := f.adoptAfter(t, "[includeIf \"onbranch:feature/*\"]\n\tpath = "+inc+"\n")
	requireRefusedKey(t, err, "includeif.onbranch:feature/*.path")
}

func TestIncludeOfTrackedFileIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	tracked := filepath.Join(f.tree, "tracked.gitconfig")
	if err := os.WriteFile(tracked, []byte("[user]\n\tname = x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := f.adoptAfter(t, "[include]\n\tpath = "+tracked+"\n")
	requireRefusedKey(t, err, "include.path")
	var re *RefusedError
	errors.As(err, &re)
	if re.File != tracked {
		t.Errorf("file = %q, want %q", re.File, tracked)
	}
}

func TestIncludeOfTrackedFileThroughSymlinkOutsideTreeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	tracked := filepath.Join(f.tree, "tracked.gitconfig")
	if err := os.WriteFile(tracked, []byte("[user]\n\tname = x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.home, "link.gitconfig")
	if err := os.Symlink(tracked, link); err != nil {
		t.Fatal(err)
	}
	err := f.adoptAfter(t, "[include]\n\tpath = "+link+"\n")
	requireRefusedKey(t, err, "include.path")
}

func TestIncludeOfFileInDotGitIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "")
	inc := filepath.Join(f.tree, ".git", "extra.config")
	if err := os.WriteFile(inc, []byte("[user]\n\tname = x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.adoptAfter(t, "[include]\n\tpath = "+inc+"\n"); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
}

func TestIncludeOfFileOutsideTreeIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "")
	inc := filepath.Join(f.home, "outside")
	if err := os.WriteFile(inc, []byte("[user]\n\tname = x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.adoptAfter(t, "[include]\n\tpath = "+inc+"\n"); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
}

func TestAuthorizedProgramInWorkTreeIsRefused(t *testing.T) {
	cases := []struct{ name, config, key string }{
		{"signing program", "[gpg]\n\tprogram = {tree}/sign\n", "gpg.program"},
		{"signing program of a format", "[gpg \"ssh\"]\n\tprogram = {tree}/sign\n", "gpg.ssh.program"},
		{"ssh command", "[core]\n\tsshCommand = {tree}/ssh -o X=y\n", "core.sshcommand"},
		{"ssh command by relative path", "[core]\n\tsshCommand = ./ssh\n", "core.sshcommand"},
		{"credential helper path", "[credential]\n\thelper = {tree}/helper\n", "credential.helper"},
		{"credential helper through sh -c", "[credential]\n\thelper = !sh -c ./helper\n", "credential.helper"},
		{"credential helper through sh and a name", "[credential]\n\thelper = !sh helper\n", "credential.helper"},
		{"credential helper after an assignment", "[credential]\n\thelper = !X=1 {tree}/helper get\n", "credential.helper"},
		{"credential helper in a pipeline", "[credential]\n\thelper = !true && ./helper get\n", "credential.helper"},
		{"ssh command through sh -c", "[core]\n\tsshCommand = sh -c \"./ssh \\\"$@\\\"\" --\n", "core.sshcommand"},
		{"ssh command through env", "[core]\n\tsshCommand = env X=1 ./ssh\n", "core.sshcommand"},
		{"ssh option naming a program", "[core]\n\tsshCommand = ssh -oProxyCommand=./ssh\n", "core.sshcommand"},
		{"credential helper shell", "[credential \"https://h\"]\n\thelper = !{tree}/helper get\n", "credential.https://h.helper"},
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

func TestAuthorizedProgramOutsideTreeOrInDotGitIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "")
	outside := filepath.Join(f.home, "bin", "sign")
	inGit := filepath.Join(f.tree, ".git", "bin", "ssh")
	writeExecutable(t, outside)
	writeExecutable(t, inGit)
	cfg := "[gpg]\n\tprogram = " + outside + "\n[core]\n\tsshCommand = " + inGit + " -v\n[credential]\n\thelper = cache\n"
	if err := f.adoptAfter(t, cfg); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
}

func TestProgramFoundOnPathInWorkTreeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(f.tree, "bin", "git-credential-mine"))
	writeExecutable(t, filepath.Join(f.tree, "bin", "git-remote-mine"))
	f.r.path = filepath.Join(f.tree, "bin") + ":" + f.r.path

	err := f.adoptAfter(t, "[credential]\n\thelper = mine\n")
	requireRefusedKey(t, err, "credential.helper")
}

func TestRemoteHelperInWorkTreeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(f.tree, "bin", "git-remote-mine"))
	f.r.path = filepath.Join(f.tree, "bin") + ":" + f.r.path

	err := f.adoptAfter(t, "[remote \"origin\"]\n\turl = mine::somewhere\n")
	requireRefusedKey(t, err, "remote.origin.url")
}

func TestPrePushHookInWorkTreeIsRefused(t *testing.T) {
	f := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(f.tree, "githooks", "pre-push"))
	f.appendRepoConfig(t, "[core]\n\thooksPath = "+filepath.Join(f.tree, "githooks")+"\n")
	c := f.capture(t)
	requireRefusedKey(t, f.r.CheckPrePushHook(c), "core.hookspath")

	// Adopt alone does not run the hook, so it does not refuse.
	if err := f.r.Adopt(c); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
}

func TestPrePushHookInDotGitIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "")
	writeExecutable(t, filepath.Join(f.tree, ".git", "hooks", "pre-push"))
	if err := f.r.CheckPrePushHook(f.capture(t)); err != nil {
		t.Fatalf("CheckPrePushHook: %v", err)
	}
}

func TestKeysTheTableRefusesAreRefusedInAnyFile(t *testing.T) {
	cases := []struct{ config, key string }{
		{"[core]\n\tgitProxy = true\n", "core.gitproxy"},
		{"[hook \"x\"]\n\tcommand = true\n\tevent = pre-push\n", "hook.x.command"},
		{"[hook \"x\"]\n\tenabled = false\n", "hook.x.enabled"},
		{"[filter \"lfs\"]\n\tclean = cat\n", "filter.lfs.clean"},
		{"[filter \"lfs\"]\n\tprocess = cat\n", "filter.lfs.process"},
		{"[diff \"d\"]\n\ttextconv = cat\n", "diff.d.textconv"},
		{"[diff \"d\"]\n\tcommand = true\n", "diff.d.command"},
		{"[core]\n\talternateRefsCommand = true\n", "core.alternaterefscommand"},
		{"[remote \"o\"]\n\tvcs = mine\n", "remote.o.vcs"},
		{"[http]\n\tproxy = http://p\n", "http.proxy"},
		{"[diff]\n\texternal = true\n", "diff.external"},
		{"[trace2]\n\teventTarget = /tmp/x\n", "trace2.eventtarget"},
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

func TestHookRegisteredThroughConfigurationIsRefusedUnderEverySetting(t *testing.T) {
	f := newConfigFixture(t, "")
	f.appendRepoConfig(t, "[hook \"x\"]\n\tcommand = true\n")
	c := f.capture(t)
	requireRefusedKey(t, f.r.Adopt(c), "hook.x.command")
	// The pre-push check is the other setting; it does not lift the refusal.
	requireRefusedKey(t, f.r.CheckConfiguration(c), "hook.x.command")
}

func TestCleanConfigurationIsAccepted(t *testing.T) {
	f := newConfigFixture(t, "[user]\n\tname = Operator\n[core]\n\teditor = vim\n\tpager = less\n[pager]\n\tlog = true\n[credential]\n\thelper = cache\n")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
}
