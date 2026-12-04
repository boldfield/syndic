package engine_test

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/wire"
)

// A turn that ends ":error" logs the error its reason code drops, once.
func TestReviewerFailedErrorIsLogged(t *testing.T) {
	var logged bytes.Buffer
	previousOutput, previousFlags := log.Writer(), log.Flags()
	log.SetOutput(&logged)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(previousOutput); log.SetFlags(previousFlags) })
	t.Cleanup(engine.DisableDelivery())

	h := enginetest.New(t, enginetest.RosterTOML, reviewScripts(approveStep()))
	h.Engine.SetPayloadHook(func(kind string, payload any) any {
		if p, ok := payload.(wire.EvTurnState); ok && p.State == engine.StateReviewersDispatched {
			return unmarshalable{C: make(chan int)}
		}
		return payload
	})
	turnID := submitReview(t, h, "s1")
	const wantReason = "reviewer_failed:reviewer:error"
	wantEnd(t, h, turnID, engine.StateIncomplete, wantReason)

	var matching []string
	for _, line := range strings.Split(logged.String(), "\n") {
		if strings.Contains(line, "ended "+wantReason) {
			matching = append(matching, line)
		}
	}
	if len(matching) != 1 {
		t.Fatalf("%d log lines for the ended turn, want 1; log:\n%s", len(matching), logged.String())
	}
	for _, want := range []string{turnID, wantReason, "unsupported type"} {
		if !strings.Contains(matching[0], want) {
			t.Fatalf("log line %q lacks %q", matching[0], want)
		}
	}
}
