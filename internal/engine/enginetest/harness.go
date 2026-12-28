package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/evidence"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

const (
	// DefaultContextBound is the context bound the seeded exports record
	// unless WithContextBound says otherwise.
	DefaultContextBound = 128000
	// DefaultCalibration is the calibrated bytes per token the seeded probe
	// records unless WithCalibration says otherwise. With the default
	// calibration safety of 0.75 the engine estimates at 3.0.
	DefaultCalibration = 4.0

	// DefaultReportedModel is the model name the seeded exports record and
	// the fake adapters report unless a step says otherwise.
	DefaultReportedModel = "enginetest-model"
	// AdapterVersion is the adapter version the harness reports and seeds
	// fingerprints with.
	AdapterVersion = "enginetest/1"
	// EngineVersion is the engine version the harness starts with.
	EngineVersion = "enginetest"

	// catchUpTimeout bounds how long Events waits for the subscription to
	// reach the journal's last event before returning what it has.
	catchUpTimeout = 10 * time.Second
	// WaitTimeout bounds how long a test waits for the engine to reach a
	// state. Waits poll and end as soon as the state is seen, so the bound
	// costs a passing test nothing; it is long because a loaded machine (the
	// whole suite running at once beside other builds) can make an ordinary
	// turn take many times its idle wall-clock time.
	WaitTimeout = 60 * time.Second
)

// RosterTOML is a valid roster with an author, a reviewer, a review default
// preset, a solo preset and a quick profile, and non-provisional deadlines. Its
// round limit is zero, the behaviour before the revision loop: a block or a
// revision request ends the turn. A test of the loop sets a limit of its own.
const RosterTOML = `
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
endpoint = "local"
eligible_roles = ["author"]
pool = "default"

[[participants]]
id = "reviewer"
model = "llama3"
route = "api"
endpoint = "local"
eligible_roles = ["reviewer"]
pool = "default"
accept_unknown_truncation = true

[[endpoints]]
name = "local"
base_url = "http://localhost:11434/v1"
declared_location = "local"
declared_execution = "local"
declared_billing = "none"
network_dependency = "none"
dialect = "chat_completions_v1"
models = ["llama2", "llama3"]
tokens_per_byte_max = 1.0

[presets.review]
mode = "review"
author = "author"
required_reviewers = ["reviewer"]

[presets.solo]
mode = "solo"
author = "author"
required_reviewers = []

[quick.fast]
preset = "solo"
drafts = false
[quick.fast.budgets]
author_max_output_tokens = 2048

[policy]
local_only = true
allowed_destinations = []
`

type options struct {
	rosterDir                         string
	rand                              io.Reader
	skip                              map[string]bool
	outputBound                       map[string]int
	eligible                          map[string]transport.Tri
	toolCalls                         map[string]transport.Tri
	modelToolCalls                    map[[2]string]transport.Tri
	contextBound                      map[string]int
	calibration                       map[string]float64
	noStart                           bool
	unconfirmed                       bool
	blockingCancel                    bool
	clockStart                        time.Time
	changeLines                       func(transport.CompleteResult) []string
	beforeEffect                      func(turnID, attemptID, name string)
	afterWalk                         func(i int, name string)
	beforeApply                       func(turnID string)
	providers                         []tools.SearchProvider
	searchNet                         *tools.SearchNetwork
	secrets                           config.SecretResolver
	exec                              engine.ExecOptions
	mcp                               engine.MCPOptions
	prev                              *Harness
	modelsChecks                      []fake.ModelsCheckStep
	turnScripts                       map[string]map[string][]fake.Step
	failLoadHolds, failRecoverApplies func() error
	adapters                          func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error)
}

// Option adjusts how New seeds and starts the harness.
type Option func(*options)

// SkipProbe leaves the participant without a probe record.
func SkipProbe(id string) Option {
	return func(o *options) { o.skip[id] = true }
}

// WithOutputBound seeds the participant's export with an output bound.
func WithOutputBound(id string, tokens int) Option {
	return func(o *options) { o.outputBound[id] = tokens }
}

// WithContextBound seeds the participant's export with a context bound. Zero
// seeds none.
func WithContextBound(id string, tokens int) Option {
	return func(o *options) { o.contextBound[id] = tokens }
}

// WithCalibration seeds the participant's calibration with bytes per token.
// Zero seeds a calibration the server could not provide.
func WithCalibration(id string, bytesPerToken float64) Option {
	return func(o *options) { o.calibration[id] = bytesPerToken }
}

// WithEligibleRequiredReviewer seeds the participant's export with the given
// required-reviewer eligibility.
func WithEligibleRequiredReviewer(id string, v transport.Tri) Option {
	return func(o *options) { o.eligible[id] = v }
}

// WithToolCalls seeds the participant's export with the given tool capability.
func WithToolCalls(id string, v transport.Tri) Option {
	return func(o *options) { o.toolCalls[id] = v }
}

// WithModelToolCalls seeds a probe record for a model that is not a roster
// participant (such as an endpoint's referee model) with the given tool
// capability.
func WithModelToolCalls(endpoint, model string, v transport.Tri) Option {
	return func(o *options) { o.modelToolCalls[[2]string{endpoint, model}] = v }
}

// WithAdapters gives the engine the adapters newAdapter returns, with their
// version strings, in place of the scripted fakes, and seeds each probe record
// with the version newAdapter returns for its endpoint. The engine asks newAdapter for
// every participant and for every referee that executes on an endpoint with
// none. The Adapters entries are still created and are never used.
func WithAdapters(newAdapter func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error)) Option {
	return func(o *options) { o.adapters = newAdapter }
}

// ClockStart sets the fake clock's initial reading. A test that needs a
// scripted Hang to outlast the real wall clock starts it in the far future.
func ClockStart(t time.Time) Option {
	return func(o *options) { o.clockStart = t }
}

// CancelUnconfirmed makes every fake adapter answer Cancel with a server
// confirmation of unknown.
func CancelUnconfirmed() Option {
	return func(o *options) { o.unconfirmed = true }
}

// BlockingCancel makes every fake adapter block on Cancel until released.
func BlockingCancel() Option {
	return func(o *options) { o.blockingCancel = true }
}

// WithAuthorChangeLines gives every author result the change-set lines f
// returns, for tests of unchanged-revision detection.
func WithAuthorChangeLines(f func(transport.CompleteResult) []string) Option {
	return func(o *options) { o.changeLines = f }
}

// WithBeforeToolEffect calls f inside every author tool call's effect, before
// the tool runs, as a wait inside the effect would; the engine re-checks the
// step once f returns. A test of a cancel landing mid-step cancels in f.
func WithBeforeToolEffect(f func(turnID, attemptID, name string)) Option {
	return func(o *options) { o.beforeEffect = f }
}

// WithAfterWalkComponent calls f inside every tool step's confined path walk,
// after a component is opened and before the next openat, so a test can swap
// that next component in flight.
func WithAfterWalkComponent(f func(i int, name string)) Option {
	return func(o *options) { o.afterWalk = f }
}

// WithBeforeApply calls f once an apply is open, before it touches the
// workspace, with the engine unlocked; a test blocks in f to issue requests
// during an apply.
func WithBeforeApply(f func(turnID string)) Option {
	return func(o *options) { o.beforeApply = f }
}

// WithModelsChecks scripts the health checks (CheckModels) of every
// participant's fake adapter.
func WithModelsChecks(steps ...fake.ModelsCheckStep) Option {
	return func(o *options) { o.modelsChecks = steps }
}

// WithTurnScript scripts the participant's requests in the turn named name:
// the turn whose submitted input carries name. Each takes the next of steps,
// whatever requests of other turns come between, and the participant's
// script passed to New answers only its requests outside a named turn. A test
// that opens two turns at once names each and scripts each separately. Names
// are matched as substrings of the input, so no name may contain another
// ("mark-A" and "mark-AB" would both name the second turn, which fails it).
func WithTurnScript(participantID, name string, steps ...fake.Step) Option {
	return func(o *options) {
		if o.turnScripts == nil {
			o.turnScripts = map[string]map[string][]fake.Step{}
		}
		if o.turnScripts[participantID] == nil {
			o.turnScripts[participantID] = map[string][]fake.Step{}
		}
		o.turnScripts[participantID][name] = append(o.turnScripts[participantID][name], steps...)
	}
}

// WithSearchProvider injects a web_search provider, as the daemon would
// through Options.SearchProviders.
func WithSearchProvider(p tools.SearchProvider) Option {
	return func(o *options) { o.providers = append(o.providers, p) }
}

// WithSearchNetwork replaces the resolver, dialer and TLS configuration of
// the search provider connection.
func WithSearchNetwork(n *tools.SearchNetwork) Option {
	return func(o *options) { o.searchNet = n }
}

// WithSecrets replaces the resolver of the search provider credential.
func WithSecrets(r config.SecretResolver) Option {
	return func(o *options) { o.secrets = r }
}

// WithExec sets the engine's command execution seam, as the daemon would
// through Options.Exec.
func WithExec(x engine.ExecOptions) Option {
	return func(o *options) { o.exec = x }
}

// WithExecFakes sets the engine's command execution seam with a confined fake
// and an unconfined fake: the first is the backend under sandbox = "required",
// the second the one the engine uses under sandbox = "none". Read what each
// recorded together with sandbox.StartsConfined(confined, unconfined).
func WithExecFakes(x engine.ExecOptions, confined, unconfined *sandbox.Fake) Option {
	x.Backend, x.Unconfined = confined, unconfined
	return WithExec(x)
}

// WithMCP sets the engine's seam to MCP servers.
func WithMCP(m engine.MCPOptions) Option {
	return func(o *options) { o.mcp = m }
}

// WithRosterDir puts the roster file in dir, so that the roster path, which the
// manifest records, is the same in two harnesses.
func WithRosterDir(dir string) Option {
	return func(o *options) { o.rosterDir = dir }
}

// WithRand sets the reader the engine draws its delimiters from, in place of
// crypto/rand.
func WithRand(r io.Reader) Option {
	return func(o *options) { o.rand = r }
}

// OnJournalOf builds the engine on prev's journal and hub, as an engine
// started after prev's: nothing is seeded, since prev seeded it, and the
// journal is left for prev to close. Crash prev first.
func OnJournalOf(prev *Harness) Option {
	return func(o *options) { o.prev = prev }
}

// WithStartFailures makes a start fail after hold loading, after apply
// recovery, or both, when the matching function returns an error.
func WithStartFailures(loadHolds, recoverApplies func() error) Option {
	return func(o *options) { o.failLoadHolds, o.failRecoverApplies = loadHolds, recoverApplies }
}

// NoStart builds the engine without starting it.
func NoStart() Option {
	return func(o *options) { o.noStart = true }
}

// Harness is a running engine with its journal, adapters, clock and event
// stream.
type Harness struct {
	T          *testing.T
	Engine     *engine.Engine
	Store      *journal.Store
	DB         *journal.DB
	Hub        *hub.Hub
	Clock      *FakeClock
	RosterPath string
	// Adapters are the scripted fakes, by participant id.
	Adapters map[string]*fake.Adapter

	gated map[string]*gatedAdapter
	names *turnNames
	dead  atomic.Bool

	mu     sync.Mutex
	events []Event
	cancel context.CancelFunc
	done   chan struct{}
}

// Reply is a complete, transport-ok scripted answer.
func Reply(text string) fake.Step {
	return fake.Step{
		Kind:            fake.StepKindReply,
		Text:            text,
		Status:          transport.StatusComplete,
		TransportStatus: transport.TransportStatusOK,
	}
}

// ReplyFunc is a complete, transport-ok scripted answer built from the
// request it answers, for replies that carry the attempt id or candidate hash.
func ReplyFunc(build func(req transport.CompleteRequest) string) fake.Step {
	step := Reply("")
	step.Build = build
	return step
}

// templateJournal holds the bytes of a journal with every migration applied.
// Applying the migrations costs about two seconds per journal under -race,
// which dominated the run time of the engine tests, so New starts each test
// from a copy of this file instead; journal.Open then has nothing to apply.
var templateJournal struct {
	once  sync.Once
	bytes []byte
	err   error
}

// unsynced records whether UnsyncedJournals was called.
var unsynced atomic.Bool

// UnsyncedJournals makes OpenJournal open every later journal without a
// per-commit sync (journal.OpenUnsynced). A test's journal is thrown away,
// and the fsync of every commit makes tests that advance the fake clock by
// minutes (one committed tick a second) take tens of seconds on a busy disk.
// It is opt-in, from a test binary's TestMain, because the saving changes
// timing: the acceptance suite's socket tests, for one, pace a flood of
// events by the journal's writes and stay synced.
func UnsyncedJournals() {
	unsynced.Store(true)
}

// OpenJournal writes a migrated, empty journal to path, building the
// template on first use, and opens it (unsynced after UnsyncedJournals). It
// stands in for journal.Open on a new path in tests that do not exercise the
// migrations.
func OpenJournal(path string) (*journal.DB, error) {
	templateJournal.once.Do(func() {
		templateJournal.bytes, templateJournal.err = buildTemplateJournal()
	})
	if templateJournal.err != nil {
		return nil, fmt.Errorf("build template journal: %w", templateJournal.err)
	}
	if err := os.WriteFile(path, templateJournal.bytes, 0o600); err != nil {
		return nil, err
	}
	if unsynced.Load() {
		return journal.OpenUnsynced(path)
	}
	return journal.Open(path)
}

// buildTemplateJournal migrates a journal in a scratch directory and returns
// its file. Closing the journal checkpoints the write-ahead log into the
// file, so the file alone is complete.
func buildTemplateJournal() ([]byte, error) {
	dir, err := os.MkdirTemp("", "enginetest-journal-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "journal.db")
	db, err := journal.Open(path)
	if err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// New writes rosterTOML to a temporary file, opens a temporary journal
// (a copy of a migrated template),
// seeds a usable probe record for every participant (except those passed to
// SkipProbe), builds one fake adapter per participant from scripts, starts
// the engine on a fake clock and subscribes to the hub from seq 0. Everything
// is released when the test ends.
func New(t *testing.T, rosterTOML string, scripts map[string][]fake.Step, opts ...Option) *Harness {
	t.Helper()
	o := &options{
		skip:           map[string]bool{},
		outputBound:    map[string]int{},
		eligible:       map[string]transport.Tri{},
		toolCalls:      map[string]transport.Tri{},
		modelToolCalls: map[[2]string]transport.Tri{},
		contextBound:   map[string]int{},
		calibration:    map[string]float64{},
		clockStart:     time.Date(2026, time.November, 18, 12, 0, 0, 0, time.UTC),
	}
	for _, opt := range opts {
		opt(o)
	}

	dir := t.TempDir()
	rosterDir := dir
	if o.rosterDir != "" {
		rosterDir = o.rosterDir
	}
	rosterPath := filepath.Join(rosterDir, "roster.toml")
	if err := os.WriteFile(rosterPath, []byte(rosterTOML), 0o600); err != nil {
		t.Fatalf("write roster: %v", err)
	}
	roster, err := config.Load(rosterPath)
	if err != nil {
		t.Fatalf("load roster: %v", err)
	}

	var (
		db    *journal.DB
		store *journal.Store
		h     *hub.Hub
	)
	if o.prev != nil {
		db, store, h = o.prev.DB, o.prev.Store, o.prev.Hub
	} else {
		db, err = OpenJournal(filepath.Join(dir, "journal.db"))
		if err != nil {
			t.Fatalf("open journal: %v", err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Errorf("close journal: %v", err)
			}
		})
		store = journal.NewStore(db)
		h = hub.New(store, 0)

		seedProbeRecords(t, store, roster, o)
	}

	hn := &Harness{
		T:          t,
		Store:      store,
		DB:         db,
		Hub:        h,
		Clock:      NewFakeClock(o.clockStart),
		RosterPath: rosterPath,
		Adapters:   map[string]*fake.Adapter{},
		gated:      map[string]*gatedAdapter{},
		names:      newTurnNames(t, store),
		done:       make(chan struct{}),
	}
	for _, byName := range o.turnScripts {
		for name := range byName {
			hn.names.add(name)
		}
	}
	for _, p := range roster.Participants {
		fa := fake.New(scripts[p.ID], fake.Options{DefaultReportedModel: DefaultReportedModel, CancelUnconfirmed: o.unconfirmed, BlockingCancel: o.blockingCancel, ModelsChecks: o.modelsChecks, TurnScripts: o.turnScripts[p.ID], TurnKey: hn.names.key})
		hn.Adapters[p.ID] = fa
		hn.gated[p.ID] = &gatedAdapter{inner: fa, dead: &hn.dead, names: hn.names}
	}

	eng, err := engine.New(engine.Options{
		Store:         store,
		Hub:           h,
		RosterPath:    rosterPath,
		EngineVersion: EngineVersion,
		Clock:         crashClock{inner: hn.Clock, dead: &hn.dead},
		// The harness seeds the records it wants; start-time probing would
		// replace the states SkipProbe sets up.
		NoStartupProbes:    true,
		AuthorChangeLines:  o.changeLines,
		BeforeToolEffect:   o.beforeEffect,
		AfterWalkComponent: o.afterWalk,
		FailLoadHolds:      o.failLoadHolds,
		FailRecoverApplies: o.failRecoverApplies,
		BeforeApply:        o.beforeApply,
		SearchProviders:    o.providers,
		SearchNetwork:      o.searchNet,
		Secrets:            o.secrets,
		Exec:               o.exec,
		MCP:                o.mcp,
		Rand:               o.rand,
		NewAdapter: func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error) {
			if o.adapters != nil {
				return o.adapters(p, ep)
			}
			a, ok := hn.gated[p.ID]
			if !ok {
				return nil, "", errors.New("enginetest: no adapter for participant " + p.ID)
			}
			return a, AdapterVersion, nil
		},
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	hn.Engine = eng

	if !o.noStart {
		if err := eng.Start(); err != nil {
			t.Fatalf("engine.Start: %v", err)
		}
	}
	hn.subscribe()
	t.Cleanup(func() {
		if err := eng.Stop(context.Background()); err != nil {
			t.Errorf("engine.Stop: %v", err)
		}
	})
	return hn
}

func seedProbeRecords(t *testing.T, store *journal.Store, roster *config.Roster, o *options) {
	t.Helper()
	seeded := map[[2]string]bool{}
	type target struct{ id, endpoint, model string }
	var targets []target
	for _, p := range roster.Participants {
		if o.skip[p.ID] {
			continue
		}
		targets = append(targets, target{p.ID, p.Endpoint, p.Model})
	}
	for key := range o.modelToolCalls {
		targets = append(targets, target{"", key[0], key[1]})
	}
	for _, p := range targets {
		key := [2]string{p.endpoint, p.model}
		if seeded[key] {
			continue
		}
		seeded[key] = true

		var profile config.EndpointProfile
		for _, ep := range roster.Endpoints {
			if ep.Name == p.endpoint {
				profile = ep
			}
		}
		version := AdapterVersion
		if o.adapters != nil {
			_, v, err := o.adapters(config.Participant{ID: p.id, Endpoint: p.endpoint, Model: p.model, Route: "api"}, profile)
			if err != nil {
				t.Fatalf("adapter version for %s: %v", p.endpoint, err)
			}
			version = v
		}
		export := evidence.Export{
			Redacted:                 true,
			RedactionRule:            "redaction/v1",
			EndpointName:             profile.Name,
			DeclaredLocation:         profile.DeclaredLocation,
			DeclaredExecution:        profile.DeclaredExecution,
			DeclaredBilling:          profile.DeclaredBilling,
			NetworkDependency:        profile.NetworkDependency,
			Model:                    p.model,
			AuthMode:                 "none",
			Identity:                 transport.NewUnknownIdentity(),
			ReportedModel:            DefaultReportedModel,
			Streaming:                transport.TriUnknown,
			CancelObservable:         transport.TriUnknown,
			UsageAvailable:           transport.TriUnknown,
			ModelsEndpoint:           transport.TriUnknown,
			ModelListed:              transport.TriUnknown,
			SystemRoleHonored:        transport.TriUnknown,
			EligibleRequiredReviewer: transport.TriUnknown,
			ToolCalls:                transport.TriYes,
			AdapterVersion:           version,
			ObservedAt:               o.clockStart,
		}
		bound := DefaultContextBound
		if v, ok := o.contextBound[p.id]; ok {
			bound = v
		}
		if bound > 0 {
			export.ContextBound = &bound
		}
		if v, ok := o.outputBound[p.id]; ok {
			export.OutputBound = &v
		}
		if v, ok := o.eligible[p.id]; ok {
			export.EligibleRequiredReviewer = v
		}
		if v, ok := o.toolCalls[p.id]; ok {
			export.ToolCalls = v
		}
		if v, ok := o.modelToolCalls[key]; ok {
			export.ToolCalls = v
		}
		bytesPerToken := DefaultCalibration
		if v, ok := o.calibration[p.id]; ok {
			bytesPerToken = v
		}
		calibration := transport.Calibration{}
		if bytesPerToken > 0 {
			calibration = transport.Calibration{Available: true, BytesPerToken: bytesPerToken}
		}
		pm, err := evidence.NewProbeManifest(export, profile, p.model, version, calibration)
		if err != nil {
			t.Fatalf("probe manifest for %s: %v", p.id, err)
		}
		data, err := json.Marshal(pm)
		if err != nil {
			t.Fatalf("marshal probe manifest: %v", err)
		}
		if _, _, err := store.CreateProbeRun(data); err != nil {
			t.Fatalf("seed probe record for %s: %v", p.id, err)
		}
	}
}

func (h *Harness) subscribe() {
	sub, _, err := h.Hub.Subscribe(0)
	if err != nil {
		h.T.Fatalf("subscribe: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() {
		defer close(h.done)
		for {
			ev, err := sub.Next(ctx)
			if err != nil {
				return
			}
			h.mu.Lock()
			h.events = append(h.events, decode(ev))
			h.mu.Unlock()
		}
	}()
	h.T.Cleanup(func() {
		h.cancel()
		<-h.done
		sub.Close()
	})
}

// Events returns every event committed so far, decoded, in journal order. It
// waits for the subscription to catch up with the journal first.
func (h *Harness) Events() []Event {
	h.T.Helper()
	target, err := h.Store.MaxSeq()
	if err != nil {
		h.T.Fatalf("MaxSeq: %v", err)
	}
	deadline := time.Now().Add(catchUpTimeout)
	for {
		h.mu.Lock()
		caughtUp := len(h.events) > 0 && h.events[len(h.events)-1].Seq >= target
		h.mu.Unlock()
		if caughtUp || target == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Event(nil), h.events...)
}

// EventsOfTurn returns the events of the turn committed so far, decoded, in
// journal order: those the journal records under its id.
func (h *Harness) EventsOfTurn(turnID string) []Event {
	h.T.Helper()
	return eventsOfTurn(h.Events(), turnID)
}

func eventsOfTurn(events []Event, turnID string) []Event {
	var out []Event
	for _, ev := range events {
		if ev.TurnID == turnID {
			out = append(out, ev)
		}
	}
	return out
}

// TurnID returns the id of the turn named name: the one turn whose submitted
// input carries it. It waits for the turn to be created, and fails the test
// if none is, or if more than one turn carries the name. A turn is found by
// the first event the journal records under its id, which commits with the
// turn: turn_submitted, or the turn_state of a turn that opens selecting.
func (h *Harness) TurnID(name string) string {
	h.T.Helper()
	deadline := time.Now().Add(WaitTimeout)
	for {
		var ids []string
		seen := map[string]bool{}
		for _, ev := range h.Events() {
			if ev.TurnID == "" || seen[ev.TurnID] {
				continue
			}
			seen[ev.TurnID] = true
			if in, ok := h.names.input(ev.TurnID); ok && strings.Contains(in, name) {
				ids = append(ids, ev.TurnID)
			}
		}
		switch {
		case len(ids) == 1:
			return ids[0]
		case len(ids) > 1:
			h.T.Fatalf("turns %v all carry the name %q", ids, name)
		case time.Now().After(deadline):
			h.T.Fatalf("no turn carrying the name %q was submitted", name)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// WaitNamedTurnState blocks until the turn named name has a turn_state event
// with the state, and fails the test if none arrives.
func (h *Harness) WaitNamedTurnState(name, state string) {
	h.T.Helper()
	h.WaitTurnState(h.TurnID(name), state)
}

// TurnStates returns the turn_state states seen so far for the turn.
func (h *Harness) TurnStates(turnID string) []string {
	var states []string
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvTurnState); ok && p.TurnID == turnID {
			states = append(states, p.State)
		}
	}
	return states
}

// WaitTurnState blocks until a turn_state event with the state has been seen
// for the turn, and fails the test if none arrives.
func (h *Harness) WaitTurnState(turnID, state string) {
	h.T.Helper()
	deadline := time.Now().Add(WaitTimeout)
	for time.Now().Before(deadline) {
		for _, s := range h.TurnStates(turnID) {
			if s == state {
				return
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.T.Fatalf("turn %s never reached state %q; saw %v", turnID, state, h.TurnStates(turnID))
}

// Hold makes the participant's next Complete call block until the returned
// function is called, so a turn can be observed while open.
func (h *Harness) Hold(participantID string) (release func()) {
	g, ok := h.gated[participantID]
	if !ok {
		h.T.Fatalf("no adapter for participant %q", participantID)
	}
	release = g.hold()
	h.T.Cleanup(release)
	return release
}

// HoldPending reports whether the gate the participant's last Hold installed
// is still waiting for a Complete call to take it. A test that holds the same
// participant twice waits for the first gate to be taken before the second
// Hold, which would otherwise replace it.
func (h *Harness) HoldPending(participantID string) bool {
	g, ok := h.gated[participantID]
	if !ok {
		h.T.Fatalf("no adapter for participant %q", participantID)
	}
	return g.pending()
}

// HoldTurn makes the participant's next Complete call in the turn named name
// (the turn whose submitted input carries it) block until the returned
// function is called. It holds no request of another turn, and a request it
// holds is not held by Hold as well: Hold's gate waits for the next request
// that no pending turn hold takes. Call it before submitting the turn, so the
// gate is in place before the engine sends the turn's first request.
func (h *Harness) HoldTurn(participantID, name string) (release func()) {
	g, ok := h.gated[participantID]
	if !ok {
		h.T.Fatalf("no adapter for participant %q", participantID)
	}
	h.names.add(name)
	release = g.holdTurn(name)
	h.T.Cleanup(release)
	return release
}

// HoldTurnPending reports whether the gate the participant's last HoldTurn
// for the name installed is still waiting for a request of that turn.
func (h *Harness) HoldTurnPending(participantID, name string) bool {
	g, ok := h.gated[participantID]
	if !ok {
		h.T.Fatalf("no adapter for participant %q", participantID)
	}
	return g.turnPending(name)
}

// ReleaseBlockingCancel releases blocking Cancel calls on all adapters.
// Only call this if BlockingCancel() was used.
func (h *Harness) ReleaseBlockingCancel() {
	for _, a := range h.Adapters {
		a.ReleaseBlockingCancel()
	}
}

// Crash makes the engine inert as a killed process is: its timers never fire
// and its adapters never answer again, so it writes nothing more to the
// journal. Nothing is stopped and nothing is journalled; the engine's own
// context still ends at cleanup. Use it before starting a second engine on the
// same journal.
func (h *Harness) Crash() {
	h.dead.Store(true)
}
