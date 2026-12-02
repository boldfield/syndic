package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

func inline(text string) *wire.BoundedContent {
	return &wire.BoundedContent{Text: text, SHA256: sum(text), ByteLen: int64(len(text))}
}

// effectRig is an approved turn t1 with two staged effects and no change set,
// against a fake engine, and a participants reply that names the server.
func effectRig(t *testing.T, e *applyEngine, state string) *App {
	t.Helper()
	asciiProfile(t)
	a := chatApp(t)
	a.terminalCapabilities.Color = false
	a.height = 60
	a.cl = dialApplyEngine(t, e)
	a.state.Status.MCPServers = []wire.MCPServerStatus{{Name: "tracker", Transport: "http", URL: "https://tracker.example/mcp"}}
	addTurn(a, "t1", 1, "approved", "q", "answer")
	ti := a.state.Turns["t1"]
	ti.EffectsState = state
	ti.Effects = []wire.EffectResult{
		{EffectID: "ef1", Server: "tracker", Tool: "create_issue", State: "pending", Arguments: inline("{\"title\":\"x\x1b[31m\"}")},
		{EffectID: "ef2", Server: "tracker", Tool: "close_issue", State: "pending", Arguments: inline(`{"id":7}`)},
	}
	a.state.Turns["t1"] = ti
	return a
}

// openEffectApply runs /apply on a turn that has no change set, so there is no
// base check to finish.
func openEffectApply(t *testing.T, a *App) {
	t.Helper()
	typeRunes(a, "/apply")
	press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.applyForm == nil {
		t.Fatalf("/apply opened no form; refusal %q", a.refusal)
	}
}

func TestEffectOnlyTurnShowsChangesTabWithEffects(t *testing.T) {
	a := effectRig(t, &applyEngine{}, "appliable")
	if !strings.Contains(a.tabBar(), "changes") {
		t.Fatalf("no changes tab for a turn with effects: %q", a.tabBar())
	}
	ti := a.state.Turns["t1"]
	ti.State = "overridden"
	ti.EffectsState = "stopped"
	ti.Effects[0].State, ti.Effects[0].Result = "done", inline("created 12")
	ti.Effects[1].State, ti.Effects[1].Result = "failed", inline("boom")
	a.state.Turns["t1"] = ti
	got := strings.Join(changesLines(a.state, "t1", a.changesIn()), "\n")
	for _, want := range []string{
		"effects: stopped", "staged effects were not approved", "e1 tracker.create_issue: done",
		"https://tracker.example/mcp", `{"title":"x\x1b[31m"}`, "created 12",
		"e2 tracker.close_issue: failed", "a reported failure does not show that nothing happened", "boom",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("changes tab lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("raw escape in the changes tab: %q", got)
	}
}

func TestEffectFormNotNowAndEscSendNothing(t *testing.T) {
	for _, k := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("n")}, {Type: tea.KeyEsc}} {
		e := &applyEngine{}
		a := effectRig(t, e, "appliable")
		openEffectApply(t, a)
		v := a.View()
		for _, want := range []string{"Apply the effects of turn t1?", "server: tracker · https://tracker.example/mcp", "tool: create_issue", `"id":7`} {
			if !strings.Contains(v, want) {
				t.Errorf("form lacks %q:\n%s", want, v)
			}
		}
		press(a, k)
		if a.applyForm != nil {
			t.Errorf("key %v left the form open", k)
		}
		if ap, di := e.sent(); len(ap)+len(di) != 0 {
			t.Errorf("key %v sent apply %v discard %v", k, ap, di)
		}
	}
}

func TestEffectFormApplySendsOnce(t *testing.T) {
	e := &applyEngine{state: "applied"}
	a := effectRig(t, e, "appliable")
	openEffectApply(t, a)
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
	if ap, di := e.sent(); len(ap) != 1 || len(di) != 0 {
		t.Errorf("apply %v discard %v, want one apply", ap, di)
	}
}

func TestStoppedEffectFormOffersContinueDiscardTheRestAndNotNow(t *testing.T) {
	e := &applyEngine{}
	a := effectRig(t, e, "stopped")
	ti := a.state.Turns["t1"]
	ti.Effects[0].State = "done"
	ti.Effects[1].State = "failed"
	a.state.Turns["t1"] = ti
	openEffectApply(t, a)
	v := a.View()
	for _, want := range []string{"stopped at e2 tracker.close_issue: failed", "Continue with the next", "Discard the rest", "Not now"} {
		if !strings.Contains(v, want) {
			t.Errorf("stopped form lacks %q:\n%s", want, v)
		}
	}
	// Apply is not a choice of a stopped set.
	press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if ap, _ := e.sent(); len(ap) != 0 {
		t.Fatalf("a on a stopped set sent %v", ap)
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")}))
	e.mu.Lock()
	got := append([]string(nil), e.continues...)
	e.mu.Unlock()
	if len(got) != 1 || got[0] != "ef2" {
		t.Errorf("continue_after = %v, want [ef2]", got)
	}
}

func TestStoppedEffectFormNotNowSendsNothing(t *testing.T) {
	e := &applyEngine{}
	a := effectRig(t, e, "stopped")
	ti := a.state.Turns["t1"]
	ti.Effects[0].State = "skipped"
	a.state.Turns["t1"] = ti
	openEffectApply(t, a)
	press(a, tea.KeyMsg{Type: tea.KeyEsc})
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Errorf("esc sent apply %v discard %v", ap, di)
	}
}

func TestMCPCallShownUnderTheProgressLineAndStagedEffects(t *testing.T) {
	a := effectRig(t, &applyEngine{}, "appliable")
	ti := a.state.Turns["t1"]
	ti.State = "reviewers_dispatched"
	ti.Effects = nil // the engine creates the effect set only when the turn ends
	a.state.Turns["t1"] = ti
	a.state.Attempts["at1"] = AttemptInfo{ID: "at1", TurnID: "t1", Participant: "alice", Phase: "author"}
	a.state.Status.MCPServers[0].Classes = map[string]string{"create_issue": "effect", "search": "read"}
	body := func(v map[string]any) json.RawMessage { b, _ := json.Marshal(v); return b }
	s := applyEvidence(a.state, "t1", 1, wire.EventKindMCPCall, body(map[string]any{
		"call_id": "c1", "attempt_id": "at1", "participant": "alice", "server": "tracker", "tool": "search", "referee_decision": "allow"}))
	if got := strings.Join(toolProgressLines(s, "t1", 0), "\n"); !strings.Contains(got, "tracker.search running · referee: allow") {
		t.Errorf("call in flight:\n%s", got)
	}
	s = applyEvidence(s, "t1", 2, wire.EventKindMCPResult, body(map[string]any{"call_id": "c1", "state": "result", "byte_len": 9}))
	// The read call's ordinary tool-call pair is journaled too, beside its mcp_call pair.
	s = applyEvidence(s, "t1", 21, wire.EventKindToolCallAccepted, body(map[string]any{
		"call_id": "c0", "attempt_id": "at1", "participant": "alice", "name": "mcp_1_search", "class": "none"}))
	s = applyEvidence(s, "t1", 22, wire.EventKindToolResult, body(map[string]any{"call_id": "c0", "result_id": "r0", "status": "executed", "byte_len": 9}))
	// The author stages an effect: only the ordinary tool events are journaled.
	s = applyEvidence(s, "t1", 3, wire.EventKindToolCallAccepted, body(map[string]any{
		"call_id": "c2", "attempt_id": "at1", "participant": "alice", "name": "mcp_1_create_issue", "class": "none"}))
	s = applyEvidence(s, "t1", 4, wire.EventKindToolResult, body(map[string]any{"call_id": "c2", "result_id": "r2", "status": "executed", "byte_len": 20}))
	got := strings.Join(toolProgressLines(s, "t1", 0), "\n")
	for _, want := range []string{"tracker.search ok · referee: allow", "staged e1 tracker.create_issue"} {
		if !strings.Contains(got, want) {
			t.Errorf("progress lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "staged e1 search") || strings.Contains(got, "staged e2") || strings.Contains(got, "mcp_1_search") {
		t.Errorf("read call shown as a staging:\n%s", got)
	}
	if strings.Contains(got, "mcp_1_create_issue") {
		t.Errorf("staging call shown as a generic tool line:\n%s", got)
	}
	s = applyEvidence(s, "t1", 5, wire.EventKindMCPAbandoned, body(map[string]any{"call_id": "c1", "cause": "timeout"}))
	if got := strings.Join(toolProgressLines(s, "t1", 0), "\n"); !strings.Contains(got, "abandoned: timeout") {
		t.Errorf("abandoned call:\n%s", got)
	}
}

func TestOverrideOfTurnWithStagedEffectsSaysTheyWereNotApproved(t *testing.T) {
	a := effectRig(t, &applyEngine{}, "appliable")
	ti := a.state.Turns["t1"]
	ti.State = "overridden"
	a.state.Turns["t1"] = ti
	a.state.TurnState["t1"] = "overridden"
	a.overrideReasons["t1"] = "good enough"
	v := flat(a.View())
	if !strings.Contains(v, "HUMAN OVERRIDE: good enough") || !strings.Contains(v, "staged effects were not approved: e1 tracker.create_issue") {
		t.Errorf("override view:\n%s", v)
	}
}
