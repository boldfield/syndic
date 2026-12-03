package engine_test

// A remote server's login at a turn's call and at apply (v9 delta, section 7,
// "Use and refresh" and "Generations"), against the fake authorization
// server: real logins, real refreshes and the token transport, with the
// server identity computed from the secret store by mcp.PresentServerIdentity.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/mcp/authtest"
	"github.com/boldfield/syndic/internal/secretstore"
)

// loginEnv is one remote server whose authority is a login stored in a real
// secret store.
type loginEnv struct {
	s     *authtest.Server
	store *secretstore.Store

	mu    sync.Mutex
	later time.Duration // added to the token source's clock
}

func newLoginEnv(t *testing.T) *loginEnv {
	t.Helper()
	store, err := secretstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := authtest.New(t, func(c *authtest.Config) { c.AcceptMetadataDocument, c.AcceptRegistration = false, false })
	e := &loginEnv{s: s, store: store}
	e.login(t)
	return e
}

// login completes a login, as `syndic mcp login` does: a new generation.
func (e *loginEnv) login(t *testing.T) {
	t.Helper()
	d, err := auth.NewDiscoverer(auth.Config{URL: e.s.ResourceURL(), AuthOrigins: []string{e.s.URL}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Login(context.Background(), auth.LoginOptions{
		ClientID: authtest.StaticClientID,
		Store:    e.store,
		Announce: func(u string) {
			loc, _, err := e.s.Approve(u)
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
}

func (e *loginEnv) ref(t *testing.T) auth.LoginRef {
	t.Helper()
	ref, found, err := auth.FindLogin(e.store, e.s.ResourceURL())
	if err != nil || !found {
		t.Fatalf("no login found: %v", err)
	}
	return ref
}

// source is the token source of the login in force, as the daemon builds it
// for each listing and call.
func (e *loginEnv) source(t *testing.T) *auth.TokenSource {
	t.Helper()
	d, err := auth.NewDiscoverer(auth.Config{URL: e.s.ResourceURL(), AuthOrigins: []string{e.s.URL}})
	if err != nil {
		t.Fatal(err)
	}
	ts := auth.NewTokenSource(d, e.store, e.ref(t))
	ts.Now = func() time.Time {
		e.mu.Lock()
		defer e.mu.Unlock()
		return time.Now().Add(e.later)
	}
	return ts
}

// expire moves the token source's clock past the access token's expiry.
func (e *loginEnv) expire() {
	e.mu.Lock()
	e.later = 2 * time.Hour
	e.mu.Unlock()
}

// record is the stored login in force and its generation.
func (e *loginEnv) record(t *testing.T) (*auth.Tokens, string) {
	t.Helper()
	ref := e.ref(t)
	raw, gen, err := e.store.Get(auth.LoginKey(ref.Issuer, ref.Resource, ref.ClientID))
	if err != nil {
		t.Fatal(err)
	}
	tok, err := auth.DecodeTokens(raw)
	if err != nil {
		t.Fatal(err)
	}
	return tok, gen
}

// listed sets the listing's identity from the store as it stands.
func (e *loginEnv) listed(t *testing.T) func(engine.MCPListed) engine.MCPListed {
	return func(l engine.MCPListed) engine.MCPListed {
		ref, found, err := auth.FindLogin(e.store, e.s.ResourceURL())
		if err != nil || !found {
			t.Errorf("no login: %v", err)
			return l
		}
		id, err := mcp.PresentServerIdentity(e.store, mcp.PresentInputs{
			Table:       map[string]string{"url": e.s.ResourceURL()},
			LoginKey:    auth.LoginKey(ref.Issuer, ref.Resource, ref.ClientID),
			DecodeLogin: auth.DecodeLogin,
		})
		if err != nil {
			t.Error(err)
		}
		l.Identity = id
		return l
	}
}

// listing is what a listing does with the login before its first request:
// the login is checked and refreshed, and one request goes to the server
// through the token transport.
func (e *loginEnv) listing(t *testing.T) func(context.Context, string) error {
	return func(ctx context.Context, _ string) error {
		rt, err := e.source(t).Ready(ctx, http.DefaultTransport)
		if err != nil {
			return err
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.s.ResourceURL(), nil)
		resp, err := rt.RoundTrip(req)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		return nil
	}
}

// call sends the call once through mcp.Call with the token source's refresh
// hook, over an exchange that carries it through the token transport to the
// server.
func (e *loginEnv) call(t *testing.T) func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
	return func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		ts := e.source(t)
		ex := mcp.Exchange{Send: func(ctx context.Context, params json.RawMessage) (mcp.Response, error) {
			hc := &http.Client{Transport: ts.Transport(http.DefaultTransport)}
			r, _ := http.NewRequestWithContext(ctx, http.MethodPost, e.s.ResourceURL(), strings.NewReader(string(params)))
			resp, err := hc.Do(r)
			if err != nil {
				return mcp.Response{}, err
			}
			_ = resp.Body.Close()
			return mcp.Response{Result: json.RawMessage(`{"content":[{"type":"text","text":"done"}]}`)}, nil
		}}
		return mcp.Call(ctx, ex, req.Tool, req.Args, mcp.CallOptions{Refresh: ts.Refresh})
	}
}

// sends counts the requests that reached the server with a token.
func (e *loginEnv) sends() int {
	n := 0
	for _, r := range e.s.RequestsTo(authtest.ResourcePath) {
		if r.Header.Get("Authorization") != "" && r.Method == http.MethodPost {
			n++
		}
	}
	return n
}

func (e *loginEnv) refreshes() int {
	n := 0
	for _, r := range e.s.RequestsTo(authtest.TokenPath) {
		if r.Form.Get("grant_type") == "refresh_token" {
			n++
		}
	}
	return n
}

// logins counts the authorization requests and code exchanges: what opening
// a login sends.
func (e *loginEnv) logins() int {
	n := e.s.Count(authtest.AuthorizePath)
	for _, r := range e.s.RequestsTo(authtest.TokenPath) {
		if r.Form.Get("grant_type") == "authorization_code" {
			n++
		}
	}
	return n
}

func (e *loginEnv) harness(t *testing.T) mcpCallHarness {
	return mcpCallHarness{listed: e.listed(t), listErr: e.listing(t), reply: e.call(t)}
}

func effectReply(t *testing.T, h *enginetest.Harness, eff journal.Effect) string {
	t.Helper()
	if eff.ReplySHA256 == "" {
		return ""
	}
	body, err := h.Store.Content(eff.ReplySHA256)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// With two accounts and an otherwise identical configuration, an effect
// approved under a login to the first is skipped after a login to the second,
// and after a second login to the first: each completed login is a new
// generation. A token refresh and a refresh-token rotation leave
// server_identity unchanged and the effect is sent, once.
func TestApplyAfterALoginIsSkippedAndAfterARefreshIsSent(t *testing.T) {
	cases := []struct {
		name  string
		after func(t *testing.T, e *loginEnv)
		want  string
		sent  int
	}{
		{"login to a second account", func(t *testing.T, e *loginEnv) { e.login(t) }, journal.EffectSkipped, 0},
		{"second login to the first account", func(t *testing.T, e *loginEnv) { e.login(t); e.login(t) }, journal.EffectSkipped, 0},
		{"refresh and rotation", func(t *testing.T, e *loginEnv) { e.expire() }, journal.EffectDone, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newLoginEnv(t)
			h, _, turn := effectApprovedTurn(t, e.harness(t), `{"q":"a"}`)
			before, gen := e.record(t)
			refreshes := e.refreshes()
			tc.after(t, e)
			if _, err := h.Engine.Apply(turn); err != nil {
				t.Fatal(err)
			}
			eff := effectSet(t, h, turn).Effects[0]
			if eff.State != tc.want || e.sends() != tc.sent {
				t.Fatalf("effect %s, sent %d, want %s, %d", eff.State, e.sends(), tc.want, tc.sent)
			}
			if tc.want == journal.EffectSkipped {
				if eff.SkippedRule != "server_identity_changed" {
					t.Fatalf("rule %q", eff.SkippedRule)
				}
				return
			}
			after, gen2 := e.record(t)
			if e.refreshes() != refreshes+1 {
				t.Fatalf("refreshes %d, want one more than %d", e.refreshes(), refreshes)
			}
			if gen2 != gen || after.RefreshToken == before.RefreshToken || after.AccessToken == before.AccessToken {
				t.Fatalf("generation %s -> %s; refresh token rotated %v", gen, gen2, after.RefreshToken != before.RefreshToken)
			}
		})
	}
}

// A refresh the issuer rejects at apply, found by the apply-time listing,
// makes the effect skipped by the login rule; nothing is sent and no login is
// opened.
func TestApplyWithAFailedRefreshIsSkippedAndOpensNoLogin(t *testing.T) {
	e := newLoginEnv(t)
	h, _, turn := effectApprovedTurn(t, e.harness(t), `{"q":"a"}`)
	logins := e.logins()
	e.expire()
	e.s.Set(func(c *authtest.Config) { c.RejectRefresh = true })
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	eff := effectSet(t, h, turn).Effects[0]
	if eff.State != journal.EffectSkipped || eff.SkippedRule != "login_unusable" {
		t.Fatalf("effect %s rule %q, want skipped login_unusable", eff.State, eff.SkippedRule)
	}
	if e.sends() != 0 || e.logins() != logins {
		t.Fatalf("sent %d, logins %d -> %d", e.sends(), logins, e.logins())
	}
	if tok, _ := e.record(t); !tok.Unusable {
		t.Fatal("the rejected login is not marked unusable")
	}
}

// A refresh rejected between the apply-time listing and the send leaves the
// call not sent: the dispatched effect is failed, naming the login, and
// nothing is sent and no login opened.
func TestApplyWithARefreshRejectedAtTheSendFailsAndSendsNothing(t *testing.T) {
	e := newLoginEnv(t)
	c := e.harness(t)
	send := c.reply
	c.reply = func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		if req.Participant == "apply" {
			e.expire()
			e.s.Set(func(c *authtest.Config) { c.RejectRefresh = true })
		}
		return send(ctx, req)
	}
	h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
	logins := e.logins()
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	eff := effectSet(t, h, turn).Effects[0]
	if eff.State != journal.EffectFailed {
		t.Fatalf("effect %s, want failed", eff.State)
	}
	if got := effectReply(t, h, eff); !strings.Contains(got, "login cannot be used") {
		t.Fatalf("reply %q", got)
	}
	if e.sends() != 0 || e.logins() != logins {
		t.Fatalf("sent %d, logins %d -> %d", e.sends(), logins, e.logins())
	}
}

// A missing-scope reply to the apply-time listing skips the effect; one to
// the call itself fails it, naming the scope. No further scope is requested.
func TestApplyMissingScope(t *testing.T) {
	t.Run("at the listing", func(t *testing.T) {
		e := newLoginEnv(t)
		h, _, turn := effectApprovedTurn(t, e.harness(t), `{"q":"a"}`)
		e.s.Set(func(c *authtest.Config) { c.MissingScope = "docs.write" })
		if _, err := h.Engine.Apply(turn); err != nil {
			t.Fatal(err)
		}
		eff := effectSet(t, h, turn).Effects[0]
		if eff.State != journal.EffectSkipped || eff.SkippedRule != "missing_scope" || e.sends() != 0 {
			t.Fatalf("effect %s rule %q sent %d", eff.State, eff.SkippedRule, e.sends())
		}
	})
	t.Run("at the call", func(t *testing.T) {
		e := newLoginEnv(t)
		c := e.harness(t)
		send := c.reply
		c.reply = func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
			e.s.Set(func(c *authtest.Config) { c.MissingScope = "docs.write" })
			return send(ctx, req)
		}
		h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
		logins, refreshes := e.logins(), e.refreshes()
		if _, err := h.Engine.Apply(turn); err != nil {
			t.Fatal(err)
		}
		eff := effectSet(t, h, turn).Effects[0]
		if eff.State != journal.EffectFailed {
			t.Fatalf("effect %s, want failed", eff.State)
		}
		if got := effectReply(t, h, eff); !strings.Contains(got, `"docs.write"`) {
			t.Fatalf("reply %q does not name the scope", got)
		}
		if e.logins() != logins || e.refreshes() != refreshes {
			t.Fatal("a missing scope requested something")
		}
	})
}

// During a turn, a missing-scope reply is a tool error naming the scope that
// requests nothing further, and a failed refresh is a tool error that sends
// nothing and opens no login.
func TestTurnCallWithALoginFailure(t *testing.T) {
	t.Run("missing scope", func(t *testing.T) {
		e := newLoginEnv(t)
		e.s.Set(func(c *authtest.Config) { c.MissingScope = "docs.read" })
		logins, refreshes := e.logins(), e.refreshes()
		h, _, _, calls := mcpSolo(t, mcpCallHarness{wide: true, listed: e.listed(t), reply: e.call(t)}, `mcp_0_alpha|{"q":"a"}`)
		wantCodes(t, calls, "mcp_missing_scope")
		if got := mcpResultText(t, h, calls[0]); !strings.Contains(got, `"docs.read"`) {
			t.Fatalf("tool error %q does not name the scope", got)
		}
		if e.sends() != 1 || e.logins() != logins || e.refreshes() != refreshes {
			t.Fatalf("sent %d (want 1); logins or refreshes changed", e.sends())
		}
	})
	t.Run("failed refresh", func(t *testing.T) {
		e := newLoginEnv(t)
		e.expire()
		e.s.Set(func(c *authtest.Config) { c.RejectRefresh = true })
		logins := e.logins()
		h, _, _, calls := mcpSolo(t, mcpCallHarness{wide: true, listed: e.listed(t), reply: e.call(t)}, `mcp_0_alpha|{"q":"a"}`)
		wantCodes(t, calls, "mcp_login_unusable")
		if got := mcpResultText(t, h, calls[0]); !strings.Contains(got, "login cannot be used") {
			t.Fatalf("tool error %q", got)
		}
		if e.sends() != 0 || e.logins() != logins {
			t.Fatalf("sent %d, logins %d -> %d", e.sends(), logins, e.logins())
		}
	})
}
