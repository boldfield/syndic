package engine_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport/fake"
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

// mcpDeferredReviewRoster adds, to the index roster, a review preset whose
// author holds docs/alpha by index and whose reviewer holds no tools, with no
// context margin, so a reviewer's context bound is its usable limit.
const mcpDeferredReviewRoster = mcpIndexRoster + "\n[presets.mcpdeferreview]\nmode = \"review\"\nauthor = \"author\"\nrequired_reviewers = [\"reviewer\"]\ntools = [\"mcp:docs/alpha\"]\nmcp_deferred = [\"docs\"]\n\n[budgets]\ncontext_margin = 0.0\n"

// The submit-time projection over a deferred set: the reviewer's request
// carries the stand-in account, on which docs/alpha, which the preset defers,
// takes the longest line of its forms: by-index, as a provider name, withdrawn
// and withheld under the longest code. The reviewer's admission is computed
// here from the fixture alone; a submission one token below it is refused
// with budget naming the reviewer and that admission, and nothing is
// dispatched; at it the submission is admitted. A projection that left the
// account out of the reviewer's request, or took a shorter form of the
// deferred tool, would admit the lower bound.
func TestBudgetProjectionCarriesTheAccountOverADeferredSet(t *testing.T) {
	const authorOut, reviewerOut, calls = 4096, 2048, 20
	zeros64, zeros32 := strings.Repeat("0", 64), strings.Repeat("0", 32)
	candidate := strings.Repeat("x", budget.StandInBytes(authorOut, testBytesPerToken))
	output := strings.Repeat("x", budget.StandInBytes(reviewerOut, testBytesPerToken))
	admission := func(account *prompt.AuthorToolsAccount) int {
		in := prompt.ReviewInput{Request: "question", Candidate: candidate, CandidateHash: zeros64, AttemptID: zeros32, Delimiter: zeros32, Account: account}
		review, err := prompt.Reviewer(in)
		if err != nil {
			t.Fatal(err)
		}
		repair, err := prompt.Repair(in, output, zeros32)
		if err != nil {
			t.Fatal(err)
		}
		return max(budget.RequestAdmissionTokens(review, nil, testTokensPerByte, testOverheads), budget.RequestAdmissionTokens(repair, nil, testTokensPerByte, testOverheads)) + reviewerOut
	}
	longest := ""
	for _, c := range prompt.AccountReasonCodes {
		if len(c) > len(longest) {
			longest = c
		}
	}
	alpha := prompt.AccountTool{Server: "docs", Tool: "alpha"}
	byIndex, direct, reasoned := alpha, alpha, alpha
	byIndex.ByIndex = true
	direct.ProviderName = "mcp_0_aaaaa"
	reasoned.Reason = longest
	forms := map[string]*prompt.AuthorToolsAccount{
		"by-index":  {Offered: []prompt.AccountTool{byIndex}, Calls: calls, Bound: calls},
		"as":        {Offered: []prompt.AccountTool{direct}, Calls: calls, Bound: calls},
		"withdrawn": {Withdrawn: []prompt.AccountTool{reasoned}, Calls: calls, Bound: calls},
		"withheld":  {Withheld: []prompt.AccountTool{reasoned}, Calls: calls, Bound: calls},
	}
	with := 0
	for _, a := range forms {
		with = max(with, admission(a))
	}
	if without := admission(nil); without >= admission(forms["by-index"]) || admission(forms["by-index"]) > with {
		t.Fatalf("admission %d without an account, %d by-index, %d at the longest form", without, admission(forms["by-index"]), with)
	}

	run := func(bound int) (*enginetest.Harness, wire.SubmitReply, error) {
		c := mcpCallHarness{
			roster:  mcpDeferredReviewRoster,
			scripts: map[string][]fake.Step{"author": {enginetest.Reply(authorText)}, "reviewer": {approveStep()}},
			opts:    []enginetest.Option{enginetest.WithContextBound("reviewer", bound)},
		}
		h, _ := c.start(t)
		reply, err := h.Engine.Submit(toolReq("s1", "mcpdeferreview", workspaceDir(t)))
		return h, reply, err
	}
	h, _, err := run(with - 1)
	we := wantBudgetError(t, err, "context")
	if we.Participant == nil || *we.Participant != "reviewer" || we.Limit == nil || *we.Limit != int64(with-1) ||
		we.Admission == nil || *we.Admission != int64(with) {
		t.Fatalf("refused one token below the bound as %+v, want admission %d against the limit %d", we, with, with-1)
	}
	if n := len(requestsOf(h, "author")) + len(requestsOf(h, "reviewer")); n != 0 {
		t.Fatalf("%d requests dispatched for a refused submission", n)
	}
	h, reply, err := run(with)
	if err != nil {
		t.Fatalf("at the bound %d: %v", with, err)
	}
	// The admitted turn runs to its end, and its reviewer's request carries
	// the account with docs/alpha by index.
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	reviewer := requestsOf(h, "reviewer")
	if len(reviewer) == 0 {
		t.Fatal("no reviewer request at the bound")
	}
	if body := wantAccount(t, "reviewer request at the bound", reviewer[0], false); !strings.Contains(body, "docs/alpha by-index\n") {
		t.Errorf("the reviewer's account does not list docs/alpha by index:\n%s", body)
	}
}

// Text a user submits that reads as an index is the user's request, not the
// engine's index: a solo turn with no tools whose request is a copy of an
// index message sends it as the request and completes with an account.
func TestCopiedIndexTextIsTheUsersRequest(t *testing.T) {
	copied, err := prompt.MCPIndex([]string{"docs/alpha read: searches"}, strings.NewReader(strings.Repeat("a", 64)))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := prompt.MCPIndexLines(copied); !ok {
		t.Fatal("the copied text does not read as an index")
	}
	c := mcpCallHarness{scripts: map[string][]fake.Step{"author": {enginetest.Reply(authorText)}}}
	h, _ := c.start(t)
	preset := "solo"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: copied.Content, Preset: &preset, Workspace: workspaceDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	reqs := requestsOf(h, "author")
	if len(reqs) != 1 {
		t.Fatalf("%d author requests, want 1", len(reqs))
	}
	if len(reqs[0].Tools) != 0 || !strings.Contains(messagesText(reqs[0]), copied.Content) {
		t.Errorf("the request carries %d tools and the copied text %v", len(reqs[0].Tools), strings.Contains(messagesText(reqs[0]), copied.Content))
	}
	if _, ok := accountOf(t, h, reply.TurnID, 0); !ok {
		t.Error("no account for the turn")
	}
}
