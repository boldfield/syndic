package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// selectorTOML is the test roster with a [selector] on the reviewer's
// identity, whose seeded probe record it shares, offering solo and review with
// review as the fallback.
func selectorTOML(extra string) string {
	return enginetest.RosterTOML + `
[selector]
model = "llama3"
endpoint = "local"
candidates = ["solo", "review"]
fallback = "review"
` + extra
}

// selectorAnswerStep is the selector's choice. The selector shares the
// adapter of the first participant on its endpoint, the author's, so its
// answer is a step of that script.
func selectorAnswerStep(preset, reason string) fake.Step {
	body, err := json.Marshal(map[string]string{"preset": preset, "reason": reason})
	if err != nil {
		panic(err)
	}
	return enginetest.Reply(string(body))
}

// startSelectorRig is a connected TUI on an engine whose roster has a
// [selector]. The author's script is steps, then enough answers.
func startSelectorRig(t *testing.T, roster string, authorSteps []fake.Step, opts ...Option) (*driver, *engineRig, *enginetest.Harness) {
	t.Helper()
	return startSelectorRigWith(t, roster, authorSteps, nil, opts...)
}

// startSelectorRigWith is startSelectorRig with options for the harness.
func startSelectorRigWith(t *testing.T, roster string, authorSteps []fake.Step, hopts []enginetest.Option, opts ...Option) (*driver, *engineRig, *enginetest.Harness) {
	t.Helper()
	authorSteps = append(authorSteps, enginetest.Reply(answerText), enginetest.Reply(answerText), enginetest.Reply(answerText))
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author":   authorSteps,
		"reviewer": {approve(), approve(), approve()},
	}, hopts...)
	paths := newPaths(t)
	startServer(t, paths, h.Engine, h)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rec := &engineRig{}
	opts = append(opts, WithSubmitObserver(rec.record), WithWorkDir(t.TempDir()))
	d := &driver{t: t, app: NewApp(ctx, paths.Socket, opts...), msgs: make(chan tea.Msg, 1024)}
	d.app.Update(resizeMsg(80, 24))
	d.run(d.app.Init())
	d.until("connected", func(string) bool { return d.app.state.ConnState == ConnStateConnected && d.strip() != "" })
	return d, rec, h
}

// submitted waits for the n-th submit request and returns it.
func submittedRequest(t *testing.T, d *driver, rec *engineRig, n int) wire.SubmitRequest {
	t.Helper()
	d.until("the submit request", func(string) bool { return len(rec.requests()) >= n })
	return rec.requests()[n-1]
}

// autoTurnsEnded waits until every turn has ended and the conversation's sandbox
// read is answered: until then the line carries sandbox: checking, which at 80
// columns drops auto first.
func autoTurnsEnded(d *driver) {
	d.t.Helper()
	d.until("no open turn", func(string) bool {
		for _, st := range d.app.state.TurnState {
			if !isTerminalState(st) {
				return false
			}
		}
		if d.app.sandboxFeature() && d.app.conversationID != "" && d.app.sandboxHeld() == nil {
			return false
		}
		return len(d.app.state.TurnState) > 0
	})
}

func TestAutoOffByDefaultSendsNoSelectAndAutoOnSendsIt(t *testing.T) {
	d, rec, _ := startSelectorRig(t, selectorTOML(""), []fake.Step{enginetest.Reply(answerText), selectorAnswerStep("review", "needs a second look")})
	d.typeLine("first")
	if r := submittedRequest(t, d, rec, 1); r.Select {
		t.Error("a submit before /auto on carries select")
	}
	autoTurnsEnded(d)
	if strings.Contains(d.strip(), "auto") {
		t.Errorf("strip %q shows auto while selection is off", d.strip())
	}
	d.typeLine("/auto on")
	if !strings.Contains(d.strip(), "auto") {
		t.Errorf("strip %q lacks auto after /auto on", d.strip())
	}
	d.typeLine("second")
	if r := submittedRequest(t, d, rec, 2); !r.Select {
		t.Error("a submit after /auto on carries no select")
	}
	d.until("the selected turn to end", func(string) bool {
		n := 0
		for _, st := range d.app.state.TurnState {
			if st == "approved" {
				n++
			}
		}
		return n == 2
	})
	d.typeLine("/auto off")
	d.typeLine("third")
	if r := submittedRequest(t, d, rec, 3); r.Select {
		t.Error("a submit after /auto off carries select")
	}
}

func TestAutoDefaultTrueSelectsTheFirstSubmitAndOffStopsIt(t *testing.T) {
	d, rec, _ := startSelectorRig(t, selectorTOML("default = true\n"), []fake.Step{selectorAnswerStep("review", "fine")})
	if !strings.Contains(d.strip(), "auto") {
		t.Errorf("strip %q lacks auto though the roster's default is on", d.strip())
	}
	d.typeLine("first")
	if r := submittedRequest(t, d, rec, 1); !r.Select {
		t.Error("the first submit carries no select though the roster's default is on")
	}
	d.until("the turn to end", func(string) bool {
		return d.app.state.CurrentTurn == "" && len(d.app.state.TurnState) == 1 && isTerminalState(firstState(d.app.state))
	})
	d.typeLine("/auto off")
	d.typeLine("second")
	if r := submittedRequest(t, d, rec, 2); r.Select {
		t.Error("a submit after /auto off carries select")
	}
}

func firstState(s State) string {
	for _, st := range s.TurnState {
		return st
	}
	return ""
}

func TestAutoHoldsAcrossAReconnect(t *testing.T) {
	d, rec, _ := startSelectorRig(t, selectorTOML(""), []fake.Step{selectorAnswerStep("review", "fine")})
	d.typeLine("/auto on")
	d.typeLine("/resume")
	d.until("reconnected", func(string) bool { return d.app.state.ConnState == ConnStateConnected && d.strip() != "" })
	if !strings.Contains(d.strip(), "auto") {
		t.Errorf("strip %q lost auto over the reconnect", d.strip())
	}
	d.typeLine("q")
	if r := submittedRequest(t, d, rec, 1); !r.Select {
		t.Error("the submit after the reconnect carries no select")
	}
}

func TestAutoWithModeQuickProfileAndAttachments(t *testing.T) {
	d, rec, _ := startSelectorRig(t, selectorTOML(""), []fake.Step{enginetest.Reply(answerText), enginetest.Reply(answerText), selectorAnswerStep("review", "fine")})
	d.typeLine("/auto on")

	d.typeLine("/mode solo")
	d.typeLine("with mode")
	if r := submittedRequest(t, d, rec, 1); r.Select || r.Preset == nil || *r.Preset != "solo" {
		t.Errorf("/mode submit = select %v, preset %v; want no select and solo", r.Select, r.Preset)
	}
	autoTurnsEnded(d)
	if !strings.Contains(d.strip(), "auto") {
		t.Errorf("strip %q lost auto after a /mode submit", d.strip())
	}

	d.typeLine("/quick fast")
	d.typeLine("with quick profile")
	if r := submittedRequest(t, d, rec, 2); r.Select || r.QuickProfile == nil || *r.QuickProfile != "fast" {
		t.Errorf("quick profile submit = select %v, profile %v; want no select and fast", r.Select, r.QuickProfile)
	}
	d.until("the second turn to end", func(string) bool {
		n := 0
		for _, st := range d.app.state.TurnState {
			if isTerminalState(st) {
				n++
			}
		}
		return n == 2
	})
	d.typeLine("/quick off")

	if err := os.WriteFile(filepath.Join(d.app.workDir, "f.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !d.app.insertAttachment("f.txt", 5) {
		t.Fatal("could not attach")
	}
	d.typeLine(" with attachment")
	r := submittedRequest(t, d, rec, 3)
	if r.Select || len(r.Attachments) != 1 {
		t.Errorf("attachment submit = select %v, attachments %v; want no select and one attachment", r.Select, r.Attachments)
	}
	if got, want := d.app.refusal, "attachments: mode not selected, using review"; !strings.Contains(got, want) && !strings.Contains(strings.Join(d.app.panel, "\n"), want) {
		t.Errorf("notice = %q, want %q", got, want)
	}
}

func TestAutoWithNoSelectorIsRefused(t *testing.T) {
	d, rec := startRigWith(t)
	d.typeLine("/auto on")
	if !strings.Contains(d.app.refusal, "no selector") {
		t.Errorf("/auto on said %q, want a refusal naming the missing selector", d.app.refusal)
	}
	if strings.Contains(d.strip(), "auto") {
		t.Errorf("strip %q shows auto though the roster has no selector", d.strip())
	}
	d.typeLine("q")
	if r := submittedRequest(t, d, rec, 1); r.Select {
		t.Error("a submit carries select though the roster has no selector")
	}
}

func TestAutoFlagWithNoSelectorIsRefused(t *testing.T) {
	d, rec := startRigWith(t, WithAuto())
	if !strings.Contains(d.app.refusal, "--auto") || !strings.Contains(d.app.refusal, "no selector") {
		t.Errorf("--auto said %q, want a refusal naming the missing selector", d.app.refusal)
	}
	if strings.Contains(d.strip(), "auto") {
		t.Errorf("strip %q shows auto", d.strip())
	}
	d.typeLine("q")
	if r := submittedRequest(t, d, rec, 1); r.Select {
		t.Error("a submit carries select")
	}
}

func TestAutoFlagStartsWithSelectionOn(t *testing.T) {
	d, rec, _ := startSelectorRig(t, selectorTOML(""), []fake.Step{selectorAnswerStep("review", "fine")}, WithAuto())
	if !strings.Contains(d.strip(), "auto") {
		t.Errorf("strip %q lacks auto after --auto", d.strip())
	}
	d.typeLine("q")
	if r := submittedRequest(t, d, rec, 1); !r.Select {
		t.Error("the first submit after --auto carries no select")
	}
}

func TestAutoWithAnUnusableSelectorIsAcceptedAsFallbackOnly(t *testing.T) {
	// The selector shares the reviewer's probe record; without it the selector is not usable.
	u, _, _ := startSelectorRigWith(t, selectorTOML(""), nil, []enginetest.Option{enginetest.SkipProbe("reviewer")})
	u.app.Update(resizeMsg(160, 24))
	sel := selectorOf(u.app.state)
	if sel == nil || sel.Usable {
		t.Fatalf("selector status = %+v, want present and not usable", sel)
	}
	u.typeLine("/auto on")
	if u.app.state.Auto != autoOn {
		t.Errorf("/auto on was not accepted: %q", u.app.refusal)
	}
	if !strings.Contains(u.strip(), "auto (fallback only: ") {
		t.Errorf("strip %q lacks `auto (fallback only: <detail>)`", u.strip())
	}
}

// The status line's own forms, by the status the engine reported.
func TestAutoStatusItem(t *testing.T) {
	s := NewState()
	s.ConnState = ConnStateConnected
	s.Status = &wire.StatusReply{DefaultPreset: "review"}
	if autoItem(s) != "" {
		t.Error("auto item with no selector")
	}
	s.Status.Selector = &wire.SelectorStatus{Present: true, Usable: true}
	if autoItem(s) != "" {
		t.Error("auto item with selection off")
	}
	s.Auto = autoOn
	if got := autoItem(s); got != "auto" {
		t.Errorf("auto item = %q", got)
	}
	s.Status.Selector.Usable, s.Status.Selector.Detail = false, "no probe record\x1b[31m"
	if got := autoItem(s); !strings.HasPrefix(got, "auto (fallback only: no probe record") || strings.Contains(got, "\x1b") {
		t.Errorf("auto item = %q, want the detail as safe text", got)
	}
	s.Auto = autoOff
	if autoItem(s) != "" {
		t.Error("auto item after /auto off")
	}
	s.Auto = autoUnset
	s.Status.Selector.Default = true
	if autoItem(s) == "" {
		t.Error("no auto item with the roster's default on")
	}
}

// The auto item gives way before every other item of the line.
func TestAutoItemIsShedFirst(t *testing.T) {
	it := statusItems{preset: "review", auto: "auto", next: "next: solo", state: "idle"}
	full := fitStatusLine(it, 100)
	if !strings.HasPrefix(full, "review · auto · next: solo · idle") {
		t.Fatalf("line = %q, want auto beside the preset", full)
	}
	width := len("review · next: solo · idle") + 2 + len(keyHint)
	got := fitStatusLine(it, width)
	if strings.Contains(got, "auto") || !strings.Contains(got, "next: solo") {
		t.Errorf("at %d cells the line is %q, want auto shed and next kept", width, got)
	}
}

func selectingApp(t *testing.T) *App {
	a := chatApp(t)
	a.state.Status.Selector = &wire.SelectorStatus{Present: true, Usable: true}
	a.state.Auto = autoOn
	return a
}

// The reply to a selected submit puts the turn on screen at once, with the
// state selecting and no preset; the preset and the estimate arrive with the
// selection.
func TestSelectingTurnAppearsAtOnceAndTakesItsPresetFromTheSelection(t *testing.T) {
	a := selectingApp(t)
	a.convTurns = 0
	sub := submission{id: "s1", input: "hello", selected: true}
	a.state.Scope = nil
	a.Update(submitMsg{sub: sub, turnID: "t1", conversationID: "c1", state: wire.StateSelecting})
	if a.state.CurrentTurn != "t1" {
		t.Fatalf("current turn = %q", a.state.CurrentTurn)
	}
	if got := renderStrip(a.state, 120, chatNow, false); !strings.HasPrefix(got, "auto · selecting") {
		t.Errorf("strip while selecting = %q, want it to begin `auto · selecting`", got)
	}
	if ti := a.state.Turns["t1"]; ti.Preset != "" || ti.EstimatedTokens != 0 {
		t.Errorf("selecting turn has preset %q and estimate %d", ti.Preset, ti.EstimatedTokens)
	}

	sel := wire.ModeSelection{Preset: "review", By: "only_candidate", Offered: []string{"review"}, Excluded: []wire.ExcludedCandidate{}, Fallback: "review", Context: "input", ContextSent: "none"}
	a.state = apply(a.state, chatFrame(t, 1, wire.EventKindModeSelected, wire.EvModeSelected{TurnID: "t1", ModeSelection: sel}))
	a.state = apply(a.state, chatFrame(t, 2, wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: "t1", SubmissionID: "s1", ConversationID: "c1", Preset: "review", EstimatedTokens: 1234}))
	got := renderStrip(a.state, 120, chatNow, false)
	if !strings.HasPrefix(got, "review · auto · submitted") || !strings.Contains(got, "est. 1234") {
		t.Errorf("strip after the selection = %q, want the preset and the estimate", got)
	}
	if a.state.Turns["t1"].Selection == nil {
		t.Error("the selection record did not survive turn_submitted")
	}
}

// A turn that ends while selecting is a turn with no preset and no mode line.
func TestSelectingTurnThatIsCancelledHasNoModeLine(t *testing.T) {
	a := selectingApp(t)
	a.Update(submitMsg{sub: submission{id: "s1", input: "hello", selected: true}, turnID: "t1", conversationID: "c1", state: wire.StateSelecting})
	a.state = apply(a.state, chatFrame(t, 1, wire.EventKindTurnState, wire.EvTurnState{TurnID: "t1", State: "cancelled"}))
	view := ansi.Strip(strings.Join(chatView(a), "\n"))
	if strings.Contains(view, "mode:") {
		t.Errorf("a turn that was never selected shows a mode line:\n%s", view)
	}
}

func modeLineOf(t *testing.T, a *App, turn string) string {
	t.Helper()
	lines := chatView(a)
	for _, l := range lines {
		if s := ansi.Strip(l); strings.HasPrefix(strings.TrimLeft(s, " "), "mode: ") {
			return strings.TrimRight(s, " ")
		}
	}
	t.Fatalf("no mode line for %s:\n%s", turn, strings.Join(lines, "\n"))
	return ""
}

func TestModeLineInItsThreeForms(t *testing.T) {
	excluded := []wire.ExcludedCandidate{{Preset: "deliberate", Refusal: "over budget"}, {Preset: "solo", Refusal: "x"}}
	cases := []struct {
		name string
		sel  wire.ModeSelection
		want string
	}{
		{"selector", wire.ModeSelection{Preset: "review", By: "selector", ReasonSHA256: "refreason", Excluded: excluded}, "  mode: review · chosen by selector: a second look is enough · 2 not available"},
		{"only candidate", wire.ModeSelection{Preset: "review", By: "only_candidate"}, "  mode: review · only candidate"},
		{"fallback", wire.ModeSelection{Preset: "review", By: "fallback", Cause: "selector_unavailable:suspended", Excluded: excluded[:1]}, "  mode: review · fallback: selector_unavailable:suspended · 1 not available"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := chatApp(t)
			addTurn(a, "t1", 1, "approved", "q", "answer")
			approveBy(a, "t1", "rev")
			sel := c.sel
			ti := a.state.Turns["t1"]
			ti.Selection = &sel
			a.state.Turns["t1"] = ti
			a.content.Store(wire.ContentRef("refreason"), "a second look is enough", nil)
			lines := chatView(a)
			p := lineIndex(t, lines, "› q")
			if got := ansi.Strip(lines[p+1]); strings.TrimRight(got, " ") != c.want {
				t.Errorf("the line under the prompt = %q, want %q", got, c.want)
			}
		})
	}
}

func TestModeLineDrawsTheReasonAsSafeText(t *testing.T) {
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "q", "answer")
	approveBy(a, "t1", "rev")
	sel := wire.ModeSelection{Preset: "review", By: "selector", ReasonSHA256: "refreason"}
	ti := a.state.Turns["t1"]
	ti.Selection = &sel
	a.state.Turns["t1"] = ti
	a.content.Store(wire.ContentRef("refreason"), "choose\x1b[2Jsolo\x1b]0;title\x07", nil)
	view := strings.Join(chatView(a), "\n")
	line := modeLineOf(t, a, "t1")
	if strings.Contains(view, "\x1b[2J") || strings.Contains(view, "\x1b]0;") || strings.Contains(view, "\x07") {
		t.Errorf("the reason's escape sequence reached the screen: %q", line)
	}
	if !strings.Contains(line, "chosen by selector: choose") || !strings.Contains(line, "solo") {
		t.Errorf("mode line = %q", line)
	}
	// The visible replacement stands where the sequence was.
	if want := safeLine("choose\x1b[2Jsolo"); !strings.Contains(line, want) {
		t.Errorf("mode line %q lacks the replacement %q", line, want)
	}
}

func TestModeLineWaitsForTheReason(t *testing.T) {
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "q", "answer")
	sel := wire.ModeSelection{Preset: "review", By: "selector", ReasonSHA256: "slowreason"}
	ti := a.state.Turns["t1"]
	ti.Selection = &sel
	a.state.Turns["t1"] = ti
	if refs := chatRefs(a.state, a.chatIn()); !slices.Contains(refs, wire.ContentRef("slowreason")) {
		t.Errorf("chat refs %v do not include the reason's reference", refs)
	}
	if got := modeLineOf(t, a, "t1"); !strings.Contains(got, "loading") {
		t.Errorf("mode line = %q before the reason arrived", got)
	}
	a.content.Store(wire.ContentRef("slowreason"), "now here", nil)
	a.chatLaidOut, a.chatKeptValid = false, false
	if got := modeLineOf(t, a, "t1"); !strings.Contains(got, "chosen by selector: now here") {
		t.Errorf("mode line = %q after the reason arrived", got)
	}
}

func TestWhyListsOfferedAndExcludedCandidatesWithRefusals(t *testing.T) {
	tr := &wire.TurnReply{State: "approved", Selection: &wire.ModeSelection{
		Preset: "review", By: "fallback", Cause: "malformed", Fallback: "review", Context: "input", ContextSent: "input",
		Offered:  []string{"solo", "review"},
		Excluded: []wire.ExcludedCandidate{{Preset: "deliberate", Refusal: "budget:turn over\x1b[31m"}},
	}}
	got := strings.Join(whyLines("t1", tr, nil, turnToolResults{}), "\n")
	for _, want := range []string{"selection: review (fallback: malformed)", "offered: solo, review", "not available:", "deliberate: budget:turn over"} {
		if !strings.Contains(got, want) {
			t.Errorf("/why lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("/why carries an escape: %q", got)
	}
	if plain := strings.Join(whyLines("t1", &wire.TurnReply{State: "approved"}, nil, turnToolResults{}), "\n"); strings.Contains(plain, "offered") {
		t.Errorf("/why of a turn that was not selected names candidates:\n%s", plain)
	}
}

func TestParticipantsTabShowsTheSelector(t *testing.T) {
	a := chatApp(t)
	a.state.Status.Selector = &wire.SelectorStatus{Present: true, Usable: true, Endpoint: "local", Model: "llama3", State: "available", ReceivesSelectedInputs: true}
	got := renderParticipants(a.state, 100, 40, "", chatNow)
	for _, want := range []string{"selector: local/llama3: available", "receives the input of every selected turn at local"} {
		if !strings.Contains(got, want) {
			t.Errorf("participants tab lacks %q:\n%s", want, got)
		}
	}
	a.state.Status.Selector = nil
	if got := renderParticipants(a.state, 100, 40, "", chatNow); strings.Contains(got, "selector") {
		t.Errorf("participants tab names a selector the roster lacks:\n%s", got)
	}
}

func TestHelpListsAutoAndItsFlag(t *testing.T) {
	var found bool
	for _, l := range commandHelp {
		found = found || strings.HasPrefix(l, "/auto ")
	}
	if !found {
		t.Error("/help does not list /auto")
	}
	if _, ok := commands["auto"]; !ok {
		t.Error("/auto is not a command")
	}
	flags := strings.Join(HelpFlagLines(), "\n")
	if !strings.Contains(flags, "--auto") {
		t.Error("/help does not list --auto")
	}
}

// Against a real engine: the selector's choice is on screen under the prompt,
// with the reason fetched by its content reference.
func TestSelectedTurnShowsTheModeLineWithTheSelectorsReason(t *testing.T) {
	d, rec, _ := startSelectorRig(t, selectorTOML(""), []fake.Step{selectorAnswerStep("review", "a second look is enough")})
	d.typeLine("/auto on")
	d.typeLine("q")
	if r := submittedRequest(t, d, rec, 1); !r.Select {
		t.Fatal("the submit carries no select")
	}
	d.until("the mode line", func(view string) bool {
		return strings.Contains(ansi.Strip(view), "mode: review · chosen by selector: a second look is enough")
	})
	if ti := d.app.state.Turns[d.app.state.CurrentTurn]; ti.ID != "" && ti.Selection == nil {
		t.Error("the open turn has no selection record")
	}
}
