//go:build unix

// Package reload runs the part of a reload that precedes admission: it
// identifies the engine's executable and runs its `-check` as a bounded child
// (v12 delta, section 3, steps 3 and 4, and section 8).
package reload

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// The words of Outcome.Detail (v12 delta, section 3, steps 3 to 5). A detail
// is never the child's output.
const (
	DetailNoExecutable      = "no_executable"
	DetailCheckNotStarted   = "check_not_started"
	DetailCheckTimeout      = "check_timeout"
	DetailCheckOutput       = "check_output"
	DetailCheckError        = "check_error"
	DetailExecutableChanged = "executable_changed"
)

const (
	// DefaultTimeout is the deadline of the check child.
	DefaultTimeout = 10 * time.Second
	// MaxStdout and MaxStderr are the most the engine reads of each stream.
	MaxStdout = 64 << 10
	MaxStderr = 16 << 10

	checkHeader     = "syndic-check/1"
	maxRefusals     = 64
	maxRefusalBytes = 512
	// drainGrace bounds the read of the pipes after the child has been
	// reaped and its group killed, for a holder that left the group.
	drainGrace = 2 * time.Second
)

// Identity is what the engine records of its executable's file at step 3.
type Identity struct {
	Path    string
	Dev     uint64
	Ino     uint64
	Size    int64
	ModTime time.Time
}

// Outcome is the result of running the check child. Exactly one of OK,
// Refusals, Canceled and Detail describes it.
type Outcome struct {
	// OK is true for exit status 0 and exactly the two well-formed lines;
	// Hash is then the roster file's SHA-256 the child printed.
	OK   bool
	Hash string
	// Refusals are the lines of a refusal (exit status 1), in the child's order.
	Refusals []string
	// Canceled is true when the cancel was signalled; the group was killed.
	Canceled bool
	// Detail is one of the Detail words when nothing above applies.
	Detail string
	// Identity is the executable recorded before the child was started. It is
	// set whenever the executable was identified.
	Identity Identity
}

// Config is what a check run needs.
type Config struct {
	// Executable resolves the running executable's path; nil is os.Executable.
	Executable func() (string, error)
	// Args are the arguments the engine was started with, without argv[0].
	Args []string
	// Dir and Env are the child's working directory and environment; empty
	// and nil are the engine's own.
	Dir string
	Env []string
	// Timeout is the deadline; zero is DefaultTimeout.
	Timeout time.Duration
	// After makes the deadline's timer; nil is the real clock. It returns the
	// channel that fires at the deadline and a stop function.
	After func(d time.Duration) (<-chan time.Time, func())
	// TempParent is the directory the probe's directory is made in; empty is
	// the system's.
	TempParent string
	// Launcher is the command, TrampolineArg included, that runs Trampoline
	// in the engine's own image; nil is the running image.
	Launcher []string
}

// Identify resolves the executable and records the file's identity
// (device, inode, size and modification time). It fails when the path cannot
// be resolved or no regular executable file is there.
func Identify(executable func() (string, error)) (Identity, error) {
	if executable == nil {
		executable = os.Executable
	}
	path, err := executable()
	if err != nil {
		return Identity{}, fmt.Errorf("resolve executable: %w", err)
	}
	return identifyPath(path)
}

func identifyPath(path string) (Identity, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Identity{}, fmt.Errorf("executable: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return Identity{}, fmt.Errorf("executable %s is not a regular executable file", path)
	}
	return Identity{Path: path, Dev: uint64(st.Dev), Ino: uint64(st.Ino), Size: info.Size(), ModTime: info.ModTime()}, nil //nolint:unconvert,gosec
}

// Unchanged reports whether the file now at the recorded path has the
// recorded device, inode, size and modification time (admission, step 5).
func (id Identity) Unchanged() bool {
	now, err := identifyPath(id.Path)
	if err != nil {
		return false
	}
	return now.Dev == id.Dev && now.Ino == id.Ino && now.Size == id.Size && now.ModTime.Equal(id.ModTime)
}

// Run identifies the executable and runs it with -check. Cancelling ctx kills
// the child's whole group and reaps it. No lock is taken.
func Run(ctx context.Context, cfg Config) Outcome {
	id, err := Identify(cfg.Executable)
	if err != nil {
		return Outcome{Detail: DetailNoExecutable}
	}
	out := runChild(ctx, cfg, id)
	out.Identity = id
	return out
}

// beforeStartHook is a test seam run immediately before the child is started.
var beforeStartHook func()

type streamResult struct {
	data     []byte
	exceeded bool
}

// readCapped reads up to max bytes, keeping them when keep is set, and
// reports it when more than max were sent. It signals excess at once.
func readCapped(r io.Reader, max int, keep bool, excess chan<- struct{}) streamResult {
	var res streamResult
	buf := make([]byte, 4096)
	total := 0
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if keep && total < max {
				take := min(n, max-total)
				res.data = append(res.data, buf[:take]...)
			}
			total += n
			if total > max && !res.exceeded {
				res.exceeded = true
				select {
				case excess <- struct{}{}:
				default:
				}
			}
		}
		if err != nil {
			return res
		}
	}
}

// checkOnlyFlags are the flags the check sets itself; Go flag parsing keeps
// the last occurrence, so an original argument naming one would override it.
var checkOnlyFlags = map[string]bool{"check": true, "check-deadline": true, "check-tmpdir": true}

// valuelessFlags are the original flags that take no separate value.
var valuelessFlags = map[string]bool{"check": true, "probe-missing": true, "version": true}

// withoutCheckFlags drops the check-only flags from the original arguments,
// as far as flag parsing reads flags: up to the first "--" or non-flag.
func withoutCheckFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || len(a) < 2 || a[0] != '-' {
			return append(out, args[i:]...)
		}
		name := strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-")
		value := strings.Contains(name, "=")
		if value {
			name = name[:strings.Index(name, "=")]
		}
		takesNext := !value && !valuelessFlags[name]
		if checkOnlyFlags[name] {
			if takesNext {
				i++
			}
			continue
		}
		out = append(out, a)
		if takesNext && i+1 < len(args) {
			i++
			out = append(out, args[i])
		}
	}
	return out
}

func runChild(ctx context.Context, cfg Config, id Identity) Outcome {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	tmp, err := os.MkdirTemp(cfg.TempParent, "syndic-check-")
	if err != nil {
		return Outcome{Detail: DetailCheckNotStarted}
	}
	// What the child left, when it was killed or not, is removed.
	defer func() { _ = os.RemoveAll(tmp) }()

	launcher := cfg.Launcher
	if launcher == nil {
		if launcher, err = defaultLauncher(); err != nil {
			return Outcome{Detail: DetailCheckNotStarted}
		}
	}
	args := append([]string{"-check", "-check-deadline=" + timeout.String(), "-check-tmpdir=" + tmp}, withoutCheckFlags(cfg.Args)...)
	// The trampoline replaces itself with the check: argv[0] is the path.
	trampolineArgs := append(append(slices.Clone(launcher[1:]), id.Path, id.Path), args...)
	cmd := exec.Command(launcher[0], trampolineArgs...) //nolint:gosec // the engine's own executable
	cmd.Dir = cfg.Dir
	cmd.Env = cfg.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return Outcome{Detail: DetailCheckNotStarted}
	}
	defer func() { _ = devNull.Close() }()
	var pipes [3][2]*os.File // standard output, standard error, status
	for i := range pipes {
		if pipes[i][0], pipes[i][1], err = os.Pipe(); err != nil {
			for _, p := range pipes[:i] {
				_ = p[0].Close()
				_ = p[1].Close()
			}
			return Outcome{Detail: DetailCheckNotStarted}
		}
	}
	outR, errR, statusR := pipes[0][0], pipes[1][0], pipes[2][0]
	defer func() { _ = outR.Close(); _ = errR.Close(); _ = statusR.Close() }()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devNull, pipes[0][1], pipes[1][1]
	cmd.ExtraFiles = []*os.File{pipes[2][1]} // trampolineStatusFD
	if beforeStartHook != nil {
		beforeStartHook()
	}
	err = cmd.Start()
	for _, p := range pipes {
		_ = p[1].Close()
	}
	if err != nil {
		return Outcome{Detail: DetailCheckNotStarted}
	}
	pgid := cmd.Process.Pid
	killGroup := func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) }

	excess := make(chan struct{}, 2)
	outDone := make(chan streamResult, 1)
	errDone := make(chan streamResult, 1)
	go func() { outDone <- readCapped(outR, MaxStdout, true, excess) }()
	go func() { errDone <- readCapped(errR, MaxStderr, false, excess) }()
	statusDone := make(chan streamResult, 1)
	go func() { statusDone <- readCapped(statusR, 1, true, make(chan struct{}, 1)) }()
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	after := cfg.After
	if after == nil {
		after = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTimer(d)
			return t.C, func() { t.Stop() }
		}
	}
	deadline, stop := after(timeout)
	defer stop()

	var (
		waitErr                  error
		timedOut, canceled, over bool
	)
	select {
	case waitErr = <-waited:
	case <-deadline:
		timedOut = true
	case <-ctx.Done():
		canceled = true
	case <-excess:
		over = true
	}
	if timedOut || canceled || over {
		killGroup()
		waitErr = <-waited
	}
	// A holder of the pipes that stayed in the group does not outlive the
	// check; the pipes then reach end of file.
	killGroup()
	now := time.Now().Add(drainGrace)
	_ = outR.SetReadDeadline(now)
	_ = errR.SetReadDeadline(now)
	_ = statusR.SetReadDeadline(now)
	stdout := <-outDone
	stderr := <-errDone
	status := <-statusDone
	over = over || stdout.exceeded || stderr.exceeded

	switch {
	case canceled:
		return Outcome{Canceled: true}
	case len(status.data) > 0:
		// The trampoline could not replace itself with the check.
		return Outcome{Detail: DetailCheckNotStarted}
	case timedOut:
		return Outcome{Detail: DetailCheckTimeout}
	case over:
		return Outcome{Detail: DetailCheckOutput}
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
		return Outcome{Detail: DetailCheckError}
	}
	code := 0
	if exitErr != nil {
		code = exitErr.ExitCode() // -1 when killed by a signal
	}
	switch code {
	case 0:
		return parseOK(stdout.data)
	case 1:
		return parseRefused(stdout.data)
	default:
		return Outcome{Detail: DetailCheckError}
	}
}

func badOutput() Outcome { return Outcome{Detail: DetailCheckOutput} }

// splitLines splits output that ends in a newline into its lines.
func splitLines(b []byte) ([]string, bool) {
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return nil, false
	}
	return strings.Split(string(b[:len(b)-1]), "\n"), true
}

func parseOK(b []byte) Outcome {
	lines, ok := splitLines(b)
	if !ok || len(lines) != 2 || lines[0] != checkHeader {
		return badOutput()
	}
	hash, found := strings.CutPrefix(lines[1], "ok ")
	if !found || !wellFormedHash(hash) {
		return badOutput()
	}
	return Outcome{OK: true, Hash: hash}
}

func wellFormedHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func parseRefused(b []byte) Outcome {
	lines, ok := splitLines(b)
	if !ok || len(lines) < 2 || lines[0] != checkHeader {
		return badOutput()
	}
	countText, found := strings.CutPrefix(lines[1], "refused ")
	if !found {
		return badOutput()
	}
	n, err := strconv.Atoi(countText)
	if err != nil || strconv.Itoa(n) != countText || n < 1 || n > maxRefusals {
		return badOutput()
	}
	refusals := lines[2:]
	if len(refusals) != n {
		return badOutput()
	}
	for _, l := range refusals {
		if len(l) > maxRefusalBytes || !utf8.ValidString(l) || bytes.ContainsAny([]byte(l), controlBytes) {
			return badOutput()
		}
	}
	return Outcome{Refusals: refusals}
}

// controlBytes are the bytes a printed refusal never holds.
var controlBytes = func() string {
	var b []byte
	for c := byte(0); c < 0x20; c++ {
		b = append(b, c)
	}
	return string(append(b, 0x7f))
}()
