package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// accountStage says what an author request does to the round's tool account.
type accountStage int

const (
	// accountBuild is the first author request of a round: the account is
	// built and written in its transaction.
	accountBuild accountStage = iota
	// accountContinue is a later author request of the same round: a tool the
	// engine no longer offers moves to withdrawn.
	accountContinue
)

// accountRound is the round the author request being dispatched belongs to: a
// revision produces round t.round+1 (v5 addendum 1, section 1).
func (t *openTurn) accountRound() int {
	if t.revising {
		return t.round + 1
	}
	return t.round
}

// recordAuthorAccount builds, or for a later request of the round updates, the
// author's tool account in the transaction of the request carrying msgs and
// defs. The request advertises defs, and the deferred tools of the index msgs
// carry, or would with calls remaining when the author's calls are spent
// (t.toolLimited). Any difference from the account, or a tool without a
// reason, is an error that fails the dispatch and writes no row. e.mu is held.
func (e *Engine) recordAuthorAccount(tx *journal.Tx, emit hub.Emit, t *openTurn, msgs []transport.Message, defs []transport.Tool, stage accountStage) error {
	offers, err := e.authorToolOffers(t)
	if err != nil {
		return err
	}
	if e.accountHook != nil {
		e.accountHook(&offers)
	}
	for _, w := range offers.Withheld {
		if w.Reason == "" {
			return fmt.Errorf("granted tool %s is withheld with an empty reason", w.Tool)
		}
	}
	// A request carries the index exactly when it carries the two built-in
	// tools; an index without them, them without an index, or one of them
	// without the other is a difference. The index is the message the engine
	// placed: user text that reads as one is the user's.
	index, carried, err := carriedMCPIndex(msgs, t.authorIndex)
	if err != nil {
		return err
	}
	describes, calls := advertisesTool(defs, tools.NameMCPDescribe), advertisesTool(defs, tools.NameMCPCall)
	if describes != calls {
		return fmt.Errorf("request advertises one of %s and %s without the other", tools.NameMCPDescribe, tools.NameMCPCall)
	}
	if carried != calls {
		if carried {
			return fmt.Errorf("request carries an index and does not advertise %s", tools.NameMCPCall)
		}
		return fmt.Errorf("request advertises %s and carries no index", tools.NameMCPCall)
	}
	advertised := defs
	if t.toolLimited {
		if advertised, _, err = e.roleToolDefs(t, t.eff.Preset.Tools, t.author, 1, true); err != nil {
			return err
		}
		index = nil
		if carriesMCPIndex(advertised) {
			// The index the request would carry with calls remaining.
			if index, err = e.mcpIndexLines(t, t.eff.Preset.Tools, t.author); err != nil {
				return err
			}
		}
	}
	identities, err := e.advertisedIdentities(t, advertised, index)
	if err != nil {
		return err
	}
	round := t.accountRound()
	if stage == accountBuild {
		return e.writeAuthorAccount(tx, emit, t, round, offers, identities)
	}
	return e.withdrawFromAccount(tx, emit, t, round, offers, identities)
}

// carriedMCPIndex returns the lines of the index msgs carry: inserted, the
// message withMCPIndex placed, which must be the first message after the
// leading system messages. A request the engine placed no index in carries
// none, whatever its messages read.
func carriedMCPIndex(msgs []transport.Message, inserted *transport.Message) ([]string, bool, error) {
	if inserted == nil {
		return nil, false, nil
	}
	at := 0
	for at < len(msgs) && msgs[at].Role == "system" {
		at++
	}
	if at >= len(msgs) || msgs[at].Role != inserted.Role || msgs[at].Content != inserted.Content {
		return nil, false, fmt.Errorf("request does not carry the engine's index where it is placed")
	}
	lines, ok := prompt.MCPIndexLines(*inserted)
	if !ok {
		return nil, false, fmt.Errorf("the engine's index message holds no index")
	}
	return lines, true, nil
}

// advertisesTool reports whether defs hold a definition named name.
func advertisesTool(defs []transport.Tool, name string) bool {
	return slices.ContainsFunc(defs, func(d transport.Tool) bool { return d.Function.Name == name })
}

// advertisedIdentities resolves the definitions of a request, and the lines of
// the index it carries, to tool identities: a built-in tool by its name, a
// direct MCP tool to <server>/<tool> through the turn's mapping, a deferred
// tool by the <server>/<tool> its index line begins with. A definition under a
// deferred tool's provider name, and an index line for a tool the turn does
// not offer by index, are errors. unstage_effect,
// mcp_describe and mcp_call are engine helpers and are left out.
func (e *Engine) advertisedIdentities(t *openTurn, defs []transport.Tool, index []string) ([]string, error) {
	var out []string
	for _, d := range defs {
		name := d.Function.Name
		if name == tools.NameUnstageEffect {
			continue
		}
		if name == tools.NameMCPDescribe || name == tools.NameMCPCall {
			// The two built-in tools of the index stand for the deferred tools
			// of the request, which the index's lines name below.
			continue
		}
		if _, _, ok := tools.Lookup(name); ok {
			out = append(out, name)
			continue
		}
		en, ok := e.mcpEntryByName(t, name)
		if !ok {
			return nil, fmt.Errorf("request advertises %q, which is no tool of the turn", name)
		}
		if en.ByIndex {
			// A deferred tool is advertised only through the index.
			return nil, fmt.Errorf("request advertises %s/%s, which the turn offers by index, as %q", en.Server, en.Tool, name)
		}
		out = append(out, en.Server+"/"+en.Tool)
	}
	for _, line := range index {
		id, _, _ := strings.Cut(line, " ")
		if en, ok := e.mcpEntryOf(t, id); !ok || !en.ByIndex {
			return nil, fmt.Errorf("the index names %s, which the turn does not offer by index", id)
		}
		out = append(out, id)
	}
	return out, nil
}

func (e *Engine) writeAuthorAccount(tx *journal.Tx, emit hub.Emit, t *openTurn, round int, offers authorToolOffers, identities []string) error {
	if err := checkOfferedAdvertised(offers.Offered, identities); err != nil {
		return err
	}
	offered := make([]journal.AuthorToolOffered, 0, len(offers.Offered))
	for _, name := range offers.Offered {
		o := journal.AuthorToolOffered{Name: name}
		if en, ok := e.mcpEntryOf(t, name); ok {
			if en.ByIndex {
				o.ByIndex = true
			} else {
				o.ProviderName = en.Name
			}
		}
		offered = append(offered, o)
	}
	withheld := make([]journal.AuthorToolReason, 0, len(offers.Withheld))
	for _, w := range offers.Withheld {
		withheld = append(withheld, journal.AuthorToolReason{Name: w.Tool, Reason: w.Reason})
	}
	if err := checkPartition(offers.Granted, offers.Offered, nil, offers.Withheld); err != nil {
		return err
	}
	line, err := e.accountLine(tx, t, offers)
	if err != nil {
		return err
	}
	if err := tx.WriteAuthorToolAccount(journal.AuthorToolAccountInput{
		TurnID:      t.id,
		Round:       round,
		Participant: t.author,
		Line:        line,
		Offered:     offered,
		Withheld:    withheld,
	}); err != nil {
		return err
	}
	return emitAuthorTools(tx, emit, t.id, round)
}

// writeAuthorFigures completes the account of the round the author's request
// produced with the author's counter and its bound, in the transaction that
// freezes the candidate or accepts a solo answer (v5 addendum 1, section 2,
// "The figures"). The bound is the value the counter is tested against. A
// turn with no account row for the round writes no figures. e.mu is held.
func (e *Engine) writeAuthorFigures(tx *journal.Tx, t *openTurn) error {
	round := t.accountRound()
	_, ok, err := tx.AuthorToolAccount(t.id, round)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	calls := t.toolCallsUsed
	bound := e.maxCallsPerTurn()
	limit := journal.AuthorToolsLimitNotReached
	if calls == bound {
		limit = journal.AuthorToolsLimitReached
	}
	allowance := journal.AuthorToolsAllowanceNotExhausted
	if t.allowanceLimited {
		allowance = journal.AuthorToolsAllowanceExhausted
	}
	return tx.WriteAuthorToolFigures(t.id, round, journal.AuthorToolFigures{Calls: calls, Bound: bound, Limit: limit, Allowance: allowance})
}

// withdrawFromAccount moves each tool of the round's account that the engine's
// rules no longer offer to withdrawn, with its reason. As built that is bash
// alone; an MCP tool never moves.
func (e *Engine) withdrawFromAccount(tx *journal.Tx, emit hub.Emit, t *openTurn, round int, offers authorToolOffers, identities []string) error {
	acct, ok, err := tx.AuthorToolAccount(t.id, round)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("turn %s round %d has no author tool account", t.id, round)
	}
	withdrew := false
	for _, o := range acct.Offered {
		if strings.Contains(o.Name, "/") || slices.Contains(offers.Offered, o.Name) {
			continue
		}
		i := slices.IndexFunc(offers.Withheld, func(w withheldTool) bool { return w.Tool == o.Name })
		if i < 0 {
			return fmt.Errorf("tool %s left the offer and is not withheld", o.Name)
		}
		if err := tx.AddAuthorToolWithdrawal(t.id, round, o.Name, offers.Withheld[i].Reason); err != nil {
			return err
		}
		withdrew = true
	}
	if acct, _, err = tx.AuthorToolAccount(t.id, round); err != nil {
		return err
	}
	var offered []string
	for _, o := range acct.Offered {
		offered = append(offered, o.Name)
	}
	var withdrawn []string
	for _, w := range acct.Withdrawn {
		withdrawn = append(withdrawn, w.Name)
	}
	var withheld []withheldTool
	for _, w := range acct.Withheld {
		withheld = append(withheld, withheldTool{Tool: w.Name, Reason: w.Reason})
	}
	if err := checkPartition(offers.Granted, offered, withdrawn, withheld); err != nil {
		return err
	}
	if err := checkOfferedAdvertised(offered, identities); err != nil {
		return err
	}
	if !withdrew {
		return nil
	}
	return emitAuthorTools(tx, emit, t.id, round)
}

// emitAuthorTools emits the author_tools event for the account of a turn and
// round as the journal holds it, in the transaction that wrote it.
func emitAuthorTools(tx *journal.Tx, emit hub.Emit, turnID string, round int) error {
	acct, ok, err := tx.AuthorToolAccount(turnID, round)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("turn %s round %d has no author tool account", turnID, round)
	}
	body, err := AuthorToolsWire(tx, acct)
	if err != nil {
		return err
	}
	return emit(turnID, wire.EventKindAuthorTools, body)
}

// AuthorToolsWire is the wire form of an account: its lists inline, or, when
// they encode to more than wire.AuthorToolsInlineMax bytes, a content ref to
// the account's canonical bytes (the block body without its calls and limit
// lines), stored as content.
func AuthorToolsWire(tx *journal.Tx, acct *journal.AuthorToolAccount) (*wire.AuthorTools, error) {
	out := &wire.AuthorTools{
		TurnID:      acct.TurnID,
		Round:       acct.Round,
		Participant: acct.Participant,
		Line:        acct.Line,
		Offered:     make([]wire.AuthorToolOffered, 0, len(acct.Offered)),
		Withdrawn:   make([]wire.AuthorToolReason, 0, len(acct.Withdrawn)),
		Withheld:    make([]wire.AuthorToolReason, 0, len(acct.Withheld)),
	}
	for _, o := range acct.Offered {
		out.Offered = append(out.Offered, wire.AuthorToolOffered{Name: o.Name, ProviderName: o.ProviderName, ByIndex: o.ByIndex})
	}
	for _, w := range acct.Withdrawn {
		out.Withdrawn = append(out.Withdrawn, wire.AuthorToolReason{Name: w.Name, Reason: w.Reason})
	}
	for _, w := range acct.Withheld {
		out.Withheld = append(out.Withheld, wire.AuthorToolReason{Name: w.Name, Reason: w.Reason})
	}
	if f := acct.Figures; f != nil {
		calls, bound := f.Calls, f.Bound
		out.Calls, out.Bound, out.Limit = &calls, &bound, f.Limit
	}
	lists, err := json.Marshal(struct {
		Offered   []wire.AuthorToolOffered `json:"offered"`
		Withdrawn []wire.AuthorToolReason  `json:"withdrawn"`
		Withheld  []wire.AuthorToolReason  `json:"withheld"`
	}{out.Offered, out.Withdrawn, out.Withheld})
	if err != nil {
		return nil, err
	}
	if len(lists) <= wire.AuthorToolsInlineMax {
		return out, nil
	}
	canonical, err := canonicalAccountBytes(acct)
	if err != nil {
		return nil, err
	}
	sum, err := tx.StoreContent(canonical)
	if err != nil {
		return nil, err
	}
	out.AccountRef = wire.ContentRef(sum)
	out.Offered, out.Withdrawn, out.Withheld = nil, nil, nil
	return out, nil
}

// canonicalAccountBytes is the block body of v5 addendum 1, section 3 without
// the calls, limit and allowance lines.
func canonicalAccountBytes(acct *journal.AuthorToolAccount) ([]byte, error) {
	a := accountForPrompt(acct)
	a.Calls, a.Bound, a.LimitReached, a.AllowanceExhausted = 0, 0, false, false
	body, err := prompt.RenderAuthorTools(*a)
	if err != nil {
		return nil, err
	}
	rest := strings.TrimSuffix(body, "calls 0/0\nlimit not-reached\nallowance not-exhausted\n")
	if rest == body {
		return nil, fmt.Errorf("account body does not end with its figures")
	}
	return []byte(rest), nil
}

// checkPartition checks that every granted tool is in exactly one of the
// three lists and that the lists hold nothing else.
func checkPartition(granted, offered, withdrawn []string, withheld []withheldTool) error {
	count := map[string]int{}
	for _, n := range offered {
		count[n]++
	}
	for _, n := range withdrawn {
		count[n]++
	}
	for _, w := range withheld {
		count[w.Tool]++
	}
	for _, g := range granted {
		if count[g] != 1 {
			return fmt.Errorf("granted tool %s is in %d of the offered, withdrawn and withheld lists", g, count[g])
		}
		delete(count, g)
	}
	for n := range count {
		return fmt.Errorf("tool %s is listed and not granted", n)
	}
	return nil
}

// checkOfferedAdvertised checks that offered names exactly the tools a request
// advertises.
func checkOfferedAdvertised(offered, advertised []string) error {
	a, o := slices.Clone(advertised), slices.Clone(offered)
	slices.Sort(a)
	slices.Sort(o)
	if !slices.Equal(a, o) {
		return fmt.Errorf("the account offers %v and the request advertises %v", o, a)
	}
	return nil
}

// accountLine decides the display state against the preceding turn of the
// conversation in journal order (v5 addendum 1, section 5).
func (e *Engine) accountLine(tx *journal.Tx, t *openTurn, offers authorToolOffers) (string, error) {
	prev, ok, err := tx.PrecedingTurnAuthorToolAccount(t.id)
	if err != nil {
		return "", err
	}
	if !ok {
		prev = nil
	}
	return decideAccountLine(t.author, offers, prev), nil
}

// decideAccountLine is the display state of a round whose author is author,
// against its predecessor's account, nil when the predecessor has none.
func decideAccountLine(author string, offers authorToolOffers, prev *journal.AuthorToolAccount) string {
	if len(offers.Granted) == 0 {
		return journal.AuthorToolsLineNone
	}
	if len(offers.Withheld) == 0 {
		if prev != nil && len(prev.Withheld) > 0 {
			return journal.AuthorToolsLineNothingWithheld
		}
		return journal.AuthorToolsLineNone
	}
	if prev == nil || prev.Participant != author || !sameWithheldPairs(prev.Withheld, offers.Withheld) {
		return journal.AuthorToolsLineWithheld
	}
	return journal.AuthorToolsLineNone
}

func sameWithheldPairs(prev []journal.AuthorToolReason, cur []withheldTool) bool {
	if len(prev) != len(cur) {
		return false
	}
	for _, c := range cur {
		if !slices.Contains(prev, journal.AuthorToolReason{Name: c.Tool, Reason: c.Reason}) {
			return false
		}
	}
	return true
}

// authorMapping is the provider-name mapping recorded for the turn's author.
func (t *openTurn) authorMapping() []mcp.Entry {
	if t.mcp == nil || t.mcp.names[t.author] == nil {
		return nil
	}
	return t.mcp.names[t.author].Entries
}

// mcpEntryByName is the entry whose provider name is name.
func (e *Engine) mcpEntryByName(t *openTurn, name string) (mcp.Entry, bool) {
	for _, en := range t.authorMapping() {
		if en.Name == name {
			return en, true
		}
	}
	return mcp.Entry{}, false
}

// mcpEntryOf is the entry of the tool written <server>/<tool>.
func (e *Engine) mcpEntryOf(t *openTurn, identity string) (mcp.Entry, bool) {
	for _, en := range t.authorMapping() {
		if en.Server+"/"+en.Tool == identity {
			return en, true
		}
	}
	return mcp.Entry{}, false
}

// readReviewerAccount reads the completed account of the candidate just
// frozen from its journal row, as the prompt builders take it. A candidate
// with no row gets nil.
func readReviewerAccount(tx *journal.Tx, t *openTurn) (*prompt.AuthorToolsAccount, error) {
	acct, ok, err := tx.AuthorToolAccount(t.id, t.accountRound())
	if err != nil || !ok {
		return nil, err
	}
	return accountForPrompt(acct), nil
}

// accountForPrompt is the prompt's form of a journal account.
func accountForPrompt(acct *journal.AuthorToolAccount) *prompt.AuthorToolsAccount {
	out := &prompt.AuthorToolsAccount{}
	for _, o := range acct.Offered {
		tool := accountToolOf(o.Name)
		tool.ProviderName = o.ProviderName
		tool.ByIndex = o.ByIndex
		out.Offered = append(out.Offered, tool)
	}
	for _, w := range acct.Withdrawn {
		tool := accountToolOf(w.Name)
		tool.Reason = w.Reason
		out.Withdrawn = append(out.Withdrawn, tool)
	}
	for _, w := range acct.Withheld {
		tool := accountToolOf(w.Name)
		tool.Reason = w.Reason
		out.Withheld = append(out.Withheld, tool)
	}
	if f := acct.Figures; f != nil {
		out.Calls, out.Bound = f.Calls, f.Bound
		out.LimitReached = f.Limit == journal.AuthorToolsLimitReached
		out.AllowanceExhausted = f.Allowance == journal.AuthorToolsAllowanceExhausted
	}
	return out
}

// accountToolOf is the prompt's form of a tool written as its engine name or
// as <server>/<tool>.
func accountToolOf(name string) prompt.AccountTool {
	if server, tool, ok := strings.Cut(name, "/"); ok {
		return prompt.AccountTool{Server: server, Tool: tool}
	}
	return prompt.AccountTool{Name: name}
}
