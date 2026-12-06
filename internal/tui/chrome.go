package tui

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// chrome is the background of the header and the foot (style table row
// `chrome`).
var chrome = lipgloss.AdaptiveColor{Light: "#e9ecf1", Dark: "#1c212b"}

// drawer is the background of the reviews drawer (style table row `drawer`).
var drawer = lipgloss.AdaptiveColor{Light: "#dfe4ec", Dark: "#232a37"}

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

// chromeBackground is the escape sequence that sets the chrome background in
// the current colour profile and for the current light or dark terminal. It is
// empty when the profile draws no colour.
func chromeBackground() string {
	return backgroundSequence(chrome)
}

// backgroundSequence is the escape sequence that sets color as the background
// in the current colour profile.
func backgroundSequence(color lipgloss.AdaptiveColor) string {
	const probe = "x"
	out := lipgloss.NewStyle().Background(color).Render(probe)
	prefix, _, _ := strings.Cut(out, probe)
	return prefix
}

// bandState is what the escape sequences of a row have set so far that
// decides whether the chrome background may show.
type bandState struct {
	otherBackground bool
	reverse         bool
}

// takesChrome reports whether a cell drawn now belongs on the chrome
// background: no background of its own and no reverse video.
func (s bandState) takesChrome() bool {
	return !s.otherBackground && !s.reverse
}

// applySGR updates the state with the parameters of one SGR sequence. It
// reports whether the sequence reset or cleared the background or reverse
// video, so the chrome background has to be set again, and whether it set a
// background of its own.
func (s *bandState) applySGR(params string) (clears, setsBackground bool) {
	fields := strings.Split(params, ";")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if strings.Contains(f, ":") {
			// A colon form carries its sub-parameters in one field.
			if strings.HasPrefix(f, "48:") {
				s.otherBackground = true
				setsBackground = true
			}
			continue
		}
		n, err := strconv.Atoi(f)
		if f != "" && err != nil {
			continue
		}
		switch {
		case f == "" || n == 0:
			*s = bandState{}
			clears = true
		case n == 7:
			s.reverse = true
		case n == 27:
			s.reverse = false
			clears = true
		case n == 49:
			s.otherBackground = false
			clears = true
		case n >= 40 && n <= 47, n >= 100 && n <= 107:
			s.otherBackground = true
			setsBackground = true
		case n == 48, n == 38, n == 58:
			if n == 48 {
				s.otherBackground = true
				setsBackground = true
			}
			if i+1 < len(fields) {
				switch fields[i+1] {
				case "5":
					i += 2
				case "2":
					i += 4
				}
			}
		}
	}
	return clears, setsBackground
}

// paintBand returns row drawn on the chrome background from column 0 to
// width cells. A cell whose style sets a background, or reverse video, keeps
// it. A row shorter than width is padded with spaces on chrome; a longer one
// is not cut. The background ends with the row.
func paintBand(row string, width int) string {
	return paintRow(row, width, chrome)
}

// paintDrawerRow is paintBand's counterpart for a row of the reviews drawer:
// the same rule, on the drawer background.
func paintDrawerRow(row string, width int) string {
	return paintRow(row, width, drawer)
}

// paintRow returns row drawn on the base background from column 0 to width
// cells, by the rules paintBand states.
func paintRow(row string, width int, base lipgloss.AdaptiveColor) string {
	bg := backgroundSequence(base)
	var out strings.Builder
	out.WriteString(bg)
	var state bandState
	for i := 0; i < len(row); {
		if row[i] != 0x1b || i+1 >= len(row) || row[i+1] != '[' {
			out.WriteByte(row[i])
			i++
			continue
		}
		end := i + 2
		for end < len(row) && row[end] >= 0x30 && row[end] <= 0x3f {
			end++
		}
		for end < len(row) && row[end] >= 0x20 && row[end] <= 0x2f {
			end++
		}
		if end >= len(row) || row[end] < 0x40 || row[end] > 0x7e {
			out.WriteString(row[i:end])
			i = end
			continue
		}
		seq := row[i : end+1]
		params := row[i+2 : end]
		i = end + 1
		out.WriteString(seq)
		if seq[len(seq)-1] != 'm' || strings.Trim(params, "0123456789;:") != "" {
			continue
		}
		was := state.takesChrome()
		clears, setsBackground := state.applySGR(params)
		switch {
		case state.takesChrome() && (clears || !was):
			out.WriteString(bg)
		case was && !state.takesChrome() && !setsBackground:
			// Reverse video would swap chrome into the text colour.
			out.WriteString("\x1b[49m")
		}
	}
	if pad := width - ansi.StringWidth(row); pad > 0 {
		if !state.takesChrome() {
			out.WriteString("\x1b[0m" + bg)
		}
		out.WriteString(strings.Repeat(" ", pad))
	}
	out.WriteString("\x1b[0m")
	return out.String()
}
