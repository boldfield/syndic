package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// openTurn is the in-memory cache of the one turn that is not yet terminal.
type openTurn struct {
	id              string
	mode            string
	author          string
	input           string
	history         *history.Document   // frozen at submit; no turns when none
	contextHash     string              // hash of the frozen history; empty when none
	attachmentBytes int                 // length of the attachment block every request carries; zero for none
	attachments     []prompt.Attachment // the stored attachments, ascending by path; every request of the turn carries them
	retryContext    *retryTurnContext   // a retry turn's two messages, built once at submit; nil for any other turn
	eff             config.Effective
	attemptDeadline time.Duration
	turnDeadline    time.Time
	// sandboxState and optOutNotApplied are the turn's recorded sandbox state
	// (v26 delta, section 4), fixed at submit.
	sandboxState     string
	optOutNotApplied bool

	// Timers and in-flight attempts, owned by Engine.mu.
	stopTurn    func() bool
	stopTick    func() bool
	stopAttempt map[string]func() bool
	pending     map[string]time.Time // attempt id to its deadline
	// waking maps a waiting attempt to the channel its wait selects on; the
	// turn's end closes it so the attempt ends without waiting for its time.
	waking map[string]chan struct{}
	// waitEnded holds the waiting attempts the checks before a retry ended
	// while their turn stayed open: their result is a superseded one.
	waitEnded map[string]bool

	reviewersBegun int
	// excused maps each reviewer left out of the current round to its cause
	// (v10 delta section 5); cleared with the round. Owned by Engine.mu.
	excused map[string]string

	// execTurn is the turn's self-test before its first command; nil until
	// then. Owned by Engine.mu.
	execTurn *execTurn
	// execCalls counts each participant's bash calls against tools.exec
	// max_calls (the author, per turn) and max_reviewer_calls (a reviewer,
	// per round). submitTime is the modification time of every file in a
	// command's scratch directory.
	execCalls  map[string]int
	submitTime time.Time
	// mcpCalls counts each participant's MCP calls against mcp.max_calls
	// (the author, per turn) and mcp.max_reviewer_calls (anyone else, per
	// round). Owned by Engine.mu.
	mcpCalls map[string]int
	// effects is the turn's staged effects in call order and effectSeq the
	// number of ids issued, so that an id is never reused. Owned by
	// Engine.mu.
	effects   []stagedEffect
	effectSeq int
	// endCh is closed when the turn reaches a terminal state, so that a
	// running command is terminated; endClosed says it has been. Owned by
	// Engine.mu.
	endCh     chan struct{}
	endClosed bool

	// The pin file as read at submit, fixed for the turn, and what the turn
	// offers from it; mcp is set once by prepareMCPTurn.
	mcpPins    *mcp.Snapshot
	mcpPinHash string
	mcpPinErr  error
	mcp        *mcpTurn

	// Proposal-phase state of a deliberate turn, owned by Engine.mu.
	// proposals holds each accepted proposal's text in roster order and
	// proposalAttempts maps each proposal attempt to its proposer.
	proposers        []string
	proposals        []string
	proposalsDone    int
	proposalAttempts map[string]string

	// Critique-phase state, as the proposal phase's.
	critiques        []string
	critiquesDone    int
	critiqueAttempts map[string]string

	// disposition is the current candidate's disposition and deliberateReviews
	// each reviewer's first-round user message, kept for its repair.
	disposition       string
	deliberateReviews map[string]string

	// integrationAttempt is the integrator's attempt id.
	integrationAttempt string
	// integrationRepair is set when an integration attempt's result was
	// malformed and its one repair is next to be dispatched.
	integrationRepair *integrationRepair

	// Review state, owned by Engine.mu.
	required      []string
	candidate     string
	candidateHash string
	// account is the completed account of the author's tools for the current
	// candidate, read from its journal row at the freeze; nil when the
	// candidate has none (v5 addendum 1, section 3).
	account  *prompt.AuthorToolsAccount
	approved map[string]bool
	// outputs is the Text of each accepted reviewer attempt of the current
	// candidate, by attempt id, for the terminal delivery.
	outputs map[string]string

	// Revision state, owned by Engine.mu. round is the round of the current
	// candidate, 0 for the first; maxRounds is the limit in force for the turn.
	// results holds each required reviewer's accepted verdict on the current
	// candidate and is replaced when a revision is frozen.
	round       int
	maxRounds   int
	candidateID string
	// frozenVersion is the snapshot version the current candidate was
	// frozen on.
	frozenVersion int
	changeLines   []string
	// pkt is the change-set diffs and author evidence the current
	// candidate's reviewers receive, set when a reviewer is dispatched.
	pkt      reviewerPacket
	revising bool
	results  map[string]reviewResult

	// Tool state, owned by Engine.mu. workspace is the conversation's
	// workspace root, empty when it has none, in which case no file tool is
	// offered. toolCallsUsed counts the author's calls that counted against
	// tools.max_calls_per_turn; toolLimited is set once the author has been
	// dispatched without definitions because the bound was reached.
	workspace     string
	toolCallsUsed int
	toolLimited   bool
	// allowanceLimited is set once the author of the current loop was limited
	// because its allowance ran out, whichever statement it was then sent.
	allowanceLimited bool
	// authorIndex is the index message withMCPIndex placed in the author's
	// latest request, nil when it placed none. The cross-check reads the
	// index from it, never from text that only looks like one.
	authorIndex *transport.Message
	// screener applies the pre-send checks to the turn's web queries; its
	// canary corpus holds every file-derived byte sequence the turn has
	// carried to the model, seeded from the history at submit and fed by
	// each file-tool effect. It is safe for concurrent use.
	screener *tools.URLScreener
	// selecting is set while the turn has no preset yet (v11 delta, section
	// 4); conversationID and submissionID are what leaving it needs.
	selecting      *selection
	conversationID string
	submissionID   string
	// reviewerCalls counts each reviewer's calls in the current round against
	// tools.max_reviewer_calls.
	reviewerCalls map[string]int

	// delivering is set once the turn has ended and its terminal deliveries
	// are handed to the scheduler. They run after the turn has left the
	// registry.
	// schedulingDeliveries is set while deliverTerminal hands them over, one
	// recipient after another: a delivery that ends on the spot during that
	// loop must not unregister the turn while later recipients are still to
	// be scheduled.
	delivering           bool
	schedulingDeliveries bool
	deliveryState        string
}

// admitRoster is set by tests only: it lets Submit admit as many open turns
// as the roster's engine.max_open_turns allows, so a test can hold two turns
// open before CT-16 makes that the admission rule.
var admitRoster bool

// admitLimit is the number of open turns Submit admits: one, or the roster's
// engine.max_open_turns under admitRoster. e.mu is held.
func (e *Engine) admitLimit() int {
	if admitRoster && e.roster != nil {
		return e.roster.Engine.EffectiveMaxOpenTurns()
	}
	return 1
}

// submissionHash is the SHA-256 over the canonical JSON of the request
// members that define a submission, as sent. The struct's field order is the
// sorted key order.
func submissionHash(req wire.SubmitRequest) (string, error) {
	body, err := json.Marshal(struct {
		AllowProvisional *bool   `json:"allow_provisional"`
		ContextFromTurn  *string `json:"context_from_turn"`
		ConversationID   *string `json:"conversation_id"`
		Input            string  `json:"input"`
		MaxRounds        *int    `json:"max_rounds"`
		Preset           *string `json:"preset"`
		QuickProfile     *string `json:"quick_profile"`
		Workspace        string  `json:"workspace"`
		// Attachments is omitted when empty, so a request without them hashes
		// as it did before the member existed.
		Attachments []string `json:"attachments,omitempty"`
		// RetryOf is omitted when empty, for the same reason.
		RetryOf string `json:"retry_of,omitempty"`
		// RequireManifestHash is omitted when absent (nil), for the same reason; an
		// explicit empty string is present and is hashed.
		RequireManifestHash *string `json:"require_manifest_hash,omitempty"`
		// Select is omitted when false, for the same reason: a submit without
		// it hashes as before, and one with it never matches such a hash.
		Select bool `json:"select,omitempty"`
		// RequireTip is omitted when absent (nil), for the same reason; an
		// explicit empty string is present and is hashed (v28 delta, section 1).
		RequireTip *string `json:"require_tip,omitempty"`
	}{req.AllowProvisional, req.ContextFromTurn, req.ConversationID, req.Input, req.MaxRounds, req.Preset, req.QuickProfile, req.Workspace, req.Attachments, req.RetryOf, req.RequireManifestHash, req.Select, req.RequireTip})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// revisionLimits returns the round limit a turn runs with when the client
// names none, and the ceiling the client's value is held to, from the resolved
// revision settings. A solo turn has no loop.
func revisionLimits(eff config.Effective) (maxRounds, ceiling int) {
	maxRounds, ceiling = defaultMaxRounds, defaultMaxRoundsCeiling
	if eff.Revision.MaxRounds != nil {
		maxRounds = *eff.Revision.MaxRounds
	}
	if eff.Revision.MaxRoundsCeiling != nil {
		ceiling = *eff.Revision.MaxRoundsCeiling
	}
	return maxRounds, ceiling
}

func strPtr(s string) *string { return &s }

func refusal(code string) *wire.Error { return &wire.Error{Code: code} }

func findParticipant(participants []config.Participant, id string) *config.Participant {
	for i := range participants {
		if participants[i].ID == id {
			return &participants[i]
		}
	}
	return nil
}

// Submit admits a turn, or refuses it with a *wire.Error. A refused
// submission writes nothing.
func (e *Engine) Submit(req wire.SubmitRequest) (wire.SubmitReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.started {
		if e.runState == "probing" {
			return wire.SubmitReply{}, refusal(wire.ErrorCodeProbing)
		}
		return wire.SubmitReply{}, errors.New("engine: not started")
	}

	if req.SubmissionID == "" {
		bad := refusal(wire.ErrorCodeBadRequest)
		bad.Detail = strPtr("submission_id_required")
		return wire.SubmitReply{}, bad
	}
	if req.RequireTipFault {
		bad := refusal(wire.ErrorCodeBadRequest)
		bad.Detail = strPtr(wire.DetailRequireTip)
		return wire.SubmitReply{}, bad
	}
	hash, err := submissionHash(req)
	if err != nil {
		return wire.SubmitReply{}, err
	}
	prior, found, err := e.store.FindSubmission(req.SubmissionID)
	if err != nil {
		return wire.SubmitReply{}, err
	}
	if found {
		same := prior.SubmissionHash == hash
		if !same {
			if same, err = replaysLegacy(req, prior.SubmissionHash); err != nil {
				return wire.SubmitReply{}, err
			}
		}
		if !same {
			conflict := refusal(wire.ErrorCodeSubmissionConflict)
			conflict.TurnID = strPtr(prior.ID)
			return wire.SubmitReply{}, conflict
		}
		// The sandbox members come from the turn's two columns alone, never
		// from the roster or the conversation as they stand now.
		sandboxMember, notApplied := sandboxReplyMembers(prior.SandboxState, prior.OptOutNotApplied)
		reply := wire.SubmitReply{TurnID: prior.ID, Preset: prior.Preset, ConversationID: prior.ConversationID, Sandbox: sandboxMember, OptOutNotApplied: notApplied}
		if prior.ContextHash != nil {
			reply.ContextHash = *prior.ContextHash
		}
		if req.Select {
			// A selected submit is replayed as it was first answered, in any
			// state of its turn (v11 delta, section 4, "Creation").
			return wire.SubmitReply{TurnID: prior.ID, State: wire.StateSelecting, ConversationID: prior.ConversationID, ContextHash: reply.ContextHash, Sandbox: sandboxMember, OptOutNotApplied: notApplied}, nil
		}
		stored, ok, err := readBudget(prior)
		if err != nil {
			return wire.SubmitReply{}, err
		}
		if ok {
			reply.EstimatedTokens = int64(stored.Projected)
			reply.WorstCaseEstimatedTokens = int64(stored.WorstCaseProjected)
			reply.Phases = stored.Phases
		}
		if prior.QuickProfile != "" {
			reply.QuickProfile = strPtr(prior.QuickProfile)
		}
		return reply, nil
	}

	// A closed id is never admitted (v24 delta, section 2). The engine's lock
	// is held from here to the admission's transaction, and a close takes the
	// same lock, so exactly one of them wins for an id.
	var closedAt time.Time
	var closed bool
	if err := e.store.Tx(func(tx *journal.Tx) (err error) {
		closedAt, closed, err = tx.SubmissionClosed(req.SubmissionID)
		return err
	}); err != nil {
		return wire.SubmitReply{}, err
	}
	if closed {
		refused := refusal(wire.ErrorCodeSubmissionClosed)
		refused.ClosedAt = strPtr(closedAt.UTC().Format(time.RFC3339Nano))
		return wire.SubmitReply{}, refused
	}

	// The condition (v24 delta, section 4) follows the closed-id test and
	// precedes every other, so nothing is written or dispatched when it fails.
	if req.RequireManifestHash != nil && *req.RequireManifestHash != e.manifestHash {
		changed := refusal(wire.ErrorCodeConfigChanged)
		changed.ManifestHash = strPtr(e.manifestHash)
		return wire.SubmitReply{}, changed
	}

	// The tip test (v28 delta, section 1) follows configuration_changed and
	// precedes every other test. It reads the line and nothing else.
	if refused, err := e.tipRefusal(req); err != nil {
		return wire.SubmitReply{}, err
	} else if refused != nil {
		return wire.SubmitReply{}, refused
	}

	// A retry submit sends no attachments, so their paths are not validated.
	if req.RetryOf == "" {
		if werr := ValidateAttachmentPaths(req.Attachments); werr != nil {
			return wire.SubmitReply{}, werr
		}
	}

	if e.stopping {
		return wire.SubmitReply{}, refusal(wire.ErrorCodeStopping)
	}

	if e.applying != "" {
		return wire.SubmitReply{}, busyRefusal(busyApply, e.applying)
	}
	if len(e.turns) >= e.admitLimit() {
		return wire.SubmitReply{}, busyRefusal(busyTurn, e.turns[0].id)
	}

	if len(e.orphanedHolds) > 0 {
		orphanedErr := refusal(wire.ErrorCodeOrphanedHolds)
		orphanedHolds := make([]wire.Hold, 0, len(e.orphanedHolds))
		for _, h := range e.orphanedHolds {
			orphanedHolds = append(orphanedHolds, wire.Hold{
				Pool:      h.pool,
				AttemptID: h.attemptID,
				Group:     h.group,
			})
		}
		body, err := json.Marshal(orphanedHolds)
		if err != nil {
			return wire.SubmitReply{}, err
		}
		orphanedErr.Holds = body
		return wire.SubmitReply{}, orphanedErr
	}

	if req.Select {
		if refused := e.selectRefusal(req); refused != nil {
			return wire.SubmitReply{}, refused
		}
		return e.submitSelected(req, hash)
	}

	// A retry submit is tested next, before the preset is resolved. From
	// there the source's input, attachments and conversation stand where a
	// submit's own would.
	var source *journal.TurnRow
	input, conversationID := req.Input, req.ConversationID
	if req.RetryOf != "" {
		if source, err = e.retryTurnSource(req); err != nil {
			return wire.SubmitReply{}, err
		}
		input, conversationID = "", &source.ConversationID
		if source.Input != nil {
			input = *source.Input
		}
	}

	presetName, quickName := "", ""
	if req.Preset != nil {
		presetName = *req.Preset
	}
	if req.QuickProfile != nil {
		quickName = *req.QuickProfile
	}
	if source != nil && req.Preset == nil && req.QuickProfile == nil {
		presetName, quickName = source.Preset, source.QuickProfile
	}
	eff, err := e.roster.Resolve(presetName, quickName)
	switch {
	case errors.Is(err, config.ErrUnknownQuickProfile):
		unknown := refusal(wire.ErrorCodeQuickProfileUnknown)
		unknown.QuickProfile = strPtr(quickName)
		return wire.SubmitReply{}, unknown
	case errors.Is(err, config.ErrUnknownPreset):
		invalid := refusal(wire.ErrorCodePresetInvalid)
		invalid.Detail = strPtr(err.Error())
		return wire.SubmitReply{}, invalid
	case err != nil:
		return wire.SubmitReply{}, err
	}

	parts := presetPartsOf(eff.Preset)
	author, required := parts.author, parts.required

	maxRounds, ceiling, werr := e.presetChecks(eff, req.MaxRounds, e.clock.Now().UTC(), e.participantUnavailable)
	if werr != nil {
		return wire.SubmitReply{}, werr
	}

	// The pin file is read once, here, and is fixed for the turn.
	var (
		mcpPins    *mcp.Snapshot
		mcpPinHash string
		mcpPinErr  error
	)
	if len(mcpServerNames(e.roster)) > 0 {
		mcpPins, mcpPinHash, mcpPinErr = readMCPPins(e.roster, e.rosterAbs)
	}

	attempt := eff.Deadlines.Attempt.Duration
	turn := eff.Deadlines.Turn.Duration
	turnDeadline := e.clock.Now().UTC().Add(turn)

	var (
		turnID, convID, contextHash, workspace string
		doc                                    *history.Document
		taintedTurns                           map[string]bool
		screener                               *tools.URLScreener
		rec                                    budgetRecord
		attachments                            []journal.AttachmentContent
		stored                                 []prompt.Attachment
		retryContext                           *retryTurnContext
		sandboxState                           string
		optOutNotApplied                       bool
	)
	// The attachment policy needs only the roster, so it runs before the
	// transaction and before any file is opened.
	if len(req.Attachments) > 0 || (source != nil && retryTurnHasAttachments(source)) {
		if we := attachmentEgressRefusal(e.roster, eff); we != nil {
			return wire.SubmitReply{}, we
		}
	}
	if e.retryTurnBeforeTxHook != nil {
		e.retryTurnBeforeTxHook()
	}
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		var err error
		if source != nil {
			// The source is read again: an override since the first read ends
			// its retryability, and nothing is stored.
			current, err := tx.GetTurn(source.ID)
			if err != nil {
				return err
			}
			if refused := retryTurnNotRetryable(current); refused != nil {
				return refused
			}
		}
		convID, workspace, err = adoptSubmitConversation(tx, emit, conversationID, req.Workspace)
		if err != nil {
			return err
		}
		// The state is read under the lock this submit holds and written by
		// the INSERT below, in this transaction (v26 delta, section 3).
		if sandboxState, optOutNotApplied, err = e.turnSandbox(tx, convID); err != nil {
			return err
		}
		// The history is rendered once, here, and admission, the stored
		// document and the context hash are all taken from these bytes.
		if doc, taintedTurns, err = renderHistory(tx, convID, req.ContextFromTurn); err != nil {
			return err
		}
		if screener, err = e.newTurnScreener(); err != nil {
			return err
		}
		if err := seedHistoryCorpus(tx, screener, doc, taintedTurns); err != nil {
			return err
		}
		if err := e.seedPublicSet(tx, screener, convID, doc, input); err != nil {
			return err
		}
		// The taint comes from every turn the journal records for the
		// conversation, not from the history in view, so a trim cannot
		// launder it. This turn is tainted too when its preset grants read
		// or write to any role.
		tainted, err := tx.ConversationFileTainted(convID)
		if err != nil {
			return err
		}
		if we := egressRefusal(e.roster, eff, tainted); we != nil {
			return we
		}
		// Policy, history included, has run: only now are files opened.
		if source != nil {
			if attachments, err = retryTurnAttachments(tx, source.ID); err != nil {
				return err
			}
		} else {
			var werr *wire.Error
			attachments, werr, err = e.readSubmitAttachments(workspace, req.Attachments)
			if err != nil {
				return err
			}
			if werr != nil {
				return werr
			}
		}
		seedAttachmentCanary(screener, attachments)
		if source != nil {
			// Built once, here, from the journal as it stands; nothing later
			// rebuilds it. It seeds the canary whole.
			if retryContext, err = e.buildRetryTurnContext(tx, source.ID); err != nil {
				return err
			}
			seedRetryTurnCanary(screener, retryContext)
		}
		tainted = tainted || e.roster.GrantsFileTools(eff.Preset) || len(attachments) > 0
		if rec, err = e.projectBudget(eff, input, doc, maxRounds, attachmentBlockBytes(attachments), retryContext, mcpPins); err != nil {
			return err
		}
		budgetJSON, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if eff.Deadlines.Provisional != nil && *eff.Deadlines.Provisional &&
			(req.AllowProvisional == nil || !*req.AllowProvisional) {
			return refusal(wire.ErrorCodeProvisional)
		}
		// The last tests of state, immediately before the turn is created
		// (v26 delta, section 4).
		if we := e.unsandboxedSoloRefusal(eff, sandboxState); we != nil {
			return we
		}
		// The tip is read again immediately before the insert (v28 delta,
		// section 2, "One transaction"). Under e.mu no turn can have been
		// added since tipRefusal, so this refuses nothing today; it keeps the
		// delta's sentence true when the lock is narrowed.
		if e.tipBeforeInsertHook != nil {
			e.tipBeforeInsertHook(tx)
		}
		if refused, err := tipRefusalIn(tx, convID, req); err != nil {
			return err
		} else if refused != nil {
			return refused
		}
		var ctxHash *string
		if hash, bytes := frozenHistory(doc); bytes != nil {
			if err := tx.StoreHistoryDocument(hash, bytes); err != nil {
				return err
			}
			contextHash, ctxHash = hash, &hash
		}
		// A deliberate turn is a review-mode turn once it has a candidate; its
		// own mode is the deliberation mode the first phase marks.
		journalMode := eff.Preset.Mode
		if journalMode == config.ModeDeliberate {
			journalMode = modeReview
		}
		turnID, err = tx.CreateEngineTurn(journal.TurnParams{
			ConversationID:    convID,
			Input:             input,
			RetryOf:           req.RetryOf,
			ContextHash:       ctxHash,
			FileTainted:       tainted,
			Attachments:       attachments,
			WebFileAllowed:    len(attachments) > 0 && e.roster.HasWebParticipants(eff.Preset),
			RunID:             e.runID,
			Mode:              journalMode,
			Preset:            eff.PresetName,
			QuickProfile:      eff.QuickProfile,
			SubmissionID:      req.SubmissionID,
			SubmissionHash:    hash,
			AttemptDeadlineMS: attempt.Milliseconds(),
			TurnDeadlineMS:    turn.Milliseconds(),
			TurnDeadline:      turnDeadline,
			BudgetJSON:        budgetJSON,
			MaxRoundsInEffect: &maxRounds,
			MaxRoundsCeiling:  &ceiling,
			SandboxState:      sandboxState,
			OptOutNotApplied:  optOutNotApplied,
		})
		if err != nil {
			return err
		}
		// Every request of the turn is built from the stored content, never
		// from the live file again. Read inside the transaction so a failure
		// rolls the turn back instead of stranding a submitted turn.
		if len(attachments) > 0 {
			recs, err := tx.TurnAttachments(turnID)
			if err != nil {
				return fmt.Errorf("stored attachments: %w", err)
			}
			for _, a := range recs {
				stored = append(stored, prompt.Attachment{Path: a.Path, Content: a.Content})
			}
		}
		if mcpPinHash != "" {
			if err := tx.SetTurnMCPPinFile(turnID, mcpPinHash); err != nil {
				return err
			}
		}
		submitted := wire.EvTurnSubmitted{
			TurnID:          turnID,
			SubmissionID:    req.SubmissionID,
			Preset:          eff.PresetName,
			EstimatedTokens: int64(rec.Projected),
			ConversationID:  convID,
			RetryOf:         req.RetryOf,
		}
		if eff.QuickProfile != "" {
			submitted.QuickProfile = strPtr(eff.QuickProfile)
		}
		if err := emit(turnID, wire.EventKindTurnSubmitted, submitted); err != nil {
			return err
		}
		return emit(turnID, wire.EventKindTurnState, wire.EvTurnState{TurnID: turnID, State: StateSubmitted})
	})
	if err != nil {
		if we, ok := asWireError(err); ok {
			return wire.SubmitReply{}, we
		}
		return wire.SubmitReply{}, fmt.Errorf("engine: submit: %w", err)
	}

	t := &openTurn{
		id:               turnID,
		mode:             eff.Preset.Mode,
		author:           author,
		input:            input,
		history:          doc,
		contextHash:      contextHash,
		attachmentBytes:  attachmentBlockBytes(attachments),
		attachments:      stored,
		retryContext:     retryContext,
		eff:              eff,
		attemptDeadline:  attempt,
		turnDeadline:     turnDeadline,
		submitTime:       e.clock.Now(),
		workspace:        workspace,
		screener:         screener,
		required:         required,
		approved:         map[string]bool{},
		results:          map[string]reviewResult{},
		maxRounds:        maxRounds,
		stopAttempt:      map[string]func() bool{},
		pending:          map[string]time.Time{},
		mcpPins:          mcpPins,
		mcpPinHash:       mcpPinHash,
		mcpPinErr:        mcpPinErr,
		sandboxState:     sandboxState,
		optOutNotApplied: optOutNotApplied,
	}
	e.openLocked(t)
	e.armTurn(t)
	if e.isOpen(t) {
		go e.runTurn(t)
	}

	reply := wire.SubmitReply{TurnID: turnID, Preset: eff.PresetName, EstimatedTokens: int64(rec.Projected), WorstCaseEstimatedTokens: int64(rec.WorstCaseProjected), Phases: rec.Phases, ConversationID: convID, ContextHash: contextHash}
	reply.Sandbox, reply.OptOutNotApplied = sandboxReplyMembers(sandboxState, optOutNotApplied)
	if eff.QuickProfile != "" {
		reply.QuickProfile = strPtr(eff.QuickProfile)
	}
	return reply, nil
}

// participantUnavailable is the refusal, with code, of a submit whose author,
// proposer, critic or integrator cannot be sent to: suspended, or cooling until the turn's deadline or past it (v10
// section 6). It is nil when the turn may be accepted; a cooldown that ends
// first leaves the turn queued behind it. e.mu is held.
func (e *Engine) participantUnavailable(code, author string, deadline time.Time) *wire.Error {
	refuse := func(cause string) *wire.Error {
		w := refusal(code)
		w.Participant = strPtr(author)
		w.Cause = strPtr(cause)
		return w
	}
	if cause, suspended := e.suspendedCause(author); suspended {
		return refuse(cause)
	}
	if c, cooling := e.scopeCooling(author); cooling && (c.Unbounded || !c.NotBefore.Before(deadline)) {
		w := refuse("rate_limited")
		if !c.Unbounded {
			w.Until = strPtr(c.NotBefore.UTC().Format(cooldownTime))
		}
		return w
	}
	return nil
}

// presetParts are the roles a preset gives its participants: who authors, who
// thinks before the author (the proposers of a deliberate preset, then the
// integrator who authors), who must review, and how many must approve. Submit
// and DescribePreset both read a preset through it.
type presetParts struct {
	author, integrator string
	proposers          []string
	thinkers, required []string
	minReviewers       int
}

// presetPartsOf derives the parts. A deliberate preset's author is its
// integrator, and its required reviewers may be implied.
func presetPartsOf(p config.Preset) presetParts {
	parts := presetParts{author: p.Author, required: p.RequiredReviewers, thinkers: []string{p.Author}}
	if p.Mode == config.ModeDeliberate {
		parts.integrator = p.DeliberateIntegrator()
		parts.proposers = p.DeliberateProposers()
		parts.author, parts.required = parts.integrator, p.EffectiveRequiredReviewers()
		parts.thinkers = append(slices.Clone(parts.proposers), parts.author)
	}
	parts.minReviewers = minReviewersOf(p.MinReviewers, len(parts.required))
	return parts
}

// minReviewersOf is min_reviewers, or, absent, every required reviewer. The
// open turn and DescribePreset both read it here.
func minReviewersOf(explicit *int, required int) int {
	if explicit != nil {
		return *explicit
	}
	return required
}

// presetChecks is every check of a submit that depends on the preset and
// reads nothing of the turn's input, in the order a submit makes them: the
// eligibility of its required reviewers, a usable probe record for every
// participant it uses, the availability of its author or thinkers, tool-call
// support for each role that is granted tools, and the requested round limit.
// It returns the round limit in force and the ceiling. unavailable is the
// availability test, which a caller inside a transaction supplies from the
// transaction's own reads.
func (e *Engine) presetChecks(eff config.Effective, requested *int, created time.Time, unavailable func(code, id string, deadline time.Time) *wire.Error) (maxRounds, ceiling int, werr *wire.Error) {
	parts := presetPartsOf(eff.Preset)
	author, required, thinkers := parts.author, parts.required, parts.thinkers

	for _, id := range required {
		p := e.built.Participants[id]
		if p.EligibleRequiredReviewer == transport.TriNo {
			invalid := refusal(wire.ErrorCodePresetInvalid)
			invalid.Detail = strPtr("ineligible_required_reviewer:" + id)
			return 0, 0, invalid
		}
		if p.EligibleRequiredReviewer == transport.TriUnknown {
			rosterParticipant := findParticipant(e.roster.Participants, id)
			if rosterParticipant == nil || rosterParticipant.AcceptUnknownTruncation == nil || !*rosterParticipant.AcceptUnknownTruncation {
				invalid := refusal(wire.ErrorCodePresetInvalid)
				invalid.Detail = strPtr("unknown_required_reviewer_not_accepted:" + id)
				return 0, 0, invalid
			}
		}
	}

	for _, id := range append(slices.Clone(thinkers), required...) {
		if mp := e.built.Participants[id]; !mp.Usable {
			unprobed := refusal(wire.ErrorCodeUnprobed)
			unprobed.Participant = strPtr(id)
			if mp.Detail != "" {
				unprobed.Detail = strPtr(mp.Detail)
			}
			return 0, 0, unprobed
		}
	}

	// The thinkers of a deliberate preset are refused as the author is,
	// with participant_unavailable.
	unavailableCode := wire.ErrorCodeAuthorUnavailable
	if eff.Preset.Mode == config.ModeDeliberate {
		unavailableCode = wire.ErrorCodeParticipantUnavail
	}
	for _, id := range thinkers {
		if refused := unavailable(unavailableCode, id, created.Add(eff.Deadlines.Turn.Duration)); refused != nil {
			return 0, 0, refused
		}
	}

	// Check tool capability requirement: tool-granted roles must have tool_calls: yes
	if len(eff.Preset.Tools) > 0 {
		if mp := e.built.Participants[author]; mp.ToolCalls != transport.TriYes {
			invalid := refusal(wire.ErrorCodePresetInvalid)
			invalid.Detail = strPtr("no_tool_calls:" + author)
			return 0, 0, invalid
		}
	}
	if len(eff.Preset.ReviewerTools) > 0 {
		for _, id := range append(slices.Clone(thinkers[:len(thinkers)-1]), required...) {
			if mp := e.built.Participants[id]; mp.ToolCalls != transport.TriYes {
				invalid := refusal(wire.ErrorCodePresetInvalid)
				invalid.Detail = strPtr("no_tool_calls:" + id)
				return 0, 0, invalid
			}
		}
	}

	maxRounds, ceiling = revisionLimits(eff)
	if requested != nil {
		if *requested < 0 || *requested > ceiling {
			bad := refusal(wire.ErrorCodeMaxRounds)
			limit := ceiling
			bad.Ceiling = &limit
			return 0, 0, bad
		}
		maxRounds = *requested
	}
	return maxRounds, ceiling, nil
}

// tipRefusal makes the tip test of a submit that carries require_tip (v28
// delta, section 2), before the conversation is adopted. A submit with no
// conversation_id would create a conversation, which has no tip; one naming an
// unknown conversation is not tested and goes on to the not_found it gets
// today. A retry is tested on its source turn's own conversation, whatever
// conversation_id it carries; retry_of is resolved exactly as the retry's own
// tests resolve it (a full turn id, by GetTurn), and one naming no turn is not
// tested and goes on to v23's refusals.
func (e *Engine) tipRefusal(req wire.SubmitRequest) (*wire.Error, error) {
	if req.RequireTip == nil {
		return nil, nil
	}
	if req.RetryOf == "" && req.ConversationID == nil {
		return tipVerdict(*req.RequireTip, "", false), nil
	}
	var refused *wire.Error
	err := e.store.Tx(func(tx *journal.Tx) error {
		conv, ok, err := tipConversation(tx, req)
		if err != nil || !ok {
			return err
		}
		refused, err = tipRefusalIn(tx, conv, req)
		return err
	})
	return refused, err
}

// tipConversation names the conversation the tip test is made on: the source
// turn's for a retry, else the one the request names. ok is false when there
// is nothing to test.
func tipConversation(tx *journal.Tx, req wire.SubmitRequest) (conv string, ok bool, err error) {
	if req.RetryOf == "" {
		return *req.ConversationID, true, nil
	}
	row, err := tx.GetTurn(req.RetryOf)
	switch {
	case errors.Is(err, journal.ErrTurnNotFound):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("engine: tip test of a retry: %w", err)
	}
	return row.ConversationID, true, nil
}

// tipRefusalIn tests req.RequireTip against the tip of conversationID in tx.
// It is the same comparison at both places it is made. An unknown
// conversation is not refused here.
func tipRefusalIn(tx *journal.Tx, conversationID string, req wire.SubmitRequest) (*wire.Error, error) {
	if req.RequireTip == nil {
		return nil, nil
	}
	tip, has, err := tx.ConversationTip(conversationID)
	if errors.Is(err, journal.ErrNoSuchConversation) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return tipVerdict(*req.RequireTip, tip, has), nil
}

// tipVerdict compares the member with the tip: a turn id equals the tip, the
// empty string means there is none. Nothing else is read.
func tipVerdict(member, tip string, hasTip bool) *wire.Error {
	if (hasTip && member == tip) || (!hasTip && member == "") {
		return nil
	}
	changed := refusal(wire.ErrorCodeTipChanged)
	if hasTip {
		changed.Tip = strPtr(tip)
	}
	return changed
}

// adoptSubmitConversation adopts or creates the conversation a submit names,
// shows it again when it was hidden, and returns its id and the workspace
// its tools use, which an earlier submit may have set.
func adoptSubmitConversation(tx *journal.Tx, emit hub.Emit, conversationID *string, workspaceRequested string) (convID, workspace string, err error) {
	convID, err = tx.AdoptConversation(conversationID, workspaceRequested)
	switch {
	case errors.Is(err, journal.ErrNoSuchContent):
		unknown := refusal(wire.ErrorCodeNotFound)
		unknown.Detail = strPtr("conversation_unknown")
		return "", "", unknown
	case errors.Is(err, journal.ErrWorkspaceMismatch):
		return "", "", refusal(wire.ErrorCodeWorkspaceMismatch)
	case err != nil:
		return "", "", err
	}
	if conversationID != nil {
		// v22 section 2, "A submit shows it again": read here, beside
		// the adoption, so the later commit of a hiding and this
		// admission decides. A refusal below rolls the row back.
		hidden, err := tx.ConversationHidden(convID)
		if err != nil {
			return "", "", err
		}
		if hidden.Hidden {
			if _, err := tx.ChangeConversationHidden(convID, false, nil); err != nil {
				return "", "", err
			}
		}
	}
	if conversationID == nil {
		if err := emit("", wire.EventKindConversationCreated, wire.EvConversationCreated{ConversationID: convID}); err != nil {
			return "", "", err
		}
	}
	// The tools' workspace is the conversation's (v5 delta section 6),
	// which an earlier submit may have set.
	conv, err := tx.GetConversation(convID)
	if err != nil {
		return "", "", err
	}
	if conv.Workspace != nil {
		workspace = *conv.Workspace
	}
	return convID, workspace, nil
}
