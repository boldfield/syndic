package engine

import (
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/observation"
	"github.com/boldfield/syndic/internal/transport"
)

// stagingDiffs is the diffs of the turn's current staging, as a reviewer's
// request carries them: what the change set's diffs would be if the candidate
// were frozen now. Nothing is frozen or written.
func stagingDiffs(tx *journal.Tx, turnID string) (string, error) {
	staged, err := tx.Staging(turnID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range staged {
		var base []byte
		if s.BaseSHA256 != "" {
			if base, err = tx.Content(s.BaseSHA256); err != nil {
				return "", err
			}
		}
		body, err := tx.Content(s.NewSHA256)
		if err != nil {
			return "", err
		}
		op := observation.OpModify
		if s.BaseSHA256 == "" {
			op = observation.OpCreate
		}
		b.WriteString(unifiedDiff(s.Path, op == observation.OpCreate, base, body))
	}
	return b.String(), nil
}

// authorStepCarriers returns every carrier of a result of the author's step
// (v18 delta, section 2): the author's own next request and, for each
// required reviewer, its request about the candidate this loop will produce
// and that request's repair. calls are the step's calls in order, already
// journaled. tx is read only.
func (e *Engine) authorStepCarriers(tx *journal.Tx, t *openTurn, pb partBudget, req transport.CompleteRequest, res transport.CompleteResult, defs []transport.Tool, maxOut int, calls []journal.ToolCall) ([]allowanceCarrier, error) {
	carriers := []allowanceCarrier{e.authorNextCarrier(pb, t.author, req, res, defs, maxOut)}
	rc, err := e.reviewerStepCarriers(tx, t, pb, maxOut, calls)
	if err != nil {
		return nil, err
	}
	return append(carriers, rc...), nil
}

// reviewerStepCarriers is, for each required reviewer in roster order, its
// speculative request and that request's repair. The request is built by the
// reviewer's real builder, for the round the author's loop produces, over a
// copy of the turn with a stand-in candidate sized from the author's output
// bound and bytes per token, not the reviewer's. Building it freezes no
// candidate.
func (e *Engine) reviewerStepCarriers(tx *journal.Tx, t *openTurn, author partBudget, authorMaxOut int, calls []journal.ToolCall) ([]allowanceCarrier, error) {
	if t.mode == config.ModeDeliberate {
		return nil, fmt.Errorf("engine: reviewer carriers of a deliberate turn are not built")
	}
	diffs, err := stagingDiffs(tx, t.id)
	if err != nil {
		return nil, err
	}
	inStep := map[string]bool{}
	for _, c := range calls {
		inStep[c.ID] = true
	}
	recorded, err := callsInPhase(tx, t.id, t.author, phaseAuthor)
	if err != nil {
		return nil, err
	}
	earlier := recorded[:0:0]
	for _, c := range recorded {
		if c.ID == "" || !inStep[c.ID] {
			earlier = append(earlier, c)
		}
	}
	prefix, err := evidenceOf(tx, earlier)
	if err != nil {
		return nil, err
	}
	args := make([][]byte, len(calls))
	for i, c := range calls {
		if args[i], err = tx.Content(c.ArgsSHA256); err != nil {
			return nil, err
		}
	}
	hypoArgs := []byte("{}")
	hypo := hypotheticalCall()

	next := *t
	next.round = t.accountRound()
	next.candidateHash = standInHash
	next.candidate = author.standIn(authorMaxOut)
	next.pkt.diffs = diffs
	delim := standInDelimiter(t.history, t.input)
	reserve := e.roster.EffectiveReviewerReserveBytes()

	var out []allowanceCarrier
	for _, id := range t.required {
		rb, missing := e.budgetFor(t.eff, id)
		if missing != "" {
			return nil, fmt.Errorf("engine: participant %q lacks %s", id, missing)
		}
		var blocks []journal.ReviewerBlock
		if next.round > 0 {
			if blocks, err = tx.ReviewerOpenBlocks(t.id, id); err != nil {
				return nil, err
			}
		}
		defs, _, err := e.roleToolDefs(t, t.eff.Preset.ReviewerTools, id, 1, false)
		if err != nil {
			return nil, err
		}
		rmax := rb.maxOutput(*t.eff.Budgets.ReviewerMaxOutputTokens)
		// The evidence is the recorded calls, then the step's, each with its
		// outcome in its slot, then the hypothetical call of the residual.
		evidence := func(slots []toolCallOutcome, hypothetical *toolCallOutcome) string {
			var b strings.Builder
			b.WriteString(prefix)
			n := len(earlier)
			for i, s := range slots {
				n++
				writeEvidenceCall(&b, n, calls[i].Name, calls[i].ID, args[i], slotEvidence(s))
			}
			if hypothetical != nil {
				writeEvidenceCall(&b, n+1, hypo.Function.Name, hypo.ID, hypoArgs, slotEvidence(*hypothetical))
			}
			return b.String()
		}
		reviewRender := func(slots []toolCallOutcome, hypothetical *toolCallOutcome) ([]transport.Message, []transport.Tool, error) {
			rt := next
			rt.pkt.evidence = evidence(slots, hypothetical)
			msgs, err := rt.reviewerMessages(standInToken, delim, blocks)
			return msgs, defs, err
		}
		repairRender := func(slots []toolCallOutcome, hypothetical *toolCallOutcome) ([]transport.Message, []transport.Tool, error) {
			rt := next
			rt.pkt.evidence = evidence(slots, hypothetical)
			msgs, err := rt.repairMessages(standInToken, delim, blocks, rb.standIn(rmax), standInToken)
			return msgs, nil, err
		}
		// One reserve in each of this reviewer's two carriers, where it has
		// tools in this review.
		held := 0
		if len(defs) > 0 {
			held = reserve
		}
		out = append(out,
			allowanceCarrier{participant: id, name: carrierReview, pb: rb, maxOut: rmax, reserve: held, render: reviewRender},
			allowanceCarrier{participant: id, name: carrierReviewRepair, pb: rb, maxOut: rmax, reserve: held, render: repairRender})
	}
	return out, nil
}

// slotEvidence is a slot's outcome as the author evidence frames a result.
func slotEvidence(s toolCallOutcome) *evidenceResult {
	return &evidenceResult{status: s.status, errorCode: s.errorCode, content: s.content, hasContent: s.status != journal.ToolCallAbandoned}
}
