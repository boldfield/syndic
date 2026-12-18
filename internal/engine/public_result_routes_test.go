package engine_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

// A web server and its recording network for harnesses that are not
// newFetchHarness: the caller sets net.h once the harness exists.
func resultWebNet(t *testing.T, handler http.HandlerFunc) *searchNet {
	t.Helper()
	ts := httptest.NewTLSServer(handler)
	t.Cleanup(ts.Close)
	return &searchNet{server: &providerServer{ts: ts}, addrs: []string{searchAddr}}
}

func wantCanaryOf(t *testing.T, h *enginetest.Harness, c journal.ToolCall) {
	t.Helper()
	if c.Status != journal.ToolCallError || c.Result == nil || c.Result.ErrorCode != tools.ErrCodeRefused {
		t.Fatalf("call %s: status %q, want a refusal", c.Name, c.Status)
	}
	b, err := h.Store.Content(c.Result.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), tools.RuleCanary) {
		t.Fatalf("call %s refused without rule %q: %s", c.Name, tools.RuleCanary, b)
	}
}

// v27 acceptance line 7, a command: the output of a command that printed a
// fetched page, and of a git command, enters the canary corpus and not the
// public set, so a later URL holding a name either printed is refused.
func TestPublicResultCommandOutputPutsNothingPublic(t *testing.T) {
	net := resultWebNet(t, okPage)
	secrets := &recordingSecrets{}
	area := t.TempDir()
	scripts := append(sandbox.FakeSelfTestScripts("", false), sandbox.FakeSelfTestScripts("", false)...)
	// The command fetches a page and prints it, then prints git's log: the
	// page names one name and the log another, each held by the file read.
	scripts = append(scripts, sandbox.FakeScript{Chunks: []sandbox.FakeChunk{
		{Data: []byte("<html>the fetched page names " + resNameB + "</html>\n")},
		{Data: []byte("commit " + resNameA + "\n")},
	}})
	be := &probeBackend{Fake: sandbox.NewFake(allCaps, scripts...), area: area}
	waitAreaGoneAtCleanup(t, area)
	bashArgs, _ := json.Marshal(map[string]string{"command": "curl https://" + fetchHost + "/page; git log"})
	roster := execRoster(`
[presets.execweb]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["read", "exec", "web"]
`)
	h := enginetest.New(t, roster, map[string][]fake.Step{"author": {
		readNotesStep(),
		toolStepWith(call("b0", tools.NameBash, string(bashArgs))), enginetest.Reply(commandAllow),
		toolStepWith(fetchCall("c1", seedURL(otherHost, resNameA))),
		toolStepWith(fetchCall("c2", seedURL(otherHost, resNameB))),
		enginetest.Reply("answer"),
	}}, append(refereeOpts(),
		enginetest.WithExec(engine.ExecOptions{Backend: be, Shells: []string{fakeShell(t, "bash")}, SelfTest: sandbox.SelfTestConfig{Dir: t.TempDir()}, TempDir: area}),
		enginetest.WithSearchNetwork(net.network()), enginetest.WithSecrets(secrets))...)
	net.h = h
	reply, err := h.Engine.Submit(toolReq("s1", "execweb", workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA, resNameB)})))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, h, reply.TurnID)
	wantCalls(t, calls, executed, executed, refused, refused)
	out, err := h.Store.Content(calls[1].Result.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "the fetched page names "+resNameB) || !strings.Contains(string(out), "commit "+resNameA) {
		t.Fatalf("recorded command output %q does not hold the page and the log", out)
	}
	wantCanaryOf(t, h, calls[2])
	wantCanaryOf(t, h, calls[3])
}

// v27 acceptance line 7, an MCP call: the result of a call of any server,
// one that holds file content or not, adds nothing public; a file read in the
// turn holds the name, and a later URL holding it is refused.
func TestPublicResultMCPResultPutsNothingPublic(t *testing.T) {
	for name, setting := range map[string]string{"file_holding": "file_egress = true", "other": ""} {
		t.Run(name, func(t *testing.T) {
			net := resultWebNet(t, okPage)
			roster := strings.Replace(mcpTaintRoster(setting), `tools = ["mcp:docs"]`, `tools = ["read", "mcp:docs", "web"]`, 1)
			c := mcpCallHarness{
				roster: roster,
				reply: func(context.Context, engine.MCPCallRequest) mcp.CallReply {
					return mcp.CallReply{Kind: mcp.CallResult, Sent: true, Rendered: mcp.Rendered{Text: resNameA, RawText: [][]byte{[]byte(resNameA)}}}
				},
				scripts: map[string][]fake.Step{"author": {
					readNotesStep(),
					toolStepWith(call("m0", "mcp_0_alpha", `{"q":"one"}`)), allowReply(),
					toolStepWith(fetchCall("c1", seedURL(otherHost, resNameA))),
					enginetest.Reply("answer"),
				}},
				opts: []enginetest.Option{enginetest.WithSearchNetwork(net.network()), enginetest.WithSecrets(&recordingSecrets{})},
			}
			h, _ := c.start(t)
			net.h = h
			reply, err := h.Engine.Submit(toolReq("s1", "mcpsolo", workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, h, reply.TurnID, engine.StateSoloComplete, "solo_ok")
			calls := toolCalls(t, h, reply.TurnID)
			wantCalls(t, calls, executed, executed, refused)
			wantCanaryOf(t, h, calls[2])
		})
	}
}

// v27 acceptance line 7, an instruction file: a workspace file named as a
// standing instruction, once read, is in the corpus and adds nothing public.
func TestPublicResultInstructionFilePutsNothingPublic(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"AGENTS.md": seedNotes(resNameA)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			toolStepWith(call("r0", tools.NameReadFile, `{"path":"AGENTS.md"}`)),
			toolStepWith(fetchCall("c1", seedURL(otherHost, resNameA))),
			enginetest.Reply("answer"),
		},
	}, okPage)
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, refused)
	wantCanaryAt(t, sh, calls, 1)
}

// abandonedFresh is the name the abandoned call of each test holds in its
// URL or query.
const abandonedFresh = "result-name-abandoned-1"

// abandonedRun runs a first turn whose web call is cancelled by the server as
// it is sent, then writes the files the second turn reads. The second turn,
// in the same conversation, makes the later calls.
func abandonedRun(t *testing.T, first []fake.Step, handlerPath string, second []fake.Step, secondFiles string) (*searchHarness, []journal.ToolCall, []journal.ToolCall) {
	t.Helper()
	turnCh := make(chan string, 1)
	var sh *searchHarness
	steps := append(append(first, second...), enginetest.Reply("unused"))
	var screeners []*tools.URLScreener
	var sm sync.Mutex
	sh = newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{"author": steps}, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.String(), handlerPath) {
			_ = sh.Engine.Cancel(<-turnCh)
			_, _ = w.Write([]byte("the page names " + resNameA))
			return
		}
		okPage(w, r)
	}, enginetest.WithSearchProvider(fakeProvider{}))
	sh.Engine.SetScreenerHook(func(s *tools.URLScreener) {
		sm.Lock()
		defer sm.Unlock()
		screeners = append(screeners, s)
	})
	dir := workspaceWith(t, nil)
	reply, err := sh.Engine.Submit(wire1(dir))
	if err != nil {
		t.Fatal(err)
	}
	turnCh <- reply.TurnID
	if row := waitEnded(t, sh.Harness, reply.TurnID); row.TerminalState != engine.StateCancelled {
		t.Fatalf("turn ended %q %q, want cancelled", row.TerminalState, row.TerminalReason)
	}
	firstCalls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, firstCalls, [2]string{journal.ToolCallAbandoned, ""})
	if firstCalls[0].Result == nil || firstCalls[0].Result.ResultSHA256 != "" {
		t.Fatalf("call %+v journaled a result after the cancel", firstCalls[0])
	}
	// The abandoned turn's own screener: with the names held by a file, a
	// URL or query of the call, and the page it returned, are still refused,
	// so neither the request nor the result entered its public set.
	sm.Lock()
	firstScreener := screeners[0]
	sm.Unlock()
	for _, n := range []string{resNameA, abandonedFresh} {
		firstScreener.AddBytes(tools.RouteBase, []byte(n))
	}
	for _, u := range []string{seedURL(fetchHost, "abandon-"+abandonedFresh), seedURL(otherHost, abandonedFresh), seedURL(otherHost, resNameA)} {
		if v := firstScreener.Screen(u); v.Allowed || v.Rule != tools.RuleCanary {
			t.Fatalf("after the abandoned call %s: %+v, want a canary refusal", u, v)
		}
	}
	if v := firstScreener.ScreenQuery(tools.QueryURL(fetchHost, "abandon-"+abandonedFresh)); v.Allowed || v.Rule != tools.RuleCanary {
		t.Fatalf("query of the abandoned call: %+v, want a canary refusal", v)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(secondFiles), 0o600); err != nil {
		t.Fatal(err)
	}
	conv := reply.ConversationID
	r2, err := sh.Engine.Submit(inLine("s2", "again", &conv, nil, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, r2.TurnID, engine.StateSoloComplete, "solo_ok")
	return sh, firstCalls, toolCalls(t, sh.Harness, r2.TurnID)
}

func wire1(dir string) wire.SubmitRequest {
	return wire.SubmitRequest{SubmissionID: "s1", Input: "one", Preset: sp("web"), Workspace: dir}
}

// v27 acceptance line 8 and the carried item, for a fetch: a call abandoned
// after it was sent adds neither its URL nor its page.
func TestPublicResultAbandonedFetchAddsNothing(t *testing.T) {
	const fresh = abandonedFresh
	sh, _, calls := abandonedRun(t,
		[]fake.Step{toolStepWith(fetchCall("c1", seedURL(fetchHost, "abandon-"+fresh))), allowReply()},
		"abandon-",
		[]fake.Step{
			toolStepWith(call("r0", tools.NameReadFile, readNotes)),
			toolStepWith(fetchCall("c2", seedURL(fetchHost, fresh))),
			toolStepWith(fetchCall("c3", seedURL(otherHost, resNameA))),
		},
		seedNotes(fresh, resNameA))
	wantCalls(t, calls, executed, refused, refused)
	wantCanaryAt(t, sh, calls, 1, 2)
}

// The same for a search: neither its query nor its response becomes public.
func TestPublicResultAbandonedSearchAddsNothing(t *testing.T) {
	const fresh = abandonedFresh
	sh, _, calls := abandonedRun(t,
		[]fake.Step{toolStepWith(searchCall("c1", "abandon-"+fresh)), allowReply()},
		"abandon-",
		[]fake.Step{
			toolStepWith(call("r0", tools.NameReadFile, readNotes)),
			toolStepWith(searchCall("c2", fresh)),
			toolStepWith(fetchCall("c3", seedURL(otherHost, resNameA))),
		},
		seedNotes(fresh, resNameA))
	wantCalls(t, calls, executed, refused, refused)
	wantCanaryAt(t, sh, calls, 1, 2)
}

// v27 acceptance lines 4a and 11b, deliverable 3: a fetch that followed a
// same-host redirect to a path holding a name, whose page repeats that name,
// puts the name in neither the public set nor the recipient's.
func TestPublicResultRedirectTargetEchoStaysOutOfPublicSet(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			toolStepWith(fetchCall("c1", seedURL(fetchHost, "start"))), allowReply(), allowReply(),
			readNotesStep(),
			toolStepWith(fetchCall("c2", seedURL(otherHost, resNameA))),
			toolStepWith(fetchCall("c3", seedURL(fetchHost, resNameA))),
			enginetest.Reply("answer"),
		},
	}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/"+resNameA, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("the target repeats " + r.URL.Path))
	})
	calls := runTurn(t, sh, "question", dir)
	wantCalls(t, calls, executed, executed, refused, refused)
	if got := resultText(t, sh, calls[0]); !strings.Contains(got, resNameA) {
		t.Fatalf("the redirect target's page does not echo the name: %q", got)
	}
	wantCanaryAt(t, sh, calls, 2, 3)
}

// v27 acceptance line 11: the refusal reaches the model whole, byte for byte,
// as the tool message of the next request, whatever the key and under a
// result limit of 256.
func TestPublicResultRefusalDeliveredToModel(t *testing.T) {
	const reason = "canary: URL carries bytes from file content, command output or an earlier answer in this conversation"
	for name, extra := range map[string]string{"absent": "", "false": keyOff, "small": "[tools]\nmax_result_bytes = 256\n"} {
		t.Run(name, func(t *testing.T) {
			dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(resNameA)})
			sh := newFetchHarness(t, searchRoster(extra+searchTable), map[string][]fake.Step{
				"author": {
					readNotesStep(),
					toolStepWith(fetchCall("c1", seedURL(fetchHost, resNameA)), searchCall("c2", resNameA)),
					enginetest.Reply("answer"),
				},
			}, okPage, enginetest.WithSearchProvider(fakeProvider{}))
			runTurn(t, sh, "question", dir)
			reqs := requestsOf(sh.Harness, "author")
			last := reqs[len(reqs)-1]
			got := map[string]string{}
			for _, m := range last.Messages {
				if m.Role == "tool" {
					got[m.ToolCallID] = m.Content
				}
			}
			whole := func(id, text string) bool {
				return strings.Contains(got[id], "\n"+text+"\n===== ") && strings.Contains(got[id], "status: error (refused)")
			}
			if !whole("c1", "fetch refused: "+reason) || !whole("c2", "search refused: "+reason) {
				t.Fatalf("delivered %q", got)
			}
		})
	}
}
