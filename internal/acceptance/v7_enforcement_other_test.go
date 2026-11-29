//go:build !linux && !darwin

package acceptance

import (
	"github.com/boldfield/syndic/internal/execproxy"
	"github.com/boldfield/syndic/internal/sandbox"
)

// enforcementBackend is nil where no real backend exists; the enforcement
// test fails there when it is asked to run.
func enforcementBackend(sandbox.Supervisor, sandbox.SystemLocations) sandbox.Backend { return nil }

func proxyConfig(_ string, cfg execproxy.Config) execproxy.Config { return cfg }

func proxyAddrInSandbox(p *execproxy.Proxy) string { return p.Addr() }

func otherListenerNetwork(*execproxy.Proxy) string { return "tcp4" }
