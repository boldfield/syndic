package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// writeRecorder records each Write call.
type writeRecorder struct {
	mu     sync.Mutex
	writes []string
}

func (r *writeRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes = append(r.writes, string(p))
	return len(p), nil
}

func (r *writeRecorder) all() string { return strings.Join(r.writes, "") }

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

const (
	saveSeq    = "\x1b[22;0t"
	restoreSeq = "\x1b[23;0t"
)

func titleOSC(s string) string { return "\x1b]0;" + s + "\a" }

// titledApp starts the reports on a terminal that takes a title.
func titledApp(t *testing.T, id string, env map[string]string) (*App, *writeRecorder) {
	t.Helper()
	a := chatFollowApp(t)
	a.openConversation(id, nil)
	rec := &writeRecorder{}
	a.BeginTerminalReports(rec, DetectTerminalReports(envOf(env), true))
	return a, rec
}

var xterm = map[string]string{"TERM": "xterm-256color"}

func TestTitleStartWritesSaveThenTitleOnce(t *testing.T) {
	a, rec := titledApp(t, "", xterm)
	if got, want := rec.all(), saveSeq+titleOSC("syndic"); got != want {
		t.Fatalf("wrote %q, want %q", got, want)
	}
	if len(rec.writes) != 2 {
		t.Fatalf("each sequence is one write: %q", rec.writes)
	}
	a.Update(resizeMsg(100, 30)) // a redraw with nothing changed
	a.Update(tickMsg{})
	if len(rec.writes) != 2 {
		t.Fatalf("a redraw wrote %q", rec.writes[2:])
	}
}

func TestTitleOpeningNamedAndUnnamed(t *testing.T) {
	a, rec := titledApp(t, nameConvA, xterm)
	if want := saveSeq + titleOSC("syndic 01234567"); rec.all() != want {
		t.Fatalf("unnamed: %q", rec.all())
	}
	a.Update(nameReply(nameConvA, "plan", 1))
	if rec.writes[len(rec.writes)-1] != titleOSC("plan") {
		t.Fatalf("named: %q", rec.writes)
	}
	// The opening itself writes the title: no other message follows it.
	n := len(rec.writes)
	a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "fedcba9876543210"}})
	if len(rec.writes) != n+1 || rec.writes[n] != titleOSC("syndic fedcba98") {
		t.Fatalf("switched: %q", rec.writes[n:])
	}
	n = len(rec.writes)
	a.input.SetValue("/new")
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(rec.writes) != n+1 || rec.writes[n] != titleOSC("syndic") {
		t.Fatalf("new: %q", rec.writes[n:])
	}
}

func TestTitleFirstSubmitGivesTheId(t *testing.T) {
	a, rec := titledApp(t, "", xterm)
	a.Update(submitMsg{sub: submission{id: "s1", input: "hi"}, turnID: "t1", conversationID: nameConvA})
	if rec.writes[len(rec.writes)-1] != titleOSC("syndic 01234567") {
		t.Fatalf("wrote %q", rec.writes)
	}
}

func TestTitleNameReplies(t *testing.T) {
	a, rec := titledApp(t, nameConvA, xterm)
	a.Update(nameReply(nameConvA, "one", 5))
	n := len(rec.writes)
	a.Update(nameReply(nameConvA, "older", 3)) // lower seq
	a.Update(nameReply("other-conversation", "x", 9))
	if len(rec.writes) != n {
		t.Fatalf("wrote %q", rec.writes[n:])
	}
	a.Update(nameReply(nameConvA, "two", 6))
	if rec.writes[len(rec.writes)-1] != titleOSC("two") {
		t.Fatalf("wrote %q", rec.writes)
	}
	// A reply for the conversation shown before the switch writes nothing.
	a.Update(switchMsg{gen: a.gen, conv: wire.ConversationReply{ID: "fedcba9876543210"}})
	n = len(rec.writes)
	a.Update(nameReply(nameConvA, "three", 7))
	if len(rec.writes) != n {
		t.Fatalf("a stale reply wrote %q", rec.writes[n:])
	}
}

func TestTitleTextSafeAndCut(t *testing.T) {
	name := func(s string) string { return terminalTitleText(nameConvA, &s) }
	got := name("a\x1bb\ac\nd\u0085e\u009bf")
	for _, r := range got {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			t.Fatalf("control %U in %q", r, got)
		}
	}
	if got := name(strings.Repeat("x", 200)); got != strings.Repeat("x", 79)+"…" {
		t.Fatalf("200 cells: %q", got)
	}
	wide := "😀"
	if ansi.StringWidth(wide) != 2 {
		t.Fatal("fixture is not two cells")
	}
	if got := name(strings.Repeat("x", 78) + wide); got != strings.Repeat("x", 78)+wide {
		t.Fatalf("ends at 80: %q", got)
	}
	if got := name(strings.Repeat("x", 79) + wide); got != strings.Repeat("x", 79)+"…" {
		t.Fatalf("straddles 80 and 81: %q", got)
	}
	// The wide character at the cut, kept whole or dropped whole.
	if got := name(strings.Repeat("x", 77) + wide + "yy"); got != strings.Repeat("x", 77)+wide+"…" {
		t.Fatalf("cluster at the cut: %q", got)
	}
	if got := terminalTitleText("a\x1bb", nil); strings.ContainsRune(got, 0x1b) {
		t.Fatalf("short id: %q", got)
	}
}

func TestTitleCutIgnoresScreenWidth(t *testing.T) {
	long := strings.Repeat("y", 200)
	for _, w := range []int{40, 80, 200} {
		a, rec := titledApp(t, nameConvA, xterm)
		a.Update(resizeMsg(w, 30))
		a.Update(nameReply(nameConvA, long, 1))
		if got := rec.writes[len(rec.writes)-1]; got != titleOSC(strings.Repeat("y", 79)+"…") {
			t.Fatalf("width %d: %q", w, got)
		}
	}
}

func TestTitleNotWrittenOffATerminal(t *testing.T) {
	cases := map[string]struct {
		env map[string]string
		tty bool
	}{
		"dumb":   {map[string]string{"TERM": "dumb"}, true},
		"unset":  {map[string]string{}, true},
		"pipe":   {xterm, false},
		"pipeIT": {map[string]string{"TERM": "xterm", "TERM_PROGRAM": "iTerm.app"}, false},
	}
	for name, c := range cases {
		a := chatFollowApp(t)
		rec := &writeRecorder{}
		r := DetectTerminalReports(envOf(c.env), c.tty)
		a.BeginTerminalReports(rec, r)
		a.Update(nameReply(nameConvA, "x", 1))
		EndTerminalReports(rec, r)
		if len(rec.writes) != 0 {
			t.Fatalf("%s wrote %q", name, rec.writes)
		}
	}
}

func TestDetectTerminalReports(t *testing.T) {
	cases := []struct {
		env    map[string]string
		title  bool
		status bool
	}{
		{map[string]string{"TERM": "xterm", "TERM_PROGRAM": "Apple_Terminal"}, true, false},
		{map[string]string{"TERM": "xterm", "TERM_PROGRAM": "iTerm.app"}, true, true},
		{map[string]string{"TERM": "xterm", "LC_TERMINAL": "iTerm2"}, true, true},
		{map[string]string{"TERM": "xterm", "TERM_PROGRAM": "tmux"}, true, false},
	}
	for _, c := range cases {
		got := DetectTerminalReports(envOf(c.env), true)
		if got.Title != c.title || got.Status != c.status {
			t.Fatalf("%v: %+v", c.env, got)
		}
	}
}

func TestTitleExitWritesRestoreAlone(t *testing.T) {
	rec := &writeRecorder{}
	EndTerminalReports(rec, DetectTerminalReports(envOf(xterm), true))
	if rec.all() != restoreSeq || len(rec.writes) != 1 {
		t.Fatalf("wrote %q", rec.writes)
	}
}

// A frame's rows do not depend on whether the title is written.
func TestTitleLeavesFramesUnchanged(t *testing.T) {
	on, _ := titledApp(t, nameConvA, xterm)
	off := chatFollowApp(t)
	off.openConversation(nameConvA, nil)
	for _, a := range []*App{on, off} {
		a.Update(resizeMsg(100, 30))
		a.Update(nameReply(nameConvA, "plan", 1))
	}
	if on.View() != off.View() {
		t.Fatal("the frame differs")
	}
}

// guardedFile is a terminal file that notes when a write overlaps another.
type guardedFile struct {
	writeRecorder
	inWrite  bool
	overlaps int
}

func (g *guardedFile) Write(p []byte) (int, error) {
	if g.inWrite {
		g.overlaps++
	}
	g.inWrite = true
	for i := 0; i < 100; i++ {
		_ = i
	}
	g.inWrite = false
	return g.writeRecorder.Write(p)
}
func (g *guardedFile) Read([]byte) (int, error) { return 0, nil }
func (g *guardedFile) Close() error             { return nil }
func (g *guardedFile) Fd() uintptr              { return os.Stdout.Fd() }

func TestGuardedOutputSerialisesWritesAndKeepsFd(t *testing.T) {
	f := &guardedFile{}
	g := NewGuardedOutput(f)
	if g.Fd() != f.Fd() {
		t.Fatal("the guarded output hides the Fd")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_, _ = g.Write([]byte(titleOSC("t")))
				_, _ = g.Write([]byte("frame"))
			}
		}()
	}
	wg.Wait()
	if f.overlaps != 0 {
		t.Fatalf("%d overlapping writes", f.overlaps)
	}
	for _, w := range f.writes {
		if w != titleOSC("t") && w != "frame" {
			t.Fatalf("a write holds part of a sequence: %q", w)
		}
	}
}

// pipeFile is a terminal file for a program: its writes are recorded one by
// one, and its Fd is a pipe's, so the program sees a file that is no terminal.
type pipeFile struct {
	writeRecorder
	fd *os.File
}

func newPipeFile(t *testing.T) *pipeFile {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	return &pipeFile{fd: w}
}

func (f *pipeFile) Read([]byte) (int, error) { return 0, io.EOF }
func (f *pipeFile) Close() error             { return nil }
func (f *pipeFile) Fd() uintptr              { return f.fd.Fd() }

const exitAltScreen = "\x1b[?1049l"

func (f *pipeFile) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...)
}

// assertRestoredThenRestoreTitle checks the last write is the restore-title
// request alone and that the screen was restored before it.
func assertRestoredThenRestoreTitle(t *testing.T, writes []string) {
	t.Helper()
	if len(writes) < 2 || writes[len(writes)-1] != restoreSeq {
		t.Fatalf("the restore-title request is not the last write: %q", writes)
	}
	for i, w := range writes[:len(writes)-1] {
		if strings.Contains(w, "\x1b[23;0t") {
			t.Fatalf("restore-title request early or inside write %d: %q", i, w)
		}
	}
	if !strings.Contains(strings.Join(writes[:len(writes)-1], ""), exitAltScreen) {
		t.Fatalf("the screen was not restored before it: %q", writes)
	}
}

func lifecycleApp(t *testing.T, ctx context.Context) *App {
	t.Helper()
	a := chatFollowApp(t)
	a.ctx = ctx
	return a
}

// A clean quit and an exit through an error both restore the screen, and the
// restore-title request is the last write, alone.
func TestTitleExitAfterScreenRestoredCleanAndError(t *testing.T) {
	reports := DetectTerminalReports(envOf(xterm), true)
	opts := func(in io.Reader, ctx context.Context) []tea.ProgramOption {
		return []tea.ProgramOption{tea.WithAltScreen(), tea.WithInput(in), tea.WithoutSignals(), tea.WithContext(ctx)}
	}
	t.Run("clean quit", func(t *testing.T) {
		f := newPipeFile(t)
		in := strings.NewReader("\x03\x03")
		a := lifecycleApp(t, context.Background())
		if _, err := RunWithTerminalReports(a, NewGuardedOutput(f), reports, opts(in, context.Background())...); err != nil {
			t.Fatal(err)
		}
		w := f.snapshot()
		if w[0] != saveSeq || w[1] != titleOSC("syndic 01234567") {
			t.Fatalf("start: %q", w[:2])
		}
		assertRestoredThenRestoreTitle(t, w)
	})
	t.Run("error exit", func(t *testing.T) {
		f := newPipeFile(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		a := lifecycleApp(t, ctx)
		_, err := RunWithTerminalReports(a, NewGuardedOutput(f), reports, opts(strings.NewReader(""), ctx)...)
		if !errors.Is(err, tea.ErrProgramKilled) {
			t.Fatalf("err = %v", err)
		}
		assertRestoredThenRestoreTitle(t, f.snapshot())
	})
	t.Run("no title terminal", func(t *testing.T) {
		f := newPipeFile(t)
		a := lifecycleApp(t, context.Background())
		_, _ = RunWithTerminalReports(a, NewGuardedOutput(f), DetectTerminalReports(envOf(xterm), false),
			opts(strings.NewReader("\x03\x03"), context.Background())...)
		for _, w := range f.snapshot() {
			if strings.Contains(w, saveSeq) || strings.Contains(w, restoreSeq) || strings.Contains(w, "\x1b]0;") {
				t.Fatalf("wrote %q", w)
			}
		}
	})
}

// With a real program, a title change made while it runs sits whole in one
// write that holds no frame bytes, and the program shares the one writer.
func TestTitleWritesDuringRunAreWhole(t *testing.T) {
	f := newPipeFile(t)
	out := NewGuardedOutput(f)
	a := chatFollowApp(t)
	reports := DetectTerminalReports(envOf(xterm), true)
	a.BeginTerminalReports(out, reports)
	pr, pw := io.Pipe()
	p := tea.NewProgram(a, tea.WithAltScreen(), tea.WithInput(pr), tea.WithoutSignals(), tea.WithOutput(out))
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	p.Send(nameReply(nameConvA, "plan", 1))
	p.Send(resizeMsg(100, 30))
	p.Send(nameReply(nameConvA, "plan two", 2))
	p.Send(tea.QuitMsg{})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	EndTerminalReports(out, reports)
	sawPlan := 0
	for _, w := range f.snapshot() {
		if !strings.Contains(w, "\x1b]0;") {
			continue
		}
		sawPlan++
		if w != titleOSC(strings.TrimSuffix(strings.TrimPrefix(w, "\x1b]0;"), "\a")) {
			t.Fatalf("a write holds a title and more: %q", w)
		}
	}
	if sawPlan != 3 { // the start title, then the two names
		t.Fatalf("titles written = %d: %q", sawPlan, f.snapshot())
	}
	assertRestoredThenRestoreTitle(t, f.snapshot())
}

func TestTitleAppleTerminalWritesTheBytes(t *testing.T) {
	_, rec := titledApp(t, "", map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"})
	if got, want := rec.all(), saveSeq+titleOSC("syndic"); got != want {
		t.Fatalf("wrote %q, want %q", got, want)
	}
}

func TestTitleEmojiClusterCutReachesTheTerminal(t *testing.T) {
	wide := "😀"
	cases := []struct{ name, want string }{
		{strings.Repeat("x", 78) + wide, strings.Repeat("x", 78) + wide},
		{strings.Repeat("x", 79) + wide, strings.Repeat("x", 79) + "…"},
	}
	for _, c := range cases {
		a, rec := titledApp(t, nameConvA, xterm)
		a.Update(nameReply(nameConvA, c.name, 1))
		if got := rec.writes[len(rec.writes)-1]; got != titleOSC(c.want) {
			t.Fatalf("name %q: wrote %q, want %q", c.name, got, titleOSC(c.want))
		}
	}
}
