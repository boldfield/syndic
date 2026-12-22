package tui

import (
	"encoding/json"
	"sort"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// chatTurnCache keeps the rows of each ended turn with the values they were built from, so
// that a message that changed one turn rebuilds that turn and not the conversation. A nil
// cache builds every turn.
type chatTurnCache struct {
	turns  map[string]keptTurn
	sized  [2]int // lines and rows of the last result, to size the next
	live   bool   // the last result holds a turn whose rows read the clock
	builds int    // tests only: how many turns were built, not reused
}

// keptTurn is the rows a turn was drawn as, the values they were drawn from, and the
// source key of each of its items (chat_source.go).
type keptTurn struct {
	key     turnKey
	lines   []string
	rows    []FollowRow
	sources map[string]string
}

// bodyKey is a ref's body as the chat reads it: the text, the first line of the error, and
// whether the fetch completed. The text is kept as the cache holds it, so equal bodies
// compare by their storage first.
type bodyKey struct {
	data  string
	err   string
	hasEr bool
	ready bool
}

func bodyKeyOf(cc *ContentCache, ref string) bodyKey {
	if cc == nil {
		return bodyKey{}
	}
	item := cc.Get(ref)
	k := bodyKey{data: item.Data, ready: item.Ready}
	if item.Err != nil {
		k.hasEr, k.err = true, firstLine(item.Err.Error())
	}
	return k
}

// turnKey is every value the rows of one ended turn are built from. The records (the turn,
// its attempts, its verdicts, the preset it ran under, the open blocks, the budget notice
// when it names the turn) are held as their JSON encoding, which is exact for the fields
// they have.
type turnKey struct {
	records string
	input   string // what the user typed, when this process submitted the turn
	typed   bool
	retryOf string  // the turn this one retries, whose line is drawn under the input
	inBody  bodyKey // the body behind the turn's input ref, when nothing was typed
	ansBody bodyKey // the body behind the turn's answer ref, when it has one
	atBody  bodyKey // the body behind the turn's account ref, when it has one
	rsBody  bodyKey // the body behind the selector's reason, when the turn has one
	width   int
	plain   bool
	raw     bool
	drafts  bool
	cand    string
	reason  string
	review  int
	hasRev  bool
	profile termenv.Profile // the colours styles render with, which are process-wide
	dark    bool

	first, dumb       bool // the first turn of the scope draws no rule; TERM=dumb draws it with `-`
	trimmed, selected bool
	missed            string
	missedAt          string
	hasMissed         bool
	hasMissedAt       bool
}

// endedTurn reports whether the rows of a turn in this state read no clock: only the
// progress line of a turn that has not ended does (see answerItems).
func endedTurn(state string) bool {
	switch state {
	case "approved", "solo_complete", "incomplete", "overridden", "cancelled":
		return true
	}
	return false
}

// attemptKey is what the chat reads of an attempt.
type attemptKey struct {
	ID, Participant, Phase, Status string
	Epoch                          int64
}

// verdictKey is what the chat reads of a verdict.
type verdictKey struct {
	ID, Attempt, Class string
	ResultIDs          []string
}

// turnRecords gathers, for every turn, the attempts, the verdicts and the tool results the
// chat reads of it, so that finding them for each turn does not scan them all again.
type turnRecords struct {
	attempts map[string][]attemptKey
	verdicts map[string][]verdictKey
	tools    map[string]turnToolResults
}

func gatherTurnRecords(s State) turnRecords {
	r := turnRecords{attempts: map[string][]attemptKey{}, verdicts: map[string][]verdictKey{}, tools: map[string]turnToolResults{}}
	for id, ai := range s.Attempts {
		r.attempts[ai.TurnID] = append(r.attempts[ai.TurnID], attemptKey{id, ai.Participant, ai.Phase, ai.Status, ai.Epoch})
	}
	for id, v := range s.Verdicts {
		turn := s.Attempts[v.AttemptID].TurnID
		r.verdicts[turn] = append(r.verdicts[turn], verdictKey{id, v.AttemptID, v.Class, v.ResultIDs})
	}
	for _, c := range s.ToolCalls {
		if c.Status != "" {
			t := r.tools[c.TurnID]
			t.Count++
			t.Bytes += c.ByteLen
			r.tools[c.TurnID] = t
		}
	}
	for _, l := range r.attempts {
		sort.Slice(l, func(i, j int) bool { return l[i].ID < l[j].ID })
	}
	for _, l := range r.verdicts {
		sort.Slice(l, func(i, j int) bool { return l[i].ID < l[j].ID })
	}
	return r
}

// chatTurnKey is the values the rows of the turn are built from, or false when they cannot be
// compared and the turn's rows are not to be kept.
func chatTurnKey(s State, in chatInput, rec turnRecords, id string, first, trimmed bool, ai answerInput) (turnKey, bool) {
	ti := s.Turns[id]
	if !endedTurn(ti.State) {
		return turnKey{}, false
	}
	var preset *wire.DeliberatePreset
	if dp, ok := deliberatePresetOf(s, ti); ok {
		preset = &dp
	}
	var notice *BudgetNotice
	if ai.budgetNotice != nil && ai.budgetNotice.TurnID == id {
		notice = ai.budgetNotice
	}
	tools := rec.tools[id]
	tools.Seen = ti.SubmitSeq > 0
	records, err := json.Marshal([]any{ti, rec.attempts[id], rec.verdicts[id], preset, ai.openBlocks, notice, tools})
	if err != nil {
		return turnKey{}, false
	}
	k := turnKey{
		records: string(records),
		retryOf: ti.RetryOf,
		width:   in.width,
		plain:   ai.plainMode,
		raw:     ai.rawMode,
		drafts:  ai.drafts,
		cand:    ai.candidateID,
		reason:  ai.overrideReason,
		first:   first,
		dumb:    in.dumb,
		trimmed: trimmed,
		profile: lipgloss.ColorProfile(),
		dark:    lipgloss.HasDarkBackground(),
	}
	if ai.reviewCount != nil {
		k.hasRev, k.review = true, *ai.reviewCount
	}
	k.selected = id == in.selectedDrawerTurnID
	if text, ok := in.inputs[id]; ok {
		k.input, k.typed = text, true
	} else if ti.InputRef != "" {
		k.inBody = bodyKeyOf(in.content, ti.InputRef)
	}
	if ref := authorToolsRef(ti); ref != "" {
		k.atBody = bodyKeyOf(in.content, ref)
	}
	if ref := selectionReasonRef(ti.Selection); ref != "" {
		k.rsBody = bodyKeyOf(in.content, ref)
	}
	if refs := answerRefs(s, id, ai); len(refs) > 0 {
		k.ansBody = bodyKeyOf(ai.content, refs[0])
	}
	k.missed, k.hasMissed = in.missedTerminalEvents[id]
	k.missedAt, k.hasMissedAt = in.missedTerminalTimes[id]
	return k, true
}

// chatBuilt is the chat as built: its lines, for every line the item it belongs to
// and the characters of it shown, the index of the newest turn's first line, each
// turn's first line and the line after its last, for each turn drawn the source key
// of each of its items (chat_source.go), and the items a notice came to stand before
// in this build, each with the index of the row of that notice's headline
// (placeNotices). A turn's rows run from its start to its end; the rows of a notice
// drawn after it, between it and the next turn or after the last, are no turn's.
type chatBuilt struct {
	lines     []string
	rows      []FollowRow
	lastTurn  int
	starts    []int
	ends      []int
	sources   []map[string]string
	overtaken map[string]int
}

// rows is chatRows, reusing the rows of the turns whose values did not change.
func (c *chatTurnCache) rows(s State, in chatInput) (lines []string, rows []FollowRow, lastTurn int, starts []int) {
	b := c.build(s, in)
	return b.lines, b.rows, b.lastTurn, b.starts
}

// build is rows with everything it worked out.
func (c *chatTurnCache) build(s State, in chatInput) chatBuilt {
	ids := chatTurns(s)
	trimmed := trimmedTurns(s, ids)
	var rec turnRecords
	if c != nil {
		rec = gatherTurnRecords(s)
	}
	var kept map[string]keptTurn
	if c != nil {
		kept = make(map[string]keptTurn, len(ids))
	}
	var lines []string
	var rows []FollowRow
	if c != nil && c.sized[0] > 0 {
		lines, rows = make([]string, 0, c.sized[0]), make([]FollowRow, 0, c.sized[1])
	}
	if c != nil {
		c.live = false
	}
	if in.fork != nil {
		// The row stands above every turn and reads no turn's values; the inputs it is built
		// from are in chatInput, which is read afresh at every layout, so it is not kept.
		fl, fr := forkRows(in.fork, in.width)
		lines, rows = append(lines, fl...), append(rows, fr...)
	}
	slots, held := chatSlots(s, ids, in)
	slotLines := make([][]string, len(slots))
	slotRows := make([][]FollowRow, len(slots))
	slotSources := make([]map[string]string, len(slots))
	for i, slot := range slots {
		id := slot.id
		first := i == 0 && !held
		var tl []string
		var tr []FollowRow
		var ts map[string]string
		if slot.unread {
			tl, tr, ts = unreadRows(id)
		} else if c == nil {
			tl, tr, ts = turnRows(s, in, id, first, trimmed[id], in.answer(id))
		} else {
			ai := in.answer(id)
			key, ok := chatTurnKey(s, in, rec, id, first, trimmed[id], ai)
			if old, found := c.turns[id]; ok && found && old.key == key {
				tl, tr, ts = old.lines, old.rows, old.sources
			} else {
				c.builds++
				tl, tr, ts = turnRows(s, in, id, first, trimmed[id], ai)
			}
			if ok {
				kept[id] = keptTurn{key, tl, tr, ts}
			} else {
				c.live = true
			}
		}
		slotLines[i], slotRows[i], slotSources[i] = tl, tr, ts
	}
	// The engine's notices stand between whole items: each before the first item
	// that was not drawn when it was received or whose source has changed since, and
	// after every turn when none has (engineNotice); an anchored notice stands by
	// its turn or its turns. placeNotices finds the places from the turns' ids and
	// rows and their items' source keys, in the chat's order; the notices' rows are
	// put among them here, in the order of their places. Like the fork row they read no turn's
	// values and are not kept, and the kept rows of a turn are not changed.
	slotIDs := make([]string, len(slots))
	for i, slot := range slots {
		slotIDs[i] = slot.id
	}
	places := placeNotices(in.notices, slotIDs, slotRows, slotSources)
	order := noticeOrder(places)
	var b chatBuilt
	b.sources = slotSources
	k := 0
	emit := func(i, r int) {
		for k < len(order) && places[order[k]].atOrBefore(i, r) {
			for _, item := range places[order[k]].overtook {
				if _, ok := b.overtaken[item]; !ok {
					if b.overtaken == nil {
						b.overtaken = map[string]int{}
					}
					b.overtaken[item] = len(rows)
				}
			}
			nl, nr := noticeRows(in.notices[order[k]:order[k]+1], in.width)
			lines, rows = append(lines, nl...), append(rows, nr...)
			k++
		}
	}
	for i := range slots {
		emit(i, 0)
		b.lastTurn = len(lines)
		b.starts = append(b.starts, b.lastTurn)
		for r := range slotRows[i] {
			if r > 0 {
				emit(i, r)
			}
			lines, rows = append(lines, slotLines[i][r]), append(rows, slotRows[i][r])
		}
		b.ends = append(b.ends, len(lines))
	}
	emit(len(slots), 0)
	if c != nil {
		c.sized = [2]int{len(lines), len(rows)}
		c.turns = kept // the turns that left the scope are dropped with it
	}
	b.lines, b.rows = lines, rows
	return b
}
