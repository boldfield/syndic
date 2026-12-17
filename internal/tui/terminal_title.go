package tui

import (
	"io"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The terminal's title (v6 addendum 10, section 2). What is written here goes
// to the terminal outside the screen's content, and changes no row or cell.

const (
	titleBudget      = 80 // cells; fixed, whatever the screen's width
	saveTitleRequest = "\x1b[22;0t"
	restoreTitleReq  = "\x1b[23;0t"
	titleProgramName = "syndic"
)

// TerminalReports says what this terminal takes from the program, decided
// once at start (addendum 10, section 1).
type TerminalReports struct {
	Title  bool // a terminal that takes a title
	Status bool // a terminal that takes a status
}

// DetectTerminalReports decides from an environment and a terminal test the
// caller supplies; nothing is read from the process.
func DetectTerminalReports(getenv func(string) string, stdoutIsTTY bool) TerminalReports {
	term := getenv("TERM")
	if !stdoutIsTTY || term == "" || term == "dumb" {
		return TerminalReports{}
	}
	return TerminalReports{
		Title:  true,
		Status: getenv("TERM_PROGRAM") == "iTerm.app" || getenv("LC_TERMINAL") == "iTerm2",
	}
}

// terminalTitleText is the title's text: the shown conversation's name, else
// "syndic " and its short id, else "syndic". Both pass through safeLine, and
// the result is cut to titleBudget cells by grapheme cluster.
func terminalTitleText(id string, name *string) string {
	text := titleProgramName
	switch {
	case id == "":
	case name != nil && *name != "":
		text = safeLine(*name)
	default:
		text = titleProgramName + " " + safeLine(shortID(id))
	}
	if ansi.StringWidth(text) > titleBudget {
		text = ansi.Truncate(text, titleBudget, "…")
	}
	return text
}

func titleSequence(text string) string { return "\x1b]0;" + text + "\a" }

// GuardedOutput is a terminal file whose writes are serialised, so that a
// sequence the program writes while Bubble Tea runs never lands inside one of
// the renderer's writes. It is given to the program as its output and used
// for those writes too. It keeps the Fd, so Bubble Tea still sees a terminal.
type GuardedOutput struct {
	mu sync.Mutex
	f  interface {
		io.ReadWriteCloser
		Fd() uintptr
	}
}

// NewGuardedOutput wraps a terminal file.
func NewGuardedOutput(f interface {
	io.ReadWriteCloser
	Fd() uintptr
}) *GuardedOutput {
	return &GuardedOutput{f: f}
}

func (g *GuardedOutput) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.f.Write(p)
}

func (g *GuardedOutput) Read(p []byte) (int, error) { return g.f.Read(p) }
func (g *GuardedOutput) Close() error               { return g.f.Close() }
func (g *GuardedOutput) Fd() uintptr                { return g.f.Fd() }

// terminalReporter writes the title, each sequence whole in one write.
type terminalReporter struct {
	out     io.Writer
	title   bool
	last    string
	written bool

	status        bool // the terminal takes a status
	statusLast    string
	statusWritten bool
	track         statusTracker
}

func (r *terminalReporter) write(s string) { _, _ = io.WriteString(r.out, s) }

// BeginTerminalReports writes the start-of-run sequences to out, which must
// be written before the program starts, and arranges for the title to follow
// the shown conversation while it runs. Nothing is written on a terminal that
// takes no title.
func (a *App) BeginTerminalReports(out io.Writer, r TerminalReports) {
	if !r.Title || out == nil {
		return
	}
	a.reporter = &terminalReporter{out: out, title: true, status: r.Status}
	a.reporter.write(saveTitleRequest)
	a.syncTitle()
	a.syncStatus()
}

// EndTerminalReports writes the exit sequences, after the screen is restored.
// The status is cleared, on a terminal that takes one, before the title is
// restored.
func EndTerminalReports(out io.Writer, r TerminalReports) {
	if !r.Title || out == nil {
		return
	}
	if r.Status {
		_, _ = io.WriteString(out, clearStatusSequence)
	}
	_, _ = io.WriteString(out, restoreTitleReq)
}

// syncTitle writes the title when its text differs from the last written.
func (a *App) syncTitle() {
	r := a.reporter
	if r == nil || !r.title {
		return
	}
	text := terminalTitleText(a.conversationID, a.convName)
	if r.written && text == r.last {
		return
	}
	r.last = text
	r.written = true
	r.write(titleSequence(text))
}

// RunWithTerminalReports runs the program on out: the start-of-run sequences
// before it starts, the exit sequences after Run has returned (the screen is
// restored by then, on a clean quit and on an error alike). out is the
// program's output and carries the title's writes too.
func RunWithTerminalReports(app *App, out *GuardedOutput, r TerminalReports, opts ...tea.ProgramOption) (tea.Model, error) {
	app.BeginTerminalReports(out, r)
	p := tea.NewProgram(app, append(opts, tea.WithOutput(out))...)
	m, err := p.Run()
	EndTerminalReports(out, r)
	return m, err
}
