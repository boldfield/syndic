package engine_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The participants reply names, per preset, the deferred servers a participant
// holds a tool of (v13 delta, section 8). A preset that defers nothing of the
// participant's, or whose participant holds none, has no entry.
func TestParticipantsReplyNamesDeferredServersPerPreset(t *testing.T) {
	c := mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"}, referee: []fake.Step{allowReply()}}
	h, _, _, _ := mcpSolo(t, c, `mcp_describe|{"server":"docs","tool":"alpha"}`)
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]wire.MCPByIndex{}
	for _, p := range st.Participants {
		got[p.ID] = p.MCPByIndex
	}
	want := map[string][]wire.MCPByIndex{
		"author":   {{Preset: "mcpreview", Servers: []string{"docs"}}, {Preset: "mcpsolo", Servers: []string{"docs"}}},
		"reviewer": {{Preset: "mcpreview", Servers: []string{"docs"}}},
	}
	for id, w := range want {
		if !reflect.DeepEqual(got[id], w) {
			t.Errorf("%s mcp_by_index = %+v, want %+v", id, got[id], w)
		}
	}
	for id, g := range got {
		if _, ok := want[id]; !ok && len(g) != 0 {
			t.Errorf("%s mcp_by_index = %+v, want none", id, g)
		}
	}
}

// A preset whose deferred server the participant's own set holds no tool of
// has no entry for that participant, though another participant's set in the
// same preset does: the author's tools name only wiki, which is not deferred,
// while the reviewer's name docs.
func TestParticipantsReplyOmitsAPresetWhoseSetOfTheParticipantDefersNothing(t *testing.T) {
	roster := strings.Replace(mcpIndexRoster, `tools = ["mcp:docs/alpha"]
reviewer_tools = ["mcp:docs", "mcp:wiki"]
mcp_deferred = ["docs"]`, `tools = ["mcp:wiki"]
reviewer_tools = ["mcp:docs", "mcp:wiki"]
mcp_deferred = ["docs"]`, 1)
	if roster == mcpIndexRoster {
		t.Fatal("roster not changed")
	}
	c := mcpCallHarness{roster: roster, pin: []string{"docs", "wiki"}, referee: []fake.Step{allowReply()}}
	h, _, _, _ := mcpSolo(t, c, `mcp_describe|{"server":"docs","tool":"alpha"}`)
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]wire.MCPByIndex{}
	for _, p := range st.Participants {
		got[p.ID] = p.MCPByIndex
	}
	want := map[string][]wire.MCPByIndex{
		"author":   {{Preset: "mcpsolo", Servers: []string{"docs"}}},
		"reviewer": {{Preset: "mcpreview", Servers: []string{"docs"}}},
	}
	for id, w := range want {
		if !reflect.DeepEqual(got[id], w) {
			t.Errorf("%s mcp_by_index = %+v, want %+v", id, got[id], w)
		}
	}
}

// With nothing deferred the reply omits the member.
func TestParticipantsReplyOmitsMCPByIndexWhenNothingIsDeferred(t *testing.T) {
	roster := strings.ReplaceAll(mcpIndexRoster, `mcp_deferred = ["docs"]`, "")
	c := mcpCallHarness{roster: roster, pin: []string{"docs", "wiki"}, referee: []fake.Step{allowReply()}}
	h, _, _, _ := mcpSolo(t, c, `mcp_0_alpha|{"q":"x"}`)
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Participants {
		if len(p.MCPByIndex) != 0 {
			t.Errorf("%s mcp_by_index = %+v, want none", p.ID, p.MCPByIndex)
		}
	}
}

// One participant in two presets that defer different servers: each preset's
// entry names only the servers that preset defers (v13 delta, section 8).
func TestParticipantsReplyNamesDifferentDeferredServersOfEachPreset(t *testing.T) {
	roster := strings.Replace(mcpIndexRoster, `tools = ["mcp:docs/alpha"]
reviewer_tools = ["mcp:docs", "mcp:wiki"]
mcp_deferred = ["docs"]`, `tools = ["mcp:docs/alpha", "mcp:wiki"]
reviewer_tools = ["mcp:docs", "mcp:wiki"]
mcp_deferred = ["wiki"]`, 1)
	if roster == mcpIndexRoster {
		t.Fatal("roster not changed")
	}
	c := mcpCallHarness{roster: roster, pin: []string{"docs", "wiki"}, referee: []fake.Step{allowReply()}}
	h, _, _, _ := mcpSolo(t, c, `mcp_describe|{"server":"docs","tool":"alpha"}`)
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]wire.MCPByIndex{}
	for _, p := range st.Participants {
		got[p.ID] = p.MCPByIndex
	}
	want := map[string][]wire.MCPByIndex{
		"author":   {{Preset: "mcpreview", Servers: []string{"wiki"}}, {Preset: "mcpsolo", Servers: []string{"docs"}}},
		"reviewer": {{Preset: "mcpreview", Servers: []string{"wiki"}}},
	}
	for id, w := range want {
		if !reflect.DeepEqual(got[id], w) {
			t.Errorf("%s mcp_by_index = %+v, want %+v", id, got[id], w)
		}
	}
}

// The evidence events a client rebuilds a transcript from, read from the
// journal after a restart, carry the resolved record of a call by index, the
// call event it made and the describe with its result (v13 delta, section 8).
func TestEvidenceEventsOfCallsByIndexSurviveARestart(t *testing.T) {
	c := mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"}}
	h, _, turn, calls := mcpSolo(t, c,
		`mcp_call|{"server":"docs","tool":"alpha","arguments":{"q":"x"}}`,
		`mcp_describe|{"server":"docs","tool":"alpha"}`,
		`mcp_call|{"server":"nope","tool":"alpha"}`)
	// As the model received them, before the restart: the three results,
	// each the journaled call's under its own call's id.
	wantDeliveredAsJournaled(t, h, "the author's answer request", lastRequestOf(h, "author"), calls)
	restarted, _ := mcpCallHarness{roster: mcpIndexRoster, pin: []string{"docs", "wiki"}, prev: h}.start(t)
	type body struct {
		CallID    string `json:"call_id"`
		AttemptID string `json:"attempt_id"`
		Name      string `json:"name"`
		Server    string `json:"server"`
		Tool      string `json:"tool"`
		ByIndex   bool   `json:"by_index"`
		SHA256    string `json:"sha256"`
		ErrorCode string `json:"error_code"`
	}
	var kinds []string
	accepted := map[string]body{}
	var resolved, mcpEvents, results []body
	for _, ev := range evidenceOf(t, restarted, turn, 3) {
		var b body
		if err := json.Unmarshal(ev.Data, &b); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, ev.Kind)
		switch ev.Kind {
		case wire.EventKindToolCallAccepted:
			accepted[b.CallID] = b
		case wire.EventKindToolCallResolved:
			resolved = append(resolved, b)
		case wire.EventKindMCPCall:
			mcpEvents = append(mcpEvents, b)
		case wire.EventKindToolResult:
			results = append(results, b)
		}
	}
	if len(resolved) != 1 || !resolved[0].ByIndex || resolved[0].Server != "docs" || resolved[0].Tool != "alpha" {
		t.Fatalf("resolved records %+v among %v, want the one call of docs/alpha by index", resolved, kinds)
	}
	call := accepted[resolved[0].CallID]
	if call.Name != "mcp_call" {
		t.Fatalf("the resolved record names %+v, want an accepted mcp_call", call)
	}
	// The call by index makes its own call event of the same attempt, server
	// and tool, which the transcript pairs with the record by order.
	if len(mcpEvents) != 1 || mcpEvents[0].AttemptID != call.AttemptID || mcpEvents[0].Server != "docs" || mcpEvents[0].Tool != "alpha" || mcpEvents[0].CallID == call.CallID {
		t.Fatalf("mcp_call events %+v for the call %+v", mcpEvents, call)
	}
	// The describe's result is the definition, by hash.
	var described, unresolved bool
	for _, r := range results {
		switch accepted[r.CallID].Name {
		case "mcp_describe":
			def, err := restarted.Store.Content(r.SHA256)
			if err != nil || !strings.Contains(string(def), `"name":"alpha"`) {
				t.Fatalf("describe result %+v content %q, %v", r, def, err)
			}
			described = true
		case "mcp_call":
			if r.CallID != resolved[0].CallID {
				unresolved = r.ErrorCode == "mcp_not_offered"
			}
		}
	}
	if !described || !unresolved {
		t.Fatalf("describe %v, unresolved call %v among %+v", described, unresolved, results)
	}
}
