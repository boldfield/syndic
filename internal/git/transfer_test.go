package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// xferStarter runs the plain starter and records each process; override, when set, answers
// instead of starting one.
type xferStarter struct {
	mu       sync.Mutex
	started  []Process
	override func(ctx context.Context, p Process) (Outcome, error, bool)
}

func (s *xferStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	s.mu.Lock()
	s.started = append(s.started, p)
	override := s.override
	s.mu.Unlock()
	if override != nil {
		if o, err, ok := override(ctx, p); ok {
			return o, err
		}
	}
	return ExecStarter{}.Start(ctx, p)
}

// with returns the processes that ran the git command name, the arguments after the global ones.
func (s *xferStarter) with(name string) []Process {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Process
	for _, p := range s.started {
		for _, a := range p.Args {
			if a == name {
				out = append(out, p)
				break
			}
			if !strings.HasPrefix(a, "--") {
				break
			}
		}
	}
	return out
}

func hasArg(p Process, arg string) bool {
	for _, a := range p.Args {
		if a == arg {
			return true
		}
	}
	return false
}

func hasEnv(p Process, entry string) bool {
	for _, e := range p.Env {
		if e == entry {
			return true
		}
	}
	return false
}

// transferFixture is a work tree on main with a bare repository as its remote "origin", both in
// the temporary area, and a runner on the work tree under a recording starter.
type transferFixture struct {
	t      *testing.T
	home   string
	work   string
	remote string
	r      *Runner
	rec    *xferStarter
	c1     string
}

func gitBinary(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	bin, _ = filepath.Abs(bin)
	return bin
}

// runnerOn is a runner on dir, with the operator's home in the test's temporary area.
func runnerOn(t *testing.T, home, dir string, rec *xferStarter) *Runner {
	t.Helper()
	r, err := NewRunner(Config{
		Binary: gitBinary(t), WorkTree: dir, Path: os.Getenv("PATH"), Starter: rec,
		OperatorHome: home, SystemConfig: filepath.Join(home, "gitconfig-system"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// newTransferFixture makes the fixture. The work tree has one commit, c1, which the remote does
// not have yet. repoConfig is appended to the work tree's configuration before it is captured.
func newTransferFixture(t *testing.T, repoConfig string) *transferFixture {
	t.Helper()
	home := isolate(t)
	work, remote := t.TempDir(), filepath.Join(t.TempDir(), "remote.git")
	rawGit(t, work, "init", "-q", "-b", "main", ".")
	rawGit(t, t.TempDir(), "init", "-q", "--bare", "-b", "main", remote)
	rawGit(t, work, "remote", "add", "origin", remote)
	f := &transferFixture{t: t, home: home, work: work, remote: remote, rec: &xferStarter{}}
	f.c1 = commitFile(t, work, "a.txt", "1")
	if repoConfig != "" {
		fh, err := os.OpenFile(filepath.Join(work, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fh.WriteString(repoConfig); err != nil {
			t.Fatal(err)
		}
		_ = fh.Close()
	}
	f.r = runnerOn(t, home, work, f.rec)
	adopt(t, f.r)
	return f
}

func (f *transferFixture) git(dir string, args ...string) string {
	f.t.Helper()
	return rawGit(f.t, dir, args...)
}

// plan is the plan of the work tree's main branch at tip, to the remote.
func (f *transferFixture) plan(tip string) Plan {
	return f.planTo(Endpoint(f.remote), tip)
}

func (f *transferFixture) planTo(url Endpoint, tip string) Plan {
	return Plan{
		Identity: filepath.Join(f.work, ".git"), SourceBranch: "refs/heads/main", SourceTip: tip,
		Remote: "origin", FetchURL: url, PushURL: url, DestinationRef: "refs/heads/main", HasUpstream: true,
	}
}

// remoteTip is the commit the remote's main is at, or "" when it has no main.
func (f *transferFixture) remoteTip() string {
	f.t.Helper()
	out, err := exec.Command("git", "--git-dir", f.remote, "rev-parse", "--verify", "--quiet", "refs/heads/main").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (f *transferFixture) remoteRefs() string {
	f.t.Helper()
	return f.git(f.remote, "for-each-ref", "--format=%(refname)")
}

// otherClone is another clone of the remote, where a commit is made and pushed.
func (f *transferFixture) otherClone(file string) string {
	f.t.Helper()
	dir := filepath.Join(f.t.TempDir(), "other")
	f.git(f.t.TempDir(), "clone", "-q", f.remote, dir)
	id := commitFile(f.t, dir, file, file)
	f.git(dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	return id
}

// workState is what a fetch must leave as it is: the branches, HEAD, the index and the work tree.
func (f *transferFixture) workState() string {
	f.t.Helper()
	return strings.Join([]string{
		f.git(f.work, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads"),
		f.git(f.work, "rev-parse", "HEAD"),
		f.git(f.work, "ls-files", "--stage"),
		f.git(f.work, "status", "--porcelain"),
	}, "\n--\n")
}

func (f *transferFixture) fetch(plan Plan) FetchResult {
	f.t.Helper()
	res, err := f.r.Fetch(context.Background(), plan, TrackingRefspec(plan.Remote), testTimeout)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *transferFixture) push(req PushRequest) PushResult {
	f.t.Helper()
	res, err := f.r.Push(context.Background(), req, testTimeout)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func TestFetchUpdatesTheRemoteTrackingRefsAndReportsTheAdvertisedBranches(t *testing.T) {
	f := newTransferFixture(t, "")
	f.git(f.work, "push", "-q", "origin", "main")
	before := f.fetch(f.plan(f.c1))
	if before.Status != FetchCompleted || len(before.Branches) != 1 || before.Branches[0].Commit != f.c1 {
		t.Fatalf("first fetch = %+v", before)
	}

	c2 := f.otherClone("b.txt")
	state := f.workState()
	res := f.fetch(f.plan(f.c1))
	if res.Status != FetchCompleted {
		t.Fatalf("fetch = %+v", res)
	}
	want := []AdvertisedBranch{{Ref: "refs/heads/main", Commit: c2}}
	if len(res.Branches) != 1 || res.Branches[0] != want[0] {
		t.Errorf("advertised = %+v, want %+v", res.Branches, want)
	}
	if got := f.git(f.work, "rev-parse", "refs/remotes/origin/main"); got != c2 {
		t.Errorf("refs/remotes/origin/main = %s, want %s", got, c2)
	}
	if got := f.workState(); got != state {
		t.Errorf("the branches, HEAD, index or work tree changed:\n%s\nwas\n%s", got, state)
	}
}

func TestFetchUpdatesTheRemoteTrackingRefAfterTheRemoteWasRewound(t *testing.T) {
	f := newTransferFixture(t, "")
	f.git(f.work, "push", "-q", "origin", "main")
	c2 := f.otherClone("b.txt")
	if res := f.fetch(f.plan(f.c1)); res.Status != FetchCompleted || f.git(f.work, "rev-parse", "refs/remotes/origin/main") != c2 {
		t.Fatalf("fetch after the other clone pushed = %+v", res)
	}

	// The remote's branch is moved back to c1: the tracking ref is to match it, not fast-forward.
	f.git(f.remote, "update-ref", "refs/heads/main", f.c1)
	state := f.workState()
	res := f.fetch(f.plan(f.c1))
	if res.Status != FetchCompleted {
		t.Fatalf("fetch after the rewind = %+v", res)
	}
	if len(res.Branches) != 1 || res.Branches[0] != (AdvertisedBranch{Ref: "refs/heads/main", Commit: f.c1}) {
		t.Errorf("advertised = %+v, want main at %s", res.Branches, f.c1)
	}
	if got := f.git(f.work, "rev-parse", "refs/remotes/origin/main"); got != f.c1 {
		t.Errorf("refs/remotes/origin/main = %s, want the advertised %s", got, f.c1)
	}
	if got := f.workState(); got != state {
		t.Errorf("the branches, HEAD, index or work tree changed:\n%s\nwas\n%s", got, state)
	}
}

func TestFetchHasNoUseForConfiguredRefspecsTagsPruningSubmodulesOrMaintenance(t *testing.T) {
	f := newTransferFixture(t, `[remote "origin"]
	fetch = +refs/heads/*:refs/other/*
	tagOpt = --tags
	prune = true
	pruneTags = true
[fetch]
	prune = true
	pruneTags = true
	writeCommitGraph = true
	recurseSubmodules = true
[submodule]
	recurse = true
[gc]
	auto = 1
[maintenance]
	auto = true
`)
	f.git(f.work, "push", "-q", "origin", "main")
	f.git(f.work, "tag", "v-local")
	f.git(f.work, "update-ref", "refs/remotes/origin/gone", f.c1)
	f.git(f.remote, "tag", "v-remote", f.c1)
	f.otherClone("b.txt")

	// A submodule whose own remote has a commit that nothing has fetched.
	subRemote := filepath.Join(t.TempDir(), "sub.git")
	subWork := t.TempDir()
	f.git(subWork, "init", "-q", "-b", "main", ".")
	commitFile(t, subWork, "s.txt", "s")
	f.git(t.TempDir(), "init", "-q", "--bare", "-b", "main", subRemote)
	f.git(subWork, "push", "-q", subRemote, "main")
	f.git(f.work, "-c", "protocol.file.allow=always", "submodule", "add", "-q", subRemote, "sub")
	f.git(f.work, "commit", "-q", "-m", "add the submodule")
	commitFile(t, subWork, "s2.txt", "s2")
	f.git(subWork, "push", "-q", subRemote, "main")
	subRefs := f.git(filepath.Join(f.work, "sub"), "for-each-ref")
	adopt(t, f.r)

	res := f.fetch(f.plan(f.c1))
	if res.Status != FetchCompleted {
		t.Fatalf("fetch = %+v", res)
	}
	if got := f.git(filepath.Join(f.work, "sub"), "for-each-ref"); got != subRefs {
		t.Errorf("the submodule's refs changed:\n%s\nwas\n%s", got, subRefs)
	}
	if _, err := os.Stat(filepath.Join(f.work, ".git", "FETCH_HEAD")); err == nil {
		t.Error("FETCH_HEAD was written")
	}
	refs := f.git(f.work, "for-each-ref", "--format=%(refname)")
	for _, unwanted := range []string{"refs/other/", "refs/tags/v-remote"} {
		if strings.Contains(refs, unwanted) {
			t.Errorf("%s was written:\n%s", unwanted, refs)
		}
	}
	for _, kept := range []string{"refs/tags/v-local", "refs/remotes/origin/gone", "refs/remotes/origin/main"} {
		if !strings.Contains(refs, kept) {
			t.Errorf("%s is gone:\n%s", kept, refs)
		}
	}
	for _, p := range []string{"commit-graph", "commit-graphs"} {
		if _, err := os.Stat(filepath.Join(f.work, ".git", "objects", "info", p)); err == nil {
			t.Errorf("objects/info/%s was written", p)
		}
	}
	procs := f.rec.with("fetch")
	if len(procs) == 0 {
		t.Fatal("no fetch process ran")
	}
	for _, flag := range []string{"--no-tags", "--no-prune", "--no-prune-tags", "--recurse-submodules=no", "--no-auto-maintenance", "--no-write-commit-graph", "--no-write-fetch-head", "--refmap="} {
		if !hasArg(procs[len(procs)-1], flag) {
			t.Errorf("the fetch was not given %s: %v", flag, procs[len(procs)-1].Args)
		}
	}
}

func TestFetchRefusesARefspecThatCouldWriteElsewhere(t *testing.T) {
	f := newTransferFixture(t, "")
	// The non-forcing form of the engine's own refspec is refused too: it would leave a tracking ref
	// where it was after the remote's branch was rewound.
	for _, refspec := range []string{"+refs/heads/*:refs/heads/*", "+refs/heads/*:refs/remotes/other/*", "refs/tags/*:refs/tags/*", "refs/heads/*:refs/remotes/origin/*", ""} {
		if _, err := f.r.Fetch(context.Background(), f.plan(f.c1), refspec, testTimeout); !errors.Is(err, ErrArgument) {
			t.Errorf("refspec %q: err = %v, want ErrArgument", refspec, err)
		}
	}
	if n := len(f.rec.with("fetch")) + len(f.rec.with("ls-remote")); n != 0 {
		t.Errorf("%d processes started", n)
	}
}

func TestFetchThatFailsOrIsCutShortIsReportedAsSuch(t *testing.T) {
	f := newTransferFixture(t, "")
	gone := f.fetch(f.planTo(Endpoint(filepath.Join(f.home, "no-such-remote.git")), f.c1))
	if gone.Status != FetchFailed || len(gone.Branches) != 0 || gone.ExitCode == 0 {
		t.Errorf("a remote that does not exist: %+v", gone)
	}

	f.rec.override = func(context.Context, Process) (Outcome, error, bool) {
		return Outcome{TimedOut: true, ExitCode: -1}, nil, true
	}
	if res := f.fetch(f.plan(f.c1)); res.Status != FetchInterrupted || len(res.Branches) != 0 {
		t.Errorf("a timeout: %+v", res)
	}

	ctx, cancel := context.WithCancel(context.Background())
	f.rec.override = func(ctx context.Context, _ Process) (Outcome, error, bool) {
		cancel()
		return Outcome{}, ctx.Err(), true
	}
	res, err := f.r.Fetch(ctx, f.plan(f.c1), TrackingRefspec("origin"), testTimeout)
	if err != nil || res.Status != FetchInterrupted || !errors.Is(res.Err, context.Canceled) {
		t.Errorf("the caller giving up: %+v, %v", res, err)
	}

	// Every process of the fetch, the read of the remote-tracking refs after it included. The
	// real process runs and only its containment is unconfirmed, so its output would be an answer.
	for _, command := range []string{"ls-remote", "fetch", "for-each-ref"} {
		f.rec.override = unconfirmedOn(command)
		if res := f.fetch(f.plan(f.c1)); res.Status != FetchInterrupted || !res.ContainmentUnconfirmed || len(res.Branches) != 0 {
			t.Errorf("containment unconfirmed in %s: %+v", command, res)
		}
	}

	// An unconfirmed containment outranks every other ending: a process whose wait failed, or
	// that timed out, and whose containment is unconfirmed is still cut short, never failed.
	waitFailed := errors.New("wait failed")
	for _, command := range []string{"ls-remote", "fetch"} {
		f.rec.override = func(_ context.Context, p Process) (Outcome, error, bool) {
			if hasArg(p, command) {
				return Outcome{ExitCode: -1, TimedOut: true, ContainmentUnconfirmed: true}, waitFailed, true
			}
			return Outcome{}, nil, false
		}
		res, err := f.r.Fetch(context.Background(), f.plan(f.c1), TrackingRefspec("origin"), testTimeout)
		if err != nil || res.Status != FetchInterrupted || !res.ContainmentUnconfirmed || !errors.Is(res.Err, waitFailed) || len(res.Branches) != 0 {
			t.Errorf("containment unconfirmed with a failed wait in %s: %+v, %v", command, res, err)
		}
	}

	// The read of the remote-tracking refs after the fetch: no answer is read from it, and its
	// failed wait is not the fetch failing.
	f.rec.override = unconfirmedFailingOn("for-each-ref", waitFailed)
	if res, err := f.r.Fetch(context.Background(), f.plan(f.c1), TrackingRefspec("origin"), testTimeout); err != nil || res.Status != FetchInterrupted || !res.ContainmentUnconfirmed || len(res.Branches) != 0 {
		t.Errorf("containment unconfirmed with a failed wait in for-each-ref: %+v, %v", res, err)
	}

	f.rec.override = func(_ context.Context, p Process) (Outcome, error, bool) {
		if hasArg(p, "fetch") {
			return Outcome{ExitCode: 1, Stderr: []byte("fatal: Authentication failed for 'https://example.invalid/r.git/'")}, nil, true
		}
		return Outcome{}, nil, false
	}
	if res := f.fetch(f.plan(f.c1)); res.Status != FetchFailed || !res.AuthFailed {
		t.Errorf("an authentication failure: %+v", res)
	}
}

// xferMarkerProgram writes a program that records its arguments in marker, prints stderr to standard
// error and exits with status.
func xferMarkerProgram(t *testing.T, path, marker, stderr string, status int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$@\" > '" + marker + "'\necho '" + stderr + "' >&2\nexit " + itoa(status) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestFetchRunsTheAuthorizedProgramsAndNothingMayPrompt(t *testing.T) {
	bin, marker := t.TempDir(), filepath.Join(t.TempDir(), "marker")
	ssh := filepath.Join(bin, "ssh")
	xferMarkerProgram(t, ssh, marker, "ssh: could not resolve", 255)
	helperMarker := filepath.Join(t.TempDir(), "helper-marker")
	xferMarkerProgram(t, filepath.Join(bin, "git-remote-marked"), helperMarker, "", 1)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f := newTransferFixture(t, "[core]\n\tsshCommand = "+ssh+"\n")

	if res := f.fetch(f.planTo("ssh://git@example.invalid/r.git", f.c1)); res.Status != FetchFailed {
		t.Fatalf("fetch over ssh = %+v", res)
	}
	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("the SSH command did not run: %v", err)
	}
	if !strings.Contains(string(got), "-o BatchMode=yes") {
		t.Errorf("ssh ran without batch mode: %s", got)
	}

	if res := f.fetch(f.planTo("marked://example.invalid/r", f.c1)); res.Status != FetchFailed {
		t.Fatalf("fetch through a remote helper = %+v", res)
	}
	if _, err := os.Stat(helperMarker); err != nil {
		t.Errorf("the remote helper did not run: %v", err)
	}

	for _, p := range f.rec.with("ls-remote") {
		if !hasEnv(p, "GIT_TERMINAL_PROMPT=0") || !hasEnv(p, "GCM_INTERACTIVE=never") {
			t.Errorf("a process may prompt: %v", p.Env)
		}
		for _, e := range p.Env {
			if strings.HasPrefix(e, "GIT_ASKPASS=") || strings.HasPrefix(e, "SSH_ASKPASS=") {
				t.Errorf("an ask-pass program is set: %s", e)
			}
		}
	}
}

func TestBatchSSH(t *testing.T) {
	for line, want := range map[string]string{
		"ssh":                         "ssh -o BatchMode=yes",
		"":                            "",
		"ssh -i /k":                   "ssh -o BatchMode=yes -i /k",
		"/usr/bin/ssh -F /c":          "/usr/bin/ssh -o BatchMode=yes -F /c",
		"plink -batch":                "plink -batch",
		"  ssh  ":                     "ssh -o BatchMode=yes",
		"/opt/wrap/my-ssh --flag arg": "/opt/wrap/my-ssh --flag arg",
		// The program quoted, in either style, with an escape, or joined from pieces.
		"'/odd path/ssh' -i k":        "'/odd path/ssh' -o BatchMode=yes -i k",
		"\"/odd path/ssh\" -F c":      "\"/odd path/ssh\" -o BatchMode=yes -F c",
		"/odd\\ path/ssh -i k":        "/odd\\ path/ssh -o BatchMode=yes -i k",
		"\"/odd \\\" path/ssh\" -i k": "\"/odd \\\" path/ssh\" -o BatchMode=yes -i k",
		"'ssh'":                       "'ssh' -o BatchMode=yes",
		"/usr/bin/'ssh' -i k":         "/usr/bin/'ssh' -o BatchMode=yes -i k",
		"'/odd path/plink' -batch":    "'/odd path/plink' -batch",
		// Whitespace other than a space, and an operator, end the program's word.
		"ssh\t-i\tk":            "ssh -o BatchMode=yes\t-i\tk",
		"'/odd path/ssh'\t-i k": "'/odd path/ssh' -o BatchMode=yes\t-i k",
		"\tssh \t -i k\t":       "ssh -o BatchMode=yes \t -i k",
		"ssh;echo done":         "ssh -o BatchMode=yes;echo done",
		// Assignments before the program are the shell's, and the program follows them.
		"SSH_AUTH_SOCK=/s ssh -i k": "SSH_AUTH_SOCK=/s ssh -o BatchMode=yes -i k",
		"A=1\tB='x y' ssh":          "A=1\tB='x y' ssh -o BatchMode=yes",
		"'A=1' -i k":                "'A=1' -i k",
		"1A=1 ssh":                  "1A=1 ssh",
		// What the engine cannot follow is left as it is; capture refuses it before any transfer.
		"$SSH -i k":           "$SSH -i k",
		"\"$HOME/ssh\" -i k":  "\"$HOME/ssh\" -i k",
		"'/odd path/ssh -i k": "'/odd path/ssh -i k",
		"/opt/*/ssh":          "/opt/*/ssh",
		"ssh\\":               "ssh\\",
	} {
		if got := batchSSH(line); got != want {
			t.Errorf("batchSSH(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestFetchRunsAQuotedSSHCommandInBatchMode(t *testing.T) {
	// The configured ssh is quoted, and its options are separated by tabs: it still runs, and in
	// batch mode, with the engine's option before the operator's. (A quoted path holding a space
	// is covered by TestBatchSSH: capture places each piece of such a word as a possible program,
	// and refuses the line when a piece lands in the work tree, so no transfer sees one here.)
	marker := filepath.Join(t.TempDir(), "marker")
	ssh := filepath.Join(t.TempDir(), "bin", "ssh")
	xferMarkerProgram(t, ssh, marker, "ssh: could not resolve", 255)
	f := newTransferFixture(t, "[core]\n\tsshCommand = \""+ssh+"\"\t-o\tConnectTimeout=1\n")

	if res := f.fetch(f.planTo("ssh://git@example.invalid/r.git", f.c1)); res.Status != FetchFailed {
		t.Fatalf("fetch over ssh = %+v", res)
	}
	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("the quoted SSH command did not run: %v", err)
	}
	args := strings.Fields(string(got))
	if len(args) < 4 || args[0] != "-o" || args[1] != "BatchMode=yes" || args[2] != "-o" || args[3] != "ConnectTimeout=1" {
		t.Errorf("ssh ran with %q, want batch mode first and the operator's options after", got)
	}
}

func TestPushSendsTheCommitIdNotTheBranch(t *testing.T) {
	f := newTransferFixture(t, "")
	c2 := commitFile(t, f.work, "b.txt", "2")
	tip := f.git(f.work, "rev-parse", "refs/heads/main")
	if tip != c2 {
		t.Fatalf("setup: main = %s", tip)
	}

	// The branch is at c2; the plan names c1.
	res := f.push(PushRequest{Plan: f.plan(f.c1), Evidence: PushEvidence{FetchNumber: 1, DestinationAbsent: true}})
	if res.Kind != PushPushed {
		t.Fatalf("push = %+v", res)
	}
	if got := f.remoteTip(); got != f.c1 {
		t.Errorf("the remote's main = %s, want the plan's commit %s", got, f.c1)
	}

	res = f.push(PushRequest{Plan: f.plan(c2), Evidence: PushEvidence{FetchNumber: 2, DestinationCommit: f.c1}})
	if res.Kind != PushPushed || f.remoteTip() != c2 {
		t.Errorf("second push = %+v, remote at %s", res, f.remoteTip())
	}
}

func TestPushIsRejectedByTheRemotesConditionWhenTheDestinationMoved(t *testing.T) {
	// Each case: the destination the fetch saw, what someone did to the remote since, the plan's
	// commit and what the remote must still hold.
	type scenario struct {
		name  string
		setup func(f *transferFixture, c2, c3 string) (evidence PushEvidence, tip, stays string)
	}
	for _, sc := range []scenario{
		{"created at an ancestor since the fetch", func(f *transferFixture, c2, c3 string) (PushEvidence, string, string) {
			f.git(f.work, "push", "-q", "origin", f.c1+":refs/heads/main")
			return PushEvidence{FetchNumber: 1, DestinationAbsent: true}, c3, f.c1
		}},
		{"rewound since the fetch", func(f *transferFixture, c2, c3 string) (PushEvidence, string, string) {
			f.git(f.work, "push", "-q", "origin", c2+":refs/heads/main")
			f.git(f.remote, "update-ref", "refs/heads/main", f.c1)
			return PushEvidence{FetchNumber: 1, DestinationCommit: c2}, c3, f.c1
		}},
		{"advanced since the fetch", func(f *transferFixture, c2, c3 string) (PushEvidence, string, string) {
			f.git(f.work, "push", "-q", "origin", f.c1+":refs/heads/main")
			other := f.otherClone("other.txt")
			return PushEvidence{FetchNumber: 1, DestinationCommit: f.c1}, c3, other
		}},
	} {
		t.Run(sc.name, func(t *testing.T) {
			f := newTransferFixture(t, "")
			c2 := commitFile(t, f.work, "b.txt", "2")
			c3 := commitFile(t, f.work, "c.txt", "3")
			branch := f.git(f.work, "rev-parse", "refs/heads/main")
			ev, tip, stays := sc.setup(f, c2, c3)
			res := f.push(PushRequest{Plan: f.plan(tip), Evidence: ev})
			if res.Kind != PushRejected || res.Reason == "" {
				t.Fatalf("push = %+v", res)
			}
			if got := f.remoteTip(); got != stays {
				t.Errorf("the remote's main = %s, want %s", got, stays)
			}
			if got := f.git(f.work, "rev-parse", "refs/heads/main"); got != branch {
				t.Errorf("the local branch moved: %s", got)
			}
		})
	}
}

func TestPushBehindSendsNothing(t *testing.T) {
	f := newTransferFixture(t, "")
	f.git(f.work, "push", "-q", "origin", "main")
	c2 := f.otherClone("b.txt")
	f.fetch(f.plan(f.c1))
	res := f.push(PushRequest{Plan: f.plan(f.c1), Evidence: PushEvidence{FetchNumber: 2, DestinationCommit: c2}})
	if res.Kind != PushBehind || !res.Kind.Definitive() {
		t.Fatalf("push = %+v", res)
	}
	if n := len(f.rec.with("push")); n != 0 {
		t.Errorf("%d push processes started", n)
	}
	if f.remoteTip() != c2 {
		t.Errorf("the remote moved")
	}
}

func TestPushWithoutEvidenceIsRefused(t *testing.T) {
	f := newTransferFixture(t, "")
	for name, ev := range map[string]PushEvidence{
		"no fetch":                   {DestinationAbsent: true},
		"neither commit nor absence": {FetchNumber: 1},
		"a commit and absence":       {FetchNumber: 1, DestinationAbsent: true, DestinationCommit: f.c1},
		"a bad commit":               {FetchNumber: 1, DestinationCommit: "main"},
	} {
		_, err := f.r.Push(context.Background(), PushRequest{Plan: f.plan(f.c1), Evidence: ev}, testTimeout)
		if CodeOf(err) != CodeNoEvidence {
			t.Errorf("%s: err = %v, want no_evidence", name, err)
		}
	}
	if f.remoteTip() != "" || len(f.rec.with("push")) != 0 {
		t.Error("something was sent")
	}
}

func TestPushFollowsNoTagAndEntersNoSubmodule(t *testing.T) {
	f := newTransferFixture(t, `[push]
	followTags = true
	recurseSubmodules = on-demand
	autoSetupRemote = true
	default = matching
	pushOption = ci.skip
[submodule]
	recurse = true
[remote "origin"]
	push = +refs/heads/*:refs/heads/*
`)
	f.git(f.work, "tag", "-a", "-m", "release", "v1", f.c1)
	f.git(f.work, "branch", "side", f.c1)

	// A submodule with a commit of its own that nothing has pushed.
	subRemote := filepath.Join(t.TempDir(), "sub.git")
	subWork := t.TempDir()
	f.git(subWork, "init", "-q", "-b", "main", ".")
	commitFile(t, subWork, "s.txt", "s")
	f.git(t.TempDir(), "init", "-q", "--bare", "-b", "main", subRemote)
	f.git(subWork, "push", "-q", subRemote, "main")
	f.git(f.work, "submodule", "add", "-q", subRemote, "sub")
	f.git(f.work, "commit", "-q", "-m", "add the submodule")
	subTip := commitFile(t, filepath.Join(f.work, "sub"), "s2.txt", "s2")
	f.git(f.work, "add", "sub")
	f.git(f.work, "commit", "-q", "-m", "move the submodule")
	tip := f.git(f.work, "rev-parse", "HEAD")
	// "submodule add" wrote the repository's configuration.
	adopt(t, f.r)

	res := f.push(PushRequest{Plan: f.plan(tip), Evidence: PushEvidence{FetchNumber: 1, DestinationAbsent: true}})
	if res.Kind != PushPushed {
		t.Fatalf("push = %+v", res)
	}
	if refs := f.remoteRefs(); refs != "refs/heads/main" {
		t.Errorf("the remote's refs = %q, want only refs/heads/main", refs)
	}
	if got := f.git(subRemote, "rev-parse", "main"); got == subTip {
		t.Error("the submodule's commit was pushed")
	}
	if out, err := exec.Command("git", "-C", f.work, "config", "--get", "branch.main.remote").Output(); err == nil {
		t.Errorf("an upstream was written: %s", out)
	}
	p := f.rec.with("push")
	if len(p) != 1 || !hasArg(p[0], "--recurse-submodules=no") || !hasArg(p[0], "--no-follow-tags") {
		t.Errorf("push processes = %v", p)
	}
}

// prePushHook writes a pre-push hook that lists, into marker, the directory it was run from, and
// a decoy of every other hook git could run around a push.
func prePushHook(t *testing.T, f *transferFixture, marker string, status string) {
	t.Helper()
	hooks := filepath.Join(f.work, ".git", "hooks")
	script := "#!/bin/sh\nls \"$(dirname \"$0\")\" > '" + marker + "'\nexit " + status + "\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reference-transaction", "post-update", "pre-commit"} {
		if err := os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrePushRunsOnlyWithTheFlagAndIsTheOnlyHookGiven(t *testing.T) {
	f := newTransferFixture(t, "")
	marker := filepath.Join(t.TempDir(), "marker")
	prePushHook(t, f, marker, "0")
	req := PushRequest{Plan: f.plan(f.c1), Evidence: PushEvidence{FetchNumber: 1, DestinationAbsent: true}}

	if res := f.push(req); res.Kind != PushPushed {
		t.Fatalf("push = %+v", res)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("pre-push ran without the flag")
	}

	f.git(f.remote, "update-ref", "-d", "refs/heads/main")
	req.Hooks = true
	if res := f.push(req); res.Kind != PushPushed {
		t.Fatalf("push with hooks = %+v", res)
	}
	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("pre-push did not run with the flag: %v", err)
	}
	if strings.TrimSpace(string(got)) != "pre-push" {
		t.Errorf("the hooks directory held %q, want only pre-push", got)
	}
	entries, _ := os.ReadDir(f.r.HooksDir())
	if len(entries) != 0 {
		t.Errorf("the runner's hooks directory is not empty: %v", entries)
	}
}

func TestAPrePushHookThatDeclinesSendsNothing(t *testing.T) {
	f := newTransferFixture(t, "")
	prePushHook(t, f, filepath.Join(t.TempDir(), "marker"), "1")
	res := f.push(PushRequest{Plan: f.plan(f.c1), Evidence: PushEvidence{FetchNumber: 1, DestinationAbsent: true}, Hooks: true})
	if res.Kind == PushPushed || f.remoteTip() != "" {
		t.Errorf("push = %+v, remote at %q", res, f.remoteTip())
	}
}

func TestAPrePushHookInTheWorkTreeIsRefused(t *testing.T) {
	f := newTransferFixture(t, "[core]\n\thooksPath = hooks\n")
	if err := os.MkdirAll(filepath.Join(f.work, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.work, "hooks", "pre-push"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	adopt(t, f.r)
	_, err := f.r.Push(context.Background(), PushRequest{Plan: f.plan(f.c1), Evidence: PushEvidence{FetchNumber: 1, DestinationAbsent: true}, Hooks: true}, testTimeout)
	if CodeOf(err) != CodeConfigRefused {
		t.Errorf("err = %v, want config_refused", err)
	}
	// Without the flag the hook is never run, so it is no matter.
	if res := f.push(PushRequest{Plan: f.plan(f.c1), Evidence: PushEvidence{FetchNumber: 1, DestinationAbsent: true}}); res.Kind != PushPushed {
		t.Errorf("push = %+v", res)
	}
}

func TestPushOverSSHFailsDefinitivelyOnAuthenticationAndRunsNoPrompt(t *testing.T) {
	bin, marker := t.TempDir(), filepath.Join(t.TempDir(), "marker")
	ssh := filepath.Join(bin, "ssh")
	xferMarkerProgram(t, ssh, marker, "git@example.invalid: Permission denied (publickey).", 255)
	f := newTransferFixture(t, "[core]\n\tsshCommand = "+ssh+"\n")
	res := f.push(PushRequest{Plan: f.planTo("ssh://git@example.invalid/r.git", f.c1), Evidence: PushEvidence{FetchNumber: 1, DestinationAbsent: true}})
	if res.Kind != PushAuthFailed || !res.Kind.Definitive() {
		t.Fatalf("push = %+v", res)
	}
	if got, _ := os.ReadFile(marker); !strings.Contains(string(got), "BatchMode=yes") {
		t.Errorf("ssh ran without batch mode: %s", got)
	}
}

func TestClassifyPush(t *testing.T) {
	const dest = "refs/heads/main"
	id := strings.Repeat("a", 40)
	line := func(flag, summary string) []byte {
		return []byte(flag + "\t" + id + ":" + dest + "\t" + summary + "\nDone\n")
	}
	for _, tc := range []struct {
		name string
		o    Outcome
		err  error
		want PushKind
	}{
		{"new branch", Outcome{Stdout: line("*", "[new branch]")}, nil, PushPushed},
		{"fast-forward", Outcome{Stdout: line(" ", "abc..def")}, nil, PushPushed},
		{"up to date", Outcome{Stdout: line("=", "[up to date]")}, nil, PushPushed},
		{"rejected", Outcome{ExitCode: 1, Stdout: line("!", "[rejected] (stale info)")}, nil, PushRejected},
		{"remote rejected after a timeout", Outcome{TimedOut: true, ExitCode: -1, Stdout: line("!", "[remote rejected] (failed to update ref)")}, nil, PushRejected},
		{"authentication", Outcome{ExitCode: 128, Stderr: []byte("fatal: Authentication failed for 'https://h/r'")}, nil, PushAuthFailed},
		{"prompts disabled", Outcome{ExitCode: 128, Stderr: []byte("fatal: could not read Username for 'https://h': terminal prompts disabled")}, nil, PushAuthFailed},
		{"timed out", Outcome{TimedOut: true, ExitCode: -1}, nil, PushUnknown},
		{"timed out after a success line", Outcome{TimedOut: true, ExitCode: -1, Stdout: line("*", "[new branch]")}, nil, PushUnknown},
		{"lost connection", Outcome{ExitCode: 128, Stderr: []byte("fatal: the remote end hung up unexpectedly")}, nil, PushUnknown},
		{"exit zero and no report", Outcome{}, nil, PushUnknown},
		{"output that cannot be read", Outcome{Stdout: []byte("garbage\n")}, nil, PushUnknown},
		{"success line and a failing exit", Outcome{ExitCode: 1, Stdout: line("*", "[new branch]")}, nil, PushUnknown},
		{"the process could not be waited for", Outcome{}, errors.New("wait: lost"), PushUnknown},
		{"success line with containment unconfirmed", Outcome{Stdout: line("*", "[new branch]"), ContainmentUnconfirmed: true}, nil, PushUnknown},
		{"rejection with containment unconfirmed", Outcome{ExitCode: 1, Stdout: line("!", "[rejected] (stale info)"), ContainmentUnconfirmed: true}, nil, PushUnknown},
		{"another ref's report", Outcome{Stdout: []byte("*\t" + id + ":refs/heads/other\t[new branch]\n")}, nil, PushUnknown},
	} {
		if got := classifyPush(tc.o, tc.err, dest).Kind; got != tc.want {
			t.Errorf("%s: kind = %s, want %s", tc.name, got, tc.want)
		}
	}
}

// unconfirmedOn is an override that runs every process, and reports the containment of those that
// run the git command name as not confirmed.
func unconfirmedOn(name string) func(context.Context, Process) (Outcome, error, bool) {
	return func(ctx context.Context, p Process) (Outcome, error, bool) {
		if !hasArg(p, name) {
			return Outcome{}, nil, false
		}
		o, err := ExecStarter{}.Start(ctx, p)
		o.ContainmentUnconfirmed = true
		return o, err, true
	}
}

// unconfirmedFailingOn is unconfirmedOn for a process whose wait also failed: the starter returns
// an unconfirmed containment together with err, and the process runs no further.
func unconfirmedFailingOn(name string, err error) func(context.Context, Process) (Outcome, error, bool) {
	return func(_ context.Context, p Process) (Outcome, error, bool) {
		if !hasArg(p, name) {
			return Outcome{}, nil, false
		}
		return Outcome{ExitCode: -1, ContainmentUnconfirmed: true}, err, true
	}
}

func TestPushWhoseAncestryTestIsUnconfirmedIsUnknownAndSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		override func(context.Context, Process) (Outcome, error, bool)
	}{
		{"unconfirmed", unconfirmedOn("merge-base")},
		{"unconfirmed with a failed wait", unconfirmedFailingOn("merge-base", errors.New("wait failed"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTransferFixture(t, "")
			f.git(f.work, "push", "-q", "origin", "main")
			c2 := commitFile(t, f.work, "b.txt", "2")
			f.rec.override = tc.override
			res, err := f.r.Push(context.Background(), PushRequest{Plan: f.plan(c2), Evidence: PushEvidence{FetchNumber: 1, DestinationCommit: f.c1}}, testTimeout)
			if err != nil || res.Kind != PushUnknown || res.Kind.Definitive() || !res.ContainmentUnconfirmed {
				t.Fatalf("push = %+v, %v", res, err)
			}
			if n := len(f.rec.with("push")); n != 0 {
				t.Errorf("%d push processes started", n)
			}
			if f.remoteTip() != f.c1 {
				t.Errorf("the remote moved")
			}
			if _, err := f.r.IsAncestor(context.Background(), f.c1, c2, testTimeout); !errors.Is(err, ErrContainmentUnconfirmed) {
				t.Errorf("IsAncestor: err = %v", err)
			}
		})
	}
}

func TestPushGivenUpByTheCallerIsUnknown(t *testing.T) {
	f := newTransferFixture(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	f.rec.override = func(ctx context.Context, p Process) (Outcome, error, bool) {
		if hasArg(p, "push") {
			cancel()
			return Outcome{}, ctx.Err(), true
		}
		return Outcome{}, nil, false
	}
	res, err := f.r.Push(ctx, PushRequest{Plan: f.plan(f.c1), Evidence: PushEvidence{FetchNumber: 1, DestinationAbsent: true}}, testTimeout)
	if err != nil || res.Kind != PushUnknown || !errors.Is(res.Err, context.Canceled) {
		t.Errorf("push = %+v, %v", res, err)
	}
}

func TestRecordUpstream(t *testing.T) {
	f := newTransferFixture(t, "")
	plan := f.plan(f.c1)
	plan.HasUpstream = false
	c, err := f.r.RecordUpstream(context.Background(), plan, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.r.ResolvePlan(c, &Repository{GitDir: filepath.Join(f.work, ".git"), TopLevel: f.work}, State{Branch: "refs/heads/main", Tip: f.c1}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasUpstream || got.Remote != "origin" || got.DestinationRef != "refs/heads/main" {
		t.Errorf("plan after recording = %+v", got)
	}
	// The runner runs on under the new capture.
	if _, err := f.r.IsAncestor(context.Background(), f.c1, f.c1, testTimeout); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.RecordUpstream(context.Background(), got, testTimeout); !errors.Is(err, ErrArgument) {
		t.Errorf("recording over an upstream: err = %v", err)
	}
}

func TestRecordUpstreamWithAnUnconfirmedProcessStartsNoOther(t *testing.T) {
	// The write of the configuration, the first process; and the capture after it, the second.
	for i, arg := range []string{"--replace-all", "--show-origin"} {
		want := i + 1
		t.Run(arg, func(t *testing.T) {
			f := newTransferFixture(t, "")
			plan := f.plan(f.c1)
			plan.HasUpstream = false
			before := f.r.captured
			f.rec.override = unconfirmedOn(arg)
			n := len(f.rec.started)
			c, err := f.r.RecordUpstream(context.Background(), plan, testTimeout)
			if c != nil || !errors.Is(err, ErrContainmentUnconfirmed) {
				t.Fatalf("RecordUpstream = %v, %v", c, err)
			}
			if got := len(f.rec.started) - n; got != want {
				t.Errorf("%d processes started, want %d", got, want)
			}
			if f.r.captured != before {
				t.Error("a capture was adopted")
			}
		})
	}
}

func TestIsAncestor(t *testing.T) {
	f := newTransferFixture(t, "")
	c2 := commitFile(t, f.work, "b.txt", "2")
	for _, tc := range []struct {
		a, d string
		want bool
	}{{f.c1, c2, true}, {c2, f.c1, false}, {c2, c2, true}} {
		got, err := f.r.IsAncestor(context.Background(), tc.a, tc.d, testTimeout)
		if err != nil || got != tc.want {
			t.Errorf("IsAncestor(%.7s, %.7s) = %v, %v; want %v", tc.a, tc.d, got, err, tc.want)
		}
	}
	if _, err := f.r.IsAncestor(context.Background(), "main", c2, testTimeout); !errors.Is(err, ErrArgument) {
		t.Errorf("a name: err = %v", err)
	}
	if _, err := f.r.IsAncestor(context.Background(), strings.Repeat("0", 40), c2, testTimeout); err == nil {
		t.Error("a commit the repository does not hold is an answer")
	}
}

func TestOutgoingCommits(t *testing.T) {
	f := newTransferFixture(t, "")
	c2 := commitFile(t, f.work, "b.txt", "2")
	c3 := commitFile(t, f.work, "c.txt", "3")
	ctx := context.Background()

	got, err := f.r.OutgoingCommits(ctx, c3, []string{f.c1}, testTimeout)
	want := []OutgoingCommit{{ID: c3, Subject: "add c.txt"}, {ID: c2, Subject: "add b.txt"}}
	if err != nil || got.Unknown || len(got.Commits) != 2 || got.Commits[0] != want[0] || got.Commits[1] != want[1] {
		t.Errorf("outgoing = %+v, %v; want %+v", got, err, want)
	}
	if got, err = f.r.OutgoingCommits(ctx, c3, nil, testTimeout); err != nil || len(got.Commits) != 3 {
		t.Errorf("with nothing advertised: %+v, %v", got, err)
	}
	if got, err = f.r.OutgoingCommits(ctx, c3, []string{c3}, testTimeout); err != nil || len(got.Commits) != 0 || got.Unknown {
		t.Errorf("with the source advertised: %+v, %v", got, err)
	}
	if _, err = f.r.OutgoingCommits(ctx, "main", nil, testTimeout); !errors.Is(err, ErrArgument) {
		t.Errorf("a name as the source: %v", err)
	}
	if _, err = f.r.OutgoingCommits(ctx, c3, []string{"^HEAD"}, testTimeout); !errors.Is(err, ErrArgument) {
		t.Errorf("a revision in the advertised set: %v", err)
	}

	shallow := filepath.Join(t.TempDir(), "shallow")
	f.git(t.TempDir(), "clone", "-q", "--depth", "1", "file://"+f.work, shallow)
	r := runnerOn(t, f.home, shallow, &xferStarter{})
	adopt(t, r)
	tip := f.git(shallow, "rev-parse", "HEAD")
	if got, err := r.OutgoingCommits(ctx, tip, nil, testTimeout); err != nil || !got.Unknown || len(got.Commits) != 0 {
		t.Errorf("a shallow repository: %+v, %v; want outgoing_unknown", got, err)
	}

	// The test for a shallow repository, and the listing.
	// Each alone, and with a failed wait.
	for _, command := range []string{"rev-parse", "rev-list"} {
		for _, override := range []func(context.Context, Process) (Outcome, error, bool){
			unconfirmedOn(command), unconfirmedFailingOn(command, errors.New("wait failed")),
		} {
			f.rec.override = override
			n := len(f.rec.started)
			got, err := f.r.OutgoingCommits(ctx, c3, []string{f.c1}, testTimeout)
			if err != nil || !got.ContainmentUnconfirmed || got.Unknown || len(got.Commits) != 0 {
				t.Errorf("containment unconfirmed in %s: %+v, %v", command, got, err)
			}
			if command == "rev-parse" && len(f.rec.started)-n != 1 {
				t.Errorf("%d processes started after an unconfirmed rev-parse", len(f.rec.started)-n-1)
			}
		}
	}
}
