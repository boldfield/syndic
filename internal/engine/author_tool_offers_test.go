package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

type offerSearchProvider struct{}

func (offerSearchProvider) Name() string { return "fakesearch" }
func (offerSearchProvider) Request(context.Context, string, string, string) (*http.Request, error) {
	return nil, errors.New("not used")
}

// offerFixture is an engine and an open turn whose author's offers can be
// read, with every offer rule satisfied until a test breaks one.
type offerFixture struct {
	e *Engine
	t *openTurn
}

func newOfferFixture(groups ...string) *offerFixture {
	bpt := 4.0
	ctx := 1000
	tpb := 1.0
	roster := &config.Roster{
		Participants: []config.Participant{{ID: "author", Endpoint: "ep"}},
		Endpoints:    []config.EndpointProfile{{Name: "ep", TokensPerByteMax: &tpb}},
		Tools: &config.ToolsConfig{Web: &config.WebConfig{
			Search: &config.SearchConfig{Provider: "fakesearch", Host: "search.example.com"},
		}},
		MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{
			"local":  {Transport: config.MCPTransportStdio, Tools: map[string]string{"a": config.MCPClassRead, "b": config.MCPClassRead}},
			"remote": {Transport: config.MCPTransportHTTP, Tools: map[string]string{"c": config.MCPClassRead, "d": config.MCPClassRead}},
		}},
	}
	e := &Engine{
		roster: roster,
		built: manifest.Built{
			Participants: map[string]manifest.Participant{"author": {ToolCalls: transport.TriYes}},
			Referees: map[string]manifest.Referee{"ep": {
				RunEndpoint: "ep", Model: "ref",
				Participant: manifest.Participant{Usable: true, ContextBound: &ctx, BytesPerToken: &bpt, ToolCalls: transport.TriYes},
			}},
		},
		adapters:        map[string]transport.Adapter{manifest.RefereeLabel("ep", "ref"): fake.New(nil, fake.Options{})},
		searchProviders: map[string]tools.SearchProvider{"fakesearch": offerSearchProvider{}},
		execState:       &execState{},
	}
	t := &openTurn{author: "author", workspace: "/ws"}
	t.eff.Preset = config.Preset{Author: "author", Tools: groups}
	return &offerFixture{e: e, t: t}
}

// mcpTurn gives the fixture's turn the offers of every granted MCP tool, with
// the provider names the author would be shown, then lets drop remove some.
func (f *offerFixture) mcpTurn(off ...wire.MCPOff) {
	mt := &mcpTurn{offered: map[mcp.Tool]mcpOffered{}, names: map[string]*mcp.Mapping{}, namesUnrecorded: map[string]bool{}, off: off}
	var list []mcp.Tool
	for _, r := range mcpGrantsOf(f.e.roster, [][]string{f.t.eff.Preset.Tools}) {
		if slices.ContainsFunc(off, func(o wire.MCPOff) bool { return o.Server == r.Server && o.Tool == r.Tool }) {
			continue
		}
		tl := mcp.Tool{Server: r.Server, Tool: r.Tool}
		mt.offered[tl] = mcpOffered{server: r.Server, tool: r.Tool, class: r.Class, bytes: []byte(`{"name":"` + r.Tool + `","inputSchema":{"type":"object"}}`)}
		list = append(list, tl)
	}
	if len(list) > 0 {
		m, err := mcp.BuildMapping(list)
		if err != nil {
			panic(err)
		}
		mt.names["author"] = m
	}
	f.t.mcp = mt
}

// offers runs the account and checks it against the authority for what a
// request with calls remaining carries, roleToolDefs and its MCP offer.
func (f *offerFixture) offers(t *testing.T) authorToolOffers {
	t.Helper()
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	got, err := f.e.authorToolOffers(f.t)
	if err != nil {
		t.Fatalf("authorToolOffers: %v", err)
	}
	defs, limited, err := f.e.roleToolDefs(f.t, f.t.eff.Preset.Tools, "author", 1, true)
	if err != nil || limited {
		t.Fatalf("roleToolDefs = limited %v, %v", limited, err)
	}
	var advertised []string
	for _, d := range defs {
		name := d.Function.Name
		if name == tools.NameUnstageEffect {
			continue
		}
		if f.t.mcp != nil {
			if m := f.t.mcp.names["author"]; m != nil {
				for _, en := range m.Entries {
					if en.Name == name {
						name = en.Server + "/" + en.Tool
					}
				}
			}
		}
		advertised = append(advertised, name)
	}
	want := slices.Clone(got.Offered)
	slices.Sort(want)
	slices.Sort(advertised)
	if !slices.Equal(want, advertised) {
		t.Fatalf("account offers %v, roleToolDefs advertises %v", want, advertised)
	}
	return got
}

func withheldMap(o authorToolOffers) map[string]string {
	m := map[string]string{}
	for _, w := range o.Withheld {
		m[w.Tool] = w.Reason
	}
	return m
}

func checkWithheld(t *testing.T, got authorToolOffers, want map[string]string) {
	t.Helper()
	if m := withheldMap(got); !mapsEqual(m, want) {
		t.Fatalf("withheld = %v, want %v", m, want)
	}
	if len(got.Granted) != len(got.Offered)+len(got.Withheld) {
		t.Fatalf("granted %v is not partitioned by offered %v and withheld %v", got.Granted, got.Offered, got.Withheld)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestAuthorToolOffersEverythingOffered(t *testing.T) {
	f := newOfferFixture("web", "read")
	got := f.offers(t)
	want := []string{"read_file", "list_dir", "search_files", "web_fetch", "web_search"}
	if !slices.Equal(got.Granted, want) || !slices.Equal(got.Offered, want) || len(got.Withheld) != 0 {
		t.Fatalf("offers = %+v, want all of %v offered", got, want)
	}
}

func TestAuthorToolOffersRefereeReasons(t *testing.T) {
	cases := map[string]func(f *offerFixture){
		"referee_unprobed:no_record": func(f *offerFixture) {
			r := f.e.built.Referees["ep"]
			r.Usable = false
			f.e.built.Referees["ep"] = r
		},
		"referee_budget_unknown": func(f *offerFixture) {
			r := f.e.built.Referees["ep"]
			r.ContextBound = nil
			f.e.built.Referees["ep"] = r
		},
		"referee_no_adapter": func(f *offerFixture) { f.e.adapters = nil },
	}
	for reason, mutate := range cases {
		t.Run(reason, func(t *testing.T) {
			f := newOfferFixture("web")
			mutate(f)
			code := reasonCode(reason)
			checkWithheld(t, f.offers(t), map[string]string{"web_fetch": code, "web_search": code})
		})
	}
}

func TestAuthorToolOffersWebWithoutProviderOrWithBothFailing(t *testing.T) {
	f := newOfferFixture("web")
	f.e.roster.Tools.Web.Search = nil
	got := f.offers(t)
	checkWithheld(t, got, map[string]string{"web_search": "no_search_provider"})
	if !slices.Equal(got.Offered, []string{"web_fetch"}) {
		t.Fatalf("offered = %v, want web_fetch", got.Offered)
	}

	f = newOfferFixture("web")
	f.e.roster.Tools.Web.Search = nil
	f.e.adapters = nil
	checkWithheld(t, f.offers(t), map[string]string{"web_fetch": "referee_no_adapter", "web_search": "referee_no_adapter"})

	for reason, mutate := range map[string]func(r *manifest.Referee){
		"referee_unprobed":       func(r *manifest.Referee) { r.Usable = false },
		"referee_budget_unknown": func(r *manifest.Referee) { r.ContextBound = nil },
	} {
		f = newOfferFixture("web")
		f.e.roster.Tools.Web.Search = nil
		r := f.e.built.Referees["ep"]
		mutate(&r)
		f.e.built.Referees["ep"] = r
		checkWithheld(t, f.offers(t), map[string]string{"web_fetch": reason, "web_search": reason})
	}
}

func TestAuthorToolOffersSearchReasons(t *testing.T) {
	f := newOfferFixture("web")
	f.e.searchProviders = nil
	checkWithheld(t, f.offers(t), map[string]string{"web_search": "search_provider_unsupported"})

	f = newOfferFixture("web")
	f.e.roster.Tools.Web.AllowedHosts = []string{"elsewhere.example.org"}
	checkWithheld(t, f.offers(t), map[string]string{"web_search": "search_host_refused"})
}

func TestAuthorToolOffersNoWorkspace(t *testing.T) {
	f := newOfferFixture("read", "write", "exec")
	f.t.workspace = ""
	f.e.execState = &execState{off: execOffNoBackend}
	checkWithheld(t, f.offers(t), map[string]string{
		"read_file": "no_workspace", "list_dir": "no_workspace", "search_files": "no_workspace",
		"write_file": "no_workspace", "edit_file": "no_workspace", "unstage": "no_workspace",
		"bash": "no_workspace",
	})
}

func TestAuthorToolOffersBashReasons(t *testing.T) {
	bash := func(t *testing.T, f *offerFixture, want string) {
		t.Helper()
		got := f.offers(t)
		if want == "" {
			if !slices.Equal(got.Offered, []string{"bash"}) {
				t.Fatalf("offered = %v, want bash", got.Offered)
			}
			return
		}
		checkWithheld(t, got, map[string]string{"bash": want})
	}
	t.Run("offered", func(t *testing.T) { bash(t, newOfferFixture("exec"), "") })
	t.Run("gate closed", func(t *testing.T) {
		f := newOfferFixture("exec")
		f.e.execGate.Close("mcp server local: containment not confirmed empty")
		bash(t, f, "containment_unverified")
	})
	for _, off := range []string{execOffNoBackend, execOffNoShell, execOffUnsupported + ":bwrap:missing N2", execOffSelfTest + ":fs"} {
		t.Run("run "+off, func(t *testing.T) {
			f := newOfferFixture("exec")
			f.e.execState = &execState{off: off}
			bash(t, f, reasonCode(off))
		})
	}
	t.Run("referee unprobed", func(t *testing.T) {
		f := newOfferFixture("exec")
		r := f.e.built.Referees["ep"]
		r.Usable = false
		f.e.built.Referees["ep"] = r
		bash(t, f, "referee_unprobed")
	})
	t.Run("referee budget unknown", func(t *testing.T) {
		f := newOfferFixture("exec")
		r := f.e.built.Referees["ep"]
		r.ContextBound = nil
		f.e.built.Referees["ep"] = r
		bash(t, f, "referee_budget_unknown")
	})
	t.Run("referee no adapter", func(t *testing.T) {
		f := newOfferFixture("exec")
		f.e.adapters = nil
		bash(t, f, "referee_no_adapter")
	})
	t.Run("referee without tool calls", func(t *testing.T) {
		f := newOfferFixture("exec")
		r := f.e.built.Referees["ep"]
		r.ToolCalls = transport.TriNo
		f.e.built.Referees["ep"] = r
		bash(t, f, "referee_no_tool_calls")
	})
	t.Run("turn self-test", func(t *testing.T) {
		f := newOfferFixture("exec")
		tt := &execTurn{done: make(chan struct{}), reason: execOffSelfTest + ":net"}
		close(tt.done)
		f.t.execTurn = tt
		bash(t, f, "self_test_failed")
	})
	t.Run("two at once give the earlier", func(t *testing.T) {
		f := newOfferFixture("exec")
		f.e.execState = &execState{off: execOffNoShell}
		r := f.e.built.Referees["ep"]
		r.ToolCalls = transport.TriNo
		f.e.built.Referees["ep"] = r
		bash(t, f, "no_shell")

		f = newOfferFixture("exec")
		f.e.execGate.Close("closed")
		f.e.execState = &execState{off: execOffNoShell}
		bash(t, f, "containment_unverified")

		f = newOfferFixture("exec")
		r = f.e.built.Referees["ep"]
		r.Usable = false
		r.ToolCalls = transport.TriNo
		f.e.built.Referees["ep"] = r
		bash(t, f, "referee_unprobed")
	})
	t.Run("not granted", func(t *testing.T) {
		f := newOfferFixture("exec")
		f.e.execState = &execState{off: execOffNotConfigured}
		bash(t, f, "not_granted")
	})
}

func TestAuthorToolOffersMCPGrantsResolveEachToolOnce(t *testing.T) {
	f := newOfferFixture("mcp:remote/c")
	f.mcpTurn()
	got := f.offers(t)
	if !slices.Equal(got.Granted, []string{"remote/c"}) || !slices.Equal(got.Offered, []string{"remote/c"}) {
		t.Fatalf("offers = %+v, want only remote/c", got)
	}

	f = newOfferFixture("mcp:remote/c", "mcp:remote", "mcp:remote/d")
	f.mcpTurn()
	got = f.offers(t)
	if want := []string{"remote/c", "remote/d"}; !slices.Equal(got.Granted, want) || !slices.Equal(got.Offered, want) {
		t.Fatalf("offers = %+v, want %v each once", got, want)
	}
}

func TestAuthorToolOffersEffectHelperIsNeverListed(t *testing.T) {
	f := newOfferFixture("mcp:remote")
	f.e.roster.MCP.Servers["remote"] = config.MCPServer{Transport: config.MCPTransportHTTP, Tools: map[string]string{"c": config.MCPClassEffect, "d": config.MCPClassRead}}
	f.mcpTurn()
	got := f.offers(t)
	for _, n := range append(got.Granted, got.Offered...) {
		if n == tools.NameUnstageEffect {
			t.Fatalf("unstage_effect listed: %+v", got)
		}
	}
}

func TestAuthorToolOffersMCPListingReasons(t *testing.T) {
	reasons := []string{
		"no_pin", "absent_from_listing", "pin_mismatch:schema changed", "listing_failed:timeout",
		"pin_file_invalid:bad hash", "no_transport", "unsupported_schema:oneOf",
		"containment_unverified:mcp server local: containment not confirmed empty",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			f := newOfferFixture("mcp:remote")
			f.mcpTurn(wire.MCPOff{Server: "remote", Tool: "c", Reason: reason})
			got := f.offers(t)
			checkWithheld(t, got, map[string]string{"remote/c": reasonCode(reason)})
			if !slices.Equal(got.Offered, []string{"remote/d"}) {
				t.Fatalf("offered = %v, want remote/d", got.Offered)
			}
		})
	}
}

// A gate closed at a local server's listing withholds that server's tools
// with containment_unverified, and a remote server's tools are unaffected.
func TestAuthorToolOffersGateClosedAtLocalListing(t *testing.T) {
	f := newOfferFixture("mcp:local", "mcp:remote")
	f.e.execGate.Close("mcp server local: containment not confirmed empty")
	f.e.mcp = MCPOptions{List: func(context.Context, string, config.MCPServer, mcp.ListOptions) (MCPListed, error) {
		return MCPListed{}, errors.New("a closed gate must not reach a local server's listing")
	}}
	listed := f.e.listMCPServers(context.Background(), f.e.roster, []string{"local", "remote"}, MCPListTurn{})
	if err := listed["local"].err; err == nil || reasonCode(err.Error()) != "containment_unverified" {
		t.Fatalf("local listing error = %v, want the closed gate", err)
	}
	refs := mcpGrantsOf(f.e.roster, [][]string{f.t.eff.Preset.Tools})
	local := slices.DeleteFunc(slices.Clone(refs), func(r config.MCPToolRef) bool { return r.Server != "local" })
	mt := buildMCPTurn(f.e.roster, nil, "", nil, map[string]mcpListResult{"local": listed["local"]}, local, nil)
	// The remote server, which the gate does not touch, lists as a pinned
	// server does: its tools are offered.
	f.mcpTurn(mt.off...)
	got := f.offers(t)
	checkWithheld(t, got, map[string]string{"local/a": "containment_unverified", "local/b": "containment_unverified"})
	if want := []string{"remote/c", "remote/d"}; !slices.Equal(got.Offered, want) {
		t.Fatalf("offered = %v, want %v", got.Offered, want)
	}
}

func TestAuthorToolOffersListingReasonsFromBuildMCPTurn(t *testing.T) {
	f := newOfferFixture("mcp:remote")
	results := map[string]mcpListResult{"remote": {err: errors.New("dial: refused")}}
	refs := mcpGrantsOf(f.e.roster, [][]string{f.t.eff.Preset.Tools})
	mt := buildMCPTurn(f.e.roster, nil, "", nil, results, refs, nil)
	f.mcpTurn(mt.off...)
	checkWithheld(t, f.offers(t), map[string]string{"remote/c": "listing_failed", "remote/d": "listing_failed"})

	mt = buildMCPTurn(f.e.roster, nil, "", errors.New("bad pin file"), map[string]mcpListResult{"remote": {listed: MCPListed{Listing: &mcp.Listing{}}}}, refs, nil)
	f.mcpTurn(mt.off...)
	checkWithheld(t, f.offers(t), map[string]string{"remote/c": "pin_file_invalid", "remote/d": "pin_file_invalid"})
}

func TestAuthorToolOffersNamesUnrecorded(t *testing.T) {
	f := newOfferFixture("mcp:remote", "mcp:local")
	f.mcpTurn(wire.MCPOff{Server: "local", Tool: "a", Reason: "no_pin"})
	f.t.mcp.names = map[string]*mcp.Mapping{}
	f.t.mcp.namesUnrecorded["author"] = true
	got := f.offers(t)
	checkWithheld(t, got, map[string]string{
		"remote/c": "names_unrecorded", "remote/d": "names_unrecorded",
		"local/a": "no_pin", "local/b": "names_unrecorded",
	})
	if len(got.Offered) != 0 {
		t.Fatalf("offered = %v, want none", got.Offered)
	}
}

// pinnedListing is a listing of one tool of server, with the pin snapshot that
// holds it, so the tool is offered by buildMCPTurn.
func pinnedListing(t *testing.T, e *Engine, server, tool string) (*mcp.Snapshot, map[string]mcpListResult) {
	t.Helper()
	raw := `{"name":"` + tool + `","inputSchema":{"type":"object"}}`
	def, err := mcp.BuildDefinition([]byte(raw), 0)
	if err != nil {
		t.Fatal(err)
	}
	snap, _, err := mcp.Load(filepath.Join(t.TempDir(), mcp.PinFileName))
	if err != nil {
		t.Fatal(err)
	}
	if snap, err = snap.Set(server, def); err != nil {
		t.Fatal(err)
	}
	l, err := mcp.ListTools(func(string) (json.RawMessage, error) {
		return json.RawMessage(`{"tools":[` + raw + `]}`), nil
	}, mcpListOptions(e.roster))
	if err != nil {
		t.Fatal(err)
	}
	return snap, map[string]mcpListResult{server: {listed: MCPListed{Listing: l}}}
}

func TestAuthorToolOffersNamesUnrecordedWhenTheRecordingTransactionFails(t *testing.T) {
	f := newOfferFixture("mcp:remote/c")
	snap, results := pinnedListing(t, f.e, "remote", "c")
	f.e.mcp = MCPOptions{List: func(context.Context, string, config.MCPServer, mcp.ListOptions) (MCPListed, error) {
		return results["remote"].listed, nil
	}}
	f.t.mcpPins = snap
	f.e.closed = true // the journal transaction refuses
	f.e.prepareMCPTurn(f.t)
	if !f.t.mcp.namesUnrecorded["author"] {
		t.Fatal("prepareMCPTurn did not keep that the author's names are unrecorded")
	}
	got := f.offers(t)
	checkWithheld(t, got, map[string]string{"remote/c": "names_unrecorded"})
	if len(got.Offered) != 0 {
		t.Fatalf("offered = %v, want none", got.Offered)
	}
}

func TestAuthorToolOffersNamesUnrecordedWhenTheMappingFails(t *testing.T) {
	f := newOfferFixture("mcp:remote/c")
	snap, results := pinnedListing(t, f.e, "remote", "c")
	refs := mcpGrantsOf(f.e.roster, [][]string{f.t.eff.Preset.Tools})
	mt := buildMCPTurn(f.e.roster, snap, "", nil, results, refs, map[string][]config.MCPToolRef{"author": append(refs, refs...)}) // a tool listed twice cannot be mapped
	if !mt.namesUnrecorded["author"] {
		t.Fatal("buildMCPTurn did not keep that the author's names are unrecorded")
	}
	f.t.mcp = mt
	checkWithheld(t, f.offers(t), map[string]string{"remote/c": "names_unrecorded"})
}

func TestAuthorToolOffersDeliberateAuthorIsTheIntegrator(t *testing.T) {
	f := newOfferFixture("web", "read")
	f.t.eff.Preset = config.Preset{Mode: config.ModeDeliberate, Integrator: "author", Author: "other", Tools: []string{"web"}}
	f.e.adapters = nil
	checkWithheld(t, f.offers(t), map[string]string{"web_fetch": "referee_no_adapter", "web_search": "referee_no_adapter"})
}

func TestAuthorToolOffersGrantedButUnaccountedIsAnError(t *testing.T) {
	f := newOfferFixture("mcp:remote/c")
	f.mcpTurn()
	f.t.mcp.names = map[string]*mcp.Mapping{} // not offered, with no reason of any kind
	f.e.mu.Lock()
	_, err := f.e.authorToolOffers(f.t)
	f.e.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "remote/c") {
		t.Fatalf("err = %v, want one naming remote/c", err)
	}
}

func TestAuthorToolOffersAreTheSameWhenCallsAreSpent(t *testing.T) {
	f := newOfferFixture("read", "web")
	f.t.toolCallsUsed = 20
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	if _, limited, err := f.e.authorToolDefs(f.t); err != nil || !limited {
		t.Fatalf("authorToolDefs limited = %v, %v, want the limit reached", limited, err)
	}
	got, err := f.e.authorToolOffers(f.t)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"read_file", "list_dir", "search_files", "web_fetch", "web_search"}; !slices.Equal(got.Offered, want) || len(got.Withheld) != 0 {
		t.Fatalf("offers = %+v, want %v offered as with calls remaining", got, want)
	}
}

func TestReasonCodeCutsAtTheFirstColon(t *testing.T) {
	for in, want := range map[string]string{
		"no_pin": "no_pin", "listing_failed:dial tcp: refused": "listing_failed", "referee_unprobed:": "referee_unprobed", "": "",
	} {
		if got := reasonCode(in); got != want {
			t.Errorf("reasonCode(%q) = %q, want %q", in, got, want)
		}
	}
}
