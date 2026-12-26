package engine_test

import (
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// The mapping the journal holds for a turn records every MCP tool offered to
// the participant at its index with its derived name, and marks the deferred
// ones as by index (v13 delta, T1). It reads back the same after a restart,
// and the mapping built from it round-trips through its parser.
func TestRecordedProviderNamesCarryTheByIndexMark(t *testing.T) {
	c := mcpCallHarness{
		roster: mcpIndexRoster,
		pin:    []string{"docs", "wiki"},
		scripts: map[string][]fake.Step{
			"author":   {enginetest.Reply(authorText)},
			"reviewer": {approveStep()},
		},
	}
	h, _ := c.start(t)
	turn := submitIndexed(t, h, "mcpreview")
	wantEnd(t, h, turn, engine.StateApproved, "all_approved")

	want := map[string][]mcp.Entry{
		"author": {
			{Name: "mcp_0_alpha", Server: "docs", Tool: "alpha", ByIndex: true},
		},
		"reviewer": {
			{Name: "mcp_0_alpha", Server: "docs", Tool: "alpha", ByIndex: true},
			{Name: "mcp_1_fanout", Server: "docs", Tool: "fanout", ByIndex: true},
			{Name: "mcp_2_alpha", Server: "wiki", Tool: "alpha"},
		},
	}
	check := func(when string, store *journal.Store) {
		t.Helper()
		for participant, entries := range want {
			var recorded []journal.MCPProviderName
			err := store.Tx(func(tx *journal.Tx) error {
				var err error
				recorded, err = tx.MCPProviderNames(turn, participant)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			got := make([]mcp.Entry, 0, len(recorded))
			for i, r := range recorded {
				if r.Index != i {
					t.Errorf("%s %s: entry %d has index %d", when, participant, i, r.Index)
				}
				got = append(got, mcp.Entry{Name: r.ProviderName, Server: r.Server, Tool: r.Tool, ByIndex: r.ByIndex})
			}
			if !reflect.DeepEqual(got, entries) {
				t.Errorf("%s %s: recorded mapping = %+v, want %+v", when, participant, got, entries)
			}
			data, err := (&mcp.Mapping{Entries: got}).Serialize()
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := mcp.ParseMapping(data)
			if err != nil {
				t.Fatalf("%s %s: parse: %v", when, participant, err)
			}
			if !reflect.DeepEqual(parsed.Entries, entries) {
				t.Errorf("%s %s: parsed mapping = %+v, want %+v", when, participant, parsed.Entries, entries)
			}
		}
	}
	check("before reopening", h.Store)
	check("after reopening", reopenedStore(t, h))
}
