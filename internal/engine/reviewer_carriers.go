package engine

import (
	"fmt"
	"github.com/boldfield/syndic/internal/tools"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/observation"
	"github.com/boldfield/syndic/internal/prompt"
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
	diffs, err := stagingDiffs(tx, t.id)
	if err != nil {
		return nil, err
	}
	type callKey struct {
		attempt string
		index   int
	}
	inStep := map[callKey]bool{}
	// The reviewers' evidence shows a call by index as the call of its tool.
	if calls, err = byIndexView(tx, calls); err != nil {
		return nil, err
	}
	for _, c := range calls {
		inStep[callKey{c.AttemptID, c.CallIndex}] = true
	}
	recorded, err := evidenceCallsInPhase(tx, t.id, t.author, phaseAuthor)
	if err != nil {
		return nil, err
	}
	earlier := recorded[:0:0]
	for _, c := range recorded {
		if !inStep[callKey{c.AttemptID, c.CallIndex}] {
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
	// The review carries the author's account of this loop: its lists are
	// already journaled, its figures are written when the candidate is frozen.
	if next.account, err = e.roundAccountPriced(tx, t); err != nil {
		return nil, err
	}
	deliberate := t.mode == config.ModeDeliberate
	if deliberate {
		// The integrator's one bound covers the answer and its disposition
		// together, as the submission's projection splits it.
		half := len(next.candidate) / 2
		next.candidate, next.disposition = next.candidate[:half], next.candidate[half:]
	}
	next.pkt.diffs = diffs
	// The review this request stands for is made after the candidate is
	// frozen, so the reviewer's exec tool is offered in it.
	next.candidateID = standInHash
	// A delimiter absent from everything one render carries.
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
		var blockTexts []string
		for _, b := range blocks {
			blockTexts = append(blockTexts, b.ReviewerBlockID, b.Severity, b.Evidence, b.Remedy)
		}
		defs, _, err := e.roleToolDefs(&next, t.eff.Preset.ReviewerTools, id, 1, false)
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
				if isDescribeResult(calls[i].Name, s.status, s.errorCode) {
					// A describe is never evidence a reviewer is sent.
					continue
				}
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
			msgs, err := e.speculativeReview(&rt, id, delimiterFor(&rt, blockTexts...), blocks)
			if err == nil {
				msgs, err = e.speculativeMCPIndex(t, t.eff.Preset.ReviewerTools, id, msgs, defs)
			}
			return msgs, defs, err
		}
		repairRender := func(slots []toolCallOutcome, hypothetical *toolCallOutcome) ([]transport.Message, []transport.Tool, error) {
			rt := next
			rt.pkt.evidence = evidence(slots, hypothetical)
			output := rb.standIn(rmax)
			delimiter := delimiterFor(&rt, append(blockTexts, output)...)
			msgs, err := rt.repairMessages(standInToken, delimiter, blocks, output, standInToken)
			if err != nil {
				return nil, nil, err
			}
			if deliberate {
				// The repair carries the deliberate review's user message.
				review, err := e.speculativeReview(&rt, id, delimiter, blocks)
				if err != nil {
					return nil, nil, err
				}
				msgs[1].Content = review[1].Content
			}
			return msgs, nil, nil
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

// delimiterFor is a delimiter absent from everything one render of rt
// carries, and from extra.
func delimiterFor(rt *openTurn, extra ...string) string {
	texts := []string{rt.input, rt.candidate, rt.pkt.diffs, rt.pkt.evidence, rt.disposition}
	texts = append(texts, rt.proposals...)
	texts = append(texts, rt.critiques...)
	for _, a := range rt.attachments {
		texts = append(texts, a.Path, string(a.Content))
	}
	for _, f := range rt.promptEffects() {
		texts = append(texts, f.ID, f.Server, f.Tool, string(f.Definition), string(f.Arguments))
	}
	return standInDelimiter(rt.history, append(texts, extra...)...)
}

// speculativeReview is required reviewer id's review or re-review of rt's
// candidate, as the engine builds it: in a deliberate turn also with every
// proposal, every critique and the disposition.
func (e *Engine) speculativeReview(rt *openTurn, id, delimiter string, blocks []journal.ReviewerBlock) ([]transport.Message, error) {
	if rt.mode != config.ModeDeliberate {
		return rt.reviewerMessages(standInToken, delimiter, blocks)
	}
	own := slices.Index(rt.proposers, id)
	rnd := standInReader(delimiter)
	if rt.round == 0 {
		return prompt.DeliberateReview(rt.reviewInput(standInToken, delimiter), rt.proposals, rt.critiques, rt.disposition, own, rnd)
	}
	return prompt.DeliberateReReview(rt.reviewerRevisionInput(standInToken, delimiter, blocks), rt.proposals, rt.critiques, rt.disposition, own, rnd)
}

// roundAccountPriced is the account the review of the round the author's loop
// is producing will carry, for pricing: the lists the journal holds for the
// round, with bash, the one tool that can be withdrawn part-way, taken at its
// longest if it is still offered, and the figures not yet written at their longest (the
// widest counts, limit not-reached, allowance not-exhausted). A round with no
// account row gets the stand-in account of the longest placement.
func (e *Engine) roundAccountPriced(tx *journal.Tx, t *openTurn) (*prompt.AuthorToolsAccount, error) {
	acct, ok, err := tx.AuthorToolAccount(t.id, t.accountRound())
	if err != nil {
		return nil, err
	}
	if !ok {
		return e.standInAccount(t.eff)
	}
	out := accountForPrompt(acct)
	out.Calls, out.Bound = e.maxCallsPerTurn(), e.maxCallsPerTurn()
	out.LimitReached, out.AllowanceExhausted = false, false
	longestCode := ""
	for _, c := range prompt.AccountReasonCodes {
		if len(c) > len(longestCode) {
			longestCode = c
		}
	}
	for i := 0; i < len(out.Offered); {
		o := out.Offered[i]
		if o.Name != tools.NameBash {
			i++
			continue
		}
		moved := *out
		moved.Offered = append(append([]prompt.AccountTool(nil), out.Offered[:i]...), out.Offered[i+1:]...)
		moved.Withdrawn = append(append([]prompt.AccountTool(nil), out.Withdrawn...), prompt.AccountTool{Name: o.Name, Reason: longestCode})
		a, err := prompt.RenderAuthorTools(*out)
		if err != nil {
			return nil, err
		}
		b, err := prompt.RenderAuthorTools(moved)
		if err != nil {
			return nil, err
		}
		if len(b) > len(a) {
			*out = moved
			continue
		}
		i++
	}
	return out, nil
}
