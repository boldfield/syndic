package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// hookedSession is a scripted session that runs a function when a line of a given command word is
// sent, so that a test can have another program act at that moment.
type hookedSession struct {
	*scriptedSession
	onSend map[string]func()
}

func (h *hookedSession) Send(s string) (int, error) {
	word, _, _ := strings.Cut(s, " ")
	word = strings.TrimSpace(word)
	if f := h.onSend[word]; f != nil {
		f()
	}
	return h.scriptedSession.Send(s)
}

// readsStarter hands out a session and runs reads on the real git unless override answers them.
type readsStarter struct {
	ExecStarter
	sess     Session
	override func(Process) (Outcome, bool)
	reads    int
}

func (s *readsStarter) StartSession(context.Context, Process) (Session, error) { return s.sess, nil }

func (s *readsStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	s.reads++
	if s.override != nil {
		if o, ok := s.override(p); ok {
			return o, nil
		}
	}
	return s.ExecStarter.Start(ctx, p)
}

func preparationRefused(msg string) *scriptedSession {
	return &scriptedSession{
		replies: map[string][]string{"start": {"start: ok"}},
		outcome: Outcome{ExitCode: 128, Stderr: []byte(msg)},
	}
}

func hooked(x txRepo, sess *scriptedSession, hooks map[string]func(), override func(Process) (Outcome, bool)) *readsStarter {
	st := &readsStarter{sess: &hookedSession{scriptedSession: sess, onSend: hooks}, override: override}
	x.r.starter = st
	return st
}

// A preparation that failed: the engine reads each compared ref once and applies the
// transaction's own test; the reason is the first that applies.
func TestReasonAfterAFailedPreparation(t *testing.T) {
	tests := []struct {
		name   string
		plan   func(txRepo) RefPlan
		act    func(t *testing.T, x txRepo)
		reason RefusalReason
		reads  int
	}{
		{"the branch moved", txRepo.movePlan, func(t *testing.T, x txRepo) { rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2) }, ReasonRefChanged, 1},
		{"a difference put back before the read", txRepo.movePlan, func(*testing.T, txRepo) {}, ReasonGitFailed, 1},
		{"the branch deleted: a required ref found absent", txRepo.movePlan, func(t *testing.T, x txRepo) {
			rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
			rawGit(t, x.dir, "branch", "-q", "-D", "main")
		}, ReasonRefChanged, 1},
		{"new branch: the name created by another program", txRepo.newBranchPlan, func(t *testing.T, x txRepo) { rawGit(t, x.dir, "branch", "made", x.c2) }, ReasonRefChanged, 2},
		{"new branch: the name found absent is as expected", txRepo.newBranchPlan, func(*testing.T, txRepo) {}, ReasonGitFailed, 2},
		{"new branch: HEAD repointed", txRepo.newBranchPlan, func(t *testing.T, x txRepo) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other") }, ReasonRefChanged, 2},
		{"detached: HEAD at another commit", txRepo.detachedPlan, func(t *testing.T, x txRepo) { rawGit(t, x.dir, "checkout", "-q", "--detach", x.c2) }, ReasonRefChanged, 2},
		{"detached: nothing differs", txRepo.detachedPlan, func(*testing.T, txRepo) {}, ReasonGitFailed, 2},
	}
	for _, tc := range tests {
		for _, unreadable := range []bool{false, true} {
			name := tc.name
			if unreadable {
				name += ", reply not readable"
			}
			t.Run(name, func(t *testing.T) {
				x := newTxRepo(t)
				plan := tc.plan(x)
				if plan.Case == NewBranchFromDetached {
					rawGit(t, x.dir, "checkout", "-q", "--detach", x.c1)
				}
				sess := preparationRefused("fatal: cannot lock ref")
				if unreadable {
					sess = &scriptedSession{replies: map[string][]string{"start": {"start: ok"}, "prepare": {"nonsense"}}}
				}
				st := hooked(x, sess, map[string]func(){"prepare": func() { tc.act(t, x) }}, nil)
				before := st.reads
				res := x.run(t, plan)
				if res.Ending != EndingRefused || res.Reason != tc.reason {
					t.Fatalf("result %+v, want reason %s", res, tc.reason)
				}
				if len(res.Compared) != tc.reads {
					t.Errorf("compared %d refs, want %d: %+v", len(res.Compared), tc.reads, res.Compared)
				}
				if res.OrderBegun || res.Acknowledged {
					t.Errorf("the order is recorded as begun: %+v", res)
				}
				if !unreadable && !strings.Contains(res.Message, "cannot lock ref") {
					t.Errorf("git's message not returned beside the reason: %q", res.Message)
				}
				if st.reads-before < tc.reads {
					t.Errorf("fewer reads than refs compared")
				}
			})
		}
	}
}

func TestReadsAfterAFailedPreparationThatFailShowNeither(t *testing.T) {
	x := newTxRepo(t)
	prepared := false
	st := hooked(x, preparationRefused("fatal: Unable to create 'main.lock'"), map[string]func(){"prepare": func() { prepared = true }}, func(p Process) (Outcome, bool) {
		if prepared && (slices.Contains(p.Args, "rev-parse") || slices.Contains(p.Args, "symbolic-ref")) {
			return Outcome{ExitCode: 128, Stderr: []byte("fatal: could not read")}, true
		}
		return Outcome{}, false
	})
	res := x.run(t, x.movePlan())
	_ = st
	if res.Ending != EndingRefused || res.Reason != ReasonGitFailed {
		t.Fatalf("result %+v", res)
	}
	if len(res.Compared) != 1 || res.Compared[0].Result != ReadFailed {
		t.Errorf("compared %+v", res.Compared)
	}
}

func TestAReadFailureDoesNotHideADifferenceFoundByAnother(t *testing.T) {
	x := newTxRepo(t)
	hooked(x, preparationRefused("fatal: x"), map[string]func(){"prepare": func() { rawGit(t, x.dir, "branch", "made", x.c2) }}, func(p Process) (Outcome, bool) {
		if slices.Contains(p.Args, "symbolic-ref") {
			return Outcome{ExitCode: 128, Stderr: []byte("fatal: could not read")}, true
		}
		return Outcome{}, false
	})
	res := x.run(t, x.newBranchPlan())
	if res.Reason != ReasonRefChanged {
		t.Fatalf("result %+v", res)
	}
	if res.Compared[0].Result != ReadFailed || res.Compared[1].Result != ReadDiffers {
		t.Errorf("compared %+v", res.Compared)
	}
}

func TestReasonOrder(t *testing.T) {
	t.Run("config_refused outranks interrupted and ref_changed", func(t *testing.T) {
		x := newTxRepo(t)
		hooked(x, preparationRefused("fatal: x"), map[string]func(){"prepare": func() {
			rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2)
			f, err := os.OpenFile(filepath.Join(x.dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString("[extra]\n\tkey = changed\n")
			_ = f.Close()
		}}, nil)
		res := x.run(t, x.movePlan())
		if res.Ending != EndingRefused || res.Reason != ReasonConfigRefused {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("interrupted outranks ref_changed", func(t *testing.T) {
		x := newTxRepo(t)
		sess := &scriptedSession{replies: map[string][]string{"start": {"start: ok"}}, outcome: Outcome{ExitCode: -1}}
		st := hooked(x, sess, map[string]func(){"prepare": func() { rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2) }}, nil)
		res := x.run(t, x.movePlan())
		if res.Reason != ReasonInterrupted || !res.Interrupted || len(res.Compared) != 0 {
			t.Fatalf("result %+v", res)
		}
		_ = st
	})
	t.Run("interrupted by git.timeout", func(t *testing.T) {
		x := newTxRepo(t)
		hooked(x, &scriptedSession{replies: map[string][]string{"start": {"start: ok"}}, outcome: Outcome{ExitCode: -1, TimedOut: true}}, nil, nil)
		res := x.run(t, x.movePlan())
		if res.Reason != ReasonInterrupted || !res.Interrupted {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("a read after the failed preparation ending by the time limit", func(t *testing.T) {
		x := newTxRepo(t)
		hooked(x, preparationRefused("fatal: x"), map[string]func(){"prepare": func() { rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2) }}, func(p Process) (Outcome, bool) {
			return Outcome{ExitCode: -1, TimedOut: true}, slices.Contains(p.Args, "rev-parse")
		})
		res := x.run(t, x.movePlan())
		if res.Reason != ReasonInterrupted || !res.Interrupted {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("the check", func(t *testing.T) {
		for name, tc := range map[string]struct {
			starter Starter
			reason  RefusalReason
		}{
			"failed read": {failingReads{}, ReasonGitFailed},
			"timed out":   {timedOutReads{}, ReasonInterrupted},
		} {
			x := newTxRepo(t)
			x.r.starter = tc.starter
			res := x.run(t, x.movePlan())
			if res.Ending != EndingRefused || res.Reason != tc.reason {
				t.Errorf("%s: result %+v", name, res)
			}
		}
		x := newTxRepo(t)
		rawGit(t, x.dir, "checkout", "-q", "--detach")
		res := x.run(t, x.movePlan())
		if res.Reason != ReasonRefChanged {
			t.Errorf("result %+v", res)
		}
	})
}

func TestConfigRefusedAtTheCheckHasItsReason(t *testing.T) {
	x := newTxRepo(t)
	x.r.starter = configChangedAfterOpen{path: filepath.Join(x.dir, ".git", "config")}
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Reason != ReasonConfigRefused {
		t.Fatalf("result %+v", res)
	}
}

func TestEveryEndingIsToldByWhatTheEngineDid(t *testing.T) {
	happy := func() *scriptedSession { return &scriptedSession{replies: happyReplies()} }
	tests := []struct {
		name         string
		sess         *scriptedSession
		ending       TransactionEnding
		begun, acked bool
		reason       RefusalReason
	}{
		{"published", happy(), EndingPublished, true, true, ""},
		{"no acknowledgement", &scriptedSession{replies: map[string][]string{"start": {"start: ok"}, "prepare": {"prepare: ok"}}}, EndingNotKnown, true, false, ""},
		{"half the order written", &scriptedSession{replies: map[string][]string{"start": {"start: ok"}, "prepare": {"prepare: ok"}}, sendFail: map[string]int{"commit": 3}}, EndingNotKnown, true, false, ""},
		{"order not begun", &scriptedSession{replies: map[string][]string{"start": {"start: ok"}, "prepare": {"prepare: ok"}}, sendFail: map[string]int{"commit": 0}}, EndingRefused, false, false, ReasonGitFailed},
		{"killed after it acknowledged preparation", &scriptedSession{replies: map[string][]string{"start": {"start: ok"}, "prepare": {"prepare: ok"}}, sendFail: map[string]int{"commit": 0}, outcome: Outcome{ExitCode: -1}}, EndingRefused, false, false, ReasonInterrupted},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			x := newTxRepo(t)
			scripted(t, x, tc.sess)
			res := x.run(t, x.movePlan())
			if res.Ending != tc.ending || res.OrderBegun != tc.begun || res.Acknowledged != tc.acked || res.Reason != tc.reason {
				t.Fatalf("result %+v", res)
			}
		})
	}
}

func TestContainmentUnconfirmedIsTheFirstEnding(t *testing.T) {
	t.Run("after an acknowledgement of publication", func(t *testing.T) {
		x := newTxRepo(t)
		scripted(t, x, &scriptedSession{replies: happyReplies(), outcome: Outcome{ContainmentUnconfirmed: true}})
		res := x.run(t, x.movePlan())
		if res.Ending != EndingContainmentUnverified || !res.ContainmentUnconfirmed || !res.Acknowledged {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("order begun and no acknowledgement", func(t *testing.T) {
		x := newTxRepo(t)
		scripted(t, x, &scriptedSession{replies: map[string][]string{"start": {"start: ok"}, "prepare": {"prepare: ok"}}, outcome: Outcome{ContainmentUnconfirmed: true}})
		res := x.run(t, x.movePlan())
		if res.Ending != EndingContainmentUnverified {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("a refusal", func(t *testing.T) {
		x := newTxRepo(t)
		sess := preparationRefused("fatal: x")
		sess.outcome.ContainmentUnconfirmed = true
		st := hooked(x, sess, nil, nil)
		res := x.run(t, x.movePlan())
		if res.Ending != EndingContainmentUnverified || res.Reason != "" || len(res.Compared) != 0 {
			t.Fatalf("result %+v", res)
		}
		if st.reads != 1 {
			t.Errorf("%d reads, want only the check's", st.reads)
		}
	})
	t.Run("a read of the check", func(t *testing.T) {
		x := newTxRepo(t)
		scripted(t, x, &scriptedSession{replies: happyReplies()})
		x.r.starter = &readsStarter{sess: &scriptedSession{replies: happyReplies()}, override: func(Process) (Outcome, bool) {
			return Outcome{ExitCode: 128, ContainmentUnconfirmed: true}, true
		}}
		res := x.run(t, x.movePlan())
		if res.Ending != EndingContainmentUnverified || !res.Check[0].Unconfirmed {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("a read of the check that shows the expected state", func(t *testing.T) {
		x := newTxRepo(t)
		sess := &scriptedSession{replies: happyReplies()}
		x.r.starter = &readsStarter{sess: sess, override: func(Process) (Outcome, bool) {
			return Outcome{ExitCode: 0, Stdout: []byte("refs/heads/main\n"), ContainmentUnconfirmed: true}, true
		}}
		res := x.run(t, x.movePlan())
		if res.Ending != EndingContainmentUnverified || res.OrderBegun || res.Acknowledged {
			t.Fatalf("result %+v", res)
		}
		for _, l := range sess.sent {
			if l == "prepare" || l == "commit" {
				t.Errorf("sent %q after a check read not confirmed gone", l)
			}
		}
	})
	t.Run("ending the process of a refused check", func(t *testing.T) {
		x := newTxRepo(t)
		sess := &scriptedSession{replies: happyReplies(), outcome: Outcome{ContainmentUnconfirmed: true}}
		scripted(t, x, sess)
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
		res := x.run(t, x.movePlan())
		if res.Ending != EndingContainmentUnverified || res.Reason != "" {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("a signal ending the process of a refused check", func(t *testing.T) {
		x := newTxRepo(t)
		sess := &scriptedSession{replies: happyReplies(), outcome: Outcome{ExitCode: -1}}
		scripted(t, x, sess)
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
		res := x.run(t, x.movePlan())
		if res.Ending != EndingRefused || res.Reason != ReasonInterrupted || !res.Interrupted {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("a read after a failed preparation stops the reads", func(t *testing.T) {
		x := newTxRepo(t)
		n := 0
		hooked(x, preparationRefused("fatal: x"), nil, func(Process) (Outcome, bool) {
			n++
			if n == 2 {
				return Outcome{ExitCode: 1, ContainmentUnconfirmed: true}, true
			}
			return Outcome{}, false
		})
		res := x.run(t, x.newBranchPlan())
		if res.Ending != EndingContainmentUnverified || len(res.Compared) != 1 {
			t.Fatalf("result %+v", res)
		}
	})
}

// --- step 9 ---

func TestStepNineReads(t *testing.T) {
	published := func(t *testing.T) txRepo {
		x := newTxRepo(t)
		rawGit(t, x.dir, "update-ref", "refs/heads/main", x.next)
		return x
	}
	t.Run("as left", func(t *testing.T) {
		x := published(t)
		h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout)
		if h.Result != HeadAsLeft || len(h.Reads) != 2 {
			t.Fatalf("%+v", h)
		}
	})
	t.Run("HEAD repointed after the transaction", func(t *testing.T) {
		x := published(t)
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
		if h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout); h.Result != HeadMoved {
			t.Fatalf("%+v", h)
		}
	})
	t.Run("HEAD detached", func(t *testing.T) {
		x := published(t)
		rawGit(t, x.dir, "checkout", "-q", "--detach")
		if h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout); h.Result != HeadMoved {
			t.Fatalf("%+v", h)
		}
	})
	t.Run("HEAD repointed and put back before the read", func(t *testing.T) {
		x := published(t)
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other")
		rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/main")
		if h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout); h.Result != HeadAsLeft {
			t.Fatalf("%+v", h)
		}
	})
	t.Run("the published branch moved", func(t *testing.T) {
		x := published(t)
		rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2)
		if h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout); h.Result != HeadMoved {
			t.Fatalf("%+v", h)
		}
	})
	t.Run("the published branch deleted", func(t *testing.T) {
		x := published(t)
		rawGit(t, x.dir, "update-ref", "-d", "--no-deref", "refs/heads/main")
		h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout)
		if h.Result != HeadMoved || h.Reads[1].Result != ReadDiffers || h.Reads[1].Found != "" {
			t.Fatalf("%+v", h)
		}
	})
	t.Run("a read fails and the other shows nothing different", func(t *testing.T) {
		for name, which := range map[string]string{"HEAD": "symbolic-ref", "the branch": "rev-parse"} {
			x := published(t)
			x.r.starter = &readsStarter{override: func(p Process) (Outcome, bool) {
				return Outcome{ExitCode: 128, Stderr: []byte("fatal: could not read")}, slices.Contains(p.Args, which)
			}}
			h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout)
			if h.Result != HeadUnknown || len(h.Reads) != 2 {
				t.Errorf("%s: %+v", name, h)
			}
		}
	})
	t.Run("a read fails and the other shows a difference", func(t *testing.T) {
		x := published(t)
		rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2)
		x.r.starter = &readsStarter{override: func(p Process) (Outcome, bool) {
			return Outcome{ExitCode: 128, Stderr: []byte("fatal: could not read")}, slices.Contains(p.Args, "symbolic-ref")
		}}
		if h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout); h.Result != HeadMoved {
			t.Fatalf("%+v", h)
		}
	})
	t.Run("containment unconfirmed stops the reads", func(t *testing.T) {
		x := published(t)
		st := &readsStarter{override: func(Process) (Outcome, bool) {
			return Outcome{ExitCode: 0, Stdout: []byte("refs/heads/main\n"), ContainmentUnconfirmed: true}, true
		}}
		x.r.starter = st
		h := x.r.ReadHead(context.Background(), "refs/heads/main", x.next, testTimeout)
		if h.Result != HeadUnknown || !h.ContainmentUnconfirmed || st.reads != 1 {
			t.Fatalf("%+v after %d reads", h, st.reads)
		}
	})
}

func TestRefExistsHasThreeAnswers(t *testing.T) {
	x := newTxRepo(t)
	ctx := context.Background()
	if p := x.r.RefExists(ctx, "refs/heads/main", testTimeout); p.Presence != PresenceFound {
		t.Errorf("%+v", p)
	}
	if p := x.r.RefExists(ctx, "refs/heads/nothing", testTimeout); p.Presence != PresenceAbsent {
		t.Errorf("%+v", p)
	}
	x.r.starter = failingReads{}
	if p := x.r.RefExists(ctx, "refs/heads/nothing", testTimeout); p.Presence != PresenceUnknown || p.Err == nil {
		t.Errorf("a read that failed is not absent: %+v", p)
	}
	x.r.starter = timedOutReads{}
	if p := x.r.RefExists(ctx, "refs/heads/main", testTimeout); p.Presence != PresenceUnknown || !p.Interrupted {
		t.Errorf("%+v", p)
	}
}

func TestRefExistsConfigRefused(t *testing.T) {
	x := newTxRepo(t)
	f, err := os.OpenFile(filepath.Join(x.dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("[extra]\n\tkey = changed\n")
	_ = f.Close()
	p := x.r.RefExists(context.Background(), "refs/heads/main", testTimeout)
	if p.Presence != PresenceUnknown || CodeOf(p.Err) != CodeConfigRefused {
		t.Fatalf("%+v", p)
	}
}

func TestRefStorage(t *testing.T) {
	x := newTxRepo(t)
	answer := func(o Outcome, err error) StorageAnswer {
		x.r.starter = &readsStarter{override: func(p Process) (Outcome, bool) {
			if !slices.Contains(p.Args, "--show-ref-format") {
				t.Errorf("asked %v", p.Args)
			}
			return o, true
		}}
		return x.r.RefStorage(context.Background(), testTimeout)
	}
	if a := answer(Outcome{Stdout: []byte("files\n")}, nil); a.Kind != StorageFiles || a.Name != "files" {
		t.Errorf("%+v", a)
	}
	if a := answer(Outcome{Stdout: []byte("reftable\n")}, nil); a.Kind != StorageOther || a.Name != "reftable" {
		t.Errorf("%+v", a)
	}
	for name, o := range map[string]Outcome{
		"git failed":     {ExitCode: 129, Stderr: []byte("error: unknown option")},
		"git.timeout":    {ExitCode: -1, TimedOut: true},
		"signal":         {ExitCode: -1},
		"empty":          {},
		"not a name":     {Stdout: []byte("a b\n")},
		"failed, output": {ExitCode: 1, Stdout: []byte("files\n")},
	} {
		if a := answer(o, nil); a.Kind != StorageNoAnswer {
			t.Errorf("%s: %+v", name, a)
		}
	}
	if a := answer(Outcome{ExitCode: -1, TimedOut: true}, nil); !a.Interrupted {
		t.Errorf("%+v", a)
	}
	if a := answer(Outcome{Stdout: []byte("files\n"), ContainmentUnconfirmed: true}, nil); !a.ContainmentUnconfirmed {
		t.Errorf("%+v", a)
	}
}

func TestRefStorageConfigRefused(t *testing.T) {
	x := newTxRepo(t)
	f, err := os.OpenFile(filepath.Join(x.dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("[extra]\n\tkey = changed\n")
	_ = f.Close()
	a := x.r.RefStorage(context.Background(), testTimeout)
	if a.Kind != StorageNoAnswer || CodeOf(a.Err) != CodeConfigRefused {
		t.Fatalf("%+v", a)
	}
}

func TestRefStorageOfARealRepository(t *testing.T) {
	x := newTxRepo(t)
	a := x.r.RefStorage(context.Background(), testTimeout)
	switch a.Kind {
	case StorageFiles:
	case StorageNoAnswer:
		t.Skip("this git does not know the question")
	default:
		t.Fatalf("%+v", a)
	}
}

// --- an outcome that is not known ---

func TestReadBranchTip(t *testing.T) {
	x := newTxRepo(t)
	ctx := context.Background()
	rawGit(t, x.dir, "update-ref", "refs/heads/made", x.next)
	rawGit(t, x.dir, "update-ref", "refs/heads/ahead", x.c2)
	rawGit(t, x.dir, "update-ref", "refs/heads/child", rawGit(t, x.dir, "commit-tree", rawGit(t, x.dir, "rev-parse", x.next+"^{tree}"), "-p", x.next, "-m", "child"))
	tests := []struct {
		branch string
		want   BranchTip
		est    bool
	}{
		{"refs/heads/made", TipIsCommit, true},
		{"refs/heads/child", TipHasCommit, true},
		{"refs/heads/main", TipLacksCommit, false},
		{"refs/heads/ahead", TipLacksCommit, false},
		{"refs/heads/gone", TipAbsent, false},
	}
	for _, tc := range tests {
		got := x.r.ReadBranchTip(ctx, tc.branch, x.next, testTimeout)
		if got.Tip != tc.want || got.Tip.Established() != tc.est {
			t.Errorf("%s: %+v", tc.branch, got)
		}
	}
	x.r.starter = failingReads{}
	if got := x.r.ReadBranchTip(ctx, "refs/heads/made", x.next, testTimeout); got.Tip != TipUnreadable || got.Tip.Established() {
		t.Errorf("a failed read is no evidence: %+v", got)
	}
	x.r.starter = timedOutReads{}
	if got := x.r.ReadBranchTip(ctx, "refs/heads/made", x.next, testTimeout); got.Tip != TipUnreadable || !got.Interrupted {
		t.Errorf("%+v", got)
	}
}

func TestReadBranchTipAncestryReadFails(t *testing.T) {
	x := newTxRepo(t)
	x.r.starter = &readsStarter{override: func(p Process) (Outcome, bool) {
		return Outcome{ExitCode: 128, Stderr: []byte("fatal: bad object")}, slices.Contains(p.Args, "merge-base")
	}}
	got := x.r.ReadBranchTip(context.Background(), "refs/heads/main", x.next, testTimeout)
	if got.Tip != TipUnreadable || got.Tip.Established() {
		t.Fatalf("%+v", got)
	}
}

func TestReadBranchRefs(t *testing.T) {
	x := newTxRepo(t)
	ctx := context.Background()
	rawGit(t, x.dir, "branch", "made", x.c1)
	if got := x.r.ReadBranchRefs(ctx, "refs/heads/made", testTimeout); got.Exists != AnswerYes || got.HeadNames != AnswerNo {
		t.Errorf("%+v", got)
	}
	rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/made")
	if got := x.r.ReadBranchRefs(ctx, "refs/heads/made", testTimeout); got.Exists != AnswerYes || got.HeadNames != AnswerYes {
		t.Errorf("%+v", got)
	}
	if got := x.r.ReadBranchRefs(ctx, "refs/heads/nothing", testTimeout); got.Exists != AnswerNo || got.HeadNames != AnswerNo {
		t.Errorf("%+v", got)
	}
	rawGit(t, x.dir, "checkout", "-q", "--detach")
	rawGit(t, x.dir, "branch", "-q", "-D", "made")
	if got := x.r.ReadBranchRefs(ctx, "refs/heads/made", testTimeout); got.Exists != AnswerNo || got.HeadNames != AnswerNo {
		t.Errorf("%+v", got)
	}
	x.r.starter = failingReads{}
	if got := x.r.ReadBranchRefs(ctx, "refs/heads/made", testTimeout); got.Exists != AnswerNotAvailable || got.HeadNames != AnswerNotAvailable {
		t.Errorf("a read that failed is not a no: %+v", got)
	}
	x.r.starter = &readsStarter{override: func(p Process) (Outcome, bool) {
		return Outcome{ExitCode: 128, Stderr: []byte("fatal: x")}, slices.Contains(p.Args, "symbolic-ref")
	}}
	if got := x.r.ReadBranchRefs(ctx, "refs/heads/made", testTimeout); got.Exists != AnswerNo || got.HeadNames != AnswerNotAvailable {
		t.Errorf("each answer stands alone: %+v", got)
	}
}

// --- lock files ---

func TestLockFilesAreReportedAndNoneRemoved(t *testing.T) {
	x := newTxRepo(t)
	repo, err := x.r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(x.dir, ".git")
	branchLock := filepath.Join(gitDir, "refs", "heads", "main.lock")
	newLock := filepath.Join(gitDir, "refs", "heads", "made.lock")
	headLock := filepath.Join(gitDir, "HEAD.lock")
	write := func(p string) {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := LockFiles(repo, x.movePlan(), true); len(got) != 0 {
		t.Errorf("no file present, reported %v", got)
	}
	write(branchLock)
	write(newLock)
	if got := LockFiles(repo, x.movePlan(), true); !slices.Equal(got, []string{branchLock}) {
		t.Errorf("move: %v", got)
	}
	if got := LockFiles(repo, x.newBranchPlan(), true); !slices.Equal(got, []string{newLock}) {
		t.Errorf("new branch: %v", got)
	}
	write(headLock)
	if got := LockFiles(repo, x.newBranchPlan(), true); !slices.Equal(got, []string{newLock, headLock}) {
		t.Errorf("new branch and HEAD: %v", got)
	}
	if got := LockFiles(repo, x.detachedPlan(), true); !slices.Equal(got, []string{newLock, headLock}) {
		t.Errorf("detached: %v", got)
	}
	if got := LockFiles(repo, x.movePlan(), false); got != nil {
		t.Errorf("containment not confirmed empty: it looked and reported %v", got)
	}
	for _, p := range []string{branchLock, newLock, headLock} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("a lock file was removed: %v", err)
		}
	}
}

func TestLockFilesOfALinkedWorkTree(t *testing.T) {
	x := newTxRepo(t)
	wt := x.otherWorkTree(t)
	rawGit(t, wt, "branch", "-q", "elsewhere")
	r, err := NewRunner(Config{Binary: x.r.binary, WorkTree: wt, Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	common := filepath.Join(x.dir, ".git")
	branchLock := filepath.Join(common, "refs", "heads", "third.lock")
	headLock := filepath.Join(repo.GitDir, "HEAD.lock")
	for _, p := range []string{branchLock, headLock, filepath.Join(common, "HEAD.lock")} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	plan := RefPlan{Case: MoveCheckedOutBranch, Branch: "refs/heads/third", Parent: x.c1, Commit: x.next}
	got := LockFiles(repo, plan, true)
	// The work tree's own HEAD, not the main work tree's.
	if len(got) != 2 {
		t.Fatalf("%v", got)
	}
	want := []string{evalSymlinks(t, branchLock), evalSymlinks(t, headLock)}
	if g := []string{evalSymlinks(t, got[0]), evalSymlinks(t, got[1])}; !slices.Equal(g, want) {
		t.Errorf("%v, want %v", g, want)
	}
}

func evalSymlinks(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestKilledAfterPreparationReportsItsLockFiles(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	repo, err := x.r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	p := &points{at: map[string]func(Session){"prepared": func(s Session) { s.Kill(); _, _ = s.End() }}}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Reason != ReasonInterrupted {
		t.Fatalf("result %+v", res)
	}
	got := LockFiles(repo, x.movePlan(), !res.ContainmentUnconfirmed)
	var onDisk []string
	for _, l := range x.lockFiles(t) {
		if strings.HasSuffix(l, "main.lock") || strings.HasSuffix(l, "HEAD.lock") {
			onDisk = append(onDisk, l)
		}
	}
	slices.Sort(got)
	slices.Sort(onDisk)
	if !slices.Equal(got, onDisk) {
		t.Errorf("reported %v, present %v", got, onDisk)
	}
}

func TestPreparationRefusedByALockFileHasGitFailed(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	lock := filepath.Join(x.dir, ".git", "refs", "heads", "main.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Reason != ReasonGitFailed || res.Message == "" {
		t.Fatalf("result %+v", res)
	}
	repo, err := x.r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got := LockFiles(repo, x.movePlan(), true); !slices.Equal(got, []string{lock}) {
		t.Errorf("reported %v", got)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Errorf("the lock file was removed: %v", err)
	}
}

func TestLockFileWithARefChangedAfterwards(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	lock := filepath.Join(x.dir, ".git", "refs", "heads", "main.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Git cannot lock the ref; the ref is then moved by a program that writes it directly.
	plan := x.movePlan()
	p := &points{at: map[string]func(Session){"check": func(Session) {
		if err := os.WriteFile(filepath.Join(x.dir, ".git", "refs", "heads", "main"), []byte(x.c2+"\n"), 0o644); err != nil {
			t.Error(err)
		}
	}}}
	p.install(x)
	res := x.run(t, plan)
	if res.Ending != EndingRefused || res.Reason != ReasonRefChanged {
		t.Fatalf("result %+v", res)
	}
}

func TestNameCreatedByAnotherProgramBeforePreparation(t *testing.T) {
	x := newTxRepo(t)
	needTransactionGit(t, x.dir)
	p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, x.dir, "branch", "made", x.c2) }}}
	p.install(x)
	res := x.run(t, x.branchPlan())
	if res.Ending != EndingRefused || res.Reason != ReasonRefChanged {
		t.Fatalf("result %+v", res)
	}
	if got := x.ref(t, "refs/heads/made"); got != x.c2 {
		t.Errorf("made at %s: the other program's branch was touched", got)
	}
}

func TestNotKnownReadsAfterwards(t *testing.T) {
	x := newTxRepo(t)
	sess := &scriptedSession{replies: map[string][]string{"start": {"start: ok"}, "prepare": {"prepare: ok"}}}
	scripted(t, x, sess)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingNotKnown || !res.OrderBegun || res.Acknowledged {
		t.Fatalf("result %+v", res)
	}
	// Nothing is decided here: the refs are as they were and a separate call reads them.
	if got := x.r.ReadBranchTip(context.Background(), "refs/heads/main", x.next, testTimeout); got.Tip != TipLacksCommit {
		t.Errorf("%+v", got)
	}
	var cerr *RefusedError
	if errors.As(res.Err, &cerr) {
		t.Errorf("unexpected %v", res.Err)
	}
}

// --- each schedule, for commit and for /branch ---

// stagedReads runs the transaction and every read on the real git, and runs a function just
// before a numbered read is started: the first read is the check's, so the second is the first
// read the engine makes after a preparation that failed.
type stagedReads struct {
	ExecStarter
	n        int
	before   map[int]func()
	override func(n int, p Process) (Outcome, bool)
}

func (s *stagedReads) Start(ctx context.Context, p Process) (Outcome, error) {
	s.n++
	if f := s.before[s.n]; f != nil {
		f()
	}
	if s.override != nil {
		if o, ok := s.override(s.n, p); ok {
			return o, nil
		}
	}
	return s.ExecStarter.Start(ctx, p)
}

// planCase is one plan of a commit or a /branch, with how to make a ref the transaction compares
// differ from what it expects, and how to put it back.
type planCase struct {
	name    string
	plan    func(txRepo) RefPlan
	differ  func(t *testing.T, x txRepo)
	putBack func(t *testing.T, x txRepo)
}

func (c planCase) setUp(t *testing.T) (txRepo, RefPlan) {
	t.Helper()
	x := newTxRepo(t)
	plan := c.plan(x)
	if plan.Case != MoveCheckedOutBranch {
		needTransactionGit(t, x.dir)
	}
	if plan.Case == NewBranchFromDetached {
		rawGit(t, x.dir, "checkout", "-q", "--detach", x.c1)
	}
	return x, plan
}

func everyPlan() []planCase {
	moveBranch := func(t *testing.T, x txRepo) { rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c2) }
	putBranch := func(t *testing.T, x txRepo) { rawGit(t, x.dir, "update-ref", "refs/heads/main", x.c1) }
	repoint := func(t *testing.T, x txRepo) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other") }
	putHead := func(t *testing.T, x txRepo) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/main") }
	moveHead := func(t *testing.T, x txRepo) { rawGit(t, x.dir, "update-ref", "--no-deref", "HEAD", x.c2) }
	putDetached := func(t *testing.T, x txRepo) { rawGit(t, x.dir, "update-ref", "--no-deref", "HEAD", x.c1) }
	return []planCase{
		{"commit, the checked-out branch moved", txRepo.movePlan, moveBranch, putBranch},
		{"commit, a new branch from a branch", txRepo.newBranchPlan, repoint, putHead},
		{"commit, a new branch from a detached HEAD", txRepo.detachedPlan, moveHead, putDetached},
		{"/branch from a branch", txRepo.branchPlan, repoint, putHead},
		{"/branch from a detached HEAD", txRepo.branchDetachedPlan, moveHead, putDetached},
	}
}

func indexBytes(t *testing.T, x txRepo) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(x.dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// refsAsBefore says whether the run left HEAD, main and the new name as they were before it.
func refsAsBefore(t *testing.T, x txRepo, plan RefPlan) {
	t.Helper()
	if got := x.ref(t, "refs/heads/main"); got != x.c1 {
		t.Errorf("main at %s", got)
	}
	if plan.NewRef != "" && x.ref(t, plan.NewRef) != "" {
		t.Errorf("%s was created", plan.NewRef)
	}
	if plan.Case == NewBranchFromDetached {
		if x.head(t) != "" || x.ref(t, "HEAD") != x.c1 {
			t.Errorf("HEAD names %q at %s", x.head(t), x.ref(t, "HEAD"))
		}
	} else if x.head(t) != "refs/heads/main" {
		t.Errorf("HEAD names %q", x.head(t))
	}
}

// A difference present at preparation and gone at the engine's read is git_failed; a lock file
// that makes preparation fail with a compared ref then changed is ref_changed; the engine's read
// failing is git_failed. On the real git, for commit and for /branch.
func TestFailedPreparationSchedules(t *testing.T) {
	for _, c := range everyPlan() {
		t.Run(c.name+": a difference put back before the read", func(t *testing.T) {
			x, plan := c.setUp(t)
			x.r.starter = &stagedReads{before: map[int]func(){2: func() { c.putBack(t, x) }}}
			p := &points{at: map[string]func(Session){"check": func(Session) { c.differ(t, x) }}}
			p.install(x)
			res := x.run(t, plan)
			if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed || res.Reason != ReasonGitFailed || res.Message == "" {
				t.Fatalf("result %+v", res)
			}
			refsAsBefore(t, x, plan)
		})
		t.Run(c.name+": a lock file, and a compared ref then changed", func(t *testing.T) {
			x, plan := c.setUp(t)
			named := plan.NewRef
			if plan.Case == MoveCheckedOutBranch {
				named = plan.Branch
			}
			lock := filepath.Join(x.dir, ".git", filepath.FromSlash(named)+".lock")
			if err := os.WriteFile(lock, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			change := func() { c.differ(t, x) }
			if plan.Case == MoveCheckedOutBranch {
				// The branch's lock is held, so only a program that writes the ref file directly
				// changes it.
				change = func() {
					if err := os.WriteFile(filepath.Join(x.dir, ".git", "refs", "heads", "main"), []byte(x.c2+"\n"), 0o644); err != nil {
						t.Error(err)
					}
				}
			}
			x.r.starter = &stagedReads{before: map[int]func(){2: change}}
			res := x.run(t, plan)
			if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed || res.Reason != ReasonRefChanged {
				t.Fatalf("result %+v", res)
			}
			if _, err := os.Stat(lock); err != nil {
				t.Errorf("the lock file was removed: %v", err)
			}
		})
		t.Run(c.name+": the engine's read fails", func(t *testing.T) {
			x, plan := c.setUp(t)
			x.r.starter = &stagedReads{override: func(n int, _ Process) (Outcome, bool) {
				return Outcome{ExitCode: 128, Stderr: []byte("fatal: could not read")}, n >= 2
			}}
			p := &points{at: map[string]func(Session){"check": func(Session) { c.differ(t, x) }}}
			p.install(x)
			res := x.run(t, plan)
			if res.Ending != EndingRefused || res.Reason != ReasonGitFailed || len(res.Compared) == 0 {
				t.Fatalf("result %+v", res)
			}
			for _, read := range res.Compared {
				if read.Result != ReadFailed {
					t.Errorf("compared %+v", read)
				}
			}
		})
	}
}

// The process is ended by git.timeout at preparation while a compared ref also differs:
// interrupted, and no read decides otherwise. The same where git's reply to the request to prepare
// is not one the engine can read; and that reply with every compared ref as expected, or one found
// changed. For commit and for /branch.
func TestPreparationEndedByTheTimeLimitOrNotReadable(t *testing.T) {
	timedOut := Outcome{ExitCode: -1, TimedOut: true, Stderr: []byte("error: timed out")}
	for _, c := range everyPlan() {
		for _, tc := range []struct {
			name    string
			reply   []string
			outcome Outcome
			differ  bool
			reason  RefusalReason
		}{
			{"git.timeout at preparation, a compared ref differing", nil, timedOut, true, ReasonInterrupted},
			{"a reply not readable, every compared ref as expected", []string{"prepare: what"}, Outcome{}, false, ReasonGitFailed},
			{"a reply not readable, a compared ref changed", []string{"prepare: what"}, Outcome{}, true, ReasonRefChanged},
			{"a reply not readable, then git.timeout", []string{"prepare: what"}, timedOut, true, ReasonInterrupted},
		} {
			t.Run(c.name+": "+tc.name, func(t *testing.T) {
				x := newTxRepo(t)
				plan := c.plan(x)
				if plan.Case == NewBranchFromDetached {
					rawGit(t, x.dir, "checkout", "-q", "--detach", x.c1)
				}
				replies := map[string][]string{"start": {"start: ok"}}
				if tc.reply != nil {
					replies["prepare"] = tc.reply
				}
				sess := &scriptedSession{replies: replies, outcome: tc.outcome}
				hooks := map[string]func(){}
				if tc.differ {
					hooks["prepare"] = func() { c.differ(t, x) }
				}
				hooked(x, sess, hooks, nil)
				res := x.run(t, plan)
				if res.Ending != EndingRefused || res.Reason != tc.reason || res.OrderBegun {
					t.Fatalf("result %+v, want reason %s", res, tc.reason)
				}
				if tc.reason == ReasonInterrupted && (!res.Interrupted || len(res.Compared) != 0) {
					t.Errorf("result %+v", res)
				}
				if tc.reason != ReasonInterrupted && len(res.Compared) == 0 {
					t.Errorf("the compared refs were not read: %+v", res)
				}
				if slices.Contains(sess.sent, "commit") {
					t.Error("the order to publish was sent")
				}
			})
		}
	}
}

// With a lock file already present on a ref the transaction names (HEAD.lock, for a new branch),
// git fails at preparation with every compared ref as expected: git_failed, git's message
// returned beside it, and the index unchanged. For commit and for /branch.
func TestALockFileAlreadyPresent(t *testing.T) {
	for _, c := range everyPlan() {
		t.Run(c.name, func(t *testing.T) {
			x, plan := c.setUp(t)
			lock := filepath.Join(x.dir, ".git", "HEAD.lock")
			if plan.Case == MoveCheckedOutBranch {
				lock = filepath.Join(x.dir, ".git", "refs", "heads", "main.lock")
			}
			if err := os.WriteFile(lock, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			index := indexBytes(t, x)
			res := x.run(t, plan)
			if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed || res.Reason != ReasonGitFailed {
				t.Fatalf("result %+v", res)
			}
			if !strings.Contains(res.Message, ".lock") {
				t.Errorf("git's message is not returned: %q", res.Message)
			}
			for _, read := range res.Compared {
				if read.Result != ReadExpected {
					t.Errorf("compared %+v", read)
				}
			}
			refsAsBefore(t, x, plan)
			if !slices.Equal(indexBytes(t, x), index) {
				t.Error("the index changed")
			}
			if _, err := os.Stat(lock); err != nil {
				t.Errorf("the lock file was removed: %v", err)
			}
		})
	}
}

// Preparation fails for a cause that is neither a difference nor a lock: the commit object, or
// for /branch the tip's object, removed from the repository. git_failed. The object is removed
// before the transaction starts: a recent git refuses an update whose object is missing
// as it queues the update, an older one at preparation, and either way no acknowledgement of
// preparation is read.
func TestAnObjectRemovedFailsPreparation(t *testing.T) {
	for _, c := range everyPlan() {
		t.Run(c.name, func(t *testing.T) {
			x, plan := c.setUp(t)
			id := plan.Commit
			if err := os.Remove(filepath.Join(x.dir, ".git", "objects", id[:2], id[2:])); err != nil {
				t.Fatalf("removing %s: %v", id, err)
			}
			res := x.run(t, plan)
			if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed || res.Reason != ReasonGitFailed {
				t.Fatalf("result %+v", res)
			}
			if !strings.Contains(res.Message, plan.Commit) {
				t.Errorf("git's message: %q", res.Message)
			}
			if plan.NewRef != "" && x.ref(t, plan.NewRef) != "" {
				t.Errorf("%s was created", plan.NewRef)
			}
		})
	}
}

// The check's read fails: git_failed, not ref_changed. For commit and for /branch.
func TestCheckReadFailsIsGitFailed(t *testing.T) {
	for _, c := range everyPlan() {
		t.Run(c.name, func(t *testing.T) {
			x := newTxRepo(t)
			sess := &scriptedSession{replies: happyReplies()}
			x.r.starter = &readsStarter{sess: sess, override: func(Process) (Outcome, bool) {
				return Outcome{ExitCode: 128, Stderr: []byte("fatal: could not read")}, true
			}}
			res := x.run(t, c.plan(x))
			if res.Ending != EndingRefused || res.Reason != ReasonGitFailed || res.Check[0].Result != ReadFailed {
				t.Fatalf("result %+v", res)
			}
			if slices.Contains(sess.sent, "prepare") {
				t.Error("git was asked to prepare")
			}
		})
	}
}

// /branch: another program creates the name after the checks of section 5 and preparation fails.
// The name still there at the engine's read is ref_changed; deleted by then with HEAD as expected,
// git_failed; deleted and HEAD changed, ref_changed.
func TestBranchNameCreatedByAnotherProgram(t *testing.T) {
	for _, c := range everyPlan()[3:] {
		for _, tc := range []struct {
			name   string
			before func(t *testing.T, x txRepo)
			reason RefusalReason
		}{
			{"the name still there", func(*testing.T, txRepo) {}, ReasonRefChanged},
			{"the name deleted, HEAD as expected", func(t *testing.T, x txRepo) { rawGit(t, x.dir, "update-ref", "-d", "refs/heads/made") }, ReasonGitFailed},
			{"the name deleted, HEAD changed", func(t *testing.T, x txRepo) {
				rawGit(t, x.dir, "update-ref", "-d", "refs/heads/made")
				c.differ(t, x)
			}, ReasonRefChanged},
		} {
			t.Run(c.name+": "+tc.name, func(t *testing.T) {
				x, plan := c.setUp(t)
				x.r.starter = &stagedReads{before: map[int]func(){2: func() { tc.before(t, x) }}}
				p := &points{at: map[string]func(Session){"check": func(Session) { rawGit(t, x.dir, "update-ref", "refs/heads/made", x.c2) }}}
				p.install(x)
				res := x.run(t, plan)
				if res.Ending != EndingRefused || res.Failure != FailurePrepareFailed || res.Reason != tc.reason {
					t.Fatalf("result %+v, want %s", res, tc.reason)
				}
			})
		}
	}
}

// The checked-out branch is moved and git is killed after it has acknowledged preparation, the
// order not begun, its containment confirmed: interrupted, the branch and HEAD unchanged, the lock
// files on the branch and on HEAD reported, and none removed.
func TestKilledAfterPreparationLeavesItsLockFilesInPlace(t *testing.T) {
	x := newTxRepo(t)
	repo, err := x.r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	p := &points{at: map[string]func(Session){"prepared": func(s Session) { s.Kill(); _, _ = s.End() }}}
	p.install(x)
	res := x.run(t, x.movePlan())
	if res.Ending != EndingRefused || res.Reason != ReasonInterrupted || res.OrderBegun || res.ContainmentUnconfirmed {
		t.Fatalf("result %+v", res)
	}
	refsAsBefore(t, x, x.movePlan())
	want := []string{filepath.Join(repo.GitDir, "refs", "heads", "main.lock"), filepath.Join(repo.GitDir, "HEAD.lock")}
	got := LockFiles(repo, x.movePlan(), true)
	if !slices.Equal(got, want) {
		t.Fatalf("reported %v, want %v", got, want)
	}
	for _, l := range want {
		if _, err := os.Stat(l); err != nil {
			t.Errorf("a lock file was removed: %v", err)
		}
	}
}

// After git's acknowledgement and before step 9's reads (the third test point), HEAD is repointed,
// or the new branch moved: step 9 reads moved.
func TestNewBranchChangedAfterGitHasWrittenIt(t *testing.T) {
	for name, act := range map[string]func(t *testing.T, x txRepo){
		"HEAD repointed":       func(t *testing.T, x txRepo) { rawGit(t, x.dir, "symbolic-ref", "HEAD", "refs/heads/other") },
		"the new branch moved": func(t *testing.T, x txRepo) { rawGit(t, x.dir, "update-ref", "refs/heads/made", x.c2) },
	} {
		t.Run(name, func(t *testing.T) {
			x, plan := everyPlan()[1].setUp(t)
			p := &points{at: map[string]func(Session){"published": func(Session) { act(t, x) }}}
			p.install(x)
			if res := x.run(t, plan); res.Ending != EndingPublished {
				t.Fatalf("result %+v", res)
			}
			if h := x.r.ReadHead(context.Background(), plan.NewRef, plan.Commit, testTimeout); h.Result != HeadMoved {
				t.Fatalf("%+v", h)
			}
		})
	}
}

// A repository whose ref storage is not files: git positively names it.
func TestRefStorageOtherThanFiles(t *testing.T) {
	isolate(t)
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	tree := t.TempDir()
	if out, err := exec.Command(bin, "init", "-q", "--ref-format=reftable", tree).CombinedOutput(); err != nil {
		t.Skipf("this git cannot make a reftable repository: %s", out)
	}
	r, err := NewRunner(Config{Binary: bin, WorkTree: tree, Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	adopt(t, r)
	if a := r.RefStorage(context.Background(), testTimeout); a.Kind != StorageOther || a.Name != "reftable" {
		t.Fatalf("%+v", a)
	}
}
