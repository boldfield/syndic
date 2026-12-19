package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// The tests of v26 delta section 4's two refusals, solo_exec_unsandboxed and
// solo_local_server_unsandboxed (CS-08), on the fake adapter and the fake
// sandbox backend.

const localServerRoster = `
[mcp.zloc]
transport = "stdio"
command = "zloc-server"
timeout_s = 1
[mcp.zloc.tools]
alpha = "read"

[mcp.bloc]
transport = "stdio"
command = "bloc-server"
timeout_s = 1
[mcp.bloc.tools]
alpha = "read"

[mcp.arun]
transport = "stdio"
command = "arun-server"
instance = "run"
timeout_s = 1
[mcp.arun.tools]
alpha = "read"

[presets.locsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:zloc", "mcp:bloc/alpha"]

[presets.runsolo]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:arun"]

[presets.locreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:bloc"]
`

var allServersPinned = []string{"docs", "zloc", "bloc", "arun"}

func refusalScripts() map[string][]fake.Step {
	steps := make([]fake.Step, 6)
	approvals := make([]fake.Step, 6)
	for i := range steps {
		steps[i] = enginetest.Reply(authorText)
		approvals[i] = approveStep()
	}
	return map[string][]fake.Step{"author": steps, "reviewer": approvals}
}

// sandboxRefusalFixture is an engine, the fake backend it starts commands and
// servers on, and how often a listing was made, as they stood after start.
type sandboxRefusalFixture struct {
	h       *enginetest.Harness
	be      *sandbox.Fake
	unconf  *sandbox.Fake
	listed  *int
	starts  int
	ustarts int
	listed0 int
	ws      string
}

// execLocalRoster adds a turn-instance local server and the solo presets
// that grant it to an exec roster: one that also holds exec, one that grants
// the whole server, one that grants a single tool of it.
const execLocalRoster = `
[mcp.zloc]
transport = "stdio"
command = "zloc-server"
timeout_s = 1
[mcp.zloc.tools]
alpha = "read"

[presets.execloc]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read", "exec", "mcp:zloc"]

[presets.wholeloc]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:zloc"]

[presets.toolloc]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["mcp:zloc/alpha"]
`

func localServerFixture(t *testing.T, key string, pin []string) *sandboxRefusalFixture {
	t.Helper()
	f := &sandboxRefusalFixture{be: sandbox.NewFake(allCaps), unconf: sandbox.NewFakeUnconfined(sandbox.FakeScript{}), listed: new(int)}
	c := mcpCallHarness{
		roster:  mcpCallRoster + localServerRoster + key,
		scripts: refusalScripts(),
		pin:     pin,
		listErr: func(_ context.Context, _ string) error { *f.listed++; return nil },
		opts:    []enginetest.Option{enginetest.WithExecFakes(engine.ExecOptions{}, f.be, f.unconf)},
	}
	f.h, _ = c.start(t)
	f.mark()
	return f
}

func execFixture(t *testing.T, key string) *sandboxRefusalFixture {
	t.Helper()
	return execFixtureWith(t, key, refusalScripts())
}

func execFixtureWith(t *testing.T, key string, scripts map[string][]fake.Step) *sandboxRefusalFixture {
	t.Helper()
	f := &sandboxRefusalFixture{be: passingBackend(allCaps), unconf: sandbox.NewFakeUnconfined(sandbox.FakeScript{}), listed: new(int)}
	fakeList := mcpFakeList(client2026, mcpToolJSON("alpha", "searches"))
	opts := append(refereeOpts(), enginetest.WithExecFakes(engine.ExecOptions{
		Shells:   []string{fakeShell(t, "bash")},
		SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()},
	}, f.be, f.unconf),
		enginetest.WithMCP(engine.MCPOptions{List: func(ctx context.Context, name string, cfg config.MCPServer, o mcp.ListOptions) (engine.MCPListed, error) {
			*f.listed++
			return fakeList(ctx, name, cfg, o)
		}}))
	f.h = enginetest.New(t, execRoster(key+execLocalRoster), scripts, opts...)
	f.mark()
	return f
}

func (f *sandboxRefusalFixture) mark() {
	f.starts, f.ustarts, f.listed0 = len(f.be.Starts()), len(f.unconf.Starts()), *f.listed
}

// untouched asserts the refusal created and started nothing.
func (f *sandboxRefusalFixture) untouched(t *testing.T) {
	t.Helper()
	if n := turnsOf(t, f.h); n != 0 {
		t.Fatalf("%d turns after a refusal", n)
	}
	f.noProcesses(t)
}

// noProcesses asserts nothing was started, confined or not, and no listing
// was made, since the fixture was marked.
func (f *sandboxRefusalFixture) noProcesses(t *testing.T) {
	t.Helper()
	if n := len(f.be.Starts()); n != f.starts {
		t.Fatalf("%d confined processes started after a refusal, %d before", n, f.starts)
	}
	if n := len(f.unconf.Starts()); n != f.ustarts {
		t.Fatalf("%d unconfined processes started after a refusal, %d before", n, f.ustarts)
	}
	if *f.listed != f.listed0 {
		t.Fatalf("%d listings made after a refusal", *f.listed-f.listed0)
	}
}

// optedOut is a conversation holding a stored opt-out, whatever the roster
// says of it now.
func (f *sandboxRefusalFixture) optedOut(t *testing.T, creationID string) string {
	t.Helper()
	conv := newConv(t, f.h.Engine, creationID)
	if err := f.h.Store.Tx(func(tx *journal.Tx) error {
		_, err := tx.ChangeConversationSandbox(conv, true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return conv
}

// inConversation is a submit to conv, whose workspace is the fixture's.
func (f *sandboxRefusalFixture) inConversation(t *testing.T, preset, id, conv string) wire.SubmitRequest {
	t.Helper()
	if f.ws == "" {
		f.ws = workspaceDir(t)
	}
	req := toolReq(id, preset, f.ws)
	req.ConversationID = &conv
	return req
}

func wantUnsandboxed(t *testing.T, err error, code, preset, server string) {
	t.Helper()
	we := wantRefusal(t, err, code)
	if we.Preset == nil || *we.Preset != preset {
		t.Fatalf("refusal preset = %v, want %q", we.Preset, preset)
	}
	switch {
	case server == "" && we.Server != nil:
		t.Fatalf("refusal names server %q", *we.Server)
	case server != "" && (we.Server == nil || *we.Server != server):
		t.Fatalf("refusal server = %v, want %q", we.Server, server)
	}
}

// Line 9a and the section 5 test of state: a solo preset that holds exec is
// refused for a turn that would be recorded none, with nothing created, and
// admitted for a sandboxed conversation and for a preset that is not solo.
func TestSoloExecRefusedForATurnRecordedNone(t *testing.T) {
	f := execFixture(t, keyTrue)
	conv := f.optedOut(t, "c1")
	_, err := f.h.Engine.Submit(f.inConversation(t, "exec", "s1", conv))
	wantUnsandboxed(t, err, wire.ErrorCodeSoloExecUnsandboxed, "exec", "")
	f.untouched(t)

	sandboxed := newConv(t, f.h.Engine, "c2")
	reply, err := f.h.Engine.Submit(f.inConversation(t, "exec", "s2", sandboxed))
	if err != nil {
		t.Fatal(err)
	}
	if reply.Sandbox != "" || reply.OptOutNotApplied {
		t.Fatalf("a sandboxed turn's reply = %+v", reply)
	}
	waitEnded(t, f.h, reply.TurnID)

	reply, err = f.h.Engine.Submit(f.inConversation(t, "review", "s3", conv))
	if err != nil {
		t.Fatalf("a review preset in an opted-out conversation: %v", err)
	}
	if reply.Sandbox != "none" {
		t.Fatalf("reply sandbox = %q, want none", reply.Sandbox)
	}
	waitEnded(t, f.h, reply.TurnID)
}

// Line 9a: busy and a manifest hash that does not match are refused for their
// own reason; a replay of an admitted submission returns its turn whatever
// the opt-out now is.
func TestSoloExecRefusalComesAfterEarlierTests(t *testing.T) {
	f := execFixture(t, keyTrue)
	conv := f.optedOut(t, "c1")
	release := f.h.Hold("author")
	open, err := f.h.Engine.Submit(f.inConversation(t, "solo", "open", conv))
	if err != nil {
		t.Fatal(err)
	}
	f.h.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)
	_, err = f.h.Engine.Submit(f.inConversation(t, "exec", "s1", conv))
	_ = wantRefusal(t, err, wire.ErrorCodeBusy)

	wrong := "not-the-manifest-hash"
	req := f.inConversation(t, "exec", "s2", conv)
	req.RequireManifestHash = &wrong
	_, err = f.h.Engine.Submit(req)
	_ = wantRefusal(t, err, wire.ErrorCodeConfigChanged)
	release()
	waitEnded(t, f.h, open.TurnID)

	// With nothing open the same mismatch is still the refusal.
	_, err = f.h.Engine.Submit(req)
	_ = wantRefusal(t, err, wire.ErrorCodeConfigChanged)
	_, err = f.h.Engine.Submit(f.inConversation(t, "exec", "s3", conv))
	_ = wantRefusal(t, err, wire.ErrorCodeSoloExecUnsandboxed)

	// A replay of an admitted submission, the opt-out set since.
	later := newConv(t, f.h.Engine, "c2")
	admitted := f.inConversation(t, "exec", "r1", later)
	first, err := f.h.Engine.Submit(admitted)
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, f.h, first.TurnID)
	if _, err := f.h.Engine.ConversationSandbox(sandboxSet(later, true)); err != nil {
		t.Fatal(err)
	}
	again, err := f.h.Engine.Submit(admitted)
	if err != nil || again.TurnID != first.TurnID {
		t.Fatalf("replay = %+v, %v; want turn %s", again, err, first.TurnID)
	}
}

// Line 13: a solo preset that grants a local server with a turn instance is
// refused for a turn recorded none under a roster that requires the sandbox,
// by the grants as configured, the first server in bytewise order named.
func TestSoloLocalServerRefusedForATurnRecordedNone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		key     string
		pin     []string
		preset  string
		sandbox bool // the conversation is sandboxed
		server  string
	}{
		{"pinned", keyTrue, allServersPinned, "locsolo", false, "bloc"},
		{"unpinned grants are refused all the same", keyTrue, []string{"docs"}, "locsolo", false, "bloc"},
		{"a sandboxed conversation", keyTrue, allServersPinned, "locsolo", true, ""},
		{"run instances only", keyTrue, allServersPinned, "runsolo", false, ""},
		{"a remote server only", keyTrue, allServersPinned, "mcpsolo", false, ""},
		{"a preset that is not solo", keyTrue, allServersPinned, "locreview", false, ""},
		{"roster sandbox none", noneKey, allServersPinned, "locsolo", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := localServerFixture(t, tc.key, tc.pin)
			conv := f.optedOut(t, "c1")
			if tc.sandbox {
				conv = newConv(t, f.h.Engine, "c2")
			}
			reply, err := f.h.Engine.Submit(f.inConversation(t, tc.preset, "s1", conv))
			if tc.server != "" {
				wantUnsandboxed(t, err, wire.ErrorCodeSoloLocalServerUnsandboxed, tc.preset, tc.server)
				f.untouched(t)
				return
			}
			if err != nil {
				t.Fatalf("refused: %v", err)
			}
			waitEnded(t, f.h, reply.TurnID)
		})
	}
}

// Line 13 and the carried review: a granted tool names its server alone, and
// the refusal does not wait for a listing; busy and a manifest mismatch come
// first.
func TestSoloLocalServerRefusalComesAfterEarlierTests(t *testing.T) {
	f := localServerFixture(t, keyTrue, allServersPinned)
	conv := f.optedOut(t, "c1")
	release := f.h.Hold("author")
	open, err := f.h.Engine.Submit(f.inConversation(t, "solo", "open", conv))
	if err != nil {
		t.Fatal(err)
	}
	f.h.WaitTurnState(open.TurnID, engine.StateAuthorDispatched)
	_, err = f.h.Engine.Submit(f.inConversation(t, "locsolo", "s1", conv))
	_ = wantRefusal(t, err, wire.ErrorCodeBusy)
	wrong := "not-the-manifest-hash"
	req := f.inConversation(t, "locsolo", "s2", conv)
	req.RequireManifestHash = &wrong
	_, err = f.h.Engine.Submit(req)
	_ = wantRefusal(t, err, wire.ErrorCodeConfigChanged)
	release()
	waitEnded(t, f.h, open.TurnID)

	// With nothing open and the hash matching, the same request is refused
	// for the local server.
	f.mark()
	_, err = f.h.Engine.Submit(f.inConversation(t, "locsolo", "s3", conv))
	wantUnsandboxed(t, err, wire.ErrorCodeSoloLocalServerUnsandboxed, "locsolo", "bloc")
	if n := turnsOf(t, f.h); n != 1 {
		t.Fatalf("%d turns, want the open turn alone", n)
	}
	f.noProcesses(t)
}

// Line 13a: the whole server and a single tool of it are each refused on
// their own, and a preset that holds exec and grants such a server is
// refused solo_exec_unsandboxed, naming no server.
func TestSoloLocalServerGrantFormsAndExecFirst(t *testing.T) {
	for _, tc := range []struct{ preset, code, server string }{
		{"wholeloc", wire.ErrorCodeSoloLocalServerUnsandboxed, "zloc"},
		{"toolloc", wire.ErrorCodeSoloLocalServerUnsandboxed, "zloc"},
		{"execloc", wire.ErrorCodeSoloExecUnsandboxed, ""},
	} {
		t.Run(tc.preset, func(t *testing.T) {
			f := execFixture(t, keyTrue)
			conv := f.optedOut(t, "c1")
			_, err := f.h.Engine.Submit(f.inConversation(t, tc.preset, "s1", conv))
			wantUnsandboxed(t, err, tc.code, tc.preset, tc.server)
			f.untouched(t)
		})
	}
}

// Line 13a and the table's last row: a stored opt-out the roster no longer
// permits records the turn required, so neither refusal arises, and the reply
// says the opt-out was not applied. This is a fixture of its own: the roster
// requires the sandbox, the key is false, and the opt-out is stored.
func TestSoloPresetsAdmittedUnderAWithdrawnKey(t *testing.T) {
	check := func(t *testing.T, f *sandboxRefusalFixture, preset string) {
		conv := f.optedOut(t, "c1")
		reply, err := f.h.Engine.Submit(f.inConversation(t, preset, "s1", conv))
		if err != nil {
			t.Fatal(err)
		}
		if reply.Sandbox != "" || !reply.OptOutNotApplied {
			t.Fatalf("reply = %+v, want required and opt_out_not_applied", reply)
		}
		waitEnded(t, f.h, reply.TurnID)
	}
	t.Run("exec", func(t *testing.T) { check(t, execFixture(t, keyFalse), "exec") })
	t.Run("local server", func(t *testing.T) {
		check(t, localServerFixture(t, keyFalse, allServersPinned), "locsolo")
	})
}

// A retry meets the same tests: a retry of a turn naming a solo preset that
// holds exec, or one that grants a local server, to a conversation whose turn
// would be recorded none, is refused and creates no turn.
func TestRetryMeetsTheUnsandboxedRefusal(t *testing.T) {
	for _, tc := range []struct{ preset, code, server string }{
		{"exec", wire.ErrorCodeSoloExecUnsandboxed, ""},
		{"wholeloc", wire.ErrorCodeSoloLocalServerUnsandboxed, "zloc"},
	} {
		t.Run(tc.preset, func(t *testing.T) {
			scripts := map[string][]fake.Step{
				"author":   {enginetest.Reply(authorText), enginetest.Reply(authorText)},
				"reviewer": {blockStep("b1"), blockStep("b2")},
			}
			f := execFixtureWith(t, keyTrue, scripts)
			conv := f.optedOut(t, "c1")
			source, err := f.h.Engine.Submit(f.inConversation(t, "review", "s1", conv))
			if err != nil {
				t.Fatal(err)
			}
			if row := waitEnded(t, f.h, source.TurnID); row.TerminalState != engine.StateIncomplete {
				t.Fatalf("source ended %q", row.TerminalState)
			}
			f.mark()
			preset := tc.preset
			req := retryReq("r1", source.TurnID)
			req.Preset = &preset
			_, err = f.h.Engine.Submit(req)
			wantUnsandboxed(t, err, tc.code, tc.preset, tc.server)
			if n := turnsOf(t, f.h); n != 1 {
				t.Fatalf("%d turns, want the source alone", n)
			}
			f.noProcesses(t)
		})
	}
}

// A candidate either test would refuse is inadmissible, with the refusal
// recorded as v11 records any; the same candidate is admissible in a
// sandboxed conversation. A solo candidate cannot hold exec (the selector's
// floor), so the candidate here grants a local server.
func TestSelectedSubmitExcludesAnUnsandboxedCandidate(t *testing.T) {
	roster := refereeRosterOver(selectorRoster("", keyTrue+`
[mcp.loc]
transport = "stdio"
command = "loc-server"
timeout_s = 1
[mcp.loc.tools]
alpha = "read"
`), "")
	roster = strings.Replace(roster,
		"[presets.solo]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\n",
		"[presets.solo]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"mcp:loc\"]\n", 1)
	f := &sandboxRefusalFixture{be: sandbox.NewFake(allCaps), listed: new(int)}
	opts := append(refereeOpts(),
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithExec(engine.ExecOptions{Backend: f.be}),
		enginetest.WithMCP(engine.MCPOptions{List: mcpFakeList(client2026, mcpToolJSON("alpha", "searches"))}),
		enginetest.NoStart())
	f.h = enginetest.New(t, roster, reviewedScripts(), opts...)
	mcpPinServers(t, f.h.RosterPath, []string{"loc"}, mcpToolJSON("alpha", "searches"))
	if err := f.h.Engine.Start(); err != nil {
		t.Fatal(err)
	}

	conv := f.optedOut(t, "c1")
	req := selectReq("s1", "q")
	req.ConversationID = &conv
	reply, err := f.h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Sandbox != "none" {
		t.Fatalf("reply sandbox = %q, want none", reply.Sandbox)
	}
	waitEnded(t, f.h, reply.TurnID)
	sel := selectionOf(t, f.h, reply.TurnID)
	if excludedNames(sel) != "solo" || sel.Excluded[0].Refusal != "solo_local_server_unsandboxed:solo:loc" {
		t.Fatalf("selection = %+v", sel)
	}

	sandboxed := newConv(t, f.h.Engine, "c2")
	req = selectReq("s2", "q")
	req.ConversationID = &sandboxed
	reply, err = f.h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	waitEnded(t, f.h, reply.TurnID)
	if sel := selectionOf(t, f.h, reply.TurnID); len(sel.Excluded) != 0 {
		t.Fatalf("a sandboxed conversation excluded %+v", sel.Excluded)
	}
}
