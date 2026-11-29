//go:build linux

package acceptance

import (
	"context"
	"path/filepath"

	"github.com/boldfield/syndic/internal/execproxy"
	"github.com/boldfield/syndic/internal/sandbox"
)

// enforcementBackend is the real sandbox backend of this platform: user,
// mount, PID and network namespaces.
func enforcementBackend(sup sandbox.Supervisor, sys sandbox.SystemLocations) sandbox.Backend {
	return sandbox.NewLinuxNamespaces(context.Background(), sup, sys)
}

// proxyConfig is the call's listener: a Unix socket, which the backend places
// in the command's namespace behind a forwarder on the namespace's loopback.
func proxyConfig(dir string, cfg execproxy.Config) execproxy.Config {
	cfg.Network = "unix"
	cfg.Addr = filepath.Join(dir, "proxy.sock")
	return cfg
}

// proxyAddrInSandbox is where a command reaches the proxy.
func proxyAddrInSandbox(*execproxy.Proxy) string { return sandbox.NamespaceProxyAddr }

// otherListenerNetwork is the network a command dials to reach a listener
// that is not its own.
func otherListenerNetwork(p *execproxy.Proxy) string { return p.Network() }
