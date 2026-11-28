package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
)

type applyForm struct {
	turnID   string
	selected int // 0=Apply, 1=Discard, 2=Not now
	apply    func(*App) tea.Cmd
	discard  func(*App) tea.Cmd
}

// newApplyForm creates a form for the user to choose Apply, Discard, or Not now.
func newApplyForm(turnID string, applyFn, discardFn func(*App) tea.Cmd) *applyForm {
	return &applyForm{
		turnID:   turnID,
		selected: 0,
		apply:    applyFn,
		discard:  discardFn,
	}
}

// lines returns the form's display lines.
func (f *applyForm) lines() []string {
	lines := []string{
		"Apply change set? Choose:",
		"",
	}
	for i, opt := range []string{"Apply", "Discard", "Not now (Esc)"} {
		prefix := " "
		if i == f.selected {
			prefix = "»"
		}
		lines = append(lines, fmt.Sprintf("%s %s", prefix, opt))
	}
	lines = append(lines,
		"",
		"Use ↑ ↓ or y/d/n to select, Enter to confirm",
	)
	return lines
}

// handleKey processes a key press. Returns the command to run, or nil if the form stays open.
func (f *applyForm) handleKey(a *App, key tea.KeyMsg) tea.Cmd {
	switch key.String() {
	case "up", "k":
		f.selected = (f.selected - 1 + 3) % 3
		return nil
	case "down", "j":
		f.selected = (f.selected + 1) % 3
		return nil
	case "y", "a":
		f.selected = 0
	case "d":
		f.selected = 1
	case "n":
		f.selected = 2
	case "enter":
		// Use selected choice
	default:
		return nil
	}

	switch f.selected {
	case 0: // Apply
		return f.apply(a)
	case 1: // Discard
		return f.discard(a)
	case 2: // Not now
		a.applyForm = nil
		a.refusal = ""
		return nil
	}
	return nil
}
