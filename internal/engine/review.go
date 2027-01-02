package engine

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/candidate"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/deliberate"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/verdict"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	reasonReviewerFailed = "reviewer_failed:"
	reasonBlock          = "block:"
	reasonRevision       = "revision_request:"
	reasonMalformed      = "malformed_twice:"

	maxDelimiterTries = 8
)

// reviewerDispatch is one begun reviewer attempt.
type reviewerDispatch struct {
	participant string
	attemptID   string
	req         transport.CompleteRequest
	// limited marks a reviewer attempt sent without definitions because the
	// reviewer reached its bound; toolsInPlay marks any attempt of a review
	// the preset gives lookups, whatever that attempt itself carries.
	limited     bool
	toolsInPlay bool
	// delimiter is the one fencing the candidate in the review's first
	// attempt, which a later attempt and a repair rebuild the prompt with.
	delimiter string
}

// reviewerStep is the executed lookup step a reviewer's next attempt carries:
// the request and result it answered and the outcome of its calls.
type reviewerStep struct {
	prior     transport.CompleteRequest
	res       transport.CompleteResult
	out       toolStepOutcome
	delimiter string
}

func (e *Engine) participantConfig(id string) config.Participant {
	for _, p := range e.roster.Participants {
		if p.ID == id {
			return p
		}
	}
	// The selector is no participant, but its attempts are scheduled, held and
	// scoped as a participant's on its identity and pool.
	if sel, ok := e.roster.SelectorConfig(); ok && id == manifest.SelectorLabel(sel.Endpoint, sel.Model) {
		return config.Participant{ID: id, Endpoint: sel.Endpoint, Model: sel.Model, Route: "api", Pool: sel.Pool}
	}
	return config.Participant{}
}

// completeAuthorReview runs accept and gate for the author's result in a
// review-mode turn and, when it passes, freezes the candidate. It reports
// whether reviewers should be dispatched (proceed) or whether the result is
// an accepted tool step whose calls the caller now executes (step). A turn it
// does not carry on either way is either ended here or already terminal.
func (e *Engine) completeAuthorReview(t *openTurn, attemptID string, req transport.CompleteRequest, res transport.CompleteResult, fail *failure) (proceed, step bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	expected := e.built.Participants[t.author].Expected
	gate := transport.CheckResult(req, res, expected)
	isDeliberate := t.mode == config.ModeDeliberate
	// A call in the integrator's reply is a step to execute, as an author's
	// is. The refusal of a step nothing was offered for follows below.
	isToolStep := gate == nil && transport.IsToolStep(res)
	failed := gate != nil || (isDeliberate && fail != nil)

	var hash, candidateID string
	var account *prompt.AuthorToolsAccount
	var delibDoc, disposition []byte
	var text string
	var round, frozenVersion int
	var lines []string
	var quarantined, ended, exceeded bool
	var term *terminal
	var held *hold
	var endReason string
	var repair bool
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		hash, candidateID, round, frozenVersion, lines = "", "", 0, 0, nil
		quarantined, ended, exceeded, term, held = false, false, false, nil, nil
		endReason, repair = "", false
		accepted, err := e.acceptResult(tx, t, attemptID, req.Envelope.Epoch, outputOf(res))
		if err != nil {
			return err
		}
		if !accepted {
			quarantined = true
			exceeded, err = e.settleQuarantined(tx, emit, t.id, attemptID, res, fail)
			return err
		}
		if exceeded, err = e.settle(tx, emit, t.id, attemptID, res.Usage, true, fail); err != nil {
			return err
		}
		if err := e.recordCompletion(tx, emit, t.id, t.author, attemptID, res, gate); err != nil {
			return err
		}
		if held, err = e.failedIn(tx, emit, t.author, attemptID, res, fail); err != nil {
			return err
		}
		if err := e.announceRest(tx, emit, t.author, fail, e.lastInflight(t.author)); err != nil {
			return err
		}
		if isToolStep {
			// Tool step accepted but not frozen as a candidate; text is
			// journaled. Its calls run after this transaction commits.
			if err = tx.SetAttemptText(attemptID, res.Text); err != nil {
				return err
			}
			if endReason = e.toolStepRefusal(t, req); endReason != "" {
				if isDeliberate && endReason == reasonToolStepNotOffered {
					endReason = reasonIntegrationFailed + t.author
				}
				ended = true
				term, err = e.endIn(tx, emit, t, StateIncomplete, endReason)
			}
			return err
		}
		if failed {
			ended = true
			endReason = reasonAuthorFailed + authorFailedStatus(res, gate)
			if isDeliberate {
				endReason = reasonIntegrationFailed + t.author
			}
			term, err = e.endIn(tx, emit, t, StateIncomplete, endReason)
			return err
		}
		text = res.Text
		disposition = nil
		if isDeliberate {
			// Only a result that passed acceptance and the gate is parsed. The
			// raw result is kept whole whether or not it parses.
			if err = tx.SetAttemptText(attemptID, res.Text); err != nil {
				return err
			}
			var answer []byte
			if answer, disposition, err = deliberate.ParseEnvelope([]byte(res.Text)); err != nil {
				if _, ok := deliberate.ReasonOf(err); !ok {
					return err
				}
				// One repair per integration attempt; a repair is itself
				// repaired never.
				var attempt *journal.AttemptRow
				if attempt, err = tx.GetAttempt(attemptID); err != nil {
					return err
				}
				if attempt.RepairOf == nil {
					repair = true
					return nil
				}
				ended = true
				endReason = reasonIntegrationMalformed + t.author
				term, err = e.endIn(tx, emit, t, StateIncomplete, endReason)
				return err
			}
			text = string(answer)
		}
		fi, err := frozenInputsFor(tx, t.id, t.author)
		if err != nil {
			return err
		}
		frozenVersion = fi.version
		switch {
		case e.changeLines != nil:
			lines = e.changeLines(res)
		case len(fi.lines) > 0:
			lines = fi.lines
		default:
			lines = authorChangeLines(res)
		}
		if t.revising && sameRevision(t.candidate, t.changeLines, text, lines) {
			// The author produced nothing new; the human decides with the
			// blocks still open.
			ended = true
			endReason = reasonRevisionUnchanged
			term, err = e.endIn(tx, emit, t, StateIncomplete, endReason)
			return err
		}
		if t.revising {
			round = t.round + 1
		}
		var atts []journal.Attachment
		if atts, err = tx.TurnAttachments(t.id); err != nil {
			return err
		}
		var delibHash string
		if isDeliberate {
			if delibDoc, err = e.deliberationDocument(t, disposition); err != nil {
				return err
			}
			delibHash = deliberate.Hash(delibDoc)
		}
		var effectsHash string
		if effectsHash, err = stagedEffectsHash(t.effects); err != nil {
			return err
		}
		hash, err = candidate.Hash(candidate.Identity{
			ManifestHash:     e.manifestHash,
			TurnID:           t.id,
			AuthorAttemptID:  attemptID,
			ContextHash:      t.contextHash,
			Round:            round,
			Content:          []byte(text),
			DeliberationHash: delibHash,
			EffectsHash:      effectsHash,
			Evidence:         fi.evidence,
			ChangesHash:      fi.changesHash,
			Attachments:      attachmentsForCandidate(atts),
		})
		if err != nil {
			return err
		}
		if t.revising {
			var turn *journal.TurnRow
			if turn, err = tx.GetTurn(t.id); err != nil {
				return err
			}
			candidateID, err = tx.SetLatestCandidate(t.id, text, hash, round, turn.CandidateID)
		} else {
			candidateID, err = tx.FreezeCandidate(t.id, text, hash)
		}
		if err != nil {
			return err
		}
		if err := e.writeAuthorFigures(tx, t); err != nil {
			return err
		}
		if account, err = readReviewerAccount(tx, t); err != nil {
			return err
		}
		if isDeliberate {
			if err := e.bindDeliberation(tx, t, attemptID, candidateID, round+1, disposition, delibHash); err != nil {
				return err
			}
		}
		if len(fi.changes) > 0 {
			if _, err := tx.FreezeChangeSet(t.id, candidateID, fi.snapshotHash, fi.changesHash); err != nil {
				return err
			}
		}
		if err := emit(t.id, wire.EventKindCandidateFrozen, wire.EvCandidateFrozen{TurnID: t.id, CandidateHash: hash}); err != nil {
			return err
		}
		if err := emitTurnState(tx, emit, t.id, StateCandidateFrozen, nil); err != nil {
			return err
		}
		if isDeliberate {
			// Final review follows: the turn is in the review phase from here.
			return tx.SetDeliberationPhase(t.id, journal.PhaseReview)
		}
		return nil
	})
	e.attemptDone(t, attemptID)
	if err == nil && exceeded {
		e.markExceeded(t.author)
	}
	if err != nil {
		e.finishLocked(t, StateIncomplete, reasonAuthorFailed+"error")
		return false, false
	}
	if quarantined {
		// The turn already ended; release reports the author idle.
		e.lateCommitted(attemptID, res)
		return false, false
	}
	e.failedCommitted(t, t.author, fail, held)
	e.endRunning(attemptID)
	if ended {
		e.commitTerminal(t, term)
		e.launchCancels(term)
		// A revision's author failed or changed nothing: the candidate and its
		// reviews exist, so the terminal state is delivered (none before one).
		e.deliverTerminal(t, StateIncomplete, endReason)
		return false, false
	}
	if isToolStep {
		return false, true
	}
	if repair {
		t.integrationRepair = &integrationRepair{req: req, malformed: res.Text}
		return false, false
	}
	t.candidate = text
	t.candidateHash = hash
	t.account = account
	t.candidateID = candidateID
	t.frozenVersion = frozenVersion
	t.changeLines = lines
	if isDeliberate {
		t.disposition = string(disposition)
	}
	if t.revising {
		t.revising = false
		t.round = round
		t.resetRound()
	}
	return true, false
}

// runReviewers hands every required reviewer's dispatch to the scheduler, in
// order. Each runs when its pool has room and queues otherwise.
func (e *Engine) runReviewers(t *openTurn) {
	e.mu.Lock()
	defer e.mu.Unlock()
	itemReason, err := e.excuseBeforeDispatch(t)
	if err != nil {
		failureReason := reasonReviewerFailed + "excusal:error"
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
		return
	}
	if itemReason != "" {
		e.finishLocked(t, StateIncomplete, itemReason)
		return
	}
	if reason, broken := t.floorBroken(); broken {
		e.finishLocked(t, StateIncomplete, reason)
		return
	}
	for _, id := range t.required {
		if !e.isOpen(t) {
			return
		}
		if _, out := t.excused[id]; out {
			continue
		}
		if err := e.schedule(t, id, phaseReview, func() { e.startReviewer(t, id) }); err != nil {
			failureReason := reasonReviewerFailed + id + ":error"
			log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
			e.finishLocked(t, StateIncomplete, failureReason)
			return
		}
	}
}

// startReviewer begins the reviewer's attempt and calls the adapter on its
// own goroutine. It runs with e.mu held and the pool slot taken.
func (e *Engine) startReviewer(t *openTurn, id string) {
	d, err := e.beginReviewer(t, id, t.reviewersBegun+1 == t.reviewing())
	if err != nil {
		if e.requeueCooling(t, id, err, func() { e.startReviewer(t, id) }) {
			return
		}
		if r, ok := asRefusal(err); ok {
			e.finishBudget(t, r)
			e.releaseLocked(t, id, "")
			return
		}
		// A dispatch removed from the queue because the reviewer became
		// suspended, before any request of its review was sent.
		if errors.Is(err, errMemberSuspended) && t.excusalAllowed() {
			if cause, ok := e.suspendedCause(id); ok {
				e.excuseReviewer(t, id, "suspended:"+cause, nil, true)
				e.releaseLocked(t, id, "")
				return
			}
		}
		failureReason := reasonReviewerFailed + id + ":" + failStatus(err)
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
		e.releaseLocked(t, id, "")
		return
	}
	t.reviewersBegun++
	go e.runReviewer(t, d)
}

// runReviewer calls the reviewer and handles its result. The slot is given
// back when Complete has returned and its result handled. A repair goes back
// through the scheduler, so it queues behind work already waiting in its pool.
func (e *Engine) runReviewer(t *openTurn, d reviewerDispatch) {
	res, fail := e.complete(t, d.participant, d.req)
	repair, step := e.completeReviewer(t, d, res, fail)
	if step {
		e.executeReviewerStep(t, d, res)
		return
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.releaseLocked(t, d.participant, d.attemptID)
	if repair == nil || !e.isOpen(t) {
		return
	}
	err := e.schedule(t, d.participant, phaseReview, func() { e.startRepair(t, d, *repair) })
	if err != nil {
		failureReason := fmt.Sprintf("%s%s:error", reasonReviewerFailed, d.participant)
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
	}
}

// startRepair begins the repair attempt for a malformed verdict and calls the
// adapter on its own goroutine. It runs with e.mu held and the pool slot
// taken.
func (e *Engine) startRepair(t *openTurn, orig reviewerDispatch, original string) {
	var rd *reviewerDispatch
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := e.refuseSend(tx, orig.participant); err != nil {
			return err
		}
		var err error
		rd, err = e.beginRepair(tx, emit, t, orig, original)
		return err
	})
	if err != nil {
		// A repair that cannot be sent for a cooldown that outlasts the
		// turn fails the reviewer, never excuses it.
		if errors.Is(err, errScopeCooling) && e.coolingPastDeadline(t, orig.participant) {
			err = errRateLimited
		}
		if e.requeueCooling(t, orig.participant, err, func() { e.startRepair(t, orig, original) }) {
			return
		}
		if r, ok := asRefusal(err); ok {
			e.finishBudget(t, r)
		} else {
			failureReason := fmt.Sprintf("%s%s:%s", reasonReviewerFailed, orig.participant, failStatus(err))
			log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
			e.finishLocked(t, StateIncomplete, failureReason)
		}
		e.releaseLocked(t, orig.participant, "")
		return
	}
	e.markRunning(t, orig.participant, rd.attemptID, phaseReview)
	e.armAttempt(t, rd.attemptID, rd.req.Deadline)
	go e.runReviewer(t, *rd)
}

// beginReviewer records the request message and the attempt for one
// reviewer in one transaction. e.mu is held.
func (e *Engine) beginReviewer(t *openTurn, id string, last bool) (reviewerDispatch, error) {
	return e.dispatchReviewer(t, id, nil, last)
}

// dispatchReviewer records one reviewer attempt in one transaction: the first
// of its review of the candidate when step is nil, otherwise the one carrying
// an executed lookup step and its results. The attempt carries the lookup
// definitions the preset gives reviewers, or none and the statement that no
// further lookups are available once the reviewer's bound is reached. A
// continuation is checked by reservation alone. e.mu is held.
func (e *Engine) dispatchReviewer(t *openTurn, id string, step *reviewerStep, last bool) (reviewerDispatch, error) {
	p := e.participantConfig(id)
	maxOut := budget.ClampOutput(*t.eff.Budgets.ReviewerMaxOutputTokens, e.built.Participants[id].OutputBound)
	deadline := e.attemptDeadline(t)

	defs, boundSpent, err := e.reviewerToolDefs(t, id)
	if err != nil {
		return reviewerDispatch{}, err
	}
	limited := boundSpent
	if step != nil && step.out.limited {
		defs, limited = nil, true
	}

	var d reviewerDispatch
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		if err := e.refuseSend(tx, id); err != nil {
			return err
		}
		turn, err := tx.GetTurn(t.id)
		if err != nil {
			return err
		}
		var delimiter string
		if step != nil {
			delimiter = step.delimiter
		} else {
			// The packet is regenerated from the journal at every dispatch,
			// never from the live workspace.
			if t.pkt, err = packetFor(tx, t.id, t.author); err != nil {
				return err
			}
			// The diffs are file-derived content given as evidence: canary
			// material for the turn's web queries (v5 delta section 6, check
			// 1). The whole rendered diff is material, exactly as the reviewer
			// is given it: the body with its +/- prefixes and the ---/+++
			// headers. So from the first review on, a staged path's name is
			// canary material too, though the write that staged it did not
			// make it so. A lookup step's continuation keeps the packet.
			if t.screener != nil {
				t.screener.AddBytes(tools.RouteDiff, []byte(t.pkt.diffs))
			}
			if delimiter, err = e.newDelimiter(t); err != nil {
				return err
			}
		}
		attemptID, err := e.beginSend(tx, journal.AttemptParams{
			TurnID:          t.id,
			Participant:     id,
			Phase:           phaseReview,
			Epoch:           turn.Epoch,
			Deadline:        &deadline,
			Delimiter:       delimiter,
			MaxOutputTokens: maxOut,
		})
		if err != nil {
			return err
		}
		var msgs []transport.Message
		var request string
		if step == nil {
			blocks, err := tx.ReviewerOpenBlocks(t.id, id)
			if err != nil {
				return err
			}
			if msgs, err = e.firstReviewMessages(t, id, attemptID, delimiter, blocks); err != nil {
				return err
			}
			if limited {
				msgs = append(msgs, transport.Message{Role: "user", Content: reviewerLimitStatement})
			}
			// The journaled request is the user message: the request and the
			// candidate, fenced.
			request = msgs[len(msgs)-1].Content
		} else {
			if msgs, request, err = e.toolStepMessages(step.prior, step.res, step.out, false); err != nil {
				return err
			}
			// The attempt id the verdict must echo is this attempt's, not
			// the earlier attempt's the carried messages name.
			msgs = withCurrentAttemptID(msgs, step.prior.Envelope.AttemptID, attemptID)
			note := reviewerAttemptNote(attemptID)
			switch {
			case boundSpent:
				note = reviewerLimitStatement + "\n" + note
			case step.out.limited:
				note = reviewerAllowanceStatement + "\n" + note
			case step.out.priced:
				note += "\n" + allowanceLineFor(step.out.residual)
			}
			msgs = append(msgs, transport.Message{Role: "user", Content: note})
			request += note
		}
		var prior *transport.CompleteRequest
		if step != nil {
			prior = &step.prior
		}
		if msgs, err = e.withMCPIndex(t, mcpSetReviewerTools, t.eff.Preset.ReviewerTools, id, prior, msgs, defs); err != nil {
			return err
		}
		estimated, err := e.reserve(tx, t, id, msgs, defs, maxOut)
		if err != nil {
			return err
		}
		if err := tx.SetAttemptEstimate(attemptID, estimated); err != nil {
			return err
		}
		msgID, sum, size, err := tx.AppendMessage(t.id, phaseReview, senderEngine, []string{id}, []byte(request), nil)
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindMessageAppended, wire.EvMessageAppended{
			MsgID:   msgID,
			TurnID:  t.id,
			Phase:   phaseReview,
			Sender:  senderEngine,
			SHA256:  sum,
			ByteLen: int64(size),
		}); err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindAttemptBegun, wire.EvAttemptBegun{
			AttemptID:             attemptID,
			Participant:           id,
			Phase:                 phaseReview,
			Epoch:                 int64(turn.Epoch),
			Deadline:              deadline.Format(time.RFC3339Nano),
			MaxOutputTokens:       int64(maxOut),
			EstimatedPromptTokens: int64(estimated),
		}); err != nil {
			return err
		}
		if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{
			Participant: id,
			State:       ParticipantRunning,
		}); err != nil {
			return err
		}
		if step == nil && last {
			excused, err := ExcusalsWire(tx, t.id)
			if err != nil {
				return err
			}
			if err := emit(t.id, wire.EventKindTurnState, wire.EvTurnState{TurnID: t.id, State: StateReviewersDispatched, Excused: excused}); err != nil {
				return err
			}
		}
		d = reviewerDispatch{
			participant: id,
			attemptID:   attemptID,
			limited:     limited,
			delimiter:   delimiter,
			toolsInPlay: limited || len(defs) > 0,
			req: transport.CompleteRequest{
				Envelope: transport.AttemptEnvelope{
					Participant:   id,
					TurnID:        t.id,
					Phase:         phaseReview,
					Epoch:         turn.Epoch,
					AttemptID:     attemptID,
					CandidateHash: t.candidateHash,
				},
				Model:           p.Model,
				Messages:        msgs,
				Tools:           defs,
				MaxOutputTokens: maxOut,
				Deadline:        deadline,
			},
		}
		return nil
	})
	if err != nil {
		return reviewerDispatch{}, err
	}
	e.markRunning(t, id, d.attemptID, phaseReview)
	e.armAttempt(t, d.attemptID, d.req.Deadline)
	return d, nil
}

// executeReviewerStep runs a reviewer's accepted lookup step with the
// reviewer's pool slot still taken and e.mu not held, as executeToolStep does
// for the author, and hands the reviewer's next attempt, carrying the
// results, to the scheduler. The reviewer's calls count against its own bound
// for this round, and no other participant sees them.
func (e *Engine) executeReviewerStep(t *openTurn, d reviewerDispatch, res transport.CompleteResult) {
	e.mu.Lock()
	remaining := e.reviewerCallsRemaining(t, d.participant)
	hook := e.beforeEffect
	var patterns []string
	if e.roster != nil && e.roster.Tools != nil {
		patterns = e.roster.Tools.ProtectedPaths
	}
	e.mu.Unlock()

	out, err := e.performToolStep(t, roleReviewer, d.participant, d.req, d.attemptID, res, remaining, patterns, hook)

	e.mu.Lock()
	defer e.mu.Unlock()
	id := d.participant
	if !e.isOpen(t) {
		e.releaseLocked(t, id, d.attemptID)
		return
	}
	switch {
	case err == nil && out.refusal != nil:
		e.finishBudget(t, out.refusal)
	case errors.Is(err, errToolStepIDs):
		e.finishLocked(t, StateIncomplete, reasonReviewerFailed+id+":tool_call_ids")
	case err != nil:
		failureReason := reasonReviewerFailed + id + ":error"
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
	case out.ended != "":
		e.finishLocked(t, StateIncomplete, reasonReviewerFailed+id+":tool_step:"+out.ended)
	default:
		if t.reviewerCalls == nil {
			t.reviewerCalls = map[string]int{}
		}
		t.reviewerCalls[id] += out.used
		if t.excusalAllowed() {
			// It became suspended while the tools ran, or is cooling past
			// the deadline: its continuation cannot be sent and none is
			// created.
			if cause, ok := e.continuationBlock(t, id); ok {
				e.excuseReviewer(t, id, cause, &d.attemptID, false)
				e.releaseLocked(t, id, d.attemptID)
				return
			}
		}
		e.releaseLocked(t, id, d.attemptID)
		step := &reviewerStep{prior: d.req, res: res, out: out, delimiter: d.delimiter}
		if err := e.schedule(t, id, phaseReview, func() { e.startReviewerStep(t, id, step) }); err != nil {
			failureReason := reasonReviewerFailed + id + ":error"
			log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
			e.finishLocked(t, StateIncomplete, failureReason)
		}
		return
	}
	e.releaseLocked(t, id, d.attemptID)
}

// startReviewerStep begins the reviewer attempt that follows an executed
// lookup step and calls the adapter on its own goroutine. It runs with e.mu
// held and the pool slot taken. A continuation the context admission
// refuses fails that reviewer: its lookups cannot be answered, and the turn
// does not go on without it.
func (e *Engine) startReviewerStep(t *openTurn, id string, step *reviewerStep) {
	d, err := e.dispatchReviewer(t, id, step, false)
	if err != nil {
		if (errors.Is(err, errMemberSuspended) || errors.Is(err, errScopeCooling)) && t.excusalAllowed() {
			if cause, ok := e.continuationBlock(t, id); ok {
				prior := step.prior.Envelope.AttemptID
				e.excuseReviewer(t, id, cause, &prior, false)
				e.releaseLocked(t, id, d.attemptID)
				return
			}
		}
		if e.requeueCooling(t, id, err, func() { e.startReviewerStep(t, id, step) }) {
			return
		}
		if r, ok := asRefusal(err); ok && r.kind == budgetContext {
			e.launchCancels(e.endLocked(t, StateIncomplete, reasonReviewerFailed+id+":context_admission", func(tx *journal.Tx, emit hub.Emit) error {
				return emit(t.id, wire.EventKindBudget, r.event(t.id))
			}))
		} else if ok {
			e.finishBudget(t, r)
		} else {
			failureReason := reasonReviewerFailed + id + ":" + failStatus(err)
			log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
			e.finishLocked(t, StateIncomplete, failureReason)
		}
		e.releaseLocked(t, id, d.attemptID)
		return
	}
	go e.runReviewer(t, d)
}

// firstReviewMessages builds a reviewer's first request for the current
// candidate, or re-reviews a revision. A deliberate turn's reviewer also receives every proposal, every
// critique and the candidate's disposition; the user message is kept for the
// reviewer's repair. The integrator is never a reviewer here: only
// t.required are dispatched.
func (e *Engine) firstReviewMessages(t *openTurn, id, attemptID, delimiter string, blocks []journal.ReviewerBlock) ([]transport.Message, error) {
	if t.mode != config.ModeDeliberate {
		return t.reviewerMessages(attemptID, delimiter, blocks)
	}
	own := slices.Index(t.proposers, id)
	var msgs []transport.Message
	var err error
	if t.round == 0 {
		msgs, err = prompt.DeliberateReview(t.reviewInput(attemptID, delimiter), t.proposals, t.critiques, t.disposition, own, e.rand)
	} else {
		msgs, err = prompt.DeliberateReReview(t.reviewerRevisionInput(attemptID, delimiter, blocks), t.proposals, t.critiques, t.disposition, own, e.rand)
	}
	if err != nil {
		return nil, err
	}
	if t.deliberateReviews == nil {
		t.deliberateReviews = map[string]string{}
	}
	t.deliberateReviews[id] = msgs[1].Content
	return msgs, nil
}

// newDelimiter returns a delimiter that appears in neither the request nor
// the candidate. The attempt id does not affect the collision check, so a
// placeholder stands in for it until the attempt row exists.
func (e *Engine) newDelimiter(t *openTurn) (string, error) {
	for range maxDelimiterTries {
		delimiter, err := prompt.NewDelimiter(e.rand)
		if err != nil {
			return "", err
		}
		_, err = t.reviewerMessages("pending", delimiter, nil)
		if errors.Is(err, prompt.ErrDelimiterCollision) {
			continue
		}
		return delimiter, err
	}
	return "", prompt.ErrDelimiterCollision
}

// beginRepair creates a repair attempt for a malformed verdict and returns
// a reviewerDispatch for it.
func (e *Engine) beginRepair(tx *journal.Tx, emit hub.Emit, t *openTurn, originalDispatch reviewerDispatch, originalOutput string) (*reviewerDispatch, error) {
	p := e.participantConfig(originalDispatch.participant)
	maxOut := budget.ClampOutput(*t.eff.Budgets.ReviewerMaxOutputTokens, e.built.Participants[originalDispatch.participant].OutputBound)
	deadline := e.attemptDeadline(t)

	turn, err := tx.GetTurn(t.id)
	if err != nil {
		return nil, err
	}

	originalAttempt, err := tx.GetAttempt(originalDispatch.attemptID)
	if err != nil {
		return nil, err
	}

	var delimiter string
	if originalAttempt.Delimiter != nil {
		delimiter = *originalAttempt.Delimiter
	}

	repairAttemptID, err := e.beginSend(tx, journal.AttemptParams{
		TurnID:          t.id,
		Participant:     originalDispatch.participant,
		Phase:           phaseReview,
		Epoch:           turn.Epoch,
		Deadline:        &deadline,
		Delimiter:       delimiter,
		MaxOutputTokens: maxOut,
		RepairOf:        originalDispatch.attemptID,
	})
	if err != nil {
		return nil, err
	}
	blocks, err := tx.ReviewerOpenBlocks(t.id, originalDispatch.participant)
	if err != nil {
		return nil, err
	}
	msgs, err := t.repairMessages(originalDispatch.attemptID, delimiter, blocks, originalOutput, repairAttemptID)
	if err != nil {
		return nil, err
	}
	if user, ok := t.deliberateReviews[originalDispatch.participant]; ok {
		// The repair carries the deliberate review's or re-review's user message.
		msgs[1].Content = user
		t.addDeliberateAccountNote(msgs)
	}
	// The repair carries the reviewer's own earlier lookups: whatever its
	// original request held after the prompt, and so none of another
	// participant's.
	msgs = withReviewerExchange(msgs, dropMCPIndex(originalDispatch.req.Messages, originalDispatch.req.Tools))
	// A repair carries no tool definitions.
	estimated, err := e.reserve(tx, t, originalDispatch.participant, msgs, nil, maxOut)
	if err != nil {
		return nil, err
	}
	if err := tx.SetAttemptEstimate(repairAttemptID, estimated); err != nil {
		return nil, err
	}
	content := []byte(msgs[len(msgs)-1].Content)
	msgID, sum, size, err := tx.AppendMessage(t.id, phaseReview, senderEngine, []string{originalDispatch.participant}, content, nil)
	if err != nil {
		return nil, err
	}
	if err := emit(t.id, wire.EventKindMessageAppended, wire.EvMessageAppended{
		MsgID:   msgID,
		TurnID:  t.id,
		Phase:   phaseReview,
		Sender:  senderEngine,
		SHA256:  sum,
		ByteLen: int64(size),
	}); err != nil {
		return nil, err
	}
	repairOfPtr := &originalDispatch.attemptID
	if err := emit(t.id, wire.EventKindAttemptBegun, wire.EvAttemptBegun{
		AttemptID:             repairAttemptID,
		Participant:           originalDispatch.participant,
		Phase:                 phaseReview,
		Epoch:                 int64(turn.Epoch),
		Deadline:              deadline.Format(time.RFC3339Nano),
		MaxOutputTokens:       int64(maxOut),
		EstimatedPromptTokens: int64(estimated),
		RepairOf:              repairOfPtr,
	}); err != nil {
		return nil, err
	}
	if err := emit("", wire.EventKindParticipantState, wire.EvParticipantState{
		Participant: originalDispatch.participant,
		State:       ParticipantRunning,
	}); err != nil {
		return nil, err
	}
	return &reviewerDispatch{
		participant: originalDispatch.participant,
		attemptID:   repairAttemptID,
		req: transport.CompleteRequest{
			Envelope: transport.AttemptEnvelope{
				Participant:   originalDispatch.participant,
				TurnID:        t.id,
				Phase:         phaseReview,
				Epoch:         turn.Epoch,
				AttemptID:     repairAttemptID,
				CandidateHash: t.candidateHash,
			},
			Model:           p.Model,
			Messages:        msgs,
			MaxOutputTokens: maxOut,
			Deadline:        deadline,
		},
		toolsInPlay: originalDispatch.toolsInPlay,
		delimiter:   delimiter,
	}, nil
}

// completeReviewer runs accept, gate, parse and the decision for one
// reviewer's result in one transaction.
func (e *Engine) completeReviewer(t *openTurn, d reviewerDispatch, res transport.CompleteResult, fail *failure) (repairText *string, step bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	expected := e.built.Participants[d.participant].Expected
	gate := transport.CheckResult(d.req, res, expected)
	isToolStep := gate == nil && transport.IsToolStep(res)

	var quarantined, approvedNow, exceeded, revise bool
	var endState, endReason, kind string
	var repair bool
	var excusedCause string
	var evidenceResults map[string]string
	var acceptedEvidence string
	var term *terminal
	var held *hold
	// Everything the closure decides is held in locals and applied to the open
	// turn once the transaction has committed, so a retried or rolled-back
	// transaction leaves the turn's memory as it found it.
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		quarantined, approvedNow, revise, endState, endReason, kind = false, false, false, "", "", ""
		repair, step, exceeded, term, held = false, false, false, nil, nil
		excusedCause = ""
		evidenceResults, acceptedEvidence = nil, ""
		accepted, err := e.acceptResult(tx, t, d.attemptID, d.req.Envelope.Epoch, outputOf(res))
		if err != nil {
			return err
		}
		if !accepted {
			quarantined = true
			if exceeded, err = e.settleQuarantined(tx, emit, t.id, d.attemptID, res, fail); err != nil {
				return err
			}
			// The slot's release reports the participant idle.
			return emitCompleted(emit, t.id, d.attemptID, res, nil)
		}
		if exceeded, err = e.settle(tx, emit, t.id, d.attemptID, res.Usage, true, fail); err != nil {
			return err
		}
		if err := e.recordCompletion(tx, emit, t.id, d.participant, d.attemptID, res, gate); err != nil {
			return err
		}
		if err := tx.SetAttemptText(d.attemptID, res.Text); err != nil {
			return err
		}
		if held, err = e.failedIn(tx, emit, d.participant, d.attemptID, res, fail); err != nil {
			return err
		}
		if err := e.announceRest(tx, emit, d.participant, fail, e.lastInflight(d.participant)); err != nil {
			return err
		}
		if isToolStep {
			// A lookup step is accepted but not parsed as a verdict; its text
			// is journaled and nothing of it is delivered. Its calls run once
			// this transaction commits, when the attempt offered definitions.
			// A reply that carries calls to an attempt sent without them
			// fails the reviewer when lookups were in play for it, and
			// otherwise ends the turn as a step nothing was offered for.
			switch {
			case len(d.req.Tools) > 0:
				step = true
				return nil
			case d.limited:
				endReason = reasonReviewerFailed + d.participant + ":tool_calls_when_limited"
			case d.toolsInPlay:
				endReason = reasonReviewerFailed + d.participant + ":tool_calls_in_repair"
			default:
				endReason = reasonToolStepNotOffered
			}
			endState = StateIncomplete
			term, err = e.endIn(tx, emit, t, endState, endReason)
			return err
		}
		if gate != nil {
			// An attempt that finally fails in an excusable class excuses its
			// reviewer, unless it is a repair: the review had returned its
			// result by then.
			if cause, ok := failureExcusal(fail); ok && t.excusalAllowed() {
				attempt, err := tx.GetAttempt(d.attemptID)
				if err != nil {
					return err
				}
				item, open, err := openItemReason(tx, t, d.participant)
				if err != nil {
					return err
				}
				if attempt.RepairOf == nil && open {
					// An open item is never excused: the turn ends with it.
					endState, endReason = StateIncomplete, item
					term, err = e.endIn(tx, emit, t, endState, endReason)
					return err
				}
				if attempt.RepairOf == nil && t.excusalAllowed() {
					excusedCause = cause
					if err := e.excuseIn(tx, emit, t, d.participant, cause, &d.attemptID); err != nil {
						return err
					}
					if endState, endReason, revise, err = e.afterExcusal(tx, t, d.participant); err != nil {
						return err
					}
					if endState != "" {
						term, err = e.endIn(tx, emit, t, endState, endReason)
					}
					return err
				}
			}
			endState, endReason = StateIncomplete, reasonReviewerFailed+d.participant+":"+authorFailedStatus(res, gate)
			term, err = e.endIn(tx, emit, t, endState, endReason)
			return err
		}

		// Parse the verdict with context for v2 validation
		var v2Ctx *verdict.V2Context
		round, err := tx.GetRoundForCandidateHash(t.id, t.candidateHash)
		if err != nil {
			return err
		}
		blockIDs, err := tx.GetReviewerOpenBlockIDs(t.id, d.participant)
		if err != nil {
			return err
		}
		v2Ctx = &verdict.V2Context{
			Round:             round,
			OwnerOpenBlockIDs: blockIDs,
		}

		parsed := verdict.ParseWithContext(res.Text, t.candidateHash, d.attemptID, v2Ctx)
		if err := tx.SetAttemptCommentary(d.attemptID, parsed.Commentary); err != nil {
			return err
		}
		v := parsed.Verdict
		decision := ""
		if v.Decision == "approve" || v.Decision == "block" {
			decision = v.Decision
		}
		echoed := v.Candidate
		if echoed == "" {
			echoed = t.candidateHash
		}
		verdictID, err := tx.RecordVerdict(d.attemptID, echoed, decision, v.Reason, string(parsed.Classification))
		if err != nil {
			return err
		}
		if err := emit(t.id, wire.EventKindVerdictRecorded, wire.EvVerdictRecorded{
			VerdictID:        verdictID,
			AttemptID:        d.attemptID,
			Parsed:           parsed.Classification != verdict.Malformed,
			ValidationStatus: string(parsed.Classification),
		}); err != nil {
			return err
		}

		switch parsed.Classification {
		case verdict.Valid, verdict.RevisionRequest:
			// A withdrawal is the reviewer's, recorded against this candidate,
			// and is looked up before a block of this verdict is opened.
			if err := withdrawBlocks(tx, t, d.participant, v.BlockStates); err != nil {
				return err
			}
			switch {
			case parsed.Classification == verdict.RevisionRequest:
				kind = resultRevision
				if !t.loopEnabled() {
					endState, endReason = StateIncomplete, reasonRevision+d.participant
				}
			case v.Decision == "block":
				blockID, err := tx.OpenBlockFor(verdictID, v.BlockID, t.candidateHash, v.Severity, v.Evidence, v.Remedy)
				if err != nil {
					return err
				}
				if err := emit(t.id, wire.EventKindBlockOpened, wire.EvBlockOpened{BlockID: blockID, Severity: v.Severity}); err != nil {
					return err
				}
				kind = resultBlock
				if !t.loopEnabled() {
					endState, endReason = StateIncomplete, reasonBlock+blockID
				}
			default:
				kind = resultApprove
				approvedNow = true
				approvable, err := e.approvable(tx, t, d.participant)
				if err != nil {
					return err
				}
				if approvable {
					endState, endReason = StateApproved, t.approvedReason()
				}
			}
			// The accepted verdict's record is written with the acceptance, so
			// the reviews listing never reparses what the reviewer wrote.
			if err := recordAcceptedReview(tx, t, d, verdictID, v); err != nil {
				return err
			}
			if evidenceResults, err = recordReviewerEvidence(tx, t.id, d.participant, verdictID, t.frozenVersion); err != nil {
				return err
			}
			if acceptedEvidence, err = openBlockEvidence(tx, t.id, d.participant); err != nil {
				return err
			}
			// A loop waits for every required reviewer's accepted result on
			// the candidate before it decides, so the author is sent all the
			// feedback at once.
			if endState == "" && t.loopEnabled() && e.resultsComplete(t, d.participant) {
				if t.roundsRemain() {
					revise = true
				} else {
					endState, endReason = StateIncomplete, reasonRoundsExhausted
				}
			}
		case verdict.Rejected:
			endState, endReason = StateIncomplete, reasonReviewerFailed+d.participant+":rejected"
		case verdict.Malformed:
			attempt, err := tx.GetAttempt(d.attemptID)
			if err != nil {
				return err
			}
			if attempt.RepairOf != nil {
				endState, endReason = StateIncomplete, reasonMalformed+d.participant
			} else {
				repair = true
			}
		}
		if endState == "" {
			return nil
		}
		term, err = e.endIn(tx, emit, t, endState, endReason)
		return err
	})
	e.attemptDone(t, d.attemptID)
	if err == nil && exceeded {
		e.markExceeded(d.participant)
	}
	if err != nil {
		failureReason := fmt.Sprintf("%s%s:error", reasonReviewerFailed, d.participant)
		log.Printf("engine: turn %s: ended %s: %v", t.id, failureReason, err)
		e.finishLocked(t, StateIncomplete, failureReason)
		return nil, false
	}
	if quarantined {
		e.lateCommitted(d.attemptID, res)
		return nil, false
	}
	e.failedCommitted(t, d.participant, fail, held)
	e.endRunning(d.attemptID)
	if step {
		// Only a verdict's text is delivered at the terminal; a lookup
		// step's text stays in the journal.
		return nil, true
	}
	if excusedCause != "" {
		t.applyExcusal(d.participant, excusedCause)
	}
	if t.outputs == nil {
		t.outputs = map[string]string{}
	}
	t.outputs[d.attemptID] = res.Text
	if repair {
		return &res.Text, false
	}
	if approvedNow {
		t.approved[d.participant] = true
	}
	if kind != "" {
		if t.results == nil {
			t.results = map[string]reviewResult{}
		}
		t.results[d.participant] = reviewResult{kind: kind, attemptID: d.attemptID, text: res.Text, results: evidenceResults, evidence: acceptedEvidence}
	}
	if endState != "" {
		e.commitTerminal(t, term)
		e.launchCancels(term)
		e.deliverTerminal(t, endState, endReason)
		return nil, false
	}
	if revise {
		e.startRevision(t)
	}
	return nil, false
}

// recordAcceptedReview journals the reviews-drawer record of an accepted
// verdict: its kind as classified, and the blocks it opens, maintains or
// withdraws. It runs in the acceptance transaction.
func recordAcceptedReview(tx *journal.Tx, t *openTurn, d reviewerDispatch, verdictID string, v verdict.Verdict) error {
	index := len(t.required)
	for i, id := range t.required {
		if id == d.participant {
			index = i
		}
	}
	states := make([]journal.ReviewBlockState, 0, len(v.BlockStates))
	for _, st := range v.BlockStates {
		states = append(states, journal.ReviewBlockState{BlockID: st.BlockID, State: st.State})
	}
	return tx.RecordAcceptedReview(journal.AcceptedReview{
		TurnID:        t.id,
		VerdictID:     verdictID,
		AttemptID:     d.attemptID,
		Participant:   d.participant,
		RosterIndex:   index,
		CandidateHash: t.candidateHash,
		Kind:          v.Decision,
		States:        states,
	})
}

// resultsComplete reports whether every required reviewer has an accepted
// result on the current candidate, counting the one just recorded.
func (e *Engine) resultsComplete(t *openTurn, just string) bool {
	for _, id := range t.required {
		if _, out := t.excused[id]; out {
			continue
		}
		if _, ok := t.results[id]; id != just && !ok {
			return false
		}
	}
	return true
}

// withdrawBlocks records, against the current candidate, each of the
// reviewer's open blocks its verdict marks withdrawn. A block it maintains
// stays open.
func withdrawBlocks(tx *journal.Tx, t *openTurn, participant string, states []verdict.BlockState) error {
	if len(states) == 0 {
		return nil
	}
	open, err := tx.ReviewerOpenBlocks(t.id, participant)
	if err != nil {
		return err
	}
	for _, st := range states {
		if st.State != "withdrawn" {
			continue
		}
		for _, b := range open {
			if b.ReviewerBlockID == st.BlockID {
				if err := tx.WithdrawBlock(b.ID, participant, t.candidateHash); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// allApproved reports whether every required reviewer has a valid approve
// on the candidate, counting the one just recorded.
func (e *Engine) allApproved(t *openTurn, just string) bool {
	for _, id := range t.required {
		if _, out := t.excused[id]; out {
			continue
		}
		if id != just && !t.approved[id] {
			return false
		}
	}
	return true
}

func outputOf(res transport.CompleteResult) journal.AttemptOutput {
	return journal.AttemptOutput{
		RawScrubbed:     res.RawOutput,
		ScrubCount:      res.ScrubCount,
		Identity:        identityString(res.Identity),
		Status:          string(res.Status),
		NativeFinish:    res.NativeFinish,
		TransportStatus: res.TransportStatus,
	}
}

// recordCompletion stores usage and the gate error of an accepted result and
// emits attempt_completed and the participant going idle, or into the state a
// failed dispatch sets.
func (e *Engine) recordCompletion(tx *journal.Tx, emit hub.Emit, turnID, participant, attemptID string, res transport.CompleteResult, gate error) error {
	var usage *wire.ReportedUsage
	if res.Usage != nil {
		if err := tx.SetAttemptUsageWithCache(attemptID, res.Usage.Prompt, res.Usage.Completion, res.Usage.CacheRead, res.Usage.CacheWrite); err != nil {
			return err
		}
		promptTokens, completionTokens := int64(res.Usage.Prompt), int64(res.Usage.Completion)
		usage = &wire.ReportedUsage{PromptTokens: &promptTokens, CompletionTokens: &completionTokens}
	}
	if gate != nil {
		if err := tx.SetAttemptGate(attemptID, gate.Error()); err != nil {
			return err
		}
	}
	if err := emitCompleted(emit, turnID, attemptID, res, usage); err != nil {
		return err
	}
	return nil
}

// announceRest emits the state a participant rests in once its last attempt
// has ended. It follows the recording of the attempt's health, which the state
// reads. e.mu is held.
func (e *Engine) announceRest(tx *journal.Tx, emit hub.Emit, participant string, fail *failure, idle bool) error {
	if !idle {
		return nil
	}
	state, err := e.restState(tx, participant, fail)
	if err != nil {
		return err
	}
	return emit("", wire.EventKindParticipantState, wire.EvParticipantState{Participant: participant, State: state})
}

func emitCompleted(emit hub.Emit, turnID, attemptID string, res transport.CompleteResult, usage *wire.ReportedUsage) error {
	return emit(turnID, wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{
		AttemptID:       attemptID,
		Status:          string(res.Status),
		ScrubCount:      res.ScrubCount,
		TransportStatus: res.TransportStatus,
		Usage:           usage,
	})
}

// attachmentsForCandidate is the metadata of a turn's stored attachments as
// the candidate identity binds it.
func attachmentsForCandidate(atts []journal.Attachment) []candidate.Attachment {
	out := make([]candidate.Attachment, len(atts))
	for i, a := range atts {
		out[i] = candidate.Attachment{Path: a.Path, ContentSHA256: a.SHA256, ContentLen: a.ByteLen}
	}
	return out
}

// addDeliberateAccountNote adds v8's paragraph to the system message of a
// deliberate reviewer's repair when the candidate has an account: the repair is
// built from the ordinary builders, which know only the first paragraphs.
func (t *openTurn) addDeliberateAccountNote(msgs []transport.Message) {
	if t.account != nil {
		msgs[0].Content += "\n\n" + prompt.DeliberateAuthorToolsNote
	}
}
