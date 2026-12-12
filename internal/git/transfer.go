package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// This file is the fetch and the push of v14 section 6: what a plan is acted on with. It runs the
// real git, as section 8 runs every process; it knows nothing of the engine, the journal or the
// wire, and it records nothing. The evidence, the fetch numbers and the requests are the engine's.

// The refusals and the answers of a fetch and a push.
const (
	// CodeNoEvidence: a push that names no completed fetch, or no destination commit and no
	// absence.
	CodeNoEvidence Code = "no_evidence"
	// CodeBehind: the destination's recorded commit is not an ancestor of the source commit, so
	// nothing is sent.
	CodeBehind Code = "behind"
	// CodeOutgoingUnknown: the commits a push would send cannot be established, because the
	// repository is shallow.
	CodeOutgoingUnknown Code = "outgoing_unknown"
)

// ErrContainmentUnconfirmed is returned by an operation that gives no result of its own when a
// process it started could not be confirmed ended (v14 section 8, "Containment and time"). The
// operation starts no further process after it, and nothing it would have answered is an answer.
var ErrContainmentUnconfirmed = errors.New("git: a process could not be confirmed ended; the outcome is unknown")

// trackingFormat is the output format of the remote-tracking refs read back after a fetch.
const trackingFormat = "%(refname) %(objectname)"

// outgoingFormat is the output format of the commits a push would send: the id, a NUL, the
// subject. A subject is one line.
const outgoingFormat = "%H%x00%s"

// TrackingRefspec is the refspec the engine supplies to a fetch: every branch of the remote, to
// the remote-tracking ref of the same name under refs/remotes/<remote>/.
func TrackingRefspec(remote string) string {
	return "+refs/heads/*:refs/remotes/" + remote + "/*"
}

// transferEnvironment is what a fetch and a push add to the environment. The runner's own already
// has terminal prompts off and no ask-pass program; SSH is run in batch mode, so that it asks
// nothing (v14 section 6, "Credentials and prompts"). The SSH command is the configured one, with
// the option added after the program when the program is ssh.
func (r *Runner) transferEnvironment() map[string]string {
	line := "ssh"
	r.mu.Lock()
	if c := r.captured; c != nil {
		for _, e := range c.Entries {
			if strings.EqualFold(e.Key, "core.sshcommand") && e.HasValue {
				line = c.copiedValue(e)
			}
		}
	}
	r.mu.Unlock()
	return map[string]string{"GIT_SSH_COMMAND": batchSSH(line), "GCM_INTERACTIVE": "never"}
}

// batchSSH adds -o BatchMode=yes to an SSH command line whose program is ssh, directly after the
// program: ssh keeps the first value it is given for an option, so the engine's wins over any later
// one of the operator's. The program is the line's first word as the shell that runs the line reads
// it: quoted in either style, with escapes, separated by a space or a tab, after any leading
// variable assignments. A line the engine cannot follow (an expansion, a substitution, an unclosed
// quote) is left as it is; capture refuses such a line before any transfer, because it cannot place
// the programs the line names. Any other program is the operator's, left as it is; nothing can
// prompt through git itself, because the terminal and the ask-pass programs are off.
func batchSSH(line string) string {
	line = strings.TrimSpace(line)
	at := 0
	for {
		word, end, ok := leadingShellWord(line[at:])
		if !ok || word == "" {
			return line
		}
		end += at
		if isShellAssignment(line[at:end]) {
			at = end
			for at < len(line) && (line[at] == ' ' || line[at] == '\t') {
				at++
			}
			continue
		}
		if filepath.Base(word) != "ssh" {
			return line
		}
		return line[:end] + " -o BatchMode=yes" + line[end:]
	}
}

// leadingShellWord reads the first word of a command line as a POSIX shell does: its value with
// quotes and escapes removed, and the index just past it in the line, where an unquoted space, tab
// or operator ends it. It reports false for what it cannot follow: a parameter or a command
// substitution, a pattern, an unclosed quote, or an escape at the end of the line.
func leadingShellWord(s string) (word string, end int, ok bool) {
	var b strings.Builder
	quote := byte(0)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case quote == '\'':
			if ch == '\'' {
				quote = 0
				continue
			}
			b.WriteByte(ch)
		case quote == '"':
			switch ch {
			case '"':
				quote = 0
				continue
			case '$', '`':
				return "", 0, false
			case '\\':
				if i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
					ch = s[i]
				}
			}
			b.WriteByte(ch)
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == '\\':
			if i+1 >= len(s) {
				return "", 0, false
			}
			i++
			b.WriteByte(s[i])
		case ch == ' ' || ch == '\t' || strings.IndexByte(shellOperators, ch) >= 0:
			return b.String(), i, true
		case strings.IndexByte("$`*?[", ch) >= 0:
			return "", 0, false
		default:
			b.WriteByte(ch)
		}
	}
	if quote != 0 {
		return "", 0, false
	}
	return b.String(), len(s), true
}

// isShellAssignment reports whether a word, as written, is a variable assignment the shell applies
// to the command that follows: a name of letters, digits and underscores, then an unquoted "=".
func isShellAssignment(raw string) bool {
	name, _, found := strings.Cut(raw, "=")
	if !found || name == "" || (name[0] >= '0' && name[0] <= '9') {
		return false
	}
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return true
}

// authFailure matches what git and SSH print when a credential is missing or refused. The
// messages are in English: every process runs with a fixed locale.
var authFailure = regexp.MustCompile(`(?i)authentication failed|permission denied|could not read (username|password)|terminal prompts disabled|host key verification failed|invalid username or password|returned error: (401|403)|access denied`)

// isAuthFailure reports whether messages say that authentication failed.
func isAuthFailure(stderr []byte) bool { return authFailure.Match(stderr) }

// prepared makes the process of c under the rules of every process of the runner. An error is a
// command that was refused before it started.
func (r *Runner) prepared(c Command, timeout time.Duration, hooksDir string) (Process, error) {
	c.hooksDir = hooksDir
	return r.process(c, timeout, r.transferEnvironment())
}

// FetchStatus is how a fetch ended.
type FetchStatus string

const (
	// FetchCompleted: the endpoint's branches were read and the remote-tracking refs match them.
	FetchCompleted FetchStatus = "completed"
	// FetchFailed: git ended without doing it, or what it reported could not be read.
	FetchFailed FetchStatus = "failed"
	// FetchInterrupted: the process was ended by its timeout, or the caller gave up. It is cut
	// short, and no evidence.
	FetchInterrupted FetchStatus = "interrupted"
)

// AdvertisedBranch is a branch the endpoint advertised: its full name and its commit id.
type AdvertisedBranch struct {
	Ref    string
	Commit string
}

// FetchResult is what a fetch did. Only a completed fetch has Branches, and only a completed fetch
// is evidence.
type FetchResult struct {
	Status FetchStatus
	// Branches are the branches the endpoint advertised, sorted by name.
	Branches []AdvertisedBranch
	// AuthFailed is set when the messages say that authentication failed.
	AuthFailed bool
	// Reason says why a fetch that did not complete did not.
	Reason string
	// Err is the error of a process that could not be waited for, or the caller's.
	Err      error
	ExitCode int
	Stderr   []byte
	// ContainmentUnconfirmed is set when a contained starter could not confirm that nothing it
	// contained remains.
	ContainmentUnconfirmed bool
}

// Fetch contacts the plan's fetch URL, reads the branches the endpoint advertises and fetches them
// into the remote-tracking refs the refspec names (TrackingRefspec of the plan's remote). The
// repository's configured fetch refspecs are not used, no tag is fetched, no ref is removed,
// submodules are not entered and no maintenance starts (the table of keys, Command.args): nothing
// is written but the objects received, those refs and their reflogs. It never changes a local
// branch, the index or the work tree.
//
// An error is returned for a command refused before any process started (config_refused, a refspec
// that is not the engine's) and for a runner that has no captured configuration; every ending of
// the contact is a FetchResult.
func (r *Runner) Fetch(ctx context.Context, plan Plan, refspec string, timeout time.Duration) (FetchResult, error) {
	if err := validateFetch(plan, refspec); err != nil {
		return FetchResult{}, err
	}
	if err := r.requireCaptured(); err != nil {
		return FetchResult{}, err
	}
	url := plan.FetchURL.WithUserInfo()

	ls, res, err := r.contact(ctx, Command{Name: "ls-remote", Flags: []string{"--heads"}, Operands: []string{url}}, timeout)
	if err != nil || res != nil {
		return orFailed(res), err
	}
	branches, err := parseAdvertised(ls.Stdout)
	if err != nil {
		return FetchResult{Status: FetchFailed, Reason: err.Error(), ExitCode: ls.ExitCode, Stderr: ls.Stderr}, nil
	}

	f, res, err := r.contact(ctx, Command{Name: "fetch", Flags: []string{"--no-write-fetch-head"}, Operands: []string{url, refspec}}, timeout)
	if err != nil || res != nil {
		return orFailed(res), err
	}
	// The endpoint was contacted twice, so a branch deleted between the contacts can leave an
	// older tracking ref equal to the advertised commit (nothing is pruned); the push's
	// remote-enforced condition is what protects correctness in that window.
	unconfirmed, err := r.checkTracking(ctx, plan.Remote, branches, timeout)
	switch {
	case unconfirmed:
		// Section 8: the fetch has no definitive ending, so it is cut short and no evidence.
		return FetchResult{
			Status: FetchInterrupted, Reason: "git for-each-ref could not be confirmed ended",
			ExitCode: f.ExitCode, Stderr: f.Stderr, ContainmentUnconfirmed: true,
		}, nil
	case err != nil && (errors.Is(err, ErrArgument) || CodeOf(err) != ""):
		return FetchResult{}, err
	case err != nil:
		return FetchResult{Status: FetchFailed, Reason: err.Error(), ExitCode: f.ExitCode, Stderr: f.Stderr}, nil
	}
	return FetchResult{Status: FetchCompleted, Branches: branches, ExitCode: f.ExitCode, Stderr: f.Stderr}, nil
}

func orFailed(res *FetchResult) FetchResult {
	if res == nil {
		return FetchResult{}
	}
	return *res
}

// contact runs one command that contacts the endpoint. It returns the outcome when the process
// ended with exit status zero; otherwise the FetchResult that says how it ended. An error is a
// command refused before it started.
func (r *Runner) contact(ctx context.Context, c Command, timeout time.Duration) (Outcome, *FetchResult, error) {
	if err := ctx.Err(); err != nil {
		return Outcome{}, nil, err
	}
	p, err := r.prepared(c, timeout, "")
	if err != nil {
		return Outcome{}, nil, err
	}
	o, err := r.starter.Start(ctx, p)
	res := FetchResult{ExitCode: o.ExitCode, Stderr: o.Stderr, ContainmentUnconfirmed: o.ContainmentUnconfirmed}
	switch {
	case o.ContainmentUnconfirmed:
		// Section 8: an operation whose containment cannot be confirmed has no definitive ending,
		// whatever else the process reported; the error, if any, is kept.
		res.Status, res.Err, res.Reason = FetchInterrupted, err, "git "+c.Name+" could not be confirmed ended"
	case err != nil && ctx.Err() != nil:
		res.Status, res.Err, res.Reason = FetchInterrupted, err, "the caller gave up"
	case err != nil:
		res.Status, res.Err, res.Reason = FetchFailed, err, "git could not be run to the end: "+err.Error()
	case o.TimedOut:
		res.Status, res.Reason = FetchInterrupted, "git "+c.Name+" timed out"
	case o.ExitCode != 0:
		res.Status, res.Reason = FetchFailed, fmt.Sprintf("git %s failed: exit %d", c.Name, o.ExitCode)
		res.AuthFailed = isAuthFailure(o.Stderr)
	default:
		return o, nil, nil
	}
	return Outcome{}, &res, nil
}

func validateFetch(plan Plan, refspec string) error {
	switch {
	case !validRemoteName(plan.Remote):
		return fmt.Errorf("%w: %q is not the name of a remote", ErrArgument, plan.Remote)
	case plan.FetchURL == "":
		return fmt.Errorf("%w: the plan has no fetch URL", ErrArgument)
	case refspec != TrackingRefspec(plan.Remote):
		// Anything else could write a ref outside refs/remotes/<remote>/, or fail to update one:
		// the refs are to match the endpoint, and only the forcing form updates a tracking ref
		// after the branch was rewound.
		return fmt.Errorf("%w: refspec %q is not the forcing refspec of refs/remotes/%s/", ErrArgument, refspec, plan.Remote)
	}
	return nil
}

func (r *Runner) requireCaptured() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.captured == nil {
		return ErrNotCaptured
	}
	return nil
}

// parseAdvertised reads the output of ls-remote --heads: "<id>\t<ref>" per line. Output it cannot
// read is an error.
func parseAdvertised(stdout []byte) ([]AdvertisedBranch, error) {
	var out []AdvertisedBranch
	seen := map[string]bool{}
	for _, line := range strings.Split(string(stdout), "\n") {
		if line == "" {
			continue
		}
		id, ref, ok := strings.Cut(line, "\t")
		if !ok || !objectIDPattern.MatchString(id) || !validBranchRef(ref) || seen[ref] {
			return nil, errors.New("the endpoint's branches could not be read")
		}
		seen[ref] = true
		out = append(out, AdvertisedBranch{Ref: ref, Commit: id})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out, nil
}

// containedOut is out for a process of a fetch or a push, which also says whether the process
// could not be confirmed ended. An unconfirmed process is reported before anything else, and
// nothing it printed is used.
func (r *Runner) containedOut(ctx context.Context, c Command, timeout time.Duration) (stdout string, ok, unconfirmed bool, stderr string, err error) {
	o, err := r.read(ctx, c, timeout)
	switch {
	case o.ContainmentUnconfirmed:
		return "", false, true, "", nil
	case err != nil:
		return "", false, false, "", err
	case o.TimedOut:
		return "", false, false, "", fmt.Errorf("git: %s timed out", c.Name)
	}
	return string(o.Stdout), o.ExitCode == 0, false, string(o.Stderr), nil
}

// checkTracking requires each advertised branch to be at the advertised commit under
// refs/remotes/<remote>/: what was advertised and what was fetched are the same. unconfirmed is a
// read whose process could not be confirmed ended; it answers nothing.
func (r *Runner) checkTracking(ctx context.Context, remote string, branches []AdvertisedBranch, timeout time.Duration) (unconfirmed bool, err error) {
	prefix := "refs/remotes/" + remote + "/"
	stdout, ok, unconfirmed, stderr, err := r.containedOut(ctx, Command{
		Name: "for-each-ref", Options: []Option{{Name: "--format", Value: trackingFormat}}, Operands: []string{prefix},
	}, timeout)
	if unconfirmed || err != nil {
		return unconfirmed, err
	}
	if !ok {
		return false, fmt.Errorf("the remote-tracking refs could not be read: %s", strings.TrimSpace(stderr))
	}
	have := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
		if ref, id, ok := strings.Cut(line, " "); ok {
			have[ref] = id
		}
	}
	for _, b := range branches {
		if have[prefix+strings.TrimPrefix(b.Ref, "refs/heads/")] != b.Commit {
			return false, fmt.Errorf("the endpoint changed while it was fetched: %s is not at the advertised commit", b.Ref)
		}
	}
	return false, nil
}

// PushKind is how a push ended (v14 section 6, "Outcome").
type PushKind string

const (
	// PushPushed: the remote took the commit.
	PushPushed PushKind = "pushed"
	// PushRejected: the remote refused the update, as when the destination is no longer where the
	// condition says. It is definitive.
	PushRejected PushKind = "rejected"
	// PushBehind: the destination's recorded commit is not an ancestor of the source commit.
	// Nothing was sent.
	PushBehind PushKind = "behind"
	// PushAuthFailed: authentication failed. It is definitive.
	PushAuthFailed PushKind = "authentication_failed"
	// PushUnknown: the process was started and ended without a definitive answer: a timeout, a
	// lost connection, output that cannot be read.
	PushUnknown PushKind = "unknown"
)

// Definitive reports whether the push is settled: it is not PushUnknown.
func (k PushKind) Definitive() bool { return k != PushUnknown }

// PushRequest is one push: the plan, the evidence it rests on, and whether the repository's
// pre-push hook runs (the roster's push_hooks).
type PushRequest struct {
	Plan     Plan
	Evidence PushEvidence
	Hooks    bool
}

// PushResult is how a push ended.
type PushResult struct {
	Kind PushKind
	// Reason is git's reason for a rejection, as it printed it.
	Reason   string
	TimedOut bool
	Err      error
	ExitCode int
	Stdout   []byte
	Stderr   []byte
	// ContainmentUnconfirmed is set when a contained starter could not confirm that nothing it
	// contained remains.
	ContainmentUnconfirmed bool
}

// Push sends the plan's commit id, not the branch name, to the plan's push URL and destination
// ref, on the condition that the destination is still at the recorded commit, or still absent. The
// remote enforces it: git sends the expected value, and a destination that someone created or
// moved since the fetch is refused. The destination's recorded commit must be an ancestor of the
// source commit, or the push is behind and nothing is sent, so the condition can never cause a
// rewind. Tags are not followed, submodules are not pushed, and no configured refspec, remote or
// push option applies (the table of keys, Command.args). With Hooks the push alone is given a
// hooks directory that holds the repository's pre-push hook and nothing else.
//
// An error is returned for a request that is not valid, a refusal before any process started
// (no_evidence, config_refused) and a caller that gave up before it began; every ending after that
// is a PushResult, one that gave up during the push as unknown.
func (r *Runner) Push(ctx context.Context, req PushRequest, timeout time.Duration) (PushResult, error) {
	p, ev := req.Plan, req.Evidence
	switch {
	case !objectIDPattern.MatchString(p.SourceTip):
		return PushResult{}, fmt.Errorf("%w: the source commit %q is not an object id", ErrArgument, p.SourceTip)
	case !validBranchRef(p.DestinationRef):
		return PushResult{}, fmt.Errorf("%w: the destination %q is not a branch", ErrArgument, p.DestinationRef)
	case p.PushURL == "":
		return PushResult{}, fmt.Errorf("%w: the plan has no push URL", ErrArgument)
	case ev.FetchNumber == 0 || (!ev.DestinationAbsent && !objectIDPattern.MatchString(ev.DestinationCommit)) ||
		(ev.DestinationAbsent && ev.DestinationCommit != ""):
		return PushResult{}, &refusal{code: CodeNoEvidence, msg: "the push names no completed fetch, or no destination commit and no absence"}
	}
	if err := r.requireCaptured(); err != nil {
		return PushResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return PushResult{}, err
	}
	expect := ev.DestinationCommit
	if !ev.DestinationAbsent {
		ancestor, unconfirmed, err := r.isAncestor(ctx, ev.DestinationCommit, p.SourceTip, timeout)
		if unconfirmed {
			// Section 8: the push's outcome is unknown, and nothing is sent after it.
			return PushResult{Kind: PushUnknown, Reason: "git merge-base could not be confirmed ended", ContainmentUnconfirmed: true}, nil
		}
		if err != nil {
			return PushResult{}, err
		}
		if !ancestor {
			return PushResult{Kind: PushBehind, Reason: string(CodeBehind)}, nil
		}
	}

	hooks := ""
	if req.Hooks {
		dir, err := r.makePushHooks()
		if err != nil {
			return PushResult{}, err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		hooks = dir
	}
	c := Command{
		Name:    "push",
		Flags:   []string{"--porcelain"},
		Options: []Option{{Name: "--force-with-lease", Value: p.DestinationRef + ":" + expect}},
		// The commit id, never the branch name.
		Operands: []string{p.PushURL.WithUserInfo(), p.SourceTip + ":" + p.DestinationRef},
	}
	proc, err := r.prepared(c, timeout, hooks)
	if err != nil {
		return PushResult{}, err
	}
	o, err := r.starter.Start(ctx, proc)
	return classifyPush(o, err, p.DestinationRef), nil
}

// classifyPush says how a push that was started ended, from git's machine-readable report of the
// ref (--porcelain: "<flag> TAB <from>:<to> TAB <summary>") and from how the process ended, never
// from a message alone. Anything that is not definitive is unknown.
func classifyPush(o Outcome, err error, dest string) PushResult {
	res := PushResult{
		Kind: PushUnknown, ExitCode: o.ExitCode, Stdout: o.Stdout, Stderr: o.Stderr,
		TimedOut: o.TimedOut, Err: err, ContainmentUnconfirmed: o.ContainmentUnconfirmed,
	}
	flag, summary, found := porcelainLine(o.Stdout, dest)
	switch {
	case o.ContainmentUnconfirmed:
		// Section 8: unknown, whatever the report says.
	case found && flag == '!':
		res.Kind, res.Reason = PushRejected, summary
	case err != nil || o.TimedOut:
	case found && o.ExitCode == 0 && strings.ContainsRune(" *+=", rune(flag)):
		res.Kind = PushPushed
	case !found && o.ExitCode != 0 && isAuthFailure(o.Stderr):
		res.Kind = PushAuthFailed
	}
	return res
}

// porcelainLine finds the report of the destination ref in the output of git push --porcelain.
func porcelainLine(stdout []byte, dest string) (flag byte, summary string, found bool) {
	for _, line := range bytes.Split(stdout, []byte("\n")) {
		fields := strings.SplitN(string(line), "\t", 3)
		if len(fields) != 3 || len(fields[0]) != 1 {
			continue
		}
		if _, to, ok := strings.Cut(fields[1], ":"); ok && to == dest {
			return fields[0][0], fields[2], true
		}
	}
	return 0, "", false
}

// makePushHooks makes the hooks directory of a push with push_hooks: the repository's pre-push
// hook, if it has one, and nothing else. A hook inside the work tree outside .git/ is refused.
func (r *Runner) makePushHooks() (string, error) {
	r.mu.Lock()
	c := r.captured
	r.mu.Unlock()
	if c == nil {
		return "", ErrNotCaptured
	}
	if err := r.CheckPrePushHook(c); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(r.root, "push-hooks-")
	if err != nil {
		return "", err
	}
	hook, _ := r.prePushHook(c)
	info, err := os.Stat(hook)
	if err != nil {
		if os.IsNotExist(err) {
			return dir, nil
		}
		_ = os.RemoveAll(dir)
		return "", err
	}
	body, err := os.ReadFile(hook)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "pre-push"), body, 0o600)
	}
	if err == nil {
		err = os.Chmod(filepath.Join(dir, "pre-push"), info.Mode().Perm())
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// RecordUpstream records the plan's destination as the branch's upstream, for a branch that had
// none: branch.<name>.remote and branch.<name>.merge in the repository's own configuration. The
// configuration changes, so the runner captures it again and adopts it; the new capture is
// returned, and is the one the caller holds from here on. It is for after a successful push. A
// process that could not be confirmed ended is ErrContainmentUnconfirmed: nothing is started after
// it and nothing is adopted, and whether the upstream was recorded is not known.
func (r *Runner) RecordUpstream(ctx context.Context, plan Plan, timeout time.Duration) (*Captured, error) {
	if plan.HasUpstream {
		return nil, fmt.Errorf("%w: the branch already has an upstream", ErrArgument)
	}
	short := strings.TrimPrefix(plan.SourceBranch, "refs/heads/")
	if short == plan.SourceBranch || short == "" || !validRemoteName(plan.Remote) || !validBranchRef(plan.DestinationRef) {
		return nil, fmt.Errorf("%w: the plan has no branch to record an upstream for", ErrArgument)
	}
	for _, kv := range [][2]string{
		{"branch." + short + ".remote", plan.Remote},
		{"branch." + short + ".merge", plan.DestinationRef},
	} {
		o, err := r.Run(ctx, Command{Name: "config", Flags: []string{"--local", "--replace-all"}, Operands: []string{kv[0], kv[1]}}, timeout)
		if o.ContainmentUnconfirmed {
			return nil, fmt.Errorf("%w: git config", ErrContainmentUnconfirmed)
		}
		if err != nil {
			return nil, err
		}
		if o.TimedOut || o.ExitCode != 0 {
			return nil, fmt.Errorf("git: recording %s failed: %s", kv[0], strings.TrimSpace(string(o.Stderr)))
		}
		// The write changed a hashed file; the next process needs the capture of the new one.
		c, err := r.capture(ctx, timeout, true)
		if err != nil {
			return nil, err
		}
		if err := r.Adopt(c); err != nil {
			return nil, err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.captured, nil
}

// IsAncestor reports whether ancestor is an ancestor of descendant, or the same commit. Both are
// object ids the repository holds. A test whose process could not be confirmed ended is
// ErrContainmentUnconfirmed, and no answer.
func (r *Runner) IsAncestor(ctx context.Context, ancestor, descendant string, timeout time.Duration) (bool, error) {
	ok, unconfirmed, err := r.isAncestor(ctx, ancestor, descendant, timeout)
	if unconfirmed {
		return false, fmt.Errorf("%w: git merge-base", ErrContainmentUnconfirmed)
	}
	return ok, err
}

// isAncestor is IsAncestor with an unconfirmed process reported apart from the errors.
func (r *Runner) isAncestor(ctx context.Context, ancestor, descendant string, timeout time.Duration) (ok, unconfirmed bool, err error) {
	if !objectIDPattern.MatchString(ancestor) || !objectIDPattern.MatchString(descendant) {
		return false, false, fmt.Errorf("%w: an ancestry test takes object ids", ErrArgument)
	}
	o, err := r.read(ctx, Command{Name: "merge-base", Flags: []string{"--is-ancestor"}, Revisions: []string{ancestor, descendant}}, timeout)
	switch {
	case o.ContainmentUnconfirmed:
		return false, true, nil
	case err != nil:
		return false, false, err
	case o.TimedOut:
		return false, false, errors.New("git: merge-base timed out")
	case o.ExitCode == 0:
		return true, false, nil
	case o.ExitCode == 1:
		return false, false, nil
	}
	return false, false, fmt.Errorf("git: merge-base failed: exit %d: %s", o.ExitCode, strings.TrimSpace(string(o.Stderr)))
}

// OutgoingCommit is a commit a push would send.
type OutgoingCommit struct {
	ID      string
	Subject string
}

// Outgoing is the commits a push would send.
type Outgoing struct {
	// Commits are those reachable from the source commit and not from any commit of the advertised
	// set, newest first.
	Commits []OutgoingCommit
	// Unknown is outgoing_unknown: the repository is shallow, so the set cannot be established
	// and Commits is empty.
	Unknown bool
	// ContainmentUnconfirmed is set when a process could not be confirmed ended. Nothing is
	// established then: Commits is empty and Unknown is not set, and no further process started.
	ContainmentUnconfirmed bool
}

// OutgoingCommits lists the commits reachable from source and not from any of advertised, each
// with its subject. A shallow repository has no such set: it is Unknown. A process that could not
// be confirmed ended establishes nothing: the result is ContainmentUnconfirmed.
func (r *Runner) OutgoingCommits(ctx context.Context, source string, advertised []string, timeout time.Duration) (Outgoing, error) {
	if !objectIDPattern.MatchString(source) {
		return Outgoing{}, fmt.Errorf("%w: the source commit %q is not an object id", ErrArgument, source)
	}
	var in strings.Builder
	in.WriteString(source + "\n")
	for _, id := range advertised {
		if !objectIDPattern.MatchString(id) {
			return Outgoing{}, fmt.Errorf("%w: %q is not an object id", ErrArgument, id)
		}
		in.WriteString("^" + id + "\n")
	}
	stdout, ok, unconfirmed, stderr, err := r.containedOut(ctx, Command{Name: "rev-parse", Flags: []string{"--is-shallow-repository"}}, timeout)
	if unconfirmed {
		return Outgoing{ContainmentUnconfirmed: true}, nil
	}
	if err != nil {
		return Outgoing{}, err
	}
	if !ok {
		return Outgoing{}, fmt.Errorf("git: rev-parse failed: %s", strings.TrimSpace(stderr))
	}
	if strings.TrimSpace(stdout) != "false" {
		return Outgoing{Unknown: true}, nil
	}
	stdout, ok, unconfirmed, stderr, err = r.containedOut(ctx, Command{
		Name: "rev-list", Flags: []string{"--stdin", "--no-commit-header"},
		Options: []Option{{Name: "--format", Value: outgoingFormat}}, Stdin: []byte(in.String()),
	}, timeout)
	if unconfirmed {
		return Outgoing{ContainmentUnconfirmed: true}, nil
	}
	if err != nil {
		return Outgoing{}, err
	}
	if !ok {
		return Outgoing{}, fmt.Errorf("git: rev-list failed: %s", strings.TrimSpace(stderr))
	}
	var out Outgoing
	for _, line := range strings.Split(stdout, "\n") {
		if line == "" {
			continue
		}
		id, subject, ok := strings.Cut(line, "\x00")
		if !ok || !objectIDPattern.MatchString(id) {
			return Outgoing{}, errors.New("git: rev-list output could not be read")
		}
		out.Commits = append(out.Commits, OutgoingCommit{ID: id, Subject: subject})
	}
	return out, nil
}
