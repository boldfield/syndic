//go:build darwin && cgo

package sandbox

// Exported for the enforcement test of package sandbox_test.
var ProfileMembers = profileMembers

const MacAllowTokenName = macAllowTokenName

// SupervisorPID returns the process ID of the supervisor of p, a Process a
// supervised backend started.
func SupervisorPID(p Process) int { return p.(*supervisedProcess).cmd.Process.Pid }
