package engine_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/wire"
)

// Tests of v26 delta section 7, "Participants reply", and section 10 line 23:
// the account of exec under a roster that permits the conversation opt-out.

const statusOptOutServers = `
[mcp.local_turn]
transport = "stdio"
command = "turn-server"
instance = "turn"
[mcp.local_turn.tools]
alpha = "read"

[mcp.local_run]
transport = "stdio"
command = "run-server"
instance = "run"
[mcp.local_run.tools]
alpha = "read"
`

const unsandboxedRosterLine = "standing instructions and syndic's state are not protected from an unsandboxed conversation"

func statusFakes(turns int) (*sandbox.Fake, *sandbox.Fake) {
	scripts := append(sandbox.FakeSelfTestScripts("", true), sandbox.FakeSelfTestScripts("", true)...)
	for i := 0; i < 2*turns; i++ {
		scripts = append(scripts, sandbox.FakeScript{})
	}
	unconf := make([]sandbox.FakeScript, 2*turns)
	return sandbox.NewFake(allCaps, scripts...), sandbox.NewFakeUnconfined(unconf...)
}

// statusDuringTurns runs one turn in each conversation and records the status
// reply taken when the turn's first command is about to run, by turn id.
func statusDuringTurns(t *testing.T, roster string, convs map[string]bool) (map[string]wire.StatusReply, map[string]string, *enginetest.Harness) {
	t.Helper()
	conf, unconf := statusFakes(len(convs))
	steps := authorAndReviewerBash(t, "a")
	for i := 1; i < len(convs); i++ {
		more := authorAndReviewerBash(t, "b")
		steps["author"] = append(steps["author"], more["author"]...)
		steps["reviewer"] = append(steps["reviewer"], more["reviewer"]...)
	}
	var (
		mu       sync.Mutex
		h        *enginetest.Harness
		during   = map[string]wire.StatusReply{}
		failures []string
	)
	hook := enginetest.WithBeforeToolEffect(func(turnID, _, name string) {
		if name != tools.NameBash {
			return
		}
		st, err := h.Engine.Status()
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			failures = append(failures, err.Error())
			return
		}
		if _, ok := during[turnID]; !ok {
			during[turnID] = st
		}
	})
	h = execHarness(t, roster, steps, conf, unconf, hook)
	turnConv := map[string]string{}
	for _, name := range []string{"first", "second"} {
		optOut, ok := convs[name]
		if !ok {
			continue
		}
		conv := newConv(t, h.Engine, name)
		if optOut {
			if _, err := h.Engine.ConversationSandbox(sandboxSet(conv, true)); err != nil {
				t.Fatal(err)
			}
		}
		reply := submitExecReview(t, h, "s-"+name, conv)
		turnConv[reply.TurnID] = conv
	}
	mu.Lock()
	defer mu.Unlock()
	if len(failures) > 0 {
		t.Fatalf("status during a turn: %v", failures)
	}
	return during, turnConv, h
}

func statusJSON(t *testing.T, st wire.StatusReply) map[string]json.RawMessage {
	t.Helper()
	b, err := json.Marshal(st.Exec)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Line 23: under "required" with the key true the reply carries
// conversation_opt_out and the roster's line with no turn open, and no
// unsandboxed member.
func TestStatusRosterThatPermitsOptOutCarriesTheRosterLineWithNoTurnOpen(t *testing.T) {
	conf, unconf := statusFakes(0)
	h := execHarness(t, turnSandboxRoster+statusOptOutServers, nil, conf, unconf)
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Exec == nil || !st.Exec.ConversationOptOut || st.Exec.OptOutLine != unsandboxedRosterLine {
		t.Fatalf("exec %+v", st.Exec)
	}
	if st.Exec.Unsandboxed != nil || st.Exec.OptOut != "" {
		t.Fatalf("exec %+v carries a turn's or the roster-none line with no turn open", st.Exec)
	}
	for _, s := range st.MCPServers {
		if s.UnconfinedLine != "" {
			t.Errorf("server %s carries %q with no turn open", s.Name, s.UnconfinedLine)
		}
	}
}

// Line 23: while a turn recorded none is open, its conversation and turn are
// under unsandboxed with v7's line and v9's line for the instance = "turn"
// server alone, and v7's line stands where the exposure would be named.
func TestStatusDuringTurnRecordedNoneNamesItUnderUnsandboxed(t *testing.T) {
	during, turnConv, _ := statusDuringTurns(t, turnSandboxRoster+statusOptOutServers, map[string]bool{"first": true})
	if len(during) != 1 {
		t.Fatalf("statuses %d", len(during))
	}
	for turn, st := range during {
		ex := st.Exec
		want := []wire.UnsandboxedTurn{{
			ConversationID: turnConv[turn],
			TurnID:         turn,
			Line:           sandbox.NoneNotice,
			MCPLines:       []string{mcp.UnconfinedLine("local_turn", sandbox.NoneNotice)},
		}}
		if !ex.ConversationOptOut || ex.OptOutLine != unsandboxedRosterLine || !reflect.DeepEqual(ex.Unsandboxed, want) {
			t.Fatalf("exec %+v, want unsandboxed %+v", ex, want)
		}
		if ex.Exposed != nil {
			t.Errorf("exposure %+v named for a turn recorded none", ex.Exposed)
		}
	}
}

// Line 23: none of it is carried for a sandboxed turn of the same run; the
// exposure is named as before.
func TestStatusDuringSandboxedTurnCarriesNoUnsandboxedLines(t *testing.T) {
	during, _, _ := statusDuringTurns(t, turnSandboxRoster+statusOptOutServers, map[string]bool{"first": true, "second": false})
	if len(during) != 2 {
		t.Fatalf("statuses %d", len(during))
	}
	sandboxed := 0
	for turn, st := range during {
		ex := st.Exec
		if len(ex.Unsandboxed) == 1 && ex.Unsandboxed[0].TurnID == turn {
			continue
		}
		sandboxed++
		if ex.Unsandboxed != nil || ex.OptOut != "" || !ex.ConversationOptOut || ex.OptOutLine != unsandboxedRosterLine {
			t.Errorf("sandboxed turn %s: exec %+v", turn, ex)
		}
		if len(ex.Exposed) == 0 {
			t.Errorf("sandboxed turn %s: exposure not named", turn)
		}
		for _, s := range st.MCPServers {
			if s.UnconfinedLine != "" {
				t.Errorf("server %s carries %q for a sandboxed turn", s.Name, s.UnconfinedLine)
			}
		}
	}
	if sandboxed != 1 {
		t.Fatalf("%d sandboxed statuses, want 1", sandboxed)
	}
}

// Toward line 27: with the key false or absent neither member is present.
func TestStatusWithoutOptOutKeyCarriesNeitherMember(t *testing.T) {
	for name, roster := range map[string]string{
		"false":  strings.Replace(turnSandboxRoster, "conversation_opt_out = true", "conversation_opt_out = false", 1),
		"absent": strings.Replace(turnSandboxRoster, "conversation_opt_out = true\n", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			conf, unconf := statusFakes(0)
			h := execHarness(t, roster+statusOptOutServers, nil, conf, unconf)
			st, err := h.Engine.Status()
			if err != nil {
				t.Fatal(err)
			}
			m := statusJSON(t, st)
			for _, k := range []string{"conversation_opt_out", "conversation_opt_out_line", "unsandboxed"} {
				if _, ok := m[k]; ok {
					t.Errorf("member %q present: %v", k, m)
				}
			}
		})
	}
}

// Line 23: under sandbox = "none" with no turn open the reply carries v7's and
// v9's roster lines as before, and none of the new members.
func TestStatusUnderSandboxNoneCarriesRosterLinesAndNoNewMembers(t *testing.T) {
	roster := strings.Replace(turnSandboxRoster, "[tools.exec]\n", "[tools.exec]\nsandbox = \"none\"\n", 1)
	roster = strings.Replace(roster, "network_allow = [\"example.com\"]\n", "", 1)
	roster = strings.Replace(roster, "network_allow = [\"preset.example.com\"]\n", "", 1)
	conf, unconf := statusFakes(0)
	h := execHarness(t, roster+statusOptOutServers, nil, conf, unconf)
	st, err := h.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Exec.OptOut != sandbox.NoneNotice {
		t.Fatalf("exec %+v", st.Exec)
	}
	m := statusJSON(t, st)
	for _, k := range []string{"conversation_opt_out", "conversation_opt_out_line", "unsandboxed"} {
		if _, ok := m[k]; ok {
			t.Errorf("member %q present: %v", k, m)
		}
	}
	lines := 0
	for _, s := range st.MCPServers {
		if s.UnconfinedLine != "" {
			lines++
			if s.UnconfinedLine != mcp.UnconfinedLine(s.Name, sandbox.NoneNotice) {
				t.Errorf("server %s line %q", s.Name, s.UnconfinedLine)
			}
		}
	}
	if lines != 2 {
		t.Fatalf("%d servers carry the line, want both", lines)
	}
}
