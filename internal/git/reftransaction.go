package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RefCase is which of the three cases of v14 addendum 1, section 2, "The cases", a transaction is.
// /branch has the last two, with the commit the parent.
type RefCase int

const (
	// MoveCheckedOutBranch moves the checked-out branch to the commit.
	MoveCheckedOutBranch RefCase = iota + 1
	// NewBranchFromBranch creates a branch, with a branch checked out, and points HEAD at it.
	NewBranchFromBranch
	// NewBranchFromDetached creates a branch, with HEAD detached, and points HEAD at it.
	NewBranchFromDetached
)

// RefPlan is what a ref transaction is asked to do. Everything in it was established before: the
// branch and the parent by the checks of v14 section 5, the commit by step 5.
type RefPlan struct {
	Case RefCase
	// Branch is the checked-out branch, as a full ref name ("refs/heads/main"): the branch moved,
	// or the old branch of a new one. Empty for a detached HEAD.
	Branch string
	// Parent is the commit the branch was at, or the commit a detached HEAD was at.
	Parent string
	// NewRef is the full ref name of the branch to create. Empty for MoveCheckedOutBranch.
	NewRef string
	// Commit is the commit that is published: the new commit, or for /branch the parent.
	Commit string
}

func (p RefPlan) validate() error {
	branch := func(name, v string) error {
		if !strings.HasPrefix(v, "refs/heads/") || !isRefName(v) {
			return fmt.Errorf("%w: %s %q is not a full branch name", ErrArgument, name, v)
		}
		return nil
	}
	if !objectIDPattern.MatchString(p.Parent) || !objectIDPattern.MatchString(p.Commit) {
		return fmt.Errorf("%w: the parent and the commit must be object ids", ErrArgument)
	}
	switch p.Case {
	case MoveCheckedOutBranch:
		if p.NewRef != "" {
			return fmt.Errorf("%w: moving the checked-out branch creates no ref", ErrArgument)
		}
		return branch("the branch", p.Branch)
	case NewBranchFromBranch:
		if err := branch("the branch", p.Branch); err != nil {
			return err
		}
		if p.Branch == p.NewRef {
			return fmt.Errorf("%w: the new branch is the checked-out branch", ErrArgument)
		}
		return branch("the new branch", p.NewRef)
	case NewBranchFromDetached:
		if p.Branch != "" {
			return fmt.Errorf("%w: a detached HEAD has no branch", ErrArgument)
		}
		return branch("the new branch", p.NewRef)
	}
	return fmt.Errorf("%w: unknown case %d", ErrArgument, p.Case)
}

// commands are the lines queued between the opening of the transaction and the request to prepare:
// the writes of the table of section 2, which git compares at preparation.
func (p RefPlan) lines() []string {
	switch p.Case {
	case MoveCheckedOutBranch:
		return []string{"update " + p.Branch + " " + p.Commit + " " + p.Parent}
	case NewBranchFromBranch:
		return []string{"create " + p.NewRef + " " + p.Commit, "symref-update HEAD " + p.NewRef + " ref " + p.Branch}
	default:
		return []string{"create " + p.NewRef + " " + p.Commit, "symref-update HEAD " + p.NewRef + " oid " + p.Parent}
	}
}

// ReadResult is the result of one read of the check: the three results v14 addendum 1, section 3,
// "Reads that fail, and reads that differ", keeps apart.
type ReadResult int

const (
	// ReadExpected: the read succeeded and shows the expected state.
	ReadExpected ReadResult = iota
	// ReadDiffers: the read succeeded and shows another state.
	ReadDiffers
	// ReadFailed: the read failed. It shows nothing either way and is never a difference.
	ReadFailed
)

func (r ReadResult) String() string {
	return [...]string{"expected", "differs", "failed"}[r]
}

// CheckRead is one read of the check.
type CheckRead struct {
	// What names what was read.
	What   string
	Result ReadResult
	// Found is what a read that succeeded found: a target, a tip, or "" for an absent ref or a
	// detached HEAD.
	Found string
	// Err is why a read failed. It is a *RefusedError for config_refused.
	Err error
	// Interrupted is set for a read whose process ended by signal or by the time limit.
	Interrupted bool
	// Unconfirmed is the starter's: the read's process could not be confirmed ended.
	Unconfirmed bool
}

// TransactionEnding is how the transaction ended, as v14 addendum 1, section 2, "How step 8
// ends", names the endings that this package can tell. The ending in which containment is not
// confirmed is the starter's and the caller's.
type TransactionEnding int

const (
	// EndingRefused: the order to publish did not reach git, because it was never begun. Nothing
	// was published and the engine changed no ref.
	EndingRefused TransactionEnding = iota + 1
	// EndingPublished: git acknowledged publication.
	EndingPublished
	// EndingNotKnown: the engine began to send the order and read no valid acknowledgement of
	// publication.
	EndingNotKnown
	// EndingContainmentUnverified: a process of step 8 was not confirmed ended by the starter. It is
	// tested first and whatever the engine had read or sent, an acknowledgement of publication
	// included, does not change it. Holding the gate and the index lock on it is the engine's.
	EndingContainmentUnverified
)

// RefusalReason is the reason of a refused ending, as v14 addendum 1, section 2, "How step 8
// ends", decides it: by the engine's own observations, never by reading git's message, and by the
// first of these that applies.
type RefusalReason string

const (
	ReasonConfigRefused RefusalReason = "config_refused"
	ReasonInterrupted   RefusalReason = "interrupted"
	ReasonRefChanged    RefusalReason = "ref_changed"
	ReasonGitFailed     RefusalReason = "git_failed"
)

// FailureKind says what a transaction that did not publish ran into. It is the engine's own
// observation, not git's message; the caller decides the reason from it.
type FailureKind int

const (
	// FailureNone is for a transaction that published.
	FailureNone FailureKind = iota
	// FailureCheckDiffers: a read of the check positively shows another state.
	FailureCheckDiffers
	// FailureCheckFailed: a read of the check failed.
	FailureCheckFailed
	// FailureConfigRefused: the configuration comparison refused a process.
	FailureConfigRefused
	// FailureInterrupted: a process ended by signal or by the time limit, the order not begun.
	FailureInterrupted
	// FailurePrepareFailed: git reported the preparation (or the opening) as failed.
	FailurePrepareFailed
	// FailureUnreadable: git's reply to the opening or to the request to prepare is not one the
	// engine can read as an acknowledgement.
	FailureUnreadable
	// FailureProcessEnded: the process could not be started, or ended without a failure of its
	// own, before or after it acknowledged preparation, the order not begun.
	FailureProcessEnded
)

// TransactionResult is what RunRefTransaction reports.
type TransactionResult struct {
	Ending TransactionEnding
	// Failure is why a refused transaction was refused; FailureNone for the other endings.
	Failure FailureKind
	// Reason is the reason of an EndingRefused, by the first that applies: config_refused,
	// interrupted, ref_changed, git_failed. It is empty for every other ending.
	Reason RefusalReason
	// OrderBegun: the engine began to send the order to publish.
	OrderBegun bool
	// Acknowledged: the engine read a valid acknowledgement of publication.
	Acknowledged bool
	// Interrupted: a process of the transaction, or a read it made, was ended by signal or by
	// git.timeout.
	Interrupted bool
	// ContainmentUnconfirmed: the starter did not confirm that a process of the transaction, or a
	// read it made, was contained and gone. The ending is then EndingContainmentUnverified.
	ContainmentUnconfirmed bool
	// Message is git's own message, when git gave one. It is recorded and decides nothing.
	Message string
	// Err is the error behind the failure, where there is one.
	Err error
	// Check is the reads of the check, in the order made; the last one is the one that stopped it.
	Check []CheckRead
	// Compared are the reads the engine made, once each, of the refs the transaction compares,
	// after a preparation that failed or a reply to it that could not be read.
	Compared []CheckRead
}

// transactionPoints are the three test points of v14 addendum 1, section 4. Only a test sets
// them; with none set they do nothing. Each is given the live session, so that a test can end the
// process's input at that point.
type transactionPoints struct {
	// afterCheck runs after the check and before the request to prepare.
	afterCheck func(Session)
	// afterPrepared runs after git's acknowledgement of preparation and before the order.
	afterPrepared func(Session)
	// afterPublished runs after git's acknowledgement of publication, once the process has ended,
	// before the caller's next step.
	afterPublished func(Session)
}

func (r *Runner) testPoints() transactionPoints {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.points
}

// RunRefTransaction drives one git ref transaction (v14 addendum 1, section 2): git is started and
// the transaction opened, with that opening acknowledged, before any change is queued, so that
// nothing can be published before the order; the changes are queued; the check of the case is
// made; git is asked to prepare; and only on its acknowledgement is it ordered to publish. Each
// process is run as v14 section 8 runs one; the reads are reads. It does not read a file of the
// work tree and starts no process between the check and the request to prepare.
//
// An error is returned only for a plan that is not valid, a runner that cannot run a session and a
// caller that gave up; every ending of the transaction is a TransactionResult.
func (r *Runner) RunRefTransaction(ctx context.Context, plan RefPlan, timeout time.Duration) (TransactionResult, error) {
	if err := plan.validate(); err != nil {
		return TransactionResult{}, err
	}
	sess, err := r.startSession(ctx, Command{Name: "update-ref", Flags: []string{"--no-deref", "--stdin"}}, timeout, readEnvironment)
	if err != nil {
		if errors.Is(err, ErrNotInteractive) || errors.Is(err, ErrArgument) || ctx.Err() != nil {
			return TransactionResult{}, err
		}
		res := TransactionResult{Ending: EndingRefused, Failure: processFailure(err), Err: err}
		(&refTransaction{}).finalize(&res)
		return res, nil
	}
	t := &refTransaction{r: r, sess: sess, plan: plan, points: r.testPoints()}
	defer t.abandon()
	res, err := t.run(ctx, timeout)
	if err != nil {
		return TransactionResult{}, err
	}
	t.finalize(&res)
	return res, nil
}

// processFailure is the failure of a process that could not be started.
func processFailure(err error) FailureKind {
	if CodeOf(err) == CodeConfigRefused {
		return FailureConfigRefused
	}
	return FailureProcessEnded
}

// startSession is start for a process the caller talks to.
func (r *Runner) startSession(ctx context.Context, c Command, timeout time.Duration, extra map[string]string) (Session, error) {
	s, ok := r.starter.(InteractiveStarter)
	if !ok {
		return nil, ErrNotInteractive
	}
	p, err := r.process(c, timeout, extra)
	if err != nil {
		return nil, err
	}
	return s.StartSession(ctx, p)
}

type refTransaction struct {
	r      *Runner
	sess   Session
	plan   RefPlan
	points transactionPoints
	done   bool

	orderBegun, acknowledged bool
	interrupted, unconfirmed bool
}

// finalize says which ending the transaction reached and, for a refusal, why, from what the
// engine itself did and read and from how each process ended, never from git's message.
func (t *refTransaction) finalize(res *TransactionResult) {
	res.OrderBegun, res.Acknowledged = t.orderBegun, t.acknowledged
	res.Interrupted, res.ContainmentUnconfirmed = t.interrupted, t.unconfirmed
	reads := append(append([]CheckRead(nil), res.Check...), res.Compared...)
	configRefused, differs := res.Failure == FailureConfigRefused, res.Failure == FailureCheckDiffers
	interrupted := res.Failure == FailureInterrupted || t.interrupted
	for _, read := range reads {
		res.Interrupted = res.Interrupted || read.Interrupted
		res.ContainmentUnconfirmed = res.ContainmentUnconfirmed || read.Unconfirmed
		configRefused = configRefused || CodeOf(read.Err) == CodeConfigRefused
		interrupted = interrupted || read.Interrupted
		differs = differs || read.Result == ReadDiffers
	}
	if res.Ending == EndingRefused {
		switch {
		case configRefused:
			res.Reason = ReasonConfigRefused
		case interrupted:
			res.Reason = ReasonInterrupted
		case differs:
			res.Reason = ReasonRefChanged
		default:
			res.Reason = ReasonGitFailed
		}
	}
	if res.ContainmentUnconfirmed {
		res.Ending, res.Reason = EndingContainmentUnverified, ""
	}
}

// abandon ends the process, if the transaction has not already. With the input closed and no order
// sent, git abandons what it was given.
func (t *refTransaction) abandon() {
	if t.done {
		return
	}
	_, _ = t.end()
}

// end closes the input and waits for the process, and says how it ended.
func (t *refTransaction) end() (Outcome, error) {
	t.done = true
	o, err := t.sess.End()
	t.unconfirmed = t.unconfirmed || o.ContainmentUnconfirmed
	t.interrupted = t.interrupted || o.TimedOut || o.ExitCode < 0
	return o, err
}

func (t *refTransaction) refused(kind FailureKind, msg string, err error, check []CheckRead) (TransactionResult, error) {
	return TransactionResult{Ending: EndingRefused, Failure: kind, Message: msg, Err: err, Check: check}, nil
}

// endedFailure is the refusal for a process that ended, or that gave a reply that is not an
// acknowledgement, before the order was begun. The process is ended first: how it ended decides.
func (t *refTransaction) endedFailure(ctx context.Context, fallback FailureKind, check []CheckRead) (TransactionResult, error) {
	_ = t.sess.CloseInput()
	o, err := t.end()
	if err != nil {
		if ctx.Err() != nil {
			return TransactionResult{}, ctx.Err()
		}
		return t.refused(FailureProcessEnded, "", err, check)
	}
	msg := strings.TrimSpace(string(o.Stderr))
	switch {
	case o.TimedOut || o.ExitCode < 0:
		return t.refused(FailureInterrupted, msg, nil, check)
	case fallback == FailureProcessEnded && o.ExitCode != 0 && msg != "":
		// Git died with a message of its own while the request was still being written (it
		// can refuse a queued update at once); that is git reporting a failure, however the race went.
		return t.refused(FailurePrepareFailed, msg, nil, check)
	case fallback == FailurePrepareFailed && o.ExitCode == 0 && msg == "":
		return t.refused(FailureProcessEnded, msg, nil, check)
	}
	return t.refused(fallback, msg, nil, check)
}

// preparationFailed is endedFailure for a request to prepare that failed or whose reply could not
// be read. It then reads each ref the transaction compared, once, for the reason (v14 addendum 1,
// section 2, "How step 8 ends"). It reads nothing when the reason is already decided as
// config_refused or interrupted, or when a process is not confirmed ended: no process is started
// then.
func (t *refTransaction) preparationFailed(ctx context.Context, timeout time.Duration, fallback FailureKind, check []CheckRead) (TransactionResult, error) {
	res, err := t.endedFailure(ctx, fallback, check)
	if err != nil || res.Failure == FailureInterrupted || res.Failure == FailureConfigRefused || t.unconfirmed {
		return res, err
	}
	res.Compared = t.r.compareReads(ctx, t.plan, timeout)
	if ctx.Err() != nil {
		return TransactionResult{}, ctx.Err()
	}
	return res, nil
}

// expectReply reads one line and compares it with the acknowledgement. A reply that is not one is
// returned as ok == false with the line, if one was read.
func (t *refTransaction) expectReply(want string) (line string, ok bool, err error) {
	line, err = t.sess.Recv()
	if err != nil {
		return "", false, err
	}
	return line, line == want, nil
}

func (t *refTransaction) run(ctx context.Context, timeout time.Duration) (TransactionResult, error) {
	// The opening, acknowledged, before anything is queued.
	if _, err := t.sess.Send("start\n"); err != nil {
		return t.endedFailure(ctx, FailureProcessEnded, nil)
	}
	if _, ok, err := t.expectReply("start: ok"); err != nil {
		return t.endedFailure(ctx, FailurePrepareFailed, nil)
	} else if !ok {
		return t.endedFailure(ctx, FailureUnreadable, nil)
	}
	if _, err := t.sess.Send(strings.Join(t.plan.lines(), "\n") + "\n"); err != nil {
		return t.endedFailure(ctx, FailureProcessEnded, nil)
	}

	check, failure, msg, cerr := t.r.checkRefs(ctx, t.plan, timeout)
	if failure != FailureNone {
		if ctx.Err() != nil {
			return TransactionResult{}, ctx.Err()
		}
		// End the process first: how it ends is part of the classification.
		_ = t.sess.CloseInput()
		if _, eerr := t.end(); eerr != nil && ctx.Err() != nil {
			return TransactionResult{}, ctx.Err()
		}
		return t.refused(failure, msg, cerr, check)
	}
	if t.points.afterCheck != nil {
		t.points.afterCheck(t.sess)
	}

	// Preparation: git takes its locks and compares each expected value.
	if _, err := t.sess.Send("prepare\n"); err != nil {
		return t.preparationFailed(ctx, timeout, FailureProcessEnded, check)
	}
	if _, ok, err := t.expectReply("prepare: ok"); err != nil {
		return t.preparationFailed(ctx, timeout, FailurePrepareFailed, check)
	} else if !ok {
		return t.preparationFailed(ctx, timeout, FailureUnreadable, check)
	}
	if t.points.afterPrepared != nil {
		t.points.afterPrepared(t.sess)
	}

	// The order to publish. From the first byte written, the engine cannot say what git did.
	n, err := t.sess.Send("commit\n")
	if err != nil && n == 0 {
		return t.endedFailure(ctx, FailureProcessEnded, check)
	}
	t.orderBegun = true
	_, ok, rerr := t.expectReply("commit: ok")
	if err != nil || rerr != nil || !ok {
		_ = t.sess.CloseInput()
		o, eerr := t.end()
		res := TransactionResult{Ending: EndingNotKnown, Message: strings.TrimSpace(string(o.Stderr)), Check: check}
		if eerr != nil && ctx.Err() != nil {
			return TransactionResult{}, ctx.Err()
		}
		return res, nil
	}
	t.acknowledged = true
	_ = t.sess.CloseInput()
	o, eerr := t.end()
	if eerr != nil && ctx.Err() != nil {
		return TransactionResult{}, ctx.Err()
	}
	if t.points.afterPublished != nil {
		t.points.afterPublished(t.sess)
	}
	return TransactionResult{Ending: EndingPublished, Message: strings.TrimSpace(string(o.Stderr)), Check: check}, nil
}

// checkRefs makes the reads the case's row of the table names, in order, and goes on only if each
// read succeeded and positively shows the expected state. It returns the reads made and, if the
// check did not pass, why.
func (r *Runner) checkRefs(ctx context.Context, plan RefPlan, timeout time.Duration) (reads []CheckRead, failure FailureKind, msg string, err error) {
	var read CheckRead
	switch plan.Case {
	case MoveCheckedOutBranch:
		read = r.checkHeadNames(ctx, plan.Branch, timeout)
	case NewBranchFromBranch:
		read = r.checkTip(ctx, plan.Branch, plan.Parent, timeout)
	case NewBranchFromDetached:
		read = r.checkHeadNames(ctx, "", timeout)
	}
	reads = append(reads, read)
	switch {
	case read.Unconfirmed:
		// A process not confirmed gone: nothing more is started, whatever the read showed.
		return reads, FailureCheckFailed, "", read.Err
	case read.Result == ReadExpected:
		return reads, FailureNone, "", nil
	case read.Result == ReadDiffers:
		return reads, FailureCheckDiffers, "", nil
	case CodeOf(read.Err) == CodeConfigRefused:
		return reads, FailureConfigRefused, "", read.Err
	case read.Interrupted:
		return reads, FailureInterrupted, "", read.Err
	}
	return reads, FailureCheckFailed, "", read.Err
}

// failedRead is a read that failed, as an Outcome or an error says.
func failedRead(what string, o Outcome, err error) CheckRead {
	read := CheckRead{What: what, Result: ReadFailed, Err: err}
	if err == nil {
		read.Interrupted = o.TimedOut || o.ExitCode < 0
		read.Err = fmt.Errorf("git: reading %s failed (exit %d): %s", what, o.ExitCode, strings.TrimSpace(string(o.Stderr)))
	}
	return read
}

// checkHeadNames reads HEAD's own target, without following it further (git compares HEAD that
// way, section 6). With want empty it requires HEAD to be detached.
func (r *Runner) checkHeadNames(ctx context.Context, want string, timeout time.Duration) CheckRead {
	what := "the branch HEAD names"
	o, err := r.read(ctx, Command{Name: "symbolic-ref", Flags: []string{"--quiet", "--no-recurse"}, Operands: []string{"HEAD"}}, timeout)
	if err != nil || o.TimedOut {
		return readOf(failedRead(what, o, err), o)
	}
	switch {
	case o.ExitCode == 0:
		target := strings.TrimSpace(string(o.Stdout))
		if target != "" && target == want {
			return readOf(CheckRead{What: what, Result: ReadExpected, Found: target}, o)
		}
		return readOf(CheckRead{What: what, Result: ReadDiffers, Found: target}, o)
	case o.ExitCode == 1 && strings.TrimSpace(string(o.Stderr)) == "":
		// With --quiet, git says by this exit status alone that HEAD is not a symbolic ref.
		if want == "" {
			return readOf(CheckRead{What: what, Result: ReadExpected}, o)
		}
		return readOf(CheckRead{What: what, Result: ReadDiffers}, o)
	}
	return readOf(failedRead(what, o, nil), o)
}

// checkTip reads the commit a branch resolves to. A branch that the read positively finds absent
// is a difference.
func (r *Runner) checkTip(ctx context.Context, branch, want string, timeout time.Duration) CheckRead {
	what := "the tip of " + branch
	o, err := r.read(ctx, Command{Name: "rev-parse", Flags: []string{"--verify", "--quiet"}, Revisions: []string{branch}}, timeout)
	if err != nil || o.TimedOut {
		return readOf(failedRead(what, o, err), o)
	}
	switch {
	case o.ExitCode == 0:
		tip := strings.TrimSpace(string(o.Stdout))
		if tip == want {
			return readOf(CheckRead{What: what, Result: ReadExpected, Found: tip}, o)
		}
		return readOf(CheckRead{What: what, Result: ReadDiffers, Found: tip}, o)
	case o.ExitCode == 1 && strings.TrimSpace(string(o.Stderr)) == "":
		return readOf(CheckRead{What: what, Result: ReadDiffers}, o)
	}
	return readOf(failedRead(what, o, nil), o)
}
