package main

import (
	"os"
	"path/filepath"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/sandbox"
)

// backendConstructor builds the sandbox backend of a start and of the check.
// It is the platform's; a test replaces it with a fake.
var backendConstructor = platformBackend

// execOptions is the daemon's wiring of command execution: the supervisor is
// this binary's hidden subcommand, the backend the platform's, and the
// self-test keeps its check-2 file in the engine's state directory. The
// self-test's network fixture is selfTestNetwork, for check 6 under a
// network list.
func execOptions(stateDir string) (engine.ExecOptions, error) {
	exe, err := os.Executable()
	if err != nil {
		return engine.ExecOptions{}, err
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return engine.ExecOptions{}, err
	}
	return engine.ExecOptions{
		Supervisor:   sandbox.Supervisor{Command: []string{exe, sandbox.SupervisorArg}},
		NewBackend:   backendConstructor,
		ProxyNetwork: proxyNetwork(),
		ProxyAddr:    fixtureProxyAddr,
		SelfTest:     sandbox.SelfTestConfig{StateDir: stateDir, Helper: exe, Network: func() (sandbox.NetworkFixture, error) { return sandbox.SelfTestNetwork(fixtureUnix, fixtureProxyAddr) }},
	}, nil
}

// proxyNetwork is the network of a call's proxy listener on this platform.
func proxyNetwork() string {
	if fixtureUnix {
		return "unix"
	}
	return "tcp"
}
