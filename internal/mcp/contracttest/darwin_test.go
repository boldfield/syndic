//go:build darwin

package contracttest

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/sandbox"
)

func init() { HelperBackend = macOSSandboxExec }

// macOSSandboxExec is the backend under test.
func macOSSandboxExec() sandbox.Backend {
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
	return sandbox.NewMacOSSandboxExec(context.Background(), sup, system)
}

// TestMacOSSandboxExec runs the suite on the macOS backend. It runs only when
// SYNDIC_SANDBOX_TEST=1.
func TestMacOSSandboxExec(t *testing.T) {
	b := macOSSandboxExec()
	t.Logf("backend %s on %s/%s, configuration %v", b.Name(), runtime.GOOS, runtime.GOARCH, b.Config())
	// The zero Options are intended here: this backend reaches its proxy over loopback TCP.
	Run(t, b)
}
