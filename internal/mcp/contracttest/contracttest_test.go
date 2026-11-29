package contracttest

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/sandbox"
)

func TestMain(m *testing.M) { os.Exit(Main(m)) }

// The fixture answers the legacy handshake, lists its tools and runs the
// echo and stderr tools, over plain pipes and with no sandbox.
func TestFixtureProtocol(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errw strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveFixture(inR, outW, &errw)
		_ = outW.Close()
	}()
	send := func(line string) string {
		go func() { _, _ = io.WriteString(inW, line+"\n") }()
		buf := make([]byte, 4096)
		n, err := outR.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		return string(buf[:n])
	}
	if got := send(`{"jsonrpc":"2.0","id":1,"method":"server/discover"}`); !strings.Contains(got, `"code":-32601`) {
		t.Errorf("discover: %s", got)
	}
	if got := send(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{}}`); !strings.Contains(got, protocolRevision) {
		t.Errorf("initialize: %s", got)
	}
	if got := send(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`); !strings.Contains(got, `"detach"`) {
		t.Errorf("tools/list: %s", got)
	}
	if got := send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`); !strings.Contains(got, `"text":"hi"`) {
		t.Errorf("echo: %s", got)
	}
	send(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"stderr","arguments":{"text":"` + markerStderr + `"}}}`)
	_ = inW.Close()
	<-done
	if !strings.Contains(errw.String(), stderrBanner) || !strings.Contains(errw.String(), markerStderr) {
		t.Errorf("standard error: %q", errw.String())
	}
}

// The fixture starts at most one child: a second detach is denied.
func TestFixtureDetachesOnce(t *testing.T) {
	f := &fixture{errw: io.Discard}
	beat := filepath.Join(t.TempDir(), "beat")
	got := f.runTool(callParams{Name: "detach", Arguments: map[string]string{"beat": beat}})
	pid, err := strconv.Atoi(strings.TrimPrefix(got, "ok "))
	if !strings.HasPrefix(got, "ok ") || err != nil {
		t.Fatalf("first detach: %q", got)
	}
	// The child leads its own session: end its group, then reap it.
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		if p, err := os.FindProcess(pid); err == nil {
			_, _ = p.Wait()
		}
	})
	if got := f.runTool(callParams{Name: "detach", Arguments: map[string]string{"beat": beat + "2"}}); !strings.HasPrefix(got, "denied ") {
		t.Errorf("second detach: %q", got)
	}
	time.Sleep(10 * beatEvery)
	if _, err := os.Stat(beat + "2"); err == nil {
		t.Error("a second child ran")
	}
}

// Each self-test check that fails leaves the fixture unoffered, named, with
// nothing started. A fake backend stands in: no enforcement is needed.
func TestSelfTestFailures(t *testing.T) {
	SelfTestFailures(t, sandbox.NewFake(sandbox.Required(false)))
}
