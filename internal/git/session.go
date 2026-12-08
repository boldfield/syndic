package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Session is one git process the caller talks to line by line: it is started, written to, read
// from, and ended, and it is the caller who decides when each happens. v14's addendum 1 needs it
// for the ref transaction (section 2, "Terms"), where git must be told to prepare, and only after
// it has said so told to publish.
type Session interface {
	// Send writes s to the process's input and returns the number of bytes written. A write that
	// fails with no byte written wrote nothing git could read.
	Send(s string) (int, error)
	// Recv returns the next line of standard output without its newline. io.EOF is the end of the
	// output: the process has closed it, normally by ending.
	Recv() (string, error)
	// CloseInput ends the process's input. It does nothing after the first call.
	CloseInput() error
	// Kill ends the process by force. It does nothing after the process has been waited for.
	Kill()
	// End closes the input, waits for the process, and reports how it ended. It may be called more
	// than once and reports the same each time. A process that exits non-zero is an Outcome, as for
	// Starter.
	End() (Outcome, error)
}

// InteractiveStarter is a Starter that can start a process and hand it to the caller as a Session.
// The contained starters implement it with the same containment as for Start.
type InteractiveStarter interface {
	Starter
	StartSession(ctx context.Context, p Process) (Session, error)
}

// ErrNotInteractive is the error of an operation that needs a Session on a runner whose starter
// is not an InteractiveStarter. It starts no process.
var ErrNotInteractive = errors.New("git: the runner's starter cannot run a process the caller talks to")

// errInputClosed is the error of a Send after the input was closed.
var errInputClosed = errors.New("git: the process's input is closed")

// StartSession implements InteractiveStarter. p.Stdin is not used.
func (ExecStarter) StartSession(ctx context.Context, p Process) (Session, error) {
	runCtx, cancel := context.WithTimeout(ctx, p.Timeout)
	cmd := exec.CommandContext(runCtx, p.Path, p.Args...)
	cmd.Dir = p.Dir
	cmd.Env = append([]string{}, p.Env...)
	cmd.WaitDelay = time.Second
	s := &execSession{cmd: cmd, parent: ctx, runCtx: runCtx, cancel: cancel}
	cmd.Stderr = &s.stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	s.stdin, s.stdout = in, bufio.NewReader(out)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	return s, nil
}

type execSession struct {
	cmd    *exec.Cmd
	parent context.Context
	runCtx context.Context
	cancel context.CancelFunc
	stdout *bufio.Reader
	stderr bytes.Buffer

	mu       sync.Mutex
	stdin    io.WriteCloser
	inClosed bool
	ended    bool
	outcome  Outcome
	endErr   error
}

func (s *execSession) Send(str string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inClosed {
		return 0, errInputClosed
	}
	return io.WriteString(s.stdin, str)
}

func (s *execSession) Recv() (string, error) {
	line, err := s.stdout.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSuffix(line, "\n"), nil
}

func (s *execSession) CloseInput() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inClosed {
		return nil
	}
	s.inClosed = true
	return s.stdin.Close()
}

func (s *execSession) Kill() {
	s.mu.Lock()
	ended := s.ended
	s.mu.Unlock()
	if !ended && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}

func (s *execSession) End() (Outcome, error) {
	_ = s.CloseInput()
	s.mu.Lock()
	if s.ended {
		defer s.mu.Unlock()
		return s.outcome, s.endErr
	}
	s.mu.Unlock()
	err := s.cmd.Wait()
	s.cancel()
	out := Outcome{Stderr: s.stderr.Bytes()}
	var ee *exec.ExitError
	switch {
	case s.parent.Err() != nil:
		// The caller gave up; that is not git failing, and not the process's own timeout.
		s.finish(Outcome{}, s.parent.Err())
		return Outcome{}, s.parent.Err()
	case s.runCtx.Err() == context.DeadlineExceeded:
		out.TimedOut, out.ExitCode = true, -1
	case err == nil:
	case errors.As(err, &ee):
		out.ExitCode = ee.ExitCode()
	default:
		s.finish(Outcome{}, err)
		return Outcome{}, err
	}
	s.finish(out, nil)
	return out, nil
}

func (s *execSession) finish(o Outcome, err error) {
	s.mu.Lock()
	s.ended, s.outcome, s.endErr = true, o, err
	s.mu.Unlock()
}
