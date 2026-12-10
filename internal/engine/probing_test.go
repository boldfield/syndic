package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/transport/openai"
	"github.com/boldfield/syndic/internal/wire"
)

const probeAdapterVersion = "probetest/1"

// probeRoster has an author and a reviewer on one endpoint, each in its own
// pool, so a hold on one pool leaves the other clear.
func probeRoster(billing string) string {
	return fmt.Sprintf(`
default_preset = "review"

[deadlines]
attempt     = "300s"
turn        = "900s"
delivery    = "60s"
provisional = false

[[participants]]
id = "author"
model = "m-author"
route = "api"
endpoint = "ep"
eligible_roles = ["author"]
pool = "pa"

[[participants]]
id = "reviewer"
model = "m-reviewer"
route = "api"
endpoint = "ep"
eligible_roles = ["reviewer"]
pool = "pb"
accept_unknown_truncation = true

[[endpoints]]
name = "ep"
base_url = "http://localhost:11434/v1"
declared_location = "local"
declared_execution = "local"
declared_billing = %q
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["m-author", "m-reviewer", "m-referee"]
tokens_per_byte_max = 1.0

[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]

[presets.solo]
mode = "solo"
author = "author"
required_reviewers = []

[pools.pa]
concurrency = 1

[pools.pb]
concurrency = 1

[policy]
local_only = true
allowed_destinations = []
`, billing)
}

// probeSpy wraps an adapter to count Probe calls and record the models and
// steps they reach. fail, when set, is returned after the probe's first
// request was announced to BeforeSend, as an adapter would report it.
type probeSpy struct {
	transport.Adapter
	mu      sync.Mutex
	models  []string
	steps   []string
	fail    error
	onProbe func(model string)
}

func (s *probeSpy) Probe(ctx context.Context, endpoint, model string, opts transport.ProbeOptions) (transport.CapabilityRecord, error) {
	s.mu.Lock()
	s.models = append(s.models, model)
	fail := s.fail
	s.mu.Unlock()
	if s.onProbe != nil {
		s.onProbe(model)
	}
	inner := opts.BeforeSend
	opts.BeforeSend = func(r *transport.ProbeRequest) error {
		s.mu.Lock()
		s.steps = append(s.steps, model+"/"+r.Step)
		s.mu.Unlock()
		if inner == nil {
			return nil
		}
		return inner(r)
	}
	if fail != nil {
		if err := opts.BeforeSend(&transport.ProbeRequest{Model: model, Step: "models"}); err != nil {
			return transport.CapabilityRecord{}, fmt.Errorf("%w: %w", transport.ErrNotSent, err)
		}
		return transport.CapabilityRecord{}, fail
	}
	return s.Adapter.Probe(ctx, endpoint, model, opts)
}

func (s *probeSpy) probed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.models...)
}

// goodCapability is a complete record, so a probe of it is usable.
func goodCapability() transport.CapabilityRecord {
	return transport.CapabilityRecord{
		Identity:                 transport.NewUnknownIdentity(),
		AuthMode:                 "none",
		ReportedModel:            "reported",
		MaxTokensField:           "max_tokens",
		Streaming:                transport.TriUnknown,
		CancelObservable:         transport.TriUnknown,
		UsageAvailable:           transport.TriUnknown,
		ModelsEndpoint:           transport.TriUnknown,
		ModelListed:              transport.TriUnknown,
		SystemRoleHonored:        transport.TriUnknown,
		EligibleRequiredReviewer: transport.TriUnknown,
		FinishReasons:            map[string]transport.CompletionStatus{},
		OverLength:               "not_run:skipped",
		AdapterVersion:           probeAdapterVersion,
		ObservedAt:               time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC),
		Raw:                      json.RawMessage("{}"),
	}
}

// probeEnv is a journal, a roster file and one spy per participant; start
// builds an engine over them, so a second start is a restart.
type probeEnv struct {
	t          *testing.T
	store      *journal.Store
	db         *journal.DB
	hub        *hub.Hub
	rosterPath string
	spies      map[string]*probeSpy
	clock      *testClock
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) AfterFunc(d time.Duration, f func()) func() bool {
	timer := time.AfterFunc(24*time.Hour, f) // never fires within a test
	return timer.Stop
}

func newProbeEnv(t *testing.T, rosterTOML string, capability transport.CapabilityRecord, uncertainStep string) *probeEnv {
	t.Helper()
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	if err := os.WriteFile(rosterPath, []byte(rosterTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := enginetest.OpenJournal(filepath.Join(dir, "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := journal.NewStore(db)
	env := &probeEnv{
		t: t, store: store, db: db, hub: hub.New(store, 0), rosterPath: rosterPath,
		spies: map[string]*probeSpy{},
		clock: &testClock{t: time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)},
	}
	for _, id := range []string{"author", "reviewer"} {
		env.spies[id] = &probeSpy{Adapter: fake.New(nil, fake.Options{Capability: capability, ProbeUncertainStep: uncertainStep})}
	}
	return env
}

func (env *probeEnv) newEngine(mutate func(*engine.Options)) *engine.Engine {
	env.t.Helper()
	o := engine.Options{
		Store: env.store, Hub: env.hub, RosterPath: env.rosterPath,
		EngineVersion: "probetest", Clock: env.clock,
		NewAdapter: func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			if s, ok := env.spies[p.ID]; ok {
				return s, probeAdapterVersion, nil
			}
			return nil, "", errors.New("no adapter for " + p.ID)
		},
	}
	if mutate != nil {
		mutate(&o)
	}
	eng, err := engine.New(o)
	if err != nil {
		env.t.Fatal(err)
	}
	return eng
}

func (env *probeEnv) start(mutate func(*engine.Options)) *engine.Engine {
	env.t.Helper()
	eng := env.newEngine(mutate)
	if err := eng.Start(); err != nil {
		env.t.Fatalf("Start: %v", err)
	}
	env.t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	return eng
}

type probeEvent struct {
	Seq     int64
	Kind    string
	Payload json.RawMessage
}

func (env *probeEnv) events() []probeEvent {
	env.t.Helper()
	evs, err := env.store.EventsSince(0, 10000)
	if err != nil {
		env.t.Fatal(err)
	}
	var out []probeEvent
	for _, e := range evs {
		out = append(out, probeEvent{Seq: e.Seq, Kind: e.Kind, Payload: e.Data})
	}
	return out
}

func (env *probeEnv) lastStarted() wire.EvEngineStarted {
	env.t.Helper()
	var started wire.EvEngineStarted
	for _, e := range env.events() {
		if e.Kind == wire.EventKindEngineStarted {
			started = wire.EvEngineStarted{}
			if err := json.Unmarshal(e.Payload, &started); err != nil {
				env.t.Fatal(err)
			}
		}
	}
	return started
}

// finishes returns the probe_finished events of the events after seq.
func (env *probeEnv) finishes(afterSeq int64) map[string]wire.EvProbeFinished {
	env.t.Helper()
	out := map[string]wire.EvProbeFinished{}
	for _, e := range env.events() {
		if e.Seq > afterSeq && e.Kind == wire.EventKindProbeFinished {
			var f wire.EvProbeFinished
			if err := json.Unmarshal(e.Payload, &f); err != nil {
				env.t.Fatal(err)
			}
			out[f.Participant] = f
		}
	}
	return out
}

func (env *probeEnv) lastSeq() int64 {
	evs := env.events()
	if len(evs) == 0 {
		return 0
	}
	return evs[len(evs)-1].Seq
}

func (env *probeEnv) count(query string, args ...any) int {
	env.t.Helper()
	var n int
	if err := env.db.Conn().QueryRow(query, args...).Scan(&n); err != nil {
		env.t.Fatal(err)
	}
	return n
}

func participantDetail(t *testing.T, eng *engine.Engine, id string) (state, detail string) {
	t.Helper()
	st, err := eng.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Participants {
		if p.ID == id {
			if p.Detail != nil {
				detail = *p.Detail
			}
			return p.State, detail
		}
	}
	t.Fatalf("participant %s not in status", id)
	return "", ""
}

func TestStartupProbeMakesParticipantsUsableInThisRun(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.start(nil)

	for id, model := range map[string]string{"author": "m-author", "reviewer": "m-reviewer"} {
		if got := env.spies[id].probed(); len(got) != 1 || got[0] != model {
			t.Fatalf("%s probed %v, want [%s]", id, got, model)
		}
		if state, detail := participantDetail(t, eng, id); state == engine.ParticipantUnprobed || detail != "" {
			t.Fatalf("%s state %q detail %q, want usable in this run", id, state, detail)
		}
	}
	if started := env.lastStarted(); len(started.Unprobed) != 0 {
		t.Fatalf("engine_started.unprobed = %v", started.Unprobed)
	}
	hello := eng.Hello()
	if hello.State != "started" || hello.ManifestHash == nil {
		t.Fatalf("hello = %+v", hello)
	}

	// The frozen manifest records the probed participants as usable.
	run, err := env.store.GetRun(hello.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.State != "started" || !strings.Contains(string(run.Manifest), "reported") {
		t.Fatalf("manifest does not freeze the probe records: state %q manifest %s", run.State, run.Manifest)
	}

	// Event order: run_opened, probe events, engine_started.
	var kinds []string
	for _, e := range env.events() {
		kinds = append(kinds, e.Kind)
	}
	order := strings.Join(kinds, ",")
	if !strings.HasPrefix(order, "run_opened,probe_started,probe_finished,probe_started,probe_finished,engine_started") {
		t.Fatalf("event order = %s", order)
	}
	for id, f := range env.finishes(0) {
		if f.Outcome != "probed" || f.Detail != nil {
			t.Fatalf("%s finished %+v", id, f)
		}
	}

	// Every request was a dispatch: an attempt row of phase probe, settled,
	// owned by the run and by no turn, with no hold and no phantom turn.
	if n := env.count(`SELECT COUNT(*) FROM attempts WHERE phase = 'probe' AND state = 'completed' AND turn_id IS NULL AND probe_run_id = ?`, hello.RunID); n == 0 {
		t.Fatal("no settled probe attempt rows")
	}
	if n := env.count(`SELECT COUNT(*) FROM attempts WHERE state != 'completed'`); n != 0 {
		t.Fatalf("%d attempts left pending or unknown", n)
	}
	if n := env.count(`SELECT COUNT(*) FROM capacity_holds`); n != 0 {
		t.Fatalf("%d holds after clean probes", n)
	}
	if n := env.count(`SELECT COUNT(*) FROM turns`); n != 0 {
		t.Fatalf("%d turns; probing must not create any", n)
	}
	steps := len(env.spies["author"].steps) + len(env.spies["reviewer"].steps)
	if n := env.count(`SELECT COUNT(*) FROM attempts WHERE phase = 'probe'`); n != steps || steps == 0 {
		t.Fatalf("attempt rows = %d, requests announced = %d; want one row per request", n, steps)
	}
}

func TestStartupProbeSendsNothingForUsableRecords(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.start(nil)
	first := env.lastSeq()
	attempts := env.count(`SELECT COUNT(*) FROM attempts`)

	env.start(nil) // restart over the records the first start wrote

	for id, spy := range env.spies {
		if n := len(spy.probed()); n != 1 {
			t.Fatalf("%s probed %d times across two starts, want 1", id, n)
		}
	}
	if got := env.count(`SELECT COUNT(*) FROM attempts`); got != attempts {
		t.Fatalf("attempts %d -> %d: a restart with usable records sent requests", attempts, got)
	}
	if len(env.finishes(first)) != 0 {
		t.Fatalf("probe events on a start with usable records: %v", env.finishes(first))
	}
}

func TestStartupProbeBillingGate(t *testing.T) {
	for _, tc := range []struct {
		billing    string
		flag       bool
		wantProbed bool
		noExternal bool
	}{
		{"none", false, true, false},
		{"flat", false, true, false},
		{"metered", false, false, false},
		{"unknown", false, false, false},
		{"metered", true, true, false},
		{"unknown", true, true, false},
		{"metered", true, false, true},
	} {
		t.Run(fmt.Sprintf("%s/flag=%v", tc.billing, tc.flag), func(t *testing.T) {
			roster := probeRoster(tc.billing)
			if tc.billing == "metered" && !tc.noExternal {
				roster = strings.Replace(roster, `declared_billing = "metered"`, `declared_billing = "metered"`+"\nspending_control = \"external\"", 1)
			}
			env := newProbeEnv(t, roster, goodCapability(), "")
			eng := env.start(func(o *engine.Options) { o.ProbeMissing = tc.flag })
			probed := len(env.spies["author"].probed()) + len(env.spies["reviewer"].probed())
			if tc.wantProbed != (probed == 2) || (!tc.wantProbed && probed != 0) {
				t.Fatalf("probed %d participants, want probed=%v", probed, tc.wantProbed)
			}
			state, detail := participantDetail(t, eng, "author")
			if tc.wantProbed && state == engine.ParticipantUnprobed {
				t.Fatalf("author still unprobed: %q", detail)
			}
			if !tc.wantProbed && (state != engine.ParticipantUnprobed || detail != "no_record") {
				t.Fatalf("author state %q detail %q, want unprobed no_record", state, detail)
			}
			if !tc.wantProbed && len(env.finishes(0)) != 0 {
				t.Fatalf("probe events for an endpoint that is not probed: %v", env.finishes(0))
			}
		})
	}
}

func TestStartupProbeFailureLeavesEngineAvailable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		reason string
	}{
		{"unreachable", transport.ErrUnreachable, "unreachable"},
		{"unauthorized", transport.ErrUnauthorized, "unauthorized"},
		{"model_unavailable", transport.ErrModelUnavailable, "model_unavailable"},
		{"incomplete", fmt.Errorf("%w: no model", transport.ErrIncompleteProbe), "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
			env.spies["reviewer"].fail = tc.err
			eng := env.start(nil)

			hello := eng.Hello()
			if hello.State != "started" || hello.ManifestHash == nil {
				t.Fatalf("hello = %+v: a failed probe must not stop the engine", hello)
			}
			state, detail := participantDetail(t, eng, "reviewer")
			if state != engine.ParticipantUnprobed || detail != "probe_failed:"+tc.reason {
				t.Fatalf("reviewer state %q detail %q, want unprobed probe_failed:%s", state, detail, tc.reason)
			}
			if state, detail := participantDetail(t, eng, "author"); state == engine.ParticipantUnprobed {
				t.Fatalf("author unprobed (%s): one failure must not spoil the others", detail)
			}
			f := env.finishes(0)["reviewer"]
			if f.Outcome != "probe_failed" || f.Detail == nil || *f.Detail != tc.reason {
				t.Fatalf("probe_finished = %+v", f)
			}
			if got := env.lastStarted().Unprobed; len(got) != 1 || got[0] != "reviewer" {
				t.Fatalf("engine_started.unprobed = %v", got)
			}
			// No usable record was written, and recovery and reads work. A
			// transport failure after the request was recorded may have
			// reached the server, so it leaves a hold; an incomplete probe
			// got its responses and holds nothing.
			wantHolds := 1
			if tc.reason == "incomplete" {
				wantHolds = 0
			}
			if got := env.count(`SELECT COUNT(*) FROM capacity_holds`); got != wantHolds {
				t.Fatalf("holds = %d, want %d", got, wantHolds)
			}
			if env.count(`SELECT COUNT(*) FROM attempts WHERE state != 'completed'`) != 0 {
				t.Fatal("a settled request left its attempt pending")
			}
			if wantHolds == 1 {
				// Restart never resends to the held pool.
				env.spies["reviewer"].fail = nil
				before := len(env.spies["reviewer"].probed())
				env.start(nil)
				if got := len(env.spies["reviewer"].probed()); got != before {
					t.Fatalf("restart probed the held pool again (%d -> %d)", before, got)
				}
			}
			if _, err := eng.Status(); err != nil {
				t.Fatalf("status: %v", err)
			}
		})
	}
}

func TestStartupProbePostSendFailureLeavesHoldAndRestartDoesNotResend(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.spies["author"].fail = transport.ErrUncertain
	eng := env.start(nil)

	if state, detail := participantDetail(t, eng, "author"); state != engine.ParticipantUnprobed || detail != "probe_failed:hold" {
		t.Fatalf("author state %q detail %q, want probe_failed:hold", state, detail)
	}
	if state, _ := participantDetail(t, eng, "reviewer"); state == engine.ParticipantUnprobed {
		t.Fatal("the other pool was not probed")
	}
	holds, err := env.store.UnreleasedHolds()
	if err != nil || len(holds) != 1 || holds[0].Pool != "pa" {
		t.Fatalf("holds = %+v, %v; want one uncertain-capacity hold on pa", holds, err)
	}
	attempt, err := env.store.GetAttempt(holds[0].AttemptID)
	if err != nil || attempt.Phase != "probe" || attempt.TurnID != "" {
		t.Fatalf("held attempt = %+v, %v", attempt, err)
	}
	var capacity *wire.EvCapacity
	for _, e := range env.events() {
		if e.Kind == wire.EventKindCapacity {
			capacity = new(wire.EvCapacity)
			if err := json.Unmarshal(e.Payload, capacity); err != nil {
				t.Fatal(err)
			}
		}
	}
	if capacity == nil || capacity.Pool != "pa" || capacity.HeldByAttempt != holds[0].AttemptID {
		t.Fatalf("capacity event = %+v", capacity)
	}
	if got := env.lastStarted().UncertainCapacity; len(got) != 1 || got[0] != "pa" {
		t.Fatalf("engine_started.uncertain_capacity = %v", got)
	}

	// Restart: the held pool is not probed again, however the endpoint
	// answers; the free pool still is (it already has its record).
	env.spies["author"].fail = nil
	before := len(env.spies["author"].probed())
	seq := env.lastSeq()
	eng2 := env.start(nil)
	if got := len(env.spies["author"].probed()); got != before {
		t.Fatalf("restart probed the held pool again (%d -> %d)", before, got)
	}
	if state, detail := participantDetail(t, eng2, "author"); state != engine.ParticipantUnprobed || detail != "probe_failed:hold" {
		t.Fatalf("author after restart: state %q detail %q", state, detail)
	}
	f := env.finishes(seq)["author"]
	if f.Outcome != "probe_failed" || f.Detail == nil || *f.Detail != "hold" {
		t.Fatalf("restart probe_finished = %+v", f)
	}
	if _, started := env.finishes(seq)["reviewer"]; started {
		t.Fatal("a participant with a usable record was probed on restart")
	}
}

func TestStartupProbeUncertainStepOfFakeAdapter(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "max_tokens")
	eng := env.start(nil)
	for _, id := range []string{"author", "reviewer"} {
		if _, detail := participantDetail(t, eng, id); detail != "probe_failed:hold" {
			t.Fatalf("%s detail %q, want probe_failed:hold", id, detail)
		}
	}
	holds, err := env.store.UnreleasedHolds()
	if err != nil || len(holds) != 2 {
		t.Fatalf("holds = %+v, %v; want one per pool", holds, err)
	}
	// models settled before the failing request; max_tokens is the one held.
	var steps []string
	for _, spy := range env.spies {
		steps = append(steps, spy.steps...)
	}
	if len(steps) != 4 {
		t.Fatalf("steps = %v", steps)
	}
	if n := env.count(`SELECT COUNT(*) FROM attempts WHERE state = 'completed' AND status = 'complete'`); n != 2 {
		t.Fatalf("settled attempts = %d, want the two models requests", n)
	}
	if n := env.count(`SELECT COUNT(*) FROM attempts WHERE status = 'interrupted'`); n != 2 {
		t.Fatalf("interrupted attempts = %d, want the two held requests", n)
	}
}

func TestStartupProbeCrashLeavesPendingRequestThatRestartHolds(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	// A previous process journaled a probe request for pool pa and died
	// before it knew the outcome.
	var attemptID string
	err := env.store.Tx(func(tx *journal.Tx) error {
		runID, err := tx.AllocateEngineRun()
		if err != nil {
			return err
		}
		attemptID, err = tx.BeginProbeAttempt(journal.ProbeAttemptParams{
			RunID: runID, Participant: "author", Endpoint: "ep", Model: "m-author", Pool: "pa", Step: "max_tokens",
			Group: []journal.GroupMember{{EndpointName: "ep", Model: "m-author"}},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	eng := env.start(nil)

	if got := env.spies["author"].probed(); len(got) != 0 {
		t.Fatalf("restart re-sent a probe for %v whose outcome was unknown", got)
	}
	attempt, err := env.store.GetAttempt(attemptID)
	if err != nil || attempt.State != "unknown" {
		t.Fatalf("attempt = %+v, %v; want unknown", attempt, err)
	}
	if h, found, err := env.store.GetHold(attemptID); err != nil || !found || h.Pool != "pa" || h.ReleasedAt != nil {
		t.Fatalf("hold = %+v found=%v err=%v", h, found, err)
	}
	if _, detail := participantDetail(t, eng, "author"); detail != "probe_failed:hold" {
		t.Fatalf("author detail %q", detail)
	}
	if _, detail := participantDetail(t, eng, "reviewer"); detail == "probe_failed:hold" {
		t.Fatal("an ordinary hold on pa blocked pb")
	}
	if got := env.spies["reviewer"].probed(); len(got) != 1 {
		t.Fatalf("reviewer probed %v, want its own pool probed", got)
	}
	if started := env.lastStarted(); started.RecoveredAttempts != 1 {
		t.Fatalf("recovered_attempts = %d", started.RecoveredAttempts)
	}
}

// A pending probe attempt whose hold was already released is recovered like
// any other: it becomes unknown, no second hold is opened, and the release
// stands, so the pool is free and is probed again.
func TestStartupProbeCrashLeavesPendingRequestWhoseHoldWasReleased(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	var attemptID string
	err := env.store.Tx(func(tx *journal.Tx) error {
		runID, err := tx.AllocateEngineRun()
		if err != nil {
			return err
		}
		attemptID, err = tx.BeginProbeAttempt(journal.ProbeAttemptParams{
			RunID: runID, Participant: "author", Endpoint: "ep", Model: "m-author", Pool: "pa", Step: "max_tokens",
			Group: []journal.GroupMember{{EndpointName: "ep", Model: "m-author"}},
		})
		if err != nil {
			return err
		}
		if err := tx.OpenHold(journal.Hold{
			AttemptID: attemptID, Pool: "pa", EndpointName: "ep", Model: "m-author",
			Group: []journal.GroupMember{{EndpointName: "ep", Model: "m-author"}}, HeldSince: time.Now(),
		}); err != nil {
			return err
		}
		return tx.ReleaseHold(attemptID, "operator", "released before the restart")
	})
	if err != nil {
		t.Fatal(err)
	}

	env.start(nil)

	attempt, err := env.store.GetAttempt(attemptID)
	if err != nil || attempt.State != "unknown" {
		t.Fatalf("attempt = %+v, %v; want unknown", attempt, err)
	}
	if h, found, err := env.store.GetHold(attemptID); err != nil || !found || h.ReleasedAt == nil || h.ReleasedHow != "operator" {
		t.Fatalf("hold = %+v found=%v err=%v; want the release to stand", h, found, err)
	}
	if holds, err := env.store.UnreleasedHolds(); err != nil || len(holds) != 0 {
		t.Fatalf("unreleased holds = %+v, %v; want none", holds, err)
	}
	if err := env.store.OpenHold(journal.Hold{
		AttemptID: attemptID, Pool: "pa", EndpointName: "ep", Model: "m-author",
		Group: []journal.GroupMember{{EndpointName: "ep", Model: "m-author"}}, HeldSince: time.Now(),
	}); err == nil {
		t.Fatal("a second hold was opened for the attempt")
	}
	var unknown int
	for _, e := range env.events() {
		if e.Kind == wire.EventKindAttemptUnknown {
			var ev wire.EvAttemptUnknown
			if err := json.Unmarshal(e.Payload, &ev); err != nil {
				t.Fatal(err)
			}
			if ev.AttemptID == attemptID {
				unknown++
			}
		}
	}
	if unknown != 1 {
		t.Fatalf("attempt_unknown events = %d, want 1", unknown)
	}
	if started := env.lastStarted(); started.RecoveredAttempts != 1 || len(started.UncertainCapacity) != 0 {
		t.Fatalf("engine_started = %+v; want one recovered attempt and no uncertain capacity", started)
	}
	// The released pool is free, so its participant is probed as usual.
	if got := env.spies["author"].probed(); len(got) != 1 {
		t.Fatalf("author probed %v, want its free pool probed once", got)
	}
}

func TestStartupProbeOrphanedHoldBlocksEveryProbe(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	// A hold from a roster that no longer has its group: no current pool
	// contains a member, so no pool can be shown clear of it.
	err := env.store.Tx(func(tx *journal.Tx) error {
		runID, err := tx.AllocateEngineRun()
		if err != nil {
			return err
		}
		id, err := tx.BeginProbeAttempt(journal.ProbeAttemptParams{
			RunID: runID, Endpoint: "gone", Model: "gone-model", Pool: "old",
			Group: []journal.GroupMember{{EndpointName: "gone", Model: "gone-model"}},
		})
		if err != nil {
			return err
		}
		if err := tx.CompleteProbeAttempt(id, "interrupted", "reset"); err != nil {
			return err
		}
		return tx.OpenHold(journal.Hold{
			AttemptID: id, Pool: "old", EndpointName: "gone", Model: "gone-model",
			Group:     []journal.GroupMember{{EndpointName: "gone", Model: "gone-model"}},
			HeldSince: time.Now(),
		})
	})
	if err != nil {
		t.Fatal(err)
	}

	eng := env.start(nil)

	for id, spy := range env.spies {
		if got := spy.probed(); len(got) != 0 {
			t.Fatalf("%s probed %v while an orphaned hold exists", id, got)
		}
		if _, detail := participantDetail(t, eng, id); detail != "probe_failed:hold" {
			t.Fatalf("%s detail %q, want probe_failed:hold", id, detail)
		}
	}
	if hello := eng.Hello(); hello.State != "started" {
		t.Fatalf("hello = %+v", hello)
	}
	if started := env.lastStarted(); len(started.OrphanedHolds) != 1 || len(started.Unprobed) != 2 {
		t.Fatalf("engine_started = %+v", started)
	}
}

func TestStartupProbeOrdinaryHoldBlocksOnlyItsPool(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	err := env.store.Tx(func(tx *journal.Tx) error {
		runID, err := tx.AllocateEngineRun()
		if err != nil {
			return err
		}
		group := []journal.GroupMember{{EndpointName: "ep", Model: "m-reviewer"}}
		id, err := tx.BeginProbeAttempt(journal.ProbeAttemptParams{
			RunID: runID, Endpoint: "ep", Model: "m-reviewer", Pool: "pb", Group: group,
		})
		if err != nil {
			return err
		}
		if err := tx.CompleteProbeAttempt(id, "interrupted", "reset"); err != nil {
			return err
		}
		return tx.OpenHold(journal.Hold{AttemptID: id, Pool: "pb", EndpointName: "ep", Model: "m-reviewer", Group: group, HeldSince: time.Now()})
	})
	if err != nil {
		t.Fatal(err)
	}
	eng := env.start(nil)

	if got := env.spies["reviewer"].probed(); len(got) != 0 {
		t.Fatalf("held pool probed: %v", got)
	}
	if _, detail := participantDetail(t, eng, "reviewer"); detail != "probe_failed:hold" {
		t.Fatalf("reviewer detail %q", detail)
	}
	if got := env.spies["author"].probed(); len(got) != 1 {
		t.Fatalf("author probed %v; a hold on another pool must not block it", got)
	}
	if state, _ := participantDetail(t, eng, "author"); state == engine.ParticipantUnprobed {
		t.Fatal("author unprobed")
	}
}

func TestStartupProbeRefereeIdentity(t *testing.T) {
	restore := engine.SetRefereeIdentities(func(*config.Roster) []engine.RefereeIdentity {
		return []engine.RefereeIdentity{{Endpoint: "ep", Model: "m-referee"}}
	})
	defer restore()

	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.start(nil)

	found := false
	for _, spy := range env.spies {
		for _, m := range spy.probed() {
			if m == "m-referee" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the referee identity was not probed")
	}
	rec, ok, err := env.store.LatestProbeRecord("ep", "m-referee")
	if err != nil || !ok || !strings.Contains(string(rec.Manifest), "m-referee") {
		t.Fatalf("referee record = %+v found=%v err=%v", rec, ok, err)
	}
	var referee wire.EvProbeFinished
	for label, f := range env.finishes(0) {
		if strings.HasPrefix(label, "referee:") {
			referee = f
		}
	}
	if referee.Outcome != "probed" {
		t.Fatalf("referee probe_finished = %+v", referee)
	}

	// With its record usable, a restart probes nothing, not even the referee.
	total := 0
	for _, spy := range env.spies {
		total += len(spy.probed())
	}
	env.start(nil)
	after := 0
	for _, spy := range env.spies {
		after += len(spy.probed())
	}
	if after != total {
		t.Fatalf("restart probed again: %d -> %d", total, after)
	}
}

func TestStartupProbeHelloAndSubmitDuringProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.newEngine(nil)

	var hello wire.HelloReply
	var submitErr, statusErr error
	var status wire.StatusReply
	var attempts int
	once := sync.Once{}
	env.spies["author"].onProbe = func(string) {
		once.Do(func() {
			hello = eng.Hello()
			status, statusErr = eng.Status()
			_, submitErr = eng.Submit(wire.SubmitRequest{SubmissionID: "s1", Input: "q"})
			attempts = env.count(`SELECT COUNT(*) FROM turns`)
		})
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })

	if hello.State != "probing" || hello.ManifestHash != nil || hello.RunID == "" {
		t.Fatalf("hello during probing = %+v", hello)
	}
	opened, found, err := env.store.RunOpenedSeq(hello.RunID)
	if err != nil || !found || hello.RunFirstSeq != opened {
		t.Fatalf("run_first_seq %d, run_opened %d (found %v, %v)", hello.RunFirstSeq, opened, found, err)
	}
	if statusErr != nil || status.RunID != hello.RunID || status.RosterHash == "" || hello.RosterHash != status.RosterHash || len(status.Participants) == 0 {
		t.Fatalf("status during probing = %+v, %v", status, statusErr)
	}
	var we *wire.Error
	if !errors.As(submitErr, &we) || we.Code != wire.ErrorCodeProbing {
		t.Fatalf("submit during probing = %v, want probing refusal", submitErr)
	}
	if attempts != 0 {
		t.Fatalf("submit during probing wrote %d turns", attempts)
	}
	if after := eng.Hello(); after.State != "started" || after.ManifestHash == nil || after.RunID != hello.RunID || after.RunFirstSeq != hello.RunFirstSeq {
		t.Fatalf("hello after start = %+v, during = %+v", after, hello)
	}
}

// TestStartupProbeStatusDuringLaterProbe reads status while the reviewer is
// being probed: the author's probe has settled, so its record is reported as
// it stands, usable after a success and probe_failed after a failure, before
// anything is frozen.
func TestStartupProbeStatusDuringLaterProbe(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fail       error
		wantUsable bool
	}{
		{name: "earlier probe succeeded", wantUsable: true},
		{name: "earlier probe failed", fail: transport.ErrUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
			env.spies["author"].fail = tc.fail
			eng := env.newEngine(nil)

			var authorState, authorDetail, reviewerState, helloState string
			env.spies["reviewer"].onProbe = func(string) {
				helloState = eng.Hello().State
				authorState, authorDetail = participantDetail(t, eng, "author")
				reviewerState, _ = participantDetail(t, eng, "reviewer")
			}
			if err := eng.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = eng.Stop(context.Background()) })

			if helloState != "probing" {
				t.Fatalf("hello during the reviewer probe = %q, want probing", helloState)
			}
			if reviewerState != engine.ParticipantUnprobed {
				t.Fatalf("reviewer during its own probe = %q, want unprobed", reviewerState)
			}
			if tc.wantUsable {
				if authorState == engine.ParticipantUnprobed || authorDetail != "" {
					t.Fatalf("author after its probe succeeded = %q %q, want usable", authorState, authorDetail)
				}
			} else if authorState != engine.ParticipantUnprobed || !strings.HasPrefix(authorDetail, "probe_failed:") {
				t.Fatalf("author after its probe failed = %q %q, want unprobed probe_failed", authorState, authorDetail)
			}
			if state, _ := participantDetail(t, eng, "reviewer"); state == engine.ParticipantUnprobed {
				t.Fatal("reviewer unprobed after its probe succeeded")
			}
		})
	}
}

// TestStartupProbeEvidence covers the raw record and export a start-time
// probe writes, as `syndic probe` does: an incomplete probe still writes both
// for diagnosis, and evidence that cannot be written, or a raw dir inside a
// git worktree, leaves the participant unprobed with the engine started.
func TestStartupProbeEvidence(t *testing.T) {
	incomplete := goodCapability()
	incomplete.ReportedModel = ""
	notDir := func(t *testing.T) string {
		path := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	worktree := func(t *testing.T) string {
		repo := t.TempDir()
		if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(repo, "raw")
	}
	cases := []struct {
		name       string
		capability transport.CapabilityRecord
		raw        func(t *testing.T) string
		export     func(t *testing.T) string
		wantDetail string // "" means usable
		wantRaw    bool
		wantExport bool
	}{
		{"usable", goodCapability(), tempDir, tempDir, "", true, true},
		{"incomplete written for diagnosis", incomplete, tempDir, tempDir, "probe_failed:incomplete", true, true},
		{"raw write fails", goodCapability(), notDir, tempDir, "probe_failed:incomplete", false, true},
		{"export write fails", goodCapability(), tempDir, notDir, "probe_failed:incomplete", true, false},
		{"raw dir inside git worktree", goodCapability(), worktree, tempDir, "probe_failed:incomplete", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newProbeEnv(t, probeRoster("flat"), tc.capability, "")
			raw, export := tc.raw(t), tc.export(t)
			eng := env.start(func(o *engine.Options) { o.ProbeRawDir, o.ProbeExportDir = raw, export })

			if hello := eng.Hello(); hello.State != "started" {
				t.Fatalf("hello state %q, want started", hello.State)
			}
			for _, id := range []string{"author", "reviewer"} {
				state, detail := participantDetail(t, eng, id)
				if tc.wantDetail == "" && (state == engine.ParticipantUnprobed || detail != "") {
					t.Fatalf("%s state %q detail %q, want usable", id, state, detail)
				}
				if tc.wantDetail != "" && (state != engine.ParticipantUnprobed || detail != tc.wantDetail) {
					t.Fatalf("%s state %q detail %q, want unprobed %s", id, state, detail, tc.wantDetail)
				}
			}
			if wantRuns := map[bool]int{true: 2, false: 0}[tc.wantDetail == ""]; env.count(`SELECT COUNT(*) FROM runs WHERE kind = 'probe'`) != wantRuns {
				t.Fatalf("probe runs = %d, want %d", env.count(`SELECT COUNT(*) FROM runs WHERE kind = 'probe'`), wantRuns)
			}
			for name, c := range map[string]struct {
				dir  string
				want bool
			}{"raw": {raw, tc.wantRaw}, "export": {export, tc.wantExport}} {
				entries, _ := os.ReadDir(c.dir)
				if got := len(entries) == 2; got != c.want {
					t.Fatalf("%s dir %s has %d entries, want evidence for both probes: %v", name, c.dir, len(entries), c.want)
				}
			}
		})
	}
}

func tempDir(t *testing.T) string { return t.TempDir() }

func TestStartupOnRunOpenedRunsBeforeProbes(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	var probesAtOpen int
	var state string
	var eng *engine.Engine
	eng = env.newEngine(func(o *engine.Options) {
		o.OnRunOpened = func() error {
			probesAtOpen = len(env.spies["author"].probed()) + len(env.spies["reviewer"].probed())
			state = eng.Hello().State
			return nil
		}
	})
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	if probesAtOpen != 0 || state != "probing" {
		t.Fatalf("at run opened: %d probes, state %q; want 0 and probing", probesAtOpen, state)
	}
}

func statusParticipant(t *testing.T, eng *engine.Engine, id string) wire.Participant {
	t.Helper()
	st, err := eng.Status()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, p := range st.Participants {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("%s not in status", id)
	return wire.Participant{}
}

// TestStatusSurfacesProbeFailureDetail drives the real openai adapter against
// an httptest server: the failing step and HTTP status in status are the ones
// the probe recorded, and the retry command names the daemon's own paths.
func TestStatusSurfacesProbeFailureDetail(t *testing.T) {
	for _, tc := range []struct {
		name       string
		chatStatus int
		wantStatus string
		wantDetail string
		// A 401 suspends the endpoint, so the next probe on it is not sent.
		reviewerBlocked bool
	}{
		{"unauthorized", 401, "HTTP 401", "probe_failed:unauthorized", true},
		{"forbidden", 403, "HTTP 403", "probe_failed:unauthorized", false},
		{"model missing", 404, "HTTP 404", "probe_failed:model_unavailable", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/models") {
					_, _ = w.Write([]byte(`{"data":[]}`))
					return
				}
				w.WriteHeader(tc.chatStatus)
			}))
			t.Cleanup(srv.Close)
			env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
			eng := env.start(func(o *engine.Options) {
				o.JournalPath = "/var/lib/my journal/j.sqlite"
				o.SecretsDir = "/etc/syn'dic"
				o.NewAdapter = func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
					if p.ID == "author" {
						ep.BaseURL = srv.URL
						return openai.New(ep, nil), probeAdapterVersion, nil
					}
					return env.spies[p.ID], probeAdapterVersion, nil
				}
			})
			author := statusParticipant(t, eng, "author")
			if author.ProbeAtStart {
				t.Error("failed probe marked probed at start")
			}
			if _, detail := participantDetail(t, eng, "author"); detail != tc.wantDetail {
				t.Errorf("detail = %q, want %q", detail, tc.wantDetail)
			}
			if author.FailingStep == nil || *author.FailingStep != "max_tokens" {
				t.Errorf("FailingStep = %v, want max_tokens", author.FailingStep)
			}
			if author.ServerStatus == nil || *author.ServerStatus != tc.wantStatus {
				t.Errorf("ServerStatus = %v, want %s", author.ServerStatus, tc.wantStatus)
			}
			want := "syndic probe --endpoint ep --model m-author --roster " + env.rosterPath +
				" --journal '/var/lib/my journal/j.sqlite' --secrets-dir '/etc/syn'\\''dic'"
			if author.RetryCommand == nil || *author.RetryCommand != want {
				t.Errorf("RetryCommand = %v, want %q", author.RetryCommand, want)
			}
			reviewer := statusParticipant(t, eng, "reviewer")
			if tc.reviewerBlocked {
				if reviewer.ProbeAtStart || reviewer.State != engine.ParticipantUnprobed {
					t.Errorf("reviewer = %+v, want unprobed: its endpoint is suspended", reviewer)
				}
				return
			}
			if !reviewer.ProbeAtStart || reviewer.RetryCommand != nil || reviewer.FailingStep != nil {
				t.Errorf("reviewer = %+v, want probed at start without retry detail", reviewer)
			}
		})
	}
}

// TestStatusProbeFailureStepIsTheFailedOne checks that a tolerated earlier
// non-2xx response (/models 404) is never reported as the cause of a later
// failure: the step is the one that failed, and it has no status when the
// connection was reset before a response.
func TestStatusProbeFailureStepIsTheFailedOne(t *testing.T) {
	for _, tc := range []struct {
		name     string
		okChats  int  // chat requests answered before the connection is reset
		first400 bool // the first chat request gets a tolerated 400
		wantStep string
	}{
		{"max_tokens reset (not retried)", 0, false, "max_tokens"},
		{"max_tokens 400 then max_completion_tokens reset", 1, true, "max_completion_tokens"},
		{"system_role reset", 1, false, "system_role"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chats int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/models") {
					_, _ = w.Write([]byte(`{"data":[]}`))
					return
				}
				chats++
				if chats > tc.okChats {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						_ = conn.Close()
					}
					return
				}
				if tc.first400 && chats == 1 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"model":"m-author","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
			}))
			t.Cleanup(srv.Close)
			env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
			eng := env.start(func(o *engine.Options) {
				o.NewAdapter = func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
					if p.ID == "author" {
						ep.BaseURL = srv.URL
						return openai.New(ep, nil), probeAdapterVersion, nil
					}
					return env.spies[p.ID], probeAdapterVersion, nil
				}
			})
			author := statusParticipant(t, eng, "author")
			if author.FailingStep == nil || *author.FailingStep != tc.wantStep {
				t.Errorf("FailingStep = %v, want %s", author.FailingStep, tc.wantStep)
			}
			if author.ServerStatus != nil {
				t.Errorf("ServerStatus = %v, want none for a reset connection", *author.ServerStatus)
			}
		})
	}
}

// TestStatusProbeAtStartDuringProbing blocks the second probe and reads
// status: the participant probed first already reads probed at start.
func TestStatusProbeAtStartDuringProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.newEngine(nil)
	var mid wire.Participant
	var midReviewer wire.Participant
	env.spies["reviewer"].onProbe = func(string) {
		mid = statusParticipant(t, eng, "author")
		midReviewer = statusParticipant(t, eng, "reviewer")
	}
	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })
	if !mid.ProbeAtStart || mid.RetryCommand != nil {
		t.Errorf("author mid-probe = %+v, want probed at start", mid)
	}
	if midReviewer.ProbeAtStart || midReviewer.RetryCommand == nil {
		t.Errorf("reviewer mid-probe = %+v, want unprobed with retry command", midReviewer)
	}
}

// TestStatusConcurrentReadDuringProbing verifies that Status can be read
// concurrently while probing is happening without data races.
func TestStatusConcurrentReadDuringProbing(t *testing.T) {
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.newEngine(nil)

	var statusErrors []error
	var mu sync.Mutex
	var wg sync.WaitGroup

	env.spies["author"].onProbe = func(string) {
		// While the author probe is running, spawn multiple goroutines
		// to read status concurrently
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				st, err := eng.Status()
				mu.Lock()
				if err != nil {
					statusErrors = append(statusErrors, err)
				}
				if err == nil && len(st.Participants) == 0 {
					statusErrors = append(statusErrors, fmt.Errorf("empty participants"))
				}
				mu.Unlock()
			}()
		}
	}

	if err := eng.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })

	wg.Wait()

	mu.Lock()
	if len(statusErrors) > 0 {
		t.Fatalf("status read errors during probing: %v", statusErrors)
	}
	mu.Unlock()

	// Verify final state has all participants marked appropriately
	st, err := eng.Status()
	if err != nil {
		t.Fatal(err)
	}
	probed := 0
	for _, p := range st.Participants {
		if p.ProbeAtStart {
			probed++
		}
	}
	if probed != 2 {
		t.Fatalf("probed participants = %d, want 2", probed)
	}
}

// refereeFailingAdapter probes the referee's model through bad and every other
// model through the embedded adapter.
type refereeFailingAdapter struct {
	transport.Adapter
	bad transport.Adapter
}

func (a refereeFailingAdapter) Probe(ctx context.Context, endpoint, model string, opts transport.ProbeOptions) (transport.CapabilityRecord, error) {
	if model == "m-referee" {
		return a.bad.Probe(ctx, endpoint, model, opts)
	}
	return a.Adapter.Probe(ctx, endpoint, model, opts)
}

// TestStatusReportsRefereeProbeSubjectAndFlags drives a failing referee probe
// whose server echoes the credential back. The status must name the referee
// without any role, carry its failure and retry command, set the preset and
// accepted-truncation flags, and never hold the secret.
func TestStatusReportsRefereeProbeSubjectAndFlags(t *testing.T) {
	const secret = "sk-test-credential-do-not-leak"
	t.Setenv("SYNDIC_TEST_REFEREE_TOKEN", secret)
	restore := engine.SetRefereeIdentities(func(*config.Roster) []engine.RefereeIdentity {
		return []engine.RefereeIdentity{{Endpoint: "ep", Model: "m-referee"}}
	})
	defer restore()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("bad credential " + r.Header.Get("Authorization")))
	}))
	t.Cleanup(srv.Close)

	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	eng := env.start(func(o *engine.Options) {
		o.NewAdapter = func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			// The referee shares the first participant's adapter on its
			// endpoint, so that adapter fails only the referee's model.
			bad := ep
			bad.BaseURL = srv.URL
			bad.Auth = &config.SecretRef{Source: "env", Name: "SYNDIC_TEST_REFEREE_TOKEN"}
			return refereeFailingAdapter{Adapter: env.spies[p.ID], bad: openai.New(bad, config.NewEnvFileResolver(t.TempDir()))}, probeAdapterVersion, nil
		}
	})
	st, err := eng.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.ProbeSubjects) != 1 {
		t.Fatalf("probe subjects = %+v, want the referee", st.ProbeSubjects)
	}
	ref := st.ProbeSubjects[0]
	if ref.Kind != "referee" || ref.Endpoint != "ep" || ref.Model != "m-referee" || ref.State != "unprobed" {
		t.Errorf("referee subject = %+v", ref)
	}
	if ref.Detail == nil || !strings.Contains(*ref.Detail, "probe_failed") {
		t.Errorf("referee detail = %v, want a probe_failed reason", ref.Detail)
	}
	if ref.FailingStep == nil || ref.ServerStatus == nil || *ref.ServerStatus != "HTTP 401" {
		t.Errorf("referee failure = step %v status %v detail %v", ref.FailingStep, ref.ServerStatus, *ref.Detail)
	}
	if ref.RetryCommand == nil || !strings.HasPrefix(*ref.RetryCommand, "syndic probe --endpoint ep --model m-referee --roster ") {
		t.Errorf("referee retry = %v", ref.RetryCommand)
	}
	for _, p := range st.Participants {
		if p.ID == "referee:ep:m-referee" {
			t.Errorf("referee listed as a participant: %+v", p)
		}
	}
	if r := statusParticipant(t, eng, "reviewer"); !r.AcceptUnknownTruncation || !r.InDefaultPreset {
		t.Errorf("reviewer = accept %v preset %v, want both", r.AcceptUnknownTruncation, r.InDefaultPreset)
	}
	if a := statusParticipant(t, eng, "author"); a.AcceptUnknownTruncation || !a.InDefaultPreset {
		t.Errorf("author = accept %v preset %v, want preset only", a.AcceptUnknownTruncation, a.InDefaultPreset)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("status holds the credential: %s", raw)
	}
}

// rewriteRoster replaces the roster the env's engine loads.
func (env *probeEnv) rewriteRoster(rosterTOML string) {
	env.t.Helper()
	if err := os.WriteFile(env.rosterPath, []byte(rosterTOML), 0o600); err != nil {
		env.t.Fatal(err)
	}
}

// The spy reports the same adapter version for both dialects, so this passes
// because the dialect is part of the fingerprint; it does not cover the
// adapter-version change (see the openai.ForDialect tests for that).
func TestStartupProbeRecordUnderOtherDialectLeavesParticipantUnprobed(t *testing.T) {
	chat := probeRoster("flat")
	responses := strings.Replace(chat, `dialect = "chat_completions_v1"`, `dialect = "responses_v1"`, 1)
	if responses == chat {
		t.Fatal("roster has no chat_completions_v1 dialect to change")
	}
	env := newProbeEnv(t, chat, goodCapability(), "")
	env.start(nil)

	env.rewriteRoster(responses)
	env.start(nil)

	for id, spy := range env.spies {
		if n := len(spy.probed()); n != 2 {
			t.Fatalf("%s probed %d times after its endpoint changed dialect, want 2", id, n)
		}
	}
}

func TestStartupProbeRecordAtOtherEffortIsNotUsed(t *testing.T) {
	base := strings.Replace(probeRoster("flat"), `dialect = "chat_completions_v1"`, `dialect = "responses_v1"`, 1)
	withEffort := func(effort string) string {
		return strings.Replace(base, `pool = "pa"`, `pool = "pa"`+"\n"+fmt.Sprintf("reasoning_effort = %q", effort), 1)
	}
	env := newProbeEnv(t, withEffort("low"), goodCapability(), "")
	env.start(nil)

	env.rewriteRoster(withEffort("medium"))
	env.start(nil)

	if n := len(env.spies["author"].probed()); n != 2 {
		t.Fatalf("author probed %d times after its effort changed, want 2", n)
	}
	if n := len(env.spies["reviewer"].probed()); n != 1 {
		t.Fatalf("reviewer probed %d times though its effort did not change, want 1", n)
	}
}

// TestStartupProbeSendsResolvedEffortThroughTheDialectsAdapter starts the
// engine over responses_v1 endpoints whose adapters are the ones openai.ForDialect
// returns, against an httptest /responses server. A participant is probed at
// its roster effort, and a referee on an endpoint with no participant (the
// engine's own NewAdapter call for it) at its referee effort.
func TestStartupProbeSendsResolvedEffortThroughTheDialectsAdapter(t *testing.T) {
	var mu sync.Mutex
	efforts := map[string]string{} // model -> effort sent on its probe requests
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			_, _ = w.Write([]byte(`{"data":[]}`))
		case strings.HasSuffix(r.URL.Path, "/responses"):
			var req struct {
				Model     string `json:"model"`
				Reasoning struct {
					Effort string `json:"effort"`
				} `json:"reasoning"`
				Input []struct {
					Content string `json:"content"`
				} `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			efforts[req.Model] = req.Reasoning.Effort
			mu.Unlock()
			tokens := 5
			if n := len(req.Input); n > 0 && len(req.Input[n-1].Content) > 100 {
				tokens += len(req.Input[n-1].Content) / 4
			}
			body, _ := json.Marshal(map[string]any{
				"model":  req.Model,
				"status": "completed",
				"output": []any{map[string]any{"type": "message", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "PING"}}}},
				"usage":  map[string]any{"input_tokens": tokens, "output_tokens": 3},
			})
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	roster := strings.Replace(probeRoster("flat"), `dialect = "chat_completions_v1"`, `dialect = "responses_v1"`, 1)
	roster = strings.Replace(roster, `pool = "pa"`, `pool = "pa"`+"\nreasoning_effort = \"low\"", 1)
	roster = strings.Replace(roster, `pool = "pb"`, `pool = "pb"`+"\nreasoning_effort = \"medium\"", 1)
	roster = strings.Replace(roster, `tokens_per_byte_max = 1.0`, `tokens_per_byte_max = 1.0
referee_model = "m-referee"
referee_reasoning_effort = "minimal"`, 1)
	roster = strings.Replace(roster, "[presets.review]", `[[endpoints]]
name = "ep-referee"
base_url = "http://localhost:11435/v1"
declared_location = "local"
declared_execution = "local"
declared_billing = "flat"
network_dependency = "none"
dialect = "responses_v1"
models = ["m-referee-only"]
tokens_per_byte_max = 1.0
referee_model = "m-referee-only"
referee_reasoning_effort = "low"

[presets.review]`, 1)

	restore := engine.SetRefereeIdentities(func(*config.Roster) []engine.RefereeIdentity {
		return []engine.RefereeIdentity{{Endpoint: "ep-referee", Model: "m-referee-only"}}
	})
	defer restore()

	env := newProbeEnv(t, roster, goodCapability(), "")
	env.start(func(o *engine.Options) {
		o.NewAdapter = func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			ep.BaseURL = srv.URL
			return openai.ForDialect(ep, config.NewEnvFileResolver(t.TempDir()))
		}
	})

	mu.Lock()
	defer mu.Unlock()
	for model, want := range map[string]string{"m-author": "low", "m-reviewer": "medium", "m-referee-only": "low"} {
		if got, ok := efforts[model]; !ok || got != want {
			t.Errorf("probe of %s sent effort %q (probed=%v), want %q", model, got, ok, want)
		}
	}
}

func TestStartupProbeTruncatedBodyKeepsHold(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("truncated"))
		if h, ok := w.(http.Hijacker); ok {
			if c, _, err := h.Hijack(); err == nil {
				_ = c.Close()
			}
		}
	}))
	t.Cleanup(srv.Close)
	env := newProbeEnv(t, probeRoster("flat"), goodCapability(), "")
	env.start(func(o *engine.Options) {
		o.NewAdapter = func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			if p.ID == "author" {
				ep.BaseURL = srv.URL
				return openai.New(ep, nil), probeAdapterVersion, nil
			}
			return env.spies[p.ID], probeAdapterVersion, nil
		}
	})
	if got := env.count(`SELECT COUNT(*) FROM attempts WHERE status = 'interrupted'`); got != 1 {
		t.Errorf("interrupted attempts = %d, want 1", got)
	}
	if got := env.count(`SELECT COUNT(*) FROM capacity_holds`); got != 1 {
		t.Errorf("capacity_holds = %d, want 1", got)
	}
}
