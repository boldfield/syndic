package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Process is one git process to start: v14 section 8 gives it a program, an argument vector, a
// complete environment, a directory, standard input and a timeout. Nothing is inherited from the
// engine's own process; Env is the whole environment.
type Process struct {
	Path    string
	Args    []string
	Env     []string // "NAME=value"; the whole environment
	Dir     string
	Stdin   []byte
	Timeout time.Duration
}

// Outcome is what a started process did. A process that exits non-zero is an Outcome, not an
// error: git fails as git fails.
type Outcome struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
	TimedOut bool // the timeout ended the process
	// ContainmentUnconfirmed is set by a contained starter that could not confirm, by the cleanup
	// deadline of v14 section 8, that nothing contained remains. The zero value is a process whose
	// containment is confirmed. The package reports it as the starter gave it; holding the gate and
	// the index lock on it is the engine's.
	ContainmentUnconfirmed bool
}

// Starter starts a process and waits for it. The contained starters of v7 (N-12, N-13) implement
// it; ExecStarter is the plain one. The error is for a process that could not be run or waited
// for, not for one that exited non-zero.
type Starter interface {
	Start(ctx context.Context, p Process) (Outcome, error)
}

// ErrNotStreaming is the error of a streamed read on a runner whose starter is not a StreamStarter.
var ErrNotStreaming = errors.New("git: the runner's starter cannot stream standard output")

// ExecStarter is a Starter on os/exec, with no containment. It is for tests.
type ExecStarter struct{}

// Start implements Starter.
func (e ExecStarter) Start(ctx context.Context, p Process) (Outcome, error) {
	var stdout bytes.Buffer
	out, err := e.StartStream(ctx, p, &stdout)
	out.Stdout = stdout.Bytes()
	return out, err
}

// StreamStarter is a Starter that can hand standard output to a writer as the process produces
// it, so that a caller can work in bounded pieces. A write that fails ends the process and is the
// error returned. Outcome.Stdout is left empty.
type StreamStarter interface {
	Starter
	StartStream(ctx context.Context, p Process, stdout io.Writer) (Outcome, error)
}

// StartStream implements StreamStarter.
func (ExecStarter) StartStream(ctx context.Context, p Process, stdout io.Writer) (Outcome, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Path, p.Args...)
	cmd.Dir = p.Dir
	// A non-nil empty slice is an empty environment; nil would inherit.
	cmd.Env = append([]string{}, p.Env...)
	cmd.Stdin = bytes.NewReader(p.Stdin)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	out := Outcome{Stderr: stderr.Bytes()}
	if parent.Err() != nil {
		// The caller gave up; that is not git failing, and not the process's own timeout.
		return Outcome{}, parent.Err()
	}
	if ctx.Err() == context.DeadlineExceeded {
		out.TimedOut, out.ExitCode = true, -1
		return out, nil
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		out.ExitCode = ee.ExitCode()
	default:
		return Outcome{}, err
	}
	return out, nil
}

// agentVariables are the variables by which the operator's agents are reached (v14 section 8,
// "The environment"). Only these are passed through, and only from the map the caller supplies.
var agentVariables = []string{
	"SSH_AUTH_SOCK",
	"GPG_AGENT_INFO",
	"GNUPGHOME",
	"GIT_CREDENTIAL_CACHE_SOCKET",
}

// AgentVariables returns the names of the agent variables the runner passes through, for the
// manifest.
func AgentVariables() []string { return append([]string(nil), agentVariables...) }

// Command is one git invocation. Its shape is the argument rule of v14 section 8: a value that
// came from a model or a client can be given only as Stdin, as the Value of an Option, or as an
// Operand, which follows the end-of-options marker. Name and Flags are the engine's own words.
type Command struct {
	// Name is a git command, by its own name; it must be one of the commands the delta uses.
	// Aliases are never used.
	Name string
	// Flags are options without a value, as "--name", or one of the engine's fixed short flags
	// (shortFlags). They are written by the engine, never taken from a model or a client.
	Flags []string
	// Parents are commit ids given as "-p <id>" (commit-tree has no long form). Each must be an
	// object id.
	Parents []string
	// Revisions are engine-resolved revisions: object ids, full ref names ("refs/..."), or two of
	// them joined by ".." or "...". They are passed before the end-of-options marker, because
	// after it git would read them as paths. A model- or client-supplied value is never a
	// Revision; it is an Operand.
	Revisions []string
	// Options carry a value, passed as the single argument "--name=value", so the value cannot be
	// read as an option.
	Options []Option
	// Operands are passed after "--", as literal paths (the runner turns pathspec magic and globs
	// off) or names.
	Operands []string
	// Stdin is standard input.
	Stdin []byte

	// trailerConfig passes again, as explicit values, the captured values by which git finds a
	// message's trailer block (trailerOverrides), for a process that asks git for one.
	trailerConfig bool

	// hooksDir, when set, is the hooks directory the process is given in place of the runner's
	// empty one. Only a push with push_hooks sets it (PushRequest.Hooks).
	hooksDir string
}

// Option is a named option with a value.
type Option struct{ Name, Value string }

// ErrArgument is returned for a Command that breaks the argument rules.
var ErrArgument = errors.New("git: invalid argument")

// commands are the git commands this milestone runs, by their own names. A name outside the list
// is refused, which is also how an alias is kept out.
var commands = map[string]bool{
	"add": true, "cat-file": true, "check-attr": true, "commit": true, "commit-tree": true,
	"config": true, "diff": true, "diff-tree": true, "fetch": true, "for-each-ref": true,
	"hash-object": true, "log": true, "ls-files": true, "ls-remote": true, "ls-tree": true,
	"merge-base": true, "push": true, "read-tree": true, "remote": true, "rev-list": true,
	"rev-parse": true, "show": true, "status": true, "symbolic-ref": true, "update-index": true,
	"update-ref": true, "version": true, "write-tree": true,
}

// transferCommands are given their repository and refspecs as operands, always (the table of keys,
// "the runner gives every fetch and push its repository and its refspecs").
var transferCommands = map[string]bool{"fetch": true, "push": true}

// urlCommands are given a URL as their repository, their first operand, never a remote's name (the
// table of keys, remote.<x>.url): a value that holds ":" or begins with "/", which no remote's name
// can.
var urlCommands = map[string]bool{"fetch": true, "push": true, "ls-remote": true}

// isRepositoryURL reports whether a repository operand is a URL or an absolute path rather than a
// remote's name.
func isRepositoryURL(v string) bool {
	return strings.Contains(v, ":") || strings.HasPrefix(v, "/")
}

// shortFlags are the short options the engine writes itself, for the commands whose output or
// input has no long form: NUL-terminated output (-z), recursion into trees (-r) and the cat-file
// modes (-p -t -s -e).
var shortFlags = map[string]bool{"-z": true, "-p": true, "-t": true, "-s": true, "-e": true, "-r": true}

// commandShortFlags are short options with no long form that only one command takes: hash-object
// writes the blob with -w, and diff-tree lists a merge's change against each parent with -m.
var commandShortFlags = map[string]map[string]bool{"hash-object": {"-w": true}, "diff-tree": {"-m": true}}

// pathspecCommands take revisions and then paths, so a revision must be followed by the
// end-of-options marker: without it git reads a revision that is also a work-tree file name as
// ambiguous, and a change set can write such a file.
var pathspecCommands = map[string]bool{
	"log": true, "diff": true, "diff-tree": true, "show": true, "rev-list": true,
}

var (
	objectIDPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	refPattern      = regexp.MustCompile(`^refs/[A-Za-z0-9._/+@#%=,-]+$`)
	flagPattern     = regexp.MustCompile(`^--[a-z][a-z0-9-]*$`)
	optionPattern   = regexp.MustCompile(`^--[a-z][a-z0-9.-]*$`)
)

// validRevision reports whether v is an object id, a full ref name, or a range of two of them.
// It never starts with "-", and a ref name carries no "..".
func validRevision(v string) bool {
	single := func(x string) bool {
		return objectIDPattern.MatchString(x) || (refPattern.MatchString(x) && !strings.Contains(x, ".."))
	}
	if single(v) {
		return true
	}
	for _, sep := range []string{"...", ".."} {
		if a, b, ok := strings.Cut(v, sep); ok {
			return single(a) && single(b)
		}
	}
	return false
}

// args renders the command's arguments, after the fixed global ones.
func (c Command) args() ([]string, error) {
	if !commands[c.Name] {
		return nil, fmt.Errorf("%w: %q is not a git command this engine runs", ErrArgument, c.Name)
	}
	out := []string{c.Name}
	for _, f := range c.Flags {
		if !flagPattern.MatchString(f) && !shortFlags[f] && !commandShortFlags[c.Name][f] {
			return nil, fmt.Errorf("%w: flag %q", ErrArgument, f)
		}
		out = append(out, f)
	}
	for _, p := range c.Parents {
		if !objectIDPattern.MatchString(p) {
			return nil, fmt.Errorf("%w: parent %q is not an object id", ErrArgument, p)
		}
		out = append(out, "-p", p)
	}
	for _, o := range c.Options {
		if !optionPattern.MatchString(o.Name) {
			return nil, fmt.Errorf("%w: option name %q", ErrArgument, o.Name)
		}
		out = append(out, o.Name+"="+o.Value)
	}
	// The options of the table of keys come after the engine's, so that none of the engine's can
	// undo one.
	out = append(out, commandFlags(c.Name)...)
	if transferCommands[c.Name] && len(c.Operands) < 2 {
		// Without them git would choose a remote, and refspecs, from the configuration.
		return nil, fmt.Errorf("%w: %s needs a repository and at least one refspec", ErrArgument, c.Name)
	}
	if urlCommands[c.Name] && (len(c.Operands) == 0 || !isRepositoryURL(c.Operands[0])) {
		// A remote's name would make git read the remote's URL from the configuration.
		return nil, fmt.Errorf("%w: %s needs a URL as its repository", ErrArgument, c.Name)
	}
	for _, v := range c.Revisions {
		if !validRevision(v) {
			return nil, fmt.Errorf("%w: revision %q", ErrArgument, v)
		}
		out = append(out, v)
	}
	if len(c.Operands) > 0 || (len(c.Revisions) > 0 && pathspecCommands[c.Name]) {
		out = append(out, "--")
		out = append(out, c.Operands...)
	}
	return out, nil
}

// Config builds a Runner.
type Config struct {
	Binary   string  // absolute path of git
	WorkTree string  // absolute path; the directory of every process
	Starter  Starter // nil is ExecStarter
	// Path is the PATH the processes get, so that git finds ssh and helpers. Empty is no PATH.
	Path string
	// Agents holds values for the agent variables; a name that is not in AgentVariables() is
	// ignored.
	Agents map[string]string
	// OperatorHome is the home directory whose user configuration, and whose default attributes
	// file, Capture reads. Empty reads none. SystemConfig is the system configuration file;
	// empty is git's own default.
	OperatorHome, SystemConfig string
}

// Runner starts every git process of the milestone. It is bound to a git, a work tree and a
// starter, and it owns an empty hooks directory and a home directory that it removes on Close.
type Runner struct {
	binary, workTree string
	starter          Starter
	path             string
	agents           map[string]string
	root, hooks      string
	home             string
	operatorHome     string
	systemConfig     string

	mu            sync.Mutex
	captured      *Captured // set by Adopt
	operationFile string    // the file that replaces the system and user configuration
	points        transactionPoints
}

// NewRunner makes a Runner and the directories it owns.
func NewRunner(cfg Config) (*Runner, error) {
	if !filepath.IsAbs(cfg.Binary) || !filepath.IsAbs(cfg.WorkTree) {
		return nil, errors.New("git: the binary and the work tree must be absolute paths")
	}
	starter := cfg.Starter
	if starter == nil {
		starter = ExecStarter{}
	}
	root, err := os.MkdirTemp("", "syndic-git-")
	if err != nil {
		return nil, err
	}
	r := &Runner{
		binary: cfg.Binary, workTree: cfg.WorkTree, starter: starter, path: cfg.Path,
		root: root, hooks: filepath.Join(root, "hooks"), home: filepath.Join(root, "home"),
		agents:       map[string]string{},
		operatorHome: cfg.OperatorHome, systemConfig: cfg.SystemConfig,
	}
	for _, name := range agentVariables {
		if v, ok := cfg.Agents[name]; ok {
			r.agents[name] = v
		}
	}
	for _, d := range []string{r.hooks, r.home} {
		if err := os.Mkdir(d, 0o700); err != nil {
			_ = os.RemoveAll(root)
			return nil, err
		}
	}
	return r, nil
}

// Close removes the directories the runner owns.
func (r *Runner) Close() error { return os.RemoveAll(r.root) }

// HooksDir is the empty hooks directory every process is given.
func (r *Runner) HooksDir() string { return r.hooks }

// environment is the whole environment of a process. Nothing is inherited: every variable by which
// git or SSH selects a program, a configuration file, a repository, an index, an object store or
// a trace output is absent, which is unset, or is set here.
func (r *Runner) environment() []string { return r.environmentWith(nil, false) }

// environmentWith is environment with extra variables set over it, and with the captured trailer
// configuration when trailers is set.
func (r *Runner) environmentWith(extra map[string]string, trailers bool) []string {
	return r.environmentFor(extra, trailers, "")
}

// environmentFor is environmentWith for a process given hooksDir as its hooks directory; "" is the
// runner's own, empty one.
func (r *Runner) environmentFor(extra map[string]string, trailers bool, hooksDir string) []string {
	env := r.baseEnvironment()
	if hooksDir != "" {
		overrides := explicitOverrides(r.hooks, nil)
		for i := range overrides {
			if overrides[i][0] == "core.hooksPath" {
				overrides[i][1] = hooksDir
			}
		}
		setOverrides(env, overrides)
	}
	r.mu.Lock()
	if r.operationFile != "" {
		env["GIT_CONFIG_GLOBAL"] = r.operationFile
	}
	if c := r.captured; c != nil {
		// The table's keys with a subsection, for each subsection the capture holds.
		overrides := explicitOverrides(r.hooks, c)
		for i := range overrides {
			if hooksDir != "" && overrides[i][0] == "core.hooksPath" {
				overrides[i][1] = hooksDir
			}
		}
		if c.attributesPath != "" {
			// The repository's own core.attributesFile outranks the operation file, and a ~/ in
			// it would expand against the runner's empty home; the resolved path outranks it.
			overrides = append(overrides, [2]string{"core.attributesFile", c.attributesPath})
		}
		if trailers {
			overrides = append(overrides, c.trailerOverrides()...)
		}
		setOverrides(env, overrides)
	}
	r.mu.Unlock()
	for k, v := range extra {
		env[k] = v
	}
	return flattenEnvironment(env)
}

// baseEnvironment is the environment before the operation's configuration file is chosen.
func (r *Runner) baseEnvironment() map[string]string {
	devNull := os.DevNull
	env := map[string]string{
		"LC_ALL": "C", "LANG": "C", "LANGUAGE": "C",
		"GIT_EDITOR": ":", "GIT_SEQUENCE_EDITOR": ":", "EDITOR": ":", "VISUAL": ":",
		"GIT_PAGER": "cat", "PAGER": "cat",
		"GIT_TERMINAL_PROMPT": "0",
		// HOME and XDG_CONFIG_HOME are an empty directory the runner owns, so that no
		// per-user file (git's own, a credential helper's, ssh's) is read from the operator's
		// home; the captured configuration is the only configuration. This also moves where gpg
		// looks unless GNUPGHOME is passed as an agent variable.
		"HOME": r.home, "XDG_CONFIG_HOME": r.home,
		// Operands are literal paths: no pathspec magic, no globs.
		"GIT_LITERAL_PATHSPECS": "1",
		"GIT_CONFIG_GLOBAL":     devNull, "GIT_CONFIG_SYSTEM": devNull, "GIT_CONFIG_NOSYSTEM": "1",
		// The system attributes file goes with the system configuration: git does not read it,
		// so the only attribute files outside the tree are the ones the capture hashes.
		"GIT_ATTR_NOSYSTEM":      "1",
		"GIT_NO_REPLACE_OBJECTS": "1",
		// Grafts are off too: an empty graft file replaces <git-dir>/info/grafts.
		"GIT_GRAFT_FILE":     devNull,
		"GIT_OPTIONAL_LOCKS": "0",
		"GIT_CONFIG_COUNT":   "0",
	}
	if r.path != "" {
		env["PATH"] = r.path
	}
	for k, v := range r.agents {
		env[k] = v
	}
	// The variables and the explicit configuration of the table of keys, which outrank the
	// repository's own file.
	for k, v := range tableEnvironment() {
		env[k] = v
	}
	setOverrides(env, explicitOverrides(r.hooks, nil))
	return env
}

// setOverrides writes explicit configuration into env, replacing any.
func setOverrides(env map[string]string, overrides [][2]string) {
	for k := range env {
		if strings.HasPrefix(k, "GIT_CONFIG_KEY_") || strings.HasPrefix(k, "GIT_CONFIG_VALUE_") {
			delete(env, k)
		}
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(len(overrides))
	for i, kv := range overrides {
		env["GIT_CONFIG_KEY_"+strconv.Itoa(i)] = kv[0]
		env["GIT_CONFIG_VALUE_"+strconv.Itoa(i)] = kv[1]
	}
}

func flattenEnvironment(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// Run starts git for c with the given timeout. A lock held by another git process, or any other
// failure of git, is the Outcome's exit status and messages; nothing is retried.
func (r *Runner) Run(ctx context.Context, c Command, timeout time.Duration) (Outcome, error) {
	return r.start(ctx, c, timeout, nil)
}

// start is Run with extra variables in the process's environment.
func (r *Runner) start(ctx context.Context, c Command, timeout time.Duration, extra map[string]string) (Outcome, error) {
	p, err := r.process(c, timeout, extra)
	if err != nil {
		return Outcome{}, err
	}
	return r.starter.Start(ctx, p)
}

// startStream is start with standard output handed to w as it is produced. It needs a starter that
// streams: one that returns its output whole would hold the whole of a blob and could not be
// cancelled while it was produced, so it is ErrNotStreaming and starts no process.
func (r *Runner) startStream(ctx context.Context, c Command, timeout time.Duration, extra map[string]string, w io.Writer) (Outcome, error) {
	s, ok := r.starter.(StreamStarter)
	if !ok {
		return Outcome{}, ErrNotStreaming
	}
	p, err := r.process(c, timeout, extra)
	if err != nil {
		return Outcome{}, err
	}
	return s.StartStream(ctx, p, w)
}

// process checks the command against the runner's rules and makes the process to start.
func (r *Runner) process(c Command, timeout time.Duration, extra map[string]string) (Process, error) {
	if timeout <= 0 {
		return Process{}, fmt.Errorf("%w: a process needs a positive timeout", ErrArgument)
	}
	args, err := c.args()
	if err != nil {
		return Process{}, err
	}
	entries, err := os.ReadDir(r.hooks)
	if err != nil {
		return Process{}, err
	}
	if len(entries) != 0 {
		return Process{}, errors.New("git: the runner's hooks directory is not empty")
	}
	if err := r.verifyCaptured(); err != nil {
		return Process{}, err
	}
	if err := r.checkRepository(c); err != nil {
		return Process{}, err
	}
	global := []string{"--no-pager", "--literal-pathspecs", "--no-replace-objects", "--no-optional-locks"}
	return Process{
		Path:    r.binary,
		Args:    append(global, args...),
		Env:     r.environmentFor(extra, c.trailerConfig, c.hooksDir),
		Dir:     r.workTree,
		Stdin:   c.Stdin,
		Timeout: timeout,
	}, nil
}
