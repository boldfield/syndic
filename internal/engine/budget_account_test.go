package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
)

// accountSize is the bytes of every message of a request.
func historyNew() *history.Document { return history.New() }

func accountSize(msgs []transport.Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Content)
	}
	return n
}

// accountRequests renders each request kind that carries a candidate's
// account, with acct as the account, and returns its size by kind.
func accountRequests(t *testing.T, acct *prompt.AuthorToolsAccount) map[string]int {
	t.Helper()
	delim := standInToken
	history := prompt.ReviewInput{Request: "q", Candidate: "c", CandidateHash: standInHash, AttemptID: standInToken, Delimiter: delim, Account: acct}
	revision := prompt.ReviewerRevisionInput{
		Request: "q", Candidate: "c", CandidateHash: standInHash, AttemptID: standInToken, Delimiter: delim, Round: 1,
		OpenBlocks: []prompt.OpenBlockForRevision{{BlockID: "b1", Severity: "SEVERE", Evidence: "x", Remedy: "x"}},
		HistoryDoc: historyNew(),
		Account:    acct,
	}
	out := map[string]int{}
	must := func(kind string, msgs []transport.Message, err error) []transport.Message {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		out[kind] = accountSize(msgs)
		return msgs
	}
	msgs, err := prompt.Reviewer(history)
	must("review", msgs, err)
	msgs, err = prompt.Repair(history, "out", standInToken)
	must("review repair", msgs, err)
	msgs, err = prompt.ReviewerRevision(revision)
	must("re-review", msgs, err)
	msgs, err = prompt.RepairRevision(revision, "out", standInToken)
	must("re-review repair", msgs, err)
	rnd := standInReader(delim)
	msgs, err = prompt.DeliberateReview(history, []string{"p"}, []string{"c"}, "d", 0, rnd)
	deliberate := must("deliberate review", msgs, err)
	repair, err := prompt.Repair(history, "out", standInToken)
	if err != nil {
		t.Fatal(err)
	}
	repair[1].Content = deliberate[1].Content
	if acct != nil {
		repair[0].Content += "\n\n" + prompt.DeliberateAuthorToolsNote
	}
	out["deliberate review repair"] = accountSize(repair)
	msgs, err = prompt.DeliberateReReview(revision, []string{"p"}, []string{"c"}, "d", 0, standInReader(delim))
	must("deliberate re-review", msgs, err)
	return out
}

// accountGrants are the presets' tools entries a stand-in account is checked
// over: nothing, one tool, every built-in group, a server, a single tool of
// one, and a server of one hundred tools with names of the greatest length.
var accountGrants = map[string][]string{
	"no grants":    nil,
	"one tool":     {"read"},
	"built-ins":    {"read", "web", "write", "exec"},
	"mcp server":   {"mcp:local"},
	"mcp one tool": {"mcp:remote/c"},
	"mixed":        {"read", "web", "mcp:local", "mcp:remote/d"},
	"one hundred":  {"mcp:big"},
	"longest":      {"mcp:" + strings.Repeat("s", 32)},
}

func accountFixture(groups []string, bound int) *offerFixture {
	f := newOfferFixture(groups...)
	servers := f.e.roster.MCP.Servers
	big := map[string]string{}
	for i := range 100 {
		big[fmt.Sprintf("%s%03d", strings.Repeat("t", 125), i)] = config.MCPClassRead
	}
	servers["big"] = config.MCPServer{Transport: config.MCPTransportHTTP, Tools: big}
	servers[strings.Repeat("s", 32)] = config.MCPServer{Transport: config.MCPTransportHTTP, Tools: map[string]string{strings.Repeat("T", 128): config.MCPClassRead}}
	f.e.roster.Tools.MaxCallsPerTurn = &bound
	return f
}

// realAccounts are accounts the engine could build for the granted set: each
// tool on each line it could take, every list, with the calls figures at each
// width below the bound.
func realAccounts(t *testing.T, f *offerFixture, bound int) []*prompt.AuthorToolsAccount {
	t.Helper()
	f.mcpTurn()
	f.e.mu.Lock()
	granted, err := f.e.authorGrantedTools(f.t)
	f.e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var out []*prompt.AuthorToolsAccount
	for _, code := range prompt.AccountReasonCodes {
		for place := range 6 {
			a := &prompt.AuthorToolsAccount{Bound: bound}
			for i, g := range granted {
				tool := accountToolOf(g)
				list := place
				if place == 3 {
					list = i % 3
				}
				// The places 4 and 5 split the grants by kind: the built-ins
				// withheld and the MCP tools offered, and the reverse.
				if place >= 4 {
					list = 0
					if (tool.Server == "") == (place == 4) {
						list = 2
					}
				}
				switch list {
				case 0:
					if tool.Server != "" {
						en, ok := f.e.mcpEntryOf(f.t, g)
						if !ok {
							t.Fatalf("no provider name for %s", g)
						}
						tool.ProviderName = en.Name
					}
					a.Offered = append(a.Offered, tool)
				case 1:
					tool.Reason = code
					a.Withdrawn = append(a.Withdrawn, tool)
				default:
					tool.Reason = code
					a.Withheld = append(a.Withheld, tool)
				}
			}
			for _, calls := range []int{0, bound} {
				c := *a
				c.Calls = calls
				c.LimitReached = calls == bound
				out = append(out, &c)
			}
		}
	}
	return out
}

// The stand-in account makes each request kind at least as long as the same
// request with any account the engine could build, whatever the grants and at
// each digit boundary of the counts and the bound.
func TestStandInAccountBoundsEveryRequestKind(t *testing.T) {
	for name, groups := range accountGrants {
		for _, bound := range []int{1, 9, 10, 99, 100, 1000} {
			t.Run(fmt.Sprintf("%s/bound %d", name, bound), func(t *testing.T) {
				f := accountFixture(groups, bound)
				stand, err := f.e.standInAccount(f.t.eff)
				if err != nil {
					t.Fatal(err)
				}
				if stand == nil {
					t.Fatal("no stand-in account")
				}
				bounds := accountRequests(t, stand)
				for i, real := range realAccounts(t, f, bound) {
					if i%7 != 0 && name == "one hundred" {
						continue
					}
					for kind, size := range accountRequests(t, real) {
						if size > bounds[kind] {
							t.Fatalf("%s: a real account makes it %d bytes, the stand-in's bound is %d", kind, size, bounds[kind])
						}
					}
				}
			})
		}
	}
}

// A preset that grants the author nothing still carries the block with empty
// lists and the paragraphs, and the bound is what the builders add for it.
func TestStandInAccountForNoGrantsIsTheEmptyBlock(t *testing.T) {
	f := accountFixture(nil, 20)
	stand, err := f.e.standInAccount(f.t.eff)
	if err != nil {
		t.Fatal(err)
	}
	body, err := prompt.RenderAuthorTools(*stand)
	if err != nil {
		t.Fatal(err)
	}
	if want := "syndic-author-tools/v1\noffered 0\nwithdrawn 0\nwithheld 0\ncalls 20/20\nlimit not-reached\n"; body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
	with, without := accountRequests(t, stand), accountRequests(t, nil)
	for kind, size := range with {
		if size <= without[kind] {
			t.Errorf("%s: %d bytes with the stand-in, %d without it", kind, size, without[kind])
		}
	}
	// The version line is part of what the projection adds: leaving it out
	// would pass a bound the rendered request meets exactly.
	real := &prompt.AuthorToolsAccount{Calls: 20, Bound: 20}
	if got := accountRequests(t, real)["review"]; got > with["review"] {
		t.Errorf("a real empty account makes the review %d bytes, the stand-in %d", got, with["review"])
	}
	versionLine := len("syndic-author-tools/v1\n")
	if with["review"]-versionLine >= accountRequests(t, real)["review"] {
		t.Errorf("the request is not %d bytes over the bound without the version line", versionLine)
	}
}

// Every tool of the stand-in is on its longest line, and the roster's granted
// set is what it lists.
func TestStandInAccountListsTheGrantedSetOnItsLongestLines(t *testing.T) {
	f := accountFixture([]string{"mcp:" + strings.Repeat("s", 32), "read"}, 20)
	stand, err := f.e.standInAccount(f.t.eff)
	if err != nil {
		t.Fatal(err)
	}
	body, err := prompt.RenderAuthorTools(*stand)
	if err != nil {
		t.Fatal(err)
	}
	longest := ""
	for _, c := range prompt.AccountReasonCodes {
		if len(c) > len(longest) {
			longest = c
		}
	}
	for _, line := range []string{
		"offered 1\n",
		"withheld 3\n",
		"read_file " + longest + "\n",
		"list_dir " + longest + "\n",
		"search_files " + longest + "\n",
		strings.Repeat("s", 32) + "/" + strings.Repeat("T", 128) + " as mcp_1_" + strings.Repeat("a", 40) + "\n",
	} {
		if !strings.Contains(body, line) {
			t.Errorf("body lacks %q:\n%s", line, body)
		}
	}
}
