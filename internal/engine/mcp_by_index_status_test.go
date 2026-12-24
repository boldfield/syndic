package engine_test

import (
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
