package sandbox

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func serverCfg(state, tmp, ws string) ServerConfig {
	return ServerConfig{
		System: SystemLocations{
			Path:          []string{"/usr/bin", "/bin"},
			ReadOnlyPaths: []string{"/usr", "/lib"},
			Devices:       append([]string{}, DeviceNodes...),
		},
		StateDir:     state,
		TempDir:      tmp,
		WorkspaceDir: ws,
		EnvNames:     []string{"API_KEY"},
	}
}

func mustServer(t *testing.T, c ServerConfig) ServerPolicy {
	t.Helper()
	p, err := NewServerPolicy(c)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func serverHash(t *testing.T, c ServerConfig) string {
	t.Helper()
	h, err := mustServer(t, c).Hash()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestServerPolicyLocationsAndCapabilities(t *testing.T) {
	c := serverCfg("/s", "/t", "")
	p := mustServer(t, c)
	if !reflect.DeepEqual(p.ReadWrite, []string{"/s", "/t"}) || len(p.ReadOnly) != 0 {
		t.Errorf("rw %v ro %v", p.ReadWrite, p.ReadOnly)
	}
	if got := p.Capabilities.String(); got != "D,F,N1,P" {
		t.Errorf("caps %s", got)
	}
	c.WorkspaceDir = "/w"
	c.NetworkAllow = []string{"example.com"}
	p = mustServer(t, c)
	if !reflect.DeepEqual(p.ReadOnly, []string{"/w"}) || !reflect.DeepEqual(p.ReadWrite, []string{"/s", "/t"}) {
		t.Errorf("rw %v ro %v", p.ReadWrite, p.ReadOnly)
	}
	if got := p.Capabilities.String(); got != "D,F,N2,P" {
		t.Errorf("caps %s", got)
	}
	if !reflect.DeepEqual(p.System, c.System) {
		t.Errorf("system %v", p.System)
	}
}

func TestServerPolicyEnv(t *testing.T) {
	p := mustServer(t, serverCfg("/s", "/t", ""))
	got := p.Env("/usr/bin:/bin", "", map[string]string{"API_KEY": "k", "OTHER": "x"})
	want := []string{"API_KEY=k", "HOME=/s", "LANG=C.UTF-8", "PATH=/usr/bin:/bin", "TERM=dumb", "TMPDIR=/t"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("env %v, want %v", got, want)
	}
}

func TestServerPolicyEnvNames(t *testing.T) {
	c := serverCfg("/s", "/t", "")
	got := mustServer(t, c).EnvNames
	want := []string{"API_KEY", "HOME", "LANG", "PATH", "TERM", "TMPDIR"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("env names %v, want %v", got, want)
	}
	c.NetworkAllow = []string{"example.com"}
	got = mustServer(t, c).EnvNames
	want = []string{"API_KEY", "HOME", "HTTPS_PROXY", "HTTP_PROXY", "LANG", "PATH", "TERM", "TMPDIR", "http_proxy", "https_proxy"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("env names %v, want %v", got, want)
	}
}

func TestServerPolicyRefusesReservedName(t *testing.T) {
	for _, n := range []string{"HOME", "PATH", "HTTP_PROXY", "BASH_ENV", "TMPDIR"} {
		c := serverCfg("/s", "/t", "")
		c.EnvNames = []string{"OK", n}
		if _, err := NewServerPolicy(c); err == nil || !strings.Contains(err.Error(), n) {
			t.Errorf("%s: err %v", n, err)
		}
	}
}

func TestServerPolicyHash(t *testing.T) {
	base := serverHash(t, serverCfg("/s1", "/t1", "/w1"))
	if h := serverHash(t, serverCfg("/s2", "/t2", "/w2")); h != base {
		t.Errorf("hash differs across instances")
	}
	mods := map[string]func(*ServerConfig){
		"path":      func(c *ServerConfig) { c.System.Path = []string{"/bin"} },
		"read-only": func(c *ServerConfig) { c.System.ReadOnlyPaths = []string{"/usr"} },
		"devices":   func(c *ServerConfig) { c.System.Devices = []string{"/dev/null"} },
		"workspace": func(c *ServerConfig) { c.WorkspaceDir = "" },
		"network":   func(c *ServerConfig) { c.NetworkAllow = []string{"example.com"} },
		"env":       func(c *ServerConfig) { c.EnvNames = []string{"API_KEY", "MORE"} },
	}
	for name, mod := range mods {
		c := serverCfg("/s1", "/t1", "/w1")
		mod(&c)
		if serverHash(t, c) == base {
			t.Errorf("%s does not change the hash", name)
		}
	}
	p := mustServer(t, serverCfg("/s1", "/t1", "/w1"))
	b, _ := p.CanonicalJSON()
	if strings.Contains(string(b), "/s1") || strings.Contains(string(b), "/w1") || strings.Contains(string(b), "/t1") {
		t.Errorf("instance path in %s", b)
	}
	if !strings.Contains(string(b), `"roles":["state","tmp","workspace"]`) {
		t.Errorf("roles missing in %s", b)
	}
}

func TestFakeRecordsServerPipes(t *testing.T) {
	f := NewFake(Caps(F, P, D, N1), FakeScript{})
	if _, err := f.Start(t.Context(), Spec{ServerPipes: true}); err != nil {
		t.Fatal(err)
	}
	if s := f.Starts(); len(s) != 1 || !s[0].ServerPipes {
		t.Errorf("starts %+v", s)
	}
}

func escapeFixture() ServerConfig {
	return ServerConfig{
		System: SystemLocations{
			Path:          []string{"/usr/bin"},
			ReadOnlyPaths: []string{"/usr/a\u2028b", "/usr/c\u2029d", "/usr/e\x01f"},
			Devices:       []string{"/dev/null"},
		},
		StateDir: "/s", TempDir: "/t", WorkspaceDir: "/w",
		NetworkAllow: []string{"example.com"},
		EnvNames:     []string{"API_KEY"},
	}
}

const (
	pinnedConfinedDoc = `{"capabilities":["D","F","N2","P"],"devices":["/dev/null"],"env_names":["API_KEY","HOME","HTTPS_PROXY","HTTP_PROXY","LANG","PATH","TERM","TMPDIR","http_proxy","https_proxy"],"network_allow":["example.com"],"path":["/usr/bin"],"read_only_paths":["/usr/a\u2028b","/usr/c\u2029d","/usr/e\u0001f"],"roles":["state","tmp","workspace"]}`
	pinnedConfinedSum = `95b353290ddd604d8d9566b1db91ed04e5eb9af519ed91f193cc799853257eb4`
	pinnedUnconfDoc   = `{"capabilities":["D"],"devices":["/dev/null"],"env_names":["API_KEY","HOME","HTTPS_PROXY","HTTP_PROXY","LANG","PATH","TERM","TMPDIR","http_proxy","https_proxy"],"network_allow":["example.com"],"path":["/usr/bin"],"read_only_paths":["/usr/a\u2028b","/usr/c\u2029d","/usr/e\u0001f"],"roles":["state","tmp","workspace"]}`
	pinnedUnconfSum   = `6a4997a6ce73074895a9d3c8942045e3b154e7dc36a44233777a7625fc189dfe`
)

// v26 delta, section 10, line 19a.
func TestServerPolicyDocumentPinned(t *testing.T) {
	c := escapeFixture()
	conf, confHash, err := ServerPolicyDocument(c, true)
	if err != nil {
		t.Fatal(err)
	}
	unc, uncHash, err := ServerPolicyDocument(c, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`/usr/a\u2028b`, `/usr/c\u2029d`, `/usr/e\u0001f`} {
		if !strings.Contains(string(conf), want) || !strings.Contains(string(unc), want) {
			t.Errorf("%s missing from a document", want)
		}
	}
	if string(conf) != pinnedConfinedDoc || confHash != pinnedConfinedSum {
		t.Errorf("confined document\n%s\n%s", conf, confHash)
	}
	if string(unc) != pinnedUnconfDoc || uncHash != pinnedUnconfSum {
		t.Errorf("unconfined document\n%s\n%s", unc, uncHash)
	}
	// The two differ in capabilities and in nothing else.
	var a, b map[string]json.RawMessage
	if err := json.Unmarshal(conf, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(unc, &b); err != nil {
		t.Fatal(err)
	}
	if string(b["capabilities"]) != `["D"]` || string(a["capabilities"]) == `["D"]` {
		t.Errorf("capabilities %s / %s", a["capabilities"], b["capabilities"])
	}
	delete(a, "capabilities")
	delete(b, "capabilities")
	if !reflect.DeepEqual(a, b) {
		t.Errorf("documents differ beyond capabilities")
	}
	// The confined hash is what NewServerPolicy has always given.
	if h := serverHash(t, c); h != confHash {
		t.Errorf("NewServerPolicy hash %s", h)
	}
	for name, mod := range map[string]func(*ServerConfig){
		"network": func(c *ServerConfig) { c.NetworkAllow = []string{"other.example"} },
		"env":     func(c *ServerConfig) { c.EnvNames = []string{"OTHER"} },
	} {
		m := escapeFixture()
		mod(&m)
		_, ch, err := ServerPolicyDocument(m, true)
		if err != nil {
			t.Fatalf("%s confined: %v", name, err)
		}
		_, uh, err := ServerPolicyDocument(m, false)
		if err != nil {
			t.Fatalf("%s unconfined: %v", name, err)
		}
		if ch == confHash || uh == uncHash {
			t.Errorf("%s does not change both hashes", name)
		}
	}
}
