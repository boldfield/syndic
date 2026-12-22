package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/wire"
)

// statusFor is a participants reply for a roster with the given sandbox and
// key, with one local server of each instance and one remote server.
func statusFor(rosterNone, key bool) *wire.StatusReply {
	ex := &wire.ExecStatus{Offered: true, Participants: []string{"auth"}, ConversationOptOut: key}
	if rosterNone {
		ex.OptOut = sandbox.NoneNotice
		ex.ConversationOptOut = false
	}
	return &wire.StatusReply{Exec: ex, MCPServers: []wire.MCPServerStatus{
		{Name: "tsrv", Transport: "stdio", Command: "t", Instance: "turn"},
		{Name: "rsrv", Transport: "stdio", Command: "r", Instance: "run"},
		{Name: "web", Transport: "http", URL: "https://x.test/mcp"},
	}}
}

func whereOf(t *testing.T, st *wire.StatusReply, sandboxState, server string) string {
	t.Helper()
	s := NewState()
	s.Status = st
	ti := TurnInfo{ID: "t1", Sandbox: sandboxState, EffectsState: "appliable",
		Effects: []wire.EffectResult{{EffectID: "e1", Server: server, Tool: "do", State: "pending"}}}
	return effectWhereLine(s, ti, ti.Effects[0])
}

func TestEffectWhereFourCasesAndRules(t *testing.T) {
	cases := []struct {
		name       string
		rosterNone bool
		key        bool
		state      string
		server     string
		want       string
	}{
		{"apply process confined", false, false, "", "tsrv", "started for this apply, confined"},
		{"apply process unconfined", false, true, "none", "tsrv", "started for this apply, unconfined"},
		{"run instance confined", false, false, "", "rsrv", "shared run instance, confined"},
		{"run instance unconfined", true, false, "", "rsrv", "shared run instance, unconfined"},
		{"opt-out not permitted", false, false, "none", "tsrv", "will not be made: sandbox_opt_out_not_permitted"},
		{"sandbox not available", true, false, "", "tsrv", "will not be made: sandbox_not_available"},
		{"state unknown", false, true, "unknown", "tsrv", "will not be made: sandbox_state_unknown"},
		{"state unknown run", false, true, "unknown", "rsrv", "will not be made: sandbox_state_unknown"},
		{"none, roster none", true, false, "none", "tsrv", "started for this apply, unconfined"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := whereOf(t, statusFor(c.rosterNone, c.key), c.state, c.server)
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

// TestEffectRulesMatchEngine holds the TUI's rule table to the engine's check.
func TestEffectRulesMatchEngine(t *testing.T) {
	for _, rosterNone := range []bool{false, true} {
		for _, key := range []bool{false, true} {
			if rosterNone && key {
				continue
			}
			ex := config.ExecSettings{Sandbox: config.ExecSandboxRequired, ConversationOptOut: key}
			if rosterNone {
				ex.Sandbox = config.ExecSandboxNone
			}
			st := statusFor(rosterNone, key)
			for _, state := range []string{"", "none", "unknown"} {
				engState := state
				if state == "" {
					engState = "required"
				}
				stateMatchesRoster := (state == "none") == rosterNone
				for _, m := range st.MCPServers[:2] {
					if m.Instance == "run" && state != "unknown" && !stateMatchesRoster {
						continue // a turn from before the migration: the TUI cannot tell
					}
					want := engine.ApplySandboxRule(engState, true, m.Instance, ex)
					if got := effectCheckRule(state, m, st.Exec); got != want {
						t.Errorf("rosterNone=%v key=%v state=%q instance=%s: tui %q, engine %q", rosterNone, key, state, m.Instance, got, want)
					}
				}
			}
		}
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
