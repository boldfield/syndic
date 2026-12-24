package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// The effect set's states and an effect's states, as the engine reports them
// (internal/journal/effects.go).
const (
	effectSetAppliable = "appliable"
	effectSetResumable = "resumable"
	effectSetStopped   = "stopped"
)

// effectLabel is how an effect is named on screen: e1, e2, in order.
func effectLabel(i int) string { return fmt.Sprintf("e%d", i+1) }

// effectSetOpen reports whether the effect set can still take an apply or a
// discard: it is appliable, resumable or stopped.
func effectSetOpen(state string) bool {
	return state == effectSetAppliable || state == effectSetResumable || state == effectSetStopped
}

// stoppingEffect is the effect a stopped set stopped on: the first that is
// skipped, failed or uncertain and not acknowledged.
func stoppingEffect(ti TurnInfo) (int, wire.EffectResult, bool) {
	if ti.EffectsState != effectSetStopped {
		return 0, wire.EffectResult{}, false
	}
	for i, e := range ti.Effects {
		switch e.State {
		case "skipped", "failed", "uncertain":
			if e.Acknowledged == "" {
				return i, e, true
			}
		}
	}
	return 0, wire.EffectResult{}, false
}

// providerToolSuffix is the tool part of a provider name mcp_<n>_<tool>, the
// name an MCP tool is offered under (internal/mcp/names.go); ok is false for
// any other name.
func providerToolSuffix(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, "mcp_")
	if !ok {
		return "", false
	}
	i := strings.IndexByte(rest, '_')
	if i < 1 {
		return "", false
	}
	for _, r := range rest[:i] {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return rest[i+1:], rest[i+1:] != ""
}

// safeProviderTool is the bounded, safe form of a tool name that the provider
// name keeps (internal/mcp/names.go).
func safeProviderTool(tool string) string {
	safe := []byte(tool)
	if len(safe) > 40 {
		safe = safe[:40]
	}
	for i, b := range safe {
		if (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && (b < '0' || b > '9') && b != '_' {
			safe[i] = '_'
		}
	}
	return string(safe)
}

// eventKindMCPProviderNames is the event the engine journals when a turn
// starts, once per participant offered MCP tools: the provider name each tool
// is offered under, with its server and tool (internal/journal/mcp.go). It is
// not among the wire's event kinds, but the stream carries it.
const eventKindMCPProviderNames = "mcp_provider_names"

// mcpTool is one MCP tool: its server and its name there.
type mcpTool struct{ Server, Tool string }

// providerMapping is one participant's provider names for one turn, with the
// sequence number of the event that recorded it.
type providerMapping struct {
	Seq   int64
	Names map[string]mcpTool
}

// withProviderNames folds an mcp_provider_names event into the state.
func withProviderNames(s State, seq int64, body json.RawMessage) State {
	var b struct {
		Participant string `json:"participant"`
		Names       []struct {
			Name   string `json:"name"`
			Server string `json:"server"`
			Tool   string `json:"tool"`
		} `json:"names"`
	}
	if json.Unmarshal(body, &b) != nil || b.Participant == "" {
		return s
	}
	m := providerMapping{Seq: seq, Names: make(map[string]mcpTool, len(b.Names))}
	for _, n := range b.Names {
		m.Names[n.Name] = mcpTool{Server: n.Server, Tool: n.Tool}
	}
	all := copyMap(s.ProviderNames)
	all[b.Participant] = append(append([]providerMapping(nil), all[b.Participant]...), m)
	s.ProviderNames = all
	return s
}

// providerMappingFor is the mapping a participant's call was made under: the
// last one recorded before it. The engine records a turn's mapping before the
// turn dispatches anything and runs one turn at a time, so that is the call's
// turn's. ok is false when none was seen.
func providerMappingFor(s State, participant string, seq int64) (map[string]mcpTool, bool) {
	var found map[string]mcpTool
	for _, m := range s.ProviderNames[participant] {
		if m.Seq < seq {
			found = m.Names
		}
	}
	return found, found != nil
}

// toolClass is the class the participants reply gives a server's tool, or ""
// when it does not give one.
func toolClass(s State, server, tool string) string {
	if s.Status == nil {
		return ""
	}
	for _, m := range s.Status.MCPServers {
		if m.Name == server {
			return m.Classes[tool]
		}
	}
	return ""
}

// providerCallTool is the server.tool an author's call under a provider name
// stands for, and its class. The engine's recorded mapping places the name
// exactly; without it the provider name keeps only a safe, bounded form of the
// tool, so its suffix is matched against the participants reply. ok is false
// when the name is not a provider name, or the mapping does not hold it.
func providerCallTool(s State, c ToolCallInfo) (name, class string, ok bool) {
	if c.ByIndex && c.Class != "mcp" {
		return c.Server + "." + c.Tool, toolClass(s, c.Server, c.Tool), true
	}
	suffix, ok := providerToolSuffix(c.Name)
	if !ok {
		return "", "", false
	}
	who := c.Participant
	if who == "" {
		who = s.Attempts[c.AttemptID].Participant
	}
	if names, ok := providerMappingFor(s, who, c.Seq); ok {
		t, ok := names[c.Name]
		if !ok {
			return "", "", false
		}
		return t.Server + "." + t.Tool, toolClass(s, t.Server, t.Tool), true
	}
	name, class = providerTool(s, suffix)
	return name, class, true
}

// providerTool is the server.tool a provider-name suffix stands for, and its
// class, matched against the participants reply: class is "effect" or "read"
// when every tool the suffix can stand for has that class, and "" when the
// reply cannot place it. name is server.tool when one tool matches, the suffix
// otherwise.
func providerTool(s State, suffix string) (name, class string) {
	if s.Status == nil {
		return suffix, ""
	}
	var found []string
	for _, m := range s.Status.MCPServers {
		for tool, cls := range m.Classes {
			if safeProviderTool(tool) != suffix {
				continue
			}
			if class != "" && class != cls {
				return suffix, ""
			}
			class = cls
			found = append(found, m.Name+"."+tool)
		}
	}
	if len(found) == 1 {
		return found[0], class
	}
	return suffix, class
}

// stagedAs is the effect id the engine's answer to a staging call names
// ("Staged as e1. ..."), or "" when the answer is not loaded or is not that.
func stagedAs(c ToolCallInfo) string {
	if !c.OutputLoaded {
		return ""
	}
	rest, ok := strings.CutPrefix(c.Output, "Staged as e")
	if !ok {
		return ""
	}
	i := strings.IndexByte(rest, '.')
	if i < 1 {
		return ""
	}
	for _, r := range rest[:i] {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return "e" + rest[:i]
}

// providerCallLines are what the progress block shows for the author's
// executed calls under a provider name, by call id, while the turn runs. The
// engine creates the effect set only when the turn ends, so until then these
// calls are what shows staging. A call to an effect tool is "staged e1
// server.tool", with the id the engine answered or, until that answer is
// loaded, the next in order: the engine numbers only successful stagings. The
// call is placed through the provider names the engine recorded for the turn.
// A call to a read tool, or a staging the author later removed with
// unstage_effect, maps to "" and is not shown: a read call's mcp_call line
// shows it. A call the participants reply cannot place is left out of the map
// and keeps its ordinary tool line, unless the engine's answer shows it staged.
func providerCallLines(s State, turnID string) map[string]string {
	calls := sortedCalls(s, turnID)
	removed := map[string]bool{}
	for _, c := range calls {
		if c.Name == tools.NameUnstageEffect && c.Status == journal.ToolCallExecuted && c.Target != "" {
			removed[c.Target] = true
		}
	}
	out := map[string]string{}
	n := 0
	for _, c := range calls {
		if c.Class == "mcp" || c.Status != journal.ToolCallExecuted || roleOf(s, c) != "author" {
			continue
		}
		name, class, ok := providerCallTool(s, c)
		if !ok {
			continue
		}
		label := stagedAs(c)
		switch {
		case class == "read":
			out[c.ID] = ""
			continue
		case class != "effect" && label == "":
			continue
		}
		n++
		if label == "" {
			label = fmt.Sprintf("e%d", n)
		}
		if removed[label] {
			out[c.ID] = ""
			continue
		}
		line := "staged " + label + " " + name
		if c.ByIndex {
			line += " by index"
		}
		out[c.ID] = safeLine(line)
	}
	return out
}

// wrapProgress is one progress line, wrapped to width when it is positive.
func wrapProgress(text string, width int) []string {
	if width > 0 {
		return SafeTextWithPrefix(text, width)
	}
	return []string{contentPrefix + text}
}

// effectsNotApprovedLine is what an override of a turn with staged effects
// says: the reviewers did not approve them. It is empty when there are none.
func effectsNotApprovedLine(ti TurnInfo) string {
	if len(ti.Effects) == 0 {
		return ""
	}
	names := make([]string, len(ti.Effects))
	for i, e := range ti.Effects {
		names[i] = effectLabel(i) + " " + e.Server + "." + e.Tool
	}
	return "staged effects were not approved: " + strings.Join(names, ", ") + "; the human override is what lets /apply run them"
}

// effectContent is the text of bounded content: inline, or read through the
// content ref once it is in the cache. ok is false while it is not shown.
func effectContent(bc *wire.BoundedContent, cc *ContentCache) (text, note string, ok bool) {
	if bc == nil {
		return "", "", false
	}
	if bc.Ref == "" {
		return bc.Text, "", true
	}
	if cc == nil {
		return "", "(loading…)", false
	}
	it := cc.Get(bc.Ref)
	switch {
	case !it.Ready:
		return "", "(loading…)", false
	case it.Err != nil:
		return "", "(unavailable: " + it.Err.Error() + ")", false
	}
	return it.Data, "", true
}

// effectRefs are the content refs the effect set's arguments and results are
// read from.
func effectRefs(ti TurnInfo) []string {
	var refs []string
	for _, e := range ti.Effects {
		for _, bc := range []*wire.BoundedContent{e.Arguments, e.Result} {
			if bc != nil && bc.Ref != "" {
				refs = append(refs, bc.Ref)
			}
		}
	}
	return refs
}

// serverWhere is where a server is: its URL, or its command with arguments.
// The participants reply names it; without it the server is only its name.
func serverWhere(s State, name string) string {
	if s.Status == nil {
		return "(not in the participants reply)"
	}
	for _, m := range s.Status.MCPServers {
		if m.Name != name {
			continue
		}
		switch {
		case m.URL != "":
			return m.URL
		case m.Command != "":
			return strings.Join(append([]string{m.Command}, m.Args...), " ")
		}
		return "(no URL or command)"
	}
	return "(not in the participants reply)"
}

// effectBlockLines are the lines under an effect's heading: server and where
// it is, tool, arguments in full, and, when asked for, state and result. Every
// byte that came from a server or a model goes through safe text.
func effectBlockLines(s State, e wire.EffectResult, in changesInput, withOutcome bool) []string {
	const indent = "  "
	text := func(raw string) []string {
		if in.width <= 0 {
			// One line for each of the content's own lines; the caller wraps them.
			var lines []string
			for _, l := range strings.Split(strings.TrimSuffix(ToSafeText([]byte(raw)), "\n"), "\n") {
				lines = append(lines, indent+indent+l)
			}
			return lines
		}
		lines := SafeTextWithPrefix(raw, in.width-len(indent))
		for i := range lines {
			lines[i] = indent + lines[i]
		}
		return lines
	}
	lines := []string{
		indent + safeLine("server: "+e.Server+" · "+serverWhere(s, e.Server)),
		indent + safeLine("tool: "+e.Tool),
		indent + "arguments:",
	}
	if args, note, ok := effectContent(e.Arguments, in.content); ok {
		lines = append(lines, text(args)...)
	} else if note != "" {
		lines = append(lines, indent+indent+note)
	} else {
		lines = append(lines, indent+indent+"(not carried)")
	}
	if !withOutcome {
		return lines
	}
	lines = append(lines, indent+"state: "+safeLine(e.State))
	if e.Rule != "" {
		lines = append(lines, indent+safeLine("rule that failed: "+e.Rule))
	}
	if e.Acknowledged != "" {
		lines = append(lines, indent+safeLine("acknowledged as "+e.Acknowledged))
	}
	switch e.State {
	case "failed":
		lines = append(lines, indent+"a reported failure does not show that nothing happened")
	case "uncertain":
		lines = append(lines, indent+"it is not known whether the call ran; reconcile it by hand")
	}
	if e.Result != nil {
		lines = append(lines, indent+"result:")
		if res, note, ok := effectContent(e.Result, in.content); ok {
			lines = append(lines, text(res)...)
		} else {
			lines = append(lines, indent+indent+note)
		}
	}
	return lines
}

// effectsSectionPart is one part of the effect set as the changes tab shows
// it, named so that the view can tell its rows from those of the other parts.
type effectsSectionPart struct {
	name  string
	lines []string
}

// effectsSectionParts is the effect set as the changes tab shows it: the
// set's state, then each effect with its server, URL or command, arguments,
// state and result. The set's state is one part; each effect is two, its
// lines down to its arguments and its lines from its state on, so that a row
// that reads the same in two effects, or arguments that load, do not make one
// effect's rows taken for another's.
func effectsSectionParts(s State, ti TurnInfo, in changesInput) []effectsSectionPart {
	if len(ti.Effects) == 0 {
		return nil
	}
	head := []string{"", safeLine("effects: " + ti.EffectsState)}
	if note := effectsNotApprovedLine(ti); note != "" && ti.State == "overridden" {
		head = append(head, safeLine(note))
	}
	parts := []effectsSectionPart{{name: "effects", lines: head}}
	for i, e := range ti.Effects {
		name := fmt.Sprintf("effect %d %s", i, e.EffectID)
		args := effectBlockLines(s, e, in, false)
		block := effectBlockLines(s, e, in, true)
		parts = append(parts,
			effectsSectionPart{name: name, lines: append([]string{"", safeLine(effectLabel(i) + " " + e.Server + "." + e.Tool + ": " + e.State)}, args...)},
			effectsSectionPart{name: name + " outcome", lines: block[len(args):]})
	}
	return parts
}

// effectsFormLines are the effects the apply form shows before the choice is
// made: each one's server with its URL or command, the tool and the arguments
// in full. A stopped set also shows the effect it stopped on, with its state.
func effectsFormLines(s State, ti TurnInfo, in changesInput) []string {
	if len(ti.Effects) == 0 {
		return nil
	}
	lines := []string{"", safeLine(fmt.Sprintf("effects: %d, set %s", len(ti.Effects), ti.EffectsState))}
	if note := effectsNotApprovedLine(ti); note != "" && ti.State == "overridden" {
		lines = append(lines, safeLine(note))
	}
	if i, e, ok := stoppingEffect(ti); ok {
		lines = append(lines, safeLine("stopped at "+effectLabel(i)+" "+e.Server+"."+e.Tool+": "+e.State))
		lines = append(lines, effectBlockLines(s, e, in, true)...)
	}
	for i, e := range ti.Effects {
		lines = append(lines, "", safeLine(effectLabel(i)+" "+e.Server+"."+e.Tool+": "+e.State))
		lines = append(lines, effectBlockLines(s, e, in, false)...)
		if w := effectWhereLine(s, ti, e, in.where); w != "" {
			lines = append(lines, "  "+safeLine(w))
		}
	}
	return lines
}

// effectWhere is how far the apply question may say where an effect of a
// local server goes: the rule rides the turn's record and is of the roster of
// the engine that answered it, and the destination is of the participants reply.
type effectWhere int

const (
	// whereNotShown: no connection, or one whose hello lacks the feature
	// conversation_sandbox; the question is drawn as before v26.
	whereNotShown effectWhere = iota
	// whereRefreshing: the turn's record has not been read on the present
	// connection, so neither the rule nor the destination is said yet.
	whereRefreshing
	// whereShown: the record was read on the present connection.
	whereShown
)

// effectWhereOf is how far the apply question for the turn may say where its
// effects go: shown once the turn's record has been read on the present
// connection of an engine with the feature conversation_sandbox (v26 delta,
// section 7, "Discovery").
func (a *App) effectWhereOf(turn string) effectWhere {
	if !a.sandboxFeature() || a.state.Status == nil {
		return whereNotShown
	}
	if rs := a.recSync[turn]; rs.status != readOK || rs.began < a.readFloor {
		return whereRefreshing
	}
	return whereShown
}

// whereStale reports whether the apply question of the turn says only that
// where a call goes is being refreshed: it has a pending effect of a local
// server and its record was not read on the present connection, as when the
// turn left the scope before a reconnect, which reads only the scope's turns.
func (a *App) whereStale(turn string) bool {
	if a.effectWhereOf(turn) != whereRefreshing {
		return false
	}
	ti := a.state.Turns[turn]
	for _, e := range ti.Effects {
		if effectWhereLine(a.state, ti, e, whereRefreshing) != "" {
			return true
		}
	}
	return false
}

// touchWhere begins a read of the turn's record on the present connection,
// unless one begun on it is already out.
func (a *App) touchWhere(turn string) tea.Cmd {
	if a.readOut(turn) {
		return nil
	}
	return a.beginRead(turn)
}

// effectWhereLine is what the apply question says of an effect of a local
// server: that the call will not be made, with the rule, or where it goes if
// it is made and whether that process is confined. It never says the call will
// be made: the file phase, an earlier effect and v9's checks of identity, pin,
// listing and gate can each stop the set first. It is empty for an effect that
// is not pending, for a server that is not a local one, and where the present
// connection cannot say it.
func effectWhereLine(s State, ti TurnInfo, e wire.EffectResult, where effectWhere) string {
	if where == whereNotShown || s.Status == nil || (e.State != "" && e.State != "pending") {
		return ""
	}
	var m *wire.MCPServerStatus
	for i := range s.Status.MCPServers {
		if s.Status.MCPServers[i].Name == e.Server {
			m = &s.Status.MCPServers[i]
		}
	}
	if m == nil || m.Instance == "" {
		return "" // a remote server, or one the reply does not describe, as it was
	}
	if where == whereRefreshing {
		return "where the call goes: " + stateRefreshing
	}
	// The rule is the engine's, by the table of its own check at apply; the
	// turn reply carries it with the effect.
	if e.CheckRule != "" {
		return "the call will not be made: " + safeLine(e.CheckRule)
	}
	rosterNone := m.UnconfinedLine != ""
	switch {
	case m.Instance == "turn" && ti.Sandbox == "none":
		return "if the call is made, it goes to a process started for this apply, unconfined (the turn is recorded none)"
	case m.Instance == "turn":
		return "if the call is made, it goes to a process started for this apply, confined (the turn is recorded required)"
	case rosterNone:
		return "if the call is made, it goes to the shared run instance, unconfined (the roster has sandbox = \"none\")"
	}
	return "if the call is made, it goes to the shared run instance, confined (the roster has sandbox = \"required\")"
}

// effectsResultText is the effect set's state and each effect's state after an
// apply, for the line the TUI says once the engine answers.
func effectsResultText(state string, effects []wire.EffectResult) string {
	if state == "" {
		return ""
	}
	parts := make([]string, len(effects))
	for i, e := range effects {
		parts[i] = effectLabel(i) + " " + e.State
	}
	text := "effects " + state
	if len(parts) > 0 {
		text += " (" + strings.Join(parts, "; ") + ")"
	}
	return text
}
