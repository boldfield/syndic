package config

import (
	"os"
	"strings"
	"testing"
)

func TestDerivedIdentity(t *testing.T) {
	cred := func(n string) *SecretRef { return &SecretRef{Source: "env", Name: n} }
	for _, tc := range []struct {
		name string
		ep   EndpointProfile
		want string
	}{
		{"upper-case host", EndpointProfile{BaseURL: "https://API.Example.COM/v1", Auth: cred("KEY")}, "origin:https://api.example.com|cred:KEY"},
		{"explicit https default port", EndpointProfile{BaseURL: "https://api.example.com:443/v1", Auth: cred("KEY")}, "origin:https://api.example.com|cred:KEY"},
		{"explicit http default port", EndpointProfile{BaseURL: "http://api.example.com:80", Auth: cred("KEY")}, "origin:http://api.example.com|cred:KEY"},
		{"non-default port", EndpointProfile{BaseURL: "https://api.example.com:8443", Auth: cred("KEY")}, "origin:https://api.example.com:8443|cred:KEY"},
		{"no credential", EndpointProfile{BaseURL: "http://localhost:11434"}, "origin:http://localhost:11434|cred:"},
	} {
		if got := DerivedIdentity(tc.ep); got != tc.want {
			t.Errorf("%s: DerivedIdentity = %q, want %q", tc.name, got, tc.want)
		}
	}
	a := DerivedIdentity(EndpointProfile{BaseURL: "https://x.test", Auth: cred("A")})
	b := DerivedIdentity(EndpointProfile{BaseURL: "https://x.test", Auth: cred("B")})
	if a == b {
		t.Error("different credential names gave one identity")
	}
}

func TestIdentityNeverHoldsSecretValue(t *testing.T) {
	t.Setenv("SCOPE_TEST_KEY", "sk-distinctive-secret-value-123")
	ep := EndpointProfile{BaseURL: "https://x.test", Auth: &SecretRef{Source: "env", Name: "SCOPE_TEST_KEY"}}
	for _, id := range []string{DerivedIdentity(ep), ScopeKey(ep)} {
		if strings.Contains(id, "distinctive-secret") {
			t.Errorf("identity %q holds a secret value", id)
		}
	}
}

func TestScopeKey(t *testing.T) {
	name := "org"
	ep := EndpointProfile{BaseURL: "https://x.test", RateLimitScope: &name}
	if got := ScopeKey(ep); got != "name:org" {
		t.Errorf("ScopeKey = %q", got)
	}
	ep.RateLimitScope = nil
	if got := ScopeKey(ep); got != DerivedIdentity(ep) {
		t.Errorf("ScopeKey = %q, want derived identity", got)
	}
}

func scopeRoster(t *testing.T, endpoints string) error {
	t.Helper()
	text := strings.Replace(retryRosterTOML(""), "[[endpoints]]\nname = \"ep1\"\n", endpoints+"[[endpoints]]\nname = \"ep1\"\n", 1)
	path := t.TempDir() + "/roster.toml"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path)
	if err != nil {
		return err
	}
	return r.Validate()
}

func TestScopeValidation(t *testing.T) {
	ep := func(name, extra string) string {
		url := "https://x.test"
		if strings.Contains(extra, "other") {
			url = "https://y.test"
		}
		return "[[endpoints]]\nname = \"" + name + "\"\nbase_url = \"" + url + "\"\ndialect = \"chat_completions_v1\"\ndeclared_location = \"cloud\"\ndeclared_execution = \"remote\"\ndeclared_billing = \"metered\"\nnetwork_dependency = \"other\"\n" + extra + "\n"
	}
	for _, tc := range []struct {
		name, eps string
		wantErr   string
	}{
		{"derived share, disagree", ep("a", "rate_limit_per_model = true") + ep("b", ""), "rate_limit_per_model"},
		{"named share, disagree", ep("a", "rate_limit_scope = \"s\"\nrate_limit_per_model = true") + ep("b", "# other\nrate_limit_scope = \"s\""), "rate_limit_per_model"},
		{"named share, agree", ep("a", "rate_limit_scope = \"s\"\nrate_limit_per_model = true") + ep("b", "rate_limit_scope = \"s\"\nrate_limit_per_model = true"), ""},
		{"different scopes may differ", ep("a", "rate_limit_per_model = true") + ep("b", "rate_limit_scope = \"s\""), ""},
		{"empty scope", ep("a", "rate_limit_scope = \"\""), "rate_limit_scope"},
		{"bad bad_gateway", ep("a", "bad_gateway = \"maybe\""), "bad_gateway"},
		{"server_fault", ep("a", "bad_gateway = \"server_fault\""), ""},
		{"uncertain", ep("a", "bad_gateway = \"uncertain\""), ""},
	} {
		err := scopeRoster(t, tc.eps)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: error %v, want one naming %q", tc.name, err, tc.wantErr)
		}
	}
}
