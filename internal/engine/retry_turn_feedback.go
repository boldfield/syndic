package engine

import (
	"errors"
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
)

// retryContextInputs is what a retry turn's context is built from, read from
// the journal alone: the source's last candidate and the inputs of the retry
// note (v23 delta section 3).
type retryContextInputs struct {
	// Answer is the source's last candidate, exactly.
	Answer string
	Note   prompt.RetryNoteInput
}

// The words of the did-not-review line's reason (v23 delta section 3). None
// names a participant or an engine block id.
const (
	retryReasonMalformedTwice = "malformed twice"
	retryReasonOpenObjection  = "unavailable, with an objection still open"
	retryReasonNotFinished    = "not finished"
	retryReasonFailedPrefix   = "failed: "
)

// retryContextInputsFor builds the retry context's inputs for the source turn.
// It runs inside a journal transaction and reads only the journal and the
// source run's manifest, never the roster in force and never an in-memory turn.
func retryContextInputsFor(tx *journal.Tx, sourceID string) (retryContextInputs, error) {
	var in retryContextInputs
	row, err := tx.GetTurn(sourceID)
	if err != nil {
		return in, err
	}
	if row.CandidateID == "" {
		return in, fmt.Errorf("engine: retry source %s has no candidate", sourceID)
	}
	cand, err := tx.GetCandidate(row.CandidateID)
	if err != nil {
		return in, err
	}
	if in.Answer, err = tx.CandidateContent(row.CandidateID); err != nil {
		return in, err
	}
	run, err := tx.GetRun(row.RunID)
	if err != nil {
		return in, fmt.Errorf("engine: retry source %s: get run: %w", sourceID, err)
	}
	eff, err := effectiveFromManifest(run.Manifest, row.Preset, row.QuickProfile)
	if err != nil {
		return in, fmt.Errorf("engine: retry source %s: %w", sourceID, err)
	}
	// The diffs are the bytes built for a reviewer of the last candidate, none
	// when it has no change set.
	// A deliberate preset's author is its integrator, and its required
	// reviewers may be implied, as at submit.
	author, required := eff.Preset.Author, eff.Preset.RequiredReviewers
	if eff.Preset.Mode == config.ModeDeliberate {
		author, required = eff.Preset.DeliberateIntegrator(), eff.Preset.EffectiveRequiredReviewers()
	}
	packet, err := packetFor(tx, sourceID, author)
	if err != nil {
		return in, err
	}
	in.Note.Diffs = packet.diffs

	excusals, err := tx.TurnExcusals(sourceID)
	if err != nil {
		return in, err
	}
	excused := map[string]string{}
	for _, x := range excusals {
		if x.Round == cand.Round {
			excused[x.Participant] = x.Cause
		}
	}
	attempts, err := tx.ListAttempts(sourceID)
	if err != nil {
		return in, err
	}

	named := retryReasonOwner(row.TerminalReason, required)
	for _, id := range required {
		entry, err := retryReviewerEntry(tx, sourceID, id, cand.ContentHash, attempts, excused, row.TerminalReason, named)
		if err != nil {
			return in, err
		}
		in.Note.Reviewers = append(in.Note.Reviewers, entry)
	}
	return in, nil
}

// retryReasonOwner returns the required reviewer a participant-bearing reason
// names, or "" for any other reason. A longer id wins over one that is its
// prefix.
func retryReasonOwner(reason string, required []string) string {
	rest := ""
	for _, prefix := range []string{reasonReviewerFailed, reasonMalformed, reasonRevision} {
		if r, ok := strings.CutPrefix(reason, prefix); ok {
			rest = r
			break
		}
	}
	if rest == "" {
		return ""
	}
	best := ""
	for _, id := range required {
		if (rest == id || strings.HasPrefix(rest, id+":")) && len(id) > len(best) {
			best = id
		}
	}
	return best
}

// retryReviewerEntry builds one required reviewer's entry of the note.
func retryReviewerEntry(tx *journal.Tx, turnID, id, hash string, attempts []journal.AttemptRow, excused map[string]string, reason, named string) (prompt.RetryReviewer, error) {
	q, ok, err := tx.QualifyingVerdictOn(turnID, id, hash)
	if err != nil {
		return prompt.RetryReviewer{}, err
	}
	blocks, err := tx.ReviewerOpenBlocks(turnID, id)
	if err != nil {
		return prompt.RetryReviewer{}, err
	}
	if ok {
		results, err := retryCitedResults(tx, turnID, id, q, attempts, blocks)
		if err != nil {
			return prompt.RetryReviewer{}, err
		}
		return prompt.RetryReviewer{Output: q.Text, CitedResults: results}, nil
	}
	entry := prompt.RetryReviewer{NotReviewed: retryNotReviewed(id, excused, reason, named, blocks)}
	for _, b := range blocks {
		entry.OpenBlocks = append(entry.OpenBlocks, prompt.RetryOpenBlock{
			ID: b.ReviewerBlockID, Severity: b.Severity, Evidence: b.Evidence, Remedy: b.Remedy,
		})
	}
	return entry, nil
}

// retryNotReviewed is the first of v23 delta section 3's five reasons that
// applies to a reviewer with no qualifying output.
func retryNotReviewed(id string, excused map[string]string, reason, named string, blocks []journal.ReviewerBlock) string {
	if cause, ok := excused[id]; ok {
		return cause
	}
	switch {
	case named == id && strings.HasPrefix(reason, reasonReviewerFailed):
		detail := strings.TrimPrefix(strings.TrimPrefix(reason, reasonReviewerFailed), id)
		return retryReasonFailedPrefix + strings.TrimPrefix(detail, ":")
	case named == id && strings.HasPrefix(reason, reasonMalformed):
		return retryReasonMalformedTwice
	case named == id && strings.HasPrefix(reason, reasonRevision):
		return retryReasonOpenObjection
	}
	if blockID, ok := strings.CutPrefix(reason, reasonBlock); ok {
		for _, b := range blocks {
			if b.ID == blockID {
				return retryReasonOpenObjection
			}
		}
	}
	return retryReasonNotFinished
}

// retryCitedResults selects the tool results the author revision dispatch
// would place after the reviewer's qualifying verdict: the results the verdict
// rested on that were received in its round or are cited by an earlier block
// still open, narrowed by the dispatch's own citation rule. It rebuilds, from
// the journal, what the live dispatch held in memory.
func retryCitedResults(tx *journal.Tx, turnID, participant string, q journal.QualifyingVerdict, attempts []journal.AttemptRow, blocks []journal.ReviewerBlock) ([]prompt.RetryToolResult, error) {
	ev, err := tx.GetVerdictEvidence(q.VerdictID)
	if errors.Is(err, journal.ErrNoSuchContent) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The attempts of the candidate under review when the verdict was
	// recorded: the review attempts since the last author attempt.
	current := map[string]bool{}
	for _, a := range attempts {
		switch a.Phase {
		case phaseAuthor:
			current = map[string]bool{}
		case phaseReview:
			current[a.ID] = true
		}
		if a.ID == q.AttemptID {
			break
		}
	}
	// A block named in an earlier round and still open keeps transferring what
	// it cited.
	var carried []string
	for _, b := range blocks {
		if b.VerdictID != q.VerdictID {
			carried = append(carried, b.Evidence)
		}
	}
	carriedText := strings.Join(carried, "\n")
	received := map[string]bool{}
	for _, rid := range ev.ResultIDs {
		received[rid] = true
	}
	calls, err := evidenceCallsInPhase(tx, turnID, participant, phaseReview)
	if err != nil {
		return nil, err
	}
	known := map[string]string{}
	for _, c := range calls {
		if c.Result == nil || c.Result.ResultSHA256 == "" || !received[c.Result.ID] {
			continue
		}
		if current[c.AttemptID] || strings.Contains(carriedText, c.Result.ID) {
			body, err := tx.Content(c.Result.ResultSHA256)
			if err != nil {
				return nil, err
			}
			known[c.Result.ID] = string(body)
		}
	}
	openEvidence, err := openBlockEvidence(tx, turnID, participant)
	if err != nil {
		return nil, err
	}
	ids := prompt.CitedResultIDs(prompt.RevisionFeedback{Output: q.Text, Results: known, Evidence: openEvidence})
	out := make([]prompt.RetryToolResult, 0, len(ids))
	for _, rid := range ids {
		out = append(out, prompt.RetryToolResult{ID: rid, Content: known[rid]})
	}
	return out, nil
}
