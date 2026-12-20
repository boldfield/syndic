package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

// v27 delta, section 9, line 21: the line of a web call whose result event
// carries canary_public says canary: public; a call without the member, as an
// engine without the feature journals it, shows nothing new.
func TestToolLineCarriesCanaryPublic(t *testing.T) {
	for _, tc := range []struct {
		name   string
		member map[string]any
		want   bool
	}{
		{"with the member", map[string]any{"canary_public": true}, true},
		{"without it", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewState()
			s = applyEvidence(s, "t1", 1, wire.EventKindToolCallAccepted, evBody(map[string]any{
				"call_id": "c1", "attempt_id": "at1", "participant": "alice", "name": "web_fetch", "class": "none"}))
			body := map[string]any{"call_id": "c1", "result_id": "r1", "status": "executed", "byte_len": 9}
			for k, v := range tc.member {
				body[k] = v
			}
			s = applyEvidence(s, "t1", 2, wire.EventKindToolResult, evBody(body))
			for _, showAllow := range []bool{false, true} {
				line := toolLine(s, s.ToolCalls["c1"], showAllow)
				if got := strings.Contains(line, "canary: public"); got != tc.want {
					t.Errorf("line %q: canary: public = %v, want %v", line, got, tc.want)
				}
			}
		})
	}
}
