package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/secretstore"
)

// loginIdentityEnv gives the listing a server_identity computed from a real
// secret store holding a login, as the daemon computes it: a login changes the
// generation, a refresh keeps it.
type loginIdentityEnv struct {
	store *secretstore.Store
	key   []string
}

func newLoginIdentityEnv(t *testing.T) *loginIdentityEnv {
	t.Helper()
	store, err := secretstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &loginIdentityEnv{store: store, key: auth.LoginKey("https://issuer.test", "https://docs.test/mcp", "client")}
}

func (e *loginIdentityEnv) record(access string, unusable bool) []byte {
	b, _ := json.Marshal(auth.Tokens{
		Issuer: "https://issuer.test", Resource: "https://docs.test/mcp", ClientID: "client",
		AccessToken: access, RefreshToken: "r-" + access, Unusable: unusable,
	})
	return b
}

// login is a completed login: a new generation.
func (e *loginIdentityEnv) login(t *testing.T, access string) {
	t.Helper()
	if _, err := e.store.Put(e.key, e.record(access, false), true); err != nil {
		t.Fatal(err)
	}
}

// refresh stores new tokens under the login's generation.
func (e *loginIdentityEnv) refresh(t *testing.T, access string, unusable bool) {
	t.Helper()
	if _, err := e.store.Put(e.key, e.record(access, unusable), false); err != nil {
		t.Fatal(err)
	}
}

func (e *loginIdentityEnv) identity() (string, error) {
	return mcp.PresentServerIdentity(e.store, mcp.PresentInputs{
		Table:       map[string]string{"url": "https://docs.test/mcp"},
		LoginKey:    e.key,
		DecodeLogin: auth.DecodeLogin,
	})
}

func (e *loginIdentityEnv) listed(t *testing.T) func(engine.MCPListed) engine.MCPListed {
	return func(l engine.MCPListed) engine.MCPListed {
		id, err := e.identity()
		if err != nil {
			t.Error(err)
		}
		l.Identity = id
		return l
	}
}

func TestApplyAfterALoginIsSkippedAndAfterARefreshIsSent(t *testing.T) {
	cases := []struct {
		name  string
		after func(t *testing.T, e *loginIdentityEnv)
		want  string
		sent  int
	}{
		{"login to a second account", func(t *testing.T, e *loginIdentityEnv) { e.login(t, "second-account") }, journal.EffectSkipped, 0},
		{"second login to the first account", func(t *testing.T, e *loginIdentityEnv) { e.login(t, "first-account") }, journal.EffectSkipped, 0},
		{"refresh and rotation", func(t *testing.T, e *loginIdentityEnv) { e.refresh(t, "rotated", false) }, journal.EffectDone, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newLoginIdentityEnv(t)
			e.login(t, "first-account")
			c := mcpCallHarness{listed: e.listed(t)}
			h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
			tc.after(t, e)
			if _, err := h.Engine.Apply(turn); err != nil {
				t.Fatal(err)
			}
			set := effectSet(t, h, turn)
			if got := set.Effects[0].State; got != tc.want || seam.sent() != tc.sent {
				t.Fatalf("effect %s, sent %d, want %s, %d", got, seam.sent(), tc.want, tc.sent)
			}
			if tc.want == journal.EffectSkipped && set.Effects[0].SkippedRule != "server_identity_changed" {
				t.Fatalf("rule %q", set.Effects[0].SkippedRule)
			}
		})
	}
}

func TestApplyWithAnUnusableLoginFailsTheEffectAndSendsNothing(t *testing.T) {
	e := newLoginIdentityEnv(t)
	e.login(t, "first-account")
	unusable := fmt.Errorf("mcp: token refresh: %w", auth.ErrLoginUnusable)
	c := mcpCallHarness{
		listed: e.listed(t),
		reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
			return mcp.CallReply{Kind: mcp.CallNotSent, Err: unusable}
		},
	}
	h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	if set.Effects[0].State != journal.EffectFailed {
		t.Fatalf("effect %s, want failed", set.Effects[0].State)
	}
}

func TestApplyMissingScopeFailsTheEffectNamingIt(t *testing.T) {
	c := mcpCallHarness{reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
		return mcp.CallReply{Kind: mcp.CallTransport, Sent: true, Err: &auth.MissingScopeError{Scope: "docs.write"}}
	}}
	h, _, turn := effectApprovedTurn(t, c, `{"q":"a"}`)
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	set := effectSet(t, h, turn)
	if set.Effects[0].State != journal.EffectFailed {
		t.Fatalf("effect %s, want failed", set.Effects[0].State)
	}
}
