package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	sandboxKeyTrue  = "\n[tools.exec]\nconversation_opt_out = true\n"
	sandboxKeyFalse = "\n[tools.exec]\nconversation_opt_out = false\n"
	sandboxNoneKey  = "\n[tools.exec]\nsandbox = \"none\"\nconversation_opt_out = false\n"

	noSandboxLine  = "no sandbox"
	notAppliedLine = "sandbox opt-out not permitted by the roster; this turn runs sandboxed"
)

func soloAnswers(n int) map[string][]fake.Step {
	steps := make([]fake.Step, n)
	for i := range steps {
		steps[i] = enginetest.Reply("ok")
	}
	return map[string][]fake.Step{"author": steps}
}

// optedOutConversation creates a conversation through a run, then stores the
// opt-out on it as another client would, and returns its id.
func optedOutConversation(t *testing.T, socket string, optOut bool) string {
	t.Helper()
	r := runWith(t, socket, runOptions{preset: "solo", args: []string{"first"}}, "")
	_, _, conv := stderrLines(t, r, "solo")
	if optOut {
		if _, err := dialRun(t, socket).SetConversationSandbox(context.Background(), conv, true); err != nil {
			t.Fatal(err)
		}
	}
	return conv
}

func hasLine(stderr, want string) bool {
	for _, l := range strings.Split(stderr, "\n") {
		if l == want {
			return true
		}
	}
	return false
}

// Line 25a: the line comes from the reply to the run's own submit, before the
// accepted-turn line, with --quiet too.
func TestRunPrintsNoSandboxForTheAdmittedTurn(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		h := enginetest.New(t, enginetest.RosterTOML+sandboxKeyTrue, soloAnswers(2))
		socket := serveRun(t, h)
		conv := optedOutConversation(t, socket, true)

		r := runWith(t, socket, runOptions{preset: "solo", conversation: conv, quiet: quiet, args: []string{"again"}}, "")
		if r.code != 0 {
			t.Fatalf("quiet=%v: status %d; stderr:\n%s", quiet, r.code, r.stderr)
		}
		lines := strings.Split(r.stderr, "\n")
		if lines[0] != noSandboxLine {
			t.Fatalf("quiet=%v: first stderr line %q, want %q; stderr:\n%s", quiet, lines[0], noSandboxLine, r.stderr)
		}
		if hasLine(r.stderr, notAppliedLine) {
			t.Fatalf("quiet=%v: not-applied line printed", quiet)
		}
		if !quiet && !acceptedLine.MatchString(lines[1]) {
			t.Fatalf("second line %q is not the accepted-turn line", lines[1])
		}
	}
}

// The opt-out removed before the submit: no line. A conversation without one
// and a fresh run print nothing of the delta either.
func TestRunPrintsNothingWithoutTheMember(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+sandboxKeyTrue, soloAnswers(3))
	socket := serveRun(t, h)
	conv := optedOutConversation(t, socket, true)
	if _, err := dialRun(t, socket).SetConversationSandbox(context.Background(), conv, false); err != nil {
		t.Fatal(err)
	}
	for _, o := range []runOptions{
		{preset: "solo", conversation: conv, args: []string{"x"}},
		{preset: "solo", args: []string{"y"}},
	} {
		r := runWith(t, socket, o, "")
		if hasLine(r.stderr, noSandboxLine) || hasLine(r.stderr, notAppliedLine) || strings.Contains(r.stderr, "sandbox") {
			t.Fatalf("stderr names the sandbox:\n%s", r.stderr)
		}
	}
}

// A stored opt-out the roster no longer permits: the not-applied line, and not
// the no sandbox line. The same under sandbox = "none" gives no sandbox.
func TestRunNotAppliedAndNoneRoster(t *testing.T) {
	first := enginetest.New(t, enginetest.RosterTOML+sandboxKeyTrue, soloAnswers(1))
	socket := serveRun(t, first)
	conv := optedOutConversation(t, socket, true)
	first.Crash()

	second := enginetest.New(t, enginetest.RosterTOML+sandboxKeyFalse, soloAnswers(1), enginetest.OnJournalOf(first))
	r := runWith(t, serveRun(t, second), runOptions{preset: "solo", conversation: conv, args: []string{"x"}}, "")
	lines := strings.Split(r.stderr, "\n")
	if lines[0] != notAppliedLine || hasLine(r.stderr, noSandboxLine) {
		t.Fatalf("stderr:\n%s", r.stderr)
	}
	second.Crash()

	third := enginetest.New(t, enginetest.RosterTOML+sandboxNoneKey, soloAnswers(1), enginetest.OnJournalOf(second))
	r = runWith(t, serveRun(t, third), runOptions{preset: "solo", conversation: conv, args: []string{"x"}}, "")
	lines = strings.Split(r.stderr, "\n")
	if lines[0] != noSandboxLine || hasLine(r.stderr, notAppliedLine) {
		t.Fatalf("stderr:\n%s", r.stderr)
	}
}

// --json carries the reply's members in the reply's conditions.
func TestRunJSONCarriesSandboxMembers(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+sandboxKeyTrue, soloAnswers(3))
	socket := serveRun(t, h)
	conv := optedOutConversation(t, socket, true)

	decode := func(o runOptions) map[string]any {
		o.json = true
		r := runWith(t, socket, o, "")
		var m map[string]any
		if err := json.Unmarshal([]byte(r.stdout), &m); err != nil {
			t.Fatalf("stdout %q: %v", r.stdout, err)
		}
		return m
	}
	m := decode(runOptions{preset: "solo", conversation: conv, args: []string{"x"}})
	if m["sandbox"] != "none" {
		t.Fatalf("sandbox = %v", m["sandbox"])
	}
	if _, ok := m["opt_out_not_applied"]; ok {
		t.Fatal("opt_out_not_applied present")
	}
	m = decode(runOptions{preset: "solo", args: []string{"y"}})
	if _, ok := m["sandbox"]; ok {
		t.Fatal("sandbox present for an unopted conversation")
	}
}

// writeRunJSON carries opt_out_not_applied when the reply does.
func TestRunJSONNotApplied(t *testing.T) {
	var sb strings.Builder
	if err := writeRunJSON(&sb, wireSubmitNotApplied(), wireTurn(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sb.String(), `"opt_out_not_applied":true`) || strings.Contains(sb.String(), `"sandbox"`) {
		t.Fatalf("json %s", sb.String())
	}
}

// The listing marks a conversation with the opt-out and no other.
func TestConversationsMarksTheOptOut(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML+sandboxKeyTrue, soloAnswers(2))
	socket := serveRun(t, h)
	opted := optedOutConversation(t, socket, true)
	plain := optedOutConversation(t, socket, false)

	code, out, errOut := runConversationsEntry(t, socket, t.TempDir(), "--all")
	if code != 0 {
		t.Fatalf("status %d: %s", code, errOut)
	}
	if row := rowOf(out, opted); !strings.Contains(row, " no-sandbox") {
		t.Fatalf("opted-out row not marked: %q", row)
	}
	if row := rowOf(out, plain); row == "" || strings.Contains(row, "no-sandbox") {
		t.Fatalf("plain row: %q", row)
	}
}

func wireSubmitNotApplied() wire.SubmitReply {
	return wire.SubmitReply{TurnID: "t", ConversationID: "c", Preset: "solo", OptOutNotApplied: true}
}

func wireTurn() wire.TurnReply { return wire.TurnReply{State: "solo_complete"} }
