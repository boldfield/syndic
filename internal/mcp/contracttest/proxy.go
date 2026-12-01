package contracttest

// The clauses on the instance's proxy (v9 delta, section 6, "The proxy";
// section 11, "Local servers"). A server with a network list reaches the
// network through its instance's proxy listener and nowhere else, so the
// clauses are about what the proxy journals and when it is closed, with the
// real backend carrying the server's requests to the listener.
//
// The proxy's upstream is never opened: the requests the fixture sends are
// ones the proxy refuses, a host the list does not name and a listed host
// whose address the address rule refuses, the one the resolver here gives
// every name. A refusal is journaled as an open would be, before anything
// else happens to the connection, and no test contacts a host.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/execproxy"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/local"
	"github.com/boldfield/syndic/internal/sandbox"
)

// Options say how the backend under test is wired to what the suite adds.
type Options struct {
	// ProxyNetwork is the network of an instance's proxy listener, "unix" or
	// "tcp"; empty means "tcp".
	ProxyNetwork string
	// ProxyAddr is the address a server reaches its proxy at, when that is
	// not the listener's own: a Linux server reaches it through the
	// forwarder in its namespace.
	ProxyAddr string
}

const (
	// listedHost is the one host the network list names.
	listedHost = "listed.example.com"
	// unlistedHost is a host it does not.
	unlistedHost = "unlisted.example.org"
)

// runProxy runs the subtests of the proxy clauses.
func (h *harness) runProxy(t *testing.T) {
	t.Run("proxy_connection_journaled_with_server_instance_call", h.proxyJournaled)
	t.Run("proxy_background_connection_journaled_and_stops_with_instance", h.proxyBackground)
	t.Run("proxy_listener_closed_when_termination_begins", h.proxyClosedAtTermination)
	t.Run("proxy_no_connection_outside_owner_life", h.proxyOwnerLife)
}

// proxyHooks is what a run wires to an instance's proxy besides the
// listener: the call in flight, which the connection is journaled with, and
// whether the instance's owner is live.
type proxyHooks struct {
	h     *harness
	store *journal.Store

	mu       sync.Mutex
	call     string
	ownerErr error
}

func (h *harness) newProxyHooks() *proxyHooks { return &proxyHooks{h: h, store: h.store} }

func (p *proxyHooks) setCall(id string) {
	p.mu.Lock()
	p.call = id
	p.mu.Unlock()
}

func (p *proxyHooks) callID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.call
}

func (p *proxyHooks) setOwnerErr(err error) {
	p.mu.Lock()
	p.ownerErr = err
	p.mu.Unlock()
}

func (p *proxyHooks) ownerLive() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ownerErr
}

// loopback resolves every name to an address the address rule refuses.
type loopback struct{}

func (loopback) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
}

// open opens the proxy of the instance req names, as the run's launcher does
// for a server with a network list: one listener and credential for the
// instance, its connections journaled with the instance and, here, the call
// in flight.
func (p *proxyHooks) open(req mcp.InstanceRequest, patterns []string) (local.ProxyListener, error) {
	opts := p.h.opts
	cfg := execproxy.InstanceConfig{
		Patterns: patterns,
		Network:  opts.ProxyNetwork,
		Journal:  execproxy.MCPStoreJournal{Store: p.store, InstanceID: req.ID, Call: p.callID},
		// The owner is live while the test says so.
		OwnerLive: p.ownerLive,
		Resolver:  loopback{},
	}
	dir := ""
	if opts.ProxyNetwork == "unix" {
		var err error
		if dir, err = os.MkdirTemp("", "mcp-proxy-"); err != nil {
			return local.ProxyListener{}, err
		}
		cfg.Addr = filepath.Join(dir, "proxy.sock")
	}
	ip, err := execproxy.NewInstance(cfg)
	if err != nil {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
		return local.ProxyListener{}, err
	}
	addr := opts.ProxyAddr
	if addr == "" {
		addr = ip.Addr()
	}
	return local.ProxyListener{
		Listener: sandbox.Listener{Network: ip.Network(), Address: ip.Addr()},
		URL:      ip.ProxyURL(addr),
		Secrets:  ip.ScrubValues(),
		End: func() {
			ip.BeginTermination()
			if dir != "" {
				_ = os.RemoveAll(dir)
			}
		},
	}, nil
}

// proxyServer is the fixture server with a network list.
func (h *harness) proxyServer() config.MCPServer {
	cfg := h.server
	cfg.Instance = config.MCPInstanceTurn
	cfg.NetworkAllow = []string{listedHost}
	return cfg
}

// proxyRig is a rig whose servers have a network list and whose instances'
// proxies are hooks'. Its backend is the harness's behind probe.
func (h *harness) proxyRig(t *testing.T, hooks *proxyHooks) (*rig, *probeBackend, config.MCPServer) {
	t.Helper()
	enforced, reason := h.backend.Capabilities()
	if ok, missing := sandbox.Supported(enforced, true); !ok {
		t.Fatalf("backend %s does not enforce a network list (missing %s): %s", h.backend.Name(), missing, reason)
	}
	cfg := h.proxyServer()
	probe := &probeBackend{Backend: h.backend, store: h.store}
	return h.newRigWith(t, rigOptions{backend: probe, server: &cfg, proxy: hooks.open}), probe, cfg
}

// proxyCall is a call of proxy_request for target in the turn of req.
func proxyCall(req local.CallRequest, target string) local.CallRequest {
	req.Tool, req.Args = "proxy_request", mustJSON(map[string]string{"target": target})
	return req
}

// connection is an mcp_connection record.
type connection struct {
	Seq           int64  `json:"-"`
	ConnectionID  string `json:"connection_id"`
	InstanceID    string `json:"instance_id"`
	Server        string `json:"server"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Allowed       bool   `json:"allowed"`
	CallID        string `json:"call_id"`
	RefusalStatus int    `json:"refusal_status"`
}

// connections returns the connections journaled since the rig was made, in
// journal order.
func (r *rig) connections(t *testing.T) []connection {
	t.Helper()
	var out []connection
	last := r.since
	for {
		evs, err := r.store.EventsSince(last, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) == 0 {
			return out
		}
		for _, e := range evs {
			last = e.Seq
			if e.Kind != "mcp_connection" {
				continue
			}
			c := connection{Seq: e.Seq}
			if err := json.Unmarshal(e.Data, &c); err != nil {
				t.Fatal(err)
			}
			out = append(out, c)
		}
	}
}

// journalCall journals a call of the server and returns its id, for a
// connection to be journaled with.
func (h *harness) journalCall(t *testing.T) string {
	t.Helper()
	var id string
	err := h.store.Tx(func(tx *journal.Tx) error {
		run, _, err := tx.CreateRun(json.RawMessage(`{}`))
		if err != nil {
			return err
		}
		turn, err := tx.CreateTurn(run, "review", nil)
		if err != nil {
			return err
		}
		attempt, err := tx.BeginAttempt(turn, "author", "author", 1, nil, "")
		if err != nil {
			return err
		}
		c, err := tx.RecordMCPCall(journal.MCPCallInput{
			AttemptID: attempt, Server: serverName, Tool: "proxy_request", Args: []byte(`{}`),
			RefereeAllowed: true, RefereeReason: "contract", ServerIdentity: "id", PinSHA256: "pin", Revision: "2025-11-25",
		})
		id = c.ID
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// wantStatus fails unless got is the fixture's report of the proxy's answer.
func wantStatus(t *testing.T, what, got, status string) {
	t.Helper()
	if got != "ok status "+status {
		t.Errorf("%s: %q, want the proxy's %s", what, got, status)
	}
}

// proxyJournaled: a proxied connection is journaled with the server, the
// instance and the call in flight, and the record is in the journal while
// the instance is alive, between its start and its end.
func (h *harness) proxyJournaled(t *testing.T) {
	hooks := h.newProxyHooks()
	r, _, cfg := h.proxyRig(t, hooks)
	call := h.journalCall(t)
	req := request(cfg, "t1", "author", filepath.Join(h.root, "workspace-proxy"), "", nil)

	hooks.setCall(call)
	wantStatus(t, "a host the list does not name", r.call(t, proxyCall(req, unlistedHost+":443")), "403")
	wantStatus(t, "a listed host at an address the rule refuses", r.call(t, proxyCall(req, listedHost+":8443")), "403")
	hooks.setCall("")
	r.caller.EndTurn("t1")

	inst := r.instances(t)
	if len(inst) != 2 || inst[0].Event != "mcp_instance_started" || inst[1].Event != "mcp_instance_ended" {
		t.Fatalf("instance records: %+v, want the turn instance's start and end", inst)
	}
	conns := r.connections(t)
	if len(conns) != 2 {
		t.Fatalf("connections journaled: %+v, want 2", conns)
	}
	for i, want := range []struct {
		host string
		port int
	}{{unlistedHost, 443}, {listedHost, 8443}} {
		c := conns[i]
		if c.Server != serverName || c.InstanceID != inst[0].InstanceID || c.CallID != call ||
			c.Host != want.host || c.Port != want.port || c.Allowed || c.RefusalStatus != 403 {
			t.Errorf("connection %d: %+v, want server %q, instance %q, call %q, %s:%d refused with 403",
				i, c, serverName, inst[0].InstanceID, call, want.host, want.port)
		}
		if c.Seq < inst[0].Seq || c.Seq > inst[1].Seq {
			t.Errorf("connection %d journaled at %d, outside its instance's life (%d to %d)", i, c.Seq, inst[0].Seq, inst[1].Seq)
		}
	}
}

// proxyBackground: a server can use the network from a thread of its own
// with no call in flight, its connection is journaled with no call, and none
// is journaled once the instance has ended.
func (h *harness) proxyBackground(t *testing.T) {
	hooks := h.newProxyHooks()
	r, _, cfg := h.proxyRig(t, hooks)
	req := request(cfg, "t1", "author", filepath.Join(h.root, "workspace-background"), "proxy_background",
		map[string]string{"target": listedHost + ":443"})
	if got := r.call(t, req); got != "ok" {
		t.Fatalf("proxy_background: %q", got)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(r.connections(t)) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the background thread's connections were not journaled: %+v", r.connections(t))
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.caller.EndTurn("t1")
	// A request the proxy was answering as the listener closed is journaled
	// or not within a moment; after that nothing is.
	time.Sleep(5 * beatEvery)
	before := r.connections(t)
	time.Sleep(10 * beatEvery)
	after := r.connections(t)
	if len(after) != len(before) {
		t.Errorf("%d connections journaled after the instance ended", len(after)-len(before))
	}
	inst := r.instances(t)
	if len(inst) != 2 {
		t.Fatalf("instance records: %+v", inst)
	}
	for _, c := range after {
		if c.CallID != "" || c.Server != serverName || c.InstanceID != inst[0].InstanceID {
			t.Errorf("background connection %+v, want server %q, instance %q and no call", c, serverName, inst[0].InstanceID)
		}
	}
	if first := after[0]; first.Seq < inst[0].Seq {
		t.Errorf("a connection journaled at %d, before its instance's start at %d", first.Seq, inst[0].Seq)
	}
}

// proxyClosedAtTermination: the listener is closed when the instance's
// termination begins, before any signal reaches the process, and is not
// there after the instance has ended.
func (h *harness) proxyClosedAtTermination(t *testing.T) {
	hooks := h.newProxyHooks()
	r, probe, cfg := h.proxyRig(t, hooks)
	req := request(cfg, "t1", "author", filepath.Join(h.root, "workspace-closed"), "", nil)
	wantStatus(t, "the proxy while the instance lives", r.call(t, proxyCall(req, unlistedHost+":443")), "403")
	probes := probe.processes()
	if len(probes) != 1 || probes[0].proxy == nil {
		t.Fatalf("processes started: %+v, want one with a proxy listener", probes)
	}
	l := *probes[0].proxy
	if !dials(l) {
		t.Fatalf("the proxy listener %s %s does not accept while the instance lives", l.Network, l.Address)
	}
	r.caller.EndTurn("t1")
	probes = probe.processes()
	if !probes[0].terminated {
		t.Fatal("the instance was never signalled")
	}
	if probes[0].listenerOpenAtSignal {
		t.Error("the proxy listener still accepted when the first signal was sent")
	}
	if dials(l) {
		t.Errorf("the proxy listener %s %s accepts after the instance ended", l.Network, l.Address)
	}
}

// dials reports whether a connection to the listener opens.
func dials(l sandbox.Listener) bool {
	c, err := net.DialTimeout(l.Network, l.Address, time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// proxyOwnerLife: the proxy opens no connection while the instance's owner
// is not live. The owner's check is the run's, here the test's: an owner
// that is not live gets the proxy's refusal before the connection is
// journaled or opened, and the same request journaled once it is live.
func (h *harness) proxyOwnerLife(t *testing.T) {
	hooks := h.newProxyHooks()
	r, _, cfg := h.proxyRig(t, hooks)
	req := request(cfg, "t1", "author", filepath.Join(h.root, "workspace-owner"), "", nil)
	target := listedHost + ":443"

	wantStatus(t, "the owner live", r.call(t, proxyCall(req, target)), "403")
	if n := len(r.connections(t)); n != 1 {
		t.Fatalf("%d connections journaled for the first request, want 1", n)
	}
	hooks.setOwnerErr(errors.New("the owner's turn has ended"))
	wantStatus(t, "the owner not live", r.call(t, proxyCall(req, target)), "503")
	if n := len(r.connections(t)); n != 1 {
		t.Errorf("%d connections journaled, want the owner's refusal to journal none", n)
	}
	hooks.setOwnerErr(nil)
	wantStatus(t, "the owner live again", r.call(t, proxyCall(req, target)), "403")
	if n := len(r.connections(t)); n != 2 {
		t.Errorf("%d connections journaled, want 2", n)
	}
}
