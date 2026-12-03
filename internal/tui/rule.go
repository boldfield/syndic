package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// ruleColour is the rule colour of testdata/v6/style.md.
var ruleColour = lipgloss.AdaptiveColor{Light: "#b4bac4", Dark: "#4a5160"}

var ruleStyle = lipgloss.NewStyle().Foreground(ruleColour)

// ruleRow is a row of width cells drawn from column 0: ─ in the rule colour, or
// with no style at all when plain, or - when the terminal is dumb.
func ruleRow(width int, plain, dumb bool) string {
	if width <= 0 {
		return ""
	}
	if dumb {
		return strings.Repeat("-", width)
	}
	row := strings.Repeat("─", width)
	if plain {
		return row
	}
	return ruleStyle.Render(row)
}
