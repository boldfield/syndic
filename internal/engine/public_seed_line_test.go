package engine_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	lineNameA     = "line-aaaa-bbbb-cccc-dddd"
	lineNameB     = "line-eeee-ffff-gggg-hhhh"
	lineNameR     = "redirect-only-target-name"
	lineNameX     = "server-error-path-name"
	lineNameBody  = "body-bytes-of-a-result"
	lineNameInput = "input-of-an-excluded-turn"
)

var refused = [2]string{journal.ToolCallError, tools.ErrCodeRefused}
var executed = [2]string{journal.ToolCallExecuted, ""}

func inLine(id, input string, conv *string, from *string, ws string) wire.SubmitRequest {
	return wire.SubmitRequest{SubmissionID: id, Input: input, Preset: sp("web"), Workspace: ws, ConversationID: conv, ContextFromTurn: from}
}

// v27 acceptance line 4 (fork), line 4a ("and in a query") and the history
// bound: a fork's line holds the parent's executed calls up to the fork
// point and none after; an executed URL is public for a fetch and for no
// query; a turn the history leaves out still seeds its executed URLs and
// seeds none of its input.
func TestPublicSeedLineForkAndContext(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(lineNameA, lineNameB, lineNameInput)})
	sh := newFetchHarness(t, searchRoster(searchTable), map[string][]fake.Step{
		"author": {
			// Parent turn 1: URL A executed. Parent turn 2 (after the fork): URL B.
			toolStepWith(fetchCall("p1", seedURL(fetchHost, lineNameA))), allowReply(), enginetest.Reply("p1 answer"),
			toolStepWith(fetchCall("p2", seedURL(fetchHost, lineNameB))), allowReply(), enginetest.Reply("p2 answer"),
			// Child turn: A allowed, B refused, A refused as a query.
			toolStepWith(call("c0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("c1", seedURL(fetchHost, lineNameA))), allowReply(),
			toolStepWith(fetchCall("c2", seedURL(fetchHost, lineNameB))),
			toolStepWith(searchCall("c3", lineNameA)),
			enginetest.Reply("child answer"),
			// Parent turn 3, history cut to turn 2: turn 1's URL still seeds, its input does not.
			toolStepWith(call("d0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("d1", seedURL(fetchHost, lineNameA))), allowReply(),
			toolStepWith(fetchCall("d2", seedURL(fetchHost, lineNameInput))),
			enginetest.Reply("p3 answer"),
		},
	}, okPage, enginetest.WithSearchProvider(fakeProvider{}))
	p1, err := sh.Engine.Submit(inLine("s1", "first "+lineNameInput, nil, nil, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, p1.TurnID, engine.StateSoloComplete, "solo_ok")
	parent := p1.ConversationID
	p2, err := sh.Engine.Submit(inLine("s2", "second", &parent, nil, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, p2.TurnID, engine.StateSoloComplete, "solo_ok")
	child := forkOf(t, sh.Harness, "fork-1", p1.TurnID)
	c1, err := sh.Engine.Submit(inLine("s3", "child", &child, nil, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, c1.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, c1.TurnID)
	wantCalls(t, calls, executed, executed, refused, refused)
	wantCanaryAt(t, sh, calls, 2, 3)

	p3, err := sh.Engine.Submit(inLine("s4", "third", &parent, &p2.TurnID, dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, p3.TurnID, engine.StateSoloComplete, "solo_ok")
	calls = toolCalls(t, sh.Harness, p3.TurnID)
	wantCalls(t, calls, executed, executed, refused)
	wantCanaryAt(t, sh, calls, 2)
}

// v27 acceptance lines 4, 4a (earlier turns) and 8: a redirect target adds
// nothing in the next turn, the first request stays public, the whole sent
// URL held by a file is allowed again, the port isolates the scheme, a call
// that failed after it was sent adds nothing, and no earlier result is public.
func TestPublicSeedRedirectFailureAndWholeURL(t *testing.T) {
	wholeURL := seedURL(fetchHost, "start")
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(seedURL(fetchHost, lineNameA), lineNameR, lineNameX, lineNameBody, lineNameA)})
	var sent []string
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {
			// Turn 1: a redirect followed, a 500, a result body, an executed URL.
			toolStepWith(fetchCall("a1", wholeURL)), allowReply(), allowReply(),
			toolStepWith(fetchCall("a2", seedURL(fetchHost, lineNameX))), allowReply(),
			toolStepWith(fetchCall("a3", seedURL(fetchHost, "body"))), allowReply(),
			toolStepWith(fetchCall("a4", seedURL(fetchHost, lineNameA))), allowReply(),
			enginetest.Reply("first answer"),
			// Turn 2.
			toolStepWith(call("b0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("b1", seedURL(fetchHost, lineNameR))),
			toolStepWith(fetchCall("b2", seedURL(fetchHost, lineNameX))),
			toolStepWith(fetchCall("b3", seedURL(fetchHost, "x?"+lineNameBody))),
			toolStepWith(fetchCall("b4", "http://"+fetchHost+":443/"+lineNameA)),
			toolStepWith(fetchCall("b5", seedURL(fetchHost, lineNameA))), allowReply(),
			enginetest.Reply("second answer"),
		},
	}, func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.URL.Path)
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/"+lineNameR, http.StatusFound)
		case "/" + lineNameX:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, lineNameBody)
		case "/body":
			_, _ = fmt.Fprint(w, lineNameBody)
		default:
			okPage(w, r)
		}
	})
	first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, first.TurnID)
	// The second call was sent and failed on the server's status.
	wantCalls(t, calls, executed, [2]string{journal.ToolCallError, tools.ErrCodeHTTPStatus}, executed, executed)
	if !strings.Contains(strings.Join(sent, " "), lineNameX) {
		t.Fatalf("the failing request was never sent: %v", sent)
	}
	second, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "again", Preset: sp("web"), Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls = toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls, executed, refused, refused, refused, refused, executed)
	wantCanaryAt(t, sh, calls, 1, 2, 3, 4)
}

// v27 deliverable 5: a selected submit seeds the same public set from the
// journal: the line's executed URL is allowed whole where a file holds it, and
// a name no call sent is refused.
func TestPublicSeedSelectedSubmit(t *testing.T) {
	dir := workspaceWith(t, map[string]string{"notes.txt": seedNotes(lineNameA, lineNameB)})
	sh := newFetchHarness(t, searchRoster(`
[selector]
model = "llama3"
endpoint = "local"
candidates = ["web", "webreview"]
fallback = "webreview"
`), map[string][]fake.Step{
		"author": {
			toolStepWith(fetchCall("a1", seedURL(fetchHost, lineNameA))), allowReply(), enginetest.Reply("first answer"),
			selectorAnswer("web", "it reads and fetches"),
			toolStepWith(call("b0", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("b1", seedURL(fetchHost, lineNameA))), allowReply(),
			toolStepWith(fetchCall("b2", seedURL(fetchHost, lineNameB))),
			enginetest.Reply("second answer"),
		},
	}, okPage)
	first, err := sh.Engine.Submit(toolReq("s1", "web", dir))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, first.TurnID, engine.StateSoloComplete, "solo_ok")
	second, err := sh.Engine.Submit(wire.SubmitRequest{SubmissionID: "s2", Input: "pick", Select: true, Workspace: dir, ConversationID: &first.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, second.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, second.TurnID)
	wantCalls(t, calls, executed, executed, refused)
	wantCanaryAt(t, sh, calls, 2)
}
