package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/authtest"
	"github.com/boldfield/syndic/internal/mcp/remote"
	"github.com/boldfield/syndic/internal/secretstore"
)

type tokenEnv struct {
	s     *authtest.Server
	store *secretstore.Store
	ts    *TokenSource
	ref   LoginRef
	d     *Discoverer
	later time.Duration
}

// newTokenEnv logs in to a fake server and returns a source for the login.
func newTokenEnv(t *testing.T, mut ...func(*authtest.Config)) *tokenEnv {
	t.Helper()
	s := authtest.New(t, mut...)
	r := runLogin(t, s, authtest.ResourcePath, nil, false)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	d, err := NewDiscoverer(Config{URL: s.ResourceURL(), AuthOrigins: []string{s.URL}})
	if err != nil {
		t.Fatal(err)
	}
	ref := LoginRef{Issuer: s.IssuerURL(), Resource: s.ResourceURL(), ClientID: authtest.StaticClientID}
	e := &tokenEnv{s: s, store: r.store, ref: ref, d: d}
	e.ts = NewTokenSource(d, r.store, ref)
	e.ts.Now = func() time.Time { return time.Now().Add(e.later) }
	return e
}

func (e *tokenEnv) refreshes() int {
	n := 0
	for _, r := range e.s.RequestsTo(authtest.TokenPath) {
		if r.Form.Get("grant_type") == "refresh_token" {
			n++
		}
	}
	return n
}

// calls counts the requests that carried a token to the resource; the
// unauthenticated probes of discovery are not calls.
func (e *tokenEnv) calls() int {
	n := 0
	for _, r := range e.s.RequestsTo(authtest.ResourcePath) {
		if r.Header.Get("Authorization") != "" {
			n++
		}
	}
	return n
}

func (e *tokenEnv) record(t *testing.T) (*Tokens, string) {
	t.Helper()
	raw, gen, err := e.store.Get(LoginKey(e.ref.Issuer, e.ref.Resource, e.ref.ClientID))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := DecodeTokens(raw)
	if err != nil {
		t.Fatal(err)
	}
	return rec, gen
}

func (e *tokenEnv) get(t *testing.T) (*http.Response, error) {
	t.Helper()
	tr, err := remote.NewTransport(remote.Config{URL: e.s.ResourceURL(), AuthOrigins: []string{e.s.URL}})
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Transport: e.ts.Transport(tr)}
	return c.Get(e.s.ResourceURL())
}

func TestExpiredTokenRefreshedBeforeTheCall(t *testing.T) {
	e := newTokenEnv(t)
	before, gen := e.record(t)
	e.later = 2 * time.Hour
	resp, err := e.get(t)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if n := e.refreshes(); n != 1 {
		t.Fatalf("refreshes = %d", n)
	}
	after, gen2 := e.record(t)
	if after.AccessToken == before.AccessToken || gen2 != gen {
		t.Fatalf("access token not replaced or generation changed")
	}
	// The call used the new token, and the refresh came first.
	reqs := e.s.RequestsTo(authtest.ResourcePath)
	last := reqs[len(reqs)-1]
	if last.Header.Get("Authorization") != "Bearer "+after.AccessToken {
		t.Fatal("call did not carry the refreshed token")
	}
}

func TestOneRefreshForConcurrentCalls(t *testing.T) {
	e := newTokenEnv(t)
	e.later = 2 * time.Hour
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.ts.Header(context.Background())
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := e.refreshes(); n != 1 {
		t.Fatalf("refreshes = %d, want 1", n)
	}
}

func TestRotatedRefreshTokenStoredBeforeUse(t *testing.T) {
	e := newTokenEnv(t)
	before, gen := e.record(t)
	e.later = 2 * time.Hour
	h, err := e.ts.Header(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	after, gen2 := e.record(t)
	if after.RefreshToken == before.RefreshToken || after.RefreshToken == "" {
		t.Fatal("refresh token was not rotated into the store")
	}
	if h != "Bearer "+after.AccessToken {
		t.Fatal("returned header is not the stored access token")
	}
	if gen2 != gen {
		t.Fatal("rotation changed the generation")
	}
}

func TestTokensGoOnlyWhereTheyBelong(t *testing.T) {
	e := newTokenEnv(t)
	e.later = 2 * time.Hour
	resp, err := e.get(t)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	for _, r := range e.s.Requests() {
		if r.Path != authtest.ResourcePath && r.Header.Get("Authorization") != "" {
			t.Errorf("Authorization sent to %s", r.Path)
		}
		if r.Path != authtest.TokenPath && (r.Form.Get("refresh_token") != "" || r.Form.Get("client_secret") != "") {
			t.Errorf("refresh token or secret sent to %s", r.Path)
		}
	}
	// A request to another origin, with a caller-set header, carries none.
	other := authtest.New(t)
	tr, _ := remote.NewTransport(remote.Config{URL: e.s.ResourceURL(), AuthOrigins: []string{other.URL}})
	req, _ := http.NewRequest(http.MethodGet, other.URL+authtest.ResourcePath, nil)
	req.Header.Set("Authorization", "Bearer caller")
	if r, err := e.ts.Transport(tr).RoundTrip(req); err == nil {
		_ = r.Body.Close()
	}
	for _, r := range other.Requests() {
		if r.Header.Get("Authorization") != "" {
			t.Error("Authorization reached another origin")
		}
	}
}

func TestIssuerChangeStopsUseOfStoredTokens(t *testing.T) {
	e := newTokenEnv(t)
	e.later = 2 * time.Hour
	e.s.Set(func(c *authtest.Config) { c.PRMIssuer = e.s.URL + "/other-issuer" })
	_, err := e.ts.Header(context.Background())
	if !errors.Is(err, ErrLoginUnusable) {
		t.Fatalf("err = %v", err)
	}
	if n := e.refreshes(); n != 0 {
		t.Fatalf("refreshes = %d", n)
	}
	if n := e.calls(); n != 0 {
		t.Fatalf("resource calls = %d", n)
	}
}

func TestMissingScopeIsAToolErrorNamingIt(t *testing.T) {
	e := newTokenEnv(t)
	e.s.Set(func(c *authtest.Config) { c.MissingScope = "files:write" })
	tokenReqs := len(e.s.RequestsTo(authtest.TokenPath))
	authReqs := len(e.s.RequestsTo(authtest.AuthorizePath))
	_, err := e.get(t)
	var ms *MissingScopeError
	if !errors.As(err, &ms) || ms.Scope != "files:write" {
		t.Fatalf("err = %v", err)
	}
	if len(e.s.RequestsTo(authtest.TokenPath)) != tokenReqs || len(e.s.RequestsTo(authtest.AuthorizePath)) != authReqs {
		t.Fatal("a scope was requested")
	}
	if n := e.calls(); n != 1 {
		t.Fatalf("call sent %d times", n)
	}
}

func TestRejectedRefreshMarksTheLoginUnusable(t *testing.T) {
	e := newTokenEnv(t, func(c *authtest.Config) { c.RejectRefresh = true })
	e.later = 2 * time.Hour
	authReqs := len(e.s.RequestsTo(authtest.AuthorizePath))
	_, gen := e.record(t)
	_, err := e.ts.Header(context.Background())
	if !errors.Is(err, ErrLoginUnusable) {
		t.Fatalf("err = %v", err)
	}
	if rec, g := e.record(t); !rec.Unusable || g != gen {
		t.Fatal("login not marked unusable under the same generation")
	}
	n := e.refreshes()
	if _, err := e.ts.Header(context.Background()); !errors.Is(err, ErrLoginUnusable) {
		t.Fatalf("second err = %v", err)
	}
	if e.refreshes() != n {
		t.Fatal("an unusable login was refreshed again")
	}
	if len(e.s.RequestsTo(authtest.AuthorizePath)) != authReqs {
		t.Fatal("a login was opened")
	}
	if n := e.calls(); n != 0 {
		t.Fatalf("a call was sent: %d", n)
	}
}

func TestNoLoginIsUnusable(t *testing.T) {
	e := newTokenEnv(t)
	other, err := secretstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewTokenSource(e.d, other, e.ref).Header(context.Background()); !errors.Is(err, ErrLoginUnusable) {
		t.Fatalf("err = %v", err)
	}
}

func TestGenerationAcrossRefreshAndLogin(t *testing.T) {
	e := newTokenEnv(t)
	in := mcp.PresentInputs{
		Table:       map[string]string{"url": e.s.ResourceURL()},
		LoginKey:    LoginKey(e.ref.Issuer, e.ref.Resource, e.ref.ClientID),
		DecodeLogin: DecodeLogin,
	}
	id := func() string {
		t.Helper()
		v, err := mcp.PresentServerIdentity(e.store, in)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	approved := id()

	// A refresh and a rotation leave server_identity unchanged.
	e.later = 2 * time.Hour
	if _, err := e.ts.Header(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.refreshes() != 1 || id() != approved {
		t.Fatal("refresh changed server_identity")
	}

	// A second login, to a second account or to the first again, does.
	for i := range 2 {
		if r := runLoginWith(t, e.s, authtest.ResourcePath, e.store, nil, false); r.err != nil {
			t.Fatal(r.err)
		}
		now := id()
		if now == approved {
			t.Fatalf("login %d left server_identity unchanged", i+2)
		}
		approved = now
	}
}

type hookTransport struct {
	next  http.RoundTripper
	after func(*http.Request)
	fired int
}

func (h *hookTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := h.next.RoundTrip(r)
	if err == nil && strings.HasSuffix(r.URL.Path, authtest.TokenPath) && h.after != nil {
		h.fired++
		h.after(r)
	}
	return resp, err
}

// A login completed between the refresh request and the write of its result
// is a new assignment of authority; the refresh is not stored over it.
func TestRefreshDoesNotOverwriteALoginCompletedMeanwhile(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(fmt.Sprintf("reject=%v", reject), func(t *testing.T) {
			e := newTokenEnv(t, func(c *authtest.Config) { c.RejectRefresh = reject })
			e.later = 2 * time.Hour
			key := LoginKey(e.ref.Issuer, e.ref.Resource, e.ref.ClientID)
			fresh := &Tokens{Issuer: e.ref.Issuer, Resource: e.ref.Resource, ClientID: e.ref.ClientID, AccessToken: "new-login-access"}
			raw, err := json.Marshal(fresh)
			if err != nil {
				t.Fatal(err)
			}
			var newGen string
			h := &hookTransport{next: e.d.client.Transport, after: func(*http.Request) {
				if newGen, err = e.store.Put(key, raw, true); err != nil {
					t.Error(err)
				}
			}}
			e.d.client.Transport = h
			_, err = e.ts.Header(context.Background())
			if h.fired == 0 {
				t.Fatal("the hook did not run")
			}
			if !errors.Is(err, ErrLoginUnusable) {
				t.Fatalf("err = %v", err)
			}
			rec, g := e.record(t)
			if g != newGen || rec.AccessToken != "new-login-access" || rec.Unusable {
				t.Fatalf("the new login was overwritten: %+v gen %q want %q", rec, g, newGen)
			}
		})
	}
}

func TestPutIfWritesOnlyOverTheExpectedGeneration(t *testing.T) {
	e := newTokenEnv(t)
	key := LoginKey(e.ref.Issuer, e.ref.Resource, e.ref.ClientID)
	_, gen := e.record(t)
	if ok, err := e.store.PutIf(key, []byte(`{}`), gen+"x"); err != nil || ok {
		t.Fatalf("PutIf on another generation = %v, %v", ok, err)
	}
	if ok, err := e.store.PutIf(key, []byte(`{}`), gen); err != nil || !ok {
		t.Fatalf("PutIf on the generation = %v, %v", ok, err)
	}
	if _, g := e.record(t); g != gen {
		t.Fatal("PutIf changed the generation")
	}
}

// Of several logins stored for one resource, the latest completed is found,
// even when it is unusable; another resource's login is never found.
func TestFindLoginPicksTheLatestForTheResource(t *testing.T) {
	store, err := secretstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(issuer, resource string, at time.Time, unusable bool) {
		b, _ := json.Marshal(Tokens{Issuer: issuer, Resource: resource, ClientID: "c", AccessToken: "a", LoggedIn: at, Unusable: unusable})
		if _, err := store.Put(LoginKey(issuer, resource, "c"), b, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, found, err := FindLogin(store, "https://docs.test/mcp"); err != nil || found {
		t.Fatalf("empty store: found %v, %v", found, err)
	}
	now := time.Now()
	put("https://old.test", "https://docs.test/mcp", now.Add(-time.Hour), false)
	put("https://new.test", "https://docs.test/mcp", now, true)
	put("https://newest.test", "https://other.test/mcp", now.Add(time.Hour), false)
	ref, found, err := FindLogin(store, "https://docs.test/mcp")
	if err != nil || !found {
		t.Fatalf("found %v, %v", found, err)
	}
	if ref != (LoginRef{Issuer: "https://new.test", Resource: "https://docs.test/mcp", ClientID: "c"}) {
		t.Fatalf("ref = %+v", ref)
	}
}
