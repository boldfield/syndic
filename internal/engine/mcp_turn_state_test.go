package engine_test

import (
	"context"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// v26 delta, section 6, "Which process serves": the engine's listing before a
// turn carries the turn and the turn's recorded sandbox state to the seam,
// so a local server's listing instance runs as the turn does; the listing at
// engine start belongs to no turn and carries neither.
func TestMCPListingCarriesTheTurnsRecordedState(t *testing.T) {
	alpha := mcpToolJSON("alpha", "searches")
	list := mcpFakeList(client2026, alpha)
	var mu sync.Mutex
	var reqs []engine.MCPListRequest
	opts := engine.MCPOptions{ListFor: func(ctx context.Context, req engine.MCPListRequest) (engine.MCPListed, error) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		l, err := list(ctx, req.Server, req.Config, req.Options)
		l.Identity = "id"
		return l, err
	}}
	h := enginetest.New(t, refereeRoster(mcpRosterExtra)+keyTrue, map[string][]fake.Step{"author": {enginetest.Reply(authorText), enginetest.Reply(authorText)}},
		append(refereeOpts(), enginetest.WithMCP(opts), enginetest.NoStart())...)
	mcpPinFile(t, h.RosterPath, alpha)
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}

	// A sandboxed turn in a new conversation, then a turn recorded none in
	// that conversation once it has the opt-out.
	ws := workspaceDir(t)
	first, err := h.Engine.Submit(toolReq("s1", "mcpsolo", ws))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, first.TurnID, engine.StateSoloComplete, "solo_ok")
	conv := first.ConversationID
	if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
		t.Fatal(err)
	}
	req := toolReq("s2", "mcpsolo", ws)
	req.ConversationID = &conv
	second, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	if second.Sandbox != "none" {
		t.Fatalf("second turn admitted as %q, want none", second.Sandbox)
	}
	wantEnd(t, h, second.TurnID, engine.StateSoloComplete, "solo_ok")

	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 3 {
		t.Fatalf("%d listings, want the start's and one for each turn: %+v", len(reqs), reqs)
	}
	for i, want := range []struct{ turn, state string }{{"", ""}, {first.TurnID, journal.TurnSandboxRequired}, {second.TurnID, journal.TurnSandboxNone}} {
		if reqs[i].Server != "docs" || reqs[i].TurnID != want.turn || reqs[i].SandboxState != want.state {
			t.Fatalf("listing %d = {%s %q %q}, want {docs %q %q}", i, reqs[i].Server, reqs[i].TurnID, reqs[i].SandboxState, want.turn, want.state)
		}
	}
}
