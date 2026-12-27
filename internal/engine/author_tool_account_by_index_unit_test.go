package engine

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

// deferredFixture is a fixture whose preset defers the server remote and
// grants it and the local server, with the turn's offers built as a listing
// would build them: remote's tools by index and local's direct.
func deferredFixture(groups ...string) *offerFixture {
	f := newOfferFixture(groups...)
	f.t.eff.Preset.MCPDeferred = []string{"remote"}
	f.mcpTurn()
	var list []mcp.Tool
	deferred := map[mcp.Tool]bool{}
	for _, r := range mcpGrantsOf(f.e.roster, [][]string{groups}) {
		tl := mcp.Tool{Server: r.Server, Tool: r.Tool}
		list = append(list, tl)
		deferred[tl] = f.t.eff.Preset.MCPDeferredServer(r.Server)
	}
	m, err := mcp.BuildMappingDeferred(list, deferred)
	if err != nil {
		panic(err)
	}
	f.t.mcp.names["author"] = m
	return f
}

// A tool v13 defers is offered, listed by-index in place of a provider name,
// and the three helpers are never listed.
func TestAuthorToolOffersDeferredToolIsListedByIndex(t *testing.T) {
	f := deferredFixture("mcp:remote", "mcp:local/a")
	f.e.mu.Lock()
	got, err := f.e.authorToolOffers(f.t)
	f.e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"remote/c", "remote/d", "local/a"}
	if !slices.Equal(got.Granted, want) || !slices.Equal(got.Offered, want) || len(got.Withheld) != 0 {
		t.Fatalf("granted %v, offered %v, withheld %v", got.Granted, got.Offered, got.Withheld)
	}
	for _, helper := range []string{tools.NameMCPDescribe, tools.NameMCPCall, tools.NameUnstageEffect} {
		if slices.Contains(got.Granted, helper) || slices.Contains(got.Offered, helper) {
			t.Errorf("helper %s is listed", helper)
		}
	}
	acct := f.recordedAccount(t)
	for _, o := range acct.Offered {
		deferred := strings.HasPrefix(o.Name, "remote/")
		if o.ByIndex != deferred || (deferred && o.ProviderName != "") || (!deferred && o.ProviderName == "") {
			t.Errorf("offered %+v", o)
		}
	}
	body, err := prompt.RenderAuthorTools(*accountForPrompt(acct))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"remote/c by-index\n", "remote/d by-index\n", "local/a as mcp_0_a\n"} {
		if !strings.Contains(body, line) {
			t.Errorf("body lacks %q:\n%s", line, body)
		}
	}
	if strings.Contains(body, "mcp_describe") || strings.Contains(body, "mcp_call") {
		t.Errorf("a helper is in the body:\n%s", body)
	}
}

// A deferred tool is offered when the author's calls are spent: the row the
// request with no definitions writes is the account calls remaining would
// give, marks included, and passes the cross-check.
func TestAuthorToolOffersDeferredToolWhenCallsAreSpent(t *testing.T) {
	remaining := deferredFixture("mcp:remote", "mcp:local/a").recordedAccount(t)
	if n := len(remaining.Offered); n != 3 || !remaining.Offered[0].ByIndex || !remaining.Offered[1].ByIndex || remaining.Offered[2].ByIndex {
		t.Fatalf("the calls-remaining account offers %+v", remaining.Offered)
	}

	f := deferredFixture("mcp:remote", "mcp:local/a")
	f.t.toolLimited = true
	f.t.toolCallsUsed = 1
	f.e.mu.Lock()
	defs, _, err := f.e.roleToolDefs(f.t, f.t.eff.Preset.Tools, "author", 0, true)
	f.e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 0 {
		t.Fatalf("the spent request carries %d definitions, want none", len(defs))
	}
	f.e.mu.Lock()
	msgs := f.requestMsgs(t, defs)
	f.e.mu.Unlock()
	if len(msgs) != 1 || f.t.authorIndex != nil {
		t.Fatalf("the spent request carries an index: %d messages, index %v", len(msgs), f.t.authorIndex)
	}
	spent, err := f.recordRow(t, msgs, defs)
	if err != nil || spent == nil {
		t.Fatalf("err %v, row %v", err, spent)
	}
	if !reflect.DeepEqual(spent.Offered, remaining.Offered) || !reflect.DeepEqual(spent.Withheld, remaining.Withheld) || !reflect.DeepEqual(spent.Withdrawn, remaining.Withdrawn) {
		t.Errorf("spent account %+v differs from the calls-remaining account %+v", spent, remaining)
	}
	marked := 0
	for _, o := range spent.Offered {
		if o.ByIndex {
			marked++
		}
	}
	if marked != 2 {
		t.Errorf("%d by-index marks on the spent account, want 2: %+v", marked, spent.Offered)
	}
}

// A request that carries mcp_describe and mcp_call passes the cross-check with
// none of the three helpers listed; the deferred tools are taken from the index.
func TestRecordAuthorAccountTakesDeferredToolsFromTheIndex(t *testing.T) {
	f := deferredFixture("mcp:remote", "mcp:local/a")
	defs := f.advertisedDefs(t)
	names := map[string]bool{}
	for _, d := range defs {
		names[d.Function.Name] = true
	}
	if !names[tools.NameMCPDescribe] || !names[tools.NameMCPCall] {
		t.Fatalf("the request does not carry the two built-in tools: %v", names)
	}
	if err, written := f.record(t, defs); err != nil || !written {
		t.Fatalf("err %v, written %v: the helpers must stay out of the comparison", err, written)
	}
	acct := f.recordedAccount(t)
	for _, o := range acct.Offered {
		if o.Name == tools.NameMCPDescribe || o.Name == tools.NameMCPCall {
			t.Errorf("helper %s listed", o.Name)
		}
	}
	// With the two tools taken away the index is gone: the deferred tools
	// are offered and not advertised, which fails the dispatch.
	var without = defs[:0:0]
	for _, d := range defs {
		if d.Function.Name != tools.NameMCPDescribe && d.Function.Name != tools.NameMCPCall {
			without = append(without, d)
		}
	}
	if err, written := f.record(t, without); err == nil || written {
		t.Fatalf("err %v, written %v: a request with no index must not pass for a deferred offer", err, written)
	}
}

// The canonical bytes behind account_ref hold the by-index line.
func TestCanonicalAccountBytesHoldTheByIndexLine(t *testing.T) {
	f := deferredFixture("mcp:remote", "mcp:local/a")
	acct := f.recordedAccount(t)
	b, err := canonicalAccountBytes(acct)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "remote/c by-index\nremote/d by-index\n") || strings.Contains(string(b), "calls ") {
		t.Errorf("canonical bytes:\n%s", b)
	}
}

// The projection over a deferred set: each tool the preset could defer takes
// the longer of its by-index and provider-name lines, and a real account of
// the set, however placed, makes no request longer than the stand-in's bound.
func TestStandInAccountOverADeferredSet(t *testing.T) {
	const bound = 100
	f := accountFixture([]string{"read", "mcp:remote", "mcp:big", "mcp:" + strings.Repeat("s", 32)}, bound)
	f.t.eff.Preset.MCPDeferred = []string{"remote", "big", strings.Repeat("s", 32)}
	stand, err := f.e.standInAccount(f.t.eff)
	if err != nil {
		t.Fatal(err)
	}
	standBounds := accountRequests(t, stand)
	for _, o := range stand.Offered {
		if o.Server == "" {
			continue
		}
		direct := prompt.AccountTool{Server: o.Server, Tool: o.Tool, ProviderName: o.ProviderName}
		if direct.ProviderName == "" {
			direct.ProviderName = "mcp_0_" + strings.Repeat("a", min(40, len(o.Tool)))
		}
		a, errA := prompt.RenderAuthorTools(prompt.AuthorToolsAccount{Offered: []prompt.AccountTool{o}})
		b, errB := prompt.RenderAuthorTools(prompt.AuthorToolsAccount{Offered: []prompt.AccountTool{direct}})
		if errA != nil || errB != nil {
			t.Fatal(errA, errB)
		}
		if len(a) < len(b) {
			t.Errorf("%s/%s is on a shorter line than its other form", o.Server, o.Tool)
		}
	}

	// Real accounts of the set: each deferred tool offered by-index or under a
	// code, with a deferred server's tools in each list.
	f.mcpTurn()
	f.e.mu.Lock()
	granted, err := f.e.authorGrantedTools(f.t)
	f.e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range prompt.AccountReasonCodes {
		for place := range 4 {
			a := &prompt.AuthorToolsAccount{Bound: bound, Calls: bound, LimitReached: true}
			for i, g := range granted {
				tool := accountToolOf(g)
				switch list := (place + i) % 3; {
				case place == 0 || list == 0:
					if tool.Server != "" {
						tool.ByIndex = true
					}
					a.Offered = append(a.Offered, tool)
				case list == 1:
					tool.Reason = code
					a.Withdrawn = append(a.Withdrawn, tool)
				default:
					tool.Reason = code
					a.Withheld = append(a.Withheld, tool)
				}
			}
			for kind, size := range accountRequests(t, a) {
				if size > standBounds[kind] {
					t.Fatalf("%s: a real account of the deferred set makes it %d bytes, the stand-in's bound is %d", kind, size, standBounds[kind])
				}
			}
		}
	}
}

// The cross-check compares the account with the index the engine placed in
// the request: an index that leaves out a deferred tool the account offers, or
// names one it does not or one the turn offers direct, an index not where the
// engine places it, a request that carries the two built-in tools and no index
// or one of them without the other, fails the dispatch and writes no account.
func TestRecordAuthorAccountRefusesAnIndexThatDiffersFromTheAccount(t *testing.T) {
	f := deferredFixture("mcp:remote", "mcp:local/a")
	defs := f.advertisedDefs(t)
	f.e.mu.Lock()
	lines, err := f.e.mcpIndexLines(f.t, f.t.eff.Preset.Tools, f.t.author)
	f.e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "remote/c ") || !strings.HasPrefix(lines[1], "remote/d ") {
		t.Fatalf("index lines %q", lines)
	}
	request := transport.Message{Role: "user", Content: "the request"}
	indexOf := func(lines ...string) transport.Message {
		block, err := prompt.MCPIndex(lines, standInReader(standInDelimiter(nil, lines...)))
		if err != nil {
			t.Fatal(err)
		}
		return block
	}
	// placed records block as the index the engine placed, nil for none, and
	// runs the cross-check for a request carrying msgs and ds.
	placed := func(fx *offerFixture, block *transport.Message, msgs []transport.Message, ds []transport.Tool) (error, bool) {
		fx.t.authorIndex = block
		return fx.recordWith(t, msgs, ds)
	}
	full := indexOf(lines...)
	if err, written := placed(f, &full, []transport.Message{full, request}, defs); err != nil || !written {
		t.Fatalf("the index the request carries: err %v, written %v", err, written)
	}
	short, extra := indexOf(lines[0]), indexOf(append(slices.Clone(lines), "remote/e read: ")...)
	direct := indexOf(append(slices.Clone(lines), "local/a read: ")...)
	for _, tc := range []struct {
		name  string
		block *transport.Message
		msgs  []transport.Message
	}{
		{"a deferred tool left out", &short, []transport.Message{short, request}},
		{"a tool the account lacks", &extra, []transport.Message{extra, request}},
		{"a direct tool in the index", &direct, []transport.Message{direct, request}},
		{"no index", nil, []transport.Message{request}},
		{"the placed index missing", &full, []transport.Message{request}},
		{"the index after a message", &full, []transport.Message{request, full}},
	} {
		if err, written := placed(f, tc.block, tc.msgs, defs); err == nil || written {
			t.Errorf("%s: err %v, written %v", tc.name, err, written)
		}
	}

	// local/a, whose mapping is direct, taken from the definitions and named
	// only in the index: the index names a tool the turn does not offer by
	// index.
	var noA []transport.Tool
	for _, d := range defs {
		if en, ok := f.e.mcpEntryByName(f.t, d.Function.Name); !ok || en.Server != "local" {
			noA = append(noA, d)
		}
	}
	if len(noA) != len(defs)-1 {
		t.Fatalf("local/a is not among the definitions %v", defs)
	}
	if err, written := placed(f, &direct, []transport.Message{direct, request}, noA); err == nil || written {
		t.Errorf("local/a only in the index: err %v, written %v", err, written)
	}

	// One of the two built-in tools without the other.
	for _, drop := range []string{tools.NameMCPDescribe, tools.NameMCPCall} {
		var one []transport.Tool
		for _, d := range defs {
			if d.Function.Name != drop {
				one = append(one, d)
			}
		}
		if err, written := placed(f, &full, []transport.Message{full, request}, one); err == nil || written {
			t.Errorf("the index without %s: err %v, written %v", drop, err, written)
		}
	}

	// A deferred tool advertised under its provider name, which the mapping
	// derives for it, is no direct tool: with it in the index or left out of
	// it, the request differs from the account.
	var dName string
	for _, en := range f.t.authorMapping() {
		if en.Server == "remote" && en.Tool == "d" {
			dName = en.Name
		}
	}
	if dName == "" {
		t.Fatal("the mapping has no entry for remote/d")
	}
	withD := append(slices.Clone(defs), transport.Tool{Type: "function", Function: transport.ToolFunction{Name: dName}})
	for name, block := range map[string]*transport.Message{
		"remote/d left out of the index": &short,
		"remote/d in the index too":      &full,
	} {
		if err, written := placed(f, block, []transport.Message{*block, request}, withD); err == nil || written {
			t.Errorf("%s and advertised as %s: err %v, written %v", name, dName, err, written)
		}
	}

	// An index the engine placed without the two built-in tools is a
	// difference: one that names a tool the account does not offer, and one
	// that matches it.
	var without []transport.Tool
	for _, d := range defs {
		if d.Function.Name != tools.NameMCPDescribe && d.Function.Name != tools.NameMCPCall {
			without = append(without, d)
		}
	}
	directOnly := newOfferFixture("mcp:local/a")
	directOnly.mcpTurn()
	directDefs := directOnly.advertisedDefs(t)
	unexpected := indexOf("remote/c read: ")
	if err, written := placed(directOnly, &unexpected, []transport.Message{unexpected, request}, directDefs); err == nil || written {
		t.Errorf("an unexpected index with no built-in tools: err %v, written %v", err, written)
	}
	if err, written := placed(directOnly, nil, []transport.Message{request}, directDefs); err != nil || !written {
		t.Fatalf("the same request with no index: err %v, written %v", err, written)
	}
	if err, written := placed(f, &full, []transport.Message{full, request}, without); err == nil || written {
		t.Errorf("the index with no built-in tools: err %v, written %v", err, written)
	}

	// Text that reads as an index and that the engine did not place is the
	// user's: the request carries no index, and with no built-in tools the
	// account is written.
	if err, written := placed(directOnly, nil, []transport.Message{indexOf("remote/c read: "), request}, directDefs); err != nil || !written {
		t.Errorf("index text the engine did not place: err %v, written %v", err, written)
	}
}
