package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// historyLabel is the label an earlier turn's answer carries. A turn that
// ended while selecting ran under no preset and is `not selected`, never a
// default (v11 delta, section 1, V4). A turn that
// ended without an answer has none to label; its state is in the document, and
// the label records only whether its preset reviewed. An answer approved by
// fewer than all required reviewers says by how many (v10 delta section 5).
// required is the preset's number of required reviewers, read only for such a
// turn.
func historyLabel(t journal.HistoryTurn, required func() (int, error)) (string, error) {
	switch {
	case t.NotSelected:
		return history.LabelNotSelected, nil
	case t.State == StateOverridden:
		return "human override", nil
	case t.State == StateSoloComplete || t.Mode == modeSolo:
		return "unreviewed (solo)", nil
	}
	list, reduced := strings.CutPrefix(t.Reason, reasonApprovedReduced)
	if !reduced || t.State != StateApproved {
		return "reviewed", nil
	}
	m, err := required()
	if err != nil {
		return "", fmt.Errorf("engine: history turn %s preset: %w", t.ID, err)
	}
	n := m - len(strings.Split(list, ","))
	if n < 1 || n >= m {
		return "", fmt.Errorf("engine: history turn %s: reason %q does not fit %d required reviewers", t.ID, t.Reason, m)
	}
	return history.ReducedLabel(n, m), nil
}

// renderHistory builds the canonical history document of a conversation from
// the journal, from contextFromTurn onward when given. It runs in the submit
// Tx, so the bytes it returns are the ones admission, the stored document and
// the context hash are all taken from. An unknown trim point is a refusal. It
// also returns which turns are file-tainted, by id: their answers may carry
// workspace bytes, which the web canary must know.
func renderHistory(tx *journal.Tx, conversationID string, contextFromTurn *string) (*history.Document, map[string]bool, error) {
	turns, err := tx.ConversationHistory(conversationID)
	if err != nil {
		return nil, nil, err
	}
	doc := history.NewV3()
	manifests := map[string][]byte{}
	tainted := make(map[string]bool, len(turns))
	for _, t := range turns {
		label, err := historyLabel(t, func() (int, error) {
			manifest, ok := manifests[t.RunID]
			if !ok {
				run, err := tx.GetRun(t.RunID)
				if err != nil {
					return 0, err
				}
				manifest = run.Manifest
				manifests[t.RunID] = manifest
			}
			eff, err := effectiveFromManifest(manifest, t.Preset, t.QuickProfile)
			if err != nil {
				return 0, err
			}
			return len(eff.Preset.EffectiveRequiredReviewers()), nil
		})
		if err != nil {
			return nil, nil, err
		}
		ht := history.Turn{
			ID:     t.ID,
			State:  t.State,
			Input:  []byte(t.Input),
			Answer: []byte(t.Answer),
			Label:  label,
		}
		if err := addChanges(tx, &ht); err != nil {
			return nil, nil, err
		}
		if err := addEffects(tx, &ht); err != nil {
			return nil, nil, err
		}
		if err := doc.AddTurn(ht); err != nil {
			return nil, nil, fmt.Errorf("engine: history turn %s: %w", t.ID, err)
		}
		if t.FileTainted {
			tainted[t.ID] = true
		}
	}
	if contextFromTurn != nil {
		if err := doc.SetContextFromTurn(*contextFromTurn); err != nil {
			bad := refusal(wire.ErrorCodeBadRequest)
			bad.Detail = strPtr("unknown_context_from_turn")
			return nil, nil, bad
		}
	}
	return doc, tainted, nil
}

// addChanges annotates a history turn with its change set's state and each
// path's own outcome (v5 delta section 3, 6): a pending path reads
// "not applied", so a set discarded after a partial apply still shows which
// files were changed. A turn with no change set is left unannotated.
func addChanges(tx *journal.Tx, t *history.Turn) error {
	cs, err := tx.ChangeSetForTurn(t.ID)
	if errors.Is(err, journal.ErrNoChangeSet) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("engine: history turn %s change set: %w", t.ID, err)
	}
	t.ChangesState = cs.State
	for _, p := range cs.Paths {
		outcome := history.OutcomeNotApplied
		switch p.Outcome {
		case journal.PathApplied:
			outcome = history.OutcomeApplied
		case journal.PathConflict:
			outcome = history.OutcomeConflict
		}
		t.Changes = append(t.Changes, history.Change{Path: p.Path, Outcome: outcome})
	}
	return nil
}

// addEffects annotates a history turn with its effect set's state and each
// effect as history v2 writes it (v9 delta, section 5). The reply of a done
// or failed effect is read whole from the journal; the document writer
// decides whether it is carried or referenced, and nothing is shortened here.
// A turn with no effect set is left unannotated.
func addEffects(tx *journal.Tx, t *history.Turn) error {
	set, err := tx.EffectSet(t.ID)
	if errors.Is(err, journal.ErrNoEffectSet) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("engine: history turn %s effect set: %w", t.ID, err)
	}
	t.EffectsState = set.State()
	for _, ef := range set.Effects {
		state, err := history.HistoryEffectState(ef.State)
		if err != nil {
			return fmt.Errorf("engine: history turn %s effect %s: %w", t.ID, ef.ID, err)
		}
		args, err := tx.Content(ef.ArgsSHA256)
		if err != nil {
			return fmt.Errorf("engine: history turn %s effect %s arguments: %w", t.ID, ef.ID, err)
		}
		he := history.Effect{ID: ef.ID, Server: ef.Server, Tool: ef.Tool, Arguments: args, State: state}
		if state == history.EffectDone || state == history.EffectFailed {
			if he.Result, err = tx.Content(ef.ReplySHA256); err != nil {
				return fmt.Errorf("engine: history turn %s effect %s reply: %w", t.ID, ef.ID, err)
			}
			if he.Result == nil {
				he.Result = []byte{}
			}
		}
		t.Effects = append(t.Effects, he)
	}
	return nil
}

// frozenHistory returns the document's hash and bytes to store, or "" and nil
// when no turn is included: a turn with no history has no context hash.
func frozenHistory(doc *history.Document) (string, []byte) {
	if len(doc.Included()) == 0 {
		return "", nil
	}
	return doc.Hash(), doc.Bytes()
}

// legacySubmissionHash is the hash of the four members a submission was
// defined by before conversations. A turn journaled then carries it, so a
// retry of that submission still replays.
func legacySubmissionHash(req wire.SubmitRequest) (string, error) {
	body, err := json.Marshal(struct {
		AllowProvisional *bool   `json:"allow_provisional"`
		Input            string  `json:"input"`
		Preset           *string `json:"preset"`
		QuickProfile     *string `json:"quick_profile"`
	}{req.AllowProvisional, req.Input, req.Preset, req.QuickProfile})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// replaysLegacy reports whether prior, journaled under the four-member hash,
// is the same submission as req: the four members match and none of the added
// ones was sent, `select` included. A request with require_manifest_hash is never a replay of a
// row stored without it: adding the member is a conflict. The same holds of
// require_tip.
func replaysLegacy(req wire.SubmitRequest, priorHash string) (bool, error) {
	if req.RetryOf != "" || req.Workspace != "" || req.ConversationID != nil || req.ContextFromTurn != nil || req.MaxRounds != nil || len(req.Attachments) > 0 || req.RequireManifestHash != nil || req.RequireTip != nil || req.Select {
		return false, nil
	}
	legacy, err := legacySubmissionHash(req)
	if err != nil {
		return false, err
	}
	return legacy == priorHash, nil
}

// asWireError unwraps a *wire.Error returned through a transaction.
func asWireError(err error) (*wire.Error, bool) {
	var we *wire.Error
	if errors.As(err, &we) {
		return we, true
	}
	return nil, false
}
