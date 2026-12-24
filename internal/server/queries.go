package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/history"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/verdict"
	"github.com/boldfield/syndic/internal/wire"
)

// turnStatePage is how many events a turnStates catch-up reads at a time.
const turnStatePage = 1000

// turnStates follows the journal's turn_state events, so an open turn's
// current state is known without scanning the events table on every turn
// request. Each catch-up reads only the events written since the last one.
// It starts at the current run: recovery makes every turn an earlier run left
// open terminal before engine_started, so the turn_state events of a turn
// that is open now all come after it.
type turnStates struct {
	mu      sync.Mutex
	started bool
	cursor  int64 // seq of the last event read
	states  map[string]string
}

// latest returns the state in the most recent turn_state event of turnID, or
// "" if it has none. runFirstSeq is where the first catch-up starts.
func (t *turnStates) latest(store *journal.Store, runFirstSeq int64, turnID string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started {
		t.started = true
		t.cursor = max(runFirstSeq-1, 0)
		t.states = make(map[string]string)
	}
	for {
		events, err := store.EventsSince(t.cursor, turnStatePage)
		if err != nil {
			return "", err
		}
		for _, ev := range events {
			if ev.Kind == "turn_state" {
				var data struct {
					State string `json:"state"`
				}
				if err := json.Unmarshal(ev.Data, &data); err != nil {
					return "", fmt.Errorf("turn_state event %d: %w", ev.Seq, err)
				}
				t.states[ev.TurnID] = data.State
			}
			t.cursor = ev.Seq
		}
		if len(events) < turnStatePage {
			return t.states[turnID], nil
		}
	}
}

// buildTurnRecord builds a full turn record from the journal.
// openState gives the current state of a turn that has no terminal state.
func buildTurnRecord(store *journal.Store, openState func(turnID string) (string, error), turnID string) (*wire.TurnReply, error) {
	turn, err := store.GetTurn(turnID)
	if err != nil {
		return nil, err
	}

	attempts, err := store.ListAttempts(turnID)
	if err != nil {
		return nil, err
	}

	verdicts, err := store.ListVerdicts(turnID)
	if err != nil {
		return nil, err
	}

	blocks, err := store.ListBlocks(turnID)
	if err != nil {
		return nil, err
	}

	// Get state: terminal state if available, otherwise most recent turn_state event
	state := turn.TerminalState
	if state == "" {
		state, err = openState(turnID)
		if err != nil {
			return nil, err
		}
		// Read the turn row again, after the state, so a turn that ended in
		// between is not reported with a terminal state but no candidate.
		turn, err = store.GetTurn(turnID)
		if err != nil {
			return nil, err
		}
	}

	reply := &wire.TurnReply{
		State:      state,
		Mode:       turn.Mode,
		Preset:     turn.Preset,
		Attempts:   []wire.AttemptRecord{},
		Verdicts:   []wire.VerdictRecord{},
		OpenBlocks: []wire.OpenBlock{},
	}

	if sb := engine.SandboxStateOfTurn(store, turn); sb != journal.TurnSandboxRequired {
		reply.Sandbox = sb
	}
	reply.RetryOf = turn.RetryOf
	reply.TurnID = turnID
	reply.ConversationID = turn.ConversationID
	reply.SubmissionID = turn.SubmissionID

	// A selected turn carries its selection record once it has one (v11
	// delta, section 6).
	if err := store.Tx(func(tx *journal.Tx) error {
		rec, ok, err := tx.TurnSelection(turnID)
		if err != nil || !ok {
			return err
		}
		reply.Selection = &wire.ModeSelection{
			Preset: rec.Preset, By: rec.By, Cause: rec.Cause, Offered: rec.Offered,
			Fallback: rec.Fallback, Context: rec.Context, ContextSent: rec.ContextSent,
			AttemptID: rec.AttemptID, ReasonSHA256: rec.ReasonSHA256,
		}
		reply.Selection.Excluded = make([]wire.ExcludedCandidate, 0, len(rec.Excluded))
		for _, x := range rec.Excluded {
			reply.Selection.Excluded = append(reply.Selection.Excluded, wire.ExcludedCandidate{Preset: x.Preset, Refusal: x.Refusal})
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// answer_ref is the ref of the bytes a later turn's history carries as the
	// turn's answer: the candidate when there is one, else the author's final
	// text. A turn in any other state has no answer (v24 delta, section 2).
	switch state {
	case "approved", "overridden", "solo_complete":
		answer := ""
		if turn.CandidateID != "" {
			answer = "candidate:" + turn.CandidateID
		} else if answer, err = store.AuthorTextRef(turnID); err != nil {
			return nil, err
		}
		if answer != "" {
			reply.AnswerRef = &answer
		}
	}

	if turn.QuickProfile != "" {
		reply.QuickProfile = &turn.QuickProfile
	}

	if turn.CandidateID != "" {
		candidate, err := store.GetCandidate(turn.CandidateID)
		if err != nil {
			return nil, fmt.Errorf("candidate %s: %w", turn.CandidateID, err)
		}
		reply.CandidateHash = &candidate.ContentHash
		reply.CandidateID = &turn.CandidateID
		if hash, err := candidateDeliberationHash(store, turn.CandidateID); err != nil {
			return nil, err
		} else if hash != "" {
			reply.DeliberationHash = &hash
		}
	}
	if mode, phase, err := turnDeliberationPhase(store, turnID); err != nil {
		return nil, err
	} else if phase != "" {
		reply.Phase = &phase
		if mode != "" {
			reply.Mode = mode
		}
	}

	if turn.TerminalReason != "" {
		reply.TerminalReason = &turn.TerminalReason
	}

	ref, err := store.TurnInputRef(turnID)
	if err != nil {
		return nil, err
	}
	if ref != "" {
		reply.InputRef = &ref
	}
	if turn.ContextHash != nil {
		from, err := contextFromTurn(store, *turn.ContextHash)
		if err != nil {
			return nil, err
		}
		reply.ContextFromTurn = &from
	}
	if turn.Mode != "solo" {
		reply.MaxRounds = turn.MaxRoundsInEffect
		info, err := store.GetRoundInfo(turnID)
		if err != nil {
			return nil, err
		}
		reply.Round = info.CurrentRound
	}

	// Build attempt records and collect aggregates
	var totalScrubCount int
	var totalEstimatedPrompt int64
	var totalPromptUsage int64
	var totalCompletionUsage int64
	hasUsage := false

	for _, a := range attempts {
		attemptRecord := wire.AttemptRecord{
			ID:          a.ID,
			Participant: a.Participant,
			Phase:       a.Phase,
			Epoch:       int64(a.Epoch),
			Quarantined: a.Quarantined,
		}

		if a.MaxOutputTokens != nil {
			attemptRecord.MaxOutputTokens = int64(*a.MaxOutputTokens)
		}

		if a.EstimatedPromptTokens != nil {
			attemptRecord.EstimatedPromptTokens = int64(*a.EstimatedPromptTokens)
			totalEstimatedPrompt += int64(*a.EstimatedPromptTokens)
		}

		if a.Status != nil {
			attemptRecord.Status = *a.Status
		}

		if a.ScrubCount != nil {
			attemptRecord.ScrubCount = *a.ScrubCount
			totalScrubCount += *a.ScrubCount
		}

		if a.TransportStatus != nil {
			attemptRecord.TransportStatus = *a.TransportStatus
		}

		if a.Deadline != nil {
			attemptRecord.Deadline = a.Deadline.Format(time.RFC3339)
		}

		if a.RepairOf != nil {
			attemptRecord.RepairOf = a.RepairOf
		}

		if a.UsagePrompt != nil || a.UsageCompletion != nil || a.UsageCacheRead != nil || a.UsageCacheWrite != nil {
			var uPrompt, uCompletion *int64
			if a.UsagePrompt != nil {
				v := int64(*a.UsagePrompt)
				uPrompt = &v
				totalPromptUsage += int64(*a.UsagePrompt)
				hasUsage = true
			}
			if a.UsageCompletion != nil {
				v := int64(*a.UsageCompletion)
				uCompletion = &v
				totalCompletionUsage += int64(*a.UsageCompletion)
				hasUsage = true
			}
			attemptRecord.Usage = &wire.ReportedUsage{
				PromptTokens:     uPrompt,
				CompletionTokens: uCompletion,
				CacheReadTokens:  a.UsageCacheRead,
				CacheWriteTokens: a.UsageCacheWrite,
			}
		}

		reply.Attempts = append(reply.Attempts, attemptRecord)
	}

	// Set aggregate values
	reply.ScrubCount = totalScrubCount
	reply.EstimatedPromptTokens = totalEstimatedPrompt
	if hasUsage {
		reply.ReportedUsage = &wire.ReportedUsage{
			PromptTokens:     &totalPromptUsage,
			CompletionTokens: &totalCompletionUsage,
		}
	}

	// Build verdict records. A verdict parsed unless it was malformed: an
	// approve-with-changes parses but stores no decision, so the stored
	// decision cannot tell.
	for _, v := range verdicts {
		verdictRecord := wire.VerdictRecord{
			ID:               v.ID,
			AttemptID:        v.AttemptID,
			Parsed:           v.ValidationStatus != string(verdict.Malformed),
			ValidationStatus: v.ValidationStatus,
			Reason:           v.Reason,
		}
		// A verdict recorded without tool evidence has no evidence row; any
		// other failure is a storage error and fails the request.
		ev, err := store.GetVerdictEvidence(v.ID)
		switch {
		case err == nil:
			verdictRecord.ResultIDs = ev.ResultIDs
			verdictRecord.ObservationIDs = ev.ObservationIDs
		case !errors.Is(err, journal.ErrNoSuchContent):
			return nil, fmt.Errorf("verdict %s evidence: %w", v.ID, err)
		}
		reply.Verdicts = append(reply.Verdicts, verdictRecord)
	}

	// Build open block records
	for _, b := range blocks {
		if b.State != "open" {
			continue
		}
		blockRecord := wire.OpenBlock{
			ID:       b.ID,
			Severity: b.Severity,
			State:    b.State,
			Evidence: b.Evidence,
			Remedy:   b.Remedy,
		}
		reply.OpenBlocks = append(reply.OpenBlocks, blockRecord)
	}

	atts, err := store.TurnAttachments(turnID)
	if err != nil {
		return nil, fmt.Errorf("turn %s attachments: %w", turnID, err)
	}
	reply.Attachments = attachmentRecords(atts)
	reply.WebFileAllowed = turn.WebFileAllowed

	cs, err := store.ChangeSetForTurn(turnID)
	switch {
	case err == nil:
		reply.ChangeSet = changeSetRecord(cs)
	case !errors.Is(err, journal.ErrNoChangeSet):
		return nil, fmt.Errorf("turn %s change set: %w", turnID, err)
	}

	err = store.Tx(func(tx *journal.Tx) error {
		set, err := tx.EffectSet(turnID)
		if errors.Is(err, journal.ErrNoEffectSet) {
			return nil
		}
		if err != nil {
			return err
		}
		reply.EffectsState = set.State()
		reply.Effects, err = engine.EffectRecords(tx, set)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("turn %s effect set: %w", turnID, err)
	}

	err = store.Tx(func(tx *journal.Tx) error {
		acct, ok, err := tx.LatestAuthorToolAccount(turnID)
		if err != nil || !ok {
			return err
		}
		reply.AuthorTools, err = engine.AuthorToolsWire(tx, acct)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("turn %s author tools: %w", turnID, err)
	}

	err = store.Tx(func(tx *journal.Tx) error {
		var err error
		reply.Excused, err = engine.ExcusalsWire(tx, turnID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("turn %s excusals: %w", turnID, err)
	}

	// Set deadlines if available
	if turn.AttemptDeadlineMS > 0 {
		reply.Deadlines.Attempt = turn.AttemptDeadlineMS
	}
	if turn.TurnDeadlineMS > 0 {
		reply.Deadlines.Turn = turn.TurnDeadlineMS
	}

	// Parse budget JSON
	if turn.BudgetJSON != nil {
		if err := json.Unmarshal(turn.BudgetJSON, &reply.Budget); err != nil {
			return nil, fmt.Errorf("turn %s budget_json: %w", turnID, err)
		}
	}

	return reply, nil
}

// changeSetRecord is the wire form of a frozen change set: hashes and content
// refs for every path, so a client sees what would be applied and pages the
// bytes through the content request.
func changeSetRecord(cs journal.ChangeSet) *wire.ChangeSetRecord {
	rec := &wire.ChangeSetRecord{
		ID:           cs.ID,
		State:        cs.State,
		ChangesHash:  cs.ChangesHash,
		SnapshotHash: cs.SnapshotHash,
		Paths:        make([]wire.ChangeSetPathRecord, len(cs.Paths)),
	}
	for i, p := range cs.Paths {
		pr := wire.ChangeSetPathRecord{
			Path:       p.Path,
			Op:         p.Op,
			BaseSHA256: p.BaseSHA256,
			NewSHA256:  p.NewSHA256,
			NewLen:     p.NewLen,
			NewRef:     wire.ContentRef(p.NewSHA256),
			Outcome:    p.Outcome,
		}
		if p.BaseSHA256 != "" {
			ref := wire.ContentRef(p.BaseSHA256)
			pr.BaseRef = &ref
		}
		rec.Paths[i] = pr
	}
	return rec
}

// buildEvidence answers an evidence request: the turn's tool, referee,
// evidence and change-set events in journal order, from the cursor. The page
// is cut to the limit and then to what fits one frame; it resumes after its
// last item. An item carries hashes, never content, so only a first item that
// alone exceeds the frame is errReplyTooLarge.
//
// The cursor is the seq of the last item given. A resolved record made for a
// journal without its event shares its call's seq (evidenceItems), so a page
// cut between the two ends with "<seq>.<n>": the next page starts at that seq
// and skips the n items of it already given.
func buildEvidence(store *journal.Store, id, turnID string, cursor *string, limit int) (*wire.EvidenceReply, error) {
	if _, err := store.GetTurn(turnID); err != nil {
		return nil, err
	}
	var after int64
	var skip int
	if cursor != nil {
		var err error
		if after, skip, err = parseEvidenceCursor(*cursor); err != nil {
			return nil, fmt.Errorf("evidence cursor %q: %w", *cursor, journal.ErrMalformedCursor)
		}
	}
	// A parted cursor starts at its seq again; one more event covers the
	// items of it that are skipped.
	from, fetch := after, limit+1
	if skip > 0 {
		from, fetch = after-1, limit+2
	}
	events, err := store.TurnEventsOfKinds(turnID, wire.EvidenceEventKinds, from, fetch)
	if err != nil {
		return nil, err
	}
	items, err := evidenceItems(store, turnID, events)
	if err != nil {
		return nil, err
	}
	for ; skip > 0 && len(items) > 0 && items[0].Seq == after; skip-- {
		items = items[1:]
	}
	if len(items) == 0 {
		return &wire.EvidenceReply{Items: []wire.EvidenceItem{}}, nil
	}
	// items holds every item of the fetched events, and each event gives at
	// least one, so a page of n items has more after it exactly when n <
	// len(items).
	page := func(n int) *wire.EvidenceReply {
		r := &wire.EvidenceReply{Items: items[:n]}
		if n < len(items) {
			next := evidenceCursor(items, n)
			r.NextCursor = &next
		}
		return r
	}
	hi := min(limit, len(items))
	if replyFits(id, page(hi)) {
		return page(hi), nil
	}
	lo := 0
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if replyFits(id, page(mid)) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		return nil, errReplyTooLarge
	}
	return page(lo), nil
}

// evidenceCursor is the cursor after the first n of items: the seq of the
// last item given, with the count of that seq's items given when the next
// item shares it.
func evidenceCursor(items []wire.EvidenceItem, n int) string {
	seq := items[n-1].Seq
	next := strconv.FormatInt(seq, 10)
	if items[n].Seq != seq {
		return next
	}
	given := 0
	for i := n - 1; i >= 0 && items[i].Seq == seq; i-- {
		given++
	}
	return next + "." + strconv.Itoa(given)
}

// parseEvidenceCursor reads an evidence cursor: "<seq>" or "<seq>.<n>" with
// n at least 1.
func parseEvidenceCursor(c string) (seq int64, skip int, err error) {
	s, n, parted := strings.Cut(c, ".")
	if seq, err = strconv.ParseInt(s, 10, 64); err != nil || seq < 0 {
		return 0, 0, journal.ErrMalformedCursor
	}
	if !parted {
		return seq, 0, nil
	}
	if skip, err = strconv.Atoi(n); err != nil || skip < 1 || seq < 1 {
		return 0, 0, journal.ErrMalformedCursor
	}
	return seq, skip, nil
}

// evidenceItems is the evidence items of events. The resolved record of an
// mcp_call (v13 delta, section 5) is in the evidence as tool_call_resolved; a
// journal written before that event existed has the record and not the
// event, so for such a call the item is made from the record and placed
// after the call's acceptance, with its seq.
func evidenceItems(store *journal.Store, turnID string, events []journal.Event) ([]wire.EvidenceItem, error) {
	items := make([]wire.EvidenceItem, 0, len(events))
	var missing map[string]journal.ResolvedCall
	for _, ev := range events {
		items = append(items, wire.EvidenceItem{Seq: ev.Seq, Kind: ev.Kind, Data: ev.Data})
		if ev.Kind != wire.EventKindToolCallAccepted {
			continue
		}
		var b struct {
			CallID string `json:"call_id"`
			Name   string `json:"name"`
		}
		if json.Unmarshal(ev.Data, &b) != nil || b.Name != journal.ToolNameMCPCall {
			continue
		}
		if missing == nil {
			var err error
			if missing, err = unemittedResolutions(store, turnID); err != nil {
				return nil, err
			}
		}
		r, ok := missing[b.CallID]
		if !ok {
			continue
		}
		data, err := json.Marshal(map[string]any{
			"call_id": r.ToolCallID, "server": r.Server, "tool": r.Tool, "by_index": true,
		})
		if err != nil {
			return nil, fmt.Errorf("marshal resolved record: %w", err)
		}
		items = append(items, wire.EvidenceItem{Seq: ev.Seq, Kind: wire.EventKindToolCallResolved, Data: data})
	}
	return items, nil
}

// unemittedResolutions is the turn's resolved records that have no
// tool_call_resolved event, by call id; empty, never nil.
func unemittedResolutions(store *journal.Store, turnID string) (map[string]journal.ResolvedCall, error) {
	out := map[string]journal.ResolvedCall{}
	records, err := store.ResolvedCallsByTurn(turnID, "")
	if err != nil || len(records) == 0 {
		return out, err
	}
	for _, r := range records {
		out[r.ToolCallID] = r
	}
	const pageSize = 500
	var after int64
	for {
		events, err := store.TurnEventsOfKinds(turnID, []string{wire.EventKindToolCallResolved}, after, pageSize)
		if err != nil {
			return nil, err
		}
		for _, ev := range events {
			var b struct {
				CallID string `json:"call_id"`
			}
			if json.Unmarshal(ev.Data, &b) == nil {
				delete(out, b.CallID)
			}
			after = ev.Seq
		}
		if len(events) < pageSize {
			return out, nil
		}
	}
}

// buildTranscript builds a transcript for a turn, paging with cursor.
func buildTranscript(store *journal.Store, turnID string, cursor *string, limit int) (*wire.TranscriptReply, error) {
	// Verify the turn exists
	_, err := store.GetTurn(turnID)
	if err != nil {
		return nil, err
	}

	cursorStr := ""
	if cursor != nil {
		cursorStr = *cursor
	}

	items, nextCursor, err := store.TranscriptPage(turnID, cursorStr, limit)
	if err != nil {
		return nil, err
	}

	reply := &wire.TranscriptReply{
		Items: []wire.TranscriptItem{},
	}

	for _, item := range items {
		// Extract ID from Ref (e.g., "msg:123" -> "123")
		id := item.Ref
		if idx := strings.Index(item.Ref, ":"); idx >= 0 {
			id = item.Ref[idx+1:]
		}

		transcriptItem := wire.TranscriptItem{
			ID:      id,
			Ref:     item.Ref,
			SHA256:  item.SHA256,
			ByteLen: item.ByteLen,
		}
		reply.Items = append(reply.Items, transcriptItem)
	}

	if nextCursor != "" {
		reply.NextCursor = &nextCursor
	}

	return reply, nil
}

// getContent retrieves content for a ref and returns a ContentReply.
func getContent(store *journal.Store, ref string, offset, limit int64) (*wire.ContentReply, error) {
	data, total, sha256sum, err := store.ContentRange(ref, offset, limit)
	if err != nil {
		return nil, err
	}

	encoded := wire.EncodePage(data)

	return &wire.ContentReply{
		Ref:    ref,
		Offset: offset,
		Data:   encoded,
		Total:  total,
		SHA256: sha256sum,
	}, nil
}

// contextFromTurn is the first earlier turn the frozen history document under
// hash carries: the trim point the turn was submitted with, or the
// conversation's first turn when nothing was trimmed.
func contextFromTurn(store *journal.Store, hash string) (string, error) {
	b, err := store.HistoryDocument(hash)
	if err != nil {
		return "", err
	}
	doc, err := history.Parse(b)
	if err != nil {
		return "", fmt.Errorf("history document %s: %w", hash, err)
	}
	included := doc.Included()
	if len(included) == 0 {
		return "", fmt.Errorf("history document %s carries no turn", hash)
	}
	return included[0].ID, nil
}

// errReplyTooLarge reports a reply that cannot fit in one frame even trimmed
// as far as its contract allows; it is answered error{code: "frame"}.
var errReplyTooLarge = errors.New("reply exceeds the frame limit")

// replyFits reports whether body, sent as the reply to id, encodes into one
// frame the way the wire Writer writes it (version set, newline included).
func replyFits(id string, body any) bool {
	f, err := wire.NewReply(id, body)
	if err != nil {
		return false
	}
	f.V = wire.ProtocolVersion
	data, err := json.Marshal(f)
	return err == nil && len(data)+1 <= wire.MaxFrameBytes
}

// reduceToFitAlone returns item in the first form that, alone on its page
// with cursor, fits a frame: with name only, then hidden only, then neither.
// A member the item does not carry is not a form of its own. The tip is never
// left off: every form keeps it (v28 delta, section 3). ok is false when
// no form fits.
func reduceToFitAlone(id string, item wire.ConversationSummary, cursor string) (wire.ConversationSummary, bool) {
	alone := &wire.ConversationsReply{Items: []wire.ConversationSummary{item}}
	if cursor != "" {
		alone.NextCursor = &cursor
	}
	for _, keep := range []struct{ name, hidden bool }{{true, false}, {false, true}, {false, false}} {
		if (keep.name && !item.Name.Listed) || (keep.hidden && item.Hidden == nil) {
			continue
		}
		form := item
		if !keep.name {
			form.Name = wire.ListedName{}
		}
		if !keep.hidden {
			form.Hidden = nil
		}
		alone.Items = []wire.ConversationSummary{form}
		if replyFits(id, alone) {
			return form, true
		}
	}
	return item, false
}

// fitConversationsPage keeps the longest prefix of items whose reply fits in
// one frame. A page that is cut resumes after the last kept item, through
// itemCursors[i]; one that is not keeps next. A first item that does not fit
// alone is left without members as reduceToFitAlone says, and is
// errReplyTooLarge when no form fits. Members are left off only an item that is
// alone on the page sent, never to put another item on a page.
func fitConversationsPage(id string, items []wire.ConversationSummary, itemCursors []string, next string) (*wire.ConversationsReply, error) {
	reply := &wire.ConversationsReply{Items: items}
	if next != "" {
		reply.NextCursor = &next
	}
	if replyFits(id, reply) {
		return reply, nil
	}
	// Frame size grows with the item count, so the longest fitting prefix is found by bisection.
	lo, hi := 0, len(items)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		cursor := itemCursors[mid-1]
		if replyFits(id, &wire.ConversationsReply{Items: items[:mid], NextCursor: &cursor}) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		cursor := next
		if len(items) > 1 {
			cursor = itemCursors[0]
		}
		form, ok := reduceToFitAlone(id, items[0], cursor)
		if !ok {
			return nil, errReplyTooLarge
		}
		reply := &wire.ConversationsReply{Items: []wire.ConversationSummary{form}}
		if cursor != "" {
			reply.NextCursor = &cursor
		}
		return reply, nil
	}
	cursor := itemCursors[lo-1]
	return &wire.ConversationsReply{Items: items[:lo], NextCursor: &cursor}, nil
}

// listConversations answers a conversations request from the journal.
func listConversations(store *journal.Store, id string, workspace *string, cursor string, limit int, names, includeHidden bool) (*wire.ConversationsReply, error) {
	page, err := store.ListConversationsPage(workspace, cursor, limit, includeHidden)
	if err != nil {
		return nil, err
	}
	items := make([]wire.ConversationSummary, len(page.Rows))
	for i, c := range page.Rows {
		var lastSubmittedAt *string
		if c.LastSubmittedAt != nil {
			at := c.LastSubmittedAt.Format(time.RFC3339)
			lastSubmittedAt = &at
		}
		items[i] = wire.ConversationSummary{
			ID:              c.ID,
			CreatedAt:       c.CreatedAt.Format(time.RFC3339),
			Workspace:       c.Workspace,
			LastSubmittedAt: lastSubmittedAt,
			TurnCount:       c.TurnCount,
			Running:         c.Running,
			Preview:         c.Preview,
			SandboxOptOut:   c.SandboxOptOut,
			Tip:             c.Tip,
		}
		if c.ParentID != nil && c.ForkTurnID != nil {
			items[i].Parent = &wire.ConversationParent{ConversationID: *c.ParentID, TurnID: *c.ForkTurnID}
		}
		if names {
			items[i].Name = wire.ListedName{Listed: true, Text: c.Name}
		}
		if includeHidden {
			hidden := c.Hidden
			items[i].Hidden = &hidden
		}
	}
	return fitConversationsPage(id, items, page.ItemCursors, page.NextCursor)
}

// getConversation answers a conversation request from the journal. The id may
// be any unique prefix; the reply names the full id. A turn that has not
// ended reports its latest journaled turn_state.
func getConversation(store *journal.Store, openState func(turnID string) (string, error), id, prefix string) (*wire.ConversationReply, error) {
	conv, err := store.GetConversation(prefix)
	if err != nil {
		return nil, err
	}
	turns, err := store.GetConversationTurns(conv.ID)
	if err != nil {
		return nil, err
	}
	reply := &wire.ConversationReply{ID: conv.ID, Turns: make([]wire.ConversationTurnSummary, len(turns)), SandboxOptOut: conv.SandboxOptOut}
	if conv.ParentID != nil && conv.ForkTurnID != nil {
		reply.Parent = &wire.ConversationParent{ConversationID: *conv.ParentID, TurnID: *conv.ForkTurnID}
		var inherited int
		err := store.Tx(func(tx *journal.Tx) error {
			var txErr error
			inherited, txErr = tx.InheritedTurnCount(conv.ID)
			return txErr
		})
		if err != nil {
			return nil, err
		}
		reply.Inherited = &inherited
	}
	for i, t := range turns {
		state := ""
		if t.TerminalState != nil {
			state = *t.TerminalState
		} else if state, err = openState(t.ID); err != nil {
			return nil, err
		} else if state == "" {
			state = "submitted"
		}
		summary := wire.ConversationTurnSummary{ID: t.ID, State: state}

		// Add review_count for non-solo turns
		turnRow, err := store.GetTurn(t.ID)
		if err != nil {
			return nil, err
		}
		summary.SubmissionID = turnRow.SubmissionID
		if turnRow.Mode != "solo" {
			count, err := store.ReviewCount(t.ID)
			if err != nil {
				return nil, err
			}
			summary.ReviewCount = &count
		}

		reply.Turns[i] = summary
	}
	if !replyFits(id, reply) {
		return nil, errReplyTooLarge
	}
	return reply, nil
}

func candidateDeliberationHash(store *journal.Store, candidateID string) (hash string, err error) {
	err = store.Tx(func(tx *journal.Tx) error {
		var txErr error
		hash, txErr = tx.CandidateDeliberationHash(candidateID)
		return txErr
	})
	return hash, err
}

func turnDeliberationPhase(store *journal.Store, turnID string) (mode, phase string, err error) {
	err = store.Tx(func(tx *journal.Tx) error {
		var txErr error
		mode, phase, txErr = tx.DeliberationPhase(turnID)
		return txErr
	})
	return mode, phase, err
}

// selectConversation answers conversation_select from one committed read of
// the journal. It reads and changes nothing, so it answers in every run state.
func selectConversation(store *journal.Store, id, selector, workspace string) (*wire.ConversationSelectReply, error) {
	conv, err := store.SelectConversation(selector, workspace)
	if err != nil {
		return nil, err
	}
	reply := &wire.ConversationSelectReply{ID: conv}
	if !replyFits(id, reply) {
		return nil, errReplyTooLarge
	}
	return reply, nil
}

// workspaceItem is the wire form of one workspace: the instant in UTC with the
// fraction the journal recorded, which stands for exactly that instant.
func workspaceItem(r journal.WorkspaceRow, includeHidden bool) wire.WorkspaceItem {
	item := wire.WorkspaceItem{Workspace: r.Workspace, Conversations: r.Conversations, Running: r.Running}
	if includeHidden {
		hidden := r.HiddenConversations
		item.HiddenConversations = &hidden
	}
	if r.LastSubmittedAt != nil {
		layout := "2006-01-02T15:04:05"
		if r.LastSubmittedDigits > 0 {
			layout += "." + strings.Repeat("0", r.LastSubmittedDigits)
		}
		at := r.LastSubmittedAt.UTC().Format(layout + "Z07:00")
		item.LastSubmittedAt = &at
	}
	return item
}

// listWorkspaces answers a workspaces request from one committed read of the
// journal. The page is the longest run of items, from the position, for which
// the whole reply fits one frame. The cursor a run needs depends on its last
// item, so every run is tested, longest first, and none is assumed to fit or
// not to fit from another. When items remain and no run fits, the reply is
// errReplyTooLarge; when none remain, it is an empty page with no cursor, or
// errReplyTooLarge if even that does not fit.
func listWorkspaces(store *journal.Store, id, cursor string, limit int, includeHidden bool) (*wire.WorkspacesReply, error) {
	page, err := store.ListWorkspacesPage(cursor, limit, includeHidden)
	if err != nil {
		return nil, err
	}
	items := make([]wire.WorkspaceItem, len(page.Rows))
	for i, r := range page.Rows {
		items[i] = workspaceItem(r, includeHidden)
	}
	if len(items) == 0 {
		reply := &wire.WorkspacesReply{Items: items}
		if replyFits(id, reply) {
			return reply, nil
		}
		return nil, errReplyTooLarge
	}
	for n := len(items); n >= 1; n-- {
		reply := &wire.WorkspacesReply{Items: items[:n]}
		if n < len(items) || page.More {
			next := page.Rows[n-1].Cursor
			reply.NextCursor = &next
		}
		if replyFits(id, reply) {
			return reply, nil
		}
	}
	return nil, errReplyTooLarge
}
