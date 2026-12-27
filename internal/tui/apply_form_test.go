package tui

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// applyEngine is a fake engine on a unix socket that answers hello and
// records every apply and discard it is sent, answering each with reply.
type applyEngine struct {
	mu        sync.Mutex
	applies   []string
	discards  []string
	continues []string // the continue_after of each apply that named one
	state     string
	// refuseDiscard, when set, answers a discard with not_appliable naming it
	// as the change set's state.
	refuseDiscard string
	paths         []wire.ChangePath
}

func (e *applyEngine) sent() (applies, discards []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.applies...), append([]string(nil), e.discards...)
}

func (e *applyEngine) serve(t *testing.T, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r, w := wire.NewReader(conn), wire.NewWriter(conn)
	for {
		f, err := r.Read()
		if err != nil {
			return
		}
		var body any = struct{}{}
		switch f.Type {
		case wire.RequestHello:
			body = wire.HelloReply{Protocol: wire.ProtocolVersion, Features: []string{wire.FeatureTurns}, State: "running"}
		case wire.RequestApply:
			var req wire.ApplyRequest
			_ = json.Unmarshal(f.Body, &req)
			e.mu.Lock()
			e.applies = append(e.applies, req.TurnID)
			if req.ContinueAfter != "" {
				e.continues = append(e.continues, req.ContinueAfter)
			}
			e.mu.Unlock()
			body = wire.ApplyReply{State: e.state, Paths: e.paths}
		case wire.RequestDiscard:
			var req wire.DiscardRequest
			_ = json.Unmarshal(f.Body, &req)
			e.mu.Lock()
			e.discards = append(e.discards, req.TurnID)
			e.mu.Unlock()
			if e.refuseDiscard != "" {
				detail := e.refuseDiscard
				out, err := wire.NewError(f.ID, &wire.Error{Code: wire.ErrorCodeNotAppliable, Detail: &detail})
				if err != nil {
					t.Error(err)
					return
				}
				if err := w.Write(out); err != nil {
					return
				}
				continue
			}
			body = wire.DiscardReply{State: e.state, Paths: e.paths}
		}
		out, err := wire.NewReply(f.ID, body)
		if err != nil {
			t.Error(err)
			return
		}
		if err := w.Write(out); err != nil {
			return
		}
	}
}

func dialApplyEngine(t *testing.T, e *applyEngine) *client.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "e30")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go e.serve(t, conn)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := client.Dial(ctx, filepath.Join(dir, "s"), "test", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// applyRig is an app with an approved turn t1, its change set at base in a
// real temporary workspace, and a fake engine to apply against.
func applyRig(t *testing.T, e *applyEngine) (*App, string) {
	t.Helper()
	asciiProfile(t)
	dir := t.TempDir()
	for name, body := range map[string]string{"a.txt": "one\ntwo\nthree\n", "c.txt": "keep\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := chatApp(t)
	a.terminalCapabilities.Color = false
	a.height = 60
	a.workDir = dir
	a.cl = dialApplyEngine(t, e)
	addTurn(a, "t1", 1, "approved", "q", "answer")
	approveBy(a, "t1", "rev")
	withChangeSet(a, "t1", changeSetFixture(a, "appliable", "pending", "pending", "pending"))
	// The turn is of the open conversation, and its entry on the changes tab is expanded.
	a.openConversation("conv-1", []string{"t1"})
	a.setEntryExpanded("t1", true)
	endFirstLoad(a) // the rig is not about a first load: /apply and /discard name the turn on screen
	return a, dir
}

// runCmd runs cmd, batches included, and feeds every message back to the app.
func runCmd(t *testing.T, a *App, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case m := <-done:
		if b, ok := m.(tea.BatchMsg); ok {
			for _, c := range b {
				runCmd(t, a, c)
			}
			return
		}
		if m != nil {
			_, next := a.Update(m)
			runCmd(t, a, next)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a command did not finish")
	}
}

// slashCommand types the line and presses Enter, running what it returns.
func slashCommand(t *testing.T, a *App, line string) {
	t.Helper()
	typeRunes(a, line)
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
}

// openApply types /apply and lets the base check finish.
func openApply(t *testing.T, a *App) {
	t.Helper()
	typeRunes(a, "/apply")
	cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.applyForm == nil {
		t.Fatalf("/apply opened no form; refusal %q", a.refusal)
	}
	_ = cmd
	a.Update(a.checkBase("t1")())
}

// flat joins a wrapped view into one line, so a long result is found whole.
func flat(v string) string { return strings.Join(strings.Fields(v), " ") }

func TestApplyFormShowsIdentityPathsDiffAndChoices(t *testing.T) {
	e := &applyEngine{}
	a, dir := applyRig(t, e)
	openApply(t, a)
	v := a.View()
	for _, want := range []string{
		"Apply change set cs1 of turn t1?",
		"candidate cand-t1 · hash abcdef123456",
		"change set cs1 · changes " + shortHash(sum("changes")) + " · snapshot " + shortHash(sum("snap")),
		"workspace " + dir,
		"[a] Apply   [d] Discard   [n] Not now (esc)",
		"a.txt (modify): will be written",
		"b.txt (create): will be written",
		"c.txt (modify): will be written",
		"--- a/a.txt", "\n-two", "\n+TWO", "\n+brand new",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("form lacks %q:\n%s", want, v)
		}
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("opening the form sent apply %v discard %v", ap, di)
	}
}

func TestApplyFormNotNowAndEscSendNothing(t *testing.T) {
	for _, key := range []tea.KeyMsg{{Type: tea.KeyEsc}, {Type: tea.KeyRunes, Runes: []rune("n")}} {
		e := &applyEngine{}
		a, _ := applyRig(t, e)
		openApply(t, a)
		runCmd(t, a, press(a, key))
		if a.applyForm != nil {
			t.Errorf("%v left the form open", key)
		}
		if v := a.View(); !strings.Contains(v, "apply cancelled; nothing sent") || strings.Contains(v, "Apply change set") {
			t.Errorf("after %v:\n%s", key, v)
		}
		if ap, di := e.sent(); len(ap)+len(di) != 0 {
			t.Errorf("%v sent apply %v discard %v", key, ap, di)
		}
	}
}

func TestApplyFormApplySendsApplyForTheTurn(t *testing.T) {
	e := &applyEngine{state: "applied", paths: []wire.ChangePath{
		{Path: "a.txt", Outcome: "applied"}, {Path: "b.txt", Outcome: "applied"}, {Path: "c.txt", Outcome: "applied"}}}
	a, _ := applyRig(t, e)
	openApply(t, a)
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
	ap, di := e.sent()
	if len(ap) != 1 || ap[0] != "t1" || len(di) != 0 {
		t.Fatalf("sent apply %v discard %v, want one apply of t1", ap, di)
	}
	if v := flat(a.View()); !strings.Contains(v, "applied change set cs1 of turn t1: applied (a.txt applied; b.txt applied; c.txt applied)") {
		t.Errorf("the result is not shown:\n%s", v)
	}
}

func TestApplyFormDiscardKeepsAppliedPathsVisible(t *testing.T) {
	e := &applyEngine{state: "discarded", paths: []wire.ChangePath{
		{Path: "a.txt", Outcome: "applied"}, {Path: "b.txt", Outcome: "applied"}, {Path: "c.txt", Outcome: "pending"}}}
	a, _ := applyRig(t, e)
	openApply(t, a)
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")}))
	ap, di := e.sent()
	if len(di) != 1 || di[0] != "t1" || len(ap) != 0 {
		t.Fatalf("sent apply %v discard %v, want one discard of t1", ap, di)
	}
	if v := flat(a.View()); !strings.Contains(v, "discarded change set cs1 of turn t1: discarded (a.txt applied; b.txt applied; c.txt not applied)") {
		t.Errorf("the partial effects are not shown:\n%s", v)
	}
}

func TestDiscardCommandSendsDiscard(t *testing.T) {
	e := &applyEngine{state: "discarded", paths: []wire.ChangePath{{Path: "a.txt", Outcome: "applied"}, {Path: "b.txt", Outcome: "pending"}}}
	a, _ := applyRig(t, e)
	slashCommand(t, a, "/discard")
	if _, di := e.sent(); len(di) != 1 || di[0] != "t1" {
		t.Fatalf("discards = %v, want one for t1", di)
	}
	if v := flat(a.View()); !strings.Contains(v, "a.txt applied; b.txt not applied") {
		t.Errorf("discard result:\n%s", v)
	}
}

func TestApplyFormRefusesWhileTheDiffLoads(t *testing.T) {
	e := &applyEngine{state: "applied"}
	a, _ := applyRig(t, e)
	a.content = NewContentCache()
	openApply(t, a)
	if v := a.View(); !strings.Contains(v, "Apply is not available: the diff is not fully shown") || strings.Contains(v, "[a] Apply") {
		t.Errorf("the form offers Apply before the diff is shown:\n%s", v)
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
	if ap, _ := e.sent(); len(ap) != 0 {
		t.Errorf("apply sent before the diff was shown: %v", ap)
	}
	if a.applyForm == nil || !strings.Contains(a.refusal, "the diff is not fully shown") {
		t.Errorf("form open = %v, refusal %q", a.applyForm != nil, a.refusal)
	}
}

func TestApplyFormNamesConflictingPathsAndRefusesApply(t *testing.T) {
	e := &applyEngine{state: "applied"}
	a, dir := applyRig(t, e)
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("edited meanwhile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	openApply(t, a)
	v := a.View()
	for _, want := range []string{"Apply is not available: base changed: c.txt", "c.txt (modify): base changed, apply refused"} {
		if !strings.Contains(v, want) {
			t.Errorf("form lacks %q:\n%s", want, v)
		}
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
	if ap, _ := e.sent(); len(ap) != 0 {
		t.Errorf("apply sent over a conflict: %v", ap)
	}
}

// The choice binds to the change set on screen when it is made: a form opened
// for one change set sends nothing for another.
func TestApplyFormIgnoresAChangedChangeSet(t *testing.T) {
	e := &applyEngine{state: "applied"}
	a, _ := applyRig(t, e)
	openApply(t, a)
	cs := changeSetFixture(a, "appliable", "pending", "pending", "pending")
	cs.ID = "cs2"
	withChangeSet(a, "t1", cs)
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if v := a.View(); !strings.Contains(v, "no longer the turn's") {
		t.Errorf("a stale form is not marked:\n%s", v)
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("sent apply %v discard %v for a changed change set", ap, di)
	}
	if a.applyForm != nil {
		t.Error("the stale form stayed open")
	}
}

func TestApplyRefusals(t *testing.T) {
	e := &applyEngine{}
	a, _ := applyRig(t, e)
	withChangeSet(a, "t1", nil)
	slashCommand(t, a, "/apply")
	if !strings.Contains(a.refusal, "has no change set") || a.applyForm != nil {
		t.Errorf("no change set: form %v refusal %q", a.applyForm != nil, a.refusal)
	}
	slashCommand(t, a, "/discard")
	if !strings.Contains(a.refusal, "no change set to discard") {
		t.Errorf("refusal %q", a.refusal)
	}
	withChangeSet(a, "t1", changeSetFixture(a, "applied", "applied", "applied", "applied"))
	slashCommand(t, a, "/apply")
	if !strings.Contains(a.refusal, "is applied; nothing to apply") || a.applyForm != nil {
		t.Errorf("applied: form %v refusal %q", a.applyForm != nil, a.refusal)
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("sent apply %v discard %v", ap, di)
	}
}

func TestApplyFormRefusesATurnThatIsNotApproved(t *testing.T) {
	e := &applyEngine{state: "applied"}
	a, _ := applyRig(t, e)
	ti := a.state.Turns["t1"]
	ti.State = "incomplete"
	a.state.Turns["t1"] = ti
	openApply(t, a)
	if v := a.View(); !strings.Contains(v, "Apply is not available: turn is incomplete") {
		t.Errorf("form:\n%s", v)
	}
}

// A first apply needs every path at its base: a path already at its new
// content refuses it with base_changed in the engine, so the form names it and
// holds Apply back instead of calling it skipped.
func TestApplyFormFirstApplyRefusesAPathAtItsNewContent(t *testing.T) {
	e := &applyEngine{state: "applied"}
	a, dir := applyRig(t, e)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\nTWO\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	openApply(t, a)
	v := a.View()
	for _, want := range []string{
		"Apply is not available: base changed: a.txt",
		"a.txt (modify): already at its new content, base changed, apply refused",
		"b.txt (create): will be written",
		"c.txt (modify): will be written",
		"[d] Discard   [n] Not now (esc)",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("form lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "[a] Apply") || strings.Contains(v, "skipped") {
		t.Errorf("the form offers Apply over a path at its new content:\n%s", v)
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
	if ap, _ := e.sent(); len(ap) != 0 {
		t.Errorf("apply sent over a path at its new content: %v", ap)
	}
	if a.applyForm == nil || !strings.Contains(a.refusal, "apply not sent: base changed: a.txt") {
		t.Errorf("form open = %v, refusal %q", a.applyForm != nil, a.refusal)
	}
}

// A retry of a partial or conflict change set skips done paths, writes the
// pending ones and reports the conflicting ones afterwards, so a conflict does
// not hold Apply back.
func TestApplyFormRetryWritesPendingPathsPastAConflict(t *testing.T) {
	for _, state := range []string{"partial", "conflict"} {
		t.Run(state, func(t *testing.T) {
			e := &applyEngine{state: "conflict", paths: []wire.ChangePath{
				{Path: "a.txt", Outcome: "applied"}, {Path: "b.txt", Outcome: "applied"}, {Path: "c.txt", Outcome: "conflict"}}}
			a, dir := applyRig(t, e)
			withChangeSet(a, "t1", changeSetFixture(a, state, "applied", "pending", "conflict"))
			for name, body := range map[string]string{"a.txt": "one\nTWO\nthree\n", "c.txt": "edited meanwhile\n"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			openApply(t, a)
			v := a.View()
			for _, want := range []string{
				"[a] Apply   [d] Discard   [n] Not now (esc)",
				"a.txt (modify): already at its new content, skipped",
				"b.txt (create): will be written",
				"c.txt (modify): base changed, not written, reported as a conflict",
			} {
				if !strings.Contains(v, want) {
					t.Errorf("form lacks %q:\n%s", want, v)
				}
			}
			if strings.Contains(v, "Apply is not available") {
				t.Errorf("a retry is held back by a conflict:\n%s", v)
			}
			runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
			if ap, di := e.sent(); len(ap) != 1 || ap[0] != "t1" || len(di) != 0 {
				t.Fatalf("sent apply %v discard %v, want one apply of t1", ap, di)
			}
			if v := flat(a.View()); !strings.Contains(v, "applied change set cs1 of turn t1: conflict (a.txt applied; b.txt applied; c.txt conflict)") {
				t.Errorf("the retry result is not shown:\n%s", v)
			}
		})
	}
}

// huhChoiceKeys selects a choice in the colour form: the select starts on Not
// now, the last of Apply, Discard and Not now, and Enter submits.
func huhChoiceKeys(choice string) []tea.KeyMsg {
	up := tea.KeyMsg{Type: tea.KeyUp}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	switch choice {
	case applyChoiceApply:
		return []tea.KeyMsg{up, up, enter}
	case applyChoiceDiscard:
		return []tea.KeyMsg{up, enter}
	}
	return []tea.KeyMsg{enter}
}

// colourApplyRig is applyRig on a colour terminal, so /apply opens the Huh
// select, with its Init command run.
func colourApplyRig(t *testing.T, e *applyEngine) *App {
	t.Helper()
	a, _ := applyRig(t, e)
	a.terminalCapabilities.Color = true
	typeRunes(a, "/apply")
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
	if a.applyForm == nil || a.applyForm.huhForm == nil {
		t.Fatalf("/apply opened no Huh form; refusal %q", a.refusal)
	}
	a.Update(a.checkBase("t1")())
	return a
}

// selectChoice sends the keys that pick a choice, one message each, running
// every command they return.
func selectChoice(t *testing.T, a *App, choice string) {
	t.Helper()
	for _, k := range huhChoiceKeys(choice) {
		runCmd(t, a, press(a, k))
	}
}

func TestApplyHuhFormShowsAllThreeChoicesAndSendsNothingYet(t *testing.T) {
	e := &applyEngine{}
	a := colourApplyRig(t, e)
	v := a.View()
	for _, want := range []string{"Apply change set cs1 of turn t1?", "Apply", "Discard", "Not now", "a.txt (modify): will be written", "Choose Apply, Discard or Not now below"} {
		if !strings.Contains(v, want) {
			t.Errorf("form lacks %q:\n%s", want, v)
		}
	}
	for _, want := range []string{"┃   Apply", "┃   Discard", "┃ > Not now"} {
		if !strings.Contains(v, want) {
			t.Errorf("the select lacks %q:\n%s", want, v)
		}
	}
	// The one-line question's keys are not the colour form's: none of them
	// sends, and a bare Enter is Not now.
	for _, k := range []string{"a", "d", "n", "y"} {
		runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}))
	}
	if a.applyForm == nil {
		t.Fatal("a plain-mode key closed the colour form")
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Fatalf("keys before a selection sent apply %v discard %v", ap, di)
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
	if ap, di := e.sent(); len(ap)+len(di) != 0 || a.applyForm != nil {
		t.Errorf("Enter on the default sent apply %v discard %v, form open %v", ap, di, a.applyForm != nil)
	}
}

func TestApplyHuhFormApplyAndDiscardSendExactlyOnce(t *testing.T) {
	for _, choice := range []string{applyChoiceApply, applyChoiceDiscard} {
		e := &applyEngine{state: "applied"}
		a := colourApplyRig(t, e)
		selectChoice(t, a, choice)
		// Extra Enters and ticks after the choice must not send again.
		runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyEnter}))
		a.Update(tickMsg{})
		ap, di := e.sent()
		wantAp, wantDi := 1, 0
		if choice == applyChoiceDiscard {
			wantAp, wantDi = 0, 1
		}
		if len(ap) != wantAp || len(di) != wantDi {
			t.Fatalf("%s: apply %v discard %v", choice, ap, di)
		}
		if got := append(ap, di...); got[0] != "t1" {
			t.Errorf("%s sent for turn %v, want t1", choice, got)
		}
		if a.applyForm != nil {
			t.Errorf("%s left the form open", choice)
		}
	}
}

func TestApplyHuhFormNotNowAndEscSendNothing(t *testing.T) {
	for name, keys := range map[string][]tea.KeyMsg{
		"not now": {{Type: tea.KeyEnter}},
		"esc":     {{Type: tea.KeyUp}, {Type: tea.KeyEsc}},
	} {
		e := &applyEngine{}
		a := colourApplyRig(t, e)
		for _, k := range keys {
			runCmd(t, a, press(a, k))
		}
		a.Update(tickMsg{})
		if a.applyForm != nil || !strings.Contains(a.refusal, "nothing sent") {
			t.Errorf("%s: form open %v, refusal %q", name, a.applyForm != nil, a.refusal)
		}
		if ap, di := e.sent(); len(ap)+len(di) != 0 {
			t.Errorf("%s sent apply %v discard %v", name, ap, di)
		}
	}
}

// Apply stays a choice while the base check runs: choosing it is refused with
// the reason, nothing is sent, and it goes through once the check lands.
func TestApplyHuhFormApplyRefusedUntilTheBaseCheckLands(t *testing.T) {
	e := &applyEngine{state: "applied"}
	a, _ := applyRig(t, e)
	a.terminalCapabilities.Color = true
	typeRunes(a, "/apply")
	_ = press(a, tea.KeyMsg{Type: tea.KeyEnter}) // the base check is not run yet
	if v := a.View(); !strings.Contains(v, "Apply") || !strings.Contains(v, "Apply is not available: the base check is still running") {
		t.Errorf("the form before the check:\n%s", v)
	}
	selectChoice(t, a, applyChoiceApply)
	if ap, _ := e.sent(); len(ap) != 0 || a.applyForm == nil || !strings.Contains(a.refusal, "the base check is still running") {
		t.Fatalf("apply %v, form open %v, refusal %q", ap, a.applyForm != nil, a.refusal)
	}
	// A tick or the check landing must not send on its own.
	a.Update(a.checkBase("t1")())
	a.Update(tickMsg{})
	if ap, _ := e.sent(); len(ap) != 0 {
		t.Fatalf("apply sent without a new selection: %v", ap)
	}
	if v := a.View(); !strings.Contains(v, "a.txt (modify): will be written") || strings.Contains(v, "Apply is not available") {
		t.Errorf("the form after the check:\n%s", v)
	}
	selectChoice(t, a, applyChoiceApply)
	if ap, _ := e.sent(); len(ap) != 1 || ap[0] != "t1" {
		t.Fatalf("apply = %v, want one for t1", ap)
	}
}

func TestApplyHuhFormUnknownChoiceSendsNothing(t *testing.T) {
	e := &applyEngine{}
	a := colourApplyRig(t, e)
	for _, choice := range []string{"", "not_now", "other"} {
		if cmd := a.applyChoice(choice); cmd != nil {
			t.Errorf("choice %q returned a command", choice)
		}
		a.applyForm = &applyForm{turn: "t1", changeSet: "cs1"}
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("sent apply %v discard %v", ap, di)
	}
}

func TestApplyPlainQuestionIsOneLineWithAllThreeChoices(t *testing.T) {
	e := &applyEngine{}
	a, _ := applyRig(t, e)
	openApply(t, a)
	if a.applyForm.huhForm != nil {
		t.Fatal("a colour-off terminal got the Huh form")
	}
	var found string
	for _, l := range strings.Split(a.View(), "\n") {
		if strings.Contains(l, "[a]pply") {
			found = l
		}
	}
	for _, want := range []string{"[a]pply", "[d]iscard", "[n]ot now"} {
		if !strings.Contains(found, want) {
			t.Errorf("the question %q lacks %q", found, want)
		}
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("sent apply %v discard %v", ap, di)
	}
}

func TestApplyFormPathsAndWorkspaceAreSafeText(t *testing.T) {
	e := &applyEngine{}
	a, _ := applyRig(t, e)
	cs := changeSetFixture(a, "appliable", "pending", "pending", "pending")
	cs.Paths[0].Path = "evil\x1b[31m\u202e.txt"
	withChangeSet(a, "t1", cs)
	a.workDir = "/tmp/w\x1b]0;x\x07"
	openApply(t, a)
	v := a.View()
	if strings.ContainsAny(v, "\x1b\x07") && strings.Contains(v, "evil\x1b") || strings.Contains(v, "\u202e") {
		t.Errorf("raw control or bidi text reached the form:\n%q", v)
	}
	if !strings.Contains(v, "evil") {
		t.Errorf("the path is not shown:\n%s", v)
	}
}
