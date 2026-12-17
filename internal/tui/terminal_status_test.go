package tui

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

func statusOSC(s string) string { return "\x1b]7501;state=" + s + ":app=syndic\a" }

var (
	iterm    = map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "iTerm.app"}
	itermLC  = map[string]string{"TERM": "xterm-256color", "LC_TERMINAL": "iTerm2"}
	appleTrm = map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"}
)

// reportingApp opens the conversation with the turns, whose records the test
// holds as the states say, and starts the reports on the environment.
func reportingApp(t *testing.T, env map[string]string, conv string, held map[string]string, order ...string) (*App, *writeRecorder) {
	t.Helper()
	a := chatFollowApp(t)
	a.openConversation(conv, order)
	for id, st := range held {
		a.state.Turns[id] = TurnInfo{ID: id, State: st}
	}
	rec := &writeRecorder{}
	a.BeginTerminalReports(rec, DetectTerminalReports(envOf(env), true))
	return a, rec
}

func turnState(t *testing.T, a *App, seq int64, id, state string) {
	t.Helper()
	a.Update(eventMsg{gen: a.gen, frame: chatFrame(t, seq, wire.EventKindTurnState, wire.EvTurnState{TurnID: id, State: state})})
}

func submitTurn(t *testing.T, a *App, seq int64, id, conv string) {
	t.Helper()
	a.Update(eventMsg{gen: a.gen, frame: chatFrame(t, seq, wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: id, SubmissionID: "s-" + id, ConversationID: conv, Preset: "review"})})
}

func statusWrites(rec *writeRecorder) []string {
	var out []string
	for _, w := range rec.writes {
		if strings.HasPrefix(w, "\x1b]7501;") {
			out = append(out, w)
		}
	}
	return out
}

func wantStatuses(t *testing.T, rec *writeRecorder, want ...string) {
	t.Helper()
	got := statusWrites(rec)
	var w []string
	for _, s := range want {
		w = append(w, statusOSC(s))
	}
	if strings.Join(got, "|") != strings.Join(w, "|") {
		t.Fatalf("statuses %q, want %q", got, w)
	}
}

func anyKey() tea.Msg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")} }

// Line 1: the start's bytes in order.
func TestStatusStartOrderOnITerm(t *testing.T) {
	_, rec := reportingApp(t, iterm, "", nil)
	if want := saveSeq + titleOSC("syndic") + statusOSC("idle"); rec.all() != want {
		t.Fatalf("wrote %q, want %q", rec.all(), want)
	}
}

// Line 5: a redraw with nothing changed writes no status.
func TestStatusNotWrittenOnRedraw(t *testing.T) {
	a, rec := reportingApp(t, iterm, nameConvA, nil)
	n := len(rec.writes)
	a.Update(resizeMsg(100, 30))
	a.Update(tickMsg{})
	_ = a.View()
	if len(rec.writes) != n {
		t.Fatalf("wrote %q", rec.writes[n:])
	}
}

// Line 7: working once, done at the end, idle at a key press; both environments.
func TestStatusTurnLifecycle(t *testing.T) {
	for name, env := range map[string]map[string]string{"TERM_PROGRAM": iterm, "LC_TERMINAL": itermLC} {
		t.Run(name, func(t *testing.T) {
			a, rec := reportingApp(t, env, "", nil)
			a.Update(submitMsg{sub: submission{id: "s-t1", input: "hi"}, turnID: "t1", conversationID: nameConvA})
			a.Update(submitMsg{sub: submission{id: "s-t1", input: "hi"}, turnID: "t1", conversationID: nameConvA}) // nothing changes
			submitTurn(t, a, 1, "t1", nameConvA)
			turnState(t, a, 2, "t1", "reviewers_dispatched")
			wantStatuses(t, rec, "idle", "working")
			turnState(t, a, 3, "t1", "approved")
			wantStatuses(t, rec, "idle", "working", "done")
			a.Update(anyKey())
			wantStatuses(t, rec, "idle", "working", "done", "idle")
			a.Update(anyKey())
			a.Update(tea.MouseMsg{})
			wantStatuses(t, rec, "idle", "working", "done", "idle")
		})
	}
}

func TestStatusEndings(t *testing.T) {
	for state, want := range map[string]string{"solo_complete": "done", "overridden": "done", "incomplete": "error", "cancelled": "idle"} {
		a, rec := reportingApp(t, iterm, nameConvA, map[string]string{"t1": "submitted"}, "t1")
		turnState(t, a, 1, "t1", state)
		if want == "idle" {
			wantStatuses(t, rec, "working", "idle")
			continue
		}
		wantStatuses(t, rec, "working", want)
		a.Update(tea.MouseMsg{}) // a mouse event ends it as a key does
		wantStatuses(t, rec, "working", want, "idle")
	}
}

// Line 9: a conversation opened with an ended turn is idle.
func TestStatusOpenedEndedTurnIsIdle(t *testing.T) {
	a, rec := reportingApp(t, iterm, nameConvA, map[string]string{"t1": "approved"}, "t1")
	wantStatuses(t, rec, "idle")
	a.Update(tickMsg{})
	// The same when the record arrives after the opening.
	a.openConversation("fedcba9876543210", []string{"t2"})
	a.Update(turnMsg{gen: a.gen, id: "t2", turn: &wire.TurnReply{State: "approved", Mode: "review", Preset: "review"}})
	a.Update(tickMsg{})
	wantStatuses(t, rec, "idle")
}

// Line 9a: working through the first load, another tab, a panel and a form.
func TestStatusWorkingWhileNotDrawn(t *testing.T) {
	a, rec := reportingApp(t, iterm, nameConvA, map[string]string{"t2": "reviewers_dispatched"}, "t1", "t2")
	if !a.firstLoadInProgress() {
		t.Fatal("fixture: first load is not running")
	}
	wantStatuses(t, rec, "working") // the chat shows its loading row
	// t2 ends behind the transcript tab, a panel and a form.
	for name, hide := range map[string]func(*App){
		"transcript": func(a *App) { a.tab = tabTranscript },
		"other tab":  func(a *App) { a.tab = tabParticipants },
		"panel":      func(a *App) { a.openDrawer(0) },
	} {
		a, rec := reportingApp(t, iterm, nameConvA, map[string]string{"t2": "reviewers_dispatched"}, "t2")
		hide(a)
		turnState(t, a, 1, "t2", "approved")
		if got := statusWrites(rec); len(got) != 2 || got[1] != statusOSC("done") {
			t.Fatalf("%s: %q", name, got)
		}
	}
	b, brec := reportingApp(t, iterm, nameConvA, map[string]string{"t2": "reviewers_dispatched"}, "t2")
	b.applyForm = &applyForm{turn: "t2"}
	turnState(t, b, 1, "t2", "approved")
	wantStatuses(t, brec, "working", "done")
	b.Update(anyKey())
	wantStatuses(t, brec, "working", "done", "idle")
}

// Carried: other conversations, late replies, a turn ended while not shown.
func TestStatusCarriedFromReview(t *testing.T) {
	a, rec := reportingApp(t, iterm, nameConvA, map[string]string{"t1": "submitted"}, "t1")
	// A turn of another conversation changes nothing.
	submitTurn(t, a, 1, "x1", "other-conversation")
	turnState(t, a, 2, "x1", "approved")
	wantStatuses(t, rec, "working")
	turnState(t, a, 3, "t1", "approved")
	wantStatuses(t, rec, "working", "done")
	// A late reply for a turn held as ended does not write working.
	a.Update(turnMsg{gen: a.gen, id: "t1", turn: &wire.TurnReply{State: "reviewers_dispatched", Mode: "review", Preset: "review"}})
	a.Update(tickMsg{})
	wantStatuses(t, rec, "working", "done")
	a.Update(anyKey())
	a.Update(tickMsg{})
	wantStatuses(t, rec, "working", "done", "idle")

	// A turn that ends while its conversation is not shown, then shown: idle.
	c, crec := reportingApp(t, iterm, nameConvA, map[string]string{"t1": "submitted"}, "t1")
	c.openConversation("fedcba9876543210", nil)
	c.Update(tickMsg{})
	turnState(t, c, 1, "t1", "approved")
	c.openConversation(nameConvA, []string{"t1"})
	c.Update(tickMsg{})
	wantStatuses(t, crec, "working", "idle")
}

// Line 10: no status on a terminal that takes none.
func TestStatusNotWrittenOffITerm(t *testing.T) {
	a, rec := reportingApp(t, appleTrm, nameConvA, map[string]string{"t1": "submitted"}, "t1")
	turnState(t, a, 1, "t1", "approved")
	a.Update(anyKey())
	EndTerminalReports(rec, DetectTerminalReports(envOf(appleTrm), true))
	if len(statusWrites(rec)) != 0 || !strings.Contains(rec.all(), titleOSC("syndic 01234567")) {
		t.Fatalf("wrote %q", rec.all())
	}
}

// Line 11: the exit restores the screen, then clears the status, then asks to
// restore the title; the last two are the final writes, on a clean quit and
// on an exit through an error.
func TestStatusExitAfterScreenRestoredCleanAndError(t *testing.T) {
	reports := DetectTerminalReports(envOf(iterm), true)
	opts := func(in io.Reader, ctx context.Context) []tea.ProgramOption {
		return []tea.ProgramOption{tea.WithAltScreen(), tea.WithInput(in), tea.WithoutSignals(), tea.WithContext(ctx)}
	}
	check := func(t *testing.T, w []string) {
		t.Helper()
		n := len(w)
		if n < 3 || w[n-2] != clearStatusSequence || w[n-1] != restoreSeq {
			t.Fatalf("the last writes are not clear then restore-title: %q", w)
		}
		before := strings.Join(w[:n-2], "")
		if !strings.Contains(before, exitAltScreen) || strings.Contains(before, clearStatusSequence) {
			t.Fatalf("the screen was not restored before the clear: %q", w)
		}
	}
	t.Run("clean quit", func(t *testing.T) {
		f := newPipeFile(t)
		a := lifecycleApp(t, context.Background())
		if _, err := RunWithTerminalReports(a, NewGuardedOutput(f), reports, opts(strings.NewReader("\x03\x03"), context.Background())...); err != nil {
			t.Fatal(err)
		}
		check(t, f.snapshot())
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
		check(t, f.snapshot())
	})
}

// The exit's bytes alone, in order.
func TestStatusClearedBeforeRestoreTitle(t *testing.T) {
	rec := &writeRecorder{}
	EndTerminalReports(rec, DetectTerminalReports(envOf(iterm), true))
	if want := "\x1b]7501;state=clear\a" + restoreSeq; rec.all() != want {
		t.Fatalf("wrote %q", rec.all())
	}
	rec = &writeRecorder{}
	EndTerminalReports(rec, DetectTerminalReports(envOf(xterm), true))
	if rec.all() != restoreSeq {
		t.Fatalf("wrote %q", rec.all())
	}
}

// Line 12: no frame differs between a terminal that takes a status and one that does not.
func TestStatusChangesNoFrame(t *testing.T) {
	run := func(env map[string]string) []string {
		a, _ := reportingApp(t, env, nameConvA, map[string]string{"t1": "submitted"}, "t1")
		var frames []string
		frames = append(frames, a.View())
		turnState(t, a, 1, "t1", "approved")
		frames = append(frames, a.View())
		a.Update(anyKey())
		return append(frames, a.View())
	}
	with, without := run(iterm), run(xterm)
	for i := range with {
		if with[i] != without[i] {
			t.Fatalf("frame %d differs", i)
		}
	}
}
