package tui

import (
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/mattn/go-runewidth"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

const execOut = "line one\n\x1b[31mred\x1b[0m\x07\nline three"

func execFrames(t *testing.T) []wire.Frame {
	t.Helper()
	f := func(seq int64, kind string, body any) wire.Frame { return chatFrame(t, seq, kind, body) }
	return []wire.Frame{
		f(10, wire.EventKindToolCallAccepted, map[string]any{"call_id": "e1", "attempt_id": "att-author", "participant": "auth", "name": "bash", "class": "exec", "args_sha256": sum("A1")}),
		f(11, wire.EventKindRefereeDecision, map[string]any{"decision_id": "d1", "call_id": "e1", "decision": "allow", "reason": "fine"}),
		f(12, wire.EventKindExecCall, map[string]any{"call_id": "e1", "command_sha256": sum("A1")}),
		f(13, wire.EventKindExecResult, map[string]any{"call_id": "e1", "exit_code": 3, "timed_out": false, "truncated": false, "capture_complete": true, "output_sha256": sum("OUT")}),
		f(14, wire.EventKindToolResult, map[string]any{"result_id": "r1", "call_id": "e1", "status": "ok"}),
		f(15, wire.EventKindToolCallAccepted, map[string]any{"call_id": "e2", "attempt_id": "att-author", "participant": "auth", "name": "bash", "class": "exec", "args_sha256": sum("A2")}),
		f(16, wire.EventKindRefereeDecision, map[string]any{"decision_id": "d2", "call_id": "e2", "decision": "deny", "reason": "no"}),
		f(17, wire.EventKindToolResult, map[string]any{"result_id": "r2", "call_id": "e2", "status": "error", "error_code": "referee_denied"}),
		f(18, wire.EventKindToolCallAccepted, map[string]any{"call_id": "e3", "attempt_id": "att-author", "participant": "auth", "name": "bash", "class": "exec", "args_sha256": sum("A3")}),
		f(19, wire.EventKindRefereeDecision, map[string]any{"decision_id": "d3", "call_id": "e3", "decision": "allow"}),
		f(20, wire.EventKindExecResult, map[string]any{"call_id": "e3", "exit_code": 137, "signal": 9, "timed_out": true, "truncated": true, "capture_complete": false, "output_sha256": sum("")}),
		f(21, wire.EventKindToolCallAccepted, map[string]any{"call_id": "e4", "attempt_id": "att-author", "participant": "auth", "name": "bash", "class": "exec", "args_sha256": sum("A4")}),
		f(22, wire.EventKindRefereeDecision, map[string]any{"decision_id": "d4", "call_id": "e4", "decision": "allow"}),
		f(23, wire.EventKindExecAbandoned, map[string]any{"call_id": "e4", "cause": "turn_deadline"}),
	}
}

func execApp(t *testing.T) *App {
	t.Helper()
	asciiProfile(t)
	a := toolApp(t, "running")
	a.workDir = "/work/space"
	feed(a, execFrames(t)...)
	for sha, body := range map[string]string{
		sum("A1"):  `{"command":"` + `echo hi\n\u001b]0;pwn\u0007 && exit 3` + `"}`,
		sum("A2"):  `{"command":"rm -rf /"}`,
		sum("A3"):  `{"command":"sleep 999"}`,
		sum("A4"):  `{"command":"sleep 5"}`,
		sum("OUT"): execOut,
	} {
		a.Update(contentMsg{ref: wire.ContentRef(sha), data: body})
	}
	return a
}

func TestExecProgressShowsCommandDecisionAndStatus(t *testing.T) {
	a := execApp(t)
	lines := toolProgressLines(a.state, "t1", 80)
	got := strings.Join(lines, "\n")
	for _, want := range []string{
		"author bash echo hi\\x0a\\x1b]0;pwn\\x07 && exit 3 exit 3 · referee: allow",
		"author bash rm -rf / error referee_denied · referee: deny",
		"author bash sleep 999 exit 137 signal 9 timed_out truncated",
		"· referee: allow",
		"author bash sleep 5 abandoned: turn_deadline · referee: allow",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("progress lacks %q:\n%s", want, got)
		}
	}
	controlFree(t, "exec progress", got)
	view := a.View()
	for _, l := range strings.Split(view, "\n") {
		if w := runewidth.StringWidth(l); w > 80 {
			t.Errorf("view line over 80 (%d): %q", w, l)
		}
	}
	if !strings.Contains(view, "referee: allow") || !strings.Contains(view, "timed_out") {
		t.Errorf("view lacks decision or outcome:\n%s", view)
	}
	assertGolden(t, "exec-progress-80", view)
}

func TestExecTranscriptShowsFullOutputAsSafeText(t *testing.T) {
	a := execApp(t)
	lines := attemptToolLines(a.state, "t1", "att-author", 80)
	got := strings.Join(lines, "\n")
	for _, want := range []string{"line one", "line three", "\\x1b[31mred"} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript lacks %q:\n%s", want, got)
		}
	}
	controlFree(t, "exec transcript", got)
	for _, l := range lines {
		if len(l) > 80 {
			t.Errorf("line over 80: %q", l)
		}
	}
	assertGolden(t, "exec-transcript-80", got)
}

func TestExecOutputIsFetched(t *testing.T) {
	a := toolApp(t, "running")
	feed(a, execFrames(t)...)
	refs := toolArgRefs(a.state, "t1")
	if !strings.Contains(strings.Join(refs, " "), sum("OUT")) {
		t.Errorf("output ref not requested: %v", refs)
	}
}

func TestExecParticipantsLines(t *testing.T) {
	asciiProfile(t)
	s := NewState()
	s.Status = &wire.StatusReply{Exec: &wire.ExecStatus{
		Offered: true, Backend: "bwrap", OptOut: sandbox.NoneNotice,
		Participants: []string{"auth", "rev-a"},
		Unoffered:    map[string]string{"rev-a": "tool_calls: no"},
		Exposed:      []wire.ExecExposure{{Participant: "auth", NetworkAllow: []string{"example.test", "ok\x07.test"}}},
	}}
	s.Participants = map[string]ParticipantInfo{
		"auth":  {ID: "auth", State: "idle", Pool: "default", ReportedModel: "m1", EligibleRoles: []string{"author"}},
		"rev-a": {ID: "rev-a", State: "idle", Pool: "default", ReportedModel: "m2", EligibleRoles: []string{"reviewer"}},
		"rev-b": {ID: "rev-b", State: "idle", Pool: "default", ReportedModel: "m3", EligibleRoles: []string{"reviewer"}},
	}
	out := renderParticipants(s, 80, 30, "auth", time.Time{})
	controlFree(t, "exec participants", out)
	for _, l := range strings.Split(out, "\n") {
		if runewidth.StringWidth(l) > 80 {
			t.Errorf("line over 80: %q", l)
		}
	}
	if !strings.Contains(out, "unenforced") || strings.Contains(out, "opt-out:") {
		t.Errorf("opt-out notice not shown whole and unprefixed:\n%s", out)
	}
	for _, want := range []string{"exec: offered", "exec backend: bwrap", sandbox.NoneNotice,
		"exec off for rev-a: tool_calls: no", "exec exposed: auth with network list example.test, ok\\x07.test", "exec participants: auth, rev-a"} {
		if !strings.Contains(out, want) {
			t.Errorf("participants lacks %q:\n%s", want, out)
		}
	}
	assertGolden(t, "exec-participants-80", out)

	s.Status.Exec = &wire.ExecStatus{OffReason: "no_sandbox_backend: nothing", Participants: []string{"auth"}}
	if out := renderParticipants(s, 80, 20, "", time.Time{}); !strings.Contains(out, "exec: not offered: no_sandbox_backend: nothing") {
		t.Errorf("reason missing:\n%s", out)
	}
}

func TestExecParticipantsLinesAbsentWhenNobodyHoldsExec(t *testing.T) {
	s := NewState()
	s.Status = &wire.StatusReply{Exec: &wire.ExecStatus{OffReason: "not_configured"}}
	if out := renderParticipants(s, 80, 20, "", time.Time{}); strings.Contains(out, "exec") {
		t.Errorf("exec shown with no holder:\n%s", out)
	}
}
