package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

// renderStrip returns the left part of the status line alone, width cells at
// most: preset, the next preset, quick:<name> when one governs, the turn state
// or idle, elapsed/turn_deadline, the budget meter with tokens/limit (meter
// omitted in plainMode), and round n/m during a revision. It is every item,
// cut from the right with … when the line is wider than width. Participant
// states are on the chat's progress line and in the participants tab, not here.
func renderStrip(s State, width int, now time.Time, plainMode bool) string {
	l := statusItemsOf(s, now, plainMode, false, "").left()
	if cellWidth(l) <= width {
		return l
	}
	return cutCells(l, width-1) + "…"
}

// renderStatusLine is the status line, exactly width cells: the left part, the
// right-edge hints, and the giving way of v6 addendum 1 section 1 between
// them. reviews is set on the chat tab. In plainMode, the meter is omitted but
// tokens/limit are kept.
func renderStatusLine(s State, width int, now time.Time, reviews bool, plainMode bool) string {
	return renderStatusLineWith(s, "", width, now, reviews, plainMode)
}

// renderStatusLineWith is renderStatusLine with the sandbox phrase of the v26
// delta the open conversation carries, or "" for none; the App supplies it,
// since it rests on the connection's feature and the snapshot held, not on
// the State alone.
func renderStatusLineWith(s State, sandbox string, width int, now time.Time, reviews bool, plainMode bool) string {
	return fitStatusLine(statusItemsOf(s, now, plainMode, reviews, sandbox), width)
}

// reviewsHint names the reviews drawer's key; it sits left of keyHint while
// the chat tab is active.
const reviewsHint = "ctrl+o: reviews"

// keyHint sits at the right edge of the status line.
const keyHint = "tab: switch  /help"

// budgetMeterCells is how many cells the budget meter takes.
const budgetMeterCells = 8

// statusItemsOf draws the status line's items, each escaped. engine:
// connecting stands whole in place of the preset. sandbox is the phrase of
// the v26 delta, already decided, or "".
func statusItemsOf(s State, now time.Time, plainMode, chatTab bool, sandbox string) statusItems {
	it := statusItems{chatTab: chatTab}
	if s.ConnState == ConnStateConnecting {
		it.preset = "engine: connecting"
		return it
	}
	it.sandbox = sandbox
	next := func() {
		if s.NextPreset != "" {
			it.next = "next: " + presetWithReviewer(s, s.NextPreset)
		}
	}

	current := s.CurrentTurn
	if current == "" && s.Status != nil {
		// A turn open in another conversation is still a turn in progress: the
		// status reply names it and its record carries the state.
		for _, id := range s.Status.TurnsOpen {
			if ti, ok := s.Turns[id]; ok && !isTerminalState(ti.State) {
				current = id
				break
			}
		}
	}
	if current == "" {
		if s.Status != nil {
			it.preset = presetWithReviewer(s, s.Status.DefaultPreset)
			it.auto = autoItem(s)
			next()
			it.state = "idle"
			// The turn that ended last keeps its reason beside the state, so
			// a reduced approval is not read as a plain one once it is over.
			if ti, ok := lastTurn(s); ok && isTerminalState(ti.State) && ti.TerminalReason != nil && *ti.TerminalReason != "" {
				it.reason = safeLine(*ti.TerminalReason)
			}
		}
		return it
	}
	ti, ok := s.Turns[current]
	if !ok {
		return it
	}

	it.preset = presetWithReviewer(s, ti.Preset)
	it.auto = autoItem(s)
	if ti.State == wire.StateSelecting && it.auto == "" {
		// The turn is being selected whatever the setting is now.
		it.auto = "auto"
	}
	next()
	if ti.QuickProfile != nil && *ti.QuickProfile != "" {
		if ti.ModeOverride {
			it.quick = safeLine(fmt.Sprintf("quick:%s (mode set by /mode)", *ti.QuickProfile))
		} else {
			it.quick = safeLine("quick:" + *ti.QuickProfile)
		}
	}
	it.state = safeLine(ti.State)
	if ti.TerminalReason != nil && *ti.TerminalReason != "" {
		it.reason = safeLine(*ti.TerminalReason)
	}

	if !ti.SubmittedAt.IsZero() {
		elapsed := formatDuration(max(now.Sub(ti.SubmittedAt), 0))
		switch {
		case ti.DeadlineDur > 0:
			it.elapsed = fmt.Sprintf("%s / %s", elapsed, formatDuration(ti.DeadlineDur))
		case ti.TurnDeadline != nil:
			it.elapsed = fmt.Sprintf("%s / %s", elapsed, formatDuration(ti.TurnDeadline.Sub(ti.SubmittedAt)))
		default:
			it.elapsed = elapsed
		}
	}

	switch {
	case ti.LimitTokens > 0:
		if !plainMode {
			it.meter = "[" + budgetMeter(ti.EstimatedTokens, ti.LimitTokens) + "]"
		}
		it.tokens = fmt.Sprintf("est. %d / %d", ti.EstimatedTokens, ti.LimitTokens)
	case ti.EstimatedTokens > 0:
		it.tokens = fmt.Sprintf("est. %d", ti.EstimatedTokens)
	}

	if ti.Round > 0 && ti.MaxRounds > 0 {
		it.round = fmt.Sprintf("round %d/%d", ti.Round, ti.MaxRounds)
	}
	return it
}

// lastTurn is the turn of this conversation submitted last. The conversation's own order is
// authoritative when it is known; otherwise the highest SubmitSeq, the later SubmittedAt breaking
// a tie.
func lastTurn(s State) (TurnInfo, bool) {
	if s.Scope != nil {
		for i := len(s.Scope.Order) - 1; i >= 0; i-- {
			if ti, ok := s.Turns[s.Scope.Order[i]]; ok && s.Scope.Turns[s.Scope.Order[i]] {
				return ti, true
			}
		}
	}
	var last TurnInfo
	found := false
	for id, ti := range s.Turns {
		if !s.inScope(id) {
			continue
		}
		if !found || ti.SubmitSeq > last.SubmitSeq || ti.SubmitSeq == last.SubmitSeq && ti.SubmittedAt.After(last.SubmittedAt) {
			last, found = ti, true
		}
	}
	return last, found
}

// presetWithReviewer is the preset's name, with the one-reviewer words when it
// is a deliberate preset with exactly one required reviewer.
func presetWithReviewer(s State, name string) string {
	if dp, ok := deliberatePresetNamed(s, name); ok && dp.OneNonAuthorReviewer {
		return safeLine(name + ", " + oneNonAuthorReviewer)
	}
	return safeLine(name)
}

// budgetMeter draws how much of the limit the estimate takes, in
// budgetMeterCells cells. The numbers beside it carry the same meaning.
func budgetMeter(est, limit int64) string {
	filled := int(min(max(est, 0)*budgetMeterCells/limit, budgetMeterCells))
	return strings.Repeat("█", filled) + strings.Repeat("░", budgetMeterCells-filled)
}

// formatDuration returns a human-readable duration string (e.g., "1m23s", "12s").
func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	minutes := int(d.Minutes())
	seconds := int(d.Seconds()) % 60
	if minutes > 0 {
		return fmt.Sprintf("%dm%ds", minutes, seconds)
	}
	return fmt.Sprintf("%ds", seconds)
}

// rosterChangedBanner says the roster file differs from the one the run was
// started from, and how to apply it (v12 delta, R3).
const rosterChangedBanner = "roster file changed since start; /reload to apply"

// reloadBanner is the strip's line for a reload being observed (v12 delta,
// section 6): reloading; reloading (probing) while the new engine answers
// probing; restart not confirmed when no engine has answered for 15 seconds.
func reloadBanner(r ReloadState) string {
	switch {
	case r.Unconfirmed:
		return "engine: restart not confirmed"
	case r.Probing:
		return "engine: reloading (probing)"
	}
	return "engine: reloading"
}

// renderBanners returns the banners to display above the strip.
// Order: deadlines: provisional, roster file changed, engine: reconnecting or
// the reload's line, quick: unapproved.
// If height constraint would leave the tab area with fewer than 5 lines (height - banners - strip - input),
// only the first banner is shown with a "+N more" marker.
func renderBanners(s State) []string {
	var banners []string

	// The identity warning sorts first, so the height cap never folds it
	// into a count.
	if b := identityBanner(s); b != "" {
		banners = append(banners, b)
	}

	if s.Status != nil {
		if s.Status.DeadlinesProvisional {
			banners = append(banners, "deadlines: provisional")
		}
		if s.Status.RosterFileChanged {
			banners = append(banners, rosterChangedBanner)
		}
	}

	// A reload being observed stands in place of the reconnect notice, and
	// stays while the TUI is connected to the engine that is restarting.
	switch {
	case s.Reload != nil:
		banners = append(banners, reloadBanner(*s.Reload))
	case s.ConnState == ConnStateReconnecting:
		banners = append(banners, "engine: reconnecting")
	}

	if s.UnapprovedProfile != nil && *s.UnapprovedProfile != "" {
		banners = append(banners, fmt.Sprintf("quick: unapproved %s", *s.UnapprovedProfile))
	}
	if s.QuickInvalid != "" {
		banners = append(banners, s.QuickInvalid)
	}

	// Banners carry paths and profile names from the workspace; escape them
	// here so no setter can bypass the boundary.
	for i, b := range banners {
		banners[i] = safeLine(b)
	}
	return banners
}

// identityBanner names, in sorted order, each participant whose identity the
// engine only matched by name, or "" when none applies. The ids are escaped
// by renderBanners with the rest.
func identityBanner(s State) string {
	var ids []string
	for id, p := range s.Participants {
		if p.Identity == "" || p.Identity == "unknown" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	sort.Strings(ids)
	return "identity: unknown(name-matched): " + strings.Join(ids, ", ")
}
