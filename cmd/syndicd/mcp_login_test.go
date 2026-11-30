package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/mcp/authtest"
	"github.com/boldfield/syndic/internal/mcp/client"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/secretstore"
)

// loginServer is a fixture MCP server whose authority is a login with the
// fake authorization server: it serves its protected-resource metadata, and
// passes to the fixture only a request bearing an access token the issuer
// issued for it.
type loginServer struct {
	auth *authtest.Server
	mcp  *mcptest.Server
	srv  *httptest.Server

	mu      sync.Mutex
	issuer  string   // the issuer the metadata names; empty means auth's
	bearers []string // Authorization of every request the fixture received
	others  []string // Authorization of every other request to the origin
	// onBearer, when set, runs before the fixture receives a request.
	onBearer func()
}

func newLoginServer(t *testing.T, mut ...func(*authtest.Config)) *loginServer {
	t.Helper()
	l := &loginServer{
		auth: authtest.New(t, append([]func(*authtest.Config){func(c *authtest.Config) {
			c.AcceptMetadataDocument, c.AcceptRegistration = false, false
		}}, mut...)...),
		mcp: mcptest.New(mcptest.Config{Tools: []json.RawMessage{mcptest.NewTool("echo", "echoes")}}),
	}
	l.srv = httptest.NewServer(http.HandlerFunc(l.serve))
	t.Cleanup(l.srv.Close)
	l.auth.Set(func(c *authtest.Config) { c.Resource = l.url() })
	return l
}

func (l *loginServer) url() string { return l.srv.URL + "/mcp" }

func (l *loginServer) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource") {
		l.mu.Lock()
		iss := l.issuer
		l.others = append(l.others, r.Header.Get("Authorization"))
		l.mu.Unlock()
		if iss == "" {
			iss = l.auth.IssuerURL()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": l.url(), "authorization_servers": []string{iss}})
		return
	}
	h := r.Header.Get("Authorization")
	access, _ := l.auth.Tokens()
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || !slices.Contains(access, tok) {
		l.mu.Lock()
		l.others = append(l.others, h)
		l.mu.Unlock()
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	l.mu.Lock()
	l.bearers = append(l.bearers, h)
	hook := l.onBearer
	l.mu.Unlock()
	if hook != nil {
		hook()
	}
	l.mcp.ServeHTTP(w, r)
}

// login completes a login as `syndic mcp login` does, into a store in dir.
func (l *loginServer) login(t *testing.T, dir string) *secretstore.Store {
	t.Helper()
	store, err := secretstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	d, err := auth.NewDiscoverer(auth.Config{URL: l.url(), AuthOrigins: []string{l.auth.URL}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Login(context.Background(), auth.LoginOptions{
		ClientID: authtest.StaticClientID,
		Store:    store,
		Announce: func(u string) {
			loc, _, err := l.auth.Approve(u)
			if err != nil {
				t.Error(err)
				return
			}
			if resp, err := http.Get(loc); err == nil {
				_ = resp.Body.Close()
			}
		},
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	return store
}

func (l *loginServer) cfg() config.MCPServer {
	return config.MCPServer{Transport: "http", URL: l.url(), Protocol: mcp.CurrentRevision, AuthOrigins: []string{l.auth.URL}}
}

func (l *loginServer) stored(t *testing.T, store *secretstore.Store) *auth.Tokens {
	t.Helper()
	ref, found, err := auth.FindLogin(store, l.url())
	if err != nil || !found {
		t.Fatalf("no login: %v", err)
	}
	raw, _, err := store.Get(auth.LoginKey(ref.Issuer, ref.Resource, ref.ClientID))
	if err != nil {
		t.Fatal(err)
	}
	tok, err := auth.DecodeTokens(raw)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// expire makes the stored access token expired, as time passing would,
// keeping the login's generation.
func (l *loginServer) expire(t *testing.T, store *secretstore.Store) {
	t.Helper()
	ref, _, _ := auth.FindLogin(store, l.url())
	key := auth.LoginKey(ref.Issuer, ref.Resource, ref.ClientID)
	raw, gen, err := store.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	rec["expiry"] = time.Now().Add(-time.Minute).Format(time.RFC3339Nano)
	raw, _ = json.Marshal(rec)
	if ok, err := store.PutIf(key, raw, gen); err != nil || !ok {
		t.Fatalf("expire: %v", err)
	}
}

func (l *loginServer) refreshes() int {
	n := 0
	for _, r := range l.auth.RequestsTo(authtest.TokenPath) {
		if r.Form.Get("grant_type") == "refresh_token" {
			n++
		}
	}
	return n
}

// openedLogins counts what opening a login sends: authorization requests.
func (l *loginServer) openedLogins() int { return l.auth.Count(authtest.AuthorizePath) }

// The daemon's listing of a remote server with a stored login sends the
// login's access token to the server's origin, and to no other: not to the
// issuer, and not in the metadata requests.
func TestDaemonListingUsesTheStoredLogin(t *testing.T) {
	l := newLoginServer(t)
	dir := t.TempDir()
	store := l.login(t, dir)
	opts := newMCPOptions(noSecrets{}, client.NewLoginStore(dir), nil)
	got, err := opts.List(context.Background(), "docs", l.cfg(), mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Listing.Tools) != 1 || got.Listing.Tools[0].Name != "echo" {
		t.Fatalf("listing = %+v", got.Listing)
	}
	want := "Bearer " + l.stored(t, store).AccessToken
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.bearers) == 0 {
		t.Fatal("the server received no request with the token")
	}
	for _, h := range l.bearers {
		if h != want {
			t.Fatalf("server received %q, want the stored token", h)
		}
	}
	for _, h := range l.others {
		if h != "" {
			t.Fatalf("a metadata or unauthorized request carried %q", h)
		}
	}
	for _, r := range l.auth.Requests() {
		if r.Header.Get("Authorization") != "" || strings.Contains(r.Body, strings.TrimPrefix(want, "Bearer ")) {
			t.Fatalf("the access token reached the issuer: %s %s", r.Method, r.Path)
		}
	}
}

// An expired access token is refreshed before the listing's first request,
// and the rotated tokens are in the store when the server receives the new
// access token.
func TestDaemonListingRefreshesAnExpiredToken(t *testing.T) {
	l := newLoginServer(t)
	dir := t.TempDir()
	store := l.login(t, dir)
	l.expire(t, store)
	before := l.stored(t, store)
	var atFirstRequest *auth.Tokens
	first := sync.Once{}
	l.onBearer = func() { first.Do(func() { atFirstRequest = l.stored(t, store) }) }
	opts := newMCPOptions(noSecrets{}, client.NewLoginStore(dir), nil)
	if _, err := opts.List(context.Background(), "docs", l.cfg(), mcp.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if l.refreshes() != 1 {
		t.Fatalf("refreshes = %d, want 1", l.refreshes())
	}
	if atFirstRequest == nil || atFirstRequest.AccessToken == before.AccessToken || atFirstRequest.RefreshToken == before.RefreshToken {
		t.Fatal("the rotated tokens were not stored before the new access token was used")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.bearers {
		if h != "Bearer "+atFirstRequest.AccessToken {
			t.Fatalf("server received %q, not the refreshed token", h)
		}
	}
}

// A refresh the issuer rejects, and a resource whose metadata now names
// another issuer, each fail the listing as an unusable login before any MCP
// request, and open no login.
func TestDaemonListingWithAnUnusableLogin(t *testing.T) {
	cases := map[string]func(l *loginServer){
		"rejected refresh": func(l *loginServer) {
			l.auth.Set(func(c *authtest.Config) { c.RejectRefresh = true })
		},
		"issuer changed": func(l *loginServer) {
			l.mu.Lock()
			l.issuer = l.auth.URL + "/other"
			l.mu.Unlock()
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			l := newLoginServer(t)
			dir := t.TempDir()
			store := l.login(t, dir)
			l.expire(t, store)
			opened := l.openedLogins()
			change(l)
			opts := newMCPOptions(noSecrets{}, client.NewLoginStore(dir), nil)
			_, err := opts.List(context.Background(), "docs", l.cfg(), mcp.ListOptions{})
			if !errors.Is(err, auth.ErrLoginUnusable) {
				t.Fatalf("err = %v, want an unusable login", err)
			}
			if n := len(l.mcp.Requests()); n != 0 {
				t.Fatalf("the server received %d MCP requests", n)
			}
			if l.openedLogins() != opened {
				t.Fatal("a login was opened")
			}
		})
	}
}

// A server with no stored login is listed as before, with no token.
func TestDaemonListingWithoutALoginSendsNoToken(t *testing.T) {
	l := newLoginServer(t)
	other := newLoginServer(t)
	dir := t.TempDir()
	other.login(t, dir)
	opts := newMCPOptions(noSecrets{}, client.NewLoginStore(dir), nil)
	if _, err := opts.List(context.Background(), "docs", l.cfg(), mcp.ListOptions{}); err == nil {
		t.Fatal("an unauthorized listing succeeded")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.others {
		if h != "" {
			t.Fatalf("another server's token was sent: %q", h)
		}
	}
	empty := t.TempDir()
	if logins, err := client.NewLoginStore(empty).Store(); err != nil || logins != nil {
		t.Fatalf("an empty directory gave a store: %v, %v", logins, err)
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Fatalf("looking up a login created %d files", len(entries))
	}
}

// A daemon started before any login exists, even before the store file
// does, uses a login completed afterwards on its next listing.
func TestDaemonListingUsesALoginCompletedAfterStart(t *testing.T) {
	l := newLoginServer(t)
	dir := t.TempDir()
	opts := newMCPOptions(noSecrets{}, client.NewLoginStore(dir), nil)
	if _, err := opts.List(context.Background(), "docs", l.cfg(), mcp.ListOptions{}); err == nil {
		t.Fatal("a listing with no login succeeded")
	}
	store := l.login(t, dir)
	got, err := opts.List(context.Background(), "docs", l.cfg(), mcp.ListOptions{})
	if err != nil {
		t.Fatalf("listing after the login: %v", err)
	}
	if len(got.Listing.Tools) != 1 {
		t.Fatalf("listing = %+v", got.Listing)
	}
	want := "Bearer " + l.stored(t, store).AccessToken
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.bearers) == 0 {
		t.Fatal("the server received no request with the token")
	}
	for _, h := range l.bearers {
		if h != want {
			t.Fatalf("server received %q, want the stored token", h)
		}
	}
}
