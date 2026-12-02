package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
)

// An acknowledgement journaled before a crash is in force after recovery: the
// acknowledged effect stays acknowledged and is not sent again.
func TestApplyAcknowledgementSurvivesACrashAndIsInForce(t *testing.T) {
	n := 0
	c := mcpCallHarness{reply: func(ctx context.Context, req engine.MCPCallRequest) mcp.CallReply {
		n++
		if n == 1 {
			return mcp.CallReply{Kind: mcp.CallTransport, Sent: true, Err: errors.New("eof")}
		}
		return okReply(ctx, req)
	}}
	h, seam, turn := effectApprovedTurn(t, c, `{"q":"a"}`, `{"q":"b"}`)
	if _, err := h.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	first := effectSet(t, h, turn).Effects[0]
	h2, seam2 := crashApply(t, h, seam, turn, engine.EffectCrashAfterAck, first.ID)
	set := effectSet(t, h2, turn)
	if !set.Effects[0].Acknowledged() || set.Effects[0].State != journal.EffectUncertain {
		t.Fatalf("acknowledgement lost in recovery: %+v", set.Effects[0])
	}
	if _, err := h2.Engine.Apply(turn); err != nil {
		t.Fatal(err)
	}
	if seam2.sent() != 1 || string(seam2.calls[0].Args) != `{"q":"b"}` {
		t.Fatalf("restarted engine sent %d: %+v", seam2.sent(), seam2.calls)
	}
	wantStates(t, effectSet(t, h2, turn), journal.EffectSetClosed, journal.EffectUncertain, journal.EffectDone)
}
