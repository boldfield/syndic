package engine_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// With no mcp.max_effects set the default bound is eight: the eighth effect
// is staged and the ninth is refused.
func TestMCPDefaultEffectBoundRefusesTheNinth(t *testing.T) {
	roster := strings.Replace(mcpEffectRoster, "max_calls = 4", "max_calls = 20", 1)
	var steps []transport.ToolCall
	for i := 0; i < 9; i++ {
		steps = append(steps, call(fmt.Sprintf("a%d", i), "mcp_0_alpha", `{"q":"a"}`))
	}
	c := mcpCallHarness{roster: roster, scripts: map[string][]fake.Step{
		"author":   {toolStepWith(steps...), enginetest.Reply(authorText)},
		"reviewer": {approveStep()},
	}}
	h, seam := c.start(t)
	reply, err := h.Engine.Submit(toolReq("s1", "mcpreview", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateApproved, "all_approved")
	calls, err := h.Store.ToolCallsByTurn(reply.TurnID, "author")
	if err != nil {
		t.Fatal(err)
	}
	wantCodes(t, calls, "", "", "", "", "", "", "", "", "mcp_effect_limit")
	if seam.sent() != 0 {
		t.Fatal("an effect was sent during the turn")
	}
}
