package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/wire"
	"github.com/mattn/go-runewidth"
)

// unprobedHint is what to do about a participant the engine has no usable probe
// record for.
const unprobedHint = "run syndic probe, then restart the engine"

// modelFamily is the display-only family of a reported model name: lower-cased
// and cut at the first ':', '-', '.' or digit.
func modelFamily(name string) string {
	name = strings.ToLower(name)
	if i := strings.IndexFunc(name, func(r rune) bool { return r == ':' || r == '-' || r == '.' || unicode.IsDigit(r) }); i >= 0 {
		name = name[:i]
	}
	return name
}

// sameFamily reports whether two reported model names share a family. An empty
// family matches nothing.
func sameFamily(a, b string) bool {
	fa := modelFamily(a)
	return fa != "" && fa == modelFamily(b)
}

// participantIDs returns the roster's participant ids in display order.
func participantIDs(s State) []string {
	ids := make([]string, 0, len(s.Participants))
	for id := range s.Participants {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// currentAuthor is the author of the current turn and whether there is one.
func currentAuthor(s State) (ParticipantInfo, bool) {
	ti, ok := s.Turns[s.CurrentTurn]
	if !ok || ti.Author == "" {
		return ParticipantInfo{}, false
	}
	p, ok := s.Participants[ti.Author]
	if !ok {
		p = ParticipantInfo{ID: ti.Author}
	}
	return p, true
}

// countUnprobed returns the number of participants in the default preset that are unprobed.
func countUnprobed(s State) int {
	count := 0
	for _, p := range s.Participants {
		if p.InDefaultPreset && p.State == "unprobed" {
			count++
		}
	}
	return count
}

// webFileParticipants names the participants exposed to web with file content
// (ParticipantInfo.WebFile), in display order, each as it is shown elsewhere.
// The engine reports the exposure only when it is live, so a participant whose
// built-in web is not offered but who holds a web MCP tool is still named.
func webFileParticipants(s State) []string {
	var out []string
	for _, id := range participantIDs(s) {
		if s.Participants[id].WebFile {
			out = append(out, plain(id))
		}
	}
	return out
}

// execLines is the exec state of the participants reply: offered or not and
// why, the backend, the opt-out line, and each participant exposed to a network
// list with the list. Nothing when the engine reports no exec state or no participant holds exec. Every
// string comes from the engine's config or a command's host list, so each goes
// through safe text.
func execLines(s State, width int) []string {
	if s.Status == nil || s.Status.Exec == nil {
		return nil
	}
	ex := s.Status.Exec
	if len(ex.Participants) == 0 && ex.OptOut == "" && ex.OptOutLine == "" {
		return nil // no roster participant holds exec: nothing to report
	}
	var out []string
	if ex.Offered {
		out = append(out, "exec: offered")
	} else {
		out = append(out, "exec: not offered: "+plain(orDash(ex.OffReason)))
	}
	if ex.Backend != "" {
		out = append(out, "exec backend: "+plain(ex.Backend))
	}
	if ex.OptOut != "" {
		out = append(out, wrapText(ex.OptOut, width)...) // the engine's own line, as sent
	}
	if ex.OptOutLine != "" {
		out = append(out, wrapText(plain(ex.OptOutLine), width)...) // the roster's line (v26 delta, section 7)
	}
	for _, id := range ex.Participants {
		if r, ok := ex.Unoffered[id]; ok {
			out = append(out, "exec off for "+plain(id)+": "+plain(r))
		}
	}
	for _, e := range ex.Exposed {
		hosts := make([]string, len(e.NetworkAllow))
		for i, h := range e.NetworkAllow {
			hosts[i] = plain(h)
		}
		out = append(out, "exec exposed: "+plain(e.Participant)+" with network list "+strings.Join(hosts, ", "))
	}
	if len(ex.Participants) > 0 {
		names := make([]string, len(ex.Participants))
		for i, id := range ex.Participants {
			names[i] = plain(id)
		}
		out = append(out, "exec participants: "+strings.Join(names, ", "))
	}
	return out
}

// engineTimeLayout is how the tab writes a time the engine sent.
const engineTimeLayout = "2006-01-02 15:04:05Z"

// engineTime shows an RFC 3339 time the engine sent, with its distance from
// now: "(in 5m0s)" or "(3m20s ago)". A value that does not parse is shown as
// sent, through safe text.
func engineTime(raw string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return plain(raw)
	}
	rel := formatAge(now.Sub(t)) + " ago"
	if t.After(now) {
		rel = "in " + formatAge(t.Sub(now))
	}
	return t.UTC().Format(engineTimeLayout) + " (" + rel + ")"
}

// cooldownEnd is a cooldown's end: "until <time>", or "until cleared" for an
// unbounded one, which only clear-cooldown ends (v10 delta, section 3).
func cooldownEnd(until *string, unbounded bool, now time.Time) string {
	if unbounded || until == nil {
		return "until cleared"
	}
	return "until " + engineTime(*until, now)
}

// participantTarget is how /resume and /suspend name the participant: the
// bare id, or "participant <id>" when the id is itself one of the words that
// begin a named form, since the bare form cannot name such a participant
// (OQ-21). The tab prints this so that every line it prints is read as the
// row it was printed for.
func participantTarget(id string) string {
	if isTargetWord(id) {
		return wordParticipant + " " + plain(id)
	}
	return plain(id)
}

// commandLine is a command line the participants tab prints for a row, or
// none. line is the exact text the tab would print, after the safe-text
// path, and want the request the row calls for. The line is read as a typed
// line is read, by the parser dispatch uses (resumeReading), and is printed
// only when that reading is want and no other: the same command, the same
// kind of target (a participant, an endpoint or a scope), a name equal byte
// for byte to the row's, and the same clear-cooldown modifier, present or
// absent (OQ-24). So a name the grammar splits into words, one the display
// escapes, an empty one, or any other whose line reads back as something
// else, gets no command line, and nothing is drawn in its place.
func commandLine(line string, want wire.ResumeRequest) (string, bool) {
	got, ok := resumeReading(line)
	return line, ok && sameResume(got, want)
}

// sameResume reports whether two resume requests are the same request: the
// same kind of target, named the same byte for byte, with clear-cooldown in
// both or in neither.
func sameResume(a, b wire.ResumeRequest) bool {
	return sameName(a.Participant, b.Participant) && sameName(a.Endpoint, b.Endpoint) && sameName(a.Scope, b.Scope) &&
		a.Member == nil && b.Member == nil && a.ClearCooldown == b.ClearCooldown
}

func sameName(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// resumeLine is the command that resumes the participant's row that is not
// healthy: the endpoint row's resumes the endpoint, a member row's the
// participant (v10 delta, section 4, "Operator"). ok is false when the line
// the tab would print does not read back as that request (OQ-24).
func resumeLine(p ParticipantInfo) (line string, ok bool) {
	if p.Health != nil && p.Health.Row == "endpoint" {
		return commandLine("/resume endpoint "+plain(p.Endpoint), wire.ResumeRequest{Endpoint: &p.Endpoint})
	}
	return commandLine("/resume "+participantTarget(p.ID), wire.ResumeRequest{Participant: &p.ID})
}

// clearLine is the command that resumes the participant and clears the
// cooldowns that stop it, when the line reads back as that request (OQ-24).
func clearLine(id string) (line string, ok bool) {
	return commandLine("/resume "+participantTarget(id)+" "+clearCooldownWord, wire.ResumeRequest{Participant: &id, ClearCooldown: true})
}

// scopeClearLine is the command that clears every cooldown of the named
// scope, when the line reads back as that request (OQ-24).
func scopeClearLine(name string) (line string, ok bool) {
	return commandLine("/resume scope "+plain(name)+" "+clearCooldownWord, wire.ResumeRequest{Scope: &name, ClearCooldown: true})
}

// scopeName is the rate_limit_scope a scope key names, and whether it names
// one: "name:<scope>" does, a derived identity does not. Only a named scope
// can be cleared with /resume scope.
func scopeName(scopeKey string) (string, bool) {
	return strings.CutPrefix(scopeKey, "name:")
}

// healthEntry is the tab's account of one participant that is not healthy or
// is under a cooldown: its state, the cause, which row, since, the next check,
// the last result and the /resume line that resumes it; and, for a cooldown,
// the cause, its end and the line that clears it. A row whose command line
// would not read back as the row's own request gets no command line, and
// nothing in its place (OQ-24). Every value the engine sent goes through
// plain, so a line holds safe text before it is wrapped.
func healthEntry(p ParticipantInfo, now time.Time) []string {
	var lines []string
	if h := p.Health; h != nil {
		lines = append(lines, fmt.Sprintf("%s: %s, cause %s, %s row, since %s", plain(p.ID), plain(orDash(p.State)), plain(orDash(h.Cause)), plain(orDash(h.Row)), engineTime(h.Since, now)))
		next := "none"
		if h.NextCheck != nil {
			next = engineTime(*h.NextCheck, now)
		}
		last := "none"
		if r := h.LastResult; r != nil {
			last = plain(orDash(r.Class)) + " " + plain(orDash(r.TransportStatus)) + " at " + engineTime(r.At, now)
		}
		lines = append(lines, "  next check "+next+"; last result "+last)
		if line, ok := resumeLine(p); ok {
			lines = append(lines, "  resume: "+line)
		}
	}
	if c := p.Cooling; c != nil {
		lines = append(lines, fmt.Sprintf("%s: cooling, cause %s, %s", plain(p.ID), plain(orDash(c.Cause)), cooldownEnd(c.Until, c.Unbounded, now)))
		if line, ok := clearLine(p.ID); ok {
			lines = append(lines, "  clear: "+line)
		}
	}
	return lines
}

// healthLines is the participants tab's account of every participant that is
// not healthy or is cooling, in id order, then of every cooldown record the
// participants reply lists with its end, each with the /resume scope line
// that clears it when its scope is a named one and the line reads back as
// that scope's clear (OQ-24). Each line is wrapped to width with its indent
// kept.
func healthLines(s State, width int, now time.Time) []string {
	var lines []string
	for _, id := range participantIDs(s) {
		lines = append(lines, healthEntry(s.Participants[id], now)...)
	}
	if s.Status != nil && len(s.Status.Cooldowns) > 0 {
		lines = append(lines, "cooldowns:")
		for _, c := range s.Status.Cooldowns {
			lines = append(lines, fmt.Sprintf("  %s %s, cause %s, %s", plain(orDash(c.ScopeKey)), plain(orDash(c.Model)), plain(orDash(c.Cause)), cooldownEnd(c.NotBefore, c.Unbounded, now)))
			if c.Identity != "" && c.Identity != c.ScopeKey {
				lines = append(lines, "    identity "+plain(c.Identity))
			}
			if name, ok := scopeName(c.ScopeKey); ok {
				if line, ok := scopeClearLine(name); ok {
					lines = append(lines, "    clear: "+line)
				}
			}
		}
	}
	var out []string
	for _, l := range lines {
		out = append(out, wrapIndented(l, width)...)
	}
	return out
}

// wrapIndented wraps a line of safe text to width cells, giving every
// continuation line the indent of the first. wrapText escapes what it wraps,
// which leaves text that is already safe unchanged.
func wrapIndented(l string, width int) []string {
	indent := len(l) - len(strings.TrimLeft(l, " "))
	if indent >= width {
		indent = 0
	}
	pad := strings.Repeat(" ", indent)
	var out []string
	for _, w := range wrapText(l[indent:], width-indent) {
		out = append(out, pad+w)
	}
	return out
}

// execHolder reports whether a preset gives the participant exec.
func execHolder(s State, id string) bool {
	return s.Status != nil && s.Status.Exec != nil && slices.Contains(s.Status.Exec.Participants, id)
}

// execCell is the participant's exec state for the table: "-" when it does not
// hold exec, "off" when it holds it but is not offered it, else "exec", with
// "!net" for a network list.
func execCell(s State, id string) string {
	if !execHolder(s, id) {
		return "-"
	}
	ex := s.Status.Exec
	if _, off := ex.Unoffered[id]; off || !ex.Offered {
		return "off"
	}
	for _, e := range ex.Exposed {
		if e.Participant == id {
			return "exec+net"
		}
	}
	return "exec"
}

// execDetail is the selected participant's exec lines: whether it is offered
// and, beside every holder, the opt-out line when the sandbox is none.
func execDetail(s State, id string, width int) []string {
	if !execHolder(s, id) {
		return nil
	}
	ex := s.Status.Exec
	line := "  exec: offered"
	if r, off := ex.Unoffered[id]; off {
		line = "  exec: not offered: " + plain(r)
	} else if !ex.Offered {
		line = "  exec: not offered: " + plain(orDash(ex.OffReason))
	}
	out := []string{line}
	if line := unsandboxedExecLine(s); line != "" {
		for _, l := range wrapText(line, max(width-2, 1)) {
			out = append(out, "  "+l)
		}
	}
	return out
}

// unsandboxedTurnEntry is the participants reply's entry for the open turn of
// the open conversation when that turn is recorded none under a roster whose
// own setting is required; ok is false otherwise.
func unsandboxedTurnEntry(s State) (wire.UnsandboxedTurn, bool) {
	if s.UnsandboxedTurn == "" || s.Status == nil || s.Status.Exec == nil {
		return wire.UnsandboxedTurn{}, false
	}
	for _, u := range s.Status.Exec.Unsandboxed {
		if u.TurnID == s.UnsandboxedTurn {
			return u, true
		}
	}
	return wire.UnsandboxedTurn{TurnID: s.UnsandboxedTurn, Line: sandbox.NoneNotice}, true
}

// unsandboxedExecLine is v7's line shown beside a participant that holds exec:
// the roster's under sandbox = "none", else the open turn's when it is
// recorded none (v26 delta, section 7). Empty when neither applies.
func unsandboxedExecLine(s State) string {
	ex := s.Status.Exec
	if ex.OptOut != "" {
		return ex.OptOut
	}
	if u, ok := unsandboxedTurnEntry(s); ok {
		return u.Line
	}
	return ""
}

// markedSameFamily reports whether p is a reviewer of the current turn whose
// reported model is in the author's family.
func markedSameFamily(s State, p ParticipantInfo) bool {
	author, ok := currentAuthor(s)
	if !ok || p.ID == author.ID || !slices.Contains(s.Turns[s.CurrentTurn].Reviewers, p.ID) {
		return false
	}
	return sameFamily(p.ReportedModel, author.ReportedModel)
}

// renderParticipants returns the participants tab: the author line, the roster
// table, the selected participant's detail, and the pools with their holds.
// Every line is at most width cells wide.
func renderParticipants(s State, width, height int, selectedID string, now time.Time) string {
	width = max(width, 1)
	var head, table, detail, pools []string
	if author, ok := currentAuthor(s); ok {
		head = []string{fmt.Sprintf("author: %s (%s)", plain(author.ID), plain(orDash(author.ReportedModel)))}
	}
	if unprobed := countUnprobed(s); unprobed > 0 {
		head = append(head, fmt.Sprintf("participants: %d unprobed", unprobed))
	}
	head = append(head, healthLines(s, width, now)...)
	if exposed := webFileParticipants(s); len(exposed) > 0 {
		head = append(head, "web + file content: allowed for "+strings.Join(exposed, ", ")+"; pre-send checks + referee")
		// The value is roster-wide, so the first exposed participant's line
		// stands for all of them.
		for _, id := range participantIDs(s) {
			if p := s.Participants[id]; p.WebFile && p.FetchedPages != "" {
				head = append(head, plain(p.FetchedPages))
				break
			}
		}
	}
	head = append(head, execLines(s, width)...)
	head = append(head, deliberateLines(s)...)
	head = append(head, selectorLines(s)...)
	// The chat's banner strip folds past maxBannerLines into "+<n> more";
	// this tab lists every banner that applies.
	if all := renderBanners(s); len(all) > maxBannerLines {
		head = append(head, all...)
	}
	ids := participantIDs(s)
	selIdx := 0
	if len(ids) == 0 {
		table = []string{"no participants"}
	} else {
		table = participantTable(s, ids, selectedID, width, now)
		for i, id := range ids {
			if id == selectedID {
				selIdx = i
			}
		}
		if p, ok := s.Participants[selectedID]; ok {
			detail = append(participantDetail(s, p, now), execDetail(s, p.ID, width)...)
		}
	}
	// Probe subjects are listed in full below the pools, since they are not
	// participants and so cannot be selected; the same cut applies to both.
	pools = append(mcpServerLines(s, width), poolLines(s, now)...)
	pools = append(pools, probeSubjectLines(s, now)...)

	// Fit the height: the table scrolls around the selection first, and the
	// pools are cut last, leaving a marker that PgDn reaches the rest.
	if height > 0 {
		avail := func() int { return height - len(head) - 1 - len(detail) - len(pools) }
		if len(ids) > 0 {
			rows := table[1:]
			keep := max(avail(), 1)
			if keep < len(rows) {
				start := min(max(selIdx-keep/2, 0), len(rows)-keep)
				rows = rows[start : start+keep]
			}
			table = append([]string{table[0]}, rows...)
		}
		if over := len(head) + len(table) + len(detail) + len(pools) - height; over > 0 && len(pools) > 0 {
			cut := min(over+1, len(pools))
			pools = append(pools[:len(pools)-cut], fmt.Sprintf("… %d more lines (PgDn)", cut))
		}
	}
	lines := append(append(append(head, table...), detail...), pools...)
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = clipCells(l, width)
	}
	return strings.Join(out, "\n")
}

// column is one table column; those with the highest priority number are
// dropped first when the table does not fit.
type column struct {
	title    string
	priority int
	cell     func(p ParticipantInfo) string
}

// participantTable renders one row per participant, dropping the lowest
// priority columns until the table fits in width.
func participantTable(s State, ids []string, selectedID string, width int, now time.Time) []string {
	cols := []column{
		{"id", 0, func(p ParticipantInfo) string { return p.ID }},
		{"state", 0, func(p ParticipantInfo) string {
			if p.Detail != "" {
				return p.State + ":" + p.Detail
			}
			return p.State
		}},
		{"pool", 1, func(p ParticipantInfo) string { return p.Pool }},
		{"model", 1, func(p ParticipantInfo) string {
			m := orDash(p.ReportedModel)
			if markedSameFamily(s, p) {
				m += " same-family"
			}
			return m
		}},
		{"exec", 2, func(p ParticipantInfo) string { return execCell(s, p.ID) }},
		{"roles", 2, func(p ParticipantInfo) string { return orDash(strings.Join(p.EligibleRoles, ",")) }},
		{"probed", 3, func(p ParticipantInfo) string {
			if p.ProbeObservedAt == nil {
				return "-"
			}
			return formatAge(now.Sub(*p.ProbeObservedAt))
		}},
		{"ctx", 4, func(p ParticipantInfo) string {
			if p.ContextBound == nil {
				return "-"
			}
			return fmt.Sprint(*p.ContextBound)
		}},
	}
	const gap = 2
	const mark = 2 // the selection marker and its space
	for {
		total := mark + gap*(len(cols)-1)
		for _, c := range cols {
			total += columnWidth(s, ids, c)
		}
		if total <= width || len(cols) <= 2 {
			break
		}
		worst := 0
		for i, c := range cols {
			if c.priority >= cols[worst].priority {
				worst = i
			}
		}
		cols = append(cols[:worst], cols[worst+1:]...)
	}

	row := func(sel string, cell func(c column) string) string {
		parts := make([]string, len(cols))
		for i, c := range cols {
			parts[i] = cell(c)
			if i < len(cols)-1 {
				parts[i] = padCells(parts[i], columnWidth(s, ids, c))
			}
		}
		return sel + strings.Join(parts, strings.Repeat(" ", gap))
	}
	lines := []string{row("  ", func(c column) string { return c.title })}
	for _, id := range ids {
		p := s.Participants[id]
		sel := "  "
		if id == selectedID {
			sel = "> "
		}
		lines = append(lines, row(sel, func(c column) string { return plain(c.cell(p)) }))
	}
	return lines
}

func columnWidth(s State, ids []string, c column) int {
	w := runewidth.StringWidth(c.title)
	for _, id := range ids {
		w = max(w, runewidth.StringWidth(plain(c.cell(s.Participants[id]))))
	}
	return w
}

// participantDetail lists everything the status reply says about p.
func participantDetail(s State, p ParticipantInfo, now time.Time) []string {
	lines := []string{"detail: " + plain(p.ID)}
	state := p.State
	if p.Detail != "" {
		state += " (" + p.Detail + ")"
	}
	lines = append(lines, "  state: "+plain(state))
	if p.State == "unprobed" {
		lines = append(lines, "  hint: "+unprobedHint)
	}
	identity := p.Identity
	if identity == "" || identity == "unknown" {
		identity = "unknown (name-matched)"
	}
	billing := p.DeclaredBilling
	if p.DeclaredBilling == "metered" && p.SpendingControl == "external" {
		billing = "metered, external spending control"
	}
	lines = append(lines,
		"  pool: "+plain(p.Pool)+"  model: "+orDash(plain(p.ReportedModel)),
		"  identity: "+plain(identity),
		"  roles: "+orDash(plain(strings.Join(p.EligibleRoles, ", ")))+"  billing: "+orDash(plain(billing)),
	)
	if marked := markedSameFamily(s, p); marked {
		lines = append(lines, "  same-family: reported model is in the author's family")
	}
	if p.ProbeObservedAt != nil {
		probeTime := fmt.Sprintf("  probe observed_at: %s (%s ago)", p.ProbeObservedAt.UTC().Format("2006-01-02 15:04:05Z"), formatAge(now.Sub(*p.ProbeObservedAt)))
		if p.ProbeAtStart {
			probeTime += ", probed at start"
		}
		lines = append(lines, probeTime)
	} else {
		lines = append(lines, "  probe observed_at: none")
		if p.FailingStep != "" {
			lines = append(lines, "  probe failed at: "+plain(p.FailingStep))
		}
		if p.ServerStatus != "" {
			lines = append(lines, "  server status: "+plain(p.ServerStatus))
		}
	}
	if p.RetryCommand != "" {
		lines = append(lines, "  retry: "+plain(p.RetryCommand))
	}
	if p.WebFile {
		lines = append(lines, "  web + file content: allowed, pre-send checks + referee")
		if p.FetchedPages != "" {
			lines = append(lines, "  "+plain(p.FetchedPages))
		}
	}
	if p.WebOff != "" {
		lines = append(lines, "  web: not offered, "+plain(p.WebOff))
	}
	if p.SearchOff != "" {
		lines = append(lines, "  web_search: not offered, "+plain(p.SearchOff))
	}
	for _, m := range p.MCPByIndex {
		lines = append(lines, "  mcp by index ("+plain(m.Preset)+"): "+plain(strings.Join(m.Servers, ", ")))
	}
	// The design takes the output bound from the probe record alone.
	lines = append(lines, "  context bound: "+bound(p.ContextBound, p.ContextSource)+"  output bound: "+bound(p.OutputBound, "probe"))
	bpt := "-"
	if p.BytesPerToken != nil {
		bpt = fmt.Sprintf("%.2f (%s)", *p.BytesPerToken, orDash(plain(p.BytesPerTokenSource)))
	}
	if p.Estimate == "exceeded" {
		bpt += "  estimate: exceeded"
	}
	lines = append(lines, "  bytes per token: "+bpt)
	if p.EligibleRequiredReviewer == "unknown" && hasRole(p, "reviewer") {
		truncationLine := "  truncation: unknown"
		if p.AcceptUnknownTruncation {
			truncationLine += " (accepted)"
		}
		lines = append(lines, truncationLine)
	}
	return lines
}

func hasRole(p ParticipantInfo, role string) bool {
	for _, r := range p.EligibleRoles {
		if r == role {
			return true
		}
	}
	return false
}

// bound shows a token bound with its source, or a dash when there is none.
func bound(v *int64, source string) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%d (%s)", *v, orDash(plain(source)))
}

// poolLines lists each pool with its concurrency and holds, then any orphaned
// holds.
func poolLines(s State, now time.Time) []string {
	var lines []string
	names := make([]string, 0, len(s.Pools))
	for name := range s.Pools {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > 0 {
		lines = append(lines, "pools:")
	}
	for _, name := range names {
		pool := s.Pools[name]
		lines = append(lines, fmt.Sprintf("  %s: concurrency %d, %d held", plain(name), pool.Concurrency, len(pool.Holds)))
		for _, h := range pool.Holds {
			lines = append(lines, fmt.Sprintf("    hold %s, age %s%s", plain(h.AttemptID), holdAge(h.HeldSince, now), groupSuffix(h.Group)))
		}
	}
	if len(s.OrphanedHolds) > 0 {
		lines = append(lines, "orphaned holds:")
		for _, h := range s.OrphanedHolds {
			lines = append(lines, fmt.Sprintf("  pool %s, attempt %s%s", plain(h.Pool), plain(h.AttemptID), groupSuffix(h.Group)),
				fmt.Sprintf("    /release %s %s", plain(h.Pool), plain(h.AttemptID)))
		}
	}
	return lines
}

func groupSuffix(group []wire.GroupMember) string {
	if len(group) == 0 {
		return ""
	}
	parts := make([]string, len(group))
	for i, m := range group {
		parts[i] = plain(m.EndpointName + "/" + m.Model)
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func holdAge(heldSince string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, heldSince)
	if err != nil {
		return "unknown"
	}
	return formatAge(now.Sub(t))
}

// formatAge shows an age at one or two units: 45s, 3m20s, 2h5m, 3d4h.
func formatAge(d time.Duration) string {
	d = max(d, 0).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// plain is safeLine: a name or detail from an adapter is shown as safe text
// on one line, so it cannot drive the terminal or break a row.
func plain(s string) string { return safeLine(s) }

// clipCells cuts s to at most width cells, ending in an ellipsis when it cuts.
func clipCells(s string, width int) string {
	if runewidth.StringWidth(s) <= width {
		return s
	}
	return runewidth.Truncate(s, width, "…")
}

// probeSubjectLines lists each probe subject (a referee identity) with its
// probe state. A subject is no participant, so no roles are shown for it.
func probeSubjectLines(s State, now time.Time) []string {
	if len(s.ProbeSubjects) == 0 {
		return nil
	}
	keys := make([]string, 0, len(s.ProbeSubjects))
	for k := range s.ProbeSubjects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := []string{"probe subjects:"}
	for _, k := range keys {
		subj := s.ProbeSubjects[k]
		state := subj.State
		if subj.Detail != "" {
			state += ":" + subj.Detail
		}
		lines = append(lines, fmt.Sprintf("  %s %s/%s: %s", plain(subj.Kind), plain(subj.Endpoint), plain(subj.Model), plain(state)))
		if subj.ProbeObservedAt != nil {
			at := fmt.Sprintf("    probe observed_at: %s (%s ago)", subj.ProbeObservedAt.UTC().Format("2006-01-02 15:04:05Z"), formatAge(now.Sub(*subj.ProbeObservedAt)))
			if subj.ProbeAtStart {
				at += ", probed at start"
			}
			lines = append(lines, at)
		} else if subj.ProbeAtStart {
			lines = append(lines, "    probed at start")
		} else if subj.State != "probed" {
			lines = append(lines, "    probe observed_at: none")
		}
		if subj.FailingStep != "" {
			lines = append(lines, "    probe failed at: "+plain(subj.FailingStep))
		}
		if subj.ServerStatus != "" {
			lines = append(lines, "    server status: "+plain(subj.ServerStatus))
		}
		if subj.RetryCommand != "" {
			lines = append(lines, "    retry: "+plain(subj.RetryCommand))
		}
	}
	return lines
}

// deliberateLines describes each deliberate preset: the one-reviewer words
// when they apply, each participant's part, `critic without a vote` for a
// proposer that is not a required reviewer, and the open turn's projection
// per phase.
func deliberateLines(s State) []string {
	if s.Status == nil {
		return nil
	}
	var lines []string
	for _, dp := range s.Status.Deliberate {
		head := "deliberate preset " + plain(dp.Preset)
		if dp.OneNonAuthorReviewer {
			head += ": " + oneNonAuthorReviewer
		}
		lines = append(lines, head)
		for _, p := range dp.Parts {
			parts := make([]string, len(p.Parts))
			for i, part := range p.Parts {
				parts[i] = strings.ReplaceAll(part, "_", " ")
			}
			if slices.Contains(dp.CriticsWithoutVote, p.Participant) {
				parts = append(parts, "critic without a vote")
			}
			lines = append(lines, fmt.Sprintf("  %s: %s", plain(p.Participant), strings.Join(parts, ", ")))
		}
		for _, ph := range dp.Phases {
			lines = append(lines, fmt.Sprintf("  %s %s: ~%d tokens in, up to %d out", plain(ph.Phase), plain(ph.Participant), ph.EstimatedTokens, ph.MaxOutputTokens))
		}
	}
	return lines
}

// mcpServerLines lists each MCP server the participants reply reports with
// what the operator needs to judge it (v9 delta, section 10): transport, pin
// state per tool, file_egress, whether it is file-holding and why, identity,
// the address and origin lists, a local server's instance, state, workspace
// and network list, and the engine's own workspace, shared, network, exposure
// and unconfined lines where they apply. Every value comes from configuration
// or a server, so each goes through safe text.
func mcpServerLines(s State, width int) []string {
	if s.Status == nil || len(s.Status.MCPServers) == 0 {
		return nil
	}
	list := func(v []string) string {
		out := make([]string, len(v))
		for i, x := range v {
			out[i] = plain(x)
		}
		return strings.Join(out, ", ")
	}
	lines := []string{"mcp servers:"}
	for _, m := range s.Status.MCPServers {
		lines = append(lines, "  "+plain(m.Name)+": "+plain(orDash(m.Transport)))
		if m.URL != "" {
			lines = append(lines, "    url: "+plain(m.URL))
		}
		if m.Command != "" {
			lines = append(lines, "    command: "+plain(strings.Join(append([]string{m.Command}, m.Args...), " ")))
		}
		tools := make([]string, 0, len(m.Classes)+len(m.Pins))
		for t := range m.Classes {
			tools = append(tools, t)
		}
		for t := range m.Pins {
			if _, ok := m.Classes[t]; !ok {
				tools = append(tools, t)
			}
		}
		sort.Strings(tools)
		for _, t := range tools {
			line := "    tool " + plain(t) + ": pin " + plain(orDash(m.Pins[t]))
			if c := m.Classes[t]; c != "" {
				line += ", " + plain(c)
			}
			lines = append(lines, line)
		}
		lines = append(lines, fmt.Sprintf("    file_egress: %t", m.FileEgress))
		holding := "    file-holding: no"
		if m.FileHolding {
			holding = "    file-holding: yes, " + plain(orDash(m.FileHoldingWhy))
		}
		lines = append(lines, holding)
		if m.ServerIdentity != "" {
			lines = append(lines, "    server_identity: "+plain(m.ServerIdentity))
		}
		if len(m.AddressAllow) > 0 {
			lines = append(lines, "    address_allow: "+list(m.AddressAllow))
		}
		if len(m.AuthOrigins) > 0 {
			lines = append(lines, "    auth_origins: "+list(m.AuthOrigins))
		}
		if m.Instance != "" {
			lines = append(lines, "    instance: "+plain(m.Instance))
		}
		if m.State != "" {
			lines = append(lines, "    state: "+plain(m.State))
		}
		if m.Workspace != "" {
			lines = append(lines, "    workspace: "+plain(m.Workspace))
		}
		if len(m.NetworkAllow) > 0 {
			lines = append(lines, "    network_allow: "+list(m.NetworkAllow))
		}
		for _, l := range []string{m.WorkspaceLine, m.SharedLine, m.NetworkLine} {
			if l != "" {
				lines = append(lines, "    "+plain(l))
			}
		}
		// v9's line is wrapped, not clipped, so the statement that confinement
		// is unenforced is whole at every width: the engine's own line under a
		// roster with sandbox = "none", else the open turn's for an instance =
		// "turn" server when that turn is recorded none (v26 delta, section 7).
		unconfined := []string{m.UnconfinedLine}
		if m.UnconfinedLine == "" && m.Instance == "turn" {
			unconfined = turnUnconfinedLines(s, m.Name)
		}
		for _, l := range unconfined {
			if l == "" {
				continue
			}
			for _, w := range wrapText(plain(l), max(width-4, 1)) {
				lines = append(lines, "    "+w)
			}
		}
		if len(m.Exposed) > 0 {
			lines = append(lines, "    exposed (file_egress, no canary or shape checks): "+list(m.Exposed))
		}
	}
	return lines
}

// turnUnconfinedLines is v9's line for a local server whose instance is
// "turn" when the open turn is recorded none: the engine's line naming the
// server, else the line built from v7's.
func turnUnconfinedLines(s State, server string) []string {
	u, ok := unsandboxedTurnEntry(s)
	if !ok {
		return nil
	}
	prefix := fmt.Sprintf("mcp server %q:", server)
	var out []string
	for _, l := range u.MCPLines {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	if len(out) == 0 && len(u.MCPLines) == 0 {
		out = append(out, prefix+" "+u.Line)
	}
	return out
}
