package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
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
)

const runAnswer = "the answer is 42"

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

// runRig is an engine with the fake adapter, served on a socket.
type runRig struct {
	h      *enginetest.Harness
	socket string
}

func newRunRig(t *testing.T, authors []fake.Step, reviewers []fake.Step) *runRig {
	t.Helper()
	h := enginetest.New(t, enginetest.RosterTOML, map[string][]fake.Step{"author": authors, "reviewer": reviewers})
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
	return &runRig{h: h, socket: paths.Socket}
}

// syncBuffer is a buffer a test can read while the command writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (r *runRig) run(t *testing.T, opts runOptions, stdin string) (code int, stdout, stderr string) {
	t.Helper()
	opts.socket = r.socket
	var out, errw syncBuffer
	code = runTurn(context.Background(), opts, strings.NewReader(stdin), &out, &errw)
	return code, out.String(), errw.String()
}

func TestRunApprovedPrintsAnswer(t *testing.T) {
	r := newRunRig(t, []fake.Step{enginetest.Reply(runAnswer)}, []fake.Step{runApprove()})
	code, stdout, stderr := r.run(t, runOptions{args: []string{"what", "is", "it"}}, "")
	if code != 0 {
		t.Fatalf("status = %d, stderr %q", code, stderr)
	}
	if stdout != runAnswer+"\n" {
		t.Errorf("stdout = %q", stdout)
	}
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "turn ") || !strings.Contains(lines[0], "  conversation ") || !strings.HasSuffix(lines[0], "  preset review") || !strings.HasPrefix(lines[1], "approved") {
		t.Errorf("stderr = %q", stderr)
	}
	calls := r.h.Adapters["author"].Calls()
	if len(calls) == 0 {
		t.Fatal("author was not called")
	}
	req := calls[0].Request
	if len(req.Tools) != 0 {
		t.Errorf("author was offered tools without a workspace: %d", len(req.Tools))
	}
	if last := req.Messages[len(req.Messages)-1]; !strings.Contains(last.Content, "what is it") {
		t.Errorf("last message = %q", last.Content)
	}
}

func TestRunSoloIsUnreviewed(t *testing.T) {
	r := newRunRig(t, []fake.Step{enginetest.Reply(runAnswer)}, nil)
	code, stdout, stderr := r.run(t, runOptions{preset: "solo", args: []string{"q"}}, "")
	if code != 0 || stdout != runAnswer+"\n" {
		t.Fatalf("status %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "turn ") || !strings.HasPrefix(lines[1], "solo_complete") || !strings.HasSuffix(lines[1], "unreviewed (solo)") {
		t.Errorf("stderr = %q, want two lines ending in unreviewed (solo)", stderr)
	}
}

func TestRunIncompleteShowsBlockAndCandidateOnlyWhenAsked(t *testing.T) {
	for _, unapproved := range []bool{false, true} {
		r := newRunRig(t, []fake.Step{enginetest.Reply(runAnswer)}, []fake.Step{runBlock()})
		code, stdout, stderr := r.run(t, runOptions{args: []string{"q"}, unapproved: unapproved}, "")
		if code != 3 {
			t.Fatalf("unapproved=%v: status %d, stderr %q", unapproved, code, stderr)
		}
		if !strings.Contains(stderr, "incomplete") || !strings.Contains(stderr, ":b7 medium") {
			t.Errorf("unapproved=%v: stderr = %q", unapproved, stderr)
		}
		want := ""
		if unapproved {
			want = runAnswer + "\n"
		}
		if stdout != want {
			t.Errorf("unapproved=%v: stdout = %q, want %q", unapproved, stdout, want)
		}
	}
}

func TestRunUnknownPresetIsRefused(t *testing.T) {
	r := newRunRig(t, nil, nil)
	code, stdout, stderr := r.run(t, runOptions{preset: "nonesuch", args: []string{"q"}}, "")
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "refused: ") {
		t.Errorf("status %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestRunWorkspace(t *testing.T) {
	r := newRunRig(t, []fake.Step{enginetest.Reply(runAnswer), enginetest.Reply(runAnswer)}, []fake.Step{runApprove(), runApprove()})
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := r.run(t, runOptions{args: []string{"q"}, workspace: dir}, ""); code != 0 {
		t.Fatalf("status %d, stderr %q", code, stderr)
	}
	cl, err := client.Dial(context.Background(), r.socket, "test", "0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	reply, err := cl.Conversations(context.Background(), &dir, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Items) != 1 {
		t.Fatalf("conversations in %s: %d", dir, len(reply.Items))
	}

	code, _, stderr := r.run(t, runOptions{args: []string{"q"}, workspace: filepath.Join(dir, "missing")}, "")
	if code != 2 {
		t.Errorf("missing workspace: status %d, stderr %q", code, stderr)
	}
}

func TestRunWorkspaceIsMadeAbsolute(t *testing.T) {
	abs, err := runWorkspace(".")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(abs) {
		t.Errorf("workspace = %q", abs)
	}
	if got, err := runWorkspace(""); got != "" || err != nil {
		t.Errorf("no workspace: %q, %v", got, err)
	}
}

func TestRunContinuesConversation(t *testing.T) {
	r := newRunRig(t, []fake.Step{enginetest.Reply(runAnswer), enginetest.Reply(runAnswer), enginetest.Reply(runAnswer)}, []fake.Step{runApprove(), runApprove(), runApprove()})
	code, _, stderr := r.run(t, runOptions{args: []string{"first question"}}, "")
	if code != 0 {
		t.Fatalf("status %d, stderr %q", code, stderr)
	}
	_, after, _ := strings.Cut(stderr, "conversation ")
	conv, _, _ := strings.Cut(after, " ")
	if code, _, stderr := r.run(t, runOptions{args: []string{"second question"}, conversation: conv}, ""); code != 0 {
		t.Fatalf("second: status %d, stderr %q", code, stderr)
	}
	// The author adapter also receives a closing-record call after each turn,
	// whose timing varies; pick the call that carries the second prompt.
	var all strings.Builder
	found := false
	for _, c := range r.h.Adapters["author"].Calls() {
		msgs := c.Request.Messages
		if len(msgs) == 0 || msgs[len(msgs)-1].Content != "second question" {
			continue
		}
		found = true
		for _, m := range msgs {
			all.WriteString(m.Content)
		}
	}
	if !found {
		t.Fatal("no author request carries the second prompt")
	}
	if !strings.Contains(all.String(), "first question") {
		t.Error("the second turn's author request lacks the first turn's prompt")
	}
}

func TestRunPrompt(t *testing.T) {
	got, err := runPrompt(runOptions{args: []string{"a", "b", "c"}}, strings.NewReader("ignored"))
	if err != nil || got != "a b c" {
		t.Errorf("joined = %q, %v", got, err)
	}
	got, err = runPrompt(runOptions{args: []string{"-"}, stdinTerminal: true}, strings.NewReader("line 1\nline 2\n"))
	if err != nil || got != "line 1\nline 2\n" {
		t.Errorf("dash = %q, %v", got, err)
	}
	got, err = runPrompt(runOptions{}, strings.NewReader("piped"))
	if err != nil || got != "piped" {
		t.Errorf("no args = %q, %v", got, err)
	}
	if _, err := runPrompt(runOptions{stdinTerminal: true}, strings.NewReader("x")); err == nil {
		t.Error("terminal with no prompt: no error")
	}
	var out, errw bytes.Buffer
	if code := runTurn(context.Background(), runOptions{socket: "/nonexistent"}, strings.NewReader(""), &out, &errw); code != 2 {
		t.Errorf("empty prompt: status %d", code)
	}
}

func TestRunInterruptCancelsTurn(t *testing.T) {
	r := newRunRig(t, []fake.Step{enginetest.Reply(runAnswer)}, []fake.Step{runApprove()})
	r.h.Hold("author")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errw syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runTurn(ctx, runOptions{socket: r.socket, args: []string{"q"}}, strings.NewReader(""), &out, &errw)
	}()
	deadline := time.Now().Add(enginetest.WaitTimeout)
	for !strings.Contains(errw.String(), "turn ") {
		if time.Now().After(deadline) {
			t.Fatal("the turn was never accepted")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case code := <-done:
		if code != 130 {
			t.Errorf("status = %d, stderr %q", code, errw.String())
		}
	case <-time.After(enginetest.WaitTimeout):
		t.Fatal("run did not return after the interrupt")
	}
	turnID := strings.Fields(errw.String())[1]
	r.h.WaitTurnState(turnID, "cancelled")
	if out.String() != "" {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestRunNoSocket(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "none.sock")
	var out, errw bytes.Buffer
	code := runTurn(context.Background(), runOptions{socket: socket, args: []string{"q"}}, strings.NewReader(""), &out, &errw)
	if code != 1 || out.Len() != 0 || !strings.Contains(errw.String(), socket) {
		t.Errorf("status %d, stdout %q, stderr %q", code, out.String(), errw.String())
	}
}
