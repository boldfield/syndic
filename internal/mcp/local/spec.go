package local

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
)

// ProxyListener is one instance's proxy: where the server reaches it, the URL
// its proxy variables carry, and End, which closes the listener and revokes
// its credential when the instance's termination begins. Secrets holds the
// forms of the credential a server may echo (the password and its encoded
// forms); the launcher scrubs them along with the password in URL.
type ProxyListener struct {
	Listener sandbox.Listener
	URL      string
	Secrets  []string
	End      func()
}

// Launcher builds what the backend starts for a local server (v9 delta,
// section 6, "Policy"), from its roster entry and an instance request.
type Launcher struct {
	// Servers is the roster's mcp servers by name.
	Servers map[string]config.MCPServer
	// Path is tools.exec.path, the PATH of the server's environment.
	Path string
	// System is the command policy's system locations.
	System sandbox.SystemLocations
	// Secrets resolves the references in a server's env, at start.
	Secrets config.SecretResolver
	// Scrub receives every value that reaches a server's environment from a
	// secret. Nil adds nothing.
	Scrub *mcp.ScrubList
	// Proxy opens the proxy of an instance of a server whose network_allow is
	// not empty. Nil means there is none, and such a server is not started.
	Proxy func(req mcp.InstanceRequest, patterns []string) (ProxyListener, error)
}

// Launch builds the launch of the instance req names. The argument vector is
// the server's command and args; the environment is v7's fixed set with HOME
// at the state directory and TMPDIR at the temporary directory, the proxy
// variables under a network list, and the names in env, resolved here and
// nowhere journaled. Nothing is returned for a server the roster does not
// list as a local one. An instance that runs unconfined (req.Unconfined) is
// given no proxy: the server's network_allow is not applied to it, no
// listener is opened and no credential is made (v26 delta, section 6).
func (l *Launcher) Launch(req mcp.InstanceRequest) (Launch, error) {
	cfg, ok := l.Servers[req.Server]
	if !ok {
		return Launch{}, fmt.Errorf("mcp: server %q is not in the roster", req.Server)
	}
	if cfg.Transport != "stdio" || cfg.Command == "" {
		return Launch{}, fmt.Errorf("mcp: server %q is not a local server", req.Server)
	}
	names := make([]string, 0, len(cfg.Env))
	for n := range cfg.Env {
		names = append(names, n)
	}
	sort.Strings(names)
	pol, err := sandbox.NewServerPolicy(sandbox.ServerConfig{
		System:       l.System,
		StateDir:     req.StateDir,
		TempDir:      req.TempDir,
		WorkspaceDir: req.WorkspaceDir,
		NetworkAllow: cfg.NetworkAllow,
		EnvNames:     names,
	})
	if err != nil {
		return Launch{}, err
	}
	source := make(map[string]string, len(names))
	for _, n := range names {
		if l.Secrets == nil {
			return Launch{}, fmt.Errorf("mcp: server %q: no secret resolver for env %s", req.Server, n)
		}
		v, err := l.Secrets.Resolve(cfg.Env[n])
		if err != nil {
			// The reference is named, never a value.
			return Launch{}, fmt.Errorf("mcp: server %q: env %s: %w", req.Server, n, err)
		}
		source[n] = v
	}
	if l.Scrub != nil {
		l.Scrub.AddEnv(source)
	}
	var out Launch
	var proxyURL string
	if len(cfg.NetworkAllow) > 0 && !req.Unconfined {
		if l.Proxy == nil {
			return Launch{}, fmt.Errorf("mcp: server %q: network_allow needs an instance proxy and there is none", req.Server)
		}
		px, err := l.Proxy(req, slices.Clone(cfg.NetworkAllow))
		if err != nil {
			return Launch{}, fmt.Errorf("mcp: server %q: proxy: %w", req.Server, err)
		}
		// The proxy credential reaches the environment through the proxy
		// variables: it is scrubbed as a secret from env is, before the
		// server starts (v9 delta, section 11).
		if l.Scrub != nil {
			l.Scrub.Add(proxySecrets(px)...)
		}
		out.Spec.Proxy = &sandbox.Listener{Network: px.Listener.Network, Address: px.Listener.Address}
		proxyURL = px.URL
		out.End = px.End
	}
	out.Spec.Argv = append([]string{cfg.Command}, cfg.Args...)
	out.Spec.ScratchDir = req.StateDir
	out.Spec.TempDir = req.TempDir
	if req.TempDir != "" {
		out.Spec.Lock = mcp.InstanceLock(req.TempDir)
	}
	out.Spec.System = l.System
	out.Spec.System.ReadOnlyPaths = append(slices.Clone(l.System.ReadOnlyPaths), pol.ReadOnly...)
	out.Spec.Env = pol.Env(l.Path, proxyURL, source)
	return out, nil
}

// proxySecrets is every form of the proxy's credential to scrub: the forms
// the proxy names and the password the URL carries, so a proxy that names
// none still has its password listed.
func proxySecrets(px ProxyListener) []string {
	vals := slices.Clone(px.Secrets)
	if u, err := url.Parse(px.URL); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok {
			vals = append(vals, pw)
			// The password as it stands in the URL, when escaping changes it.
			if raw := u.User.String(); raw != "" {
				if _, enc, ok := strings.Cut(raw, ":"); ok && enc != pw {
					vals = append(vals, enc)
				}
			}
		}
	}
	return vals
}
