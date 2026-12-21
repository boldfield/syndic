package tui

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/lipgloss"
)

// answerInput is everything the answer tab needs beyond the State.
type answerInput struct {
	content        *ContentCache
	drafts         bool
	candidateID    string
	openBlocks     []wire.OpenBlock
	overrideReason string // the reason the human gave; the turn record only says "override"
	plainMode      bool   // true when colors should not be used
	rawMode        bool   // true when Markdown rendering is disabled
	width          int    // terminal width; content is wrapped and indented to it when positive
	now            time.Time
	reviewCount    *int          // number of accepted verdicts for this turn, from conversation info
	budgetNotice   *BudgetNotice // the last budget event this process saw
}

// answerTurn picks the turn the answer tab is about: the open turn, else the
// most recently submitted one.
func answerTurn(s State) string {
	if s.CurrentTurn != "" {
		return s.CurrentTurn
	}
	best := ""
	for id, ti := range s.Turns {
		if !s.inScope(id) {
			continue
		}
		if best == "" {
			best = id
			continue
		}
		b := s.Turns[best]
		if ti.SubmitSeq > b.SubmitSeq || (ti.SubmitSeq == b.SubmitSeq && (ti.SubmittedAt.After(b.SubmittedAt) || (ti.SubmittedAt.Equal(b.SubmittedAt) && id > best))) {
			best = id
		}
	}
	return best
}

// authorAttempt is the latest completed author attempt of a turn, or "".
func authorAttempt(s State, turnID string) string {
	best := ""
	for id, ai := range s.Attempts {
		if ai.TurnID != turnID || ai.Phase != "author" || ai.Status != "complete" {
			continue
		}
		if best == "" || ai.Epoch > s.Attempts[best].Epoch || (ai.Epoch == s.Attempts[best].Epoch && id > best) {
			best = id
		}
	}
	return best
}

// answerRefs lists the content refs the answer tab needs for the turn.
func answerRefs(s State, turnID string, in answerInput) []string {
	ti, ok := s.Turns[turnID]
	if !ok {
		return nil
	}
	switch ti.State {
	case "approved", "incomplete", "overridden", "cancelled":
		if ti.CandidateHash != nil && in.candidateID != "" {
			return []string{"candidate:" + in.candidateID}
		}
	case "solo_complete":
		if id := authorAttempt(s, turnID); id != "" {
			return []string{"text:" + id}
		}
	default:
		if in.drafts {
			if ti.CandidateHash != nil {
				return []string{"frozen:" + turnID + ":" + *ti.CandidateHash}
			}
			if id := authorAttempt(s, turnID); id != "" {
				return []string{"text:" + id}
			}
		}
	}
	return nil
}

// bodyRaw is the text behind a ref, unescaped: loading, a one-line error, or
// the content. It must reach the terminal only through shown or safeLine.
func bodyRaw(cc *ContentCache, ref string) string {
	item := cc.Get(ref)
	switch {
	case item.Err != nil:
		return "error: " + firstLine(item.Err.Error())
	case !item.Ready:
		return "loading…"
	}
	return strings.TrimRight(item.Data, "\n")
}

// noSuchContent reports whether a fetch failed because the server has no such content.
func noSuchContent(item ContentItem) bool {
	var we *wire.Error
	return errors.As(item.Err, &we) && we.Code == wire.ErrorCodeNotFound
}

// shownAnswer renders answer text with optional Markdown rendering and returns,
// for each of its rows, the spaces the word rule left undrawn at the row's end.
// It respects rawMode to disable Markdown, and plainMode to disable it in plain terminals.
func shownAnswer(raw string, width int, in answerInput) (string, []int, []rowFact) {
	rows, undrawn, facts := renderAnswerRowFacts(raw, width, in.rawMode, in.plainMode)
	out := strings.Join(rows, "\n")
	if width <= 0 {
		// Unwrapped text still gets the content indent, so no answer line
		// starts in column 0.
		out = contentPrefix + strings.ReplaceAll(out, "\n", "\n"+contentPrefix)
	}
	return out, undrawn, facts
}

// Outcome marks, one per kind of outcome line (v6 section 1, Chat lines).
const (
	markApproved   = "✓"
	markIncomplete = "!"
	markCancelled  = "×"
	markSolo       = "·"
)

// outcomeStyles are the outcome colours as light and dark pairs, chosen from
// the terminal background. Every outcome also has its mark and its words, so
// no meaning rests on colour.
var outcomeStyles = map[string]lipgloss.Style{
	markApproved:   lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "28", Dark: "42"}),
	markIncomplete: lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "130", Dark: "214"}),
	markCancelled:  lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "124", Dark: "203"}),
	markSolo:       lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "240", Dark: "245"}),
}

// outcomeLines returns an outcome as lines: the mark and a space in column 0
// of the first line, then the text wrapped to width, every later line a
// content line. The text is escaped here, in both modes, and the whole line
// is coloured unless plain.
func outcomeLines(mark, raw string, in answerInput) []string {
	return styledOutcomeLines(mark, raw, in, outcomeStyles[mark])
}

func styledOutcomeLines(mark, raw string, in answerInput, style lipgloss.Style) []string {
	// Append review count to the outcome message if present
	if in.reviewCount != nil {
		raw = fmt.Sprintf("%s · %d reviews", raw, *in.reviewCount)
	}
	var lines []string
	if in.width > 0 {
		lines = SafeTextWithPrefix(raw, in.width)
	} else {
		lines = []string{contentPrefix + safeLine(raw)}
	}
	lines[0] = mark + " " + strings.TrimPrefix(lines[0], contentPrefix)
	if !in.plainMode {
		for i, l := range lines {
			lines[i] = style.Render(l)
		}
	}
	return lines
}

// shownPlain renders non-answer text as plain safe text, without Markdown rendering.
// This is used for TerminalReason, evidence, remedy, and override messages.
func shownPlain(raw string, width int) string {
	return strings.Join(SafeTextWithPrefix(raw, width), "\n")
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// renderAnswer returns the answer tab for a turn, unclipped; the App scrolls it.
func renderAnswer(s State, turnID string, in answerInput) string {
	var lines []string
	for _, it := range answerItems(s, turnID, in) {
		lines = append(lines, it.lines...)
	}
	return strings.Join(lines, "\n")
}

// chatItem is a run of a turn's lines that scrolling keeps together: an input, an answer, a
// block, an outcome, a progress line. Its id is stable across renders and widths and is
// unique within the turn.
type chatItem struct {
	id    string
	lines []string
	// source is the key of the values the item is built from, and of nothing it is
	// drawn with (chat_source.go). It is the same at every width and in every mode,
	// and differs whenever the item's content does.
	source string
	// undrawn, when set, is for each row of the item's lines the spaces the word
	// rule left undrawn at its end; they belong to that row's positions.
	undrawn []int
	// facts, when set, is for each row of the item's lines whether it is a rule row
	// between table body rows and the source line it is first drawn from.
	facts []rowFact
}

// answerItems is renderAnswer by item.
func answerItems(s State, turnID string, in answerInput) []chatItem {
	ti, ok := s.Turns[turnID]
	if !ok {
		return nil
	}
	var items []chatItem
	// Each item's source key (chat_source.go) is of the values it is built from.
	// add takes the key beside the id; the keys name every value the lines read,
	// and none of the width, the mode or the clock they are drawn with.
	add := func(id, source string, lines ...string) {
		items = append(items, chatItem{id: id, lines: lines, source: source})
		if id == "outcome" {
			if line := integratedLine(s, ti); line != "" {
				items[len(items)-1].lines = append(items[len(items)-1].lines, contentPrefix+safeLine(line))
			}
		}
	}
	// The outcome line reads the turn's end, its approvers, its rounds, the
	// review count, the reason and the override's reason, and the integrated
	// line under it reads the preset and the proposals received.
	outcomeSource := func() string {
		var preset any
		if dp, ok := deliberatePresetOf(s, ti); ok {
			preset = dp
		}
		return sourceKey("outcome", ti.State, ti.CandidateHash, ti.Round, approvers(s, turnID), in.reviewCount,
			ti.TerminalReason, in.overrideReason, preset, proposalsReceived(s, turnID))
	}
	// addAnswer draws the body behind the ref; its source is the body as fetched.
	addAnswer := func(ref string) {
		out, undrawn, facts := shownAnswer(bodyRaw(in.content, ref), in.width, in)
		items = append(items, chatItem{id: "answer", lines: []string{out}, undrawn: undrawn, facts: facts, source: sourceKey("answer", bodySource(in.content, ref))})
	}
	// The placeholder of an answer whose ref is not yet known stands for the
	// candidate the turn names; its source is that it is not yet drawn.
	loadingSource := sourceKey("answer", "loading", ti.CandidateHash)
	candidate := func() {
		if refs := answerRefs(s, turnID, in); len(refs) > 0 {
			addAnswer(refs[0])
		} else if ti.CandidateHash != nil {
			add("answer", loadingSource, "loading…")
		}
	}

	switch ti.State {
	case "approved":
		if ti.CandidateHash != nil {
			hash := *ti.CandidateHash
			hash = hash[:min(12, len(hash))]
			by := strings.Join(approvers(s, turnID), ", ")
			switch {
			case ti.Round == 1:
				by += " after 1 revision"
			case ti.Round > 1:
				by += fmt.Sprintf(" after %d revisions", ti.Round)
			}
			add("outcome", outcomeSource(), outcomeLines(markApproved, fmt.Sprintf("approved by %s against %s", by, hash), in)...)
			if line := reducedReviewLine(ti); line != "" {
				add("reduced", sourceKey("reduced", ti.TerminalReason, ti.Reviewers), contentPrefix+safeLine(line))
			}
			if n := lookupCount(s, turnID); n > 0 {
				add("lookups", sourceKey("lookups", n), fmt.Sprintf("%schecked with %d lookups", contentPrefix, n))
			}
		}
		candidate()

	case "solo_complete":
		add("outcome", outcomeSource(), outcomeLines(markSolo, "UNREVIEWED (solo)", in)...)
		if refs := answerRefs(s, turnID, in); len(refs) > 0 {
			addAnswer(refs[0])
		} else {
			add("answer", loadingSource, "loading…")
		}

	case "incomplete":
		add("outcome", outcomeSource(), outcomeLines(markIncomplete, "INCOMPLETE, not approved", in)...)
		if ti.TerminalReason != nil {
			add("reason", sourceKey("reason", *ti.TerminalReason), shownPlain(*ti.TerminalReason, in.width))
			tools := toolResultsOf(s, turnID)
			// The budget line's source is the explanation it states, before layout.
			// The last budget notice is one value for every turn; budgetExplanation
			// reads it only when it names this turn, and so does the key, through
			// the text: a notice for another turn leaves this item's key as it was.
			if text := budgetExplanation(turnID, *ti.TerminalReason, in.budgetNotice, ti.Budget, tools); text != "" {
				add("budget", sourceKey("budget", text), shownPlain(text, in.width))
			}
		}
		for _, b := range blockItems(in.openBlocks, in.width) {
			add(b.id, b.source, b.lines...)
		}
		add("no-answer", sourceKey("no-answer", ti.State), noApprovedAnswer(ti.State))
		if ti.CandidateHash != nil {
			candidate()
		}

	case "overridden":
		reason := in.overrideReason
		if reason == "" && ti.TerminalReason != nil && *ti.TerminalReason != "override" {
			reason = *ti.TerminalReason
		}
		add("outcome", outcomeSource(), outcomeLines(markIncomplete, "HUMAN OVERRIDE: "+reason, in)...)
		if note := effectsNotApprovedLine(ti); note != "" {
			add("effects", sourceKey("effects", ti.Effects), shownPlain(note, in.width))
		}
		candidate()

	case "cancelled":
		if ti.CandidateHash == nil {
			add("outcome", outcomeSource(), outcomeLines(markCancelled, "cancelled before candidate", in)...)
			add("no-answer", sourceKey("no-answer", ti.State), noApprovedAnswer(ti.State))
			break
		}
		add("outcome", outcomeSource(), outcomeLines(markCancelled, "CANCELLED, not approved", in)...)
		add("no-answer", sourceKey("no-answer", ti.State), noApprovedAnswer(ti.State))
		for _, b := range blockItems(in.openBlocks, in.width) {
			add(b.id, b.source, b.lines...)
		}
		candidate()

	default:
		if refs := answerRefs(s, turnID, in); in.drafts && len(refs) > 0 {
			draftText := "UNREVIEWED DRAFT"
			if in.plainMode {
				draftText = "!! UNREVIEWED DRAFT !!"
			}
			add("draft", sourceKey("draft", refs[0]), styledOutcomeLines(markSolo, draftText, in, draftBanner)...)
			if !noSuchContent(in.content.Get(refs[0])) {
				addAnswer(refs[0])
			}
		}
		// The progress item's source is the turn's live state: its record, with
		// the phase, the round and each participant's state, its attempts and
		// its tool calls, and the preset it runs under. The clock the elapsed
		// time and the spinner read is not its source.
		var preset any
		if dp, ok := deliberatePresetOf(s, ti); ok {
			preset = dp
		}
		progressSource := sourceKey("progress", ti, turnAttempts(s, turnID), sortedCalls(s, turnID), preset)
		add("progress", progressSource, append([]string{progressLine(s, turnID, in.now, in.plainMode)}, cappedToolProgressLines(s, turnID, in.width, in.plainMode)...)...)
	}
	return items
}

// integratedLine is the content line after a deliberate turn's outcome:
// who integrated, from how many proposals, and the one-reviewer words when
// the preset has exactly one required reviewer. Review mode has none.
func integratedLine(s State, ti TurnInfo) string {
	dp, ok := deliberatePresetOf(s, ti)
	if !ok || ti.CandidateHash == nil {
		return ""
	}
	integrator := ""
	if ids := deliberateWith(dp, "integrator"); len(ids) > 0 {
		integrator = ids[0]
	}
	line := fmt.Sprintf("integrated by %s from %d proposals", integrator, proposalsReceived(s, ti.ID))
	if dp.OneNonAuthorReviewer {
		line += ", " + oneNonAuthorReviewer
	}
	return line
}

// proposalsReceived counts the participants whose proposal attempt for the turn
// has finished.
func proposalsReceived(s State, turnID string) int {
	seen := map[string]bool{}
	for _, ai := range s.Attempts {
		if ai.TurnID == turnID && ai.Phase == "proposal" && attemptDone(ai) {
			seen[ai.Participant] = true
		}
	}
	return len(seen)
}

// noApprovedAnswer is the line later turns see in place of the answer of a
// turn that ended without one.
func noApprovedAnswer(state string) string {
	return "no approved answer (" + state + ")"
}

var draftBanner = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "124", Dark: "203"})

// blockLines lists open blocks with severity, evidence and remedy.
// These are always rendered as plain safe text, never with Markdown.
func blockLines(blocks []wire.OpenBlock, width int) []string {
	var lines []string
	for _, b := range blocks {
		if b.State != "open" {
			continue
		}
		lines = append(lines, safeLine(fmt.Sprintf("[%s] %s", b.Severity, b.ID)))
		if b.Evidence != "" {
			lines = append(lines, shownLabelledPlain("evidence: ", b.Evidence, width))
		}
		if b.Remedy != "" {
			lines = append(lines, shownLabelledPlain("remedy: ", b.Remedy, width))
		}
	}
	return lines
}

// blockItems is blockLines by block: each open block is one item.
func blockItems(blocks []wire.OpenBlock, width int) []chatItem {
	var items []chatItem
	for _, b := range blocks {
		if b.State != "open" {
			continue
		}
		items = append(items, chatItem{id: "block:" + b.ID, lines: blockLines([]wire.OpenBlock{b}, width), source: sourceKey("block", b)})
	}
	return items
}

// shownLabelledPlain renders a labelled value as plain safe text without Markdown.
func shownLabelledPlain(label, raw string, width int) string {
	if width <= 0 {
		return "  " + label + ToSafeText([]byte(raw))
	}
	return shownPlain(label+raw, width)
}

// approvers are the reviewers with a valid verdict on the turn.
func approvers(s State, turnID string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range s.Verdicts {
		ai, ok := s.Attempts[v.AttemptID]
		if !ok || ai.TurnID != turnID || ai.Phase != "review" || v.Class != "valid" || seen[ai.Participant] {
			continue
		}
		seen[ai.Participant] = true
		out = append(out, ai.Participant)
	}
	sort.Strings(out)
	return out
}

// reducedReviewPrefix starts the terminal reason of an approval from which a
// reviewer was excused; the ids follow, comma-joined (v10 delta, section 5).
const reducedReviewPrefix = "approved_reduced:"

// reducedReviewLine is the REDUCED REVIEW line of an approved turn whose
// approving round excused anyone, from the terminal reason, which names them;
// empty for any other turn. The required reviewers are those that reviewed
// and those excused.
func reducedReviewLine(ti TurnInfo) string {
	if ti.State != "approved" || ti.TerminalReason == nil {
		return ""
	}
	list, ok := strings.CutPrefix(*ti.TerminalReason, reducedReviewPrefix)
	if !ok || list == "" {
		return ""
	}
	excused := strings.Split(list, ",")
	required := append([]string(nil), excused...)
	for _, r := range ti.Reviewers {
		if !slices.Contains(required, r) {
			required = append(required, r)
		}
	}
	return fmt.Sprintf("REDUCED REVIEW: %d of %d required reviewers; excused %s",
		len(required)-len(excused), len(required), strings.Join(excused, ", "))
}
