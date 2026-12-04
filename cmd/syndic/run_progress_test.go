package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func progressFrame(t *testing.T, kind string, body any) wire.Frame {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return wire.Frame{Kind: kind, Body: b}
}

func TestRunProgressLine(t *testing.T) {
	type ev struct {
		kind string
		body any
		want string
	}
	events := []ev{
		{wire.EventKindTurnSubmitted, wire.EvTurnSubmitted{TurnID: "t1"}, ""},
		{wire.EventKindTurnState, wire.EvTurnState{TurnID: "t1", State: "author_dispatched"}, "state author_dispatched"},
		{wire.EventKindTurnState, wire.EvTurnState{TurnID: "other", State: "author_dispatched"}, ""},
		{wire.EventKindAttemptBegun, wire.EvAttemptBegun{AttemptID: "a1", Participant: "author", Phase: "author"}, "author author started"},
		{wire.EventKindToolCallAccepted, map[string]any{"call_id": "c1", "participant": "author", "name": "read_file", "args_sha256": "x"}, "author tool read_file"},
		{wire.EventKindToolResult, map[string]any{"call_id": "c1", "status": "executed"}, "tool read_file executed"},
		{wire.EventKindToolResult, map[string]any{"call_id": "c1", "status": "error", "error_code": "not_offered"}, "tool read_file error not_offered"},
		{wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{AttemptID: "a1", Status: "complete"}, "author author complete"},
		{wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{AttemptID: "a1", Status: "complete", TransportStatus: "ok"}, "author author complete"},
		{wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{AttemptID: "a1", Status: "error", TransportStatus: "http_400"}, "author author error http_400"},
		{wire.EventKindAttemptCompleted, wire.EvAttemptCompleted{AttemptID: "a1", Status: "interrupted", TransportStatus: "cancelled"}, "author author interrupted cancelled"},
		{wire.EventKindAttemptBegun, wire.EvAttemptBegun{AttemptID: "a2", Participant: "reviewer", Phase: "review"}, "reviewer review started"},
		{wire.EventKindVerdictRecorded, wire.EvVerdictRecorded{AttemptID: "a2", ValidationStatus: "valid"}, "reviewer valid"},
		{wire.EventKindBlockOpened, wire.EvBlockOpened{BlockID: "b7", Severity: "medium"}, "block b7 medium"},
		{wire.EventKindTurnState, wire.EvTurnState{TurnID: "t1", State: "revision_dispatched"}, "round 1"},
		{wire.EventKindTurnState, wire.EvTurnState{TurnID: "t1", State: "revision_dispatched"}, "round 2"},
		{wire.EventKindProposalsDispatched, map[string]any{"turn_id": "t1"}, "phase propose"},
		{wire.EventKindCritiquesDispatched, map[string]any{"turn_id": "t1"}, "phase critique"},
		{wire.EventKindIntegrationDispatched, map[string]any{"turn_id": "t1"}, "phase integrate"},
		{wire.EventKindCandidateFrozen, wire.EvCandidateFrozen{TurnID: "t1"}, ""},
		{wire.EventKindCapacity, map[string]any{}, ""},
		{wire.EventKindTurnState, wire.EvTurnState{TurnID: "t1", State: "approved"}, "state approved"},
		{wire.EventKindBlockOpened, wire.EvBlockOpened{BlockID: "late", Severity: "low"}, ""},
	}
	p := newRunProgress("t1")
	// Events before turn_submitted are not this turn's.
	if got := p.line(progressFrame(t, wire.EventKindAttemptBegun, wire.EvAttemptBegun{AttemptID: "x", Participant: "p", Phase: "author"})); got != "" {
		t.Fatalf("line before turn_submitted = %q", got)
	}
	for _, e := range events {
		if got := p.line(progressFrame(t, e.kind, e.body)); got != e.want {
			t.Errorf("%s %v: line %q, want %q", e.kind, e.body, got, e.want)
		}
	}
}

const (
	progressToolArgs   = "ARGS-DISTINCT-7731"
	progressToolOutput = "FILE-CONTENT-DISTINCT-5512"
	progressStepText   = "STEP-TEXT-DISTINCT-9910"
	progressPrompt     = "PROMPT-DISTINCT-4408"
	progressFinal      = "FINAL-ANSWER-DISTINCT-2264"
)

func progressToolStep(calls ...transport.ToolCall) fake.Step {
	return fake.Step{
		Kind:            fake.StepKindReply,
		Text:            progressStepText,
		Status:          transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK,
		ToolCalls:       calls,
	}
}

func progressCall(id, name, args string) transport.ToolCall {
	return transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: args}}
}

const progressRoster = runToolRoster + `
[presets.readreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read"]
`

// progressBody strips the [mm:ss] prefix from every line after the first and
// returns the remaining text of each.
var progressPrefix = regexp.MustCompile(`^\[\d\d:\d\d\] `)

func progressBody(t *testing.T, lines []string) []string {
	t.Helper()
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if !progressPrefix.MatchString(l) {
			t.Fatalf("line %q has no [mm:ss] prefix", l)
		}
		out = append(out, progressPrefix.ReplaceAllString(l, ""))
	}
	return out
}

// wantInOrder checks that want is a subsequence of got.
func wantInOrder(t *testing.T, got, want []string) {
	t.Helper()
	i := 0
	for _, l := range got {
		if i < len(want) && l == want[i] {
			i++
		}
	}
	if i != len(want) {
		t.Fatalf("lines\n%s\nlack, in order, %q (matched %d)", strings.Join(got, "\n"), want, i)
	}
}

func noLeaks(t *testing.T, stderr string, secrets ...string) {
	t.Helper()
	for _, s := range append(secrets, progressStepText, progressPrompt, progressToolArgs, progressToolOutput, progressFinal) {
		if strings.Contains(stderr, s) {
			t.Fatalf("standard error contains %q:\n%s", s, stderr)
		}
	}
}

func TestRunProgressReviewTurnWithToolCall(t *testing.T) {
	dir := t.TempDir()
	h := enginetest.New(t, progressRoster, map[string][]fake.Step{
		"author": {
			progressToolStep(progressCall("c1", tools.NameReadFile, `{"path":"a.txt"}`)),
			enginetest.Reply(progressFinal),
		},
		"reviewer": {runApprove()},
	})
	socket := serveRun(t, h)
	writeProgressFile(t, dir)

	r := runWith(t, socket, runOptions{preset: "readreview", workspace: dir, args: []string{progressPrompt}}, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	if r.stdout != progressFinal+"\n" {
		t.Fatalf("stdout %q, want only the answer", r.stdout)
	}
	lines, _, _ := stderrLines(t, r, "readreview")
	body := progressBody(t, lines[1:len(lines)-1])
	wantInOrder(t, body, []string{
		"state submitted",
		"author author started",
		"state author_dispatched",
		"author author tool_calls",
		"author tool " + tools.NameReadFile,
		"tool " + tools.NameReadFile + " executed",
		"author author complete",
		"reviewer review started",
		"reviewer valid",
	})
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "approved") {
		t.Fatalf("last line %q is not the outcome", last)
	}
	noLeaks(t, r.stderr)
}

func TestRunProgressToolErrorShowsCode(t *testing.T) {
	h := enginetest.New(t, progressRoster, map[string][]fake.Step{
		"author": {
			progressToolStep(progressCall("c1", "lookup", `{"q":"`+progressToolArgs+`"}`)),
			enginetest.Reply(progressFinal),
		},
		"reviewer": {runApprove()},
	})
	socket := serveRun(t, h)

	r := runWith(t, socket, runOptions{preset: "readreview", workspace: t.TempDir(), args: []string{progressPrompt}}, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	lines, _, _ := stderrLines(t, r, "readreview")
	wantInOrder(t, progressBody(t, lines[1:len(lines)-1]), []string{"author tool lookup", "tool lookup error not_offered"})
	noLeaks(t, r.stderr)
}

func TestRunProgressRevisionRound(t *testing.T) {
	roster := strings.Replace(enginetest.RosterTOML, "max_rounds = 0", "max_rounds = 1", 1)
	blockWith := func(id string) fake.Step {
		return enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
			return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, id, "medium", "reason", "fix", "unsafe")
		})
	}
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author":   {enginetest.Reply(runAnswer), enginetest.Reply(runAnswer + " revised")},
		"reviewer": {blockWith("b7"), blockWith("b8")},
	})
	socket := serveRun(t, h)

	r := runWith(t, socket, runOptions{args: []string{progressPrompt}}, "")
	if r.code != 3 {
		t.Fatalf("status %d, want 3; stderr:\n%s", r.code, r.stderr)
	}
	lines, _, _ := stderrLines(t, r, "review")
	var progress []string
	for _, l := range lines[1:] {
		if progressPrefix.MatchString(l) {
			progress = append(progress, l)
		}
	}
	got := progressBody(t, progress)
	var sawBlock bool
	for _, l := range got {
		if strings.HasPrefix(l, "block ") && strings.HasSuffix(l, " medium") {
			sawBlock = true
		}
	}
	if !sawBlock {
		t.Fatalf("no block line:\n%s", r.stderr)
	}
	wantInOrder(t, got, []string{"round 1"})
	noLeaks(t, r.stderr, runAnswer)
}

func TestRunQuiet(t *testing.T) {
	t.Run("approved", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
			"author":   {enginetest.Reply(runAnswer)},
			"reviewer": {runApprove()},
		})
		socket := serveRun(t, h)
		r := runWith(t, socket, runOptions{quiet: true, args: []string{"q"}}, "")
		if r.code != 0 || r.stderr != "" || r.stdout != runAnswer+"\n" {
			t.Fatalf("status %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
		}
	})

	t.Run("incomplete", func(t *testing.T) {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
			"author":   {enginetest.Reply(runAnswer)},
			"reviewer": {runBlock()},
		})
		socket := serveRun(t, h)
		r := runWith(t, socket, runOptions{quiet: true, args: []string{"q"}}, "")
		if r.code != 3 || r.stdout != "" {
			t.Fatalf("status %d stdout %q; stderr:\n%s", r.code, r.stdout, r.stderr)
		}
		lines := strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "incomplete  ") || !strings.HasPrefix(lines[1], "block ") || !strings.HasSuffix(lines[1], " medium") {
			t.Fatalf("stderr lines %q, want the reason and the block only", lines)
		}
	})
}

func writeProgressFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(progressToolOutput+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
