package acceptance

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/transport/openai"
	"github.com/boldfield/syndic/internal/wire"
)

// These tests run the engine of the Responses dialect (v16 delta section 9,
// "Engine" and the end-to-end lines of "Reasoning effort", "Request" and
// "Response") with the real adapters, over httptest servers that speak each
// dialect. Only the servers' replies are scripted: the engine's own executor
// runs the permitted calls, so a test counts effects through the network the
// provider is behind and the journal, never by trusting a scripted result.

const (
	v16Referee = "refmodel"
	v16Final   = "the final answer"
)

// v16Request is a request a fake server received.
type v16Request struct {
	Path string
	Body map[string]any
	Raw  string
}

func (r v16Request) model() string {
	m, _ := r.Body["model"].(string)
	return m
}

// effort is the reasoning effort the request carries. present is false when
// the body holds no reasoning field of either dialect.
func (r v16Request) effort() (effort string, present bool) {
	if v, ok := r.Body["reasoning_effort"]; ok {
		return fmt.Sprint(v), true
	}
	reasoning, ok := r.Body["reasoning"].(map[string]any)
	if !ok {
		return "", false
	}
	e, _ := reasoning["effort"].(string)
	return e, true
}

// items are the request's input items (Responses) or messages (Chat).
func (r v16Request) items() []map[string]any {
	key := "input"
	if _, ok := r.Body["messages"]; ok {
		key = "messages"
	}
	list, _ := r.Body[key].([]any)
	var out []map[string]any
	for _, it := range list {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// toolResult is the output of the call's result in the request, as the
// dialect carries it, and whether there is one.
func (r v16Request) toolResult(callID string) (string, bool) {
	for _, it := range r.items() {
		switch {
		case it["type"] == "function_call_output" && it["call_id"] == callID:
			s, _ := it["output"].(string)
			return s, true
		case it["role"] == "tool" && it["tool_call_id"] == callID:
			s, _ := it["content"].(string)
			return s, true
		}
	}
	return "", false
}

func (r v16Request) hasToolResult() bool {
	for _, it := range r.items() {
		if it["type"] == "function_call_output" || it["role"] == "tool" {
			return true
		}
	}
	return false
}

// v16Server is a server of one dialect. Each request is answered by the
// brain, which sees every request before it.
type v16Server struct {
	*httptest.Server
	dialect string

	mu   sync.Mutex
	reqs []v16Request
}

// v16Brain answers a request: a status and a body, or a body only when the
// status is 0.
type v16Brain func(srv *v16Server, req v16Request) (status int, body any)

func newV16Server(t *testing.T, dialect string, brain v16Brain) *v16Server {
	t.Helper()
	s := &v16Server{dialect: dialect}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req := v16Request{Path: r.URL.Path, Raw: string(raw)}
		if err := json.Unmarshal(raw, &req.Body); err != nil {
			http.Error(w, "not json", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.reqs = append(s.reqs, req)
		s.mu.Unlock()
		status, body := brain(s, req)
		w.Header().Set("Content-Type", "application/json")
		if status != 0 {
			w.WriteHeader(status)
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(s.Close)
	return s
}

// requests are the requests received, in order.
func (s *v16Server) requests() []v16Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]v16Request(nil), s.reqs...)
}

// requestsFor are the requests received for the model.
func (s *v16Server) requestsFor(model string) []v16Request {
	var out []v16Request
	for _, r := range s.requests() {
		if r.model() == model {
			out = append(out, r)
		}
	}
	return out
}

// v16Call is a call the server's reply carries.
type v16Call struct{ id, name, args string }

// reply is the body of a successful reply of the server's dialect carrying
// the text and the calls, reporting the model the manifest holds whatever model
// was asked for. Under the Responses dialect, withReasoning puts a
// reasoning item before the rest, as a server that reasons does.
func (s *v16Server) reply(_, text string, withReasoning bool, calls ...v16Call) any {
	reported := enginetest.DefaultReportedModel
	if s.dialect == config.DialectChatCompletionsV1 {
		msg := map[string]any{"role": "assistant", "content": text}
		finish := "stop"
		if len(calls) > 0 {
			finish = "tool_calls"
			var wired []map[string]any
			for _, c := range calls {
				wired = append(wired, map[string]any{"id": c.id, "type": "function", "function": map[string]any{"name": c.name, "arguments": c.args}})
			}
			msg["tool_calls"] = wired
		}
		return map[string]any{
			"model":   reported,
			"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8},
		}
	}
	var output []any
	if withReasoning {
		output = append(output, map[string]any{"type": "reasoning", "id": "rs_1", "status": "completed", "summary": []any{}})
	}
	if text != "" {
		output = append(output, map[string]any{"type": "message", "id": "msg_1", "status": "completed", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": text}}})
	}
	for _, c := range calls {
		output = append(output, map[string]any{"type": "function_call", "id": "fc_" + c.id, "status": "completed", "call_id": c.id, "name": c.name, "arguments": c.args})
	}
	return map[string]any{
		"model":  reported,
		"status": "completed",
		"output": output,
		"usage":  map[string]any{"input_tokens": 5, "output_tokens": 3},
	}
}

var (
	v16CandidateHash = regexp.MustCompile(`The candidate hash is: (\S+?)\\n`)
	v16AttemptID     = regexp.MustCompile(`The attempt ID is: (\S+?)\\n`)
)

// v16Approve is the reviewer's approval of the candidate and attempt the
// request names in its system message.
func v16Approve(req v16Request) string {
	hash, attempt := v16CandidateHash.FindStringSubmatch(req.Raw), v16AttemptID.FindStringSubmatch(req.Raw)
	if hash == nil || attempt == nil {
		return "no envelope"
	}
	return fake.VerdictApprove(hash[1], attempt[1])
}

// v16WebBrain is a model that asks for one web search and, once it holds the
// result, answers; and a referee model that decides every call as the verdict
// says. Every reply of a Responses server carries a reasoning item.
func v16WebBrain(verdict string) v16Brain {
	search, _ := json.Marshal(map[string]string{"query": "go testing"})
	return func(s *v16Server, req v16Request) (int, any) {
		switch {
		case req.model() == v16Referee:
			return 0, s.reply(req.model(), verdict+" the query serves the question", true)
		case req.model() == "llama3":
			return 0, s.reply(req.model(), v16Approve(req), true)
		case req.hasToolResult():
			return 0, s.reply(req.model(), v16Final, true)
		default:
			return 0, s.reply(req.model(), "", true, v16Call{"c1", tools.NameWebSearch, string(search)})
		}
	}
}

// v16Adapters gives the engine the real adapter of each profile's dialect,
// pointed at the server of the profile's name.
func v16Adapters(t *testing.T, servers map[string]*v16Server) enginetest.Option {
	t.Helper()
	return enginetest.WithAdapters(func(_ config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
		srv, ok := servers[ep.Name]
		if !ok {
			return nil, "", fmt.Errorf("no server for endpoint %q", ep.Name)
		}
		ep.BaseURL = srv.URL
		return openai.ForDialect(ep, config.NewEnvFileResolver(t.TempDir()))
	})
}

// v16FarFuture starts the engine's clock where no deadline has passed: the
// real adapters make real HTTP requests whose deadlines the engine takes from
// its clock, as a scripted hang that must outlast the wall clock does.
var v16FarFuture = enginetest.ClockStart(capacityFarFuture)

// v16Roster is the referee roster of v5_referee_test.go with its one endpoint
// on the Responses dialect.
func v16Roster() string {
	return strings.Replace(refRoster(""), `dialect = "chat_completions_v1"`, `dialect = "responses_v1"`, 1)
}

// v16Rig is a suite over one Responses endpoint, "local", whose author may
// search the web with the referee deciding the call.
type v16Rig struct {
	*refRig
	server *v16Server
}

func newV16Rig(t *testing.T, brain v16Brain, extra ...enginetest.Option) *v16Rig {
	t.Helper()
	srv := newV16Server(t, config.DialectResponsesV1, brain)
	n, secrets := newRefNet(t), &refSecrets{}
	opts := append(refOpts(n, secrets), v16FarFuture, v16Adapters(t, map[string]*v16Server{"local": srv}))
	s := newSuite(t, v16Roster(), nil, append(opts, extra...)...)
	return &v16Rig{refRig: &refRig{suite: s, net: n, secrets: secrets}, server: srv}
}

// forbidden are the keys no item of a Responses request holds (section 3).
var v16ForbiddenItemKeys = []string{"id", "status"}

// v16WantNoReasoningItem fails when a request holds a reasoning item or an
// item keyed by anything section 3 leaves out.
func v16WantNoReasoningItem(t *testing.T, who string, reqs []v16Request) {
	t.Helper()
	for i, req := range reqs {
		for _, it := range req.items() {
			if it["type"] == "reasoning" {
				t.Errorf("%s request %d holds a reasoning item: %v", who, i+1, it)
			}
			for _, k := range v16ForbiddenItemKeys {
				if _, ok := it[k]; ok {
					t.Errorf("%s request %d holds an item with %q: %v", who, i+1, k, it)
				}
			}
		}
		for _, k := range []string{"previous_response_id", "include"} {
			if _, ok := req.Body[k]; ok {
				t.Errorf("%s request %d holds %q", who, i+1, k)
			}
		}
	}
}

// A participant on a responses_v1 endpoint whose record says tool_calls: yes
// runs a review turn with tools to a result through a tool step in which the
// permitted call is executed, and the result is in the next request as a
// function_call_output item. The server's replies hold reasoning items; no
// request does.
func TestV16_EngineRunsToolStepOnResponsesEndpoint(t *testing.T) {
	t.Parallel()
	r := newV16Rig(t, v16WebBrain("allow"))
	turnID := r.refSubmit(t, "refreview", "")
	state, reason := r.refEnd(t, turnID)
	refWantEnd(t, state, reason, engine.StateApproved, "all_approved")
	calls := r.tlCalls(t, turnID, "author")
	tlWantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""})
	if lookups, dials, hits := r.net.sent(); lookups == 0 || dials == 0 || hits == 0 {
		t.Fatalf("lookups %d dials %d hits %d: the permitted call did not reach the provider", lookups, dials, hits)
	}

	author := r.server.requestsFor("llama2")
	if len(author) < 2 {
		t.Fatalf("the author sent %d requests, want a request and one after the tool step", len(author))
	}
	if _, ok := author[0].toolResult("c1"); ok {
		t.Fatal("the author's first request holds a result")
	}
	out, ok := author[1].toolResult("c1")
	if !ok || !strings.Contains(out, "EXTRACT-FROM-THE-PROVIDER") {
		t.Fatalf("the author's next request holds the call's output %q (found %v), want the provider's result", out, ok)
	}
	for _, it := range author[1].items() {
		if it["type"] == "function_call_output" && it["call_id"] == "c1" {
			if len(it) != 3 {
				t.Errorf("the function_call_output item is %v, want type, call_id and output only", it)
			}
		}
	}
	if path := author[0].Path; !strings.HasSuffix(path, "/responses") {
		t.Errorf("the author's request went to %q, want /responses", path)
	}
	v16WantNoReasoningItem(t, "the endpoint's", r.server.requests())
}

// With a record that says unknown, submit refuses naming the participant, and
// nothing is sent.
func TestV16_SubmitRefusesToolsWithUnknownToolCallsOnResponsesEndpoint(t *testing.T) {
	t.Parallel()
	srv := newV16Server(t, config.DialectResponsesV1, v16WebBrain("allow"))
	s := newSuite(t, v16Roster(), nil,
		enginetest.WithToolCalls("author", transport.TriUnknown),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		v16FarFuture, v16Adapters(t, map[string]*v16Server{"local": srv}))
	c := s.Dial(t)
	preset := "web"
	_, err := c.Submit(s.ctx(), wire.SubmitRequest{SubmissionID: "s1", Input: refInput, Preset: &preset})
	we := wantRefusal(t, err, wire.ErrorCodePresetInvalid)
	if we.Detail == nil || !strings.Contains(*we.Detail, "no_tool_calls:author") {
		t.Fatalf("refusal detail = %v, want no_tool_calls:author", we.Detail)
	}
	if n := s.journalCount(t, `SELECT COUNT(*) FROM turns`); n != 0 {
		t.Fatalf("%d turns created by the refused submit", n)
	}
	if n := len(srv.requests()); n != 0 {
		t.Fatalf("the endpoint received %d requests", n)
	}
}

// The referee of a responses_v1 endpoint decides a call: an allow lets the
// call run, a deny answers it with the referee's rule, and either way the
// decision went to the endpoint's /responses as a request for the referee's
// model.
func TestV16_RefereeOfAResponsesEndpointDecidesACall(t *testing.T) {
	t.Parallel()
	for _, verdict := range []string{"allow", "deny"} {
		t.Run(verdict, func(t *testing.T) {
			t.Parallel()
			r := newV16Rig(t, v16WebBrain(verdict))
			turnID := r.refSubmit(t, "webonly", "")
			state, reason := r.refEnd(t, turnID)
			refWantEnd(t, state, reason, engine.StateSoloComplete, "solo_ok")

			decisions := r.server.requestsFor(v16Referee)
			if len(decisions) != 1 || !strings.HasSuffix(decisions[0].Path, "/responses") {
				t.Fatalf("referee requests %+v, want one to /responses", decisions)
			}
			ds := refDecisions(t, r.suite)
			if len(ds) != 1 || ds[0]["verdict"] != verdict {
				t.Fatalf("decisions %+v, want one %s", ds, verdict)
			}
			_, _, hits := r.net.sent()
			calls := r.tlCalls(t, turnID, "author")
			if verdict == "allow" {
				tlWantCalls(t, calls, [2]string{journal.ToolCallExecuted, ""})
				if hits == 0 {
					t.Fatal("an allowed call did not reach the provider")
				}
				return
			}
			tlWantCalls(t, calls, [2]string{journal.ToolCallError, tools.ErrCodeRefused})
			if hits != 0 {
				t.Fatalf("a denied call reached the provider %d times", hits)
			}
			out, ok := r.server.requestsFor("llama2")[1].toolResult("c1")
			if !ok || !strings.Contains(out, tools.RuleReferee) {
				t.Fatalf("the author's next request holds %q (found %v) for the denied call, want the referee's rule", out, ok)
			}
		})
	}
}

// A model reported that differs from the manifest fails the result as it does
// on any route: the answer is never taken as the author's.
func TestV16_ReportedModelThatDiffersFailsTheResultOnResponsesEndpoint(t *testing.T) {
	t.Parallel()
	srv := newV16Server(t, config.DialectResponsesV1, func(s *v16Server, req v16Request) (int, any) {
		body := s.reply(req.model(), v16Final, false).(map[string]any)
		body["model"] = "some-other-model"
		return 0, body
	})
	s := newSuite(t, v16Roster(), nil, v16FarFuture, v16Adapters(t, map[string]*v16Server{"local": srv}))
	c := s.Dial(t)
	turnID := s.SubmitPreset(t, c, "s1", "solo")
	s.WaitTerminal(turnID)
	turn := s.Turn(t, c, turnID)
	wantTurn(t, turn, engine.StateIncomplete, "author_failed:gate:identity mismatch")
	if turn.State == engine.StateSoloComplete {
		t.Fatal("an answer from another model was presented as solo_complete")
	}
	if n := len(srv.requestsFor("llama2")); n != 1 {
		t.Fatalf("the author's endpoint received %d requests, want 1", n)
	}
}

// v16Participant is a participant of the judge endpoint.
type v16Participant struct{ id, model, effort string }

// v16RefereeRoster has an author on the endpoint "caller", whose profile
// names the referee model and sends it to the endpoint "judge". The judge
// holds the given participants, in order, and the referee model.
// callerEffort and judgeEffort are the referee_reasoning_effort of each
// profile, absent when empty.
func v16RefereeRoster(callerDialect, judgeDialect, callerEffort, judgeEffort string, judge ...v16Participant) string {
	field := func(name, value string) string {
		if value == "" {
			return ""
		}
		return fmt.Sprintf("%s = %q\n", name, value)
	}
	models := []string{`"` + v16Referee + `"`}
	var participants strings.Builder
	for _, p := range judge {
		models = append(models, fmt.Sprintf("%q", p.model))
		fmt.Fprintf(&participants, "[[participants]]\nid = %q\nmodel = %q\nroute = \"api\"\nendpoint = \"judge\"\neligible_roles = [\"author\"]\npool = \"default\"\n%s\n",
			p.id, p.model, field("reasoning_effort", p.effort))
	}
	endpoint := func(name, dialect, models, extra string) string {
		return fmt.Sprintf(`[[endpoints]]
name = %q
base_url = "http://localhost:11434/v1"
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"
dialect = %q
models = [%s]
tokens_per_byte_max = 1.0
%s
`, name, dialect, models, extra)
	}
	return `
default_preset = "review"

[deadlines]
attempt     = "300s"
turn        = "900s"
delivery    = "60s"
provisional = false

[revision]
max_rounds = 0

[[participants]]
id = "author"
model = "llama2"
route = "api"
endpoint = "caller"
eligible_roles = ["author"]
pool = "default"

[[participants]]
id = "reviewer"
model = "llama3"
route = "api"
endpoint = "caller"
eligible_roles = ["reviewer"]
pool = "default"
accept_unknown_truncation = true

` + participants.String() +
		endpoint("caller", callerDialect, `"llama2", "llama3"`,
			"referee_model = \""+v16Referee+"\"\nreferee_endpoint = \"judge\"\n"+field("referee_reasoning_effort", callerEffort)) +
		endpoint("judge", judgeDialect, strings.Join(models, ", "), field("referee_reasoning_effort", judgeEffort)) + `
[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]

[presets.webonly]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["web"]

[policy]
local_only = true
allowed_destinations = []
` + refTable
}

// v16RefereeRig is a suite over the caller and the judge, each behind a
// server of its dialect.
type v16RefereeRig struct {
	*refRig
	caller, judge *v16Server
}

func newV16RefereeRig(t *testing.T, roster string, callerDialect, judgeDialect string) *v16RefereeRig {
	t.Helper()
	caller := newV16Server(t, callerDialect, v16WebBrain("allow"))
	judge := newV16Server(t, judgeDialect, v16WebBrain("allow"))
	n, secrets := newRefNet(t), &refSecrets{}
	opts := append(refOptsUnprobed(n, secrets), v16FarFuture,
		enginetest.WithModelToolCalls("judge", v16Referee, transport.TriYes),
		v16Adapters(t, map[string]*v16Server{"caller": caller, "judge": judge}))
	s := newSuite(t, roster, nil, opts...)
	return &v16RefereeRig{refRig: &refRig{suite: s, net: n, secrets: secrets}, caller: caller, judge: judge}
}

// v16RunReferee runs the web turn and returns the requests the judge
// received for the referee's model.
func (r *v16RefereeRig) v16RunReferee(t *testing.T) []v16Request {
	t.Helper()
	turnID := r.refSubmit(t, "webonly", "")
	state, reason := r.refEnd(t, turnID)
	refWantEnd(t, state, reason, engine.StateSoloComplete, "solo_ok")
	decisions := r.judge.requestsFor(v16Referee)
	if len(decisions) != 1 {
		t.Fatalf("the judge received %d referee requests, want 1", len(decisions))
	}
	if n := len(r.caller.requestsFor(v16Referee)); n != 0 {
		t.Fatalf("the caller's endpoint received %d referee requests, want none", n)
	}
	return decisions
}

func v16WantEffort(t *testing.T, who string, req v16Request, want string) {
	t.Helper()
	if got, present := req.effort(); !present || got != want {
		t.Errorf("%s sent effort %q (present %v), want %q", who, got, present, want)
	}
}

// A chat_completions_v1 profile whose referee executes on a responses_v1
// endpoint sends that endpoint's referee_reasoning_effort, with or without a
// participant on that endpoint, and nothing is sent to the caller's own
// endpoint of the referee.
func TestV16_RefereeOnResponsesEndpointOfChatProfileSendsTheEndpointsEffort(t *testing.T) {
	t.Parallel()
	for name, judge := range map[string][]v16Participant{
		"with a participant":    {{"jp", "jm", "xhigh"}},
		"without a participant": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			roster := v16RefereeRoster(config.DialectChatCompletionsV1, config.DialectResponsesV1, "", "medium", judge...)
			r := newV16RefereeRig(t, roster, config.DialectChatCompletionsV1, config.DialectResponsesV1)
			decisions := r.v16RunReferee(t)
			v16WantEffort(t, "the referee", decisions[0], "medium")
			if _, present := r.caller.requestsFor("llama2")[0].effort(); present {
				t.Error("the chat endpoint's request carries a reasoning field")
			}
		})
	}
}

// From the final review: a referee sent to an executing endpoint that has no
// participants carries that endpoint's effort and not the effort of the
// profile that names it, whichever dialect that profile has.
func TestV16_RefereeOnEndpointWithNoParticipantsCarriesTheEndpointsEffort(t *testing.T) {
	t.Parallel()
	for _, caller := range []string{config.DialectChatCompletionsV1, config.DialectResponsesV1} {
		t.Run(caller, func(t *testing.T) {
			t.Parallel()
			callerEffort := ""
			if caller == config.DialectResponsesV1 {
				callerEffort = "max"
			}
			roster := v16RefereeRoster(caller, config.DialectResponsesV1, callerEffort, "low")
			r := newV16RefereeRig(t, roster, caller, config.DialectResponsesV1)
			v16WantEffort(t, "the referee", r.v16RunReferee(t)[0], "low")
		})
	}
}

// A responses_v1 profile whose referee executes on a chat_completions_v1
// endpoint sends no reasoning field to it, whatever the profile's own
// referee_reasoning_effort, while the profile's own participant still sends
// its effort.
func TestV16_RefereeOnChatEndpointOfResponsesProfileSendsNoReasoningField(t *testing.T) {
	t.Parallel()
	for _, own := range []string{"", "max", "unset"} {
		t.Run("own effort "+own, func(t *testing.T) {
			t.Parallel()
			roster := v16RefereeRoster(config.DialectResponsesV1, config.DialectChatCompletionsV1, own, "", v16Participant{"jp", "jm", ""})
			r := newV16RefereeRig(t, roster, config.DialectResponsesV1, config.DialectChatCompletionsV1)
			decision := r.v16RunReferee(t)[0]
			if got, present := decision.effort(); present {
				t.Errorf("the referee request carries a reasoning field %q", got)
			}
			for _, key := range []string{"reasoning", "reasoning_effort"} {
				if _, ok := decision.Body[key]; ok {
					t.Errorf("the referee request holds %q", key)
				}
			}
			v16WantEffort(t, "the author", r.caller.requestsFor("llama2")[0], "high")
		})
	}
}

// The effort of a referee request is the same whichever participant's adapter
// is reused for it and whatever the roster's order: the judge holds two
// participants at two efforts of their own, in each order, and the referee's
// request carries the judge's referee effort.
func TestV16_RefereeEffortIsTheSameWhicheverAdapterIsReusedAndWhateverTheOrder(t *testing.T) {
	t.Parallel()
	p1, p2 := v16Participant{"p1", "m1", "low"}, v16Participant{"p2", "m2", "xhigh"}
	for name, judge := range map[string][]v16Participant{"p1 first": {p1, p2}, "p2 first": {p2, p1}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			roster := v16RefereeRoster(config.DialectChatCompletionsV1, config.DialectResponsesV1, "", "minimal", judge...)
			r := newV16RefereeRig(t, roster, config.DialectChatCompletionsV1, config.DialectResponsesV1)
			v16WantEffort(t, "the referee", r.v16RunReferee(t)[0], "minimal")
		})
	}
}

// The manifest records the effective effort of each participant on a
// responses_v1 endpoint and of each referee that executes on one, and no
// effort for a participant on a chat_completions_v1 endpoint, end to end:
// through the engine's run record.
func TestV16_ManifestRecordsTheEffectiveEfforts(t *testing.T) {
	t.Parallel()
	roster := v16RefereeRoster(config.DialectChatCompletionsV1, config.DialectResponsesV1, "", "minimal",
		v16Participant{"p1", "m1", "low"}, v16Participant{"p2", "m2", ""})
	r := newV16RefereeRig(t, roster, config.DialectChatCompletionsV1, config.DialectResponsesV1)
	st, err := r.Engine.Status()
	if err != nil {
		t.Fatal(err)
	}
	run, err := r.Store.GetRun(st.RunID)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ProbeRecords        map[string]map[string]json.RawMessage `json:"probe_records"`
		RefereeProbeRecords map[string]map[string]json.RawMessage `json:"referee_probe_records"`
	}
	if err := json.Unmarshal(run.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"p1": `"low"`, "p2": `"high"`} {
		if got := string(m.ProbeRecords[id]["reasoning_effort"]); got != want {
			t.Errorf("participant %s: manifest reasoning_effort %q, want %s", id, got, want)
		}
	}
	for _, id := range []string{"author", "reviewer"} {
		if got, ok := m.ProbeRecords[id]["reasoning_effort"]; ok {
			t.Errorf("participant %s on a chat_completions_v1 endpoint: manifest reasoning_effort %s, want none", id, got)
		}
	}
	if got := string(m.RefereeProbeRecords["caller"]["reasoning_effort"]); got != `"minimal"` {
		t.Errorf("referee: manifest reasoning_effort %s, want \"minimal\"", got)
	}
}
