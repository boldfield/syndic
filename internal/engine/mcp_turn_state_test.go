package engine_test

import (
	"context"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
)

// CS-11 deliverable 1: the turn's listing and the calls it makes carry the
// turn's recorded sandbox state to the MCP seam, so that the local instances
// they start run in it; a turn from a roster whose sandbox is "required"
// carries none, the turn's listing names the turn, and the listing made at engine start belongs to no turn.
func TestMCPSeamCarriesTheTurnsRecordedState(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		none      bool
	}{
		{"required", "\n[tools.exec]\nsandbox = \"required\"\n", false},
		{"none", "\n[tools.exec]\nsandbox = \"none\"\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var lists []engine.MCPListTurn
			_, seam, _, _ := mcpSolo(t, mcpCallHarness{
				roster: mcpCallRoster + tc.key,
				listErr: func(ctx context.Context, _ string) error {
					mu.Lock()
					lists = append(lists, engine.MCPListTurnOf(ctx))
					mu.Unlock()
					return nil
				},
			}, `mcp_0_alpha|{"q":"a"}`)
			mu.Lock()
			defer mu.Unlock()
			// The start listing belongs to no turn; the turn's listing follows.
			if len(lists) < 2 {
				t.Fatalf("listings %+v, want the start's and the turn's", lists)
			}
			if last := lists[len(lists)-1]; lists[0] != (engine.MCPListTurn{}) || last.ID == "" || last.None != tc.none {
				t.Fatalf("listings carried turns %+v, want the last to be the turn's with none %v", lists, tc.none)
			}
			if len(seam.calls) != 1 || seam.calls[0].TurnNone != tc.none {
				t.Fatalf("calls = %+v, want TurnNone %v", seam.calls, tc.none)
			}
		})
	}
}
