//go:build linux

package contracttest

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/sandbox"
)

func init() { HelperBackend = linuxNamespaces }

// linuxNamespaces is the backend under test.
func linuxNamespaces() sandbox.Backend {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	sup := sandbox.Supervisor{
		Command:  []string{exe, sandbox.SupervisorArg},
		Sequence: sandbox.Sequence{KillGrace: 200 * time.Millisecond, CleanupDeadline: 10 * time.Second},
	}
	system := sandbox.SystemLocations{
		Path:          []string{"/usr/local/bin", "/usr/bin", "/bin"},
		ReadOnlyPaths: config.DefaultExecReadOnlyPaths(),
		Devices:       sandbox.DeviceNodes,
	}
	return sandbox.NewLinuxNamespaces(context.Background(), sup, system)
}

// TestLinuxNamespaces runs the suite on the namespace backend. It runs only
// when SYNDIC_SANDBOX_TEST=1.
func TestLinuxNamespaces(t *testing.T) {
	// A server reaches its proxy, a Unix socket on the host, at the
	// forwarder in its namespace.
	Run(t, linuxNamespaces(), Options{ProxyNetwork: "unix", ProxyAddr: sandbox.NamespaceProxyAddr})
}
