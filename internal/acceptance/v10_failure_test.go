package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/transport/openai"
	"github.com/boldfield/syndic/internal/wire"
)

// Acceptance of the operator's report of docs/design/v10-delta-failure-handling.md
// (section 0) over the control socket: a review of two reviewers with
// min_reviewers = 1, one of whose endpoints fails. The endpoints are httptest
// servers behind the real OpenAI-compatible adapter; the engine's clock is the
// harness's fake clock, which only moves when a test advances it, so no test
// waits for real time. Docs/acceptance/v10-failure-handling.md says which test
// covers each line of section 11.
//
//	Test                 Scenario
//	TestV10Scenario1     S1: 429 with Retry-After on every request
//	TestV10Scenario2     S2: 500 on every request
//	TestV10Scenario3     S3: 401, an endpoint-wide suspension, then resume
//	TestV10Scenario4     S4: 504 opens a hold and is not retried
//	TestV10Scenario5     S5: a restart in the middle of scenario 1

const v10RosterTOML = `
default_preset = "review"

[deadlines]
attempt     = "300s"
turn        = "900s"
delivery    = "60s"
provisional = false

[revision]
max_rounds = 0

[retry]
max = 1
base = "1s"

[suspend]
after = %d
check_interval = "30s"
check_max_interval = "10m"

[pools.pa]
concurrency = 1
[pools.p1]
concurrency = 1
[pools.p2]
concurrency = 1

[[participants]]
id = "author"
model = "m"
route = "api"
endpoint = "ea"
eligible_roles = ["author"]
pool = "pa"

[[participants]]
id = "rev1"
model = "m"
route = "api"
endpoint = "e1"
eligible_roles = ["reviewer"]
pool = "p1"
accept_unknown_truncation = true

[[participants]]
id = "rev2"
model = "m"
route = "api"
endpoint = "e2"
eligible_roles = ["reviewer"]
pool = "p2"
accept_unknown_truncation = true

%s

[presets.review]
mode = "review"
author = "author"
required_reviewers = ["rev1", "rev2"]
min_reviewers = 1

[policy]
local_only = true
allowed_destinations = []
`

const v10EndpointTOML = `
[[endpoints]]
name = %q
base_url = %q
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["m"]
tokens_per_byte_max = 1.0
`

// v10Fault is what an endpoint answers to every request while it is faulty.
type v10Fault struct {
	status int
	header map[string]string
}

// v10Endpoint is an httptest server that speaks the OpenAI-compatible routes
// the engine uses: chat completions, answered as the author or as a reviewer
// that approves, and the models list. While it has a fault it answers that
// to every request, the models list included.
type v10Endpoint struct {
	name   string
	srv    *httptest.Server
	author bool

	mu      sync.Mutex
	clock   *enginetest.FakeClock
	fault   *v10Fault
	env     transport.AttemptEnvelope
	chat    []time.Time // the injected clock at each chat request
	models  int
	changed chan struct{}
}

func newV10Endpoint(t *testing.T, name string, author bool) *v10Endpoint {
	t.Helper()
	e := &v10Endpoint{name: name, author: author, changed: make(chan struct{})}
	e.srv = httptest.NewServer(http.HandlerFunc(e.serve))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *v10Endpoint) now() time.Time {
	if e.clock == nil {
		return time.Time{}
	}
	return e.clock.Now()
}

func (e *v10Endpoint) serve(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	e.mu.Lock()
	fault, env := e.fault, e.env
	if strings.HasSuffix(r.URL.Path, "/models") {
		e.models++
	} else {
		e.chat = append(e.chat, e.now())
	}
	close(e.changed)
	e.changed = make(chan struct{})
	e.mu.Unlock()

	if fault != nil {
		for k, v := range fault.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(fault.status)
		_, _ = w.Write([]byte(`{"error":{"message":"fault"}}`))
		return
	}
	if strings.HasSuffix(r.URL.Path, "/models") {
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
		return
	}
	content := authorOK
	if !e.author && env.Phase == "review" {
		content = fake.VerdictApprove(env.CandidateHash, env.AttemptID)
	} else if !e.author {
		content = "ok"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": enginetest.DefaultReportedModel,
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
	})
}

func (e *v10Endpoint) setFault(f *v10Fault) {
	e.mu.Lock()
	e.fault = f
	e.mu.Unlock()
}

func (e *v10Endpoint) setEnvelope(env transport.AttemptEnvelope) {
	e.mu.Lock()
	e.env = env
	e.mu.Unlock()
}

// chatTimes are the injected-clock readings of the chat requests received.
func (e *v10Endpoint) chatTimes() []time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]time.Time(nil), e.chat...)
}

func (e *v10Endpoint) chats() int { return len(e.chatTimes()) }

func (e *v10Endpoint) modelsChecks() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.models
}

// waitChats blocks until the endpoint has received n chat requests.
func (e *v10Endpoint) waitChats(t *testing.T, ctx context.Context, n int) {
	t.Helper()
	for {
		e.mu.Lock()
		have, changed := len(e.chat), e.changed
		e.mu.Unlock()
		if have >= n {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("endpoint %s received %d chat requests, want %d", e.name, have, n)
		}
	}
}

// v10Tap hands the endpoint the envelope of each request before the real
// adapter sends it, so the reviewer's verdict names the candidate and the
// attempt the engine sent. Everything else is the real adapter's.
type v10Tap struct {
	transport.Adapter
	ep *v10Endpoint
}

func (a v10Tap) Complete(ctx context.Context, req transport.CompleteRequest) (transport.CompleteResult, error) {
	a.ep.setEnvelope(req.Envelope)
	return a.Adapter.Complete(ctx, req)
}

// v10Rig is a running engine whose three participants are on three httptest
// endpoints behind the real OpenAI-compatible adapter. rev2's endpoint is the
// one the scenarios break.
type v10Rig struct {
	t         *testing.T
	s         *suite
	c         *client.Client
	author    *v10Endpoint
	rev1      *v10Endpoint
	rev2      *v10Endpoint
	submitted int
	lastWait  int64
}

func (r *v10Rig) newAdapter(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
	var e *v10Endpoint
	switch ep.Name {
	case "ea":
		e = r.author
	case "e1":
		e = r.rev1
	case "e2":
		e = r.rev2
	default:
		return nil, "", fmt.Errorf("v10: no endpoint %q", ep.Name)
	}
	return v10Tap{Adapter: openai.New(ep, nil), ep: e}, enginetest.AdapterVersion, nil
}

func newV10Rig(t *testing.T, suspendAfter int) *v10Rig {
	t.Helper()
	r := &v10Rig{
		t:      t,
		author: newV10Endpoint(t, "ea", true),
		rev1:   newV10Endpoint(t, "e1", false),
		rev2:   newV10Endpoint(t, "e2", false),
	}
	eps := ""
	for _, e := range []*v10Endpoint{r.author, r.rev1, r.rev2} {
		eps += fmt.Sprintf(v10EndpointTOML, e.name, e.srv.URL)
	}
	r.s = newSuite(t, fmt.Sprintf(v10RosterTOML, suspendAfter, eps), nil, enginetest.WithAdapters(r.newAdapter), enginetest.ClockStart(time.Date(2100, time.January, 1, 12, 0, 0, 0, time.UTC)))
	for _, e := range []*v10Endpoint{r.author, r.rev1, r.rev2} {
		e.clock = r.s.Clock
	}
	r.c = r.s.Dial(t)
	return r
}

// restart crashes the engine and starts another on the same journal, with the
// same endpoints behind the same real adapter.
func (r *v10Rig) restart() {
	r.t.Helper()
	s := r.s
	s.stopServer()
	s.h.Crash()
	eng, err := engine.New(engine.Options{
		NoStartupProbes: true,
		Store:           s.Store,
		Hub:             s.Hub,
		RosterPath:      s.RosterPath,
		EngineVersion:   enginetest.EngineVersion,
		Clock:           s.Clock,
		NewAdapter:      r.newAdapter,
	})
	if err != nil {
		r.t.Fatalf("engine.New: %v", err)
	}
	if err := eng.Start(); err != nil {
		r.t.Fatalf("engine.Start: %v", err)
	}
	r.t.Cleanup(func() {
		if err := eng.Stop(context.Background()); err != nil {
			r.t.Errorf("engine.Stop: %v", err)
		}
	})
	s.engines = append(s.engines, s.Engine)
	s.Engine = eng
	s.startServer()
	s.events = s.subscribe()
	r.c = s.Dial(r.t)
}

func (r *v10Rig) submit() string {
	r.t.Helper()
	r.submitted++
	return r.s.Submit(r.t, r.c, fmt.Sprintf("v10-%d", r.submitted))
}

// finish waits for the turn to end and returns its record.
func (r *v10Rig) finish(turnID string) wire.TurnReply {
	r.t.Helper()
	r.s.WaitTerminal(turnID)
	return r.s.Turn(r.t, r.c, turnID)
}

// wantReduced requires the turn approved on rev1 alone, rev2 excused with
// cause in round 0.
func (r *v10Rig) wantReduced(turn wire.TurnReply, cause string) {
	r.t.Helper()
	wantTurn(r.t, turn, engine.StateApproved, "approved_reduced:rev2")
	if len(turn.Excused) != 1 || turn.Excused[0] != (wire.Excusal{Participant: "rev2", Cause: cause, Round: 0}) {
		r.t.Fatalf("excused = %+v, want rev2 in round 0 with cause %q", turn.Excused, cause)
	}
}

func (r *v10Rig) wantAllApproved(turnID string) {
	r.t.Helper()
	turn := r.finish(turnID)
	wantTurn(r.t, turn, engine.StateApproved, "all_approved")
	if len(turn.Excused) != 0 {
		r.t.Fatalf("excused = %+v, want none", turn.Excused)
	}
}

// waitWait blocks until an attempt_wait event newer than the last one this
// returned arrives, and returns it.
func (r *v10Rig) waitWait() wire.EvAttemptWait {
	r.t.Helper()
	ev := r.s.WaitEvent(func(ev event) bool {
		_, ok := body[wire.EvAttemptWait](ev, wire.EventKindAttemptWait)
		return ok && ev.Seq > r.lastWait
	})
	r.lastWait = ev.Seq
	w, _ := body[wire.EvAttemptWait](ev, wire.EventKindAttemptWait)
	return w
}

// waitHealth blocks until a member_health event for the row with the state
// arrives that is newer than after, and returns it.
func (r *v10Rig) waitHealth(endpoint, model, state string) wire.EvMemberHealth {
	r.t.Helper()
	var got wire.EvMemberHealth
	r.s.WaitEvent(func(ev event) bool {
		h, ok := body[wire.EvMemberHealth](ev, wire.EventKindMemberHealth)
		if ok && h.EndpointName == endpoint && h.Model == model && h.State == state {
			got = h
			return true
		}
		return false
	})
	return got
}

// waitStreak waits for rev2's member row to be healthy with the streak.
func (r *v10Rig) waitStreak(n int) {
	r.t.Helper()
	r.s.WaitEvent(func(ev event) bool {
		h, ok := body[wire.EvMemberHealth](ev, wire.EventKindMemberHealth)
		return ok && h.EndpointName == "e2" && h.Model == "m" && h.State == "healthy" && h.Streak == n
	})
}

// health is the status row for the endpoint and model, or the zero row.
func (r *v10Rig) health(endpoint, model string) wire.StatusHealth {
	r.t.Helper()
	for _, h := range r.s.Status(r.t, r.c).Health {
		if h.Endpoint == endpoint && h.Model == model {
			return h
		}
	}
	return wire.StatusHealth{}
}

func (r *v10Rig) participant(id string) wire.Participant {
	r.t.Helper()
	for _, p := range r.s.Status(r.t, r.c).Participants {
		if p.ID == id {
			return p
		}
	}
	r.t.Fatalf("status lists no participant %q", id)
	return wire.Participant{}
}

// outage is a failing rev2 endpoint and what the engine is to make of it.
type v10Outage struct {
	fault *v10Fault
	// minWait is the least the engine may wait before the retry.
	minWait time.Duration
	// serverWait is the wait the server stated, as attempt_wait reports it.
	serverWait time.Duration
	// cause is the excusal cause of a turn whose retries are spent.
	cause string
	// suspension is the cause of the row the second such turn suspends.
	suspension string
	// state is what the participant shows while it is suspended.
	state string
	// perTurn is how many attempts of rev2 a turn ends in failure: the
	// review attempt, and the terminal delivery when it is sent.
	perTurn int
}

// cooling is whether the fault carries a wait, so that rev2 is under a
// cooldown when the turn ends and the terminal delivery is not sent to it.
func (o v10Outage) cooling() bool { return o.serverWait > 0 }

// suspendAfter is the suspend.after that makes the second turn suspend.
func (o v10Outage) suspendAfter() int { return 2 * o.perTurn }

// waitRetry drives the wait of an attempt of rev2 that has had its first
// failing request, number first of the endpoint's chat requests, and returns
// when its retry has been sent. It asserts that the engine waited what it
// should and sent nothing to the endpoint in the meantime.
func (r *v10Rig) waitRetry(o v10Outage, first int) {
	r.t.Helper()
	ctx := r.s.ctx()
	w := r.waitWait()
	if w.N != 1 || w.DelayMs < o.minWait.Milliseconds() {
		r.t.Fatalf("attempt_wait = %+v, want retry 1 after at least %v", w, o.minWait)
	}
	if o.serverWait > 0 && (w.ServerWaitMs == nil || *w.ServerWaitMs != o.serverWait.Milliseconds()) {
		r.t.Fatalf("attempt_wait.server_wait_ms = %v, want %d", w.ServerWaitMs, o.serverWait.Milliseconds())
	}
	delay := time.Duration(w.DelayMs) * time.Millisecond
	if err := r.s.Clock.WaitTimer(ctx, delay); err != nil {
		r.t.Fatalf("no timer for the retry's %v: %v", delay, err)
	}
	r.s.Clock.Advance(delay - time.Millisecond)
	if n := r.rev2.chats(); n != first {
		r.t.Fatalf("rev2's endpoint received %d requests during the wait, want %d", n, first)
	}
	r.s.Clock.Advance(time.Millisecond)
	r.rev2.waitChats(r.t, ctx, first+1)
	times := r.rev2.chatTimes()
	if gap := times[first].Sub(times[first-1]); gap < o.minWait {
		r.t.Fatalf("the retry was sent %v after the request, want at least %v", gap, o.minWait)
	}
}

// failedTurn submits a turn while rev2's endpoint fails and drives it on the
// injected clock to the end: the review attempt, its wait and its retry, then
// the terminal delivery. A delivery to a reviewer under a cooldown is not
// sent, and one to a reviewer that is not is sent, fails as well and is not
// retried. With held, a cooldown from before is still in force: the engine
// sends nothing for the review until it has passed. It returns the ended
// turn.
func (r *v10Rig) failedTurn(o v10Outage, held bool) wire.TurnReply {
	r.t.Helper()
	ctx := r.s.ctx()
	before := r.rev2.chats()
	reviews := r.rev1.chats()
	turnID := r.submit()
	if held {
		r.rev1.waitChats(r.t, ctx, reviews+1)
		if n := r.rev2.chats(); n != before {
			r.t.Fatalf("rev2's endpoint received %d requests under a cooldown still in force", n-before)
		}
		r.s.Clock.Advance(o.minWait*5/4 + time.Millisecond) // the wait and its jitter, at most a quarter more
	}
	r.rev2.waitChats(r.t, ctx, before+1)
	r.waitRetry(o, before+1)
	turn := r.finish(turnID)
	if o.cooling() {
		r.wantDelivery(turnID, "not_sent:rate_limited", "not_sent:suspended")
		if n := r.rev2.chats(); n != before+2 {
			r.t.Fatalf("rev2's endpoint received %d requests, want the request and its retry only (%d)", n, before+2)
		}
		return turn
	}
	r.rev2.waitChats(r.t, ctx, before+3)
	r.wantDelivery(turnID, "http_500")
	return turn
}

// settled waits until the turn's three terminal deliveries, to the author and
// both reviewers, are recorded and no attempt of the turn is pending, so that
// a crash after it leaves no attempt in flight to hold a pool.
func (r *v10Rig) settled(turnID string) {
	r.t.Helper()
	ctx := r.s.ctx()
	for {
		pending, deliveries := false, 0
		for _, a := range r.s.Turn(r.t, r.c, turnID).Attempts {
			pending = pending || a.TransportStatus == ""
			if a.Phase == "terminal_delivery" {
				deliveries++
			}
		}
		if !pending && deliveries == 3 {
			return
		}
		select {
		case <-ctx.Done():
			r.t.Fatalf("an attempt of turn %s is still pending", turnID)
		case <-time.After(2 * time.Millisecond):
		}
	}
}

// wantDelivery waits for the turn's terminal delivery to rev2 to be recorded
// and requires one of the transport statuses: a delivery to a reviewer under
// a cooldown is not sent, nor is one to a reviewer the turn has just suspended.
func (r *v10Rig) wantDelivery(turnID string, statuses ...string) {
	r.t.Helper()
	ctx := r.s.ctx()
	for {
		for _, a := range r.s.Turn(r.t, r.c, turnID).Attempts {
			if a.Participant == "rev2" && a.Phase == "terminal_delivery" && a.TransportStatus != "" {
				for _, status := range statuses {
					if a.TransportStatus == status {
						return
					}
				}
				r.t.Fatalf("terminal delivery to rev2 ended %q, want one of %q", a.TransportStatus, statuses)
			}
		}
		select {
		case <-ctx.Done():
			r.t.Fatalf("the terminal delivery to rev2 was not recorded")
		case <-time.After(2 * time.Millisecond):
		}
	}
}

// skipped submits a turn while rev2 is suspended and requires that nothing
// is sent to its endpoint and it is excused as suspended.
func (r *v10Rig) skipped(cause string) {
	r.t.Helper()
	before := r.rev2.chats()
	turn := r.finish(r.submit())
	r.wantReduced(turn, "suspended:"+cause)
	if n := r.rev2.chats(); n != before {
		r.t.Fatalf("rev2's endpoint received %d requests for a suspended member, want none", n-before)
	}
}

// reduced runs the first half of the operator's report for one outage:
// retries spent, an excusal and a reduced approval, and after suspend.after
// such turns a suspension that dispatches nothing more to the member.
func (r *v10Rig) reduced(o v10Outage) {
	r.t.Helper()
	r.rev2.setFault(o.fault)

	turn := r.failedTurn(o, false)
	r.wantReduced(turn, o.cause)
	r.waitStreak(o.perTurn)

	r.wantReduced(r.failedTurn(o, o.cooling()), o.cause)
	r.waitHealth("e2", "m", "suspended")
	h := r.health("e2", "m")
	if h.State != "suspended" || h.Cause != o.suspension {
		r.t.Fatalf("after two exhausted turns rev2's row is %+v, want suspended for %s", h, o.suspension)
	}
	if p := r.participant("rev2"); p.State != o.state || p.Health == nil || p.Health.Row != "member" {
		r.t.Fatalf("rev2 shows state %q health %+v, want %q on its member row", p.State, p.Health, o.state)
	}
	r.skipped(o.suspension)
}

// recover removes the fault, lets the engine find out, and requires that the
// next turn's attempt to rev2 restores the row and that the turn after is a
// plain approval.
func (r *v10Rig) recover(o v10Outage) {
	r.t.Helper()
	r.rev2.setFault(nil)
	r.s.Clock.Advance(40 * time.Second) // past the cooldown and a check interval
	r.waitHealth("e2", "m", "trial")
	if h := r.health("e2", "m"); h.State != "trial" {
		r.t.Fatalf("rev2's row is %+v after the endpoint recovered, want trial", h)
	}
	before := r.rev2.chats()
	r.wantAllApproved(r.submit())
	if r.rev2.chats() == before {
		r.t.Fatal("the trial turn sent nothing to rev2")
	}
	if h := r.health("e2", "m"); h.State != "healthy" || h.Streak != 0 {
		r.t.Fatalf("rev2's row is %+v after its trial, want healthy with streak 0", h)
	}
	r.wantAllApproved(r.submit())
}

var v10Throttled = v10Outage{
	fault:      &v10Fault{status: http.StatusTooManyRequests, header: map[string]string{"Retry-After": "5"}},
	minWait:    5 * time.Second,
	serverWait: 5 * time.Second,
	cause:      "failed:throttled:http_429",
	suspension: "throttled",
	state:      "rate_limited",
	perTurn:    1,
}

// TestV10Scenario1 is the operator's report: a reviewer whose endpoint answers
// 429 with Retry-After on every request. The engine waits what the server
// asked and sends nothing meanwhile, excuses the reviewer when its retries
// are spent and approves reduced on the other, suspends the member after
// suspend.after such turns and dispatches nothing more to it, and when the
// endpoint recovers the row goes to trial, the next turn's attempt restores
// it and the turn after is all_approved.
func TestV10Scenario1(t *testing.T) {
	t.Parallel()
	r := newV10Rig(t, v10Throttled.suspendAfter())
	r.reduced(v10Throttled)
	r.recover(v10Throttled)
}

// TestV10Scenario2 is scenario 1's shape for a 500 on every request: the
// retry waits the engine's own delay, and the endpoint's models list is what
// finds the recovery.
func TestV10Scenario2(t *testing.T) {
	t.Parallel()
	o := v10Outage{
		fault:      &v10Fault{status: http.StatusInternalServerError},
		minWait:    time.Second,
		cause:      "failed:server_fault:http_500",
		suspension: "server_error",
		state:      "server_error",
		perTurn:    2,
	}
	r := newV10Rig(t, o.suspendAfter())
	r.reduced(o)
	if n := r.rev2.modelsChecks(); n != 0 {
		t.Fatalf("a check of the models list ran %d times before anything could recover", n)
	}
	r.recover(o)
	if r.rev2.modelsChecks() == 0 {
		t.Fatal("the row went to trial with no check of the models list")
	}
}

// TestV10Scenario3 is a 401: the endpoint row is suspended at once, the
// attempt is not retried, and resume after the fault is removed puts the row
// to trial and then the next turn restores it.
func TestV10Scenario3(t *testing.T) {
	t.Parallel()
	r := newV10Rig(t, 2)
	r.rev2.setFault(&v10Fault{status: http.StatusUnauthorized})

	turn := r.finish(r.submit())
	r.wantReduced(turn, "failed:rejected_config:unauthorized")
	if n := r.rev2.chats(); n != 1 {
		t.Fatalf("rev2's endpoint received %d requests for a 401, want 1: it is not retried", n)
	}
	r.waitHealth("e2", "*", "suspended")
	if h := r.health("e2", "*"); h.State != "suspended" || h.Cause != "unauthorized" {
		t.Fatalf("the endpoint row is %+v after one 401, want suspended for unauthorized", h)
	}
	if h := r.health("e2", "m"); h.State == "suspended" {
		t.Fatalf("the member row is %+v: a 401 suspends the endpoint row", h)
	}
	if p := r.participant("rev2"); p.State != "unauthorized" || p.Health == nil || p.Health.Row != "endpoint" {
		t.Fatalf("rev2 shows state %q health %+v, want unauthorized on the endpoint row", p.State, p.Health)
	}
	r.skipped("unauthorized")

	r.rev2.setFault(nil)
	reply, err := r.c.Resume(r.s.ctx(), wire.ResumeRequest{Participant: ptr("rev2")})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if len(reply.Rows) != 1 || reply.Rows[0] != (wire.HealthRowRef{Endpoint: "e2", Model: "*", State: "trial"}) {
		t.Fatalf("resume changed %+v, want the endpoint row, now trial", reply.Rows)
	}
	before := r.rev2.chats()
	r.wantAllApproved(r.submit())
	if r.rev2.chats() == before {
		t.Fatal("the trial turn sent nothing to rev2")
	}
	if h := r.health("e2", "*"); h.State != "healthy" {
		t.Fatalf("the endpoint row is %+v after its trial, want healthy", h)
	}
	r.wantAllApproved(r.submit())
}

// TestV10Scenario4 is a 504: the result is uncertain, so a capacity hold opens
// on rev2's pool and the request is not retried however long the clock runs.
func TestV10Scenario4(t *testing.T) {
	t.Parallel()
	r := newV10Rig(t, 2)
	r.rev2.setFault(&v10Fault{status: http.StatusGatewayTimeout})

	turn := r.finish(r.submit())
	r.wantReduced(turn, "failed:uncertain:http_504")
	if h := r.s.holds(t, r.c, "p2"); len(h) != 1 {
		t.Fatalf("holds on rev2's pool = %+v, want the one a 504 opens", h)
	}
	if h := r.s.holds(t, r.c, "p1"); len(h) != 0 {
		t.Fatalf("holds on rev1's pool = %+v, want none", h)
	}
	r.s.Clock.Advance(10 * time.Minute)
	if n := r.rev2.chats(); n != 1 {
		t.Fatalf("rev2's endpoint received %d requests for a 504, want 1: it is not retried", n)
	}
	for _, ev := range r.s.Events() {
		if _, ok := body[wire.EvAttemptWait](ev, wire.EventKindAttemptWait); ok {
			t.Fatal("an attempt waited to retry a 504")
		}
	}
}

// TestV10Scenario5 restarts the engine in the middle of scenario 1: after the
// first exhausted turn, which left a cooldown and a streak of 1, and again
// after the second, which suspended the row. The cooldown still holds the
// first restart's next request back; the streak is why one more turn suspends;
// the suspension still dispatches nothing after the second.
func TestV10Scenario5(t *testing.T) {
	t.Parallel()
	r := newV10Rig(t, v10Throttled.suspendAfter())
	o := v10Throttled
	r.rev2.setFault(o.fault)

	first := r.failedTurn(o, false)
	r.wantReduced(first, o.cause)
	r.waitStreak(1)
	r.settled(first.TurnID)
	cooldown := r.s.Status(t, r.c).Cooldowns
	if len(cooldown) != 1 || cooldown[0].NotBefore == nil {
		t.Fatalf("cooldowns = %+v, want the one record the 429s earned", cooldown)
	}

	r.restart()
	after := r.s.Status(t, r.c).Cooldowns
	if len(after) != 1 || after[0].ScopeKey != cooldown[0].ScopeKey || after[0].NotBefore == nil || *after[0].NotBefore != *cooldown[0].NotBefore {
		t.Fatalf("cooldowns after a restart = %+v, want %+v", after, cooldown)
	}
	r.s.WaitEvent(func(ev event) bool {
		es, ok := body[wire.EvEngineStarted](ev, wire.EventKindEngineStarted)
		return ok && len(es.Cooldowns) == 1
	})

	// The cooldown has not passed: the next turn's review waits it out and
	// sends nothing meanwhile, and the streak of 1 is why this turn's
	// exhausted attempt suspends the row.
	second := r.failedTurn(o, true)
	r.wantReduced(second, o.cause)
	r.waitHealth("e2", "m", "suspended")
	r.settled(second.TurnID)

	r.restart()
	if h := r.health("e2", "m"); h.State != "suspended" || h.Cause != "throttled" || h.Streak != 2 {
		t.Fatalf("rev2's row after a restart is %+v, want suspended for throttled with its streak", h)
	}
	r.s.WaitEvent(func(ev event) bool {
		es, ok := body[wire.EvEngineStarted](ev, wire.EventKindEngineStarted)
		return ok && len(es.SuspendedRows) == 1 && es.SuspendedRows[0].State == "suspended"
	})
	r.skipped("throttled")
}
