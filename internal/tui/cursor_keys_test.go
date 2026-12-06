package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// cursorColumn is the cursor's column in the single-line input.
func cursorColumn(a *App) int {
	li := a.input.LineInfo()
	return li.StartColumn + li.ColumnOffset
}

func TestLeftAndRightMoveTheInputCursorOneCharacter(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "hello")
	press(a, tea.KeyMsg{Type: tea.KeyLeft})
	if got := cursorColumn(a); got != 4 {
		t.Fatalf("after Left the cursor is at %d, want 4", got)
	}
	press(a, tea.KeyMsg{Type: tea.KeyRight})
	if got := cursorColumn(a); got != 5 {
		t.Fatalf("after Right the cursor is at %d, want 5", got)
	}
}

func TestLineAndCharacterMovementKeysMoveTheInputCursor(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "hello")
	steps := []struct {
		name string
		key  tea.KeyMsg
		want int
	}{
		{"ctrl+a", ctrl(tea.KeyCtrlA), 0},
		{"ctrl+f", ctrl(tea.KeyCtrlF), 1},
		{"ctrl+b", ctrl(tea.KeyCtrlB), 0},
		{"ctrl+e", ctrl(tea.KeyCtrlE), 5},
		{"ctrl+b again", ctrl(tea.KeyCtrlB), 4},
	}
	for _, s := range steps {
		press(a, s.key)
		if got := cursorColumn(a); got != s.want {
			t.Fatalf("after %s the cursor is at %d, want %d", s.name, got, s.want)
		}
	}
}
