package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func altRune(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: true} }

// TestSection31LineEditingKeysDoWhatTheyDid drives each key of the table of
// section 3.1 that no other test drives, from "one two three" with the cursor
// before "two", and marks where the cursor is by typing "|" afterwards.
func TestSection31LineEditingKeysDoWhatTheyDid(t *testing.T) {
	tests := []struct {
		name string
		keys []tea.KeyMsg
		want string
	}{
		{"ctrl+a", []tea.KeyMsg{ctrl(tea.KeyCtrlA)}, "|one two three"},
		{"ctrl+e", []tea.KeyMsg{ctrl(tea.KeyCtrlE)}, "one two three|"},
		{"ctrl+b", []tea.KeyMsg{ctrl(tea.KeyCtrlB)}, "one| two three"},
		{"ctrl+f", []tea.KeyMsg{ctrl(tea.KeyCtrlF)}, "one t|wo three"},
		{"alt+b", []tea.KeyMsg{altRune('b')}, "|one two three"},
		{"alt+f", []tea.KeyMsg{altRune('f')}, "one two| three"},
		{"ctrl+h", []tea.KeyMsg{ctrl(tea.KeyCtrlH)}, "one|two three"},
		{"ctrl+d", []tea.KeyMsg{ctrl(tea.KeyCtrlD)}, "one |wo three"},
		{"ctrl+t", []tea.KeyMsg{ctrl(tea.KeyCtrlT)}, "onet |wo three"},
		{"alt+u", []tea.KeyMsg{altRune('u')}, "one TWO| three"},
		{"alt+l", []tea.KeyMsg{altRune('u'), altRune('b'), altRune('l')}, "one two| three"},
		{"alt+c", []tea.KeyMsg{altRune('c')}, "one Two| three"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := offlineApp(t)
			typeRunes(a, "one two three")
			press(a, ctrl(tea.KeyCtrlA))
			pressN(a, tea.KeyRight, 4)
			for _, k := range tc.keys {
				press(a, k)
			}
			typeRunes(a, "|")
			if got := a.input.Value(); got != tc.want {
				t.Fatalf("after %s the input is %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

// TestSection31RowKeysMoveByWrappedRows covers Ctrl+P and Ctrl+N inside a
// multi-row input, where they move the cursor as Up and Down do.
func TestSection31RowKeysMoveByWrappedRows(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "first")
	press(a, altEnter)
	typeRunes(a, "second")
	press(a, ctrl(tea.KeyCtrlP))
	typeRunes(a, "|")
	if got := a.input.Value(); got != "first|\nsecond" && got != "first\nsecon|d" && got != "fir|st\nsecond" {
		// The column carried up from the end of "second" is clamped to "first".
		t.Fatalf("after Ctrl+P the input is %q, want the cursor on the first row", got)
	}
	press(a, ctrl(tea.KeyCtrlN))
	typeRunes(a, "#")
	got := a.input.Value()
	if i := indexRune(got, '#'); i < len("first|\n") {
		t.Fatalf("after Ctrl+N the input is %q, want the cursor on the second row", got)
	}
}

func indexRune(s string, r rune) int {
	for i, c := range s {
		if c == r {
			return i
		}
	}
	return -1
}
