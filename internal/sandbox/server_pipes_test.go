package sandbox_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/sandbox/contracttest"
)

// serverPipeProcess is what a backend's process is when started with
// Spec.ServerPipes.
type serverPipeProcess interface {
	sandbox.Process
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
}

// serverPipeBound is the hard time limit of every wait in the server pipe
// checks.
const serverPipeBound = 30 * time.Second

// readAllBounded reads r to end of file and fails the test if that takes
// longer than serverPipeBound.
func readAllBounded(t *testing.T, name string, r io.Reader) string {
	t.Helper()
	type result struct {
		b   []byte
		err error
	}
	c := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(r)
		c <- result{b, err}
	}()
	select {
	case res := <-c:
		if res.err != nil {
			t.Errorf("%s: %v", name, res.err)
		}
		return string(res.b)
	case <-time.After(serverPipeBound):
		t.Fatalf("%s did not reach end of file", name)
		return ""
	}
}

func startServer(t *testing.T, b sandbox.Backend, scratch, tmp string, argv ...string) serverPipeProcess {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), serverPipeBound)
	defer cancel()
	proc, err := b.Start(ctx, sandbox.Spec{
		Argv:        argv,
		ScratchDir:  scratch,
		TempDir:     tmp,
		System:      sandbox.SystemLocations{Path: strings.Split(contracttest.DefaultPath, ":"), ReadOnlyPaths: contracttest.DefaultReadOnlyPaths(), Devices: sandbox.DeviceNodes},
		Env:         sandbox.Env(sandbox.EnvConfig{Path: contracttest.DefaultPath, TempDir: tmp}),
		Timeout:     time.Minute,
		ServerPipes: true,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sp, ok := proc.(serverPipeProcess)
	if !ok {
		_ = (sandbox.Sequence{KillGrace: time.Second, CleanupDeadline: 10 * time.Second}).Run(proc, false, nil)
		t.Fatalf("process %T has no protocol pipes", proc)
	}
	return sp
}

func confirmEnded(t *testing.T, p sandbox.Process, shellExited bool) {
	t.Helper()
	if !(sandbox.Sequence{KillGrace: 200 * time.Millisecond, CleanupDeadline: 10 * time.Second}).Run(p, shellExited, nil) {
		t.Error("containment unverified")
	}
}

// checkServerPipes runs the server pipe checks on b. scratch and tmp are the
// command's directories; helper is a path to the contract helper that the
// command can run.
func checkServerPipes(t *testing.T, b sandbox.Backend, scratch, tmp, helper string) {
	t.Run("separate_pipes", func(t *testing.T) {
		p := startServer(t, b, scratch, tmp, "/bin/sh", "-c", `read l; echo "out:$l"; echo "err:$l" >&2`)
		if _, err := io.WriteString(p.Stdin(), "hello\n"); err != nil {
			t.Fatal(err)
		}
		_ = p.Stdin().Close()
		if got := readAllBounded(t, "stdout", p.Stdout()); got != "out:hello\n" {
			t.Errorf("stdout %q", got)
		}
		if got := readAllBounded(t, "stderr", p.Stderr()); got != "err:hello\n" {
			t.Errorf("stderr %q", got)
		}
		// Output carries nothing and does not block.
		if got := readAllBounded(t, "output", p.Output()); got != "" {
			t.Errorf("output %q", got)
		}
		if st, err := p.Wait(); err != nil || st.Code != 0 {
			t.Errorf("Wait: %+v %v", st, err)
		}
		confirmEnded(t, p, true)
	})

	t.Run("closing_stdin_ends_server", func(t *testing.T) {
		p := startServer(t, b, scratch, tmp, "/bin/sh", "-c", `cat >/dev/null; echo done`)
		_ = p.Stdin().Close()
		if got := readAllBounded(t, "stdout", p.Stdout()); got != "done\n" {
			t.Errorf("stdout %q", got)
		}
		if st, err := p.Wait(); err != nil || st.Code != 0 {
			t.Errorf("Wait: %+v %v", st, err)
		}
		confirmEnded(t, p, true)
	})

	t.Run("only_the_three_descriptors", func(t *testing.T) {
		for _, mode := range []string{"list", "scan"} {
			args := []string{helper, "fds"}
			if mode == "scan" {
				args = append(args, "scan")
			}
			p := startServer(t, b, scratch, tmp, args...)
			if got := readAllBounded(t, "stdout", p.Stdout()); got != "ready\n" {
				t.Errorf("%s: helper holds descriptors beyond 0, 1 and 2: %q", mode, got)
			}
			if got := readAllBounded(t, "stderr", p.Stderr()); got != "" {
				t.Errorf("%s: stderr %q", mode, got)
			}
			_ = p.Stdin().Close()
			if st, err := p.Wait(); err != nil || st.Code != 0 {
				t.Errorf("%s: Wait: %+v %v", mode, st, err)
			}
			confirmEnded(t, p, true)
		}
	})

	t.Run("descendant_holding_pipes", func(t *testing.T) {
		p := startServer(t, b, scratch, tmp, "/bin/sh", "-c", `sleep 1000 & echo ready`)
		buf := make([]byte, len("ready\n"))
		if _, err := io.ReadFull(p.Stdout(), buf); err != nil || string(buf) != "ready\n" {
			t.Fatalf("stdout %q: %v", buf, err)
		}
		if st, err := p.Wait(); err != nil {
			t.Errorf("Wait: %+v %v", st, err)
		}
		confirmEnded(t, p, true)
		if got := readAllBounded(t, "stdout after termination", p.Stdout()); got != "" {
			t.Errorf("stdout %q", got)
		}
		if got := readAllBounded(t, "stderr after termination", p.Stderr()); got != "" {
			t.Errorf("stderr %q", got)
		}
		_ = p.Stdin().Close()
	})
}
