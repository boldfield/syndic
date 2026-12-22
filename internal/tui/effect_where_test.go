package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/x/ansi"
)

// statusFor is a participants reply for a roster with the given sandbox and
// key, with one local server of each instance and one remote server.
func statusFor(rosterNone, key bool) *wire.StatusReply {
	ex := &wire.ExecStatus{Offered: true, Participants: []string{"auth"}, ConversationOptOut: key}
	if rosterNone {
		ex.OptOut = sandbox.NoneNotice
		ex.ConversationOptOut = false
	}
	line := ""
	if rosterNone {
		line = "unconfined"
	}
	return &wire.StatusReply{Exec: ex, MCPServers: []wire.MCPServerStatus{
		{Name: "tsrv", Transport: "stdio", Command: "t", Instance: "turn", UnconfinedLine: line},
		{Name: "rsrv", Transport: "stdio", Command: "r", Instance: "run", UnconfinedLine: line},
		{Name: "web", Transport: "http", URL: "https://x.test/mcp"},
	}}
}

func whereOf(t *testing.T, st *wire.StatusReply, sandboxState, server string) string {
	return whereOfRule(t, st, sandboxState, server, "")
}

// whereOfRule is whereOf for an effect the turn reply carries check_rule for.
func whereOfRule(t *testing.T, st *wire.StatusReply, sandboxState, server, rule string) string {
	t.Helper()
	s := NewState()
	s.Status = st
	ti := TurnInfo{ID: "t1", Sandbox: sandboxState, EffectsState: "appliable",
		Effects: []wire.EffectResult{{EffectID: "e1", Server: server, Tool: "do", State: "pending", CheckRule: rule}}}
	return effectWhereLine(s, ti, ti.Effects[0])
}

func TestEffectWhereFourCasesAndRules(t *testing.T) {
	cases := []struct {
		name       string
		rosterNone bool
		key        bool
		state      string
		server     string
		rule       string
		want       string
	}{
		{"apply process confined", false, false, "", "tsrv", "", "started for this apply, confined"},
		{"apply process unconfined", false, true, "none", "tsrv", "", "started for this apply, unconfined"},
		{"run instance confined", false, false, "", "rsrv", "", "shared run instance, confined"},
		{"run instance unconfined", true, false, "", "rsrv", "", "shared run instance, unconfined"},
		{"opt-out not permitted", false, false, "none", "tsrv", "sandbox_opt_out_not_permitted", "will not be made: sandbox_opt_out_not_permitted"},
		{"sandbox not available", true, false, "", "tsrv", "sandbox_not_available", "will not be made: sandbox_not_available"},
		{"state unknown", false, true, "unknown", "tsrv", "sandbox_state_unknown", "will not be made: sandbox_state_unknown"},
		{"state unknown run", false, true, "unknown", "rsrv", "sandbox_state_unknown", "will not be made: sandbox_state_unknown"},
		{"none, roster none", true, false, "none", "tsrv", "", "started for this apply, unconfined"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := whereOfRule(t, statusFor(c.rosterNone, c.key), c.state, c.server, c.rule)
			if !strings.Contains(got, c.want) {
				t.Fatalf("line %q lacks %q", got, c.want)
			}
			if strings.Contains(got, "will not be made") {
				return
			}
			if !strings.HasPrefix(got, "if the call is made") {
				t.Errorf("line %q is not conditional", got)
			}
		})
	}
}

func TestEffectWhereRemoteAsItWas(t *testing.T) {
	if got := whereOf(t, statusFor(false, false), "", "web"); got != "" {
		t.Errorf("remote server effect got a line: %q", got)
	}
}

func TestApplyQuestionNeverSaysCallWillBeMade(t *testing.T) {
	for _, rosterNone := range []bool{false, true} {
		for _, key := range []bool{false, true} {
			for _, state := range []string{"", "none", "unknown"} {
				for _, server := range []string{"tsrv", "rsrv", "web"} {
					s := NewState()
					s.Status = statusFor(rosterNone, key)
					ti := TurnInfo{ID: "t1", Sandbox: state, EffectsState: "appliable",
						Effects: []wire.EffectResult{{EffectID: "e1", Server: server, Tool: "do", State: "pending"}}}
					out := strings.ToLower(strings.Join(effectsFormLines(s, ti, changesInput{}), "\n"))
					out = strings.ReplaceAll(out, "if the call is made", "")
					for _, bad := range []string{"the call will be made", "will be sent", "will be called", "the call is made", "will go to"} {
						if strings.Contains(out, bad) {
							t.Errorf("roster none=%v key=%v state=%q server=%s: unconditional %q in:\n%s", rosterNone, key, state, server, bad, out)
						}
					}
				}
			}
		}
	}
}

func TestEffectsFormShowsWhereLine(t *testing.T) {
	s := NewState()
	s.Status = statusFor(false, true)
	ti := TurnInfo{ID: "t1", Sandbox: "none", EffectsState: "appliable",
		Effects: []wire.EffectResult{{EffectID: "e1", Server: "tsrv", Tool: "do", State: "pending"}}}
	out := strings.Join(effectsFormLines(s, ti, changesInput{}), "\n")
	if !strings.Contains(out, "if the call is made, it goes to a process started for this apply, unconfined") {
		t.Errorf("form lacks the destination:\n%s", out)
	}
}

// An MCP-only roster (no preset grants exec) under sandbox = "none" has no
// exec opt-out line; the server's own unconfined line carries the setting.
func TestEffectWhereMCPOnlyRosterNone(t *testing.T) {
	st := &wire.StatusReply{Exec: &wire.ExecStatus{}, MCPServers: []wire.MCPServerStatus{
		{Name: "tsrv", Transport: "stdio", Instance: "turn", UnconfinedLine: "u"},
		{Name: "rsrv", Transport: "stdio", Instance: "run", UnconfinedLine: "u"},
	}}
	if got := whereOf(t, st, "none", "rsrv"); !strings.Contains(got, "shared run instance, unconfined") {
		t.Errorf("run, none: %q", got)
	}
	if got := whereOf(t, st, "none", "tsrv"); !strings.Contains(got, "started for this apply, unconfined") {
		t.Errorf("turn, none: %q", got)
	}
	if got := whereOfRule(t, st, "", "tsrv", "sandbox_not_available"); !strings.Contains(got, "sandbox_not_available") {
		t.Errorf("turn, required: %q", got)
	}
}

func TestParticipantsShowV7LineForUnsandboxedTurn(t *testing.T) {
	asciiProfile(t)
	build := func(unsandboxed string) State {
		s := NewState()
		s.Status = statusFor(false, true)
		s.Status.Exec.Unsandboxed = []wire.UnsandboxedTurn{{ConversationID: "c1", TurnID: "t1", Line: sandbox.NoneNotice,
			MCPLines: []string{`mcp server "tsrv": ` + sandbox.NoneNotice}}}
		s.Status.Exec.OptOutLine = "standing instructions and syndic's state are not protected from an unsandboxed conversation"
		s.Participants = map[string]ParticipantInfo{"auth": {ID: "auth", State: "idle", Pool: "default", EligibleRoles: []string{"author"}}}
		s.UnsandboxedTurn = unsandboxed
		return s
	}
	out := renderParticipants(build("t1"), 100, 40, "auth", time.Time{})
	if got := strings.Count(out, sandbox.NoneNotice); got != 2 {
		t.Errorf("v7 line shown %d times, want 2 (participant and turn server):\n%s", got, out)
	}
	if !strings.Contains(out, "standing instructions and syndic's state are not protected") {
		t.Errorf("roster line missing:\n%s", out)
	}
	out = renderParticipants(build(""), 100, 40, "auth", time.Time{})
	if strings.Contains(out, sandbox.NoneNotice) {
		t.Errorf("sandboxed conversation shows v7's line:\n%s", out)
	}
}

// The rule rides the turn reply with the effect: through the wire form and
// MergeTurn the apply question names sandbox_policy_changed for an effect of a
// run-instance server of a turn from before the migration, which the engine
// decides (TestEffectCheckRulesAreTheRulesTheApplyChecksWith).
func TestApplyQuestionNamesTheRuleTheTurnReplyCarries(t *testing.T) {
	reply := wire.TurnReply{State: "approved", Sandbox: "none", Effects: []wire.EffectResult{
		{EffectID: "e1", Server: "rsrv", Tool: "do", State: "pending", CheckRule: "sandbox_policy_changed"},
		{EffectID: "e2", Server: "rsrv", Tool: "do", State: "pending"},
	}}
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var back wire.TurnReply
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	s := NewState()
	s.Status = statusFor(false, false)
	s = MergeTurn(s, "t1", &back, time.Time{})
	out := strings.Join(effectsFormLines(s, s.Turns["t1"], changesInput{}), "\n")
	if !strings.Contains(out, "the call will not be made: sandbox_policy_changed") {
		t.Errorf("rule missing:\n%s", out)
	}
	if !strings.Contains(out, "if the call is made, it goes to the shared run instance, confined") {
		t.Errorf("destination of the unchecked effect missing:\n%s", out)
	}
}

// The open conversation's open turn recorded none puts v7's line beside the
// participant and v9's beside a turn-instance server, whole at the narrowest
// widths, through App.View.
func TestParticipantsTabForAnOpenTurnRecordedNoneThroughView(t *testing.T) {
	for _, w := range []int{80, 60, 40} {
		for _, rec := range []string{"none", ""} {
			a := sizedApp(t, w, 40)
			a.conversationID = "c1"
			a.state.Status = statusFor(false, true)
			a.state.Status.Exec.Unsandboxed = []wire.UnsandboxedTurn{{ConversationID: "c1", TurnID: "t1", Line: sandbox.NoneNotice}}
			a.state.Participants = map[string]ParticipantInfo{"auth": {ID: "auth", State: "idle", Pool: "default", EligibleRoles: []string{"author"}}}
			a.state.Turns = map[string]TurnInfo{"t1": {ID: "t1", State: "running", Sandbox: rec}}
			a.state.TurnConversation = map[string]string{"t1": "c1"}
			a.state.TurnState = map[string]string{"t1": "running"}
			a.tab = tabParticipants
			// Wrapped lines may break anywhere: compare without spaces.
			out := strings.Join(strings.Fields(ansi.Strip(a.View())), "")
			want := strings.Join(strings.Fields(sandbox.NoneNotice), "")
			got := strings.Count(out, want)
			if rec == "none" && got != 2 {
				t.Errorf("width %d: v7's and v9's line shown %d times, want 2:\n%s", w, got, out)
			}
			if rec == "" && got != 0 {
				t.Errorf("width %d: sandboxed conversation shows the line:\n%s", w, out)
			}
		}
	}
}
