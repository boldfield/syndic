package contracttest

import (
	"io"
	"os"
	"strings"
	"testing"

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

// Each self-test check that fails leaves the fixture unoffered, named, with
// nothing started. A fake backend stands in: no enforcement is needed.
func TestSelfTestFailures(t *testing.T) {
	SelfTestFailures(t, sandbox.NewFake(sandbox.Required(false)))
}
