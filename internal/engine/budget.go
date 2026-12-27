package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// Budget names carried by the budget error and event.
const (
	budgetSpendingCeiling = "spending_ceiling"
	budgetContextUnknown  = "context_unknown"
	budgetContext         = "context"
	budgetTurn            = "turn_max_estimated_tokens"
)

// estimateExceeded is the participant estimate state after a request's
// reported prompt tokens passed its estimate.
const estimateExceeded = "exceeded"

// Terminal reasons for a refused dispatch.
const (
	reasonBudgetContext = "budget:context:"
	reasonBudgetTurn    = "budget:turn"
)

// Phases of a deliberate turn, as named in a budget error and the projection.
const (
	phaseProposal          = "proposal"
	phaseCritique          = "critique"
	phaseIntegration       = "integration"
	phaseIntegrationRepair = "integration_repair"
	phaseReviewRepair      = "review_repair"
)

// Stand-ins for the values a projection cannot know. They only fix a byte
// length: a candidate hash is 64 hex characters, an attempt id or delimiter
// 32.
var (
	standInHash  = strings.Repeat("0", 64)
	standInToken = strings.Repeat("0", 32)
)

// budgetRecord is the turn's budget_json. Charged is the running total the
// turn limit applies to: usage reported for completed attempts plus the
// reservations still outstanding, of which Reserved is the part not yet
// reconciled. Projected is the first-round estimate; WorstCaseProjected is
// the worst case across all configured rounds.
type budgetRecord struct {
	Projected          int  `json:"projected"`
	WorstCaseProjected int  `json:"worst_case_projected"`
	Reserved           int  `json:"reserved"`
	Charged            int  `json:"charged"`
	Limit              int  `json:"limit"`
	Exhausted          bool `json:"exhausted"`
	// Phases lists a deliberate turn's first-round projection, one entry per
	// projected request.
	Phases []wire.PhaseEstimate `json:"phases,omitempty"`
}

func readBudget(turn *journal.TurnRow) (budgetRecord, bool, error) {
	if len(turn.BudgetJSON) == 0 {
		return budgetRecord{}, false, nil
	}
	var rec budgetRecord
	if err := json.Unmarshal(turn.BudgetJSON, &rec); err != nil {
		return budgetRecord{}, false, fmt.Errorf("engine: budget record: %w", err)
	}
	return rec, true, nil
}

func writeBudget(tx *journal.Tx, turnID string, rec budgetRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("engine: budget record: %w", err)
	}
	return tx.SetTurnBudget(turnID, data)
}

// budgetRefusal is a dispatch the budget refused. Nothing was written for it.
type budgetRefusal struct {
	kind        string // budgetContext or budgetTurn
	participant string
	admission   int
	estimated   int
	limit       int
}

func (r *budgetRefusal) Error() string { return "engine: budget refused: " + r.kind }

func (r *budgetRefusal) reason() string {
	if r.kind == budgetContext {
		return reasonBudgetContext + r.participant
	}
	return reasonBudgetTurn
}

func (r *budgetRefusal) event(turnID string) wire.EvBudget {
	ev := wire.EvBudget{TurnID: turnID, Budget: r.kind, Limit: int64(r.limit)}
	if r.kind == budgetContext {
		ev.Participant = strPtr(r.participant)
		ev.Admission = i64Ptr(r.admission)
	} else {
		ev.Estimated = i64Ptr(r.estimated)
	}
	return ev
}

func i64Ptr(n int) *int64 {
	v := int64(n)
	return &v
}

// partBudget is a participant's budget constants for one turn.
type partBudget struct {
	id               string
	tokensPerByteMax float64
	bytesPerToken    float64
	contextBound     int
	outputBound      *int
	overheads        budget.Overheads
	margin           float64
	dialect          string // the dialect of the endpoint the identity runs on
}

// budgetFor returns the participant's constants, or the name of the first
// one it lacks: context_bound, tokens_per_byte_max, bytes_per_token.
func (e *Engine) budgetFor(eff config.Effective, id string) (partBudget, string) {
	ep := e.endpoint(e.participantConfig(id).Endpoint)
	return budgetConstants(eff, id, e.built.Participants[id], ep)
}

// budgetConstants is budgetFor for an identity with a manifest record and the
// profile of the endpoint it runs on, such as a participant's or a referee's.
func budgetConstants(eff config.Effective, id string, mp manifest.Participant, ep config.EndpointProfile) (partBudget, string) {
	pb := partBudget{
		id:          id,
		outputBound: mp.OutputBound,
		overheads: budget.Overheads{
			MessageTokens: *eff.Budgets.MessageOverheadTokens,
			RequestTokens: *eff.Budgets.RequestOverheadTokens,
		},
		margin:  *eff.Budgets.ContextMargin,
		dialect: ep.Dialect,
	}
	switch {
	case mp.ContextBound == nil:
		return pb, "context_bound"
	case ep.TokensPerByteMax == nil:
		return pb, "tokens_per_byte_max"
	case mp.BytesPerToken == nil:
		return pb, "bytes_per_token"
	}
	pb.contextBound = *mp.ContextBound
	pb.tokensPerByteMax = *ep.TokensPerByteMax
	pb.bytesPerToken = *mp.BytesPerToken
	if mp.CalibratedBytesPerToken != nil {
		// The manifest applied the roster's safety; the turn's effective
		// safety may be overridden by the preset or quick profile.
		pb.bytesPerToken = budget.EffectiveBytesPerToken(*mp.CalibratedBytesPerToken, *eff.Budgets.CalibrationSafety)
	}
	return pb, ""
}

func (pb partBudget) usable() int { return budget.UsableBound(pb.contextBound, pb.margin) }

// admission is the admission bound of a request carrying msgs and the tool
// definitions defs.
func (pb partBudget) admission(msgs []transport.Message, defs []transport.Tool) int {
	return budget.RequestAdmissionTokensFor(pb.dialect, msgs, defs, pb.tokensPerByteMax, pb.overheads)
}

// estimate is the estimate of a request carrying msgs and the tool
// definitions defs.
func (pb partBudget) estimate(msgs []transport.Message, defs []transport.Tool) int {
	return budget.RequestEstimateTokensFor(pb.dialect, msgs, defs, pb.bytesPerToken, pb.overheads)
}

// maxOutput is the MaxOutputTokens a request of this participant carries.
func (pb partBudget) maxOutput(configured int) int {
	return budget.ClampOutput(configured, pb.outputBound)
}

// standIn is text of the size a participant's output of at most maxOut tokens
// can have.
func (pb partBudget) standIn(maxOut int) string {
	return strings.Repeat("x", budget.StandInBytes(maxOut, pb.bytesPerToken))
}

// proposerOutput, critiqueOutput and integratorOutput are the
// MaxOutputTokens a deliberate-mode request of this participant carries in
// each role, clamped to its probe output bound. A deliberate preset never
// reads author_max_output_tokens.
func (pb partBudget) proposerOutput(eff config.Effective) int {
	return pb.maxOutput(*eff.Budgets.ProposerMaxOutputTokens)
}

func (pb partBudget) critiqueOutput(eff config.Effective) int {
	return pb.maxOutput(*eff.Budgets.CritiqueMaxOutputTokens)
}

func (pb partBudget) integratorOutput(eff config.Effective) int {
	return pb.maxOutput(*eff.Budgets.IntegratorMaxOutputTokens)
}

// proposalStandIn and critiqueStandIn are the stand-in texts for a proposal
// and a critique this participant writes; candidateStandIn is the stand-in
// for the integrator's candidate and its disposition together.
func (pb partBudget) proposalStandIn(eff config.Effective) string {
	return pb.standIn(pb.proposerOutput(eff))
}

func (pb partBudget) critiqueStandIn(eff config.Effective) string {
	return pb.standIn(pb.critiqueOutput(eff))
}

func (pb partBudget) candidateStandIn(eff config.Effective) string {
	return pb.standIn(pb.integratorOutput(eff))
}

func budgetError(kind string) *wire.Error {
	err := refusal(wire.ErrorCodeBudget)
	err.Budget = strPtr(kind)
	return err
}

// roleTools are the tool definitions the effective preset gives the author
// and the reviewers, from internal/tools. A set that holds a deferred MCP tool
// (v13 delta, section 3, "Projection") also carries the two built-in
// definitions, and its requests carry the index: authorIndex and
// reviewerIndex are the index message of each set, nil when the set holds no
// pinned deferred tool.
type roleTools struct {
	author        []transport.Tool
	reviewer      []transport.Tool
	authorIndex   *transport.Message
	reviewerIndex *transport.Message
}

func (e *Engine) roleTools(eff config.Effective, snap *mcp.Snapshot) (roleTools, error) {
	author, err := e.groupDefs(eff.Preset.Tools)
	if err != nil {
		return roleTools{}, err
	}
	reviewer, err := e.groupDefs(eff.Preset.ReviewerTools)
	if err != nil {
		return roleTools{}, err
	}
	out := roleTools{author: author, reviewer: reviewer}
	if len(eff.Preset.MCPDeferred) == 0 {
		return out, nil
	}
	// The projection runs before the turn's listing, so it counts a line for
	// every pinned tool the roster allows the set.
	var extra []transport.Tool
	if out.authorIndex, extra, err = e.mcpProjectionIndex(eff.Preset, eff.Preset.Tools, snap); err != nil {
		return roleTools{}, err
	}
	out.author = append(out.author, extra...)
	if out.reviewerIndex, extra, err = e.mcpProjectionIndex(eff.Preset, eff.Preset.ReviewerTools, snap); err != nil {
		return roleTools{}, err
	}
	out.reviewer = append(out.reviewer, extra...)
	return out, nil
}

// withAuthorIndex is msgs, a request of the author's set, with the index it is
// projected to carry.
func (r roleTools) withAuthorIndex(msgs []transport.Message) []transport.Message {
	return withProjectedIndex(msgs, r.authorIndex)
}

// withReviewerIndex is msgs, a request of the reviewers' set, with the index
// it is projected to carry.
func (r roleTools) withReviewerIndex(msgs []transport.Message) []transport.Message {
	return withProjectedIndex(msgs, r.reviewerIndex)
}

func withProjectedIndex(msgs []transport.Message, block *transport.Message) []transport.Message {
	if block == nil {
		return msgs
	}
	return insertMCPIndex(msgs, *block)
}

// participantBudgets checks that no id is on a metered endpoint without
// external spending control, and returns each id's budget constants, refusing
// with the first constant an id lacks.
func (e *Engine) participantBudgets(eff config.Effective, ids []string) (map[string]partBudget, error) {
	for _, id := range ids {
		ep := e.endpoint(e.participantConfig(id).Endpoint)
		if ep.DeclaredBilling == "metered" && ep.SpendingControl != "external" {
			err := budgetError(budgetSpendingCeiling)
			err.Participant = strPtr(id)
			return nil, err
		}
	}
	consts := make(map[string]partBudget, len(ids))
	for _, id := range ids {
		pb, missing := e.budgetFor(eff, id)
		if missing != "" {
			err := budgetError(budgetContextUnknown)
			err.Participant = strPtr(id)
			err.Missing = strPtr(missing)
			return nil, err
		}
		consts[id] = pb
	}
	return consts, nil
}

// projectBudget runs the submit-time budget checks and returns the record to
// store on the turn. It computes the first-round projection and reports the
// worst-case projection across all configured rounds, refusing only on the
// first-round projection.
//
// Each projected author and review dispatch carries the definitions the
// preset gives that role; a repair or delivery dispatch carries none. Every
// author, review and repair request, in every round, also carries the
// attachment block of attBytes bytes; a delivery does not. No tool
// calls or results are projected: those attempts are reserved when they are
// dispatched.
//
// A refusal for the context budget carries fits_without_history (v24 delta,
// section 4): whether the same projection for that participant, with no turn
// in the history and everything else equal, is within the limit.
func (e *Engine) projectBudget(eff config.Effective, input string, doc *history.Document, maxRounds, attBytes int, retry *retryTurnContext, pins *mcp.Snapshot) (budgetRecord, error) {
	return e.projectBudgetCharged(eff, input, doc, maxRounds, attBytes, retry, 0, pins)
}

// projectBudgetCharged is projectBudget with the selector's charge counted in
// the first-round projection and so in the check against the turn limit (v11
// delta, section 4, "Evaluating a candidate"). A charge of zero is
// projectBudget.
func (e *Engine) projectBudgetCharged(eff config.Effective, input string, doc *history.Document, maxRounds, attBytes int, retry *retryTurnContext, charge int, pins *mcp.Snapshot) (budgetRecord, error) {
	rec, err := e.projectBudgetProbed(eff, input, doc, maxRounds, attBytes, retry, nil, charge, pins)
	var werr *wire.Error
	if !errors.As(err, &werr) || werr.Code != wire.ErrorCodeBudget || werr.Budget == nil || *werr.Budget != budgetContext || werr.Participant == nil {
		return rec, err
	}
	probe := &historyProbe{over: map[string]bool{}}
	if _, perr := e.projectBudgetProbed(eff, input, nil, maxRounds, attBytes, retry, probe, charge, pins); perr != nil {
		return rec, perr
	}
	fits := !probe.over[*werr.Participant]
	werr.FitsWithoutHistory = &fits
	return rec, err
}

// historyProbe collects, for a projection run over no history, the
// participants one of whose requests does not fit their usable bound. A
// projection given a probe refuses nothing: it records and goes on.
type historyProbe struct {
	over map[string]bool
}

func (e *Engine) projectBudgetProbed(eff config.Effective, input string, doc *history.Document, maxRounds, attBytes int, retry *retryTurnContext, probe *historyProbe, charge int, pins *mcp.Snapshot) (budgetRecord, error) {
	if eff.Preset.Mode == config.ModeDeliberate {
		return e.projectDeliberate(eff, input, doc, attBytes, retry, probe, charge, pins)
	}
	ids := []string{eff.Preset.Author}
	ids = append(ids, eff.Preset.RequiredReviewers...)

	consts, err := e.participantBudgets(eff, ids)
	if err != nil {
		return budgetRecord{}, err
	}

	defs, err := e.roleTools(eff, pins)
	if err != nil {
		return budgetRecord{}, err
	}

	limit := *eff.Budgets.TurnMaxEstimatedTokens
	total := charge

	// fits checks the recipient's admission bound and adds the request's
	// estimate and output bound to the aggregate.
	fits := func(pb partBudget, msgs []transport.Message, toolDefs []transport.Tool, maxOut int) error {
		adm := pb.admissionPlus(msgs, toolDefs, attBytes)
		if !budget.Fits(adm, maxOut, pb.usable()) {
			if probe != nil {
				probe.over[pb.id] = true
				return nil
			}
			err := budgetError(budgetContext)
			err.Participant = strPtr(pb.id)
			err.Admission = i64Ptr(satAdd(adm, maxOut))
			err.Limit = i64Ptr(pb.usable())
			return err
		}
		total = satAdd(total, satAdd(pb.estimatePlus(msgs, toolDefs, attBytes), maxOut))
		return nil
	}

	var deliveryTemplate *prompt.DeliveryInput
	deliveryCost := 0

	author := consts[eff.Preset.Author]
	authorOut := author.maxOutput(*eff.Budgets.AuthorMaxOutputTokens)
	delim := standInDelimiter(doc, input)
	account, err := e.standInAccount(eff)
	if err != nil {
		return budgetRecord{}, err
	}
	authorMsgs, err := prompt.AuthorWithHistory(doc, input, standInReader(delim))
	if err != nil {
		return budgetRecord{}, err
	}
	// A retry turn's author request carries the retry context, priced as sent.
	authorMsgs = retry.applyTo(authorMsgs)
	if err := fits(author, defs.withAuthorIndex(authorMsgs), defs.author, authorOut); err != nil {
		return budgetRecord{}, err
	}

	if eff.Preset.Mode != modeSolo {
		candidate := author.standIn(authorOut)
		review := prompt.ReviewInput{
			Request:       input,
			Candidate:     candidate,
			CandidateHash: standInHash,
			AttemptID:     standInToken,
			Delimiter:     delim,
			History:       doc,
			Account:       account,
		}
		delivery := prompt.DeliveryInput{
			TerminalState:  StateIncomplete,
			TerminalReason: reasonBlock + standInToken,
			CandidateHash:  standInHash,
		}
		for _, id := range eff.Preset.RequiredReviewers {
			rv := consts[id]
			out := rv.maxOutput(*eff.Budgets.ReviewerMaxOutputTokens)
			output := rv.standIn(out)
			msgs, err := prompt.Reviewer(review)
			if err != nil {
				return budgetRecord{}, err
			}
			if err := fits(rv, defs.withReviewerIndex(msgs), defs.reviewer, out); err != nil {
				return budgetRecord{}, err
			}
			repair, err := prompt.Repair(review, output, standInToken)
			if err != nil {
				return budgetRecord{}, err
			}
			if err := fits(rv, repair, nil, out); err != nil {
				return budgetRecord{}, err
			}
			delivery.ReviewerOutputs = append(delivery.ReviewerOutputs, prompt.ReviewerOutput{Participant: id, Output: output})
		}
		deliveryCost = deliveryRecipientsCost(eff, consts, ids, delivery, 0)
		total = satAdd(total, deliveryCost)
		deliveryTemplate = &delivery
	}

	if total > limit && probe == nil {
		err := budgetError(budgetTurn)
		err.Estimated = i64Ptr(total)
		err.Limit = i64Ptr(limit)
		return budgetRecord{}, err
	}

	firstRound := total
	worstCase := firstRound

	// For the worst case across all rounds, add the cost of every permitted
	// revision round, from the revision prompt builders over the turn's real
	// history. See revisionRoundCost for what a round is assumed to carry.
	if eff.Preset.Mode != modeSolo {
		for round := 1; round <= maxRounds; round++ {
			cost, err := revisionRoundCost(eff, consts, defs, input, doc, delim, account, round, attBytes)
			if err != nil {
				return budgetRecord{}, err
			}
			worstCase = satAdd(worstCase, cost)
		}
		// The one terminal delivery carries every block of the turn: up to
		// one per required reviewer per round, round zero included. It
		// replaces the block-free delivery the first-round figure prices.
		if maxRounds > 0 && deliveryTemplate != nil {
			full := deliveryRecipientsCost(eff, consts, ids, *deliveryTemplate, maxRounds+1)
			worstCase = satAdd(worstCase-deliveryCost, full)
		}
	}

	return budgetRecord{Projected: firstRound, WorstCaseProjected: worstCase, Limit: limit}, nil
}

// deliveryRecipientsCost is the estimate plus output bound of the terminal
// delivery summed over every recipient, with blocksPerReviewer stand-in blocks
// for each required reviewer in the delivery.
func deliveryRecipientsCost(eff config.Effective, consts map[string]partBudget, ids []string, delivery prompt.DeliveryInput, blocksPerReviewer int) int {
	delivery.OpenBlocks = nil
	for _, id := range eff.Preset.RequiredReviewers {
		rv := consts[id]
		out := rv.maxOutput(*eff.Budgets.ReviewerMaxOutputTokens)
		for i := 0; i < blocksPerReviewer; i++ {
			delivery.OpenBlocks = append(delivery.OpenBlocks, prompt.OpenBlock{
				BlockID:  longBlockID(rv, out, id, i),
				State:    "open",
				Severity: "SEVERE",
				Evidence: "x",
				Remedy:   "x",
			})
		}
	}
	msgs := prompt.Delivery(delivery)
	total := 0
	for _, id := range ids {
		pb := consts[id]
		out := pb.maxOutput(*eff.Budgets.DeliveryMaxTokens)
		total = satAdd(total, satAdd(pb.estimate(msgs, nil), out))
	}
	return total
}

// longBlockID is a block_id that spends a verdict's whole output bound. The
// verdict parser puts no length limit on block_id, and the revision prompts
// render it three times (both fences and the Block ID line) against once for
// evidence or remedy, so an ID-heavy block is the largest a verdict can make.
// The participant and index keep the IDs distinct.
func longBlockID(rv partBudget, out int, participant string, i int) string {
	return fmt.Sprintf("%s-%d-%s", participant, i, rv.standIn(out))
}

// revisionRoundCost is the most the round-th revision round (1-based) can add
// to the turn's charge: the author's revision with its output bound, and each
// required reviewer's review and one repair, all built by the revision prompt
// builders over the turn's history. The revision and each review carry their
// role's definitions; a repair carries none.
//
// The candidate and every reviewer output are as long as their output bounds
// allow. A reviewer's output bound caps the block text one verdict can open,
// and a block it does not withdraw stays open, so by round N a reviewer may
// hold N verdicts' worth of open blocks: N blocks, each carrying one output
// bound of text between its evidence and remedy. Each of those requests also
// carries the attachment block of attBytes bytes. delim is the stand-in
// delimiter, one that does not occur in doc or input. Each review and repair
// carries the stand-in account.
func revisionRoundCost(eff config.Effective, consts map[string]partBudget, defs roleTools, input string, doc *history.Document, delim string, account *prompt.AuthorToolsAccount, round, attBytes int) (int, error) {
	if doc == nil {
		doc = history.New()
	}
	author := consts[eff.Preset.Author]
	authorOut := author.maxOutput(*eff.Budgets.AuthorMaxOutputTokens)
	candidate := author.standIn(authorOut)

	feedback := make([]prompt.RevisionFeedback, len(eff.Preset.RequiredReviewers))
	for i, id := range eff.Preset.RequiredReviewers {
		rv := consts[id]
		feedback[i] = prompt.RevisionFeedback{Output: rv.standIn(rv.maxOutput(*eff.Budgets.ReviewerMaxOutputTokens))}
	}
	msgs, err := prompt.AuthorRevision(prompt.AuthorRevisionInput{
		Input:             input,
		PreviousCandidate: candidate,
		ReviewerFeedback:  feedback,
		Delimiter:         delim,
		HistoryDoc:        doc,
	})
	if err != nil {
		return 0, err
	}
	total := satAdd(author.estimatePlus(defs.withAuthorIndex(msgs), defs.author, attBytes), authorOut)

	for _, id := range eff.Preset.RequiredReviewers {
		rv := consts[id]
		out := rv.maxOutput(*eff.Budgets.ReviewerMaxOutputTokens)
		open := make([]prompt.OpenBlockForRevision, round)
		for i := range open {
			open[i] = prompt.OpenBlockForRevision{
				BlockID:  longBlockID(rv, out, id, i),
				Severity: "SEVERE",
				Evidence: "x",
				Remedy:   "x",
			}
		}
		in := prompt.ReviewerRevisionInput{
			Request:       input,
			Candidate:     candidate,
			CandidateHash: standInHash,
			OpenBlocks:    open,
			AttemptID:     standInToken,
			Delimiter:     delim,
			Round:         round,
			HistoryDoc:    doc,
			Account:       account,
		}
		review, err := prompt.ReviewerRevision(in)
		if err != nil {
			return 0, err
		}
		total = satAdd(total, satAdd(rv.estimatePlus(defs.withReviewerIndex(review), defs.reviewer, attBytes), out))
		repair, err := prompt.RepairRevision(in, rv.standIn(out), standInToken)
		if err != nil {
			return 0, err
		}
		total = satAdd(total, satAdd(rv.estimatePlus(repair, nil, attBytes), out))
	}
	return total, nil
}

func satAdd(a, b int) int {
	const maxInt = int(^uint(0) >> 1)
	if a > maxInt-b {
		return maxInt
	}
	return a + b
}

// reserve is the dispatch check. Inside the Tx that begins the attempt it
// checks the real request, its messages and the tool definitions defs sent
// with them, against the recipient's usable bound, then adds the request's
// estimate and output bound to the turn's running total and writes it, or
// returns a *budgetRefusal. It returns the request's estimate. msgs and defs
// are the values the caller places in the request's Messages and Tools.
func (e *Engine) reserve(tx *journal.Tx, t *openTurn, id string, msgs []transport.Message, defs []transport.Tool, maxOut int) (int, error) {
	pb, missing := e.budgetFor(t.eff, id)
	if missing != "" {
		return 0, fmt.Errorf("engine: participant %q lacks %s", id, missing)
	}
	return reserveWith(tx, t, pb, msgs, defs, maxOut)
}

// reserveWith is reserve for an identity whose constants are already known.
func reserveWith(tx *journal.Tx, t *openTurn, pb partBudget, msgs []transport.Message, defs []transport.Tool, maxOut int) (int, error) {
	id := pb.id
	adm := pb.admission(msgs, defs)
	if !budget.Fits(adm, maxOut, pb.usable()) {
		return 0, &budgetRefusal{kind: budgetContext, participant: id, admission: satAdd(adm, maxOut), limit: pb.usable()}
	}
	est := pb.estimate(msgs, defs)

	turn, err := tx.GetTurn(t.id)
	if err != nil {
		return 0, err
	}
	rec, ok, err := readBudget(turn)
	if err != nil {
		return 0, err
	}
	if !ok {
		return est, nil
	}
	reservation := satAdd(est, maxOut)
	next := satAdd(rec.Charged, reservation)
	if rec.Exhausted || next > rec.Limit {
		return 0, &budgetRefusal{kind: budgetTurn, estimated: next, limit: rec.Limit}
	}
	rec.Reserved = satAdd(rec.Reserved, reservation)
	rec.Charged = next
	return est, writeBudget(tx, t.id, rec)
}

// sendCharge is what a send is charged for its result (v10 section 2,
// "Reservations"). accepted is false for a quarantined result, which is never
// refunded. A result that is not a failure, and a failure that carries no
// class, keep v4's reading: the reported usage, or the reservation when none
// was reported.
func sendCharge(f *failure, usage *transport.Usage, reservation int, accepted bool) int {
	reported := 0
	if usage != nil {
		reported = satAdd(usage.Prompt, usage.Completion)
	}
	atLeast := max(reservation, reported)
	if !accepted {
		return atLeast
	}
	if f != nil {
		switch f.class {
		case transport.FailureClassServerFault, transport.FailureClassBadResponse, transport.FailureClassUncertain:
			return atLeast
		case transport.FailureClassLocal, transport.FailureClassUnreachable, transport.FailureClassThrottled,
			transport.FailureClassQuota, transport.FailureClassRejectedConfig, transport.FailureClassRejectedRequest:
			return reported
		case transport.FailureClassNone:
			if f.hold {
				return atLeast
			}
		}
	}
	if usage == nil {
		return reservation
	}
	return reported
}

// settle settles the attempt's latest send in the Tx that records its result:
// the send's dispatch row gets its charge and usage, and the turn's running
// total moves from the send's reservation to the charge. A send already
// settled is only raised, to max(charge, reported), and never lowered, so a
// late result applied twice changes nothing. Budget exhaustion is handled in
// the same Tx. It reports whether the attempt's prompt exceeded its estimate,
// for the caller to mark once the Tx has committed.
func (e *Engine) settle(tx *journal.Tx, emit hub.Emit, turnID, attemptID string, usage *transport.Usage, accepted bool, f *failure) (exceeded bool, err error) {
	attempt, err := tx.GetAttempt(attemptID)
	if err != nil {
		return false, err
	}
	turn, err := tx.GetTurn(turnID)
	if err != nil {
		return false, err
	}
	rec, hasBudget, err := readBudget(turn)
	if err != nil {
		return false, err
	}

	est, reservation := 0, 0
	if attempt.EstimatedPromptTokens != nil {
		est = *attempt.EstimatedPromptTokens
		reservation = est
	}
	if attempt.MaxOutputTokens != nil {
		reservation = satAdd(reservation, *attempt.MaxOutputTokens)
	}
	index := 0
	if attempt.RetryCount != nil {
		index = *attempt.RetryCount
	}
	d, found, err := tx.GetDispatch(attemptID, index)
	if err != nil {
		return false, err
	}
	if found && d.ReservedTokens != nil {
		reservation = int(*d.ReservedTokens)
	}

	// before is what the turn's total holds for this send: its reservation
	// until it is settled, then its charge. A late result for a settled send
	// only raises it, to max(charge, reported); one that does not changes
	// nothing.
	before := reservation
	settled := found && d.Settlement != nil
	charge := sendCharge(f, usage, reservation, accepted)
	if settled {
		before = int(*d.Settlement)
		if usage == nil || satAdd(usage.Prompt, usage.Completion) <= before {
			return false, nil
		}
		charge = satAdd(usage.Prompt, usage.Completion)
	}
	var up, uc, cacheRead, cacheWrite *int64
	if usage != nil {
		up, uc = i64Ptr(usage.Prompt), i64Ptr(usage.Completion)
		cacheRead, cacheWrite = usage.CacheRead, usage.CacheWrite
		if usage.Prompt > est {
			exceeded = true
			if err := emit(turnID, wire.EventKindBudgetEstimateExceeded, wire.EvBudgetEstimateExceeded{
				TurnID:    turnID,
				AttemptID: attemptID,
				Estimated: int64(est),
				Reported:  int64(usage.Prompt),
			}); err != nil {
				return false, err
			}
		}
	}
	if found {
		if _, err := tx.SettleDispatchWithCache(attemptID, index, int64(charge), up, uc, cacheRead, cacheWrite); err != nil {
			return false, err
		}
	}
	if !hasBudget {
		return exceeded, nil
	}
	if !settled {
		rec.Reserved -= reservation
		if rec.Reserved < 0 {
			rec.Reserved = 0
		}
	}
	rec.Charged = max(satAdd(rec.Charged-before, charge), 0)
	// A selecting turn runs under an interim limit: exhaustion is judged when
	// it leaves selecting, against the chosen preset's (v11 delta, section 4).
	if !rec.Exhausted && rec.Charged > rec.Limit && turn.Preset != "" {
		rec.Exhausted = true
		if err := emit(turnID, wire.EventKindBudgetExhausted, wire.EvBudgetExhausted{
			TurnID:  turnID,
			Charged: int64(rec.Charged),
			Limit:   int64(rec.Limit),
		}); err != nil {
			return false, err
		}
	}
	return exceeded, writeBudget(tx, turnID, rec)
}

// markExceeded records that the participant's estimate was exceeded; Status
// reports it for the rest of the run. e.mu is held.
func (e *Engine) markExceeded(id string) {
	if e.exceeded == nil {
		e.exceeded = map[string]bool{}
	}
	e.exceeded[id] = true
}

// asRefusal reports whether err is a refused dispatch.
func asRefusal(err error) (*budgetRefusal, bool) {
	var r *budgetRefusal
	if errors.As(err, &r) {
		return r, true
	}
	return nil, false
}

// finishBudget ends the turn for a refused dispatch: the budget event and the
// terminal path in one Tx. e.mu is held.
func (e *Engine) finishBudget(t *openTurn, r *budgetRefusal) {
	e.launchCancels(e.endLocked(t, StateIncomplete, r.reason(), func(tx *journal.Tx, emit hub.Emit) error {
		return emit(t.id, wire.EventKindBudget, r.event(t.id))
	}))
}

// settleQuarantined stores the usage of a quarantined result and charges it,
// and records the cooldown the result requires.
func (e *Engine) settleQuarantined(tx *journal.Tx, emit hub.Emit, turnID, attemptID string, res transport.CompleteResult, fail *failure) (bool, error) {
	if fail != nil && fail.class != transport.FailureClassNone {
		if err := recordSendResult(tx, attemptID, fail); err != nil {
			return false, err
		}
	}
	if err := e.recordCooldownIn(tx, emit, attemptID, cooldownOf(res, fail), nil); err != nil {
		return false, err
	}
	if err := e.recordHealthIn(tx, emit, attemptID, res, fail); err != nil {
		return false, err
	}
	if res.Usage != nil {
		if err := tx.SetAttemptUsageWithCache(attemptID, res.Usage.Prompt, res.Usage.Completion, res.Usage.CacheRead, res.Usage.CacheWrite); err != nil {
			return false, err
		}
	}
	exceeded, err := e.settle(tx, emit, turnID, attemptID, res.Usage, false, fail)
	if err != nil {
		return false, err
	}
	return exceeded, e.releaseLateIn(tx, emit, attemptID, res)
}

// standInDelimiter is a stand-in delimiter, as long as a real one, that occurs
// in neither the included history nor any of texts, so no content, an effect
// result included, can make a projection fail on a delimiter collision. Only
// its length matters to the projection. Each candidate is drawn from a hash
// of all that content and a counter, so content cannot be written to hold it:
// the first candidate collides only by chance, and the loop ends.
func standInDelimiter(doc *history.Document, texts ...string) string {
	var hist []byte
	if doc != nil {
		hist = doc.Bytes()
	}
	h := sha256.New()
	field := func(b []byte) {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(b))))
		h.Write(b)
	}
	field(hist)
	for _, t := range texts {
		field([]byte(t))
	}
	seed := h.Sum(nil)
	for i := uint64(0); ; i++ {
		sum := sha256.Sum256(binary.BigEndian.AppendUint64(slices.Clone(seed), i))
		d := hex.EncodeToString(sum[:16])
		if !bytes.Contains(hist, []byte(d)) && !slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(s, d) }) {
			return d
		}
	}
}

// standInReader supplies the random bytes of a projected prompt's delimiters:
// every delimiter drawn from it is delim, so a projection whose content does
// not hold delim never meets a collision, however many it draws.
func standInReader(delim string) fixedReader {
	b, _ := hex.DecodeString(delim)
	return fixedReader(b)
}

// fixedReader repeats its bytes from the start on every read.
type fixedReader []byte

func (r fixedReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r[i%len(r)]
	}
	return len(p), nil
}

// projectDeliberate is projectBudget for a deliberate preset. It builds every
// phase's prompts with the real builders over stand-ins: a proposal and a
// critique for each proposer, the integration and its repair, each required
// reviewer's review and its repair, and the deliveries. Each prompt must fit
// its recipient's usable bound, naming the participant and the phase
// otherwise, and the sum must fit the turn limit. As in review mode only the
// first round is refused; no revision round is priced.
//
// Proposal, critique and review requests carry the definitions the preset's
// reviewer_tools gives; integration carries those of tools; a repair or a
// delivery carries none.
func (e *Engine) projectDeliberate(eff config.Effective, input string, doc *history.Document, attBytes int, retry *retryTurnContext, probe *historyProbe, charge int, pins *mcp.Snapshot) (budgetRecord, error) {
	proposers := eff.Preset.DeliberateProposers()
	integrator := eff.Preset.DeliberateIntegrator()
	reviewers := eff.Preset.EffectiveRequiredReviewers()
	ids := slices.Clone(proposers)
	for _, id := range append([]string{integrator}, reviewers...) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	consts, err := e.participantBudgets(eff, ids)
	if err != nil {
		return budgetRecord{}, err
	}
	defs, err := e.roleTools(eff, pins)
	if err != nil {
		return budgetRecord{}, err
	}

	limit := *eff.Budgets.TurnMaxEstimatedTokens
	total := charge
	var phases []wire.PhaseEstimate

	// extra is the attachment block a request of the phase carries: every
	// phase but the deliveries.
	fits := func(phase string, pb partBudget, msgs []transport.Message, toolDefs []transport.Tool, maxOut, extra int) error {
		adm := pb.admissionPlus(msgs, toolDefs, extra)
		if !budget.Fits(adm, maxOut, pb.usable()) {
			if probe != nil {
				probe.over[pb.id] = true
				return nil
			}
			err := budgetError(budgetContext)
			err.Participant = strPtr(pb.id)
			err.Phase = strPtr(phase)
			err.Admission = i64Ptr(satAdd(adm, maxOut))
			err.Limit = i64Ptr(pb.usable())
			return err
		}
		est := pb.estimatePlus(msgs, toolDefs, extra)
		total = satAdd(total, satAdd(est, maxOut))
		phases = append(phases, wire.PhaseEstimate{Phase: phase, Participant: pb.id, EstimatedTokens: int64(est), MaxOutputTokens: int64(maxOut)})
		return nil
	}

	delim := standInDelimiter(doc, input)
	rnd := standInReader(delim)
	account, err := e.standInAccount(eff)
	if err != nil {
		return budgetRecord{}, err
	}
	proposals := make([]string, len(proposers))
	critiques := make([]string, len(proposers))
	for i, id := range proposers {
		proposals[i] = consts[id].proposalStandIn(eff)
		critiques[i] = consts[id].critiqueStandIn(eff)
	}

	for _, id := range proposers {
		pb := consts[id]
		pm, err := prompt.Proposal(doc, input, rnd)
		if err != nil {
			return budgetRecord{}, err
		}
		// Each proposer's request carries the retry context; no other does.
		pm = retry.applyTo(pm)
		if err := fits(phaseProposal, pb, defs.withReviewerIndex(pm), defs.reviewer, pb.proposerOutput(eff), attBytes); err != nil {
			return budgetRecord{}, err
		}
	}
	for i, id := range proposers {
		pb := consts[id]
		msgs, err := prompt.Critique(doc, input, proposals, i, rnd)
		if err != nil {
			return budgetRecord{}, err
		}
		if err := fits(phaseCritique, pb, defs.withReviewerIndex(msgs), defs.reviewer, pb.critiqueOutput(eff), attBytes); err != nil {
			return budgetRecord{}, err
		}
	}

	ib := consts[integrator]
	intOut := ib.integratorOutput(eff)
	result := ib.candidateStandIn(eff)
	msgs, err := prompt.Integration(doc, input, proposals, critiques, slices.Index(proposers, integrator), rnd)
	if err != nil {
		return budgetRecord{}, err
	}
	if err := fits(phaseIntegration, ib, defs.withAuthorIndex(msgs), defs.author, intOut, attBytes); err != nil {
		return budgetRecord{}, err
	}
	if err := fits(phaseIntegrationRepair, ib, prompt.IntegrationRepair(msgs, result), nil, intOut, attBytes); err != nil {
		return budgetRecord{}, err
	}

	// The candidate and its disposition share the integrator's one bound.
	half := len(result) / 2
	candidate, disposition := result[:half], result[half:]
	base := prompt.ReviewInput{
		Request:       input,
		Candidate:     candidate,
		CandidateHash: standInHash,
		AttemptID:     standInToken,
		Delimiter:     delim,
		History:       doc,
		Account:       account,
	}
	delivery := prompt.DeliveryInput{
		TerminalState:  StateIncomplete,
		TerminalReason: reasonBlock + standInToken,
		CandidateHash:  standInHash,
	}
	for _, id := range reviewers {
		rv := consts[id]
		out := rv.maxOutput(*eff.Budgets.ReviewerMaxOutputTokens)
		output := rv.standIn(out)
		own := slices.Index(proposers, id)
		msgs, err := prompt.DeliberateReview(base, proposals, critiques, disposition, own, rnd)
		if err != nil {
			return budgetRecord{}, err
		}
		if err := fits(phaseReview, rv, defs.withReviewerIndex(msgs), defs.reviewer, out, attBytes); err != nil {
			return budgetRecord{}, err
		}
		repair, err := prompt.Repair(base, output, standInToken)
		if err != nil {
			return budgetRecord{}, err
		}
		// The repair carries the deliberate review's user message and, as
		// a real one does, v8's paragraph.
		repair[1].Content = msgs[1].Content
		repair[0].Content += "\n\n" + prompt.DeliberateAuthorToolsNote
		if err := fits(phaseReviewRepair, rv, repair, nil, out, attBytes); err != nil {
			return budgetRecord{}, err
		}
		delivery.ReviewerOutputs = append(delivery.ReviewerOutputs, prompt.ReviewerOutput{Participant: id, Output: output})
	}

	// Each recipient's delivery carries a block-free delivery; the deliveries
	// go to every participant of the turn.
	dmsgs := prompt.Delivery(delivery)
	for _, id := range ids {
		pb := consts[id]
		out := pb.maxOutput(*eff.Budgets.DeliveryMaxTokens)
		if err := fits(phaseDelivery, pb, dmsgs, nil, out, 0); err != nil {
			return budgetRecord{}, err
		}
	}

	if total > limit && probe == nil {
		err := budgetError(budgetTurn)
		err.Estimated = i64Ptr(total)
		err.Limit = i64Ptr(limit)
		return budgetRecord{}, err
	}
	return budgetRecord{Projected: total, WorstCaseProjected: total, Limit: limit, Phases: phases}, nil
}

// standInAccount is the account every projected request that carries a
// candidate holds (v5 addendum 1, section 6): the author's granted set from
// the frozen roster and the effective settings, each tool on the longest line
// it could take, under the header that makes the body longest, with the
// widest counts and calls figures, limit not-reached and allowance
// not-exhausted, the longer value. A preset that grants
// the author nothing gives the empty account, which the request carries too.
func (e *Engine) standInAccount(eff config.Effective) (*prompt.AuthorToolsAccount, error) {
	granted, err := e.grantedToolsOf(eff.Preset.Tools)
	if err != nil {
		return nil, err
	}
	longestCode := ""
	for _, c := range prompt.AccountReasonCodes {
		if len(c) > len(longestCode) {
			longestCode = c
		}
	}
	// A provider name carries the tool's index in the author's mapping and
	// up to 40 bytes of the tool's name. The mapping holds every MCP tool the
	// author holds in any role: in a deliberate preset the integrator's
	// reviewer tools too, so an index can pass the count of granted tools.
	maxIndex := 0
	if e.roster != nil {
		author := eff.Preset.Author
		if eff.Preset.Mode == config.ModeDeliberate {
			author = eff.Preset.Integrator
		}
		maxIndex = max(0, len(mcpGrantsOf(e.roster, mcpRoleSets(eff.Preset, author)))-1)
	}
	// Each tool takes the placement that gives it the longest line, offered or
	// under a code; the tools that gain most from being offered are offered
	// first, and every count of offered tools and every split of the rest
	// between withdrawn and withheld that changes a count's digits is tried,
	// so the body is the longest any placement of the granted set could give.
	// A line's length is what it adds to the empty body, whose counts are as
	// wide as a list of one's.
	bound := e.maxCallsPerTurn()
	empty, err := prompt.RenderAuthorTools(prompt.AuthorToolsAccount{})
	if err != nil {
		return nil, err
	}
	type option struct {
		offered, reasoned prompt.AccountTool
		on, off           int
	}
	options := make([]option, 0, len(granted))
	for _, g := range granted {
		tool := accountToolOf(g)
		reasoned := prompt.AccountTool{Name: tool.Name, Server: tool.Server, Tool: tool.Tool, Reason: longestCode}
		if tool.Server != "" {
			tool.ProviderName = "mcp_" + strconv.Itoa(maxIndex) + "_" + strings.Repeat("a", min(40, len(tool.Tool)))
		}
		on, err := prompt.RenderAuthorTools(prompt.AuthorToolsAccount{Offered: []prompt.AccountTool{tool}})
		if err != nil {
			return nil, err
		}
		if tool.Server != "" && eff.Preset.MCPDeferredServer(tool.Server) {
			// A tool of a server the preset defers could be listed `by-index`
			// in place of its provider name: it takes the longer line.
			byIndex := prompt.AccountTool{Server: tool.Server, Tool: tool.Tool, ByIndex: true}
			alt, err := prompt.RenderAuthorTools(prompt.AuthorToolsAccount{Offered: []prompt.AccountTool{byIndex}})
			if err != nil {
				return nil, err
			}
			if len(alt) > len(on) {
				tool, on = byIndex, alt
			}
		}
		off, err := prompt.RenderAuthorTools(prompt.AuthorToolsAccount{Withdrawn: []prompt.AccountTool{reasoned}})
		if err != nil {
			return nil, err
		}
		options = append(options, option{offered: tool, reasoned: reasoned, on: len(on) - len(empty), off: len(off) - len(empty)})
	}
	slices.SortStableFunc(options, func(a, b option) int { return (b.on - b.off) - (a.on - a.off) })
	digits := func(n int) int { return len(strconv.Itoa(n)) }
	lines := 0
	for _, o := range options {
		lines += o.off
	}
	bestK, bestW, bestLen := 0, 0, -1
	for k := 0; k <= len(options); k++ {
		if k > 0 {
			lines += options[k-1].on - options[k-1].off
		}
		rest := len(options) - k
		widths := []int{0, rest}
		for p := 1; p <= rest; p *= 10 {
			widths = append(widths, p, rest-p)
		}
		// Ties keep the first, so the stand-in is the same on every run.
		slices.Sort(widths)
		for _, w := range widths {
			if n := lines + digits(k) + digits(w) + digits(rest-w); n > bestLen {
				bestK, bestW, bestLen = k, w, n
			}
		}
	}
	best := &prompt.AuthorToolsAccount{Calls: bound, Bound: bound}
	for i, o := range options {
		switch {
		case i < bestK:
			best.Offered = append(best.Offered, o.offered)
		case i < bestK+bestW:
			best.Withdrawn = append(best.Withdrawn, o.reasoned)
		default:
			best.Withheld = append(best.Withheld, o.reasoned)
		}
	}
	return best, nil
}
