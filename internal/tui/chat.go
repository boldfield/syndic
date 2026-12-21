package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// chatInput is everything the chat tab needs beyond the State.
type chatInput struct {
	answer               func(turnID string) answerInput // what the answer part of one turn needs
	inputs               map[string]string               // what the user typed, for the turns this process submitted
	content              *ContentCache                   // bodies of the inputs of the other turns
	width                int                             // terminal width; user text is wrapped and indented to it when positive
	dumb                 bool                            // TERM=dumb: the rule between turns is drawn with `-`
	selectedDrawerTurnID string                          // ID of the selected turn in the drawer, or empty if drawer not open
	missedTerminalEvents map[string]string               // turn ids -> outcome, for reconnect notices
	missedTerminalTimes  map[string]string               // turn ids -> timestamp, for reconnect notices
	opened               []string                        // the opened turns of the last opening, oldest first
	holding              bool                            // a first load is in progress: the opened turns are not drawn
	openedSettled        bool                            // the first load ended: an opened turn with no record is drawn as one row
	fork                 *forkRow                        // the row above a child's first own row, or nil for a root
	notices              []engineNotice                  // the engine's lines shown in this opening of the chat, oldest first
}

// userMark begins a user input in column 0.
const userMark = "› "

// notInContext marks a turn that /trim dropped from the history later turns see.
const notInContext = "not in context"

var dimmed = lipgloss.NewStyle().Faint(true)

// selectedMark takes the place of userMark on the drawer's selected input in
// a plain terminal. It is as wide as userMark, so the chat is not reflowed.
const selectedMark = "» "

// markSelected shows an input's first line, which begins with userMark, as the
// drawer's selected input: styled when color is available, otherwise with
// selectedMark in place of userMark.
func markSelected(l string, plain bool) string {
	if plain {
		return selectedMark + strings.TrimPrefix(l, userMark)
	}
	return selectedInput.Render(l)
}

var selectedInput = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "33", Dark: "75"})

// promptMark and promptText style an unselected prompt outside plain mode: the
// mark of userMark in the accent pair, the text in bold on every row.
var (
	promptMark = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "33", Dark: "75"})
	promptText = lipgloss.NewStyle().Bold(true)
)

// promptLines is a prompt as echoed, in every mode: each line of the text laid
// out by the word rule in the content width or proseWidth cells, whichever is
// less, with the content prefix, and for each row the spaces left undrawn at its end.
func promptLines(text string, width int) ([]string, []int) {
	avail := max(width, minContentWidth) - len(contentPrefix)
	var rows [][]styledTok
	for _, l := range splitLines(safeTokens([]byte(text))) {
		rows = append(rows, wrapWords(plainToks(l, 0), min(avail, proseWidth))...)
	}
	return emitRowsCounted(rows)
}

// stylePrompt styles one row of a prompt: the first row's mark in the accent colour,
// and the text, which follows the mark or the content indent, in bold. The unstyled
// mark's space and the indent stay outside any style.
func stylePrompt(l string, first bool) string {
	if first {
		return promptMark.Render(strings.TrimSuffix(userMark, " ")) + " " + promptText.Render(strings.TrimPrefix(l, userMark))
	}
	return contentPrefix + promptText.Render(strings.TrimPrefix(l, contentPrefix))
}

// chatTurns lists the turns of the chat, oldest first.
func chatTurns(s State) []string {
	pos := map[string]int{}
	if s.Scope != nil {
		for i, id := range s.Scope.Order {
			pos[id] = i
		}
	}
	var ids []string
	for id := range s.Turns {
		if s.inScope(id) {
			ids = append(ids, id)
		}
	}
	// The conversation's own order comes first; turns it does not list, such
	// as those of a chat without a scope, follow in submission order.
	sort.Slice(ids, func(i, j int) bool {
		a, b := s.Turns[ids[i]], s.Turns[ids[j]]
		pa, oka := pos[ids[i]]
		pb, okb := pos[ids[j]]
		switch {
		case oka && okb && pa != pb:
			return pa < pb
		case oka != okb:
			return oka
		case a.SubmitSeq != b.SubmitSeq:
			return a.SubmitSeq < b.SubmitSeq
		case !a.SubmittedAt.Equal(b.SubmittedAt):
			return a.SubmittedAt.Before(b.SubmittedAt)
		}
		return ids[i] < ids[j]
	})
	return ids
}

// chatSlot is one place in the chat: a turn, or an opened turn whose record was not read.
type chatSlot struct {
	id     string
	unread bool
}

// chatSlots is the places the chat draws, in order, from the turns it holds
// (v6 addendum 8, sections 2 and 3). The opened turns are left out while the
// first load lasts; after it, an opened turn that has no record takes a place
// of its own. held reports that opened turns were left out, so that the first
// turn drawn is not the first of the chat.
func chatSlots(s State, ids []string, in chatInput) (slots []chatSlot, held bool) {
	if len(in.opened) == 0 || (!in.holding && !in.openedSettled) {
		for _, id := range ids {
			slots = append(slots, chatSlot{id: id})
		}
		return slots, false
	}
	opened := map[string]bool{}
	for _, id := range in.opened {
		opened[id] = true
	}
	if in.holding {
		for _, id := range ids {
			if !opened[id] {
				slots = append(slots, chatSlot{id: id})
			}
		}
		return slots, true
	}
	present := map[string]bool{}
	for _, id := range ids {
		present[id] = true
	}
	missing := false
	for _, id := range in.opened {
		if !present[id] {
			missing = true
		}
	}
	if !missing {
		for _, id := range ids {
			slots = append(slots, chatSlot{id: id})
		}
		return slots, false
	}
	for _, id := range in.opened {
		slots = append(slots, chatSlot{id: id, unread: !present[id]})
	}
	for _, id := range ids {
		if !opened[id] {
			slots = append(slots, chatSlot{id: id})
		}
	}
	return slots, false
}

// unreadRows is the one row of an opened turn whose record was not read.
func unreadRows(id string) ([]string, []FollowRow, map[string]string) {
	l := "turn " + shortID(id) + ": record not read"
	n := utf8.RuneCountInString(l)
	item := id + "/unread"
	return []string{l}, []FollowRow{{Item: item, Char: 0, End: n}}, map[string]string{item: sourceKey("unread")}
}

// loadingRow is the row that stands for the opened turns while they load.
func loadingRow(k, n int) string {
	return fmt.Sprintf("loading conversation: %d of %d turns", k, n)
}

// trimmedTurns is the set of turns before the trim point: the one this
// process set for its next submit, else the one the newest turn that has a
// history was submitted with.
func trimmedTurns(s State, ids []string) map[string]bool {
	out := map[string]bool{}
	from := s.ContextFrom
	for i := len(ids) - 1; from == "" && i >= 0; i-- {
		from = s.Turns[ids[i]].ContextFrom
	}
	if from == "" || !slices.Contains(ids, from) {
		return out
	}
	for _, id := range ids {
		if id == from {
			break
		}
		out[id] = true
	}
	return out
}

// chatRefs lists the content refs the chat is waiting on, for every turn.
func chatRefs(s State, in chatInput) []string {
	var refs []string
	for _, id := range chatTurns(s) {
		refs = append(refs, answerRefs(s, id, in.answer(id))...)
		if ref := authorToolsRef(s.Turns[id]); ref != "" {
			refs = append(refs, ref)
		}
		if sel := s.Turns[id].Selection; sel != nil {
			if ref := selectionReasonRef(sel); ref != "" {
				refs = append(refs, ref)
			}
		}
		if _, ok := in.inputs[id]; !ok && s.Turns[id].InputRef != "" {
			refs = append(refs, s.Turns[id].InputRef)
		}
	}
	return refs
}

// renderChat returns the whole conversation, oldest turn first and unclipped;
// the App scrolls it. Each turn shows what the user typed, then its outcome.
func renderChat(s State, in chatInput) string {
	lines, _ := chatLines(s, in)
	return strings.Join(lines, "\n")
}

// chatLines is renderChat by line, with the index of the newest turn's first line.
func chatLines(s State, in chatInput) (lines []string, lastTurn int) {
	lines, lastTurn, _ = chatLinesWithStarts(s, in)
	return lines, lastTurn
}

// chatLinesWithStarts is chatLines with the index of each turn's first line,
// oldest first, so a view can count the turns above it.
func chatLinesWithStarts(s State, in chatInput) (lines []string, lastTurn int, starts []int) {
	lines, _, lastTurn, starts = chatRows(s, in)
	return lines, lastTurn, starts
}

// chatRows is chatLinesWithStarts with, for every line, the item it belongs to and the
// characters of that item it shows. Item ids are stable across renders and widths; the
// characters are counted in runes of the item's own text: a row's indent or mark and the
// break between rows are not counted, so a character keeps its offset at every width. An
// empty row counts as one character, the line break it stands for.
func chatRows(s State, in chatInput) (lines []string, rows []FollowRow, lastTurn int, starts []int) {
	return (*chatTurnCache)(nil).rows(s, in)
}

// turnRows is the rows of one turn: its lines, for each line the item it belongs to, and
// for each item its source key (chat_source.go). The characters of an item are counted
// from its own start, so the rows of a turn do not depend on the turns above it. first is
// whether the turn is the first of the chat's scope.
func turnRows(s State, in chatInput, id string, first, isTrimmed bool, ai answerInput) (lines []string, rows []FollowRow, sources map[string]string) {
	isSelected := id == in.selectedDrawerTurnID
	// A turn that is drawn dim keeps its dimming and its prompt is not bold.
	styled := !ai.plainMode && !isSelected && !isTrimmed
	// One row, the turn's first, separates it from what is above: a rule before every turn
	// but the first, whose blank row sits under the header. It is the same item either way.
	sep := ""
	if !first && in.width > 0 {
		sep = ruleRow(in.width, ai.plainMode, in.dumb)
	}
	// The separator has no source: whether it is a rule or a blank row is a matter of
	// what is drawn above it, not of the turn.
	turn := []chatItem{{id: "blank", lines: []string{sep}, source: sourceKey("blank")}}
	text, ok := in.inputs[id]
	inputSource := sourceKey("input", "not loaded")
	if ok {
		inputSource = sourceKey("input", "typed", text)
	} else if ref := s.Turns[id].InputRef; ref != "" && in.content != nil {
		text, ok = bodyRaw(in.content, ref), true
		inputSource = sourceKey("input", bodySource(in.content, ref))
	}
	var input []string
	var inputUndrawn []int
	if ok {
		if in.width > 0 {
			// The mark takes the place of the first line's indent; the
			// continuation lines are plain content lines.
			var promptRows []string
			promptRows, inputUndrawn = promptLines(text, in.width)
			for i, l := range promptRows {
				if i == 0 {
					l = userMark + strings.TrimPrefix(l, contentPrefix)
				}
				if isSelected && i == 0 {
					l = markSelected(l, ai.plainMode)
				} else if isSelected && !ai.plainMode {
					l = selectedInput.Render(l)
				} else if styled {
					l = stylePrompt(l, i == 0)
				}
				input = append(input, l)
			}
		} else {
			lines := strings.Split(ToSafeText([]byte(text)), "\n")
			lines[0] = userMark + lines[0]
			if isSelected {
				lines[0] = markSelected(lines[0], ai.plainMode)
				input = append(input, strings.Join(lines, "\n"+contentPrefix))
			} else if styled {
				for i := range lines {
					if i > 0 {
						lines[i] = contentPrefix + lines[i]
					}
					lines[i] = stylePrompt(lines[i], i == 0)
				}
				input = append(input, strings.Join(lines, "\n"))
			} else {
				input = append(input, strings.Join(lines, "\n"+contentPrefix))
			}
		}
	} else {
		l := userMark + "(input not loaded)"
		if isSelected {
			l = markSelected(l, ai.plainMode)
		} else if styled {
			l = stylePrompt(l, true)
		}
		input = append(input, l)
	}
	turn = append(turn, chatItem{id: "input", lines: input, undrawn: inputUndrawn, source: inputSource})
	if sel := s.Turns[id].Selection; sel != nil {
		reason := ""
		ref := selectionReasonRef(sel)
		if ref != "" && in.content != nil {
			reason = bodyRaw(in.content, ref)
		}
		turn = append(turn, chatItem{id: "mode", lines: modeLine(sel, reason, in.width), source: sourceKey("mode", sel, bodySource(in.content, ref))})
	}
	if of := s.Turns[id].RetryOf; of != "" {
		turn = append(turn, chatItem{id: "retry-of", lines: []string{contentPrefix + "retry of turn " + shortID(of)}, source: sourceKey("retry-of", of)})
	}
	if att := attachmentLines(s.Turns[id], in.width); len(att) > 0 {
		turn = append(turn, chatItem{id: "attachments", lines: att, source: sourceKey("attachments", s.Turns[id].Attachments, s.Turns[id].WebFileAllowed)})
	}
	if at := authorToolsLines(s.Turns[id], in.content, in.width, ai.plainMode); len(at) > 0 {
		turn = append(turn, chatItem{id: "author-tools", lines: at, source: sourceKey("author-tools", s.Turns[id].AuthorTools, bodySource(in.content, authorToolsRef(s.Turns[id])))})
	}
	answer := answerItems(s, id, ai)
	if len(answer) == 0 {
		// A turn with nothing to show still takes one blank line.
		answer = []chatItem{{id: "answer", lines: []string{""}, source: sourceKey("answer", "nothing to show")}}
	}
	turn = append(turn, answer...)
	// Add reconnect notice if this turn has a missed terminal event
	if outcome, ok := in.missedTerminalEvents[id]; ok {
		if at, okTime := in.missedTerminalTimes[id]; okTime {
			noticeLine := fmt.Sprintf("reconnected: turn ended while detached: %s at %s", outcome, at)
			if !ai.plainMode {
				noticeLine = dimmed.Render(noticeLine)
			}
			turn = append(turn, chatItem{id: "reconnected", lines: []string{noticeLine}, source: sourceKey("reconnected", outcome, at)})
		}
	}
	if isTrimmed {
		turn = append(turn, chatItem{id: "not-in-context", lines: []string{notInContext}, source: sourceKey("not-in-context")})
		if !ai.plainMode {
			for _, it := range turn {
				if it.id == "blank" {
					continue
				}
				for i, l := range it.lines {
					it.lines[i] = dimmed.Render(l)
				}
			}
		}
	}
	seen := map[string]int{}
	sources = make(map[string]string, len(turn))
	for _, it := range turn {
		name := it.id
		if seen[name]++; seen[name] > 1 {
			name = fmt.Sprintf("%s#%d", name, seen[name])
		}
		id := id + "/" + name
		sources[id] = it.source
		char := 0
		for r, l := range strings.Split(strings.Join(it.lines, "\n"), "\n") {
			var fact rowFact
			if r < len(it.facts) {
				fact = it.facts[r]
			}
			if fact.rule {
				// A rule row between body rows holds no character of the answer: it
				// begins and ends where the row after it begins.
				lines = append(lines, l)
				rows = append(rows, FollowRow{Item: id, Char: char, End: char, Rule: true})
				continue
			}
			n := rowChars(l)
			if it.id == "blank" {
				// The rule between turns stands where the blank row stood: one item of one
				// row whose position does not depend on the width it is drawn across.
				n = 0
			}
			if n == 0 {
				// A wrap never makes an empty row, so an empty row is a line break of
				// the item's own text at every width. It holds that break as its one
				// character, so it has an origin of its own and the next row does not
				// share it.
				n = 1
			}
			if r < len(it.undrawn) {
				// The spaces the word rule left undrawn at the row's end are
				// characters of the item and belong to this row.
				n += it.undrawn[r]
			}
			lines = append(lines, l)
			rows = append(rows, FollowRow{Item: id, Char: char, End: char + n, Line: fact.line})
			char += n
		}
	}
	return lines, rows, sources
}

// rowChars counts the runes of text a drawn row holds, without its indent or mark.
// The drawer's selectedMark is a mark too, so selecting an input does not move its
// characters.
func rowChars(l string) int {
	l = ansi.Strip(l)
	switch {
	case strings.HasPrefix(l, userMark):
		l = strings.TrimPrefix(l, userMark)
	case strings.HasPrefix(l, selectedMark):
		l = strings.TrimPrefix(l, selectedMark)
	default:
		l = strings.TrimPrefix(l, contentPrefix)
	}
	return utf8.RuneCountInString(l)
}
