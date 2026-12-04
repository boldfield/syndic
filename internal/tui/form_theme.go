package tui

import (
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
)

// The style table's foreground roles the forms use, as light and dark pairs
// (testdata/v6/style.md).
var (
	colourText   = lipgloss.AdaptiveColor{Light: "#1f2328", Dark: "#d4d7dd"}
	colourDim    = lipgloss.AdaptiveColor{Light: "#59636e", Dark: "#8b93a1"}
	colourAccent = lipgloss.AdaptiveColor{Light: "#0550ae", Dark: "#7aa2f7"}
	colourBlock  = lipgloss.AdaptiveColor{Light: "#a40e26", Dark: "#f07178"}
	colourRule   = lipgloss.AdaptiveColor{Light: "#b4bac4", Dark: "#4a5160"}
)

// formTheme is the Huh theme of the apply form and the reason form, built from
// the style table's colours. It sets no background, so the chrome band shows
// through, and focused and blurred fields look alike.
func formTheme() *huh.Theme {
	t := huh.ThemeBase()

	f := &t.Focused
	f.Base = f.Base.BorderForeground(colourRule)
	f.Card = f.Base
	f.Title = f.Title.Foreground(colourText).Bold(true)
	f.NoteTitle = f.NoteTitle.Foreground(colourText).Bold(true)
	f.Description = f.Description.Foreground(colourDim)
	f.ErrorIndicator = f.ErrorIndicator.Foreground(colourBlock)
	f.ErrorMessage = f.ErrorMessage.Foreground(colourBlock)
	f.SelectSelector = f.SelectSelector.Foreground(colourAccent)
	f.NextIndicator = f.NextIndicator.Foreground(colourAccent)
	f.PrevIndicator = f.PrevIndicator.Foreground(colourAccent)
	f.Directory = f.Directory.Foreground(colourText)
	f.File = f.File.Foreground(colourText)
	f.Option = f.Option.Foreground(colourText)
	f.MultiSelectSelector = f.MultiSelectSelector.Foreground(colourAccent)
	f.SelectedOption = f.SelectedOption.Foreground(colourAccent)
	f.SelectedPrefix = f.SelectedPrefix.Foreground(colourAccent)
	f.UnselectedOption = f.UnselectedOption.Foreground(colourText)
	f.UnselectedPrefix = f.UnselectedPrefix.Foreground(colourText)
	f.FocusedButton = lipgloss.NewStyle().Foreground(colourText)
	f.BlurredButton = lipgloss.NewStyle().Foreground(colourText)
	f.Next = f.FocusedButton
	f.TextInput.Text = f.TextInput.Text.Foreground(colourText)
	f.TextInput.Placeholder = f.TextInput.Placeholder.Foreground(colourDim)
	f.TextInput.Prompt = f.TextInput.Prompt.Foreground(colourAccent)

	t.Blurred = t.Focused
	t.Blurred.Base = t.Focused.Base.BorderStyle(lipgloss.HiddenBorder())
	t.Blurred.Card = t.Blurred.Base
	t.Blurred.NextIndicator = lipgloss.NewStyle()
	t.Blurred.PrevIndicator = lipgloss.NewStyle()

	t.Group.Title = t.Focused.Title
	t.Group.Description = t.Focused.Description

	t.Help.Ellipsis = t.Help.Ellipsis.Foreground(colourDim)
	t.Help.ShortKey = t.Help.ShortKey.Foreground(colourDim)
	t.Help.ShortDesc = t.Help.ShortDesc.Foreground(colourDim)
	t.Help.ShortSeparator = t.Help.ShortSeparator.Foreground(colourDim)
	t.Help.FullKey = t.Help.FullKey.Foreground(colourDim)
	t.Help.FullDesc = t.Help.FullDesc.Foreground(colourDim)
	t.Help.FullSeparator = t.Help.FullSeparator.Foreground(colourDim)
	return t
}
