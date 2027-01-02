package engine

import (
	"context"
	"errors"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/reload"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
	"slices"
)

// SetPayloadHook installs a hook that may replace any event payload, so a
// test can make a transaction fail after its row writes. Call it before the
// first request.
func (e *Engine) SetPayloadHook(f func(kind string, payload any) any) {
	e.payloadHook = f
}

// BlankAccountReasons makes every withheld tool of the author's tool account
// carry an empty reason, as a tool with no reason would. Call it before the
// first request.
func (e *Engine) BlankAccountReasons() {
	e.accountHook = func(o *authorToolOffers) {
		for i := range o.Withheld {
			o.Withheld[i].Reason = ""
		}
	}
}

// DropAccountTool removes name from the offered tools of the author's tool
// account, leaving a granted tool in no list. Call it before the first request.
func (e *Engine) DropAccountTool(name string) {
	e.accountHook = func(o *authorToolOffers) {
		o.Offered = slices.DeleteFunc(o.Offered, func(n string) bool { return n == name })
	}
}

// SetAllowanceHook installs a hook that is told, as a turn ends, whether the
// author of the turn's latest loop was limited because its allowance ran out.
// Call it before the first request.
func (e *Engine) SetAllowanceHook(f func(limited bool)) {
	e.allowanceHook = f
}

// SetExecBeforeRunHook installs a hook that runs after a bash call is
// journaled and before its command is run. Call it before the first request.
func (e *Engine) SetExecBeforeRunHook(f func()) {
	e.execBeforeRun = f
}

// SetCrashHook installs a hook the terminal path consults after its Tx
// committed and before each Adapter.Cancel call. When it returns true the
// engine stops there: no call is made and nothing further is written. Call it
// before the first request.
func (e *Engine) SetCrashHook(f func() bool) {
	e.crashHook = f
}

// DisableDelivery stops engines built afterwards from sending terminal
// deliveries, for tests that pin the exact calls, events and participant
// states of the turn itself. It returns a function that restores delivery.
func DisableDelivery() (restore func()) {
	old := deliveryOff
	deliveryOff = true
	return func() { deliveryOff = old }
}

// AdmitRosterTurns makes Submit admit as many open turns as the roster's
// engine.max_open_turns allows, so a test can hold two turns open before
// CT-16 makes that the admission rule. It returns a function that restores
// the admission of one turn.
func AdmitRosterTurns() (restore func()) {
	old := admitRoster
	admitRoster = true
	return func() { admitRoster = old }
}

// EnableDelivery makes engines built afterwards send terminal deliveries. It
// returns a function that restores the previous setting.
func EnableDelivery() (restore func()) {
	old := deliveryOff
	deliveryOff = false
	return func() { deliveryOff = old }
}

// RefereeIdentity is the endpoint and model of a referee, for tests of
// start-time probing of referee identities.
type RefereeIdentity = refereeIdentity

// SetRefereeIdentities replaces the roster's referee identities for engines
// started afterwards and returns a function that restores them.
func SetRefereeIdentities(f func(*config.Roster) []RefereeIdentity) (restore func()) {
	old := refereeIdentities
	refereeIdentities = f
	return func() { refereeIdentities = old }
}

// LegacySubmissionHash is the four-member hash turns were journaled under
// before conversations.
func LegacySubmissionHash(req wire.SubmitRequest) (string, error) {
	return legacySubmissionHash(req)
}

// SetAuthorChangeLines replaces how an author result's change-set lines are
// read, so a test can give a revision a patch. It returns a function that
// restores the reader.
func SetAuthorChangeLines(f func(transport.CompleteResult) []string) (restore func()) {
	old := authorChangeLines
	authorChangeLines = f
	return func() { authorChangeLines = old }
}

// ReserveOpen runs the dispatch check of the open turn for participant id
// with the request's messages, tool definitions and output bound, and
// returns the request's estimate and the turn's charge after it.
func (e *Engine) ReserveOpen(id string, msgs []transport.Message, defs []transport.Tool, maxOut int) (est, charged int, err error) {
	e.mu.Lock()
	t := e.onlyOpen()
	e.mu.Unlock()
	if t == nil {
		return 0, 0, errors.New("no open turn")
	}
	err = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		var err error
		if est, err = e.reserve(tx, t, id, msgs, defs, maxOut); err != nil {
			return err
		}
		turn, err := tx.GetTurn(t.id)
		if err != nil {
			return err
		}
		rec, _, err := readBudget(turn)
		charged = rec.Charged
		return err
	})
	return est, charged, err
}

// RefereeOutcome is the decision of the referee on one web call.
type RefereeOutcome struct {
	Allow     bool
	Reason    string
	Cause     string
	AttemptID string
}

// DispatchReferee asks the referee about a web call of the open turn, as a web
// effect does with the caller's slot held. It returns the decision, or the
// error that left none.
func (e *Engine) DispatchReferee(turnID, caller, callID, name, target string) (RefereeOutcome, error) {
	out, err := e.dispatchReferee(refereeCall{turnID: turnID, caller: caller, callID: callID, name: name, target: target})
	return RefereeOutcome{Allow: out.allow, Reason: out.reason, Cause: out.cause, AttemptID: out.attemptID}, err
}

// ErrToolAbandoned is what an effect returns when its call must not run.
var ErrToolAbandoned = errToolAbandoned

// WebOffReason is why web is not offered to the callers of the endpoint.
func (e *Engine) WebOffReason(endpoint string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.webOffReason(endpoint)
}

// SearchOffReason is why web_search is not offered, or empty when it is.
func (e *Engine) SearchOffReason() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.searchOffReason()
}

// RefereeAdapterCount is how many referee attempts have an adapter kept for
// cancelling their held work.
func (e *Engine) RefereeAdapterCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.refereeAdapters)
}

// DispatchCommandReferee asks the referee about a bash call of the open turn,
// as a bash effect does with the caller's slot held.
func (e *Engine) DispatchCommandReferee(turnID, caller, callID, command string) (RefereeOutcome, error) {
	out, err := e.dispatchCommandReferee(commandCall{turnID: turnID, caller: caller, callID: callID, command: command})
	return RefereeOutcome{Allow: out.allow, Reason: out.reason, Cause: out.cause, AttemptID: out.attemptID}, err
}

// RunBashAs runs one bash call of caller through the effect's own path with
// no workspace, and returns the error code of the call's result. It is for
// calls that the deterministic checks refuse, which need none.
func (e *Engine) RunBashAs(turnID, caller, callID, cmd string) (code string, err error) {
	e.mu.Lock()
	t := e.onlyOpen()
	e.mu.Unlock()
	if t == nil || t.id != turnID {
		return "", errors.New("turn not open")
	}
	res, err := e.runBash(nil, t, caller, "", journal.ToolCall{ID: callID, Name: tools.NameBash}, tools.CallLimit{Bytes: e.configuredResultBytes()}, bashArgs{Command: cmd}, func() error { return nil })
	return res.ErrorCode, err
}

// ExecOfferReason is why exec is not offered to caller outside any turn, or
// empty when it would be.
func (e *Engine) ExecOfferReason(caller string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.execOffReason(nil, caller)
}

// WebOfferReason is why web is not offered to the callers of an endpoint.
func (e *Engine) WebOfferReason(endpoint string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.webOffReason(endpoint)
}

// ProjectBudget runs the submit-time budget projection for the named preset
// over an empty history, without the submit path's deliberate refusal.
func (e *Engine) ProjectBudget(preset, input string) (wire.SubmitReply, error) {
	eff, err := e.roster.Resolve(preset, "")
	if err != nil {
		return wire.SubmitReply{}, err
	}
	rec, err := e.projectBudget(eff, input, nil, 0, 0, nil, e.testPins())
	if err != nil {
		return wire.SubmitReply{}, err
	}
	return wire.SubmitReply{EstimatedTokens: int64(rec.Projected), Phases: rec.Phases}, nil
}

// ProjectBudgetAttached is ProjectBudget for a turn of maxRounds rounds whose
// every request also carries an attachment block of attBytes bytes.
func (e *Engine) ProjectBudgetAttached(preset, input string, maxRounds, attBytes int) (wire.SubmitReply, error) {
	eff, err := e.roster.Resolve(preset, "")
	if err != nil {
		return wire.SubmitReply{}, err
	}
	rec, err := e.projectBudget(eff, input, nil, maxRounds, attBytes, nil, e.testPins())
	if err != nil {
		return wire.SubmitReply{}, err
	}
	return wire.SubmitReply{EstimatedTokens: int64(rec.Projected), WorstCaseEstimatedTokens: int64(rec.WorstCaseProjected), Phases: rec.Phases}, nil
}

// RemoveCallArea removes a call's directory as the engine does.
var RemoveCallArea = removeCallArea

// SetExecBeforeExposeHook installs a hook that runs as a bash call's output
// is about to join the turn's canary. Call it before the first request.
func (e *Engine) SetExecBeforeExposeHook(f func()) {
	e.execBeforeExpose = f
}

// AttachmentBlockBytesForTest is the admission length of the block for files
// of the given path-to-content map.
func AttachmentBlockBytesForTest(files map[string]string) int {
	var atts []journal.AttachmentContent
	for p, c := range files {
		atts = append(atts, journal.AttachmentContent{Path: p, Content: []byte(c)})
	}
	return attachmentBlockBytes(atts)
}

// SetEffectCrashHook installs a hook the effect phase of an apply consults at
// each crash point (EffectCrash*). When it returns true the apply stops there
// with ErrEffectCrash: nothing further is journaled or sent. Call it before
// the first request.
func (e *Engine) SetEffectCrashHook(f func(point string) bool) {
	e.effectCrashHook = f
}

// ErrEffectCrash is what an apply stopped by the effect crash hook returns.
var ErrEffectCrash = errEffectCrash

// ToolLoadForTest is the exported view of a worst-case tool load.
type ToolLoadForTest struct {
	Bytes, Tokens, Bound int
	Exceeds              bool
}

// WorstCaseToolLoadForTest runs worstCaseToolLoad for a participant with the
// given conversion rate, context bound and margin.
func WorstCaseToolLoadForTest(calls, resultBytes int, tokensPerByteMax float64, contextBound int, margin float64) ToolLoadForTest {
	l := worstCaseToolLoad(partBudget{tokensPerByteMax: tokensPerByteMax, contextBound: contextBound, margin: margin}, calls, resultBytes)
	return ToolLoadForTest{Bytes: l.bytes, Tokens: l.tokens, Bound: l.bound, Exceeds: l.exceeds()}
}

// SetMaxResultBytes replaces tools.max_result_bytes of the running engine.
// A step that begins afterwards runs under the new limit; a call already
// running keeps the limit it was given.
func (e *Engine) SetMaxResultBytes(n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.roster.Tools == nil {
		e.roster.Tools = &config.ToolsConfig{}
	}
	e.roster.Tools.MaxResultBytes = &n
}

// SetBeforeSendHook installs a hook that runs after a retrying attempt holds a
// pool slot and before the checks that precede its send. Call it before the
// first request.
func (e *Engine) SetBeforeSendHook(f func(attemptID string)) {
	e.beforeSendHook = f
}

// SetBeforeStartHook installs a hook that runs after the queue has decided a
// dispatch may be sent and taken its slot, and before the Tx that begins its
// attempt. It runs with the engine's lock held. Call it before the first
// request.
func (e *Engine) SetBeforeStartHook(f func(participant string)) {
	e.beforeStartHook = f
}

// MarkCancelled records the attempt as cancelled, as the terminal path does,
// without ending its turn.
func (e *Engine) MarkCancelled(attemptID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cancelled[attemptID] = true
}

// TakeSlot takes a slot in the participant's pool, as a send does, for a
// dispatch of no turn. The record is this engine's, in its own table: no
// dispatch the engine makes for itself is without a turn, so ReleaseSlot
// finds it there by that, and never a record of another engine's.
func (e *Engine) TakeSlot(participant string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &dispatch{participant: participant, seq: e.nextDispatchSeq()}
	e.takeSlot(d)
}

// ReleaseSlot gives back the slot this engine's TakeSlot took last for the
// participant, and nothing when none is held.
func (e *Engine) ReleaseSlot(participant string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := len(e.dispatches) - 1; i >= 0; i-- {
		if d := e.dispatches[i]; d.t == nil && d.participant == participant {
			e.releaseLocked(d)
			return
		}
	}
}

// Inflight is the number of slots the participant holds, across every turn.
func (e *Engine) Inflight(participant string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.holders(participant)
}

// DispatchRecord is a dispatch of the engine's table as a test reads it.
type DispatchRecord struct {
	TurnID      string
	Participant string
	AttemptID   string
	Phase       string
	Queued      bool
	Running     bool
}

// Dispatches is the engine's table of queued and slot-holding dispatches, in
// arrival order.
func (e *Engine) Dispatches() []DispatchRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]DispatchRecord, 0, len(e.dispatches))
	for _, d := range e.dispatches {
		r := DispatchRecord{Participant: d.participant, AttemptID: d.attemptID, Phase: d.phase, Queued: d.queued, Running: d.running && !d.rested}
		if d.t != nil {
			r.TurnID = d.t.id
		}
		out = append(out, r)
	}
	return out
}

// DispatchOf is the recorded dispatch of the attempt, found by its id, and
// whether there is one.
func (e *Engine) DispatchOf(attemptID string) (DispatchRecord, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.dispatchOf(attemptID)
	if d == nil {
		return DispatchRecord{}, false
	}
	r := DispatchRecord{Participant: d.participant, AttemptID: d.attemptID, Phase: d.phase, Queued: d.queued, Running: d.running && !d.rested}
	if d.t != nil {
		r.TurnID = d.t.id
	}
	return r, true
}

// SettleLateForTest settles a late result carrying usage for an attempt's
// current send, as a quarantined result is, in one Tx.
func (e *Engine) SettleLateForTest(turnID, attemptID string, usage *transport.Usage) error {
	return e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		_, err := e.settle(tx, emit, turnID, attemptID, usage, false, nil)
		return err
	})
}

// CoolingUntil is coolingUntil in a Tx of its own.
func (e *Engine) CoolingUntil(endpoint, model string) (c journal.Cooldown, ok bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		c, ok, err = e.coolingUntil(tx, endpoint, model)
		return err
	})
	return
}

// FlushSuspended ends what a suspension written to the journal directly
// stopped, as the commit of a result that suspended a row does.
func (e *Engine) FlushSuspended() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.suspensionPending = true
	e.flushSuspended()
}

// NotifyTrials runs the checks of what a trial blocked again, as the commit of
// a result that changed a trial does.
func (e *Engine) NotifyTrials() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.trialPending = true
	e.settleHealth()
}

// SetBeforeRefereeBeginHook installs a hook that runs, with the engine's lock
// held, after a referee request has passed its gate and before the Tx that
// begins it. Call it before the first request.
func (e *Engine) SetBeforeRefereeBeginHook(f func()) {
	e.beforeRefereeBeginHook = f
}

// RetryContextInputs builds a source turn's retry-note inputs and answer text
// from the journal, as the submit transaction does.
func RetryContextInputs(store *journal.Store, sourceID string) (answer string, note prompt.RetryNoteInput, err error) {
	err = store.Tx(func(tx *journal.Tx) error {
		in, err := retryContextInputsFor(tx, sourceID)
		answer, note = in.Answer, in.Note
		return err
	})
	return answer, note, err
}

// SetRetryTurnBeforeTxHook installs a hook that runs after a retry submit has
// read its source and before the submit transaction. It runs with the
// engine's lock held.
func (e *Engine) SetRetryTurnBeforeTxHook(f func()) {
	e.retryTurnBeforeTxHook = f
}

// OpenRetryContext returns the retry context the open turn keeps; ok is false
// when no turn is open or it carries none.
func (e *Engine) OpenRetryContext() (answer, note string, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.OpenRetryContextHeld()
}

// OpenRetryContextHeld is OpenRetryContext for a hook that runs with the
// engine's lock held.
func (e *Engine) OpenRetryContextHeld() (answer, note string, ok bool) {
	t := e.onlyOpen()
	if t == nil || t.retryContext == nil {
		return "", "", false
	}
	return t.retryContext.Answer, t.retryContext.Note, true
}

// ProjectBudgetRetry is ProjectBudget for a retry turn whose context is the
// given answer and note.
func (e *Engine) ProjectBudgetRetry(preset, input, answer, note string) (wire.SubmitReply, error) {
	eff, err := e.roster.Resolve(preset, "")
	if err != nil {
		return wire.SubmitReply{}, err
	}
	rec, err := e.projectBudget(eff, input, nil, 0, 0, &retryTurnContext{Answer: answer, Note: note}, e.testPins())
	if err != nil {
		return wire.SubmitReply{}, err
	}
	return wire.SubmitReply{EstimatedTokens: int64(rec.Projected), Phases: rec.Phases}, nil
}

// SetBeforeRunTurnHook installs a hook that runs on the turn's goroutine after
// its submit returned and before its first dispatch is scheduled. It runs
// without the engine's lock. Call it before the first request.
func (e *Engine) SetBeforeRunTurnHook(f func()) {
	e.beforeRunTurnHook = f
}

// SubmissionHash is the hash a submit's record is journaled under.
func SubmissionHash(req wire.SubmitRequest) (string, error) {
	return submissionHash(req)
}

// SetBeforeSelectionHook installs a hook that runs while a selected turn that
// would ask the selector is still selecting, before the engine chooses the
// fallback. Call it before the first request.
func (e *Engine) SetBeforeSelectionHook(f func()) {
	e.beforeSelectionHook = f
}

// SetAfterSelectionHook installs a hook that runs when the engine's choice
// for a selecting turn has finished, whether or not it chose.
func (e *Engine) SetAfterSelectionHook(f func()) {
	e.afterSelectionHook = f
}

// SelectorCharge is the selector's charge for a submit of input in the
// conversation, and the cause it is zero for, as a selected submit counts it.
func (e *Engine) SelectorCharge(conversationID, input string) (charge int, cause string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cfg, _ := e.roster.SelectorConfig()
	fallback, err := e.roster.Resolve(cfg.Fallback, "")
	if err != nil {
		return 0, "", err
	}
	err = e.tx(func(tx *journal.Tx, _ hub.Emit) error {
		doc, _, err := renderHistory(tx, conversationID, nil)
		if err != nil {
			return err
		}
		tainted, err := tx.ConversationFileTainted(conversationID)
		if err != nil {
			return err
		}
		charge, cause, err = e.selectorCharge(tx, e.clock.Now().UTC(), cfg, conversationID, input, doc, tainted, fallback.Deadlines.Turn.Duration)
		return err
	})
	return charge, cause, err
}

// SetReloadCheck installs the function that stands in for running the
// executable with -check as a child: it receives the check's context, which
// a stop signal or the requesting client's departure cancels, and returns
// what the child's run would. Call it before any Reload.
func (e *Engine) SetReloadCheck(f func(ctx context.Context) reload.Outcome) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.reloadCheckFn = f
}

// ErrStopTerminal is the error of a stop, or of a reload's admission, whose
// terminal transaction did not commit.
var ErrStopTerminal = errStopTerminal

// JournalClosed reports whether the engine has stopped writing to the
// journal, which a stop does once the grace period is over.
func (e *Engine) JournalClosed() bool {
	e.gate.Lock()
	defer e.gate.Unlock()
	return e.closed
}

// ManifestSearchHostForTest exposes manifestSearchHost to the external tests.
func ManifestSearchHostForTest(manifest string) string { return manifestSearchHost(manifest) }

// SetScreenerHook gives f each turn's screener as it is made, so a test can
// look at what the turn added to its public set. Call it before the first
// request.
func (e *Engine) SetScreenerHook(f func(*tools.URLScreener)) { e.screenerHook = f }

// SetBeforeTerminalEmit makes a test able to look into, and fail, the terminal
// transaction after its rows are written. Call it before the first request.
func (e *Engine) SetBeforeTerminalEmit(f func(tx *journal.Tx, turnID, state string) error) {
	e.beforeTerminalEmit = f
}

// SetTipBeforeInsertHook installs a hook that runs in a submit's transaction
// after its admission tests and before the second read of the tip.
func (e *Engine) SetTipBeforeInsertHook(f func(tx *journal.Tx)) {
	e.tipBeforeInsertHook = f
}

// ReplaysLegacy exposes replaysLegacy to the tests.
func ReplaysLegacy(req wire.SubmitRequest, priorHash string) (bool, error) {
	return replaysLegacy(req, priorHash)
}

// testPins reads the pin file as a submit does, for the projection helpers.
func (e *Engine) testPins() *mcp.Snapshot {
	if len(mcpServerNames(e.roster)) == 0 {
		return nil
	}
	snap, _, _ := readMCPPins(e.roster, e.rosterAbs)
	return snap
}

// FrozenEvidenceCallIDsForTest is the call ids a candidate frozen for the turn
// binds results of, for the author's phase.
func FrozenEvidenceCallIDsForTest(store *journal.Store, turnID, author string) ([]string, error) {
	var ids []string
	err := store.Tx(func(tx *journal.Tx) error {
		fi, err := frozenInputsFor(tx, turnID, author)
		for _, p := range fi.evidence {
			ids = append(ids, p.CallID)
		}
		return err
	})
	return ids, err
}

// PacketEvidenceForTest is the author evidence a reviewer is sent for the turn.
func PacketEvidenceForTest(store *journal.Store, turnID, author string) (string, error) {
	var out string
	err := store.Tx(func(tx *journal.Tx) error {
		p, err := packetFor(tx, turnID, author)
		out = p.evidence
		return err
	})
	return out, err
}

// IsDescribeResultForTest says whether a call's outcome is an mcp_describe's
// result, which no participant but the caller is sent.
var IsDescribeResultForTest = isDescribeResult

// MCPCallsUsed is the count of MCP calls charged to participant in the open
// turn, as mcp.max_calls is checked against it, or -1 when no turn is open.
func (e *Engine) MCPCallsUsed(participant string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.onlyOpen()
	if t == nil {
		return -1
	}
	return t.mcpCalls[participant]
}

// ReviewerCallsUsed is the count of tool calls charged to participant id in
// the reviewer's scope of the open turn, as tools.max_reviewer_calls is
// checked against it: the current round of review, or the current proposal or
// critique phase of a deliberate turn. It is -1 when no turn is open.
func (e *Engine) ReviewerCallsUsed(id string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.onlyOpen()
	if t == nil {
		return -1
	}
	return t.reviewerCalls[id]
}

// AuthorCallsUsed is the count of tool calls charged to the author of the open
// turn, as tools.max_calls_per_turn is checked against it, or -1 when no turn
// is open.
func (e *Engine) AuthorCallsUsed() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.onlyOpen()
	if t == nil {
		return -1
	}
	return t.toolCallsUsed
}

// ProjectedIndex is the index message and the built-in definitions the
// submit-time projection counts for the author's set of the named preset,
// built from the pin file as a submit reads it: a line for every pinned tool
// the roster grants the set, before the turn's listing exists.
func (e *Engine) ProjectedIndex(preset string) (*transport.Message, []transport.Tool, error) {
	eff, err := e.roster.Resolve(preset, "")
	if err != nil {
		return nil, nil, err
	}
	return e.mcpProjectionIndex(eff.Preset, eff.Preset.Tools, e.testPins())
}

// OpenRegistry returns the ids of the turns in the registry of open turns, in
// submission order.
func (e *Engine) OpenRegistry() (ids []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, t := range e.turns {
		ids = append(ids, t.id)
	}
	return ids
}
