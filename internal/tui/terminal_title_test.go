package tui

import (
	"os"
	"strings"
	"sync"
	"testing"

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
	a.openConversation("fedcba9876543210", nil)
	a.Update(resizeMsg(90, 30))
	if rec.writes[len(rec.writes)-1] != titleOSC("syndic fedcba98") {
		t.Fatalf("switched: %q", rec.writes)
	}
	a.openConversation("", nil)
	a.Update(resizeMsg(91, 30))
	if rec.writes[len(rec.writes)-1] != titleOSC("syndic") {
		t.Fatalf("new: %q", rec.writes)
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
	a.openConversation("fedcba9876543210", nil)
	a.Update(resizeMsg(90, 30))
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
