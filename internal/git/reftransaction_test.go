package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// needTransactionGit skips a test that needs the symref commands of git's transaction, which the
// minimum version has and an older git on a developer's machine does not.
func needTransactionGit(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("git", "update-ref", "--stdin", "--no-deref")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdin = strings.NewReader("start\nsymref-verify HEAD\nprepare\n")
	out, _ := cmd.CombinedOutput()
	if strings.Contains(string(out), "unknown command") {
		t.Skip("this git has no symref commands in update-ref --stdin")
	}
}

// txRepo is a repository with main at c1, another branch other at c1, and a commit object next that
// is on no branch.
type txRepo struct {
	r           *Runner
	dir         string
	c1, c2      string
	next, next2 string
}

func newTxRepo(t *testing.T) txRepo {
	t.Helper()
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	x := txRepo{r: r, dir: dir}
	x.c1 = commitFile(t, dir, "a.txt", "1")
	x.c2 = commitFile(t, dir, "b.txt", "2")
	rawGit(t, dir, "reset", "-q", "--hard", x.c1)
	rawGit(t, dir, "branch", "other", x.c1)
	tree := rawGit(t, dir, "rev-parse", x.c1+"^{tree}")
	x.next = rawGit(t, dir, "commit-tree", tree, "-p", x.c1, "-m", "next")
	x.next2 = rawGit(t, dir, "commit-tree", tree, "-p", x.c1, "-m", "next two")
	adopt(t, r)
	return x
}

func (x txRepo) ref(t *testing.T, name string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", name)
	cmd.Dir = x.dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (x txRepo) head(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("git", "symbolic-ref", "--quiet", "--no-recurse", "HEAD")
	cmd.Dir = x.dir
	out, _ := cmd.Output()
	return strings.TrimSpace(string(out))
}

func (x txRepo) lockFiles(t *testing.T) []string {
	t.Helper()
	var found []string
	_ = filepath.Walk(filepath.Join(x.dir, ".git"), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(p, ".lock") {
			found = append(found, p)
		}
		return nil
	})
	return found
}

func (x txRepo) movePlan() RefPlan {
	return RefPlan{Case: MoveCheckedOutBranch, Branch: "refs/heads/main", Parent: x.c1, Commit: x.next}
}

func (x txRepo) newBranchPlan() RefPlan {
	return RefPlan{Case: NewBranchFromBranch, Branch: "refs/heads/main", Parent: x.c1, NewRef: "refs/heads/made", Commit: x.next}
}

func (x txRepo) detachedPlan() RefPlan {
	return RefPlan{Case: NewBranchFromDetached, Parent: x.c1, NewRef: "refs/heads/made", Commit: x.next}
}

// branchPlan is the plan of a /branch with a branch checked out: the commit is the parent.
func (x txRepo) branchPlan() RefPlan {
	return RefPlan{Case: NewBranchFromBranch, Branch: "refs/heads/main", Parent: x.c1, NewRef: "refs/heads/made", Commit: x.c1}
}

// branchDetachedPlan is the plan of a /branch with HEAD detached.
func (x txRepo) branchDetachedPlan() RefPlan {
	return RefPlan{Case: NewBranchFromDetached, Parent: x.c1, NewRef: "refs/heads/made", Commit: x.c1}
}

// otherWorkTree adds a work tree of the repository whose HEAD names the new branch third, and
// returns its directory.
func (x txRepo) otherWorkTree(t *testing.T) string {
	t.Helper()
	wt := filepath.Join(t.TempDir(), "wt")
	rawGit(t, x.dir, "worktree", "add", "-q", "-b", "third", wt)
	return wt
}

func (x txRepo) run(t *testing.T, plan RefPlan) TransactionResult {
	t.Helper()
	res, err := x.r.RunRefTransaction(context.Background(), plan, testTimeout)
	if err != nil {
		t.Fatalf("RunRefTransaction: %v", err)
	}
	return res
}

// points records the order of the test points and lets a test act at each.
type points struct {
	order []string
	at    map[string]func(Session)
}

func (p *points) install(x txRepo) {
	x.r.points = transactionPoints{
		afterCheck:     p.hook("check"),
		afterPrepared:  p.hook("prepared"),
		afterPublished: p.hook("published"),
	}
}

func (p *points) hook(name string) func(Session) {
	return func(s Session) {
		p.order = append(p.order, name)
		if f := p.at[name]; f != nil {
			f(s)
		}
	}
}

func wantPoints(t *testing.T, p *points, want ...string) {
	t.Helper()
	if strings.Join(p.order, ",") != strings.Join(want, ",") {
		t.Errorf("test points ran %v, want %v", p.order, want)
	}
}

func TestMoveBranchPublishes(t *testing.T) {
	x := newTxRepo(t)
	p := &points{}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingPublished || res.Failure != FailureNone {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/main"); got != x.next {
		t.Errorf("main at %s, want %s", got, x.next)
	}
	if x.head(t) != "refs/heads/main" {
		t.Errorf("HEAD names %q", x.head(t))
	}
	wantPoints(t, p, "check", "prepared", "published")
	if len(res.Check) != 1 || res.Check[0].Result != ReadExpected {
		t.Errorf("check %+v", res.Check)
	}
	if l := x.lockFiles(t); len(l) != 0 {
		t.Errorf("lock files left: %v", l)
	}
}

func TestMoveBranchCheckDiffers(t *testing.T) {
	t.Run("HEAD repointed to another branch at the same commit", func(t *testing.T) {
		x := newTxRepo(t)
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
		res := x.run(t, x.movePlan())
		if res.Ending != EndingRefused || res.Failure != FailureCheckDiffers {
			t.Fatalf("result %+v", res)
		}
		if res.Check[0].Found != "refs/heads/other" {
			t.Errorf("found %q", res.Check[0].Found)
		}
		if x.ref(t, "refs/heads/main") != x.c1 || x.ref(t, "refs/heads/other") != x.c1 {
			t.Error("a ref changed")
		}
	})
	t.Run("HEAD detached", func(t *testing.T) {
		x := newTxRepo(t)
		rawGit(t, x.dir, "checkout", "-q", "--detach")
		res := x.run(t, x.movePlan())
		if res.Ending != EndingRefused || res.Failure != FailureCheckDiffers {
			t.Fatalf("result %+v", res)
		}
	})
}

func TestNoProcessBeyondTheTransactionBeforePrepare(t *testing.T) {
	x := newTxRepo(t)
	rs := &recordingSessionStarter{inner: ExecStarter{}}
	x.r.starter = rs
	p := &points{at: map[string]func(Session){}}
	p.install(x)
	p.at["check"] = func(Session) { rs.markPoint("check") }
	res := x.run(t, x.movePlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	// The processes that ran between the check's last read and the request to prepare: none.
	if got := rs.startsAfter("check"); got != 0 {
		t.Errorf("%d processes started after the check", got)
	}
	if rs.sessions != 1 {
		t.Errorf("%d transaction processes, want one", rs.sessions)
	}
}

// recordingSessionStarter counts the processes started, and how many after a mark.
type recordingSessionStarter struct {
	inner    ExecStarter
	mu       sync.Mutex
	started  int
	sessions int
	marks    map[string]int
}

func (s *recordingSessionStarter) markPoint(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.marks == nil {
		s.marks = map[string]int{}
	}
	s.marks[name] = s.started
}

func (s *recordingSessionStarter) startsAfter(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started - s.marks[name]
}

func (s *recordingSessionStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	s.mu.Lock()
	s.started++
	s.mu.Unlock()
	return s.inner.Start(ctx, p)
}

func (s *recordingSessionStarter) StartSession(ctx context.Context, p Process) (Session, error) {
	s.mu.Lock()
	s.started++
	s.sessions++
	s.mu.Unlock()
	return s.inner.StartSession(ctx, p)
}

func TestMoveBranchMovedBeforePreparation(t *testing.T) {
	x := newTxRepo(t)
	p := &points{at: map[string]func(Session){
		"check": func(Session) { rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2) },
	}}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
		t.Fatalf("result %+v", res)
	}
	if res.Message == "" {
		t.Error("git's message was not kept")
	}
	if got := x.ref(t, "refs/heads/main"); got != x.c2 {
		t.Errorf("main at %s: the other process's change was not left in place", got)
	}
	wantPoints(t, p, "check")
	if l := x.lockFiles(t); len(l) != 0 {
		t.Errorf("lock files left: %v", l)
	}
}

func TestMoveBranchHeadRepointedAfterCheck(t *testing.T) {
	for name, cmd := range map[string][]string{
		"symbolic-ref":  {"symbolic-ref", "HEAD", "refs/heads/other"},
		"switch detach": {"switch", "--detach"},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTxRepo(t)
			p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, x.dir, cmd...) }}}
			p.install(x)
			res := x.run(t, x.movePlan())
			if res.Ending != EndingPublished {
				t.Fatalf("result %+v", res)
			}
			if got := x.ref(t, "refs/heads/main"); got != x.next {
				t.Errorf("main at %s: the commit is published on the branch the transaction found", got)
			}
		})
	}
}

func TestPreparedBranchIsProtected(t *testing.T) {
	x := newTxRepo(t)
	p := &points{at: map[string]func(Session){"prepared": func(Session) {
		failing(t, x.dir, "-c", "core.filesRefLockTimeout=0", "update-ref", "refs/heads/main", x.c2)
		if got := x.ref(t, "refs/heads/main"); got != x.c1 {
			t.Errorf("while prepared, main at %s after the competing update-ref failed", got)
		}
		failing(t, x.dir, "-c", "core.filesRefLockTimeout=0", "symbolic-ref", "HEAD", "refs/heads/other")
		if got := x.head(t); got != "refs/heads/main" {
			t.Errorf("while prepared, HEAD names %q after the competing symbolic-ref failed", got)
		}
	}}}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/main"); got != x.next {
		t.Errorf("main at %s", got)
	}
	if x.head(t) != "refs/heads/main" {
		t.Errorf("HEAD names %q", x.head(t))
	}
}

func TestInputClosedPublishesNothing(t *testing.T) {
	for _, at := range []string{"check", "prepared"} {
		t.Run(at, func(t *testing.T) {
			x := newTxRepo(t)
			p := &points{at: map[string]func(Session){at: func(s Session) { _ = s.CloseInput() }}}
			p.install(x)
			res := x.run(t, x.movePlan())
			if res.Ending != EndingRefused {
				t.Fatalf("result %+v", res)
			}
			if got := x.ref(t, "refs/heads/main"); got != x.c1 {
				t.Errorf("main at %s: something was published", got)
			}
			if l := x.lockFiles(t); len(l) != 0 {
				t.Errorf("a process whose input was closed left lock files: %v", l)
			}
			if at == "check" {
				wantPoints(t, p, "check")
			} else {
				wantPoints(t, p, "check", "prepared")
			}
		})
	}
}

func TestKilledAfterPreparationIsInterrupted(t *testing.T) {
	x := newTxRepo(t)
	p := &points{at: map[string]func(Session){"prepared": func(s Session) { s.Kill(); _, _ = s.End() }}}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailureInterrupted {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/main"); got != x.c1 {
		t.Errorf("main at %s", got)
	}
	if len(x.lockFiles(t)) == 0 {
		t.Log("no lock file was left behind by the killed process")
	}
}

func TestLockFileOnTheBranchFailsPreparation(t *testing.T) {
	x := newTxRepo(t)
	lock := filepath.Join(x.dir, ".git", "refs", "heads", "main.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed || res.Message == "" {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/main"); got != x.c1 {
		t.Errorf("main at %s", got)
	}
}

func TestMissingObjectFailsPreparation(t *testing.T) {
	x := newTxRepo(t)
	plan := x.movePlan()
	plan.Commit = "0123456789abcdef0123456789abcdef01234567"
	res := x.run(t, plan)
	if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/main"); got != x.c1 {
		t.Errorf("main at %s", got)
	}
}

// failingReads makes every read fail, with the exit of a git that could not read.
type failingReads struct{ ExecStarter }

func (failingReads) Start(_ context.Context, p Process) (Outcome, error) {
	return Outcome{ExitCode: 128, Stderr: []byte("fatal: could not read")}, nil
}

func TestCheckReadFailureIsNotADifference(t *testing.T) {
	for name, plan := range map[string]func(txRepo) RefPlan{
		"move": txRepo.movePlan, "new branch": txRepo.newBranchPlan, "detached": txRepo.detachedPlan,
	} {
		t.Run(name, func(t *testing.T) {
			x := newTxRepo(t)
			x.r.starter = failingReads{}
			res := x.run(t, plan(x))
			if res.Ending != EndingRefused || res.Failure != FailureCheckFailed {
				t.Fatalf("result %+v", res)
			}
			if res.Check[0].Result != ReadFailed {
				t.Errorf("read %v", res.Check[0].Result)
			}
		})
	}
}

// timedOutReads makes every read end by the time limit.
type timedOutReads struct{ ExecStarter }

func (timedOutReads) Start(_ context.Context, _ Process) (Outcome, error) {
	return Outcome{ExitCode: -1, TimedOut: true}, nil
}

func TestCheckReadTimeoutIsInterrupted(t *testing.T) {
	x := newTxRepo(t)
	x.r.starter = timedOutReads{}
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailureInterrupted {
		t.Fatalf("result %+v", res)
	}
}

func TestConfigRefusedForTheTransaction(t *testing.T) {
	x := newTxRepo(t)
	// The hash check compares the configuration file immediately before each process.
	f, err := os.OpenFile(filepath.Join(x.dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("[extra]\n\tkey = changed\n")
	_ = f.Close()
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailureConfigRefused || res.Reason != ReasonConfigRefused {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/main"); got != x.c1 {
		t.Errorf("main at %s", got)
	}
}

func TestNoReferenceTransactionHookRuns(t *testing.T) {
	x := newTxRepo(t)
	mark := filepath.Join(t.TempDir(), "mark")
	hook := "#!/bin/sh\ntouch '" + mark + "'\n"
	if err := os.WriteFile(filepath.Join(x.dir, ".git", "hooks", "reference-transaction"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	res := x.run(t, x.movePlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("a reference-transaction hook ran")
	}
}

func TestStarterThatCannotTalkStartsNothing(t *testing.T) {
	x := newTxRepo(t)
	s := &recordingStarter{}
	x.r.starter = s
	_, err := x.r.RunRefTransaction(context.Background(), x.movePlan(), testTimeout)
	if !errors.Is(err, ErrNotInteractive) || s.calls != 0 {
		t.Errorf("err %v, %d processes", err, s.calls)
	}
}

func TestRefPlanValidation(t *testing.T) {
	c := "0123456789abcdef0123456789abcdef01234567"
	bad := []RefPlan{
		{},
		{Case: MoveCheckedOutBranch, Branch: "main", Parent: c, Commit: c},
		{Case: MoveCheckedOutBranch, Branch: "refs/heads/main", Parent: "x", Commit: c},
		{Case: MoveCheckedOutBranch, Branch: "refs/heads/main", NewRef: "refs/heads/n", Parent: c, Commit: c},
		{Case: NewBranchFromBranch, Branch: "refs/heads/main", NewRef: "refs/heads/main", Parent: c, Commit: c},
		{Case: NewBranchFromBranch, Branch: "refs/heads/main", NewRef: "refs/heads/a b", Parent: c, Commit: c},
		{Case: NewBranchFromDetached, Branch: "refs/heads/main", NewRef: "refs/heads/n", Parent: c, Commit: c},
		{Case: NewBranchFromDetached, NewRef: "refs/tags/n", Parent: c, Commit: c},
	}
	for i, p := range bad {
		if err := p.validate(); !errors.Is(err, ErrArgument) {
			t.Errorf("plan %d: %v", i, err)
		}
	}
	good := RefPlan{Case: NewBranchFromDetached, NewRef: "refs/heads/n", Parent: c, Commit: c}
	if err := good.validate(); err != nil {
		t.Error(err)
	}
}

// --- the new-branch cases, which need git's symref commands ---

func TestNewBranchWithABranchCheckedOut(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	p := &points{}
	p.install(x)
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != x.next || x.head(t) != "refs/heads/made" || x.ref(t, "refs/heads/main") != x.c1 {
		t.Errorf("made %s, HEAD %s, main %s", x.ref(t, "refs/heads/made"), x.head(t), x.ref(t, "refs/heads/main"))
	}
	wantPoints(t, p, "check", "prepared", "published")
}

func TestNewBranchOldBranchMovedBeforeCheck(t *testing.T) {
	x := newTxRepo(t)
	rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2)
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingRefused || res.Failure != FailureCheckDiffers {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != "" {
		t.Error("the branch was created")
	}
}

func TestNewBranchOldBranchDeletedBeforeCheck(t *testing.T) {
	x := newTxRepo(t)
	rawGit(t, x.dir, "checkout", "-q", "other")
	rawGit(t, x.dir, "branch", "-D", "main")
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingRefused || res.Failure != FailureCheckDiffers || res.Check[0].Found != "" {
		t.Fatalf("result %+v", res)
	}
}

func TestNewBranchOldBranchMovedAfterCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		cmd  []string
		want func(x txRepo) string // where the other process leaves the old branch
	}{
		"update-ref":   {[]string{"update-ref", "refs/heads/main", "C2"}, func(x txRepo) string { return x.c2 }},
		"reset --soft": {[]string{"reset", "-q", "--soft", "C2"}, func(x txRepo) string { return x.c2 }},
		"delete":       {[]string{"update-ref", "-d", "refs/heads/main"}, func(txRepo) string { return "" }},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTxRepo(t)
			needTransactionGit(t, x.dir)
			p := &points{at: map[string]func(Session){"check": func(Session) {
				args := append([]string(nil), tc.cmd...)
				for i := range args {
					if args[i] == "C2" {
						args[i] = x.c2
					}
				}
				rawGit(t, x.dir, args...)
			}}}
			p.install(x)
			res := x.run(t, x.newBranchPlan())
			if res.Ending != EndingPublished {
				t.Fatalf("result %+v", res)
			}
			if x.ref(t, "refs/heads/made") != x.next || x.head(t) != "refs/heads/made" {
				t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
			}
			if parent := x.ref(t, "refs/heads/made^"); parent != x.c1 {
				t.Errorf("the commit's parent is %s, not the tip the check found", parent)
			}
			if got := x.ref(t, "refs/heads/main"); got != tc.want(x) {
				t.Errorf("the old branch is at %q, not where the other process put it (%q)", got, tc.want(x))
			}
		})
	}
}

func TestNewBranchHeadRepointedBeforePreparationIsRefused(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	p := &points{at: map[string]func(Session){"check": func(Session) {
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
	}}}
	p.install(x)
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != "" {
		t.Error("the branch was created")
	}
}

func TestNewBranchNameCreatedBeforePreparationIsLeftUntouched(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	p := &points{at: map[string]func(Session){"check": func(Session) {
		rawGit(t, x.dir, "update-ref", "refs/heads/made", x.c2)
	}}}
	p.install(x)
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != x.c2 || x.head(t) != "refs/heads/main" {
		t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
	}
}

func TestNewBranchPreparedRefsAreProtected(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	p := &points{at: map[string]func(Session){"prepared": func(Session) {
		failing(t, x.dir, "-c", "core.filesRefLockTimeout=0", "symbolic-ref", "HEAD", "refs/heads/other")
		if got := x.head(t); got != "refs/heads/main" {
			t.Errorf("while prepared, HEAD names %q after the competing symbolic-ref failed", got)
		}
		failing(t, x.dir, "-c", "core.filesRefLockTimeout=0", "update-ref", "refs/heads/made", x.c2)
		if got := x.ref(t, "refs/heads/made"); got != "" {
			t.Errorf("while prepared, made exists at %s after the competing update-ref failed", got)
		}
	}}}
	p.install(x)
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingPublished || x.ref(t, "refs/heads/made") != x.next || x.head(t) != "refs/heads/made" {
		t.Fatalf("result %+v, made %s, HEAD %s", res, x.ref(t, "refs/heads/made"), x.head(t))
	}
}

func TestNewBranchWithDetachedHead(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	rawGit(t, x.dir, "checkout", "-q", "--detach")
	p := &points{}
	p.install(x)
	res := x.run(t, x.detachedPlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != x.next || x.head(t) != "refs/heads/made" {
		t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
	}
}

func TestDetachedHeadAttachedBeforeCheckIsRefused(t *testing.T) {
	x := newTxRepo(t)
	res := x.run(t, x.detachedPlan()) // HEAD names main
	if res.Ending != EndingRefused || res.Failure != FailureCheckDiffers {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != "" {
		t.Error("the branch was created")
	}
}

func TestDetachedHeadAtAnotherCommitIsRefusedAtPreparation(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	rawGit(t, x.dir, "checkout", "-q", "--detach")
	p := &points{at: map[string]func(Session){"check": func(Session) {
		rawGit(t, x.dir, "update-ref", "--no-deref", "HEAD", x.c2)
	}}}
	p.install(x)
	res := x.run(t, x.detachedPlan())
	if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != "" {
		t.Error("the branch was created")
	}
}

func TestDetachedHeadAttachedAfterCheck(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	rawGit(t, x.dir, "checkout", "-q", "--detach")
	p := &points{at: map[string]func(Session){"check": func(Session) {
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
	}}}
	p.install(x)
	res := x.run(t, x.detachedPlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != x.next || x.head(t) != "refs/heads/made" || x.ref(t, "refs/heads/other") != x.c1 {
		t.Errorf("made %s, HEAD %s, other %s", x.ref(t, "refs/heads/made"), x.head(t), x.ref(t, "refs/heads/other"))
	}
}

// --- the protocol, with a scripted git ---

// scriptedSession answers the lines of the transaction from a script and records what it was sent.
type scriptedSession struct {
	mu       sync.Mutex
	sent     []string
	replies  map[string][]string // by command word: the lines git answers with
	queue    []string
	closed   bool
	outcome  Outcome
	sendFail map[string]int // by command word: a write that fails after this many bytes
}

func (s *scriptedSession) Send(str string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, errInputClosed
	}
	for _, line := range strings.Split(strings.TrimSuffix(str, "\n"), "\n") {
		word, _, _ := strings.Cut(line, " ")
		s.sent = append(s.sent, line)
		if n, ok := s.sendFail[word]; ok {
			return n, io.ErrClosedPipe
		}
		s.queue = append(s.queue, s.replies[word]...)
	}
	return len(str), nil
}

func (s *scriptedSession) Recv() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return "", io.EOF
	}
	l := s.queue[0]
	s.queue = s.queue[1:]
	return l, nil
}

func (s *scriptedSession) CloseInput() error { s.mu.Lock(); s.closed = true; s.mu.Unlock(); return nil }
func (s *scriptedSession) Kill()             {}
func (s *scriptedSession) End() (Outcome, error) {
	_ = s.CloseInput()
	return s.outcome, nil
}

// scriptedStarter hands out the one scripted session and runs reads on the real git.
type scriptedStarter struct {
	ExecStarter
	sess *scriptedSession
}

func (s scriptedStarter) StartSession(context.Context, Process) (Session, error) { return s.sess, nil }

func happyReplies() map[string][]string {
	return map[string][]string{"start": {"start: ok"}, "prepare": {"prepare: ok"}, "commit": {"commit: ok"}}
}

func scripted(t *testing.T, x txRepo, sess *scriptedSession) {
	t.Helper()
	x.r.starter = scriptedStarter{sess: sess}
}

func TestTheLinesOfEachCase(t *testing.T) {
	x := newTxRepo(t)
	rawGit(t, x.dir, "checkout", "-q", "--detach")
	detachedPlan := x.detachedPlan()
	rawGit(t, x.dir, "checkout", "-q", "main")
	for name, tc := range map[string]struct {
		plan RefPlan
		want []string
	}{
		"move":       {x.movePlan(), []string{"start", "update refs/heads/main " + x.next + " " + x.c1, "prepare", "commit"}},
		"new branch": {x.newBranchPlan(), []string{"start", "create refs/heads/made " + x.next, "symref-update HEAD refs/heads/made ref refs/heads/main", "prepare", "commit"}},
		"detached":   {detachedPlan, []string{"start", "create refs/heads/made " + x.next, "symref-update HEAD refs/heads/made oid " + x.c1, "prepare", "commit"}},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "detached" {
				rawGit(t, x.dir, "checkout", "-q", "--detach")
				t.Cleanup(func() { rawGit(t, x.dir, "checkout", "-q", "main") })
			}
			sess := &scriptedSession{replies: happyReplies()}
			scripted(t, x, sess)
			res := x.run(t, tc.plan)
			if res.Ending != EndingPublished {
				t.Fatalf("result %+v", res)
			}
			if strings.Join(sess.sent, "|") != strings.Join(tc.want, "|") {
				t.Errorf("sent %q, want %q", sess.sent, tc.want)
			}
		})
	}
}

func TestOpeningIsAcknowledgedBeforeAnythingIsQueued(t *testing.T) {
	x := newTxRepo(t)
	sess := &scriptedSession{replies: map[string][]string{}}
	scripted(t, x, sess)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailureProcessEnded {
		t.Fatalf("result %+v", res)
	}
	if strings.Join(sess.sent, "|") != "start" {
		t.Errorf("sent %q: a change was queued before the opening was acknowledged", sess.sent)
	}
}

func TestEndingsOfTheTransaction(t *testing.T) {
	reply := func(prepare, commit []string) map[string][]string {
		return map[string][]string{"start": {"start: ok"}, "prepare": prepare, "commit": commit}
	}
	tests := []struct {
		name    string
		sess    *scriptedSession
		ending  TransactionEnding
		failure FailureKind
		sent    string
	}{
		{"unreadable reply to prepare", &scriptedSession{replies: reply([]string{"nonsense"}, nil)}, EndingRefused, FailureUnreadable, "start|update|prepare"},
		{"process ended at prepare", &scriptedSession{replies: reply(nil, nil), outcome: Outcome{ExitCode: 128, Stderr: []byte("fatal: cannot lock ref")}}, EndingRefused, FailurePrepareFailed, "start|update|prepare"},
		{"process ended cleanly without acknowledging", &scriptedSession{replies: reply(nil, nil)}, EndingRefused, FailureProcessEnded, "start|update|prepare"},
		{"timeout at prepare", &scriptedSession{replies: reply(nil, nil), outcome: Outcome{ExitCode: -1, TimedOut: true}}, EndingRefused, FailureInterrupted, "start|update|prepare"},
		{"signal at prepare", &scriptedSession{replies: reply(nil, nil), outcome: Outcome{ExitCode: -1}}, EndingRefused, FailureInterrupted, "start|update|prepare"},
		{"order not begun", &scriptedSession{replies: reply([]string{"prepare: ok"}, nil), sendFail: map[string]int{"commit": 0}}, EndingRefused, FailureProcessEnded, "start|update|prepare|commit"},
		{"order begun, no reply", &scriptedSession{replies: reply([]string{"prepare: ok"}, nil)}, EndingNotKnown, FailureNone, "start|update|prepare|commit"},
		{"order begun, other reply", &scriptedSession{replies: reply([]string{"prepare: ok"}, []string{"commit: nope"})}, EndingNotKnown, FailureNone, "start|update|prepare|commit"},
		{"order half written", &scriptedSession{replies: reply([]string{"prepare: ok"}, nil), sendFail: map[string]int{"commit": 3}}, EndingNotKnown, FailureNone, "start|update|prepare|commit"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			x := newTxRepo(t)
			scripted(t, x, tc.sess)
			res := x.run(t, x.movePlan())
			if res.Ending != tc.ending || res.Failure != tc.failure {
				t.Fatalf("result %+v, want ending %d failure %d", res, tc.ending, tc.failure)
			}
			var words []string
			for _, l := range tc.sess.sent {
				w, _, _ := strings.Cut(l, " ")
				words = append(words, w)
			}
			if strings.Join(words, "|") != tc.sent {
				t.Errorf("sent %v, want %s", words, tc.sent)
			}
			if !tc.sess.closed {
				t.Error("the process was not ended")
			}
		})
	}
}

func TestTheOrderIsNotSentUntilPreparationIsAcknowledged(t *testing.T) {
	x := newTxRepo(t)
	sess := &scriptedSession{replies: happyReplies()}
	scripted(t, x, sess)
	var atCheck, atPrepared []string
	p := &points{at: map[string]func(Session){
		"check":    func(Session) { atCheck = append([]string(nil), sess.sent...) },
		"prepared": func(Session) { atPrepared = append([]string(nil), sess.sent...) },
	}}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if len(atCheck) != 2 || atCheck[0] != "start" {
		t.Errorf("at the check, sent %q", atCheck)
	}
	if len(atPrepared) != 3 || atPrepared[2] != "prepare" {
		t.Errorf("at preparation, sent %q", atPrepared)
	}
	wantPoints(t, p, "check", "prepared", "published")
}

func TestRefusedCheckSendsNeitherPrepareNorCommit(t *testing.T) {
	x := newTxRepo(t)
	sess := &scriptedSession{replies: happyReplies()}
	scripted(t, x, sess)
	rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailureCheckDiffers {
		t.Fatalf("result %+v", res)
	}
	for _, l := range sess.sent {
		if l == "prepare" || l == "commit" {
			t.Errorf("sent %q after a check that differed", l)
		}
	}
	if !sess.closed {
		t.Error("the process was not ended")
	}
}

// --- schedules of the addendum's section 4, for the refs ---

func TestMoveBranchHeadRepointedTwiceWhilePrepared(t *testing.T) {
	x := newTxRepo(t)
	rawGit(t, x.dir, "branch", "third", x.c1)
	p := &points{at: map[string]func(Session){
		"check":    func(Session) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other") },
		"prepared": func(Session) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/third") },
	}}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/main"); got != x.next {
		t.Errorf("main at %s: the commit is on the branch the transaction found", got)
	}
	if x.head(t) != "refs/heads/third" {
		t.Errorf("HEAD names %q: the engine moved it", x.head(t))
	}
}

func TestMoveBranchHeadRepointedAfterCheckAndPutBack(t *testing.T) {
	x := newTxRepo(t)
	p := &points{at: map[string]func(Session){
		"check": func(Session) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other") },
		// Put back after git's acknowledgement of publication, before the caller's step 9 reads.
		"published": func(Session) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/main") },
	}}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	wantPoints(t, p, "check", "prepared", "published")
	if got := x.ref(t, "refs/heads/main"); got != x.next {
		t.Errorf("main at %s: the commit is on the branch", got)
	}
	if got := x.ref(t, "refs/heads/other"); got != x.c1 {
		t.Errorf("other at %s: the engine moved the branch HEAD was repointed to", got)
	}
	if x.head(t) != "refs/heads/main" {
		t.Errorf("HEAD names %q, not the branch it was put back to", x.head(t))
	}
}

func TestNewBranchOldBranchMovedInAnotherWorkTreeWhilePrepared(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	wt := x.otherWorkTree(t)
	p := &points{at: map[string]func(Session){"prepared": func(Session) {
		rawGit(t, wt, "update-ref", "refs/heads/main", x.c2)
	}}}
	p.install(x)
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != x.next || x.head(t) != "refs/heads/made" || x.ref(t, "refs/heads/made^") != x.c1 {
		t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
	}
	if got := x.ref(t, "refs/heads/main"); got != x.c2 {
		t.Errorf("the old branch is at %s, not where the other process put it", got)
	}
}

func TestNewBranchSharedBranchCommittedInASecondWorkTree(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	wt := filepath.Join(t.TempDir(), "wt")
	rawGit(t, x.dir, "worktree", "add", "-q", "-f", wt, "main")
	if err := os.WriteFile(filepath.Join(wt, "a.txt"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, wt, "commit", "-q", "-a", "-m", "elsewhere") }}}
	p.install(x)
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != x.next || x.ref(t, "refs/heads/made^") != x.c1 || x.head(t) != "refs/heads/made" {
		t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
	}
	if got := x.ref(t, "refs/heads/main"); got == x.c1 || got == "" {
		t.Errorf("the shared branch is at %q: the other work tree's commit is gone", got)
	}
}

func TestDetachedHeadAttachedToABranchAtAnotherCommitIsRefusedAtPreparation(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	rawGit(t, x.dir, "checkout", "-q", "--detach")
	rawGit(t, x.dir, "update-ref", "refs/heads/other", x.c2)
	p := &points{at: map[string]func(Session){"check": func(Session) {
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
	}}}
	p.install(x)
	res := x.run(t, x.detachedPlan())
	if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != "" || x.head(t) != "refs/heads/other" {
		t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
	}
}

func TestDetachedHeadPreparedRefsAreProtected(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	rawGit(t, x.dir, "checkout", "-q", "--detach")
	p := &points{at: map[string]func(Session){"prepared": func(Session) {
		failing(t, x.dir, "-c", "core.filesRefLockTimeout=0", "symbolic-ref", "HEAD", "refs/heads/other")
		if got := x.head(t); got != "" || x.ref(t, "HEAD") != x.c1 {
			t.Errorf("while prepared, HEAD names %q at %s after the competing symbolic-ref failed", got, x.ref(t, "HEAD"))
		}
		failing(t, x.dir, "-c", "core.filesRefLockTimeout=0", "update-ref", "refs/heads/made", x.c2)
		if got := x.ref(t, "refs/heads/made"); got != "" {
			t.Errorf("while prepared, made exists at %s after the competing update-ref failed", got)
		}
	}}}
	p.install(x)
	res := x.run(t, x.detachedPlan())
	if res.Ending != EndingPublished {
		t.Fatalf("result %+v", res)
	}
	if x.ref(t, "refs/heads/made") != x.next || x.head(t) != "refs/heads/made" {
		t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
	}
}

func TestDetachedHeadAttachedBranchMovedInAnotherWorkTreeWhilePrepared(t *testing.T) {
	for name, plan := range map[string]func(txRepo) RefPlan{
		"commit":  txRepo.detachedPlan,
		"/branch": txRepo.branchDetachedPlan,
	} {
		t.Run(name, func(t *testing.T) {
			x := newTxRepo(t)
			needTransactionGit(t, x.dir)
			rawGit(t, x.dir, "checkout", "-q", "--detach")
			wt := x.otherWorkTree(t)
			p := &points{at: map[string]func(Session){
				"check":    func(Session) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other") },
				"prepared": func(Session) { rawGit(t, wt, "update-ref", "refs/heads/other", x.c2) },
			}}
			p.install(x)
			pl := plan(x)
			res := x.run(t, pl)
			if res.Ending != EndingPublished {
				t.Fatalf("result %+v", res)
			}
			if x.ref(t, "refs/heads/made") != pl.Commit || x.head(t) != "refs/heads/made" {
				t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
			}
			if got := x.ref(t, "refs/heads/other"); got != x.c2 {
				t.Errorf("the other branch is at %s, not where the other process put it", got)
			}
		})
	}
}

// --- /branch ---

func TestBranchWithABranchCheckedOut(t *testing.T) {
	needTransactionGit(t, newTxRepo(t).dir)
	t.Run("HEAD repointed before preparation is refused", func(t *testing.T) {
		x := newTxRepo(t)
		p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other") }}}
		p.install(x)
		res := x.run(t, x.branchPlan())
		if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
			t.Fatalf("result %+v", res)
		}
		if x.ref(t, "refs/heads/made") != "" {
			t.Error("the branch was created")
		}
	})
	t.Run("the branch moved before the check is refused", func(t *testing.T) {
		x := newTxRepo(t)
		rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2)
		res := x.run(t, x.branchPlan())
		if res.Ending != EndingRefused || res.Failure != FailureCheckDiffers {
			t.Fatalf("result %+v", res)
		}
		if x.ref(t, "refs/heads/made") != "" {
			t.Error("the branch was created")
		}
	})
	t.Run("the branch moved after the check", func(t *testing.T) {
		x := newTxRepo(t)
		p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2) }}}
		p.install(x)
		res := x.run(t, x.branchPlan())
		if res.Ending != EndingPublished {
			t.Fatalf("result %+v", res)
		}
		if x.ref(t, "refs/heads/made") != x.c1 || x.head(t) != "refs/heads/made" {
			t.Errorf("made %s, HEAD %s: the new branch is at the tip the check found", x.ref(t, "refs/heads/made"), x.head(t))
		}
	})
	t.Run("the branch moved in another work tree while prepared", func(t *testing.T) {
		x := newTxRepo(t)
		wt := x.otherWorkTree(t)
		p := &points{at: map[string]func(Session){"prepared": func(Session) { rawGit(t, wt, "update-ref", "refs/heads/main", x.c2) }}}
		p.install(x)
		res := x.run(t, x.branchPlan())
		if res.Ending != EndingPublished {
			t.Fatalf("result %+v", res)
		}
		if x.ref(t, "refs/heads/made") != x.c1 || x.head(t) != "refs/heads/made" || x.ref(t, "refs/heads/main") != x.c2 {
			t.Errorf("made %s, HEAD %s, main %s", x.ref(t, "refs/heads/made"), x.head(t), x.ref(t, "refs/heads/main"))
		}
	})
}

func TestBranchWithADetachedHead(t *testing.T) {
	needTransactionGit(t, newTxRepo(t).dir)
	t.Run("HEAD at another commit at preparation is refused", func(t *testing.T) {
		x := newTxRepo(t)
		rawGit(t, x.dir, "checkout", "-q", "--detach")
		p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, x.dir, "update-ref", "--no-deref", "HEAD", x.c2) }}}
		p.install(x)
		res := x.run(t, x.branchDetachedPlan())
		if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
			t.Fatalf("result %+v", res)
		}
		if x.ref(t, "refs/heads/made") != "" {
			t.Error("the branch was created")
		}
	})
	t.Run("HEAD attached before the check is refused", func(t *testing.T) {
		x := newTxRepo(t)
		res := x.run(t, x.branchDetachedPlan())
		if res.Ending != EndingRefused || res.Failure != FailureCheckDiffers {
			t.Fatalf("result %+v", res)
		}
		if x.ref(t, "refs/heads/made") != "" {
			t.Error("the branch was created")
		}
	})
	t.Run("HEAD attached after the check", func(t *testing.T) {
		x := newTxRepo(t)
		rawGit(t, x.dir, "checkout", "-q", "--detach")
		p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other") }}}
		p.install(x)
		res := x.run(t, x.branchDetachedPlan())
		if res.Ending != EndingPublished {
			t.Fatalf("result %+v", res)
		}
		if x.ref(t, "refs/heads/made") != x.c1 || x.head(t) != "refs/heads/made" {
			t.Errorf("made %s, HEAD %s", x.ref(t, "refs/heads/made"), x.head(t))
		}
	})
}

func TestBranchNameCreatedBeforePreparationIsLeftUntouched(t *testing.T) {
	for name, plan := range map[string]func(txRepo) RefPlan{
		"branch checked out": txRepo.branchPlan,
		"detached":           txRepo.branchDetachedPlan,
	} {
		t.Run(name, func(t *testing.T) {
			x := newTxRepo(t)
			needTransactionGit(t, x.dir)
			if name == "detached" {
				rawGit(t, x.dir, "checkout", "-q", "--detach")
			}
			before := x.head(t)
			p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, x.dir, "update-ref", "refs/heads/made", x.c2) }}}
			p.install(x)
			res := x.run(t, plan(x))
			if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed {
				t.Fatalf("result %+v", res)
			}
			if x.ref(t, "refs/heads/made") != x.c2 || x.head(t) != before {
				t.Errorf("made %s, HEAD %q (was %q)", x.ref(t, "refs/heads/made"), x.head(t), before)
			}
		})
	}
}

// TestBranchChangesNoWorkTreeFileAndNoIndexEntry runs the /branch primitive as the engine composes
// it, under its own index lock, and shows that it changes no work-tree file and no index entry, and
// that the lock it holds keeps another program's checkout out meanwhile.
func TestBranchChangesNoWorkTreeFileAndNoIndexEntry(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	index := filepath.Join(x.dir, ".git", "index")
	indexBefore, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	fileBefore, err := os.ReadFile(filepath.Join(x.dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := x.r.LockIndex(&Repository{GitDir: filepath.Join(x.dir, ".git")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	res := x.run(t, x.branchPlan())
	if res.Ending != EndingPublished || x.ref(t, "refs/heads/made") != x.c1 || x.head(t) != "refs/heads/made" {
		t.Fatalf("result %+v", res)
	}
	cmd := exec.Command("git", "checkout", "other")
	cmd.Dir = x.dir
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "index.lock") {
		t.Errorf("git checkout against the held lock: err %v, output %s", err, out)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(index); string(got) != string(indexBefore) {
		t.Error("the index changed")
	}
	if got, _ := os.ReadFile(filepath.Join(x.dir, "a.txt")); string(got) != string(fileBefore) {
		t.Error("a work-tree file changed")
	}
	if out := rawGit(t, x.dir, "status", "--porcelain"); out != "" {
		t.Errorf("status shows changes: %s", out)
	}
}

// TestBranchAgainstACheckoutHoldingTheIndexLockFails: another process holds the index lock; the
// /branch primitive, which takes the index lock before its transaction, fails as git's lock does,
// starts no transaction, creates no branch and moves no HEAD. The lock file is the other process's
// and stays.
func TestBranchAgainstACheckoutHoldingTheIndexLockFails(t *testing.T) {
	x := newTxRepo(t)
	starter := &recordingSessionStarter{}
	x.r.starter = starter
	lockPath := filepath.Join(x.dir, ".git", "index.lock")
	if err := os.WriteFile(lockPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	indexBefore, err := os.ReadFile(filepath.Join(x.dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	for name, plan := range map[string]RefPlan{"branch checked out": x.branchPlan(), "detached": x.branchDetachedPlan()} {
		t.Run(name, func(t *testing.T) {
			headBefore := x.head(t)
			err := branchUnderTheIndexLock(x, plan)
			if !errors.Is(err, ErrIndexLocked) || !strings.Contains(err.Error(), "index.lock': File exists") {
				t.Fatalf("err %v, want git's lock failure", err)
			}
			if got := x.ref(t, "refs/heads/made"); got != "" {
				t.Errorf("a branch was created at %s", got)
			}
			if x.head(t) != headBefore || x.ref(t, "HEAD") != x.c1 {
				t.Errorf("HEAD names %q at %s", x.head(t), x.ref(t, "HEAD"))
			}
		})
	}
	if n := starter.startsAfter(""); n != 0 {
		t.Errorf("%d git processes started against the held lock", n)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Errorf("the other process's lock file: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(x.dir, ".git", "index")); string(got) != string(indexBefore) {
		t.Error("the index changed")
	}
}

// branchUnderTheIndexLock is the /branch primitive as the engine composes it: the index lock, then
// the transaction under it.
func branchUnderTheIndexLock(x txRepo, plan RefPlan) error {
	lock, err := x.r.LockIndex(&Repository{GitDir: filepath.Join(x.dir, ".git")})
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	res, err := x.r.RunRefTransaction(context.Background(), plan, testTimeout)
	if err != nil {
		return err
	}
	if res.Ending != EndingPublished {
		return fmt.Errorf("transaction ended %v: %v", res.Ending, res.Err)
	}
	return nil
}

// configChangedAfterOpen changes the repository's configuration after the transaction's process
// has started and before the first read of the check.
type configChangedAfterOpen struct {
	ExecStarter
	path string
}

func (c configChangedAfterOpen) StartSession(ctx context.Context, p Process) (Session, error) {
	s, err := c.ExecStarter.StartSession(ctx, p)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(c.path, os.O_APPEND|os.O_WRONLY, 0)
	if err == nil {
		_, _ = f.WriteString("[extra]\n\tkey = changed\n")
		_ = f.Close()
	}
	return s, nil
}

func TestConfigRefusedForTheCheck(t *testing.T) {
	x := newTxRepo(t)
	x.r.starter = configChangedAfterOpen{path: filepath.Join(x.dir, ".git", "config")}
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailureConfigRefused {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/main"); got != x.c1 {
		t.Errorf("main at %s", got)
	}
}
