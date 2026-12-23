package engine

import (
	"fmt"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
)

// carrierRole is the role of the caller whose tool step is being priced.
type carrierRole int

const (
	// roleAuthor is the author of a review-mode turn.
	roleAuthor carrierRole = iota
	// roleReviewer is a required reviewer in its own loop.
	roleReviewer
	// roleProposer and roleCritic are a deliberate turn's proposal and
	// critique phases.
	roleProposer
	roleCritic
	// roleIntegrator is a deliberate turn's integrator, in integration and in
	// a revision.
	roleIntegrator
)

func (r carrierRole) String() string {
	switch r {
	case roleAuthor:
		return "author"
	case roleReviewer:
		return "reviewer"
	case roleProposer:
		return "proposer"
	case roleCritic:
		return "critic"
	case roleIntegrator:
		return "integrator"
	}
	return fmt.Sprintf("role(%d)", int(r))
}

// stepCarriers returns every carrier of a result of caller's tool step in
// role (v18 delta, section 2): an author's or an integrator's next request,
// the integrator's repair and each required reviewer's request about the
// candidate the loop will produce with its repair; a reviewer's next request
// and its repair; a proposer's or a critic's next request alone. req and res
// are the request the step answered and its result, defs and maxOut the
// caller's definitions and output bound in that request, and calls the step's
// calls in order, already journaled. Requests of a later round, a terminal
// delivery and a referee's request are not carriers. tx is read only.
func (e *Engine) stepCarriers(tx *journal.Tx, t *openTurn, role carrierRole, caller string, req transport.CompleteRequest, res transport.CompleteResult, defs []transport.Tool, maxOut int, calls []journal.ToolCall) ([]allowanceCarrier, error) {
	pb, missing := e.budgetFor(t.eff, caller)
	if missing != "" {
		return nil, fmt.Errorf("engine: participant %q lacks %s", caller, missing)
	}
	deliberate := t.mode == config.ModeDeliberate
	switch role {
	case roleAuthor:
		if deliberate {
			return nil, fmt.Errorf("engine: author carriers of a deliberate turn: the caller is the integrator")
		}
		return e.authorStepCarriers(tx, t, pb, req, res, defs, maxOut, calls)
	case roleIntegrator:
		if !deliberate {
			return nil, fmt.Errorf("engine: integrator carriers of a %s turn", t.mode)
		}
		next := e.authorNextCarrier(pb, caller, req, res, defs, maxOut)
		repair := allowanceCarrier{
			participant: caller,
			name:        carrierRepair,
			pb:          pb,
			maxOut:      maxOut,
			render: func(slots []toolCallOutcome, hypothetical *toolCallOutcome) ([]transport.Message, []transport.Tool, error) {
				msgs, ndefs, err := next.render(slots, hypothetical)
				if err != nil {
					return nil, nil, err
				}
				return prompt.IntegrationRepair(dropMCPIndex(msgs, ndefs), pb.standIn(maxOut)), nil, nil
			},
		}
		rc, err := e.reviewerStepCarriers(tx, t, pb, maxOut, calls)
		if err != nil {
			return nil, err
		}
		return append([]allowanceCarrier{next, repair}, rc...), nil
	case roleReviewer:
		return e.reviewerLoopCarriers(tx, t, pb, caller, req, res, defs, maxOut)
	case roleProposer, roleCritic:
		if !deliberate {
			return nil, fmt.Errorf("engine: %s carriers of a %s turn", role, t.mode)
		}
		return []allowanceCarrier{e.loopNextCarrier(pb, caller, req, res, defs, maxOut, func(statement bool) []transport.Message {
			line := transport.Message{Role: "user", Content: allowanceLine()}
			if statement {
				return []transport.Message{{Role: "user", Content: proposalLimitStatement}, line}
			}
			return []transport.Message{line}
		})}, nil
	}
	return nil, fmt.Errorf("engine: no carriers for %s", role)
}

// reviewerLoopCarriers are the two carriers of a result of a reviewer's own
// lookup step: its next request, whose continuation is the attempt-id note
// with the allowance line appended on a line of its own, the limit statement
// ahead of it counted as present, and its repair, which keeps the reviewer's
// own exchange and sends no definitions. Nothing is reserved: in its own loop
// the bytes are the reviewer's to spend.
func (e *Engine) reviewerLoopCarriers(tx *journal.Tx, t *openTurn, pb partBudget, id string, req transport.CompleteRequest, res transport.CompleteResult, defs []transport.Tool, maxOut int) ([]allowanceCarrier, error) {
	next := e.loopNextCarrier(pb, id, req, res, defs, maxOut, func(statement bool) []transport.Message {
		note := reviewerAttemptNote(standInToken) + "\n" + allowanceLine()
		if statement {
			note = reviewerLimitStatement + "\n" + note
		}
		return []transport.Message{{Role: "user", Content: note}}
	})
	blocks, err := tx.ReviewerOpenBlocks(t.id, id)
	if err != nil {
		return nil, err
	}
	var blockTexts []string
	for _, b := range blocks {
		blockTexts = append(blockTexts, b.ReviewerBlockID, b.Severity, b.Evidence, b.Remedy)
	}
	repair := allowanceCarrier{
		participant: id,
		name:        carrierRepair,
		pb:          pb,
		maxOut:      maxOut,
		render: func(slots []toolCallOutcome, hypothetical *toolCallOutcome) ([]transport.Message, []transport.Tool, error) {
			earlier, edefs, err := next.render(slots, hypothetical)
			if err != nil {
				return nil, nil, err
			}
			// A repair carries no index: the one it continues is left out.
			earlier = dropMCPIndex(earlier, edefs)
			rt := *t
			output := pb.standIn(maxOut)
			delimiter := delimiterFor(&rt, append(blockTexts, output)...)
			msgs, err := rt.repairMessages(standInToken, delimiter, blocks, output, standInToken)
			if err != nil {
				return nil, nil, err
			}
			if rt.mode == config.ModeDeliberate {
				review, err := e.speculativeReview(&rt, id, delimiter, blocks)
				if err != nil {
					return nil, nil, err
				}
				msgs[1].Content = review[1].Content
				rt.addDeliberateAccountNote(msgs)
			}
			return withReviewerExchange(msgs, earlier), nil, nil
		},
	}
	return []allowanceCarrier{next, repair}, nil
}
