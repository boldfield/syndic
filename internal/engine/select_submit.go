package engine

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/selector"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// The details of a refused select: true (v11 delta, section 3).
const (
	selectWithPreset       = "select_with_preset"
	selectWithQuickProfile = "select_with_quick_profile"
	selectWithAttachments  = "select_with_attachments"
	selectNoSelector       = "no_selector"
)

// reasonSubmitCheck prefixes the reason of a turn whose chosen preset failed
// the submit-time checks made again before dispatch.
const reasonSubmitCheck = "submit_check:"

// selectRefusal is the refusal of a select: true submit that cannot be
// selected, or nil.
func (e *Engine) selectRefusal(req wire.SubmitRequest) *wire.Error {
	detail := ""
	switch {
	case req.Preset != nil || req.RetryOf != "":
		detail = selectWithPreset
	case req.QuickProfile != nil:
		detail = selectWithQuickProfile
	case len(req.Attachments) > 0:
		detail = selectWithAttachments
	case e.built.Selector == nil:
		detail = selectNoSelector
	}
	if detail == "" {
		return nil
	}
	invalid := refusal(wire.ErrorCodePresetInvalid)
	invalid.Detail = strPtr(detail)
	return invalid
}

// refusalText is a refusal in one line, for the record of an excluded
// candidate and the reason of a turn ended by a repeated check.
func refusalText(w *wire.Error) string {
	parts := []string{w.Code}
	for _, p := range []*string{w.Detail, w.Participant, w.Budget, w.Cause, w.Route, w.Preset, w.Server} {
		if p != nil && *p != "" {
			parts = append(parts, *p)
		}
	}
	return strings.Join(parts, ":")
}

// candidateEval is the evaluation of one candidate: what a submit naming it,
// with this input and history, would have been (v11 delta, section 4).
type candidateEval struct {
	name      string
	eff       config.Effective
	maxRounds int
	ceiling   int
	rec       budgetRecord
	// refused is the refusal that makes the candidate inadmissible.
	refused *wire.Error
}

func (c candidateEval) admissible() bool { return c.refused == nil }

// candidateRecord is a candidate's evaluation as stored with the turn.
type candidateRecord struct {
	Preset     string `json:"preset"`
	Admissible bool   `json:"admissible"`
	Refusal    string `json:"refusal,omitempty"`
	Projected  int    `json:"projected,omitempty"`
}

// txAvailability is the availability test of v10 section 6 made from the
// reads of the transaction it runs in.
// A failed read is recorded in failure, the first one kept, and the caller
// aborts on it.
func (e *Engine) txAvailability(tx *journal.Tx, failure *error) func(code, id string, deadline time.Time) *wire.Error {
	return func(code, id string, deadline time.Time) *wire.Error {
		refuse := func(cause string) *wire.Error {
			w := refusal(code)
			w.Participant = strPtr(id)
			w.Cause = strPtr(cause)
			return w
		}
		pc := e.participantConfig(id)
		row, suspended, err := e.suspendedRow(tx, pc.Endpoint, pc.Model)
		if err != nil {
			*failure = errors.Join(*failure, err)
			return nil
		}
		if suspended {
			return refuse(row.Cause)
		}
		c, cooling, err := e.coolingUntil(tx, pc.Endpoint, pc.Model)
		if err != nil {
			*failure = errors.Join(*failure, err)
			return nil
		}
		if cooling && (c.Unbounded || !c.NotBefore.Before(deadline)) {
			w := refuse("rate_limited")
			if !c.Unbounded {
				w.Until = strPtr(c.NotBefore.UTC().Format(cooldownTime))
			}
			return w
		}
		return nil
	}
}

// evaluateCandidate says whether a submit naming the preset, with this input
// and history, would pass every check that depends on the preset, the
// selector's charge counted in its projection. It has no side effects. A
// refusal makes the candidate inadmissible; any other error is returned and
// aborts the submit, removing no candidate. tainted is the conversation's
// inherited taint.
func (e *Engine) evaluateCandidate(tx *journal.Tx, created time.Time, name string, requestedRounds *int, allowProvisional *bool, input string, doc *history.Document, tainted bool, charge int, sandboxState string, pins *mcp.Snapshot) (candidateEval, error) {
	eff, err := e.roster.Resolve(name, "")
	if err != nil {
		return candidateEval{}, err
	}
	ev := candidateEval{name: name, eff: eff}
	var refused *wire.Error
	var failure error
	ev.maxRounds, ev.ceiling, refused = e.presetChecks(eff, requestedRounds, created, e.txAvailability(tx, &failure))
	if failure != nil {
		return candidateEval{}, failure
	}
	if refused == nil {
		refused = egressRefusal(e.roster, eff, tainted)
	}
	if refused == nil {
		ev.rec, err = e.projectBudgetCharged(eff, input, doc, ev.maxRounds, 0, nil, charge, pins)
		if err != nil {
			we, ok := asWireError(err)
			if !ok {
				return candidateEval{}, err
			}
			refused = we
		}
	}
	if refused == nil && eff.Deadlines.Provisional != nil && *eff.Deadlines.Provisional &&
		(allowProvisional == nil || !*allowProvisional) {
		refused = refusal(wire.ErrorCodeProvisional)
	}
	if refused == nil {
		refused = e.unsandboxedSoloRefusal(eff, sandboxState)
	}
	ev.refused = refused
	return ev, nil
}

// selectorCharge is the one figure a selected submit counts in every
// candidate's projection (v11 delta, section 4, "The selector's charge"): the
// estimate of the selector's request listing every configured candidate with
// the configured context, plus its output bound, under the roster-level
// budget values and the selector's own probe record. It is zero, with the
// cause that makes it so, when it is already known that the selector will not
// be asked.
func (e *Engine) selectorCharge(tx *journal.Tx, created time.Time, cfg config.SelectorSettings, convID, input string, doc *history.Document, tainted bool, fallbackTurn time.Duration) (int, string, error) {
	if usable, detail := e.selectorUsable(); !usable {
		return 0, "selector_unusable:" + detail, nil
	}
	if row, suspended, err := e.suspendedRow(tx, cfg.Endpoint, cfg.Model); err != nil {
		return 0, "", err
	} else if suspended {
		return 0, "selector_unavailable:" + row.Cause, nil
	}
	attemptDeadline := created.Add(min(cfg.Timeout, fallbackTurn))
	if c, cooling, err := e.coolingUntil(tx, cfg.Endpoint, cfg.Model); err != nil {
		return 0, "", err
	} else if cooling && (c.Unbounded || !c.NotBefore.Before(attemptDeadline)) {
		return 0, "selector_unavailable:rate_limited", nil
	}
	if cfg.Context == config.SelectorContextHistory && tainted && !e.selectorMayReceiveFiles(cfg) {
		return 0, "history_withheld:egress", nil
	}

	label := manifest.SelectorLabel(cfg.Endpoint, cfg.Model)
	ep := e.endpoint(cfg.Endpoint)
	pb, missing := budgetConstants(config.Effective{Budgets: e.roster.Budgets}, label, e.built.Selector.Participant, ep)
	if missing != "" {
		return 0, "selector_unusable:" + missing, nil
	}
	params := selector.Params{
		Context: cfg.Context,
		Input:   []byte(input),
		// Only the length of the delimiter matters to the estimate.
		Delimiter: strings.Repeat("0", 32),
	}
	for _, c := range cfg.Candidates {
		params.Candidates = append(params.Candidates, selector.Candidate{Name: c.Name, Mode: c.Mode, Description: c.Description})
	}
	if cfg.Context != config.SelectorContextInput {
		prev, found, err := tx.PreviousEndedTurn(convID)
		if err != nil {
			return 0, "", err
		}
		switch {
		case !found:
			params.Previous = selector.Previous{Absent: true}
		case prev.NoPreset:
			params.Previous = selector.Previous{NotSelected: true, State: prev.State}
		default:
			params.Previous = selector.Previous{Preset: prev.Preset, State: prev.State}
		}
	}
	if cfg.Context == config.SelectorContextHistory {
		_, params.History = frozenHistory(doc)
	}
	msgs, err := selector.Render(params)
	if err != nil {
		return 0, "", err
	}
	request := []transport.Message{{Role: "system", Content: msgs.System}, {Role: "user", Content: msgs.User}}
	return satAdd(pb.estimate(request, nil), pb.maxOutput(cfg.MaxOutputTokens)), "", nil
}

// selectorMayReceiveFiles says whether file-derived content may be sent to the
// selector's endpoint: it has local execution or is named in
// tools.file_egress_destinations (v5 delta, section 6).
func (e *Engine) selectorMayReceiveFiles(cfg config.SelectorSettings) bool {
	if e.roster.Tools != nil && slices.Contains(e.roster.Tools.FileEgressDestinations, cfg.Endpoint) {
		return true
	}
	return e.endpoint(cfg.Endpoint).DeclaredExecution == "local"
}

// selection is what a selected submit decided when it created its turn and
// what leaving selecting needs.
type selection struct {
	cfg       config.SelectorSettings
	evals     []candidateEval
	fallback  candidateEval
	created   time.Time
	tainted   bool
	requested *int
	// by, cause and chosen are the choice made at creation; ask is true when
	// the selector would be asked and the choice is deferred. When it is
	// asked they are set when the turn leaves selecting.
	by, cause string
	chosen    string
	ask       bool

	// The selector's request, when it is asked: its pool label, the deadline
	// of its attempt, measured from the turn's creation, and, once begun, its
	// attempt. contextSent is what the request carried, none until one is
	// begun, and reason the selector's reason for a valid answer.
	label        string
	deadline     time.Time
	attemptID    string
	contextSent  string
	reason       string
	stopDeadline func() bool
}

func (s *selection) eval(name string) candidateEval {
	for _, ev := range s.evals {
		if ev.name == name {
			return ev
		}
	}
	return candidateEval{}
}

func (s *selection) offered() []string {
	var out []string
	for _, ev := range s.evals {
		if ev.admissible() {
			out = append(out, ev.name)
		}
	}
	return out
}

func (s *selection) excluded() []journal.ExcludedCandidate {
	var out []journal.ExcludedCandidate
	for _, ev := range s.evals {
		if !ev.admissible() {
			out = append(out, journal.ExcludedCandidate{Preset: ev.name, Refusal: refusalText(ev.refused)})
		}
	}
	return out
}

// decide settles what the evaluation decides (v11 delta, section 4, "What the
// evaluation decides"), or returns the fallback's refusal.
func (s *selection) decide(zeroCause string) *wire.Error {
	if !s.fallback.admissible() {
		return s.fallback.refused
	}
	s.chosen = s.fallback.name
	switch offered := s.offered(); {
	case len(offered) == 1:
		s.by = journal.SelectedByOnlyCandidate
	case zeroCause != "":
		s.by, s.cause = journal.SelectedByFallback, zeroCause
	default:
		s.ask = true
	}
	return nil
}

// leaveParams is what LeaveSelecting sets for the chosen candidate.
func (s *selection) leaveParams(turnID string, ev candidateEval, tainted bool) (journal.LeaveSelectingParams, error) {
	var phases json.RawMessage
	if len(ev.rec.Phases) > 0 {
		b, err := json.Marshal(ev.rec.Phases)
		if err != nil {
			return journal.LeaveSelectingParams{}, err
		}
		phases = b
	}
	contextSent := s.contextSent
	if contextSent == "" {
		contextSent = "none"
	}
	mode := ev.eff.Preset.Mode
	if mode == config.ModeDeliberate {
		mode = modeReview
	}
	turn := ev.eff.Deadlines.Turn.Duration
	maxRounds, ceiling := ev.maxRounds, ev.ceiling
	return journal.LeaveSelectingParams{
		TurnID:             turnID,
		Preset:             ev.name,
		Mode:               mode,
		AttemptDeadlineMS:  ev.eff.Deadlines.Attempt.Milliseconds(),
		TurnDeadlineMS:     turn.Milliseconds(),
		TurnDeadline:       s.created.Add(turn),
		MaxRoundsInEffect:  &maxRounds,
		MaxRoundsCeiling:   &ceiling,
		FileTainted:        tainted,
		BudgetLimit:        ev.rec.Limit,
		Projected:          ev.rec.Projected,
		WorstCaseProjected: ev.rec.WorstCaseProjected,
		Phases:             phases,
		Selection: journal.SelectionRecord{
			By:          s.by,
			Cause:       s.cause,
			Offered:     s.offered(),
			Excluded:    s.excluded(),
			Fallback:    s.fallback.name,
			Context:     s.cfg.Context,
			ContextSent: contextSent,
			AttemptID:   s.attemptID,
		},
		Reason: s.reason,
	}, nil
}

// leaveIn takes the turn out of selecting in tx, for the candidate chosen:
// the preset, the deadline, the budget limit, the taint, mode_selected, then
// turn_submitted. exhausted is true when the charges the record already
// holds are over the chosen preset's limit.
func (e *Engine) leaveIn(tx *journal.Tx, emit hub.Emit, turnID, submissionID, conversationID string, s *selection, ev candidateEval) (exhausted bool, err error) {
	params, err := s.leaveParams(turnID, ev, s.tainted || e.roster.GrantsFileTools(ev.eff.Preset))
	if err != nil {
		return false, err
	}
	res, err := tx.LeaveSelecting(params)
	if err != nil {
		return false, err
	}
	if res.BudgetExhausted {
		turn, err := tx.GetTurn(turnID)
		if err != nil {
			return false, err
		}
		rec, _, err := readBudget(turn)
		if err != nil {
			return false, err
		}
		if err := emit(turnID, wire.EventKindBudgetExhausted, wire.EvBudgetExhausted{TurnID: turnID, Charged: int64(rec.Charged), Limit: int64(rec.Limit)}); err != nil {
			return false, err
		}
	}
	submitted := wire.EvTurnSubmitted{
		TurnID:          turnID,
		SubmissionID:    submissionID,
		Preset:          ev.name,
		EstimatedTokens: int64(ev.rec.Projected),
		ConversationID:  conversationID,
	}
	if err := emit(turnID, wire.EventKindTurnSubmitted, submitted); err != nil {
		return false, err
	}
	if err := emit(turnID, wire.EventKindTurnState, wire.EvTurnState{TurnID: turnID, State: StateSubmitted}); err != nil {
		return false, err
	}
	return res.BudgetExhausted, nil
}

// submitSelected is Submit for select: true, after deduplication and the
// global refusals (v11 delta, section 4, "Creation"). e.mu is held.
func (e *Engine) submitSelected(req wire.SubmitRequest, hash string) (wire.SubmitReply, error) {
	cfg, _ := e.roster.SelectorConfig()
	fallbackEff, err := e.roster.Resolve(cfg.Fallback, "")
	if err != nil {
		return wire.SubmitReply{}, err
	}

	var (
		mcpPins    *mcp.Snapshot
		mcpPinHash string
		mcpPinErr  error
	)
	if len(mcpServerNames(e.roster)) > 0 {
		mcpPins, mcpPinHash, mcpPinErr = readMCPPins(e.roster, e.rosterAbs)
	}
	var (
		turnID, convID, contextHash, workspace string
		doc                                    *history.Document
		screener                               *tools.URLScreener
		sel                                    = &selection{cfg: cfg, created: e.clock.Now().UTC(), requested: req.MaxRounds}
		exhausted                              bool
		sandboxState                           string
		optOutNotApplied                       bool
	)
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		var err error
		convID, workspace, err = adoptSubmitConversation(tx, emit, req.ConversationID, req.Workspace)
		if err != nil {
			return err
		}
		var taintedTurns map[string]bool
		if doc, taintedTurns, err = renderHistory(tx, convID, req.ContextFromTurn); err != nil {
			return err
		}
		if screener, err = e.newTurnScreener(); err != nil {
			return err
		}
		if err := seedHistoryCorpus(tx, screener, doc, taintedTurns); err != nil {
			return err
		}
		if err := e.seedPublicSet(tx, screener, convID, doc, req.Input); err != nil {
			return err
		}
		if sandboxState, optOutNotApplied, err = e.turnSandbox(tx, convID); err != nil {
			return err
		}
		// Taint, once, from every turn the journal records for the
		// conversation, so a trim cannot launder it.
		if sel.tainted, err = tx.ConversationFileTainted(convID); err != nil {
			return err
		}

		charge, zeroCause, err := e.selectorCharge(tx, sel.created, cfg, convID, req.Input, doc, sel.tainted, fallbackEff.Deadlines.Turn.Duration)
		if err != nil {
			return err
		}
		for _, c := range cfg.Candidates {
			ev, err := e.evaluateCandidate(tx, sel.created, c.Name, req.MaxRounds, req.AllowProvisional, req.Input, doc, sel.tainted, charge, sandboxState, mcpPins)
			if err != nil {
				return err
			}
			if c.Name == cfg.Fallback {
				sel.fallback = ev
			}
			sel.evals = append(sel.evals, ev)
		}
		if refused := sel.decide(zeroCause); refused != nil {
			return refused
		}

		// The turn's budget limit while selecting is the smallest among the
		// admissible candidates, so whatever the selector is reserved fits
		// every one of them.
		interim := 0
		records := make([]candidateRecord, 0, len(sel.evals))
		for _, ev := range sel.evals {
			r := candidateRecord{Preset: ev.name, Admissible: ev.admissible()}
			if ev.admissible() {
				if interim == 0 || ev.rec.Limit < interim {
					interim = ev.rec.Limit
				}
				r.Projected = ev.rec.Projected
			} else {
				r.Refusal = refusalText(ev.refused)
			}
			records = append(records, r)
		}
		candidates, err := json.Marshal(records)
		if err != nil {
			return err
		}
		budgetJSON, err := json.Marshal(budgetRecord{Limit: interim})
		if err != nil {
			return err
		}
		// The tip is read again immediately before the insert (v28 delta,
		// section 2, "One transaction"); see Submit.
		if e.tipBeforeInsertHook != nil {
			e.tipBeforeInsertHook(tx)
		}
		if refused, err := tipRefusalIn(tx, convID, req); err != nil {
			return err
		} else if refused != nil {
			return refused
		}
		var ctxHash *string
		if h, b := frozenHistory(doc); b != nil {
			if err := tx.StoreHistoryDocument(h, b); err != nil {
				return err
			}
			contextHash, ctxHash = h, &h
		}
		fallbackTurn := fallbackEff.Deadlines.Turn.Duration
		turnID, err = tx.CreateSelectingTurn(journal.SelectingTurnParams{
			RunID:          e.runID,
			ConversationID: convID,
			SubmissionID:   req.SubmissionID,
			SubmissionHash: hash,
			Input:          req.Input,
			ContextHash:    ctxHash,
			FileTainted:    sel.tainted,
			Candidates:     candidates,
			TurnDeadline:   sel.created.Add(fallbackTurn),
			TurnDeadlineMS: fallbackTurn.Milliseconds(),
			BudgetJSON:     budgetJSON,

			SandboxState:     sandboxState,
			OptOutNotApplied: optOutNotApplied,
		})
		if err != nil {
			return err
		}
		if mcpPinHash != "" {
			if err := tx.SetTurnMCPPinFile(turnID, mcpPinHash); err != nil {
				return err
			}
		}
		if err := emit(turnID, wire.EventKindTurnState, wire.EvTurnState{TurnID: turnID, State: wire.StateSelecting}); err != nil {
			return err
		}
		if sel.ask {
			return nil
		}
		exhausted, err = e.leaveIn(tx, emit, turnID, req.SubmissionID, convID, sel, sel.eval(sel.chosen))
		return err
	})
	if err != nil {
		if we, ok := asWireError(err); ok {
			return wire.SubmitReply{}, we
		}
		return wire.SubmitReply{}, errors.Join(errors.New("engine: submit"), err)
	}

	// The turn is open as the fallback's until it has its preset: its deadline
	// is the fallback's, and the turn is the open one for busy.
	t := &openTurn{
		id:              turnID,
		mode:            fallbackEff.Preset.Mode,
		input:           req.Input,
		history:         doc,
		contextHash:     contextHash,
		eff:             fallbackEff,
		attemptDeadline: fallbackEff.Deadlines.Attempt.Duration,
		turnDeadline:    sel.created.Add(fallbackEff.Deadlines.Turn.Duration),
		submitTime:      e.clock.Now(),
		workspace:       workspace,
		screener:        screener,
		approved:        map[string]bool{},
		results:         map[string]reviewResult{},
		stopAttempt:     map[string]func() bool{},
		pending:         map[string]time.Time{},
		mcpPins:         mcpPins,
		mcpPinHash:      mcpPinHash,
		mcpPinErr:       mcpPinErr,
		selecting:       sel,
		conversationID:  convID,
		submissionID:    req.SubmissionID,

		sandboxState:     sandboxState,
		optOutNotApplied: optOutNotApplied,
	}
	if sel.ask {
		sel.label = manifest.SelectorLabel(cfg.Endpoint, cfg.Model)
		sel.deadline = sel.created.Add(min(cfg.Timeout, fallbackEff.Deadlines.Turn.Duration))
	}
	e.openLocked(t)
	e.armTurn(t)
	reply := wire.SubmitReply{TurnID: turnID, State: wire.StateSelecting, ConversationID: convID, ContextHash: contextHash}
	reply.Sandbox, reply.OptOutNotApplied = sandboxReplyMembers(sandboxState, optOutNotApplied)
	if !e.isOpen(t) {
		return reply, nil
	}
	if sel.ask {
		go e.askSelector(t)
		return reply, nil
	}
	e.enterChosen(t, sel.eval(sel.chosen), exhausted)
	return reply, nil
}

// enterChosen makes the open turn a turn of the chosen preset after
// LeaveSelecting committed, and starts its first phase. e.mu is held.
func (e *Engine) enterChosen(t *openTurn, ev candidateEval, exhausted bool) {
	sel := t.selecting
	t.selecting = nil
	if sel.stopDeadline != nil {
		sel.stopDeadline()
		sel.stopDeadline = nil
	}
	parts := presetPartsOf(ev.eff.Preset)
	t.eff = ev.eff
	t.mode = ev.eff.Preset.Mode
	t.author = parts.author
	t.required = parts.required
	t.maxRounds = ev.maxRounds
	t.attemptDeadline = ev.eff.Deadlines.Attempt.Duration
	t.turnDeadline = sel.created.Add(ev.eff.Deadlines.Turn.Duration)
	if t.stopTurn != nil {
		t.stopTurn()
	}
	if t.stopTick != nil {
		t.stopTick()
	}
	if exhausted {
		e.finishLocked(t, StateIncomplete, reasonBudgetTurn)
		return
	}
	// A deadline already past ends the turn here, with nothing dispatched.
	e.armTurn(t)
	if !e.isOpen(t) {
		return
	}
	// Availability may have changed since the evaluation: the checks are made
	// again before any participant is dispatched.
	if _, _, refused := e.presetChecks(ev.eff, sel.requested, sel.created, e.participantUnavailable); refused != nil {
		e.finishLocked(t, StateIncomplete, reasonSubmitCheck+refusalText(refused))
		return
	}
	if refused := e.unsandboxedSoloRefusal(ev.eff, t.sandboxState); refused != nil {
		e.finishLocked(t, StateIncomplete, reasonSubmitCheck+refusalText(refused))
		return
	}
	go e.runTurn(t)
}
