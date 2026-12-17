package tui

import (
	"fmt"
	"strings"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// AutoChoice is what this process has said about selection (v11 delta, section
// 3): nothing, on or off. Until it says something, the roster's `default`
// decides.
type AutoChoice int

const (
	autoUnset AutoChoice = iota
	autoOn
	autoOff
)

// selectorOf is the roster's selector, or nil when it has none.
func selectorOf(s State) *wire.SelectorStatus {
	if s.Status == nil || s.Status.Selector == nil || !s.Status.Selector.Present {
		return nil
	}
	return s.Status.Selector
}

// autoSelecting says whether the next submit asks the selector to choose: the
// roster has one and this process asked for selection, or has not decided and
// the roster's default is on.
func autoSelecting(s State) bool {
	sel := selectorOf(s)
	if sel == nil {
		return false
	}
	switch s.Auto {
	case autoOn:
		return true
	case autoOff:
		return false
	}
	return sel.Default
}

// autoItem is the status line's `auto` item: `auto` while selection is on, and
// `auto (fallback only: <detail>)` when the selector is not usable.
func autoItem(s State) string {
	sel := selectorOf(s)
	if sel == nil || !autoSelecting(s) {
		return ""
	}
	if sel.Usable {
		return "auto"
	}
	if sel.Detail == "" {
		return "auto (fallback only)"
	}
	return safeLine("auto (fallback only: " + sel.Detail + ")")
}

const noSelectorRefusal = "the roster has no selector"

// cmdAuto is /auto on|off: selection for this process, from the next submit.
func cmdAuto(a *App, args []string) tea.Cmd {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		a.refusal = "usage: /auto on|off"
		return nil
	}
	if a.state.Status == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	if args[0] == "off" {
		a.state.Auto = autoOff
		a.refusal = "auto off"
		return nil
	}
	sel := selectorOf(a.state)
	if sel == nil {
		a.refusal = "auto: " + noSelectorRefusal + "; selection stays off"
		return nil
	}
	a.state.Auto = autoOn
	if !sel.Usable {
		a.say(safeLine("auto on; the selector is not usable" + detailSuffix(sel.Detail) + ", so the fallback preset is used"))
		return nil
	}
	a.refusal = "auto on"
	return nil
}

func detailSuffix(detail string) string {
	if detail == "" {
		return ""
	}
	return " (" + detail + ")"
}

// modeLine is the content line under the prompt of a selected turn (v11 delta,
// section 6): the preset and how it was chosen, with the number of candidates
// that were not available. The reason is model text and is drawn as safe text.
// reason is the selector's reason as read from its content reference.
func modeLine(sel *wire.ModeSelection, reason string, width int) []string {
	var how string
	switch sel.By {
	case "selector":
		how = "chosen by selector: " + reason
	case "only_candidate":
		how = "only candidate"
	default:
		how = "fallback: " + sel.Cause
	}
	line := "mode: " + sel.Preset + " · " + how
	if n := len(sel.Excluded); n > 0 {
		line += fmt.Sprintf(" · %d not available", n)
	}
	return SafeTextWithPrefix(line, width)
}

// selectionLines is what /why says of how a selected turn's preset was chosen:
// the offered candidates, and each excluded one with its refusal.
func selectionLines(sel *wire.ModeSelection) []string {
	if sel == nil {
		return nil
	}
	how := sel.By
	if sel.Cause != "" {
		how += ": " + sel.Cause
	}
	lines := []string{
		fmt.Sprintf("selection: %s (%s); fallback %s", sel.Preset, how, sel.Fallback),
		"offered: " + strings.Join(sel.Offered, ", "),
	}
	if len(sel.Excluded) == 0 {
		return append(lines, "not available: none")
	}
	lines = append(lines, "not available:")
	for _, x := range sel.Excluded {
		lines = append(lines, "  "+x.Preset+": "+x.Refusal)
	}
	return lines
}

// selectorLines is the participants tab's account of the selector: where it
// is, its state, and that it receives the inputs of selected turns.
func selectorLines(s State) []string {
	sel := selectorOf(s)
	if sel == nil {
		return nil
	}
	state := sel.State
	if sel.Health != nil {
		state += " (" + sel.Health.Row + ": " + sel.Health.Cause + ")"
	}
	lines := []string{fmt.Sprintf("selector: %s/%s: %s", plain(sel.Endpoint), plain(sel.Model), plain(state))}
	if !sel.Usable {
		lines = append(lines, "  not usable: fallback only"+plain(detailSuffix(sel.Detail)))
	}
	if sel.ReceivesSelectedInputs {
		lines = append(lines, "  receives the input of every selected turn at "+plain(sel.Endpoint))
	}
	return lines
}

// safeLines draws each line as safe text.
func safeLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = safeLine(l)
	}
	return out
}

// selectsMode says whether a submit asks the selector to choose its preset
// (v11 delta, section 3): selection is on, the user named no preset with
// /mode, no quick profile governs, and nothing is attached. When only the
// attachments prevent it, the submit goes as it would today and says so.
func (a *App) selectsMode(quick *string, attachments []string) bool {
	if !autoSelecting(a.state) || a.state.NextPreset != "" || quick != nil {
		return false
	}
	if len(attachments) > 0 {
		a.say(safeLine("attachments: mode not selected, using " + a.state.Status.DefaultPreset))
		return false
	}
	return true
}

// WithAuto starts the TUI with selection on (--auto). A roster with no
// selector refuses it once the engine has said so.
func WithAuto() Option {
	return func(a *App) { a.state.Auto, a.autoFlag = autoOn, true }
}

// selectionReasonRef is the content reference of the selector's reason, when
// the turn was chosen by the selector.
func selectionReasonRef(sel *wire.ModeSelection) string {
	if sel == nil || sel.By != "selector" || sel.ReasonSHA256 == "" {
		return ""
	}
	return wire.ContentRef(sel.ReasonSHA256)
}
