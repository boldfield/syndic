package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// These tests run syndic run against a real engine served in process, with
// fake adapters.

const runAnswer = "the answer is 42\n\nwith a second paragraph"

// runToolRoster adds to the harness roster a solo preset whose author may
// read the workspace.
const runToolRoster = enginetest.RosterTOML + `
[presets.readsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read"]

[tools]
max_calls_per_turn = 5
`

func runApprove() fake.Step {
	return enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
	})
}

func runBlock() fake.Step {
	return enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b7", "medium", "line 3 divides by zero", "guard the divisor", "unsafe")
	})
}

// serveRun serves the harness on a socket under a short temporary directory
// (a socket path has a length limit) and returns the socket path.
func serveRun(t *testing.T, h *enginetest.Harness) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "run")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	paths := lockfile.Paths{Dir: dir, Socket: filepath.Join(dir, "engine.sock"), Lock: filepath.Join(dir, "engine.lock")}
	srv := server.New(server.Options{Paths: paths, Engine: h.Engine, Store: h.Store, Hub: h.Hub})
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = srv.Close()
	})
	return paths.Socket
}

// syncBuffer is a bytes.Buffer safe to read while runCommand writes to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type runResult struct {
	code           int
	stdout, stderr string
}

func runWith(t *testing.T, socket string, o runOptions, stdin string) runResult {
	t.Helper()
	o.stdinTerminal = true
	var stdout, stderr bytes.Buffer
	code := runCommand(context.Background(), socket, o, strings.NewReader(stdin), &stdout, &stderr)
	return runResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

var acceptedLine = regexp.MustCompile(`^turn (\S+)  conversation (\S+)  preset (\S+)$`)

// stderrLines splits standard error into lines and checks the first is the
// accepted-turn line with the preset; it returns the lines, the turn id and
// the conversation id.
func stderrLines(t *testing.T, r runResult, preset string) (lines []string, turnID, conversationID string) {
	t.Helper()
	lines = strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n")
	m := acceptedLine.FindStringSubmatch(lines[0])
	if m == nil {
		t.Fatalf("first stderr line %q is not the accepted-turn line; stderr:\n%s", lines[0], r.stderr)
	}
	if m[3] != preset {
		t.Fatalf("preset %q, want %q", m[3], preset)
	}
	return lines, m[1], m[2]
}

// withoutProgress drops the timestamped progress lines, leaving the accepted
// line, the outcome and the blocks.
func withoutProgress(lines []string) []string {
	var out []string
	for _, l := range lines {
		if !progressPrefix.MatchString(l) {
			out = append(out, l)
		}
	}
	return out
}

func dialRun(t *testing.T, socket string) *client.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := client.Dial(ctx, socket, "run-test", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// conversationWorkspace is the workspace the engine recorded for a conversation.
func conversationWorkspace(t *testing.T, socket, conversationID string) *string {
	t.Helper()
	cl := dialRun(t, socket)
	reply, err := cl.Conversations(context.Background(), nil, "", 100, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range reply.Items {
		if c.ID == conversationID {
			return c.Workspace
		}
	}
	t.Fatalf("conversation %s not listed", conversationID)
	return nil
}

func offersTool(req transport.CompleteRequest, name string) bool {
	for _, tool := range req.Tools {
		if tool.Function.Name == name {
			return true
		}
	}
	return false
}

func authorRequests(t *testing.T, h *enginetest.Harness) []transport.CompleteRequest {
	t.Helper()
	var out []transport.CompleteRequest
	for _, c := range h.Adapters["author"].Calls() {
		out = append(out, c.Request)
	}
	return out
}

func TestRunApprovedPrintsAnswer(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
		"author":   {enginetest.Reply(runAnswer)},
		"reviewer": {runApprove()},
	})
	socket := serveRun(t, h)

	r := runWith(t, socket, runOptions{args: []string{"what", "is", "it?"}}, "")
	if r.code != 0 {
		t.Fatalf("status %d, want 0; stderr:\n%s", r.code, r.stderr)
	}
	if r.stdout != runAnswer+"\n" {
		t.Fatalf("stdout %q, want %q", r.stdout, runAnswer+"\n")
	}
	lines, _, _ := stderrLines(t, r, "review")
	lines = withoutProgress(lines)
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "approved") {
		t.Fatalf("stderr lines %q, want the accepted line and an approved line", lines)
	}
}

func TestRunSoloIsUnreviewed(t *testing.T) {
	for name, answer := range map[string]string{
		"text":       runAnswer + "\n",
		"empty text": "",
	} {
		t.Run(name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply(answer)}})
			socket := serveRun(t, h)

			r := runWith(t, socket, runOptions{preset: "solo", args: []string{"q"}}, "")
			if r.code != 0 {
				t.Fatalf("status %d, want 0; stderr:\n%s", r.code, r.stderr)
			}
			want := answer
			if !strings.HasSuffix(want, "\n") {
				want += "\n"
			}
			if r.stdout != want {
				t.Fatalf("stdout %q, want %q", r.stdout, want)
			}
			lines, _, _ := stderrLines(t, r, "solo")
			lines = withoutProgress(lines)
			if len(lines) != 2 || !strings.HasPrefix(lines[1], "solo_complete") || !strings.HasSuffix(lines[1], "unreviewed (solo)") {
				t.Fatalf("stderr lines %q, want the accepted line and a solo_complete line ending unreviewed (solo)", lines)
			}
		})
	}
}

func TestRunIncompletePrintsNoAnswer(t *testing.T) {
	for _, unapproved := range []bool{false, true} {
		h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{
			"author":   {enginetest.Reply(runAnswer)},
			"reviewer": {runBlock()},
		})
		socket := serveRun(t, h)

		r := runWith(t, socket, runOptions{args: []string{"q"}, unapproved: unapproved}, "")
		if r.code != 3 {
			t.Fatalf("unapproved=%v: status %d, want 3; stderr:\n%s", unapproved, r.code, r.stderr)
		}
		want := ""
		if unapproved {
			want = runAnswer + "\n"
		}
		if r.stdout != want {
			t.Fatalf("unapproved=%v: stdout %q, want %q", unapproved, r.stdout, want)
		}
		lines, turnID, _ := stderrLines(t, r, "review")
		lines = withoutProgress(lines)
		turn, err := dialRun(t, socket).Turn(context.Background(), turnID)
		if err != nil {
			t.Fatal(err)
		}
		if turn.TerminalReason == nil {
			t.Fatal("turn has no terminal reason")
		}
		if len(turn.OpenBlocks) != 1 || !strings.HasSuffix(turn.OpenBlocks[0].ID, "b7") {
			t.Fatalf("open blocks %+v, want b7", turn.OpenBlocks)
		}
		wantLines := []string{lines[0], "incomplete  " + *turn.TerminalReason, "block " + turn.OpenBlocks[0].ID + " medium"}
		if strings.Join(lines, "\n") != strings.Join(wantLines, "\n") {
			t.Fatalf("unapproved=%v: stderr lines %q, want %q", unapproved, lines, wantLines)
		}
	}
}

func TestRunUnknownPresetIsRefused(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, nil)
	socket := serveRun(t, h)

	r := runWith(t, socket, runOptions{preset: "nosuch", args: []string{"q"}}, "")
	if r.code != 1 {
		t.Fatalf("status %d, want 1; stderr:\n%s", r.code, r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("stdout %q, want nothing", r.stdout)
	}
	if !strings.HasPrefix(r.stderr, "refused: "+wire.ErrorCodePresetInvalid) {
		t.Fatalf("stderr %q, want refused: %s", r.stderr, wire.ErrorCodePresetInvalid)
	}
}

// Without --workspace the engine receives none and the author is offered no
// file tool, under a preset that grants them; with it, the absolute path is
// sent and the file tools are offered.
func TestRunWorkspace(t *testing.T) {
	t.Run("none", func(t *testing.T) {
		h := enginetest.New(t, runToolRoster, map[string][]fake.Step{"author": {enginetest.Reply(runAnswer)}})
		socket := serveRun(t, h)

		r := runWith(t, socket, runOptions{preset: "readsolo", args: []string{"q"}}, "")
		if r.code != 0 {
			t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
		}
		_, _, conv := stderrLines(t, r, "readsolo")
		if ws := conversationWorkspace(t, socket, conv); ws != nil && *ws != "" {
			t.Fatalf("engine recorded workspace %q, want none", *ws)
		}
		reqs := authorRequests(t, h)
		if len(reqs) != 1 {
			t.Fatalf("%d author requests, want 1", len(reqs))
		}
		if offersTool(reqs[0], "read_file") {
			t.Fatal("the author was offered read_file without a workspace")
		}
	})

	t.Run("relative directory", func(t *testing.T) {
		h := enginetest.New(t, runToolRoster, map[string][]fake.Step{"author": {enginetest.Reply(runAnswer)}})
		socket := serveRun(t, h)
		parent := t.TempDir()
		ws := filepath.Join(parent, "ws")
		if err := os.Mkdir(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(parent)

		r := runWith(t, socket, runOptions{preset: "readsolo", workspace: "ws", args: []string{"q"}}, "")
		if r.code != 0 {
			t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
		}
		_, _, conv := stderrLines(t, r, "readsolo")
		want, err := filepath.Abs(ws)
		if err != nil {
			t.Fatal(err)
		}
		if got := conversationWorkspace(t, socket, conv); got == nil || *got != want {
			t.Fatalf("engine recorded workspace %v, want %q", got, want)
		}
		reqs := authorRequests(t, h)
		if len(reqs) != 1 || !offersTool(reqs[0], "read_file") {
			t.Fatal("the author was not offered read_file with a workspace")
		}
	})

	t.Run("missing directory", func(t *testing.T) {
		r := runWith(t, filepath.Join(t.TempDir(), "unused.sock"), runOptions{workspace: filepath.Join(t.TempDir(), "nosuch"), args: []string{"q"}}, "")
		if r.code != 2 {
			t.Fatalf("status %d, want 2; stderr:\n%s", r.code, r.stderr)
		}
	})

	t.Run("file", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		r := runWith(t, filepath.Join(t.TempDir(), "unused.sock"), runOptions{workspace: f, args: []string{"q"}}, "")
		if r.code != 2 {
			t.Fatalf("status %d, want 2; stderr:\n%s", r.code, r.stderr)
		}
	})
}

func TestRunContinuesConversation(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("first answer"), enginetest.Reply("second answer")}})
	socket := serveRun(t, h)

	first := runWith(t, socket, runOptions{preset: "solo", args: []string{"the first question"}}, "")
	if first.code != 0 {
		t.Fatalf("first status %d; stderr:\n%s", first.code, first.stderr)
	}
	_, _, conv := stderrLines(t, first, "solo")

	second := runWith(t, socket, runOptions{preset: "solo", conversation: conv, args: []string{"a follow-up"}}, "")
	if second.code != 0 {
		t.Fatalf("second status %d; stderr:\n%s", second.code, second.stderr)
	}
	if _, _, conv2 := stderrLines(t, second, "solo"); conv2 != conv {
		t.Fatalf("second turn in conversation %s, want %s", conv2, conv)
	}
	reqs := authorRequests(t, h)
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want 2", len(reqs))
	}
	var history strings.Builder
	for _, m := range reqs[1].Messages {
		history.WriteString(m.Content)
	}
	if !strings.Contains(history.String(), "the first question") {
		t.Fatal("the second turn's author request does not hold the first turn's prompt")
	}
}

func TestRunPrompt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		terminal bool
		stdin    string
		want     string
	}{
		{"arguments", []string{"one", "two  three", "four"}, true, "ignored", "one two  three four"},
		{"dash", []string{"-"}, true, "  line one\nline two\n\n", "  line one\nline two\n\n"},
		{"no argument, piped", nil, false, "piped\n", "piped\n"},
		{"no argument, terminal", nil, true, "ignored", ""},
	} {
		got, err := runPrompt(runOptions{args: tc.args, stdinTerminal: tc.terminal}, strings.NewReader(tc.stdin))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: prompt %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The prompt the engine receives is the arguments joined with single spaces,
// or standard input unchanged.
func TestRunPromptReachesEngine(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply("a"), enginetest.Reply("b")}})
	socket := serveRun(t, h)
	cl := dialRun(t, socket)

	for _, tc := range []struct {
		args  []string
		stdin string
		want  string
	}{
		{[]string{"several", "words", "here"}, "", "several words here"},
		{[]string{"-"}, "from stdin\n  kept as is\n", "from stdin\n  kept as is\n"},
	} {
		r := runWith(t, socket, runOptions{preset: "solo", args: tc.args}, tc.stdin)
		if r.code != 0 {
			t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
		}
		_, turnID, _ := stderrLines(t, r, "solo")
		turn, err := cl.Turn(context.Background(), turnID)
		if err != nil {
			t.Fatal(err)
		}
		if turn.InputRef == nil {
			t.Fatal("turn has no input ref")
		}
		input, err := cl.Content(context.Background(), *turn.InputRef)
		if err != nil {
			t.Fatal(err)
		}
		if string(input) != tc.want {
			t.Errorf("engine received %q, want %q", input, tc.want)
		}
	}
}

func TestRunEmptyPromptIsUsageError(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "unused.sock")
	for _, o := range []runOptions{{}, {args: []string{"-"}}, {args: []string{""}}} {
		r := runWith(t, socket, o, "")
		if r.code != 2 {
			t.Errorf("%v: status %d, want 2", o.args, r.code)
		}
	}
}

func TestRunInterruptCancelsTurn(t *testing.T) {
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": {enginetest.Reply(runAnswer)}})
	socket := serveRun(t, h)
	h.Hold("author")

	ctx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	var stdout, stderr syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runCommand(ctx, socket, runOptions{preset: "solo", args: []string{"q"}, stdinTerminal: true}, strings.NewReader(""), &stdout, &stderr)
	}()

	var turnID string
	deadline := time.Now().Add(enginetest.WaitTimeout)
	for turnID == "" {
		if m := acceptedLine.FindStringSubmatch(strings.SplitN(stderr.String(), "\n", 2)[0]); m != nil {
			turnID = m[1]
		} else if time.Now().After(deadline) {
			t.Fatalf("the turn was never accepted; stderr:\n%s", stderr.String())
		} else {
			time.Sleep(2 * time.Millisecond)
		}
	}
	h.WaitTurnState(turnID, "author_dispatched")
	interrupt()

	select {
	case code := <-done:
		if code != 130 {
			t.Fatalf("status %d, want 130; stderr:\n%s", code, stderr.String())
		}
	case <-time.After(enginetest.WaitTimeout):
		t.Fatal("run did not return after the interrupt")
	}
	h.WaitTurnState(turnID, "cancelled")
	if stdout.String() != "" {
		t.Fatalf("stdout %q, want nothing", stdout.String())
	}
	lines := withoutProgress(strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n"))
	if len(lines) != 2 || lines[1] != "cancelled  cancelled" {
		t.Fatalf("stderr lines %q, want the accepted line and %q", lines, "cancelled  cancelled")
	}
}

func TestRunWithoutEngine(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "engine.sock")
	r := runWith(t, socket, runOptions{args: []string{"q"}}, "")
	if r.code != 1 {
		t.Fatalf("status %d, want 1", r.code)
	}
	if !strings.Contains(r.stderr, socket) {
		t.Fatalf("stderr %q does not name the socket %s", r.stderr, socket)
	}
}

// roundsRoster is the harness roster with a revision limit of two and the
// default ceiling, so that a turn's recorded limit tells --rounds from its
// absence.
var roundsRoster = strings.Replace(enginetest.RosterTOML, "max_rounds = 0", "max_rounds = 2", 1)

// turnMaxRounds is the round limit the engine recorded for a review turn.
func turnMaxRounds(t *testing.T, socket, turnID string) int {
	t.Helper()
	reply, err := dialRun(t, socket).Turn(context.Background(), turnID)
	if err != nil {
		t.Fatal(err)
	}
	if reply.MaxRounds == nil {
		t.Fatalf("turn %s has no max_rounds", turnID)
	}
	return *reply.MaxRounds
}

func roundsFlagValue(t *testing.T, n int) roundsFlag {
	t.Helper()
	var f roundsFlag
	if err := f.Set(strconv.Itoa(n)); err != nil {
		t.Fatal(err)
	}
	return f
}

// roundsHarness serves a roster whose revision limit is two, with scripts
// for the turns one test submits.
func roundsHarness(t *testing.T) string {
	t.Helper()
	var authors, reviewers []fake.Step
	for range 8 {
		authors = append(authors, enginetest.Reply("an answer"))
		reviewers = append(reviewers, runApprove())
	}
	return serveRun(t, enginetest.New(t, roundsRoster, map[string][]fake.Step{"author": authors, "reviewer": reviewers}))
}

// runRoundsTurn runs one turn and returns the round limit the engine recorded
// for it and its conversation.
func runRoundsTurn(t *testing.T, socket string, o runOptions) (maxRounds int, conversation string) {
	t.Helper()
	o.args = []string{"q"}
	r := runWith(t, socket, o, "")
	if r.code != 0 {
		t.Fatalf("status %d; stderr:\n%s", r.code, r.stderr)
	}
	_, turn, conv := stderrLines(t, r, "review")
	return turnMaxRounds(t, socket, turn), conv
}

func TestRunRoundsReachesEngine(t *testing.T) {
	t.Run("new conversation", func(t *testing.T) {
		socket := roundsHarness(t)
		for _, want := range []int{5, 0} {
			if got, _ := runRoundsTurn(t, socket, runOptions{rounds: roundsFlagValue(t, want)}); got != want {
				t.Fatalf("--rounds %d: max_rounds %d", want, got)
			}
		}
		if got, _ := runRoundsTurn(t, socket, runOptions{}); got != 2 {
			t.Fatalf("no flag: max_rounds %d, want the roster's 2", got)
		}
	})
	t.Run("conversation", func(t *testing.T) {
		socket := roundsHarness(t)
		_, conv := runRoundsTurn(t, socket, runOptions{})
		for _, want := range []int{5, 0} {
			if got, _ := runRoundsTurn(t, socket, runOptions{conversation: conv, rounds: roundsFlagValue(t, want)}); got != want {
				t.Fatalf("--conversation --rounds %d: max_rounds %d", want, got)
			}
		}
	})
	t.Run("conversation without the flag", func(t *testing.T) {
		socket := roundsHarness(t)
		_, conv := runRoundsTurn(t, socket, runOptions{})
		if got, _ := runRoundsTurn(t, socket, runOptions{conversation: conv}); got != 2 {
			t.Fatalf("no flag: max_rounds %d, want the roster's 2", got)
		}
	})
}

func TestRunRoundsAboveCeilingIsRefused(t *testing.T) {
	roster := strings.Replace(enginetest.RosterTOML, "max_rounds = 0", "max_rounds = 1\nmax_rounds_ceiling = 1", 1)
	h := enginetest.New(t, roster, nil)
	socket := serveRun(t, h)

	r := runWith(t, socket, runOptions{rounds: roundsFlagValue(t, 3), args: []string{"q"}}, "")
	if r.code != 1 {
		t.Fatalf("status %d, want 1; stderr:\n%s", r.code, r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("stdout %q, want nothing", r.stdout)
	}
	if !strings.HasPrefix(r.stderr, "refused: "+wire.ErrorCodeMaxRounds) {
		t.Fatalf("stderr %q, want refused: %s", r.stderr, wire.ErrorCodeMaxRounds)
	}
}

// A --rounds that is not an integer or is outside 0 to 5 is a command-line
// error: status 2, and nothing is submitted (no engine is dialled).
func TestRunRoundsOutOfRangeIsUsageError(t *testing.T) {
	for _, arg := range []string{"x", "6", "-1"} {
		var errOut bytes.Buffer
		fs := flag.NewFlagSet("run", flag.ContinueOnError)
		fs.SetOutput(&errOut)
		if code := cmdRun(fs, []string{"--rounds", arg, "q"}); code != 2 {
			t.Fatalf("--rounds %s: status %d, want 2", arg, code)
		}
		if !strings.Contains(errOut.String(), "rounds") {
			t.Fatalf("--rounds %s: stderr %q does not name the flag", arg, errOut.String())
		}
	}
}
