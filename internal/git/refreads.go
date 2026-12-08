package git

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// This file holds the reads that follow step 8 and the ones made before it: v14 addendum 1, section
// 3, "Reads that fail, and reads that differ" and "What step 9 reads"; section 2, "The ref
// storage", "Lock files left behind" and "/branch". Each read is a read under v14 section 8 and
// each result is one of three: it shows the expected state, it shows another, or it failed and
// shows neither.

// readOf makes the CheckRead of a read that ran: the Outcome's containment is carried on it, so
// that a caller can tell the ending in which containment is unverified.
func readOf(read CheckRead, o Outcome) CheckRead {
	read.Unconfirmed = o.ContainmentUnconfirmed
	return read
}

// checkHeadCommit reads the commit HEAD resolves to, for the transaction's own comparison of HEAD
// when it is detached. git log with no revision reads HEAD.
func (r *Runner) checkHeadCommit(ctx context.Context, want string, timeout time.Duration) CheckRead {
	what := "the commit HEAD resolves to"
	o, err := r.read(ctx, Command{Name: "log", Flags: []string{"--first-parent"}, Options: []Option{{Name: "--max-count", Value: "1"}, {Name: "--format", Value: commitLine}}}, timeout)
	if err != nil || o.TimedOut || o.ExitCode != 0 {
		return readOf(failedRead(what, o, err), o)
	}
	id, _, perr := parseCommitLine(string(o.Stdout))
	if perr != nil {
		return readOf(CheckRead{What: what, Result: ReadFailed, Err: perr}, o)
	}
	if id == want {
		return readOf(CheckRead{What: what, Result: ReadExpected, Found: id}, o)
	}
	return readOf(CheckRead{What: what, Result: ReadDiffers, Found: id}, o)
}

// checkAbsent reads whether a name exists, for a name the transaction was to create: found absent
// is the expected state, and a name found is a difference.
func (r *Runner) checkAbsent(ctx context.Context, name string, timeout time.Duration) CheckRead {
	what := "whether " + name + " exists"
	o, err := r.read(ctx, Command{Name: "rev-parse", Flags: []string{"--verify", "--quiet"}, Revisions: []string{name}}, timeout)
	if err != nil || o.TimedOut {
		return readOf(failedRead(what, o, err), o)
	}
	switch {
	case o.ExitCode == 0:
		return readOf(CheckRead{What: what, Result: ReadDiffers, Found: strings.TrimSpace(string(o.Stdout))}, o)
	case o.ExitCode == 1 && strings.TrimSpace(string(o.Stderr)) == "":
		return readOf(CheckRead{What: what, Result: ReadExpected}, o)
	}
	return readOf(failedRead(what, o, nil), o)
}

// compareReads makes, once each, the reads of every ref the transaction compares at preparation,
// and applies the transaction's own test to what each read finds: the symbolic target for a
// requirement that HEAD names a branch, the commit a ref resolves to for a requirement about a
// tip, and existence for a name that was to be created. A required ref found absent is a
// difference; a name to be created found absent is as expected; a read that fails shows neither.
// It stops after a read whose containment is not confirmed: no further process is started then.
func (r *Runner) compareReads(ctx context.Context, plan RefPlan, timeout time.Duration) []CheckRead {
	var reads []CheckRead
	steps := []func() CheckRead{}
	switch plan.Case {
	case MoveCheckedOutBranch:
		steps = append(steps, func() CheckRead { return r.checkTip(ctx, plan.Branch, plan.Parent, timeout) })
	case NewBranchFromBranch:
		steps = append(steps,
			func() CheckRead { return r.checkHeadNames(ctx, plan.Branch, timeout) },
			func() CheckRead { return r.checkAbsent(ctx, plan.NewRef, timeout) })
	case NewBranchFromDetached:
		steps = append(steps,
			func() CheckRead { return r.checkHeadCommit(ctx, plan.Parent, timeout) },
			func() CheckRead { return r.checkAbsent(ctx, plan.NewRef, timeout) })
	}
	for _, step := range steps {
		read := step()
		reads = append(reads, read)
		if read.Unconfirmed || CodeOf(read.Err) == CodeConfigRefused || ctx.Err() != nil {
			break
		}
	}
	return reads
}

// Presence is the three-valued answer of a read of whether a ref exists.
type Presence int

const (
	// PresenceUnknown: the read failed. A ref that could not be read is never taken to be absent.
	PresenceUnknown Presence = iota
	// PresenceFound: the read succeeded and the ref exists.
	PresenceFound
	// PresenceAbsent: the read succeeded and the ref does not exist.
	PresenceAbsent
)

func (p Presence) String() string {
	return [...]string{"unknown", "found", "absent"}[p]
}

// PresenceRead is the result of RefExists.
type PresenceRead struct {
	Presence Presence
	// Err is why the read failed; a *RefusedError for config_refused.
	Err error
	// Interrupted is set for a read whose process ended by signal or by the time limit.
	Interrupted bool
	// ContainmentUnconfirmed is the starter's: the process could not be confirmed ended.
	ContainmentUnconfirmed bool
}

// RefExists reads whether the full ref name exists (v14 addendum 1, section 3): for the check of
// section 5 for branch_exists, which refuses for a name it positively finds, lets the request go
// on only for one it positively finds absent, and refuses git_failed where the read fails.
func (r *Runner) RefExists(ctx context.Context, name string, timeout time.Duration) PresenceRead {
	read := r.checkAbsent(ctx, name, timeout)
	out := PresenceRead{Err: read.Err, Interrupted: read.Interrupted, ContainmentUnconfirmed: read.Unconfirmed}
	switch read.Result {
	case ReadDiffers:
		out.Presence = PresenceFound
	case ReadExpected:
		out.Presence = PresenceAbsent
	}
	return out
}

// HeadResult is how step 9 found the checkout: v14 addendum 1, section 3, "What step 9 reads".
type HeadResult int

const (
	// HeadAsLeft: every read succeeded and all is as the engine left it.
	HeadAsLeft HeadResult = iota + 1
	// HeadMoved: a read positively shows otherwise, a branch found absent included.
	HeadMoved
	// HeadUnknown: a read failed and no read shows a difference.
	HeadUnknown
)

func (h HeadResult) String() string {
	switch h {
	case HeadAsLeft:
		return "as_left"
	case HeadMoved:
		return "moved"
	case HeadUnknown:
		return "unknown"
	}
	return ""
}

// HeadRead is what step 9 read.
type HeadRead struct {
	Result HeadResult
	// Reads are the reads made, in order: HEAD's target, then the branch's tip. Each is true of its
	// own moment.
	Reads []CheckRead
	// ContainmentUnconfirmed is set when a read's process could not be confirmed ended. The second
	// read is then not made.
	ContainmentUnconfirmed bool
}

// ReadHead is step 9's two reads, after the index is in place and its lock released: whether HEAD
// names the branch the engine published on or pointed it at, and whether that branch is at the
// commit. It is as_left when both reads succeed and show that; moved when either positively shows
// otherwise; unknown when a read failed and neither shows a difference. A finding made by one read
// stands beside a failed one.
func (r *Runner) ReadHead(ctx context.Context, branch, commit string, timeout time.Duration) HeadRead {
	out := HeadRead{}
	first := r.checkHeadNames(ctx, branch, timeout)
	out.Reads = append(out.Reads, first)
	if first.Unconfirmed {
		out.ContainmentUnconfirmed = true
	} else {
		second := r.checkTip(ctx, branch, commit, timeout)
		out.Reads = append(out.Reads, second)
		out.ContainmentUnconfirmed = second.Unconfirmed
	}
	failed, differs := false, false
	for _, read := range out.Reads {
		switch read.Result {
		case ReadDiffers:
			differs = true
		case ReadFailed:
			failed = true
		}
	}
	switch {
	case differs:
		out.Result = HeadMoved
	case failed || len(out.Reads) < 2:
		out.Result = HeadUnknown
	default:
		out.Result = HeadAsLeft
	}
	return out
}

// BranchTip is what a read of the recorded branch shows, for an outcome that is not known.
type BranchTip int

const (
	// TipUnreadable: the read failed and shows nothing either way.
	TipUnreadable BranchTip = iota
	// TipIsCommit: the branch's tip is the commit.
	TipIsCommit
	// TipHasCommit: the commit is an ancestor of the branch's tip.
	TipHasCommit
	// TipLacksCommit: the branch is at a commit that does not hold the commit.
	TipLacksCommit
	// TipAbsent: the read found the branch absent.
	TipAbsent
)

func (t BranchTip) String() string {
	return [...]string{"unreadable", "is_commit", "has_commit", "lacks_commit", "absent"}[t]
}

// Established reports whether the read is the evidence that publication is established: the tip
// is the commit or has it as an ancestor. A branch found absent, or at a commit that does not hold
// it, is no such evidence, and a read that failed shows nothing.
func (t BranchTip) Established() bool { return t == TipIsCommit || t == TipHasCommit }

// BranchTipRead is the result of ReadBranchTip.
type BranchTipRead struct {
	Tip BranchTip
	// Found is the tip, when the read found one.
	Found string
	// Err is why a read failed.
	Err error
	// Interrupted is set for a read whose process ended by signal or by the time limit.
	Interrupted bool
	// ContainmentUnconfirmed is the starter's.
	ContainmentUnconfirmed bool
}

// ReadBranchTip reads the recorded branch for an outcome that is not known. It decides nothing:
// it reports whether the branch's tip is the commit, has the commit as an ancestor, does not hold
// it, is absent, or could not be read. The caller makes it with no index lock held.
func (r *Runner) ReadBranchTip(ctx context.Context, branch, commit string, timeout time.Duration) BranchTipRead {
	tip := r.checkTip(ctx, branch, commit, timeout)
	out := BranchTipRead{Found: tip.Found, Err: tip.Err, Interrupted: tip.Interrupted, ContainmentUnconfirmed: tip.Unconfirmed}
	switch {
	case tip.Result == ReadExpected:
		out.Tip = TipIsCommit
		return out
	case tip.Result == ReadFailed:
		return out
	case tip.Found == "":
		out.Tip = TipAbsent
		return out
	}
	if tip.Unconfirmed {
		return out
	}
	o, err := r.read(ctx, Command{Name: "merge-base", Flags: []string{"--is-ancestor"}, Revisions: []string{commit, tip.Found}}, timeout)
	out.ContainmentUnconfirmed = o.ContainmentUnconfirmed
	switch {
	case err != nil:
		out.Err = err
	case o.TimedOut || o.ExitCode < 0:
		out.Interrupted = true
	case o.ExitCode == 0:
		out.Tip = TipHasCommit
	case o.ExitCode == 1:
		// merge-base --is-ancestor says "not an ancestor" by its exit status alone; any other
		// failure is 128.
		out.Tip = TipLacksCommit
	}
	return out
}

// Answer is a yes, a no, or a read that failed, as the reply of a /branch whose outcome is not
// known gives each of its two answers.
type Answer int

const (
	// AnswerNotAvailable: the read failed.
	AnswerNotAvailable Answer = iota
	AnswerYes
	AnswerNo
)

func (a Answer) String() string {
	return [...]string{"not_available", "yes", "no"}[a]
}

// BranchRefs is what a /branch whose outcome is not known reads, once.
type BranchRefs struct {
	// Exists: whether refs/heads/<name> exists.
	Exists Answer
	// HeadNames: whether HEAD names it, by its own target.
	HeadNames Answer
	// ContainmentUnconfirmed is set when a read's process could not be confirmed ended. The second
	// read is then not made and its answer is not available.
	ContainmentUnconfirmed bool
	// Interrupted is set when a read's process ended by signal or by the time limit.
	Interrupted bool
}

// ReadBranchRefs reads whether ref exists and whether HEAD names it. The two can differ and they
// describe the refs as they are, not which attempt wrote them.
func (r *Runner) ReadBranchRefs(ctx context.Context, ref string, timeout time.Duration) BranchRefs {
	var out BranchRefs
	exists := r.RefExists(ctx, ref, timeout)
	out.Interrupted = exists.Interrupted
	out.ContainmentUnconfirmed = exists.ContainmentUnconfirmed
	switch exists.Presence {
	case PresenceFound:
		out.Exists = AnswerYes
	case PresenceAbsent:
		out.Exists = AnswerNo
	}
	if exists.ContainmentUnconfirmed {
		return out
	}
	head := r.checkHeadNames(ctx, ref, timeout)
	out.Interrupted = out.Interrupted || head.Interrupted
	out.ContainmentUnconfirmed = head.Unconfirmed
	switch head.Result {
	case ReadExpected:
		out.HeadNames = AnswerYes
	case ReadDiffers:
		out.HeadNames = AnswerNo
	}
	return out
}

// StorageKind is how the answer to the question about the ref storage came out.
type StorageKind int

const (
	// StorageNoAnswer: git failed, or reached git.timeout, or said what the engine cannot read as
	// a storage's name. Nothing has been learned about the storage.
	StorageNoAnswer StorageKind = iota
	// StorageFiles: git names the "files" storage, the only one that lets a request go on.
	StorageFiles
	// StorageOther: git positively names another storage, in Name.
	StorageOther
)

// StorageAnswer is the result of RefStorage.
type StorageAnswer struct {
	Kind StorageKind
	// Name is the storage git named, for StorageFiles and StorageOther.
	Name string
	// Err is why the question got no answer; a *RefusedError for config_refused.
	Err error
	// Interrupted is set when the process ended by signal or by the time limit.
	Interrupted bool
	// ContainmentUnconfirmed is the starter's.
	ContainmentUnconfirmed bool
}

var storageName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// RefStorage asks git which ref storage this repository uses, by git rev-parse --show-ref-format,
// run as a read (v14 addendum 1, section 2, "The ref storage"). A git that fails to answer, or
// reaches git.timeout, has said nothing about the storage.
func (r *Runner) RefStorage(ctx context.Context, timeout time.Duration) StorageAnswer {
	o, err := r.read(ctx, Command{Name: "rev-parse", Flags: []string{"--show-ref-format"}}, timeout)
	out := StorageAnswer{ContainmentUnconfirmed: o.ContainmentUnconfirmed}
	if err != nil {
		out.Err = err
		return out
	}
	if o.TimedOut || o.ExitCode < 0 {
		out.Interrupted = true
		return out
	}
	name := strings.TrimSpace(string(o.Stdout))
	if o.ExitCode != 0 || !storageName.MatchString(name) {
		return out
	}
	out.Name = name
	out.Kind = StorageOther
	if name == "files" {
		out.Kind = StorageFiles
	}
	return out
}

// LockFiles looks for the lock files of the files storage that a transaction ended without
// cleaning up (v14 addendum 1, section 2, "Lock files left behind"): one for each ref the
// transaction named and one for this work tree's HEAD. It reports each file that is present and
// removes none. It looks only if the caller says containment is confirmed empty, and the caller
// calls it only after a refused or not-known ending: it says nothing of whose a file is or that it
// is stale.
func LockFiles(repo *Repository, plan RefPlan, containmentConfirmedEmpty bool) []string {
	if !containmentConfirmedEmpty || repo == nil || repo.GitDir == "" {
		return nil
	}
	common := repo.GitDir
	if b, err := os.ReadFile(filepath.Join(repo.GitDir, "commondir")); err == nil {
		if c := strings.TrimSpace(string(b)); filepath.IsAbs(c) {
			common = c
		} else if c != "" {
			common = filepath.Join(repo.GitDir, c)
		}
	}
	named := plan.NewRef
	if plan.Case == MoveCheckedOutBranch {
		named = plan.Branch
	}
	var candidates []string
	if named != "" {
		candidates = append(candidates, filepath.Join(common, filepath.FromSlash(named)+".lock"))
	}
	candidates = append(candidates, filepath.Join(repo.GitDir, "HEAD.lock"))
	var found []string
	for _, p := range candidates {
		if _, err := os.Lstat(p); err == nil {
			found = append(found, p)
		}
	}
	return found
}
