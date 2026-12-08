package git

import (
	"context"
	"errors"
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
		failing(t, x.dir, "-c", "core.filesRefLockTimeout=0", "symbolic-ref", "HEAD", "refs/heads/other")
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

func TestConfigRefusedForTheTransactionAndTheCheck(t *testing.T) {
	x := newTxRepo(t)
	// The hash check compares the configuration file immediately before each process.
	f, err := os.OpenFile(filepath.Join(x.dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("[extra]\n\tkey = changed\n")
	_ = f.Close()
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Failure != FailureConfigRefused {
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
	for name, cmd := range map[string][]string{
		"update-ref": {"update-ref", "refs/heads/main", "C2"},
		"delete":     {"update-ref", "-d", "refs/heads/main"},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTxRepo(t)
			needTransactionGit(t, x.dir)
			p := &points{at: map[string]func(Session){"check": func(Session) {
				args := append([]string(nil), cmd...)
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
		failing(t, x.dir, "-c", "core.filesRefLockTimeout=0", "update-ref", "refs/heads/made", x.c2)
	}}}
	p.install(x)
	res := x.run(t, x.newBranchPlan())
	if res.Ending != EndingPublished || x.ref(t, "refs/heads/made") != x.next {
		t.Fatalf("result %+v, made %s", res, x.ref(t, "refs/heads/made"))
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
