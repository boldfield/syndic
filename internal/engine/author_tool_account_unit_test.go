package engine

import (
	"testing"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
)

func TestDecideAccountLine(t *testing.T) {
	withheld := []withheldTool{{Tool: "web_fetch", Reason: "referee_unprobed"}}
	prevOf := func(author string, w ...journal.AuthorToolReason) *journal.AuthorToolAccount {
		return &journal.AuthorToolAccount{Participant: author, Withheld: w}
	}
	same := journal.AuthorToolReason{Name: "web_fetch", Reason: "referee_unprobed"}
	other := journal.AuthorToolReason{Name: "web_fetch", Reason: "referee_no_adapter"}
	granted := []string{"web_fetch", "read_file"}
	for _, tc := range []struct {
		name   string
		offers authorToolOffers
		prev   *journal.AuthorToolAccount
		want   string
	}{
		{"no predecessor account", authorToolOffers{Granted: granted, Withheld: withheld}, nil, journal.AuthorToolsLineWithheld},
		{"unchanged set", authorToolOffers{Granted: granted, Withheld: withheld}, prevOf("a", same), journal.AuthorToolsLineNone},
		{"changed reason", authorToolOffers{Granted: granted, Withheld: withheld}, prevOf("a", other), journal.AuthorToolsLineWithheld},
		{"change of author alone", authorToolOffers{Granted: granted, Withheld: withheld}, prevOf("b", same), journal.AuthorToolsLineWithheld},
		{"change of author with both lists empty", authorToolOffers{Granted: granted}, prevOf("b"), journal.AuthorToolsLineNone},
		{"empty after a non-empty list", authorToolOffers{Granted: granted}, prevOf("a", same), journal.AuthorToolsLineNothingWithheld},
		{"empty after an empty list", authorToolOffers{Granted: granted}, prevOf("a"), journal.AuthorToolsLineNone},
		{"empty after no account", authorToolOffers{Granted: granted}, nil, journal.AuthorToolsLineNone},
		{"nothing granted", authorToolOffers{}, prevOf("a", same), journal.AuthorToolsLineNone},
	} {
		if got := decideAccountLine("a", tc.offers, tc.prev); got != tc.want {
			t.Errorf("%s: line %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCheckPartitionAndAdvertised(t *testing.T) {
	granted := []string{"a", "b", "c"}
	if err := checkPartition(granted, []string{"a"}, []string{"b"}, []withheldTool{{Tool: "c", Reason: "r"}}); err != nil {
		t.Errorf("a partition: %v", err)
	}
	for name, err := range map[string]error{
		"missing":   checkPartition(granted, []string{"a"}, nil, []withheldTool{{Tool: "b", Reason: "r"}}),
		"twice":     checkPartition(granted, []string{"a", "b"}, nil, []withheldTool{{Tool: "b", Reason: "r"}, {Tool: "c", Reason: "r"}}),
		"ungranted": checkPartition(granted, []string{"a", "b", "c", "d"}, nil, nil),
	} {
		if err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
	if err := checkOfferedAdvertised([]string{"a", "b"}, []string{"b", "a"}); err != nil {
		t.Errorf("same identities: %v", err)
	}
	if err := checkOfferedAdvertised([]string{"a", "b"}, []string{"a"}); err == nil {
		t.Error("a difference passed the cross-check")
	}
}

// requestMsgs are the messages of a request that carries defs: the index, when
// defs carry it, as dispatch places it, with a stand-in delimiter, and kept as
// the turn's authorIndex. e.mu is held.
func (f *offerFixture) requestMsgs(t *testing.T, defs []transport.Tool) []transport.Message {
	t.Helper()
	msgs := []transport.Message{{Role: "user", Content: "the request"}}
	f.t.authorIndex = nil
	if !carriesMCPIndex(defs) {
		return msgs
	}
	lines, err := f.e.mcpIndexLines(f.t, f.t.eff.Preset.Tools, f.t.author)
	if err != nil {
		t.Fatal(err)
	}
	block, err := prompt.MCPIndex(lines, standInReader(standInDelimiter(nil, lines...)))
	if err != nil {
		t.Fatal(err)
	}
	f.t.authorIndex = &block
	return insertMCPIndex(msgs, block)
}

// record runs recordAuthorAccount for the fixture's turn in a transaction of
// the step fixture's journal, with defs as the request's definitions, and
// reports the error and whether a row for round 0 exists afterwards.
func (f *offerFixture) record(t *testing.T, defs []transport.Tool) (err error, written bool) {
	t.Helper()
	f.e.mu.Lock()
	msgs := f.requestMsgs(t, defs)
	f.e.mu.Unlock()
	return f.recordWith(t, msgs, defs)
}

// recordWith is record for a request that carries msgs.
func (f *offerFixture) recordWith(t *testing.T, msgs []transport.Message, defs []transport.Tool) (err error, written bool) {
	t.Helper()
	acct, err := f.recordRow(t, msgs, defs)
	return err, acct != nil
}

// recordRow is recordWith returning the row for round 0 that the request
// wrote, nil when it wrote none.
func (f *offerFixture) recordRow(t *testing.T, msgs []transport.Message, defs []transport.Tool) (acct *journal.AuthorToolAccount, err error) {
	t.Helper()
	sf := newStepFixture(t)
	f.t.id = sf.turn
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	err = sf.store.Tx(func(tx *journal.Tx) error {
		return f.e.recordAuthorAccount(tx, func(string, string, any) error { return nil }, f.t, msgs, defs, accountBuild)
	})
	if rerr := sf.store.Tx(func(tx *journal.Tx) error {
		a, ok, err := tx.AuthorToolAccount(sf.turn, 0)
		if ok {
			acct = a
		}
		return err
	}); rerr != nil {
		t.Fatal(rerr)
	}
	return acct, err
}

// recordedAccount records the account for the fixture's turn and reads round
// 0's row back.
func (f *offerFixture) recordedAccount(t *testing.T) *journal.AuthorToolAccount {
	t.Helper()
	sf := newStepFixture(t)
	f.t.id = sf.turn
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	var acct *journal.AuthorToolAccount
	err := sf.store.Tx(func(tx *journal.Tx) error {
		defs, _, err := f.e.roleToolDefs(f.t, f.t.eff.Preset.Tools, "author", 1, true)
		if err != nil {
			return err
		}
		if err := f.e.recordAuthorAccount(tx, func(string, string, any) error { return nil }, f.t, f.requestMsgs(t, defs), defs, accountBuild); err != nil {
			return err
		}
		acct, _, err = tx.AuthorToolAccount(sf.turn, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return acct
}

func (f *offerFixture) advertisedDefs(t *testing.T) []transport.Tool {
	t.Helper()
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	defs, _, err := f.e.roleToolDefs(f.t, f.t.eff.Preset.Tools, "author", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	return defs
}

func TestRecordAuthorAccountWritesWhatTheRequestAdvertises(t *testing.T) {
	f := newOfferFixture("read", "mcp:remote/c")
	f.mcpTurn()
	err, written := f.record(t, f.advertisedDefs(t))
	if err != nil || !written {
		t.Fatalf("err %v, written %v", err, written)
	}
}

func TestRecordAuthorAccountLeavesUnstageEffectOutOfTheComparison(t *testing.T) {
	f := newOfferFixture("read")
	def, _, _ := tools.Lookup(tools.NameUnstageEffect)
	err, written := f.record(t, append(f.advertisedDefs(t), def))
	if err != nil || !written {
		t.Fatalf("err %v, written %v: unstage_effect is an unlisted helper", err, written)
	}
}

func TestRecordAuthorAccountRefusesAnAdvertisedDifference(t *testing.T) {
	f := newOfferFixture("read")
	defs := f.advertisedDefs(t)
	err, written := f.record(t, defs[1:])
	if err == nil || written {
		t.Fatalf("err %v, written %v: a request advertising less than the account offers must fail with no row", err, written)
	}
}

func TestRecordAuthorAccountRefusesAToolWithNoReason(t *testing.T) {
	f := newOfferFixture("mcp:remote/c")
	f.mcpTurn()
	f.t.mcp.names = map[string]*mcp.Mapping{} // not offered, with no reason of any kind
	err, written := f.record(t, nil)
	if err == nil || written {
		t.Fatalf("err %v, written %v: want an engine error and no row", err, written)
	}
}

func TestRecordAuthorAccountDirectToolCarriesItsProviderName(t *testing.T) {
	f := newOfferFixture("mcp:remote/c")
	f.mcpTurn()
	en, ok := f.e.mcpEntryOf(f.t, "remote/c")
	if !ok || en.Name == "" {
		t.Fatalf("mapping gives no name for remote/c")
	}
	if got := f.recordedAccount(t); len(got.Offered) != 1 || got.Offered[0].Name != "remote/c" || got.Offered[0].ProviderName != en.Name {
		t.Fatalf("stored offered %+v, want remote/c as %s", got.Offered, en.Name)
	}
}
