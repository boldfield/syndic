package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/wire"
)

// cmdRetry sends a retry submit (v23 delta, section 4) for the last turn of
// the open conversation, or for the one the argument names. It does not judge
// whether the turn is retryable; the engine's refusal is shown as built.
func cmdRetry(a *App, args []string) tea.Cmd {
	if len(args) > 1 {
		a.refusal = "usage: /retry [<turn>]"
		return nil
	}
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	ids := a.conversationTurns()
	if len(ids) == 0 {
		a.refusal = "this conversation has no turns; nothing to retry"
		return nil
	}
	source := ids[len(ids)-1]
	if len(args) == 1 {
		var err error
		if source, err = resolveTurn(ids, args[0]); err != nil {
			a.refusal = "retry: " + err.Error()
			return nil
		}
	}
	if !a.cl.HelloHasFeature(wire.FeatureRetry) {
		a.refusal = "the engine does not support retry"
		return nil
	}
	if a.holdsPrompt() {
		a.say("a /hide of this conversation has no decision yet; nothing is submitted")
		return nil
	}
	var profiles []wire.QuickProfile
	if a.state.Status != nil {
		profiles = a.state.Status.QuickProfiles
	}
	var conversationID *string
	if id := a.conversationID; id != "" {
		conversationID = &id
	}
	var maxRounds *int
	if n := a.rounds; a.roundsIsSet {
		maxRounds = &n
	}
	var contextFrom *string
	if from := a.state.ContextFrom; from != "" {
		contextFrom = &from
	}
	return a.send(submission{
		retryOf:          source,
		preset:           a.state.NextPreset,
		quickProfile:     a.quickSelection.selected(profiles),
		allowProvisional: a.allowProvisional,
		workspace:        a.workDir,
		conversationID:   conversationID,
		maxRounds:        maxRounds,
		contextFromTurn:  contextFrom,
	})
}
