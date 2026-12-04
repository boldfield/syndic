package tui

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// chrome is the background of the header and the foot (style table row
// `chrome`).
var chrome = lipgloss.AdaptiveColor{Light: "#e9ecf1", Dark: "#1c212b"}

// colorProfile reports the Lip Gloss renderer's colour profile, read after the
// overrides that turn colour off. Tests replace it to supply a profile.
var colorProfile = lipgloss.ColorProfile

// bandOn reports whether the chrome band applies: the frame is not drawn plain
// and the renderer's profile is 256 colours or true colour.
func (a *App) bandOn() bool {
	if a.plainMode() {
		return false
	}
	p := colorProfile()
	return p == termenv.ANSI256 || p == termenv.TrueColor
}
