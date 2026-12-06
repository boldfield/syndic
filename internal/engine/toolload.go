package engine

import (
	"fmt"
	"log"
	"maps"
	"math"
	"slices"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/tools"
)

// toolLoad is the worst-case tool-result load one tool loop can put in a
// participant's request, against the bound admission holds it to.
type toolLoad struct {
	calls       int
	resultBytes int
	bytes       int // calls times resultBytes, saturating
	tokens      int // bytes converted as admission converts them
	bound       int // the participant's usable context bound
}

func (l toolLoad) exceeds() bool { return l.tokens > l.bound }

// worstCaseToolLoad is the most tool-result bytes a participant offered tools
// can accumulate under calls calls of at most resultBytes bytes each, the
// same load in tokens by the conversion admission uses (tokens per byte,
// rounded up, no overheads), and the participant's usable bound.
func worstCaseToolLoad(pb partBudget, calls, resultBytes int) toolLoad {
	total := 0
	if calls > 0 && resultBytes > 0 {
		total = calls * resultBytes
		if total/calls != resultBytes {
			total = math.MaxInt
		}
	}
	tokens := 0
	if total > 0 {
		tokens = budget.RequestAdmissionTokensPlus(nil, nil, total, pb.tokensPerByteMax, budget.Overheads{})
	}
	return toolLoad{calls: calls, resultBytes: resultBytes, bytes: total, tokens: tokens, bound: pb.usable()}
}

// toolLoadWarnings lists, for each preset and each participant it can offer
// tools in some role, the worst-case load when it exceeds the participant's
// bound. A participant not yet probed is skipped. It refuses nothing. e.mu is
// held, with e.roster and e.built set.
func (e *Engine) toolLoadWarnings() []string {
	authorCalls, reviewerCalls := e.maxCallsPerTurn(), e.maxReviewerCalls()
	resultBytes := e.maxResultBytes()
	if resultBytes == 0 {
		resultBytes = tools.DefaultMaxResultBytes
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(e.roster.Presets)) {
		preset := e.roster.Presets[name]
		eff, err := e.roster.Resolve(name, "")
		if err != nil {
			continue
		}
		// calls is the largest bound over the roles a participant holds tools in.
		calls := map[string]int{}
		var order []string
		add := func(id string, n int) {
			if _, ok := calls[id]; !ok {
				order = append(order, id)
			}
			calls[id] = max(calls[id], n)
		}
		if preset.Mode == config.ModeDeliberate {
			if len(preset.Tools) > 0 {
				add(preset.Integrator, authorCalls)
			}
			if len(preset.ReviewerTools) > 0 {
				add(preset.Integrator, reviewerCalls)
				for _, id := range preset.Proposers {
					add(id, reviewerCalls)
				}
				for _, id := range preset.EffectiveRequiredReviewers() {
					add(id, reviewerCalls)
				}
			}
		} else {
			if len(preset.Tools) > 0 {
				add(preset.Author, authorCalls)
			}
			if len(preset.ReviewerTools) > 0 {
				for _, id := range preset.RequiredReviewers {
					add(id, reviewerCalls)
				}
			}
		}
		for _, id := range order {
			pb, missing := e.budgetFor(eff, id)
			if missing != "" {
				continue
			}
			l := worstCaseToolLoad(pb, calls[id], resultBytes)
			if l.exceeds() {
				out = append(out, fmt.Sprintf("tools: preset %s: %d calls of %d bytes is about %d tokens of tool results; %s admits %d",
					name, l.calls, l.resultBytes, l.tokens, id, l.bound))
			}
		}
	}
	return out
}

// logToolLoadWarnings writes each warning, and each the roster itself gives,
// to the start log, once per start.
func (e *Engine) logToolLoadWarnings() {
	for _, w := range e.toolLoadWarnings() {
		log.Print(w)
	}
	for _, w := range e.roster.Warnings() {
		log.Print(w)
	}
}
