package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// ruleColour is the style table's `rule` role: horizontal rules.
var ruleColour = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#b4bac4", Dark: "#4a5160"})

// ruleRow is a rule row of the TUI's own (v6 addendum 6): `─` from column 0 across width
// cells, `-` under TERM=dumb, in the rule colour unless the frame is drawn plain.
func ruleRow(width int, plain, dumb bool) string {
	if width <= 0 {
		return ""
	}
	if dumb {
		return strings.Repeat("-", width)
	}
	l := strings.Repeat("─", width)
	if plain {
		return l
	}
	return ruleColour.Render(l)
}
