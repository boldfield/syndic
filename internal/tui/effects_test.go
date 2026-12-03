package tui

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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

// Addendum 3 section 1: the changes tab exists only while a turn of the scope
// has a change set, so a turn with effects alone has none; its effects are
// shown by the apply form.
func TestEffectOnlyTurnHasNoChangesTabAndFormShowsEffects(t *testing.T) {
	a := effectRig(t, &applyEngine{}, "appliable")
	if strings.Contains(a.tabBar(), "changes") {
		t.Fatalf("changes tab for a turn with effects only: %q", a.tabBar())
	}
	openEffectApply(t, a)
	v := a.View()
	for _, want := range []string{"tracker", "create_issue", "close_issue"} {
		if !strings.Contains(v, want) {
			t.Errorf("form lacks %q:\n%s", want, v)
		}
	}
}

// A turn with a change set and effects shows the effect set under its expanded
// entry (v9 delta): each effect with its server, URL, arguments, state and
// result, and the failed-effect line; every byte goes through safe text.
func TestEffectSetShowsUnderExpandedEntry(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{80, 24}, {40, 24}} {
		a := effectRig(t, &applyEngine{}, "stopped")
		a.width, a.height = sz.w, sz.h
		cs := listEntry(a, "t2", 2, "x", "applied", "applied")
		ti := a.state.Turns["t2"]
		ti.State = "overridden"
		ti.EffectsState = "stopped"
		ti.Effects = []wire.EffectResult{
			{EffectID: "ef1", Server: "tracker", Tool: "create_issue", State: "done", Arguments: inline("{\"title\":\"x\\x1b[31m\"}"), Result: inline("created 12")},
			{EffectID: "ef2", Server: "tracker", Tool: "close_issue", State: "failed", Arguments: inline(`{"id":7}`), Result: inline("boom")},
		}
		a.state.Turns["t2"] = ti
		goTab(t, a, tabChanges)
		if strings.Contains(strings.Join(changesPlainRows(a), "\n"), "created 12") {
			t.Fatalf("%dx%d: a collapsed entry draws its effects", sz.w, sz.h)
		}
		a.toggleExpanded(cs.ID)
		rows := changesPlainRows(a)
		got := regexp.MustCompile(`\n *↳ `).ReplaceAllString(strings.Join(rows, "\n"), "")
		for _, want := range []string{
			"    effects: stopped", "staged effects were not approved", "e1 tracker.create_issue: done",
			"https://tracker.example/mcp", "created 12",
			"e2 tracker.close_issue: failed", "a reported failure does not show that nothing happened", "boom",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%dx%d: changes tab lacks %q:\n%s", sz.w, sz.h, want, got)
			}
		}
		for _, r := range rows {
			if ansi.StringWidth(r) > sz.w {
				t.Errorf("%dx%d: row %q is wider", sz.w, sz.h, r)
			}
			columnsZeroToTwo(t, "effects", r)
		}
		if strings.Contains(strings.Join(a.changesRows(), "\n"), "\x1b") {
			t.Errorf("%dx%d: raw escape in the changes tab", sz.w, sz.h)
		}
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

// progressRig is turn t1 still under review, with author alice's attempt at1
// and a participants reply that classes tracker's tools.
func progressRig(t *testing.T) *App {
	t.Helper()
	a := effectRig(t, &applyEngine{}, "appliable")
	ti := a.state.Turns["t1"]
	ti.State = "reviewers_dispatched"
	ti.Effects, ti.EffectsState = nil, "" // the engine creates the effect set only when the turn ends
	a.state.Turns["t1"] = ti
	a.state.TurnState["t1"] = "reviewers_dispatched"
	a.state.Attempts["at1"] = AttemptInfo{ID: "at1", TurnID: "t1", Participant: "alice", Phase: "author"}
	a.state.Status.MCPServers[0].Classes = map[string]string{"create_issue": "effect", "close_issue": "effect", "search": "read"}
	return a
}

func evBody(v map[string]any) json.RawMessage { b, _ := json.Marshal(v); return b }

// authorCall is the ordinary tool-call pair the engine journals for every call
// the author makes under a provider name, read or staging.
func authorCall(s State, seq int64, id, name string) State {
	s = applyEvidence(s, "t1", seq, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": id, "attempt_id": "at1", "participant": "alice", "name": name, "class": "none"}))
	return applyEvidence(s, "t1", seq+1, wire.EventKindToolResult, evBody(map[string]any{
		"call_id": id, "result_id": "r" + id, "status": "executed", "byte_len": 9, "sha256": sum("out " + id)}))
}

func TestMCPCallShownUnderTheProgressLineAndStagedEffects(t *testing.T) {
	a := progressRig(t)
	// A read call, as the engine journals it: the tool call is accepted, the
	// MCP call is recorded under an id of its own and answered, then the tool
	// call's result is recorded.
	s := applyEvidence(a.state, "t1", 1, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": "tc1", "attempt_id": "at1", "participant": "alice", "name": "mcp_2_search", "class": "none"}))
	s = applyEvidence(s, "t1", 2, wire.EventKindMCPCall, evBody(map[string]any{
		"call_id": "m1", "attempt_id": "at1", "participant": "alice", "server": "tracker", "tool": "search", "referee_decision": "allow"}))
	if got := strings.Join(toolProgressLines(s, "t1", 0), "\n"); !strings.Contains(got, "tracker.search running · referee: allow") {
		t.Errorf("call in flight:\n%s", got)
	}
	s = applyEvidence(s, "t1", 3, wire.EventKindMCPResult, evBody(map[string]any{"call_id": "m1", "state": "result", "byte_len": 9}))
	s = applyEvidence(s, "t1", 4, wire.EventKindToolResult, evBody(map[string]any{"call_id": "tc1", "result_id": "r1", "status": "executed", "byte_len": 9}))
	// Two stagings: only the ordinary tool events are journaled for each.
	s = authorCall(s, 5, "tc2", "mcp_1_create_issue")
	s = authorCall(s, 7, "tc3", "mcp_0_close_issue")
	a.state = s
	got := strings.Join(toolProgressLines(s, "t1", 0), "\n")
	order := []string{"tracker.search ok · referee: allow", "staged e1 tracker.create_issue", "staged e2 tracker.close_issue"}
	at := -1
	for _, want := range order {
		i := strings.Index(got, want)
		if i < 0 || i < at {
			t.Errorf("progress lacks %q in order:\n%s", want, got)
		}
		at = i
	}
	for _, bad := range []string{"staged e1 search", "staged e3", "mcp_2_search", "mcp_1_create_issue", "mcp_0_close_issue"} {
		if strings.Contains(got, bad) {
			t.Errorf("progress shows %q:\n%s", bad, got)
		}
	}
	if v := flat(a.View()); !strings.Contains(v, "staged e1 tracker.create_issue") || !strings.Contains(v, "author tracker.search ok") {
		t.Errorf("view lacks the progress lines:\n%s", v)
	}
	s = applyEvidence(s, "t1", 9, wire.EventKindMCPAbandoned, evBody(map[string]any{"call_id": "m1", "cause": "timeout"}))
	if got := strings.Join(toolProgressLines(s, "t1", 0), "\n"); !strings.Contains(got, "abandoned: timeout") {
		t.Errorf("abandoned call:\n%s", got)
	}
}

func TestStagedEffectTakesTheEngineAnswersIDAndHidesARemovedOne(t *testing.T) {
	a := progressRig(t)
	s := authorCall(a.state, 1, "tc1", "mcp_1_create_issue")
	s = authorCall(s, 3, "tc2", "mcp_0_close_issue")
	s = applyEvidence(s, "t1", 5, wire.EventKindToolCallAccepted, evBody(map[string]any{
		"call_id": "tc3", "attempt_id": "at1", "participant": "alice", "name": "unstage_effect", "class": "none"}))
	s = applyEvidence(s, "t1", 6, wire.EventKindToolResult, evBody(map[string]any{"call_id": "tc3", "result_id": "r3", "status": "executed"}))
	c := s.ToolCalls["tc3"]
	c.Target = "e1"
	s.ToolCalls["tc3"] = c
	// The engine's answer names the id; it is what the line shows.
	c = s.ToolCalls["tc2"]
	c.Output, c.OutputLoaded = "Staged as e7. Nothing was sent.", true
	s.ToolCalls["tc2"] = c
	got := strings.Join(toolProgressLines(s, "t1", 0), "\n")
	if !strings.Contains(got, "staged e7 tracker.close_issue") {
		t.Errorf("progress lacks the engine's id:\n%s", got)
	}
	if strings.Contains(got, "create_issue") {
		t.Errorf("removed staging still shown:\n%s", got)
	}
}

func TestProviderCallWithoutParticipantsReplyKeepsItsToolLineUnlessStaged(t *testing.T) {
	a := progressRig(t)
	s := authorCall(a.state, 1, "tc1", "mcp_2_search")
	s = authorCall(s, 3, "tc2", "mcp_1_create_issue")
	s.Status = nil
	got := strings.Join(toolProgressLines(s, "t1", 0), "\n")
	if !strings.Contains(got, "mcp_2_search") || !strings.Contains(got, "mcp_1_create_issue") || strings.Contains(got, "staged") {
		t.Errorf("unplaced calls:\n%s", got)
	}
	c := s.ToolCalls["tc2"]
	c.Output, c.OutputLoaded = "Staged as e1. Nothing was sent.", true
	s.ToolCalls["tc2"] = c
	if got := strings.Join(toolProgressLines(s, "t1", 0), "\n"); !strings.Contains(got, "staged e1 create_issue") {
		t.Errorf("staging the engine answered is not shown:\n%s", got)
	}
}

// TestStagedEffectsAreNamedThroughTheRecordedProviderNames has two servers that
// share tool names, so a provider name's suffix cannot place a call; the events
// are the ones the stream carries, starting with the turn's provider names.
func TestStagedEffectsAreNamedThroughTheRecordedProviderNames(t *testing.T) {
	a := progressRig(t)
	a.state.Status.MCPServers = []wire.MCPServerStatus{
		{Name: "github", Transport: "http", URL: "https://github.example/mcp", Classes: map[string]string{"create_issue": "effect", "search": "read"}},
		{Name: "jira", Transport: "http", URL: "https://jira.example/mcp", Classes: map[string]string{"create_issue": "effect", "search": "effect"}},
	}
	ev := func(s State, seq int64, kind string, body map[string]any) State {
		return apply(s, wire.Frame{Type: "event", Seq: seq, Kind: kind, Body: evBody(body)})
	}
	call := func(s State, seq int64, id, name string) State {
		s = ev(s, seq, wire.EventKindToolCallAccepted, map[string]any{
			"call_id": id, "attempt_id": "at1", "participant": "alice", "name": name, "class": "none"})
		return ev(s, seq+1, wire.EventKindToolResult, map[string]any{
			"call_id": id, "result_id": "r" + id, "status": "executed", "byte_len": 9})
	}
	s := ev(a.state, 1, eventKindMCPProviderNames, map[string]any{"participant": "alice", "names": []map[string]any{
		{"index": 0, "name": "mcp_0_create_issue", "server": "github", "tool": "create_issue"},
		{"index": 1, "name": "mcp_1_search", "server": "github", "tool": "search"},
		{"index": 2, "name": "mcp_2_create_issue", "server": "jira", "tool": "create_issue"},
		{"index": 3, "name": "mcp_3_search", "server": "jira", "tool": "search"},
	}})
	s = call(s, 2, "tc1", "mcp_0_create_issue")
	// A read call: its tool call, and the MCP call under an id of its own.
	s = ev(s, 4, wire.EventKindToolCallAccepted, map[string]any{
		"call_id": "tc2", "attempt_id": "at1", "participant": "alice", "name": "mcp_1_search", "class": "none"})
	s = ev(s, 5, wire.EventKindMCPCall, map[string]any{
		"call_id": "m1", "attempt_id": "at1", "participant": "alice", "server": "github", "tool": "search", "referee_decision": "allow"})
	s = ev(s, 6, wire.EventKindMCPResult, map[string]any{"call_id": "m1", "state": "result", "byte_len": 9})
	s = ev(s, 7, wire.EventKindToolResult, map[string]any{"call_id": "tc2", "result_id": "rtc2", "status": "executed", "byte_len": 9})
	s = call(s, 8, "tc3", "mcp_3_search")
	s = call(s, 10, "tc4", "mcp_2_create_issue")
	a.state = s
	got := strings.Join(toolProgressLines(s, "t1", 0), "\n")
	order := []string{"staged e1 github.create_issue", "github.search ok · referee: allow", "staged e2 jira.search", "staged e3 jira.create_issue"}
	at := -1
	for _, want := range order {
		i := strings.Index(got, want)
		if i < 0 || i < at {
			t.Errorf("progress lacks %q in order:\n%s", want, got)
		}
		at = i
	}
	for _, bad := range []string{"staged e4", "mcp_", "staged e1 create_issue"} {
		if strings.Contains(got, bad) {
			t.Errorf("progress shows %q:\n%s", bad, got)
		}
	}
	if v := flat(a.View()); !strings.Contains(v, "staged e2 jira.search") || !strings.Contains(v, "staged e3 jira.create_issue") {
		t.Errorf("view lacks the staged lines:\n%s", v)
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
