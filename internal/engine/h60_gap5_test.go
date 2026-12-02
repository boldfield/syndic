package engine_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
)

// The fake authorization server knows no account: a completed login is an
// independent grant, which to the client is a login of an account of its own.
// With two such accounts and an otherwise identical configuration (one issuer,
// resource and client), the server identity differs between the logins, so an
// effect approved under the first is skipped after a login to the second and
// after a return to the first, and the effect is sent only under the login it
// was approved under.
func TestServerIdentityDistinguishesTwoAccountsOfOneConfiguration(t *testing.T) {
	e := newLoginEnv(t)
	idNow := func() string {
		var l engine.MCPListed
		return e.listed(t)(l).Identity
	}
	firstTok, firstGen := e.record(t)
	firstID := idNow()

	e.login(t)
	secondTok, secondGen := e.record(t)
	secondID := idNow()
	e.login(t)
	backTok, backGen := e.record(t)
	backID := idNow()

	if firstTok.RefreshToken == secondTok.RefreshToken || secondTok.RefreshToken == backTok.RefreshToken || firstTok.RefreshToken == backTok.RefreshToken {
		t.Fatal("two logins share a grant")
	}
	if firstGen == secondGen || secondGen == backGen || firstGen == backGen {
		t.Fatalf("generations %s %s %s are not distinct", firstGen, secondGen, backGen)
	}
	if firstID == secondID || secondID == backID || firstID == backID {
		t.Fatal("two logins of one configuration have one server_identity")
	}

	// An effect approved under the first account is skipped under each later
	// one, and sent under the first.
	for _, name := range []string{"second", "back to the first"} {
		e := newLoginEnv(t)
		h, _, turn := effectApprovedTurn(t, e.harness(t), `{"q":"a"}`)
		e.login(t)
		if name != "second" {
			e.login(t)
		}
		if _, err := h.Engine.Apply(turn); err != nil {
			t.Fatal(err)
		}
		if eff := effectSet(t, h, turn).Effects[0]; eff.State != journal.EffectSkipped || eff.SkippedRule != "server_identity_changed" || e.sends() != 0 {
			t.Fatalf("%s: effect %s rule %q, %d sent", name, eff.State, eff.SkippedRule, e.sends())
		}
	}
	e2 := newLoginEnv(t)
	h, _, turn := effectApprovedTurn(t, e2.harness(t), `{"q":"a"}`)
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	if eff := effectSet(t, h, turn).Effects[0]; eff.State != journal.EffectDone || e2.sends() != 1 {
		t.Fatalf("under the login it was approved under: effect %s, %d sent", eff.State, e2.sends())
	}
}
