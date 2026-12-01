package contracttest

import (
	"os"
	"testing"

	"github.com/boldfield/syndic/internal/sandbox"
)

// Main is a test binary's TestMain. The suite re-executes the binary as the
// sandbox supervisor, as the fixture server, as the fixture's detached child
// and as the self-test's helper, each by a hidden first argument; Main
// serves those and otherwise runs the tests.
func Main(m *testing.M) int {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case sandbox.SupervisorArg:
			return sandbox.Supervise(os.Stderr)
		case sandbox.SelfTestHelperArg:
			return sandbox.SelfTestHelper(os.Args[2:], os.Stdout)
		case fixtureFlag:
			return runFixtureServer()
		case engineFlag:
			if len(os.Args) > 2 {
				return runEngineHelper(os.Args[2])
			}
			return 2
		case childFlag:
			if len(os.Args) > 2 {
				runChild(os.Args[2])
			}
			return 0
		}
	}
	return m.Run()
}
