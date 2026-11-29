//go:build darwin && cgo

package sandbox_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/sandbox"
)

// testMacServerPipes runs the server pipe checks on the macOS backend, then
// the profile's filesystem and network rules for a process started with
// ServerPipes.
func testMacServerPipes(t *testing.T, b sandbox.Backend, helperBin string) {
	c := newMacCall(t)
	helper := filepath.Join(c.tmp, "helper")
	bin, err := os.ReadFile(helperBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helper, bin, 0o755); err != nil {
		t.Fatal(err)
	}
	checkServerPipes(t, b, c.scratch, c.tmp, helper)

	t.Run("rules_hold", func(t *testing.T) {
		secret := filepath.Join(c.outside, "secret")
		if err := os.WriteFile(secret, []byte("secret"), 0o644); err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()
		script := `cat "$1" 2>/dev/null && echo read-outside
echo x > "$2/ok" && echo wrote-scratch
echo x > "$3/bad" 2>/dev/null && echo wrote-outside
echo done`
		p := startServer(t, b, c.scratch, c.tmp, "/bin/sh", "-c", script, "sh", secret, c.scratch, c.outside)
		_ = p.Stdin().Close()
		got := readAllBounded(t, "stdout", p.Stdout())
		if got != "wrote-scratch\ndone\n" {
			t.Errorf("filesystem rules: stdout %q", got)
		}
		if _, err := os.Stat(filepath.Join(c.outside, "bad")); err == nil {
			t.Error("a server wrote outside its directories")
		}
		_ = readAllBounded(t, "stderr", p.Stderr())
		if _, err := p.Wait(); err != nil {
			t.Errorf("Wait: %v", err)
		}
		confirmEnded(t, p, true)

		// No proxy listener: no connection, to the loopback or elsewhere.
		p = startServer(t, b, c.scratch, c.tmp, helper, "connect", "tcp4", l.Addr().String())
		_ = p.Stdin().Close()
		lines := strings.Fields(readAllBounded(t, "stdout", p.Stdout()))
		_ = readAllBounded(t, "stderr", p.Stderr())
		if len(lines) < 2 || lines[0] != "ready" || lines[1] != "denied" {
			t.Errorf("network rules: helper output %q, want a denied connection", lines)
		}
		if _, err := p.Wait(); err != nil {
			t.Errorf("Wait: %v", err)
		}
		confirmEnded(t, p, true)
	})

	t.Run("server_self_test", func(t *testing.T) {
		sys := macDefaultSystem()
		res := sandbox.RunServersAtStart(context.Background(), b, serverSelfTestConfig(t, sys))
		if err := res.Err(); err != nil {
			t.Fatal(err)
		}
	})
}
