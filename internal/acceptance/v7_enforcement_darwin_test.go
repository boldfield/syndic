//go:build darwin

package acceptance

import (
	"context"

	"github.com/boldfield/syndic/internal/execproxy"
	"github.com/boldfield/syndic/internal/sandbox"
)

// enforcementBackend is the real sandbox backend of this platform: a
// sandbox-exec profile generated per call, with a supervisor.
func enforcementBackend(sup sandbox.Supervisor, sys sandbox.SystemLocations) sandbox.Backend {
	return sandbox.NewMacOSSandboxExec(context.Background(), sup, sys)
}

// proxyConfig is the call's listener: one loopback port, which the profile
// permits the command to connect to.
func proxyConfig(_ string, cfg execproxy.Config) execproxy.Config {
	cfg.Network = "tcp"
	cfg.Addr = "127.0.0.1:0"
	return cfg
}

// proxyAddrInSandbox is where a command reaches the proxy.
func proxyAddrInSandbox(p *execproxy.Proxy) string { return p.Addr() }

// otherListenerNetwork is the network a command dials to reach a listener
// that is not its own.
func otherListenerNetwork(*execproxy.Proxy) string { return "tcp4" }
