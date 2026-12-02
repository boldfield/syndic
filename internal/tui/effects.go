package tui

import (
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/wire"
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

// stagedName is the server.tool a call named by its provider-name suffix, and
// whether that call stages an effect. The provider name keeps only a safe,
// bounded form of the tool, so it is matched against the participants reply:
// the call stages only when it names an effect tool and no read tool. A read
// call, or one the reply cannot place, is not a staging. When several effect
// tools share the suffix the tool part alone is shown.
func stagedName(s State, suffix string) (string, bool) {
	if s.Status == nil {
		return "", false
	}
	var found []string
	for _, m := range s.Status.MCPServers {
		for tool, class := range m.Classes {
			if safeProviderTool(tool) != suffix {
				continue
			}
			if class != "effect" {
				return "", false
			}
			found = append(found, m.Name+"."+tool)
		}
	}
	switch len(found) {
	case 0:
		return "", false
	case 1:
		return found[0], true
	}
	return suffix, true
}

// stagingCalls are the turn's calls that staged an effect while it runs: the
// author's calls to an effect tool that the engine answered as staged. The
// engine creates the effect set only when the turn ends, so until then the
// calls are what shows staging. Each is labelled e1, e2, ... in the order
// staged; one the author later removed with unstage_effect is left out.
func stagingCalls(s State, turnID string) map[string]string {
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
		suffix, ok := providerToolSuffix(c.Name)
		if !ok || c.Class == "mcp" || c.Status != journal.ToolCallExecuted || roleOf(s, c) != "author" {
			continue
		}
		name, staging := stagedName(s, suffix)
		if !staging {
			continue
		}
		n++
		label := fmt.Sprintf("e%d", n)
		if removed[label] {
			continue
		}
		out[c.ID] = safeLine("staged " + label + " " + name)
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
			return []string{indent + indent + safeLine(raw)}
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

// effectsSectionLines is the effect set as the changes tab shows it: the
// set's state, then each effect with its server, URL or command, arguments,
// state and result.
func effectsSectionLines(s State, ti TurnInfo, in changesInput) []string {
	if len(ti.Effects) == 0 {
		return nil
	}
	lines := []string{"", safeLine("effects: " + ti.EffectsState)}
	if note := effectsNotApprovedLine(ti); note != "" && ti.State == "overridden" {
		lines = append(lines, safeLine(note))
	}
	for i, e := range ti.Effects {
		lines = append(lines, "", safeLine(effectLabel(i)+" "+e.Server+"."+e.Tool+": "+e.State))
		lines = append(lines, effectBlockLines(s, e, in, true)...)
	}
	return lines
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
	}
	return lines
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
