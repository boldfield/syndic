package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/lockfile"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/server"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/x/ansi"
)

// The apply question and the participants tab of v26 (section 7), driven
// through a real engine and server: the fake adapter stages an effect of a
// local MCP server, the fake sandbox backend stands for confinement, the engine
// is started again on the same journal under the roster of the apply, and the
// TUI attached to it draws what that connection's turn and participants
// replies give.

const (
	// whereExecPreset grants exec, so a run's manifest records the roster's
	// sandbox (v7 section 3) and a turn from before the migration has a state.
	whereExecPreset = `
[presets.execreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["read", "exec"]
`
	whereRequired      = whereExecPreset
	whereRequiredOptIn = whereExecPreset + "\n[tools.exec]\nconversation_opt_out = true\n"
	whereNone          = whereExecPreset + "\n[tools.exec]\nsandbox = \"none\"\n"
	// whereMCPOnlyNone is sandbox = "none" with no preset granting exec.
	whereMCPOnlyNone = "\n[tools.exec]\nsandbox = \"none\"\n"

	// The exec_sandbox member of the admitting run's manifest; unknown has none.
	whereManifestNone     = `{"backend":"none","config":{},"presets":{},"proxy":false,"notice":"n"}`
	whereManifestRequired = `{"backend":"bwrap","config":{},"presets":{},"proxy":false}`
	whereManifestUnknown  = ``
)

// whereRoster is the harness roster with one local server, docs, of the given
// instance whose alpha tool is an effect, a remote server, web, whose beta
// tool is one too, a review preset granting both, and extra roster text.
func whereRoster(instance, extra string) string {
	// MCP tools and exec need a referee on the author's endpoint.
	base := strings.Replace(enginetest.RosterTOML, `models = ["llama2", "llama3"]`, `models = ["llama2", "llama3", "refmodel"]
referee_model = "refmodel"`, 1)
	return base + `
[mcp]
max_argument_bytes = 64
max_calls = 20
max_effects = 8
max_reviewer_calls = 1

[mcp.docs]
transport = "stdio"
command = "docs-server"
instance = "` + instance + `"
timeout_s = 1
[mcp.docs.tools]
alpha = "effect"

[mcp.web]
transport = "http"
url = "https://mcp.example.com/mcp"
timeout_s = 1
[mcp.web.tools]
beta = "effect"

[presets.mcpreview]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]
tools = ["mcp:docs", "mcp:web"]
` + extra + `
[tools]
max_result_bytes = 100000
`
}

func whereToolJSON(name string) string {
	return `{"name":"` + name + `","description":"does","inputSchema":{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}}`
}

// whereStart builds and starts an engine under roster, on prev's journal when
// prev is set, with every server listing its one tool and the tools pinned.
func whereStart(t *testing.T, roster string, scripts map[string][]fake.Step, prev *enginetest.Harness) *enginetest.Harness {
	t.Helper()
	list := func(_ context.Context, server string, cfg config.MCPServer, o mcp.ListOptions, state string) (engine.MCPListed, error) {
		tool := "beta"
		if server == "docs" {
			tool = "alpha"
		}
		l, err := mcp.ListTools(func(string) (json.RawMessage, error) {
			return json.RawMessage(`{"tools":[` + whereToolJSON(tool) + `]}`), nil
		}, o)
		id := "policy-confined"
		if cfg.Transport != config.MCPTransportStdio {
			id = "remote"
		} else if state == journal.TurnSandboxNone || (cfg.Instance == config.MCPInstanceRun && strings.Contains(roster, `sandbox = "none"`)) {
			id = "policy-unconfined"
		}
		return engine.MCPListed{Listing: l, Revision: "2025-06-18", Identity: id}, err
	}
	opts := []enginetest.Option{
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithExec(engine.ExecOptions{Backend: sandbox.NewFake(sandbox.Caps(sandbox.F, sandbox.N1, sandbox.N2, sandbox.P, sandbox.D))}),
		enginetest.WithMCP(engine.MCPOptions{
			List: func(ctx context.Context, s string, cfg config.MCPServer, o mcp.ListOptions) (engine.MCPListed, error) {
				return list(ctx, s, cfg, o, "")
			},
			ListFor: func(ctx context.Context, req engine.MCPListRequest) (engine.MCPListed, error) {
				return list(ctx, req.Server, req.Config, req.Options, req.SandboxState)
			},
			Call: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
				return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: "done"}}
			},
			Preflight: func(context.Context, engine.MCPCallRequest) error { return nil },
		}),
		enginetest.NoStart(),
	}
	if prev != nil {
		prev.Crash()
		opts = append(opts, enginetest.OnJournalOf(prev))
	}
	h := enginetest.New(t, roster, scripts, opts...)
	path := h.RosterPath[:strings.LastIndex(h.RosterPath, "/")+1] + mcp.PinFileName
	snap, _, err := mcp.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for server, tool := range map[string]string{"docs": "alpha", "web": "beta"} {
		def, err := mcp.BuildDefinition([]byte(whereToolJSON(tool)), 0)
		if err != nil {
			t.Fatal(err)
		}
		if snap, err = snap.Set(server, def); err != nil {
			t.Fatal(err)
		}
	}
	if err := snap.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Start(); err != nil {
		t.Fatal(err)
	}
	return h
}

// whereStep is the author's tool step staging one effect of docs and then
// one of web.
func whereStep() fake.Step {
	call := func(id, name string) transport.ToolCall {
		return transport.ToolCall{ID: id, Type: "function", Function: transport.ToolCallFunction{Name: name, Arguments: `{"q":"a"}`}}
	}
	return fake.Step{
		Kind:            fake.StepKindReply,
		Status:          transport.StatusToolCalls,
		TransportStatus: transport.TransportStatusOK,
		ToolCalls:       []transport.ToolCall{call("c0", "mcp_0_alpha"), call("c1", "mcp_1_beta")},
		Build:           func(transport.CompleteRequest) string { return "using tools" },
	}
}

// whereCase is one apply question: the roster the effect is staged under, the
// turn's state column and the exec_sandbox of the admitting run's manifest as
// they are then made to read (left as written when stage is "recorded"), and
// the roster of the apply.
type whereCase struct {
	name     string
	instance string
	staging  string
	stage    string // "recorded", or "" for a turn from before the migration
	manifest string
	applying string
	want     string
}

// whereRig is a staged turn, the engine started under the roster of the
// apply, its server, and a TUI attached to the conversation.
type whereRig struct {
	d     *driver
	h     *enginetest.Harness
	paths lockfile.Paths
	stop  func()
	turn  string
}

func startWhereRig(t *testing.T, c whereCase, optOut bool) *whereRig {
	return startWhereRigOn(t, c, optOut, func(e server.Engine) server.Engine { return e })
}

// startWhereRigOn is startWhereRig with the server answering through wrap.
func startWhereRigOn(t *testing.T, c whereCase, optOut bool, wrap func(server.Engine) server.Engine) *whereRig {
	t.Helper()
	asciiProfile(t)
	h := whereStart(t, whereRoster(c.instance, c.staging), map[string][]fake.Step{
		"author":   {whereStep(), enginetest.Reply(answerText)},
		"reviewer": {approve()},
	}, nil)
	dir := t.TempDir()
	preset := "mcpreview"
	req := wire.SubmitRequest{SubmissionID: "s1", Input: "stage it", Preset: &preset, Workspace: dir}
	if optOut {
		conv, err := h.Engine.CreateConversation(engine.ConversationCreation{CreationID: "c1", Workspace: &dir})
		if err != nil {
			t.Fatal(err)
		}
		on := true
		if _, err := h.Engine.ConversationSandbox(engine.ConversationSandboxChange{ID: conv.ConversationID, OptOut: &on}); err != nil {
			t.Fatal(err)
		}
		req.ConversationID = &conv.ConversationID
	}
	reply, err := h.Engine.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	h.WaitTurnState(reply.TurnID, engine.StateApproved)
	if c.stage == "" {
		// The turn as an engine from before the migration left it: no state
		// column, and the admitting run's manifest as given.
		conn := h.DB.Conn()
		h.Crash()
		for _, q := range []string{
			// A write the engine had begun may still hold the journal: wait for it.
			`PRAGMA busy_timeout = 10000`,
			`DROP TRIGGER IF EXISTS turns_sandbox_state_immutable`,
			`DROP TRIGGER IF EXISTS runs_manifest_immutable`,
		} {
			if _, err := conn.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := conn.Exec(`UPDATE turns SET sandbox_state = NULL WHERE id = ?`, reply.TurnID); err != nil {
			t.Fatal(err)
		}
		set := `UPDATE runs SET manifest = json_remove(manifest, '$.exec_sandbox') WHERE id = (SELECT run_id FROM turns WHERE id = ?)`
		args := []any{reply.TurnID}
		if c.manifest != "" {
			set = `UPDATE runs SET manifest = json_set(manifest, '$.exec_sandbox', json(?)) WHERE id = (SELECT run_id FROM turns WHERE id = ?)`
			args = []any{c.manifest, reply.TurnID}
		}
		if _, err := conn.Exec(set, args...); err != nil {
			t.Fatal(err)
		}
	}
	h2 := whereStart(t, whereRoster(c.instance, c.applying), nil, h)
	paths := newPaths(t)
	stop := serveNames(t, paths, wrap(h2.Engine), h2, nil)
	d := attachDriver(t, paths, dir, WithConversation(reply.ConversationID, []string{reply.TurnID}))
	return &whereRig{d: d, h: h2, paths: paths, stop: stop, turn: reply.TurnID}
}

// restart stops the server and the engine and starts an engine under the
// roster of instance and extra on the same journal, served on the same socket.
func (r *whereRig) restart(instance, extra string) {
	r.d.t.Helper()
	r.stop()
	r.h = whereStart(r.d.t, whereRoster(instance, extra), nil, r.h)
	r.stop = serveNames(r.d.t, r.paths, r.h.Engine, r.h, nil)
}

// openQuestion waits for the turn's record to be read on this connection,
// opens the apply form and returns the question as drawn by View.
func (r *whereRig) openQuestion() string {
	r.d.t.Helper()
	r.d.until("the turn's record read on this connection", func(string) bool {
		return r.d.app.effectWhereOf(r.turn) == whereShown && len(r.d.app.state.Turns[r.turn].Effects) == 2
	})
	return r.openForm()
}

// openForm opens the apply form once the turn's record is settled and returns
// the question as drawn by View.
func (r *whereRig) openForm() string {
	r.d.t.Helper()
	r.d.until("every event handled and the turn's record settled", func(string) bool {
		target, err := r.h.Store.MaxSeq()
		if err != nil {
			r.d.t.Fatal(err)
		}
		return r.d.app.state.ConnState == ConnStateConnected && r.d.app.state.LastSeq >= target &&
			r.d.app.settled(r.turn) && len(r.d.app.state.Turns[r.turn].Effects) == 2
	})
	r.d.typeLine("/apply")
	var out string
	r.d.until("the apply question", func(v string) bool {
		out = flat(ansi.Strip(v))
		return r.d.app.applyForm != nil && strings.Contains(out, "web.beta")
	})
	return out
}

// whereCases is every case of section 7's apply question: the four
// destinations and section 6's four rules, sandbox_policy_changed in both
// directions, and an MCP-only roster with sandbox = "none".
var whereCases = []whereCase{
	{"an apply's process, confined", "turn", whereRequired, "recorded", "", whereRequired,
		"if the call is made, it goes to a process started for this apply, confined (the turn is recorded required)"},
	{"an apply's process, unconfined", "turn", whereNone, "recorded", "", whereNone,
		"if the call is made, it goes to a process started for this apply, unconfined (the turn is recorded none)"},
	{"the run instance, confined", "run", whereRequired, "recorded", "", whereRequired,
		`if the call is made, it goes to the shared run instance, confined (the roster has sandbox = "required")`},
	{"the run instance, unconfined", "run", whereNone, "recorded", "", whereNone,
		`if the call is made, it goes to the shared run instance, unconfined (the roster has sandbox = "none")`},
	{"opt-out not permitted", "turn", whereNone, "recorded", "", whereRequired,
		"the call will not be made: sandbox_opt_out_not_permitted"},
	{"sandbox not available", "turn", whereRequired, "recorded", "", whereNone,
		"the call will not be made: sandbox_not_available"},
	{"state unknown", "turn", whereRequired, "", whereManifestUnknown, whereRequired,
		"the call will not be made: sandbox_state_unknown"},
	{"state unknown, run instance", "run", whereRequired, "", whereManifestUnknown, whereRequired,
		"the call will not be made: sandbox_state_unknown"},
	{"policy changed, none to required", "run", whereNone, "", whereManifestNone, whereRequired,
		"the call will not be made: sandbox_policy_changed"},
	{"policy changed, required to none", "run", whereRequired, "", whereManifestRequired, whereNone,
		"the call will not be made: sandbox_policy_changed"},
	{"before the migration, unchanged", "run", whereRequired, "", whereManifestRequired, whereRequired,
		`if the call is made, it goes to the shared run instance, confined (the roster has sandbox = "required")`},
	{"MCP-only roster none, run instance", "run", whereMCPOnlyNone, "recorded", "", whereMCPOnlyNone,
		`if the call is made, it goes to the shared run instance, unconfined (the roster has sandbox = "none")`},
	{"MCP-only roster none, apply's process", "turn", whereMCPOnlyNone, "recorded", "", whereMCPOnlyNone,
		"if the call is made, it goes to a process started for this apply, unconfined (the turn is recorded none)"},
	{"MCP-only roster none, recorded required", "turn", whereRequired, "recorded", "", whereMCPOnlyNone,
		"the call will not be made: sandbox_not_available"},
}

// v26 section 10, line 25, its last clause: the apply question names, for an
// effect section 6's check would refuse, the rule, and otherwise the
// destination and its confinement in each of the four cases, and in no case
// says the call will be made; an effect of a remote server is described as it
// was.
func TestApplyQuestionThroughTheEngineNamesTheRuleOrTheDestination(t *testing.T) {
	for _, c := range whereCases {
		t.Run(c.name, func(t *testing.T) {
			r := startWhereRig(t, c, false)
			out := r.openQuestion()
			if !strings.Contains(out, c.want) {
				t.Fatalf("question lacks %q:\n%s", c.want, out)
			}
			if n := strings.Count(out, "the call will not be made") + strings.Count(out, "if the call is made"); n != 1 {
				t.Errorf("%d lines of where for one local effect:\n%s", n, out)
			}
			wantNoUnconditional(t, out)
		})
	}
}

// The turn recorded none by the conversation's own opt-out under a roster with
// sandbox = "required" and the key: its apply's process is unconfined.
func TestApplyQuestionThroughTheEngineForAnOptedOutConversation(t *testing.T) {
	r := startWhereRig(t, whereCase{instance: "turn", staging: whereRequiredOptIn, stage: "recorded", applying: whereRequiredOptIn}, true)
	if got := r.d.app.state.Turns[r.turn].Sandbox; got != "none" {
		r.d.until("the turn read as recorded none", func(string) bool { return r.d.app.state.Turns[r.turn].Sandbox == "none" })
	}
	out := r.openQuestion()
	if want := "if the call is made, it goes to a process started for this apply, unconfined (the turn is recorded none)"; !strings.Contains(out, want) {
		t.Fatalf("question lacks %q:\n%s", want, out)
	}
	wantNoUnconditional(t, out)
}

// wantNoUnconditional fails when the question says that a call will be made.
func wantNoUnconditional(t *testing.T, out string) {
	t.Helper()
	low := strings.ToLower(strings.ReplaceAll(out, "if the call is made, it goes to", ""))
	for _, bad := range []string{"the call will be made", "will be sent", "will be called", "the call is made", "will go to", "goes to"} {
		if strings.Contains(low, bad) {
			t.Errorf("unconditional %q in:\n%s", bad, out)
		}
	}
}

// The question's rule and destination are of the present connection (v26
// section 7, "What the TUI's state rests on", and deliverable 4): the engine is
// started again under a roster with sandbox = "none" while the question of a
// turn recorded required is open. Until the record is read on the new
// connection the question says neither the old destination nor a rule; then
// it names the rule the new roster's check fails with.
func TestApplyQuestionAfterAReconnectToAnotherRoster(t *testing.T) {
	r := startWhereRig(t, whereCase{instance: "turn", staging: whereRequired, stage: "recorded", applying: whereRequired}, false)
	confined := "if the call is made, it goes to a process started for this apply, confined (the turn is recorded required)"
	if out := r.openQuestion(); !strings.Contains(out, confined) {
		t.Fatalf("question lacks %q:\n%s", confined, out)
	}
	gen := r.d.app.gen
	r.restart("turn", whereNone)
	sawPending := false
	r.d.until("the question under the new roster", func(v string) bool {
		out := flat(ansi.Strip(v))
		if r.d.app.applyForm == nil {
			t.Fatalf("the form closed:\n%s", out)
		}
		if r.d.app.gen != gen && r.d.app.cl != nil && r.d.app.recSync[r.turn].status == readPending {
			// Connected again, the record's read not yet answered.
			if strings.Contains(out, confined) || strings.Contains(out, "will not be made") {
				t.Fatalf("question says what the old connection gave:\n%s", out)
			}
			if !strings.Contains(out, "where the call goes: "+stateRefreshing) {
				t.Fatalf("question lacks the refreshing line:\n%s", out)
			}
			if !sawPending {
				// A choice made now rests on no record of this connection: nothing is sent.
				if cmd := r.d.app.applyChoice(applyChoiceApply); cmd != nil {
					t.Fatal("an apply was sent before the record was read")
				}
				if f := r.d.app.applyForm; f == nil || f.notice != effectsNotSettledLine(r.turn) {
					t.Fatalf("form after the choice: %+v", f)
				}
			}
			sawPending = true
		}
		return r.d.app.effectWhereOf(r.turn) == whereShown && strings.Contains(out, "the call will not be made: sandbox_not_available")
	})
	if !sawPending {
		t.Fatal("the read of the new connection was never seen outstanding")
	}
	if out := flat(ansi.Strip(r.d.app.View())); strings.Contains(out, confined) {
		t.Errorf("question still names the old destination:\n%s", out)
	}
	var set journal.EffectSet
	if err := r.h.Store.Tx(func(tx *journal.Tx) (err error) {
		set, err = tx.EffectSet(r.turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, e := range set.Effects {
		if e.State != journal.EffectPending {
			t.Errorf("effect %s is %s: an apply was made", e.ID, e.State)
		}
	}
}

// The question of a turn that left the scope before a reconnect (deliverable
// 4): /apply is opened on an approved effect-only turn while a /switch to
// another conversation is outstanding, the switch lands, and the engine is
// started again under a roster with sandbox = "none". The reconnect reads only
// the new scope's turns, so the form's turn keeps a record of the old
// connection: the question says only that where the call goes is being
// refreshed, an Apply choice sends nothing and begins the read, and once that
// read lands the question names the rule of the new roster.
func TestApplyQuestionAfterADelayedSwitchAndAReconnect(t *testing.T) {
	r := startWhereRig(t, whereCase{instance: "turn", staging: whereRequired, stage: "recorded", applying: whereRequired}, false)
	dir := r.d.app.workDir
	other, err := r.h.Engine.CreateConversation(engine.ConversationCreation{CreationID: "c2", Workspace: &dir})
	if err != nil {
		t.Fatal(err)
	}
	r.d.until("the turn's record read on this connection", func(string) bool {
		return r.d.app.effectWhereOf(r.turn) == whereShown && len(r.d.app.state.Turns[r.turn].Effects) == 2
	})
	// The switch is sent; its reply is held until the form is open.
	switchCmd := r.d.app.switchTo(other.ConversationID, false)
	if switchCmd == nil {
		t.Fatalf("/switch sent nothing: %s", r.d.app.refusal)
	}
	confined := "if the call is made, it goes to a process started for this apply, confined (the turn is recorded required)"
	if out := r.openForm(); !strings.Contains(out, confined) {
		t.Fatalf("question lacks %q:\n%s", confined, out)
	}
	r.d.send(switchCmd())
	r.d.until("the switch landed", func(string) bool { return r.d.app.conversationID == other.ConversationID })
	if r.d.app.applyForm == nil || r.d.app.applyForm.turn != r.turn {
		t.Fatalf("the form is not the turn's: %+v", r.d.app.applyForm)
	}
	gen := r.d.app.gen
	r.restart("turn", whereNone)
	r.d.until("connected again and the new scope read", func(string) bool {
		a := r.d.app
		if a.gen == gen || a.cl == nil || a.state.ConnState != ConnStateConnected || a.state.Status == nil {
			return false
		}
		for _, id := range a.scopeTurns() {
			if a.recSync[id].status == readPending {
				return false
			}
		}
		return true
	})
	a := r.d.app
	if rs := a.recSync[r.turn]; rs.status != readOK || rs.began >= a.readFloor {
		t.Fatalf("the form's turn was read on the new connection (%+v, floor %d): the case is not the one tested", rs, a.readFloor)
	}
	out := flat(ansi.Strip(a.View()))
	if strings.Contains(out, confined) || strings.Contains(out, "will not be made") {
		t.Fatalf("question says what the old connection gave:\n%s", out)
	}
	if !strings.Contains(out, "where the call goes: "+stateRefreshing) {
		t.Fatalf("question lacks the refreshing line:\n%s", out)
	}
	// A choice made now rests on no record of this connection: nothing is
	// sent, and the record's read is begun.
	cmd := a.applyChoice(applyChoiceApply)
	if len(a.commandsOut) != 0 {
		t.Fatalf("an apply was sent before the record was read: %v", a.commandsOut)
	}
	if f := a.applyForm; f == nil || f.notice != effectsNotSettledLine(r.turn) {
		t.Fatalf("form after the choice: %+v", f)
	}
	if a.recSync[r.turn].status != readPending || cmd == nil {
		t.Fatalf("the choice began no read of the record: %+v", a.recSync[r.turn])
	}
	if again := a.applyChoice(applyChoiceApply); again != nil || len(a.commandsOut) != 0 {
		t.Fatal("a second choice while the read is out sent something")
	}
	r.d.run(cmd)
	r.d.until("the question under the new roster", func(v string) bool {
		return r.d.app.effectWhereOf(r.turn) == whereShown && strings.Contains(flat(ansi.Strip(v)), "the call will not be made: sandbox_not_available")
	})
	var set journal.EffectSet
	if err := r.h.Store.Tx(func(tx *journal.Tx) (err error) {
		set, err = tx.EffectSet(r.turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, e := range set.Effects {
		if e.State != journal.EffectPending {
			t.Errorf("effect %s is %s: an apply was made", e.ID, e.State)
		}
	}
}

// A read of the form's turn begun on one connection and still out when the
// next connection ends never counts: a choice on the connection after it begins
// a read of its own, sends nothing while that read is out, and the question
// then says what the present roster gives.
func TestApplyQuestionAfterASecondReconnectWithTheReadOut(t *testing.T) {
	r := startWhereRig(t, whereCase{instance: "turn", staging: whereRequired, stage: "recorded", applying: whereRequired}, false)
	dir := r.d.app.workDir
	other, err := r.h.Engine.CreateConversation(engine.ConversationCreation{CreationID: "c2", Workspace: &dir})
	if err != nil {
		t.Fatal(err)
	}
	r.d.until("the turn's record read on this connection", func(string) bool {
		return r.d.app.effectWhereOf(r.turn) == whereShown && len(r.d.app.state.Turns[r.turn].Effects) == 2
	})
	switchCmd := r.d.app.switchTo(other.ConversationID, false)
	if switchCmd == nil {
		t.Fatalf("/switch sent nothing: %s", r.d.app.refusal)
	}
	r.openForm()
	r.d.send(switchCmd())
	r.d.until("the switch landed", func(string) bool { return r.d.app.conversationID == other.ConversationID })
	reconnect := func(extra string) {
		t.Helper()
		gen := r.d.app.gen
		r.restart("turn", extra)
		r.d.until("connected again and the new scope read", func(string) bool {
			a := r.d.app
			if a.gen == gen || a.cl == nil || a.state.ConnState != ConnStateConnected || a.state.Status == nil {
				return false
			}
			for _, id := range a.scopeTurns() {
				if a.recSync[id].status == readPending {
					return false
				}
			}
			return true
		})
	}
	reconnect(whereNone)
	a := r.d.app
	// The choice on the first reconnect begins the read; its reply is held.
	held := a.applyChoice(applyChoiceApply)
	if held == nil || a.recSync[r.turn].status != readPending {
		t.Fatalf("the choice began no read of the record: %+v", a.recSync[r.turn])
	}
	heldMsg := held()
	reconnect(whereRequired)
	a = r.d.app
	r.d.send(heldMsg)
	if rs := a.recSync[r.turn]; rs.status != readPending || rs.began >= a.readFloor {
		t.Fatalf("the form's turn is not the case tested (%+v, floor %d)", rs, a.readFloor)
	}
	out := flat(ansi.Strip(a.View()))
	if strings.Contains(out, "will not be made") || strings.Contains(out, "if the call is made") {
		t.Fatalf("question says what an earlier connection gave:\n%s", out)
	}
	if !strings.Contains(out, "where the call goes: "+stateRefreshing) {
		t.Fatalf("question lacks the refreshing line:\n%s", out)
	}
	cmd := a.applyChoice(applyChoiceApply)
	if len(a.commandsOut) != 0 {
		t.Fatalf("an apply was sent before the record was read: %v", a.commandsOut)
	}
	if f := a.applyForm; f == nil || f.notice != effectsNotSettledLine(r.turn) {
		t.Fatalf("form after the choice: %+v", f)
	}
	if rs := a.recSync[r.turn]; cmd == nil || rs.status != readPending || rs.began < a.readFloor {
		t.Fatalf("the choice began no read on the present connection: %+v, floor %d", rs, a.readFloor)
	}
	if again := a.applyChoice(applyChoiceApply); again != nil || len(a.commandsOut) != 0 {
		t.Fatal("a second choice while the read is out sent something")
	}
	r.d.run(cmd)
	confined := "if the call is made, it goes to a process started for this apply, confined (the turn is recorded required)"
	r.d.until("the question under the present roster", func(v string) bool {
		return r.d.app.effectWhereOf(r.turn) == whereShown && strings.Contains(flat(ansi.Strip(v)), confined)
	})
	var set journal.EffectSet
	if err := r.h.Store.Tx(func(tx *journal.Tx) (err error) {
		set, err = tx.EffectSet(r.turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, e := range set.Effects {
		if e.State != journal.EffectPending {
			t.Errorf("effect %s is %s: an apply was made", e.ID, e.State)
		}
	}
}

// An engine without the feature conversation_sandbox: the question is drawn as
// before v26, with no rule and no destination (section 7, "Discovery").
func TestApplyQuestionOnAnEngineWithoutTheFeature(t *testing.T) {
	r := startWhereRigOn(t, whereCase{instance: "turn", staging: whereNone, stage: "recorded", applying: whereNone}, false,
		func(e server.Engine) server.Engine { return noFeaturesEngine{e} })
	out := r.openForm()
	for _, bad := range []string{"if the call is made", "will not be made", "where the call goes"} {
		if strings.Contains(out, bad) {
			t.Errorf("question has %q on an engine without the feature:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "docs.alpha") {
		t.Errorf("question lacks the effect:\n%s", out)
	}
}

// v26 section 7 as the TUI draws it: in one run, while the open turn of a
// conversation is recorded none by its opt-out, the participants tab of that
// conversation shows v7's line beside the participant that holds exec and
// v9's line for the instance = "turn" server, whole at an ordinary and at a
// narrow width; while the open turn of a sandboxed conversation of the same
// run is open, its tab shows neither. Both show the roster's line.
func TestParticipantsTabThroughTheEngineForAnOpenTurnRecordedNone(t *testing.T) {
	asciiProfile(t)
	h := whereStart(t, whereRoster("turn", whereRequiredOptIn), map[string][]fake.Step{
		"author":   {enginetest.Reply(answerText), enginetest.Reply(answerText)},
		"reviewer": {approve(), approve()},
	}, nil)
	paths := newPaths(t)
	startServer(t, paths, h.Engine, h)
	roster := "standing instructions and syndic's state are not protected from an unsandboxed conversation"
	// Wrapped lines may break anywhere: compare without spaces.
	squeeze := func(s string) string { return strings.Join(strings.Fields(ansi.Strip(s)), "") }
	v7, v9 := squeeze(sandbox.NoneNotice), squeeze(`mcp server "docs": `+sandbox.NoneNotice)
	for i, none := range []bool{true, false} {
		id := string(rune('a' + i))
		dir := t.TempDir()
		c, err := h.Engine.CreateConversation(engine.ConversationCreation{CreationID: id, Workspace: &dir})
		if err != nil {
			t.Fatal(err)
		}
		if none {
			on := true
			if _, err := h.Engine.ConversationSandbox(engine.ConversationSandboxChange{ID: c.ConversationID, OptOut: &on}); err != nil {
				t.Fatal(err)
			}
		}
		release := h.Hold("author")
		preset := "execreview"
		reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: id, Input: "q", Preset: &preset, Workspace: dir, ConversationID: &c.ConversationID})
		if err != nil {
			t.Fatal(err)
		}
		d := attachDriver(t, paths, dir, WithConversation(c.ConversationID, []string{reply.TurnID}))
		d.until("the open turn read and the participants reply", func(string) bool {
			ti, ok := d.app.state.Turns[reply.TurnID]
			st := d.app.state.Status
			return d.app.state.ConnState == ConnStateConnected && ok && d.app.recSync[reply.TurnID].status == readOK &&
				st != nil && st.Exec != nil && (len(st.Exec.Unsandboxed) == 1) == none && (ti.Sandbox == "none") == none
		})
		d.app.tab = tabParticipants
		for _, w := range []int{80, 40} {
			d.send(resizeMsg(w, 60))
			d.app.pSelected = 0 // author, first by id: the participant that holds exec
			full := d.app.participantsFull(w)
			out := squeeze(full)
			n9 := strings.Count(out, v9)
			n7 := strings.Count(out, v7) - n9
			if none && (n7 != 1 || n9 != 1) {
				t.Errorf("width %d, turn recorded none: v7's line %d times, v9's %d, want 1 and 1:\n%s", w, n7, n9, full)
			}
			if !none && (n7 != 0 || n9 != 0) {
				t.Errorf("width %d, sandboxed turn: v7's line %d times, v9's %d, want neither:\n%s", w, n7, n9, full)
			}
			if !strings.Contains(out, squeeze(roster)) {
				t.Errorf("width %d: the roster's line is missing:\n%s", w, full)
			}
			if view := squeeze(d.app.View()); none && !strings.Contains(view, v7) {
				t.Errorf("width %d: View lacks v7's line:\n%s", w, d.app.View())
			}
		}
		release()
		// The next submit is admitted once this turn has ended, however it ends.
		d.until("the turn ended", func(string) bool { return isTerminalState(d.app.state.TurnState[reply.TurnID]) })
	}
}

// v26 section 7 under a roster with sandbox = "none", as the TUI draws it:
// the participants reply carries v7's line and v9's line for each local
// server as today, and the tab shows v9's line for the instance = "turn"
// server whole at an ordinary and at a narrow width, wrapped and not clipped,
// so the statement that confinement is unenforced is never cut off.
func TestParticipantsTabThroughTheEngineUnderARosterOfNone(t *testing.T) {
	asciiProfile(t)
	h := whereStart(t, whereRoster("turn", whereNone), map[string][]fake.Step{
		"author":   {enginetest.Reply(answerText)},
		"reviewer": {approve()},
	}, nil)
	paths := newPaths(t)
	startServer(t, paths, h.Engine, h)
	// Wrapped lines may break anywhere: compare without spaces.
	squeeze := func(s string) string { return strings.Join(strings.Fields(ansi.Strip(s)), "") }
	v7, v9 := squeeze(sandbox.NoneNotice), squeeze(`mcp server "docs": `+sandbox.NoneNotice)
	dir := t.TempDir()
	c, err := h.Engine.CreateConversation(engine.ConversationCreation{CreationID: "n", Workspace: &dir})
	if err != nil {
		t.Fatal(err)
	}
	release := h.Hold("author")
	defer release()
	preset := "execreview"
	reply, err := h.Engine.Submit(wire.SubmitRequest{SubmissionID: "n", Input: "q", Preset: &preset, Workspace: dir, ConversationID: &c.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	d := attachDriver(t, paths, dir, WithConversation(c.ConversationID, []string{reply.TurnID}))
	d.until("the open turn read and the participants reply", func(string) bool {
		ti, ok := d.app.state.Turns[reply.TurnID]
		st := d.app.state.Status
		return d.app.state.ConnState == ConnStateConnected && ok && d.app.recSync[reply.TurnID].status == readOK &&
			st != nil && st.Exec != nil && st.Exec.OptOut != "" && ti.Sandbox == "none"
	})
	d.app.tab = tabParticipants
	for _, w := range []int{80, 40} {
		d.send(resizeMsg(w, 60))
		d.app.pSelected = 0 // author, first by id: the participant that holds exec
		full := d.app.participantsFull(w)
		for _, l := range strings.Split(ansi.Strip(full), "\n") {
			if ansi.StringWidth(l) > w {
				t.Errorf("width %d: a line is wider than the terminal: %q", w, l)
			}
		}
		out := squeeze(full)
		if n := strings.Count(out, v9); n != 1 {
			t.Errorf("width %d: v9's line for the docs server %d times, want 1 whole:\n%s", w, n, full)
		}
		if !strings.Contains(out, v7) {
			t.Errorf("width %d: v7's line is missing:\n%s", w, full)
		}
		if view := squeeze(d.app.View()); !strings.Contains(view, v9) {
			t.Errorf("width %d: View lacks v9's line:\n%s", w, d.app.View())
		}
	}
}
