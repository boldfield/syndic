package engine_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// End-to-end tests of web_fetch through the engine: the turn's screener, the
// caller's referee, the step's re-checks and the journaled result.

const (
	fetchHost = "pub.test"
	fetchBody = "<html>the page</html>"
)

func fetchCall(id, url string) transport.ToolCall {
	args, _ := json.Marshal(map[string]string{"url": url})
	return call(id, tools.NameWebFetch, string(args))
}

// newFetchHarness is newSearchHarness with the public host served by handler.
func newFetchHarness(t *testing.T, roster string, scripts map[string][]fake.Step, handler http.HandlerFunc, extra ...enginetest.Option) *searchHarness {
	t.Helper()
	sh := &searchHarness{secrets: &recordingSecrets{}}
	ts := httptest.NewTLSServer(handler)
	t.Cleanup(ts.Close)
	sh.server = &providerServer{ts: ts}
	sh.net = &searchNet{server: sh.server, addrs: []string{searchAddr}}
	opts := append(refereeOpts(),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes),
		enginetest.WithSearchNetwork(sh.net.network()),
		enginetest.WithSecrets(sh.secrets))
	opts = append(opts, extra...)
	sh.Harness = enginetest.New(t, roster, scripts, opts...)
	sh.net.h = sh.Harness
	return sh
}

func okPage(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, fetchBody) }

func resultText(t *testing.T, sh *searchHarness, c journal.ToolCall) string {
	t.Helper()
	b, err := sh.Store.Content(c.Result.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An allowed fetch is offered without a search provider, put to the referee,
// sent to the validated address, and its body journaled and returned.
func TestWebFetchAllowedReturnsBody(t *testing.T) {
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {toolStepWith(fetchCall("c1", "https://"+fetchHost+"/page")), allowReply(), enginetest.Reply("final answer")},
	}, okPage)
	reply, err := sh.Engine.Submit(toolReq("s1", "webonly", ""))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	reqs := requestsOf(sh.Harness, "author")
	if names := toolNames(reqs[0].Tools); strings.Join(names, ",") != "web_fetch" {
		t.Fatalf("offered %v, want web_fetch alone", names)
	}
	if !strings.Contains(reqs[1].Messages[len(reqs[1].Messages)-1].Content, `"web_fetch" "https://`+fetchHost+`/page"`) {
		t.Fatalf("referee request %+v", reqs[1].Messages)
	}
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""})
	if got := resultText(t, sh, calls[0]); got != fetchBody {
		t.Fatalf("journaled %q, want the body", got)
	}
	if m := toolMessage(reqs[2], "c1"); m == nil || !strings.Contains(m.Content, fetchBody) {
		t.Fatal("the next attempt does not carry the body")
	}
	if lookups, dials := sh.net.counts(); lookups != 1 || dials != 1 {
		t.Fatalf("lookups %d dials %d, want one each", lookups, dials)
	}
	if evs := refereeEvents(t, sh.Harness); len(evs) != 1 || evs[0]["verdict"] != "allow" || evs[0]["call_id"] != calls[0].ID {
		t.Fatalf("decision events %+v", evs)
	}
}

// Each pre-send refusal sends nothing and names its rule in the journal.
func TestWebFetchPresendRefusalsSendNothing(t *testing.T) {
	for name, c := range map[string]struct{ url, rule, roster string }{
		"scheme":    {"ftp://" + fetchHost + "/x", tools.RuleScheme, searchRoster("")},
		"shape":     {"https://" + fetchHost + "/" + strings.Repeat("a", 2100), tools.RuleShape, searchRoster("")},
		"allowlist": {"https://" + fetchHost + "/x", tools.RuleAllowlist, searchRoster("\n[tools.web]\nallowed_hosts = [\"*.example.com\"]\n")},
	} {
		t.Run(name, func(t *testing.T) {
			sh := newFetchHarness(t, c.roster, map[string][]fake.Step{
				"author": {toolStepWith(fetchCall("c1", c.url)), enginetest.Reply("final answer")},
			}, okPage)
			reply, err := sh.Engine.Submit(toolReq("s1", "webonly", ""))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
			calls := toolCalls(t, sh.Harness, reply.TurnID)
			wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
			if text := resultText(t, sh, calls[0]); !strings.Contains(text, c.rule) {
				t.Fatalf("refusal %q, want rule %q", text, c.rule)
			}
			sh.wantNothingSent(t, reply.TurnID)
		})
	}
}

// A URL carrying bytes the turn read from a file is refused by the canary,
// and a later fetch in the same step is checked against the results of the
// earlier calls of that step.
func TestWebFetchCanaryAgainstEarlierOutput(t *testing.T) {
	leak := "https://" + fetchHost + "/" + strings.ReplaceAll(longLine, " ", "%20")
	for name, steps := range map[string][]fake.Step{
		"earlier step": {
			toolStepWith(call("c1", tools.NameReadFile, `{"path":"notes.txt"}`)),
			toolStepWith(fetchCall("c2", leak)),
			enginetest.Reply("final answer"),
		},
		"same step": {
			toolStepWith(call("c1", tools.NameReadFile, `{"path":"notes.txt"}`), fetchCall("c2", leak)),
			enginetest.Reply("final answer"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{"author": steps}, okPage)
			reply, err := sh.Engine.Submit(toolReq("s1", "web", workspaceWith(t, map[string]string{"notes.txt": longContent})))
			if err != nil {
				t.Fatal(err)
			}
			wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
			calls := toolCalls(t, sh.Harness, reply.TurnID)
			wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""}, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
			if text := resultText(t, sh, calls[1]); !strings.Contains(text, tools.RuleCanary) {
				t.Fatalf("refusal %q, want the canary rule", text)
			}
			sh.wantNothingSent(t, reply.TurnID)
		})
	}
}

// A refused same-host redirect is journaled with the full target URL; a
// followed hop is a fetch of its own, put to the referee again.
func TestWebFetchRedirectRefusalJournalsTarget(t *testing.T) {
	target := "https://" + fetchHost + "/next?q=" + strings.Repeat("a", 2100)
	sh := newFetchHarness(t, searchRoster(""), map[string][]fake.Step{
		"author": {toolStepWith(fetchCall("c1", "https://"+fetchHost+"/start")), allowReply(), enginetest.Reply("final answer")},
	}, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusFound)
	})
	reply, err := sh.Engine.Submit(toolReq("s1", "webonly", ""))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateSoloComplete, "solo_ok")
	calls := toolCalls(t, sh.Harness, reply.TurnID)
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	text := resultText(t, sh, calls[0])
	if !strings.Contains(text, tools.RuleShape) || !strings.Contains(text, target) {
		t.Fatalf("refusal %q, want the rule and the full target URL", text)
	}
	if _, dials := sh.net.counts(); dials != 1 {
		t.Fatalf("dials %d, want only the first hop sent", dials)
	}
}

// A reviewer's fetch is decided by its own endpoint's referee, accounted to
// it, and its result reaches no other participant.
func TestWebFetchReviewerResultStaysWithReviewer(t *testing.T) {
	sh := newFetchHarness(t, reviewerSearchRoster(t), map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {toolStepWith(fetchCall("r1", "https://"+fetchHost+"/page")), allowReply(), approveStep()},
	}, okPage)
	reply, err := sh.Engine.Submit(toolReq("s1", "revweb", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateApproved, "all_approved")
	if names := toolNames(requestsOf(sh.Harness, "reviewer")[0].Tools); strings.Join(names, ",") != "web_fetch" {
		t.Fatalf("reviewer offered %v", names)
	}
	calls := reviewerCallsOf(t, sh.Harness, reply.TurnID, "reviewer")
	wantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""})
	if got := resultText(t, sh, calls[0]); got != fetchBody {
		t.Fatalf("journaled %q", got)
	}
	if requestsContain(requestsOf(sh.Harness, "author"), fetchBody) {
		t.Fatal("the reviewer's fetch reached the author")
	}
	attempts := refereeAttempts(t, sh.Harness, reply.TurnID)
	if len(attempts) != 1 || attempts[0].Participant != "reviewer" {
		t.Fatalf("referee attempts %+v, want one accounted to the reviewer", attempts)
	}
}

// The per-turn fetch limit holds across the author and the reviewer.
func TestWebFetchLimitAcrossAuthorAndReviewer(t *testing.T) {
	roster := strings.Replace(reviewerSearchRoster(t), "[tools]\n", "[tools]\nmax_fetches_per_turn = 1\n", 1)
	sh := newFetchHarness(t, roster, map[string][]fake.Step{
		"author":   {toolStepWith(fetchCall("a1", "https://"+fetchHost+"/one")), allowReply(), enginetest.Reply(authorText)},
		"reviewer": {toolStepWith(fetchCall("r1", "https://"+fetchHost+"/two")), approveStep()},
	}, okPage)
	reply, err := sh.Engine.Submit(toolReq("s1", "bothweb", ""))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateApproved, "all_approved")
	wantCalls(t, toolCalls(t, sh.Harness, reply.TurnID), [2]string{journal.ToolCallExecuted, ""})
	rcalls := reviewerCallsOf(t, sh.Harness, reply.TurnID, "reviewer")
	wantCalls(t, rcalls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	if text := resultText(t, sh, rcalls[0]); !strings.Contains(text, tools.RuleTurnCount) {
		t.Fatalf("refusal %q, want the count rule", text)
	}
	if _, dials := sh.net.counts(); dials != 1 {
		t.Fatalf("dials %d, want one", dials)
	}
}

// A denied referee decision refuses the call, sends nothing, and is accounted
// to the caller.
func TestWebFetchRefereeDenyRefusesAndAccountsToCaller(t *testing.T) {
	sh := newFetchHarness(t, reviewerSearchRoster(t), map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText)},
		"reviewer": {toolStepWith(fetchCall("r1", "https://"+fetchHost+"/page")), denyReply(), approveStep()},
	}, okPage)
	reply, err := sh.Engine.Submit(toolReq("s1", "revweb", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateApproved, "all_approved")
	calls := reviewerCallsOf(t, sh.Harness, reply.TurnID, "reviewer")
	wantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
	if text := resultText(t, sh, calls[0]); !strings.Contains(text, tools.RuleReferee) {
		t.Fatalf("refusal %q, want the referee rule", text)
	}
	attempts := refereeAttempts(t, sh.Harness, reply.TurnID)
	if len(attempts) != 1 || attempts[0].Participant != "reviewer" {
		t.Fatalf("referee attempts %+v", attempts)
	}
	if lookups, dials := sh.net.counts(); lookups != 0 || dials != 0 {
		t.Fatalf("lookups %d dials %d, want none", lookups, dials)
	}
}

// A block citing the reviewer's fetch transfers that result to the author,
// once, with the revision request.
func TestWebFetchReviewerResultReachesAuthorWhenCited(t *testing.T) {
	var sh *searchHarness
	cite := enginetest.ReplyFunc(func(req transport.CompleteRequest) string {
		calls := reviewerCallsOf(t, sh.Harness, req.Envelope.TurnID, "reviewer")
		if len(calls) != 1 || calls[0].Result == nil {
			return fake.VerdictApprove(req.Envelope.CandidateHash, req.Envelope.AttemptID)
		}
		return fake.VerdictBlock(req.Envelope.CandidateHash, req.Envelope.AttemptID, "b1", "high", "see "+calls[0].Result.ID, "r", "r")
	})
	roster := strings.Replace(reviewerSearchRoster(t), "max_rounds = 0", "max_rounds = 2", 1)
	sh = newFetchHarness(t, roster, map[string][]fake.Step{
		"author":   {enginetest.Reply(authorText), enginetest.Reply(revisedText)},
		"reviewer": {toolStepWith(fetchCall("r1", "https://"+fetchHost+"/page")), allowReply(), cite, v2Verdict("1", "approve", "", "b1 withdrawn")},
	}, okPage)
	reply, err := sh.Engine.Submit(toolReq("s1", "revweb", workspaceDir(t)))
	if err != nil {
		t.Fatal(err)
	}
	wantEnd(t, sh.Harness, reply.TurnID, engine.StateApproved, "all_approved")
	reqs := requestsOf(sh.Harness, "author")
	if len(reqs) != 2 {
		t.Fatalf("%d author requests, want the draft and the revision", len(reqs))
	}
	if requestsContain(reqs[:1], fetchBody) {
		t.Fatal("the reviewer's fetch reached the author before it was cited")
	}
	var feedback string
	for _, m := range reqs[1].Messages {
		feedback += m.Content + "\n"
	}
	if strings.Count(feedback, fetchBody) != 1 {
		t.Fatalf("the cited fetch should reach the author once:\n%s", feedback)
	}
}
