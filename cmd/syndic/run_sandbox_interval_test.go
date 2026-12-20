package main

import (
	"context"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// runChangingOptOutAtSubmit makes a conversation, then runs against it with
// another client setting the opt-out to optOut at the moment the run's submit
// reaches the proxy: after the run has started and before the engine sees its
// submit. It returns the run's result and the requests the run sent.
func runChangingOptOutAtSubmit(t *testing.T, startOptedOut, optOut bool) (runResult, []enginetest.SentRequest) {
	t.Helper()
	h := enginetest.New(t, enginetest.RosterTOML+sandboxKeyTrue, soloAnswers(2))
	sock, log := serveRecorded(t, h, true)
	conv := optedOutConversation(t, sock, startOptedOut)
	direct, ok := directSockets.Load(sock)
	if !ok {
		t.Fatal("no direct socket")
	}
	other := dialRun(t, direct.(string))
	fired := false
	log.Before(func(r enginetest.SentRequest) {
		if r.Type != wire.RequestSubmit || fired {
			return
		}
		fired = true
		if _, err := other.SetConversationSandbox(context.Background(), conv, optOut); err != nil {
			t.Error(err)
		}
	})
	mark := log.Mark()
	r := runWith(t, sock, runOptions{preset: "solo", conversation: conv, args: []string{"again"}}, "")
	if !fired {
		t.Fatal("the submit never passed the proxy")
	}
	return r, log.Since(mark)
}

func assertNoSandboxRead(t *testing.T, sent []enginetest.SentRequest) {
	t.Helper()
	for _, s := range sent {
		if s.Type == wire.RequestConversationSandbox {
			t.Fatalf("run sent a %s request", s.Type)
		}
	}
}

// Line 25a: an opt-out given after the run started and before its submit is
// printed, from the submit's reply; one removed in that interval is not.
func TestRunPrintsTheOptOutGivenBeforeItsSubmit(t *testing.T) {
	r, sent := runChangingOptOutAtSubmit(t, false, true)
	if !hasLine(r.stderr, noSandboxLine) {
		t.Fatalf("no sandbox line missing:\n%s", r.stderr)
	}
	assertNoSandboxRead(t, sent)
}

func TestRunPrintsNothingForAnOptOutRemovedBeforeItsSubmit(t *testing.T) {
	r, sent := runChangingOptOutAtSubmit(t, true, false)
	if strings.Contains(r.stderr, "sandbox") {
		t.Fatalf("stderr names the sandbox:\n%s", r.stderr)
	}
	assertNoSandboxRead(t, sent)
}

const unsandboxedRefusalRoster = `
[mcp.zloc]
transport = "stdio"
command = "zloc-server"
timeout_s = 1
[mcp.zloc.tools]
alpha = "read"

[presets.execsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read", "exec"]

[presets.locsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:zloc"]
`

// The two refusals of CS-08 are printed with the preset and, for the local
// server, the server.
func TestRunPrintsTheUnsandboxedSoloRefusals(t *testing.T) {
	be := sandbox.NewFake(sandbox.Caps(sandbox.F, sandbox.N1, sandbox.N2, sandbox.P, sandbox.D), sandbox.FakeSelfTestScripts("", false)...)
	unconf := sandbox.NewFakeUnconfined(sandbox.FakeScript{})
	roster := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
	h := enginetest.New(t, roster+sandboxKeyTrue+unsandboxedRefusalRoster, soloAnswers(2),
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithExecFakes(engine.ExecOptions{
			Shells:   []string{"/bin/sh"},
			SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
		}, be, unconf))
	socket := serveRun(t, h)
	conv := optedOutConversation(t, socket, true)

	for preset, want := range map[string]string{
		"execsolo": "refused: solo_exec_unsandboxed: preset execsolo\n",
		"locsolo":  "refused: solo_local_server_unsandboxed: preset locsolo, server zloc\n",
	} {
		r := runWith(t, socket, runOptions{preset: preset, conversation: conv, args: []string{"x"}}, "")
		if r.code != runExitFailed || r.stderr != want {
			t.Fatalf("%s: status %d, stderr %q, want %q", preset, r.code, r.stderr, want)
		}
	}
}
