package engine_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of the account over tools offered by index (v5 addendum 1, sections 2
// to 4; v13 delta, sections 2 to 4).

var directLineInBlock = regexp.MustCompile(`(?m)^([a-z0-9_-]+/[A-Za-z0-9_.-]+) as (mcp_[0-9]+_\S+)$`)

var evidenceCallHeader = regexp.MustCompile(`(?m)^call [0-9]+: (\S+) \(id `)

// A turn that mixes direct and by-index MCP calls: the block lists each direct
// tool as its provider name, the name on its evidence, and each deferred tool
// `by-index`; no helper is listed; the event, the stored account and the
// canonical bytes carry the mark.
func TestReviewerAccountMixedDirectAndByIndexCalls(t *testing.T) {
	r := runE2E(t, e2eDeferredRoster, true)
	reviewer := r.reqs["reviewer"]
	if len(reviewer) == 0 {
		t.Fatal("no reviewer request")
	}
	body := wantAccount(t, "first reviewer request", reviewer[0], false)
	for _, line := range []string{"docs/alpha by-index\n", "docs/fanout by-index\n"} {
		if !strings.Contains(body, line) {
			t.Errorf("the block does not list %q:\n%s", line, body)
		}
	}
	for _, helper := range []string{"mcp_describe", "mcp_call", "unstage_effect"} {
		if strings.Contains(body, helper) {
			t.Errorf("the block lists the helper %s:\n%s", helper, body)
		}
	}
	if strings.Contains(body, "docs/alpha as ") || strings.Contains(body, "docs/fanout as ") {
		t.Errorf("a deferred tool is listed with a provider name:\n%s", body)
	}
	direct := directLineInBlock.FindAllStringSubmatch(body, -1)
	if len(direct) != 1 || direct[0][1] != "wiki/alpha" {
		t.Fatalf("direct lines %v, want only wiki/alpha:\n%s", direct, body)
	}
	// The name the block gives wiki/alpha is the name on the call header of
	// the evidence in the same request.
	evidence := fenced(t, messagesText(reviewer[0]), "AUTHOR EVIDENCE")
	var headers []string
	for _, m := range evidenceCallHeader.FindAllStringSubmatch(evidence, -1) {
		headers = append(headers, m[1])
	}
	if !slices.Contains(headers, direct[0][2]) {
		t.Errorf("the block names wiki/alpha %q, the evidence's call headers are %v", direct[0][2], headers)
	}
	calls, err := r.h.Store.ToolCallsByTurn(r.turn, "author")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range calls {
		names = append(names, c.Name)
	}
	if !slices.Contains(names, "mcp_call") {
		t.Errorf("the turn made no by-index call: %v", names)
	}

	// The event and the stored account carry by_index for the deferred tools
	// and for no other.
	evs := authorToolsEvents(t, r.h, r.turn)
	if len(evs) == 0 {
		t.Fatal("no author_tools event")
	}
	var inEvent []string
	for _, o := range evs[0].Offered {
		if o.ByIndex {
			inEvent = append(inEvent, o.Name)
		}
	}
	slices.Sort(inEvent)
	if want := []string{"docs/alpha", "docs/fanout"}; !slices.Equal(inEvent, want) {
		t.Errorf("by-index tools of the event %v, want %v", inEvent, want)
	}
	for _, o := range evs[0].Offered {
		want := strings.HasPrefix(o.Name, "docs/")
		if o.ByIndex != want || (o.ByIndex && o.ProviderName != "") || (!o.ByIndex && o.ProviderName == "") {
			t.Errorf("event offers %+v", o)
		}
	}
	acct, ok, err := storedAccount(r, 0)
	if err != nil || !ok {
		t.Fatalf("account: %v, %v", ok, err)
	}
	var marked []string
	for _, o := range acct.Offered {
		if o.ByIndex {
			marked = append(marked, o.Name)
		}
	}
	if want := []string{"docs/alpha", "docs/fanout"}; !slices.Equal(marked, want) {
		t.Errorf("by-index tools of the stored account %v, want %v", marked, want)
	}
}

func storedAccount(r e2eRun, round int) (acct *journal.AuthorToolAccount, ok bool, err error) {
	err = r.h.Store.Tx(func(tx *journal.Tx) error {
		acct, ok, err = tx.AuthorToolAccount(r.turn, round)
		return err
	})
	return acct, ok, err
}

// The wire form of a deferred tool carries by_index and no provider_name, and
// a direct tool the reverse.
func TestAuthorToolsWireCarriesByIndex(t *testing.T) {
	r := runE2E(t, e2eDeferredRoster, true)
	var body *wire.AuthorTools
	err := r.h.Store.Tx(func(tx *journal.Tx) error {
		acct, ok, err := tx.AuthorToolAccount(r.turn, 0)
		if err != nil || !ok {
			return err
		}
		body, err = engine.AuthorToolsWire(tx, acct)
		return err
	})
	if err != nil || body == nil {
		t.Fatalf("wire: %v, %v", body, err)
	}
	got := map[string]wire.AuthorToolOffered{}
	for _, o := range body.Offered {
		got[o.Name] = o
	}
	for _, name := range []string{"docs/alpha", "docs/fanout"} {
		if o, ok := got[name]; !ok || !o.ByIndex || o.ProviderName != "" {
			t.Errorf("%s = %+v, present %v", name, o, ok)
		}
	}
	if o := got["wiki/alpha"]; o.ByIndex || o.ProviderName == "" {
		t.Errorf("wiki/alpha = %+v", o)
	}
}
