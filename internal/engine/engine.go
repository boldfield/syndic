package engine

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/hub"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/manifest"
	"github.com/boldfield/syndic/internal/reload"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/wire"
)

// Turn modes, as written in a preset.
const (
	modeSolo   = "solo"
	modeReview = "review"
)

// Turn states carried by turn_state events and the turns table.
const (
	StateSubmitted           = "submitted"
	StateAuthorDispatched    = "author_dispatched"
	StateCandidateFrozen     = "candidate_frozen"
	StateReviewersDispatched = "reviewers_dispatched"
	StateRevisionDispatched  = "revision_dispatched"
	StateApproved            = "approved"
	StateSoloComplete        = "solo_complete"
	StateIncomplete          = "incomplete"
	StateCancelled           = "cancelled"
	StateOverridden          = "overridden"
)

// Participant states.
const (
	ParticipantIdle     = "idle"
	ParticipantQueued   = "queued"
	ParticipantRunning  = "running"
	ParticipantUnprobed = "unprobed"
	// ParticipantCancelling lasts from the terminal Tx until Adapter.Cancel
	// returns; ParticipantUnknown while an attempt of the participant is held.
	ParticipantCancelling = "cancelling"
	ParticipantUnknown    = "unknown"
)

// Attempt phases and message senders.
const (
	phaseAuthor   = "author"
	phaseReview   = "review"
	phaseDelivery = "terminal_delivery"
	senderUser    = "user"
	senderEngine  = "engine"
)

// Terminal reasons.
const (
	reasonSoloOK       = "solo_ok"
	reasonAuthorFailed = "author_failed:"
	reasonAllApproved  = "all_approved"
	reasonCancelled    = "cancelled"

	reasonRoundsExhausted   = "rounds_exhausted"
	reasonRevisionUnchanged = "revision_unchanged"

	reasonDeadlineTurn    = "deadline:turn"
	reasonDeadlineAttempt = "deadline:attempt:"

	// Tool step reasons. A tool step from a role that was offered no tool
	// definitions in the request it answers ends the turn: for the author,
	// tool_limit when the definitions were withheld because its call bound
	// was reached (v5 delta section 6, "Author tool loop"), tool_step:not_offered
	// otherwise, and for a reviewer, which no dispatch yet offers tools.
	reasonToolStepNotOffered = "tool_step:not_offered"
	reasonToolLimit          = "tool_limit"
)

const defaultPool = "default"

// ErrNotImplemented is returned by requests a later task implements.
var ErrNotImplemented = errors.New("not implemented")

// errClosed is returned by tx when the engine journal has been closed.
var errClosed = errors.New("engine: journal closed")

// RosterError is returned by Start when the roster fails to load or validate.
type RosterError struct{ Err error }

func (e *RosterError) Error() string { return "roster: " + e.Err.Error() }

func (e *RosterError) Unwrap() error { return e.Err }

// Clock abstracts time so tests can control it.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) (stop func() bool)
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}

// Options configure an Engine.
type Options struct {
	Store         *journal.Store
	Hub           *hub.Hub
	RosterPath    string
	EngineVersion string
	Clock         Clock     // nil means the real clock
	Rand          io.Reader // nil means crypto/rand.Reader
	NewAdapter    func(p config.Participant, ep config.EndpointProfile) (adapter transport.Adapter, adapterVersion string, err error)

	// ProbeMissing lets start-time probing probe participants on endpoints
	// declared metered or unknown (--probe-missing); none and flat endpoints
	// are probed without it.
	ProbeMissing bool
	// ProbeTimeout is the timeout of each probe request; zero means 60s.
	ProbeTimeout time.Duration
	// ProbeRawDir and ProbeExportDir, when set, receive the raw record and
	// the redacted export of every start-time probe, as for `syndic probe`;
	// a raw dir inside a git worktree, or a failed write, fails the probe.
	// The daemon always sets both; empty, used only by tests, writes none.
	ProbeRawDir    string
	ProbeExportDir string
	// JournalPath and SecretsDir are the daemon's resolved journal database
	// and file-secret directory. Status prints them in the `syndic probe`
	// retry command so the record lands where this daemon reads it.
	JournalPath string
	SecretsDir  string
	// NoStartupProbes turns start-time probing off, leaving every participant
	// without a usable record unprobed. It exists for tests of the states a
	// missing or stale record leaves; the daemon never sets it.
	NoStartupProbes bool
	// OnRunOpened, when set, is called once run_opened is committed and
	// before any probe runs, with the engine unlocked so Hello, Status and
	// Submit already answer. The daemon opens its control socket here. An
	// error aborts Start.
	OnRunOpened func() error
	// FailLoadHolds and FailRecoverApplies, when set, are called after hold
	// loading and after apply recovery of a start; an error fails the start.
	// They exist for tests of R9; the daemon never sets them.
	FailLoadHolds      func() error
	FailRecoverApplies func() error
	// AuthorChangeLines, when set, gives an author result its sorted
	// change-set lines in place of the engine's own (which, until tools,
	// are none). It exists for tests of unchanged-revision detection; the
	// daemon never sets it.
	AuthorChangeLines func(transport.CompleteResult) []string
	// BeforeToolEffect, when set, is called inside each author tool call's
	// effect, before the tool runs and after the step's pre-effect re-check,
	// and the step is re-checked again once it returns, as it is after any
	// wait inside an effect. It exists for tests of a cancel that lands while
	// a call is executing; the daemon never sets it.
	BeforeToolEffect func(turnID, attemptID, name string)
	// AfterWalkComponent, when set, runs inside the confined walk of every
	// author or reviewer tool step, after a path component is opened and before
	// the next openat. It exists for tests of a component swapped in flight;
	// the daemon never sets it.
	AfterWalkComponent func(i int, name string)
	// BeforeApply, when set, is called once an apply is open, with the engine
	// unlocked, before it classifies or writes anything. It exists for tests
	// of what a request made during an apply sees; the daemon never sets it.
	BeforeApply func(turnID string)

	// SearchProviders are the web_search provider implementations this build
	// supports; [tools.web.search].provider names one by tools.SearchProvider
	// .Name. This is the injection seam for the operator-selected search
	// integration (v5 delta section 6, pre-send check 6). No vendor has been
	// chosen: the daemon injects none, so web_search stays unoffered in
	// production whatever the roster configures, and the participants reply
	// says so. Tests inject fakes.
	SearchProviders []tools.SearchProvider
	// SearchNetwork, when set, replaces the resolver, dialer and TLS
	// configuration of the pinned provider connection. It exists for tests,
	// which record lookups and carry the connection to httptest; the daemon
	// never sets it, and nil selects the system resolver and dialer.
	SearchNetwork *tools.SearchNetwork
	// Secrets resolves the search provider credential; nil means the env and
	// file resolver over SecretsDir, as the adapters use.
	Secrets config.SecretResolver

	// Exec is the engine's seam to command execution: the sandbox backend,
	// the supervisor for sandbox = "none", the shell candidates and the
	// self-test's fixtures. The zero value leaves exec unoffered under
	// sandbox = "required" (v7 delta, section 3).
	Exec ExecOptions

	// MCP is the engine's seam to MCP servers: how a server is listed. The
	// daemon lists remote servers; a server with no listing stays unoffered
	// and the participants reply says so. Tests inject fakes.
	MCP MCPOptions

	// ReloadArgs are the arguments the daemon was started with, without
	// argv[0]: a reload's check child runs the executable with -check and
	// these (v12 delta, section 3, step 4). The daemon sets them; tests
	// stand the check in and leave them empty.
	ReloadArgs []string
	// ReloadCheckAfter, when set, makes the timer of the check child's
	// deadline in place of the real clock (reload.Config.After). It exists
	// for tests that reach the deadline without waiting for it; the daemon
	// never sets it.
	ReloadCheckAfter func(d time.Duration) (<-chan time.Time, func())

	// ReloadID is the identifier of the reload that started this process
	// image, from its environment; empty for an ordinary start. The start's
	// engine_started and hello carry it (v12 delta, section 3, step 8).
	ReloadID string
}

// Engine is the review engine.
type Engine struct {
	store        *journal.Store
	hub          *hub.Hub
	rosterPath   string
	version      string
	clock        Clock
	rand         io.Reader
	noDelivery   bool // the package-level deliveryOff when the engine was built
	probeMissing bool
	probeTimeout time.Duration
	probeRawDir  string
	onRunOpened  func() error
	// failLoadHolds and failRecoverApplies are test hooks: an error they
	// return fails the start in hold loading or in apply recovery.
	failLoadHolds      func() error
	failRecoverApplies func() error
	probeExportDir     string
	noStartupProbes    bool
	newAdapter         func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error)
	changeLines        func(transport.CompleteResult) []string // nil means authorChangeLines
	beforeEffect       func(turnID, attemptID, name string)    // nil means no wait inside an effect
	afterWalk          func(i int, name string)                // nil means no hook inside a confined walk
	beforeApply        func(turnID string)                     // nil means no wait before an apply
	searchProviders    map[string]tools.SearchProvider         // injected web_search providers by name; see Options.SearchProviders
	searchNet          *tools.SearchNetwork                    // nil means the system resolver and dialer
	secrets            config.SecretResolver
	exec               ExecOptions
	mcp                MCPOptions

	// execGate is the run's one execution gate (v7 delta, section 3,
	// "Containment unverified"), open until a command's containment is
	// unverified. Its zero value is open and it has its own lock.
	execGate sandbox.Gate

	// execBeforeRun, when set by a test, runs after a bash call is journaled
	// and before its command is run.
	execBeforeRun func()

	// execBeforeExpose, when set by a test, runs as a bash call's output is
	// about to join the turn's canary, before it is added.
	execBeforeExpose func()

	// payloadHook lets tests replace an event payload (for example with one
	// that cannot be marshalled) to make a transaction fail after its row
	// writes. It is set before any request and never changed afterwards.
	payloadHook func(kind string, payload any) any
	// beforeTerminalEmit, when set by a test, runs in the terminal transaction
	// after the turn's rows are written and before its state is emitted; an
	// error it returns fails the transaction.
	beforeTerminalEmit func(tx *journal.Tx, turnID, state string) error
	// screenerHook, when set, is given each turn's screener as it is made.
	screenerHook func(*tools.URLScreener)
	// accountHook lets tests alter the offers the author's tool account is
	// built from, so a test can force a tool with no reason.
	accountHook func(*authorToolOffers)
	// allowanceHook lets tests read whether the author of the latest loop
	// was limited by allowance, when the turn ends.
	allowanceHook func(limited bool)

	// retryTurnBeforeTxHook lets tests act between a retry submit's first
	// read of its source and the submit transaction.
	retryTurnBeforeTxHook func()
	// tipBeforeInsertHook lets tests act in a submit's transaction between
	// its admission tests and the second read of the tip; nil in production.
	tipBeforeInsertHook func(tx *journal.Tx)
	// beforeRunTurnHook lets tests act after a submit has opened its turn and
	// before the turn's first dispatch is scheduled. It runs without e.mu.
	beforeRunTurnHook func()
	// beforeSelectionHook lets tests act while a selected turn is still
	// selecting, before the engine chooses for the selector that is not yet
	// asked. It runs without e.mu.
	beforeSelectionHook func()
	// afterSelectionHook runs when that choice has finished.
	afterSelectionHook func()
	// beforeStartHook lets tests act after the queue has decided a dispatch
	// may be sent and taken its slot, and before the Tx that begins it.
	beforeStartHook func(participant string)
	// beforeSendHook lets tests act between a retry's slot being granted and
	// the checks that precede its send. e.mu is not held.
	beforeSendHook func(attemptID string)
	// beforeRefereeBeginHook lets tests act between a referee's gate and the
	// Tx that begins its request.
	beforeRefereeBeginHook func()
	// crashHook lets tests stop the engine between the terminal Tx and the
	// Adapter.Cancel calls: when it returns true no call is made and nothing
	// further is written. It is set before any request.
	crashHook func() bool

	// effectCrashHook lets tests stop an apply at a crash point of the effect
	// phase: when it returns true the apply returns errEffectCrash and
	// nothing further is written or sent. It is set before any request.
	effectCrashHook func(point string) bool

	// mu owns everything below.
	mu           sync.Mutex
	started      bool
	cancelers    int        // goroutines calling Adapter.Cancel; Stop waits for none
	cancelersOut *sync.Cond // signalled on e.mu when cancelers drops to zero
	// execRunning counts bash calls journaling and running their command, so
	// that Stop waits for a running command's termination and its outcome to
	// be journaled; cancelersOut is signalled when it drops to zero.
	execRunning       int
	rosterAbs         string
	journalPath       string
	secretsDir        string
	roster            *config.Roster
	adapters          map[string]transport.Adapter
	built             manifest.Built
	runID             string
	runState          string // "probing" or "started"
	manifestHash      string
	runFirstSeq       int64
	startedAt         time.Time
	turns             openTurns            // the registry of open turns, in submission order
	applying          string               // the turn whose change set an apply is writing, or empty
	dispatches        []*dispatch          // every queued and every running request, in arrival order
	byAttempt         map[string]*dispatch // the dispatches that have begun an attempt, by its id
	launching         *dispatch            // the dispatch whose start is running, or nil
	dispatchSeq       uint64               // the arrival number of the last dispatch added
	pools             map[string]*pool
	exceeded          map[string]bool   // participants whose estimate was exceeded this run
	holds             map[string]*hold  // unreleased capacity holds, by attempt id
	orphanedHolds     map[string]*hold  // holds whose group has no members in new roster
	calling           map[string]bool   // attempts whose Complete call has not returned
	cancelled         map[string]bool   // calling attempts the engine itself cancelled
	cancelling        map[string]int    // Adapter.Cancel calls pending, per participant
	pstate            map[string]string // cancelling or unknown last reported, per participant
	suspensionPending bool              // a row became suspended; flushSuspended has yet to end what it stopped
	trialPending      bool              // a row left or entered trial; the queues and waiting retries run their checks again
	trialSig          chan struct{}     // closed when trialPending is settled; woken retries wait on it
	throttlePending   bool              // a row was suspended as throttled; its move to trial has yet to be timed
	kicksHeld         bool              // set while a failed stop cleans up recovered turns: kick starts nothing (cleanUpStaleHeld)
	healthWake        chan struct{}     // wakes the health-check loop to look at the rows again
	stopThrottle      func() bool       // stops the timer of the next throttled row's move to trial
	deliveries        map[string]*openTurn
	probed            map[string]bool               // participants whose usable record was written by this start's probes
	probeFailed       map[string]probeFailureDetail // start-time probe failures, by participant id or referee label
	stop              *stopRun
	stopping          bool // the lifecycle state: running, then stopping; nothing moves it back
	stoppingCh        chan struct{}
	// stoppedCh is closed when a stop attempt has finished and stopReport
	// says how; a retry after a failed attempt replaces it (Stopped()).
	stoppedCh     chan struct{}
	stoppedClosed bool
	stopReport    StopReport
	// reloadID is the pending reload's identifier from admission until a
	// stop signal clears it; reloadCheck is the reload whose check runs.
	reloadID    string
	reloadCheck *reloadCheck
	gate        sync.Mutex
	closed      bool

	// reloadExe is the path of the executable the pending reload's check
	// ran, which the replacement executes; set and cleared with reloadID.
	reloadExe string

	// reloadArgs, reloadCheckAfter and reloadCheckFn are the check child's
	// arguments, the timer of its deadline and, in tests, the function that
	// stands in for running it. Set before any request and never changed
	// afterwards.
	reloadArgs       []string
	reloadCheckAfter func(d time.Duration) (<-chan time.Time, func())
	// startedByReload is Options.ReloadID: the reload this run follows.
	startedByReload string
	reloadCheckFn   func(ctx context.Context) reload.Outcome

	// refereeAdapters is the adapter of each referee attempt in flight, by
	// attempt id: a referee does not run on its caller's. A hold opened for
	// the attempt takes its adapter from here. Owned by mu.
	refereeAdapters map[string]transport.Adapter

	// execState is what Start decided for exec: backend, shell and the reason
	// it is unoffered, if it is. Nil before Start. Owned by mu.
	execState *execState

	// mcpOff is the MCP tools the latest listing did not offer. Owned by mu.
	mcpOff []wire.MCPOff
	// mcpListings is each server's identity and pin states as the start
	// listing read them. Owned by mu.
	mcpListings map[string]mcpServerListing
}

// New returns an Engine. It does not read the roster or touch the journal;
// Start does.
func New(o Options) (*Engine, error) {
	switch {
	case o.Store == nil:
		return nil, errors.New("engine: Store is required")
	case o.Hub == nil:
		return nil, errors.New("engine: Hub is required")
	case o.RosterPath == "":
		return nil, errors.New("engine: RosterPath is required")
	case o.NewAdapter == nil:
		return nil, errors.New("engine: NewAdapter is required")
	}
	e := &Engine{
		store:              o.Store,
		hub:                o.Hub,
		rosterPath:         o.RosterPath,
		version:            o.EngineVersion,
		clock:              o.Clock,
		rand:               o.Rand,
		noDelivery:         deliveryOff,
		probeMissing:       o.ProbeMissing,
		probeTimeout:       probeTimeoutOf(o.ProbeTimeout),
		probeRawDir:        o.ProbeRawDir,
		probeExportDir:     o.ProbeExportDir,
		journalPath:        o.JournalPath,
		secretsDir:         o.SecretsDir,
		noStartupProbes:    o.NoStartupProbes,
		onRunOpened:        o.OnRunOpened,
		failLoadHolds:      o.FailLoadHolds,
		failRecoverApplies: o.FailRecoverApplies,
		newAdapter:         o.NewAdapter,
		changeLines:        o.AuthorChangeLines,
		beforeEffect:       o.BeforeToolEffect,
		afterWalk:          o.AfterWalkComponent,
		beforeApply:        o.BeforeApply,
		searchProviders:    make(map[string]tools.SearchProvider, len(o.SearchProviders)),
		searchNet:          o.SearchNetwork,
		secrets:            o.Secrets,
		exec:               o.Exec,
		mcp:                o.MCP,
		pools:              make(map[string]*pool),
		holds:              make(map[string]*hold),
		refereeAdapters:    make(map[string]transport.Adapter),
		orphanedHolds:      make(map[string]*hold),
		calling:            make(map[string]bool),
		cancelled:          make(map[string]bool),
		cancelling:         make(map[string]int),
		pstate:             make(map[string]string),
		deliveries:         make(map[string]*openTurn),
		probed:             make(map[string]bool),
		stoppingCh:         make(chan struct{}),
		stoppedCh:          make(chan struct{}),
		healthWake:         make(chan struct{}, 1),
		reloadArgs:         o.ReloadArgs,
		reloadCheckAfter:   o.ReloadCheckAfter,
		startedByReload:    o.ReloadID,
	}
	e.cancelersOut = sync.NewCond(&e.mu)
	for _, p := range o.SearchProviders {
		if p == nil || p.Name() == "" {
			return nil, errors.New("engine: a search provider must have a name")
		}
		if e.searchProviders[p.Name()] != nil {
			return nil, fmt.Errorf("engine: two search providers named %q", p.Name())
		}
		e.searchProviders[p.Name()] = p
	}
	if e.secrets == nil {
		e.secrets = config.NewEnvFileResolver(o.SecretsDir)
	}
	if e.clock == nil {
		e.clock = realClock{}
	}
	if e.rand == nil {
		e.rand = rand.Reader
	}
	return e, nil
}

// tx runs fn in one hub transaction. Events emitted through emit commit with
// the row writes or not at all. If the engine is closed no transaction runs
// and errClosed is returned.
func (e *Engine) tx(fn func(tx *journal.Tx, emit hub.Emit) error) error {
	e.gate.Lock()
	if e.closed {
		e.gate.Unlock()
		return errClosed
	}
	e.gate.Unlock()
	return e.hub.Tx(func(tx *journal.Tx, emit hub.Emit) error {
		return fn(tx, func(turnID, kind string, payload any) error {
			if e.payloadHook != nil {
				payload = e.payloadHook(kind, payload)
			}
			return emit(turnID, kind, payload)
		})
	})
}

// Start reads and validates the roster, builds the manifest, writes the
// engine run and announces it with engine_started.
func (e *Engine) Start() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started || e.runState != "" {
		return errors.New("engine: already started")
	}

	// Recovery: mark pending attempts as unknown and end non-terminal turns
	recoveredAttempts := 0
	err := e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		// Get all pending attempts
		pendingAttempts, err := tx.RecoverPending()
		if err != nil {
			return fmt.Errorf("recover pending attempts: %w", err)
		}

		for _, attemptID := range pendingAttempts {
			// A probe request a crash left pending may have been sent: it
			// becomes unknown and holds its pool, so the restart never
			// sends it again blindly. It carries the group it probed.
			if pa, isProbe, err := tx.GetProbeAttempt(attemptID); err != nil {
				return fmt.Errorf("get probe attempt %s: %w", attemptID, err)
			} else if isProbe {
				// A hold row, released or not, stands: a released hold was
				// released on purpose and is never reopened.
				hasHold, err := tx.HasHold(attemptID)
				if err != nil {
					return fmt.Errorf("check hold for probe attempt %s: %w", attemptID, err)
				}
				if !hasHold {
					if err := tx.OpenHold(journal.Hold{
						AttemptID:    attemptID,
						Pool:         pa.Pool,
						EndpointName: pa.Endpoint,
						Model:        pa.Model,
						Group:        pa.Group,
						HeldSince:    e.clock.Now().UTC(),
					}); err != nil {
						return fmt.Errorf("open hold for probe attempt %s: %w", attemptID, err)
					}
				}
				if err := tx.MarkUnknown(attemptID); err != nil {
					return fmt.Errorf("mark probe attempt unknown: %w", err)
				}
				if err := emit("", wire.EventKindAttemptUnknown, wire.EvAttemptUnknown{AttemptID: attemptID}); err != nil {
					return fmt.Errorf("emit attempt_unknown: %w", err)
				}
				recoveredAttempts++
				continue
			}

			turnID, runID, err := tx.GetAttemptTurnAndRun(attemptID)
			if err != nil {
				return fmt.Errorf("get turn for attempt %s: %w", attemptID, err)
			}
			run, err := tx.GetRun(runID)
			if err != nil {
				return fmt.Errorf("get run %s: %w", runID, err)
			}

			hasHold, err := tx.HasHold(attemptID)
			if err != nil {
				return fmt.Errorf("check hold for attempt %s: %w", attemptID, err)
			}
			if !hasHold {
				// Get the attempt to extract participant ID
				attempt, err := tx.GetAttempt(attemptID)
				if err != nil {
					return fmt.Errorf("get attempt: %w", err)
				}

				// Extract participant info from manifest
				group, poolName, endpointName, model, err := e.extractParticipantInfoFromManifest(run.Manifest, attempt.Participant)
				if err != nil {
					return fmt.Errorf("extract participant info from manifest: %w", err)
				}

				// Open hold
				hold := journal.Hold{
					AttemptID:    attemptID,
					Pool:         poolName,
					EndpointName: endpointName,
					Model:        model,
					Group:        group,
					HeldSince:    e.clock.Now().UTC(),
				}
				if err := tx.OpenHold(hold); err != nil {
					return fmt.Errorf("open hold for attempt %s: %w", attemptID, err)
				}
			}

			// Mark attempt as unknown
			if err := tx.MarkUnknown(attemptID); err != nil {
				return fmt.Errorf("mark attempt unknown: %w", err)
			}

			// Emit attempt_unknown event
			if err := emit(turnID, wire.EventKindAttemptUnknown, wire.EvAttemptUnknown{
				AttemptID: attemptID,
			}); err != nil {
				return fmt.Errorf("emit attempt_unknown: %w", err)
			}

			recoveredAttempts++
		}

		// A waiting attempt has nothing at the server: it ends with its last
		// transport status, opens no hold and is not marked unknown. An
		// in-flight one was handled above, as v4 has it.
		waitingAttempts, err := tx.WaitingAttempts()
		if err != nil {
			return fmt.Errorf("get waiting attempts: %w", err)
		}
		for _, attemptID := range waitingAttempts {
			if err := tx.EndWaitingAttempt(attemptID); err != nil {
				return fmt.Errorf("end waiting attempt %s: %w", attemptID, err)
			}
		}

		// End non-terminal turns with engine_restart reason
		pendingTurns, err := tx.PendingTurnsWithoutTerminal()
		if err != nil {
			return fmt.Errorf("get pending turns: %w", err)
		}

		for _, turnID := range pendingTurns {
			if _, err := tx.BumpEpoch(turnID); err != nil {
				return fmt.Errorf("bump epoch for turn %s: %w", turnID, err)
			}

			if err := tx.EndTurn(turnID, StateIncomplete, "engine_restart"); err != nil {
				return fmt.Errorf("end turn %s: %w", turnID, err)
			}

			reason := "engine_restart"
			if err := emitTurnState(tx, emit, turnID, StateIncomplete, &reason); err != nil {
				return fmt.Errorf("emit turn_state: %w", err)
			}
		}

		// A command that was running is abandoned and never rerun.
		if err := recoverExecCallsIn(tx); err != nil {
			return err
		}
		// An effect found dispatching with no outcome is uncertain and its
		// set stopped; recovery sends nothing.
		if _, err := tx.RecoverDispatchingEffects(); err != nil {
			return fmt.Errorf("recover dispatching effects: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("engine: recovery: %w", err)
	}

	// Now read and validate the new roster
	path, err := filepath.Abs(e.rosterPath)
	if err != nil {
		return fmt.Errorf("engine: resolve roster path: %w", err)
	}
	file, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("engine: read roster file: %w", err)
	}
	accepted, err := AcceptRoster(e.AcceptInput(file))
	if err != nil {
		return err
	}
	roster, execSt, adapters, versions := accepted.Roster, accepted.Exec, accepted.Adapters, accepted.Versions
	e.addRefereeAdapters(roster, adapters, versions)
	e.addSelectorAdapter(roster, adapters, versions)

	// The servers are listed with e.mu released: a listing reaches a server.
	e.mu.Unlock()
	// An earlier run's instances are resolved first: one that cannot be
	// confirmed gone closes the gate before any listing starts a server.
	e.recoverMCPInstances(context.Background(), roster, execSt)
	mcpCtx, mcpCancel := e.mcpContext()
	mcpRecord, mcpOff, mcpListings := e.mcpStartRecord(mcpCtx, roster, path)
	mcpCancel()
	e.mu.Lock()
	e.mcpOff = mcpOff
	e.mcpListings = mcpListings

	startedAt := e.clock.Now().UTC()
	execSandbox := manifest.NewSandbox(roster, execSt.backend)
	build := func() (manifest.Built, error) {
		return manifest.Build(manifest.Input{
			Store:          e.store,
			Roster:         roster,
			RosterPath:     path,
			RosterFile:     file,
			EngineVersion:  e.version,
			StartedAt:      startedAt,
			AdapterVersion: func(p config.Participant) string { return versions[p.ID] },
			Sandbox:        execSandbox,
			MCP:            mcpRecord,
		})
	}
	built, err := build()
	if err != nil {
		return fmt.Errorf("engine: build manifest: %w", err)
	}

	unprobed := []string{}
	for _, p := range roster.Participants {
		if !built.Participants[p.ID].Usable {
			unprobed = append(unprobed, p.ID)
		}
	}

	// Phase 1, committed before any probe: close runs a crash left probing,
	// allocate this run and open it with run_opened. The run's identity and
	// run_first_seq are fixed here, whatever probing later does.
	var runID string
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		var err error
		if _, err = tx.AbandonProbingEngineRuns(); err != nil {
			return err
		}
		runID, err = tx.AllocateEngineRun()
		if err != nil {
			return err
		}
		return emit("", wire.EventKindRunOpened, wire.EvRunOpened{
			RunID:      runID,
			RosterHash: built.RosterHash,
		})
	})
	if err != nil {
		return fmt.Errorf("engine: open run: %w", err)
	}
	firstSeq, found, err := e.store.RunOpenedSeq(runID)
	if err != nil {
		return fmt.Errorf("engine: read journal: %w", err)
	}
	if !found {
		return errors.New("engine: run_opened event not found")
	}
	e.runID = runID
	e.runState = "probing"
	e.runFirstSeq = firstSeq
	// Reads during probing answer from the roster and the manifest as built
	// before any probe; the frozen state replaces them after probing.
	e.roster = roster
	e.rosterAbs = path
	e.built = built
	e.startedAt = startedAt

	// Start-time probes run between the two commits; a crash in this window
	// leaves a probing run that the next start abandons. e.mu is released
	// so a client attached during probing gets hello (state "probing") and
	// refusals from submit instead of waiting for the probes to end. Probing
	// never fails the start: a probe that fails leaves its participant
	// unprobed, and the engine stays available for reads and recovery.
	e.mu.Unlock()
	if e.onRunOpened != nil {
		if err := e.onRunOpened(); err != nil {
			e.mu.Lock()
			return fmt.Errorf("engine: run opened: %w", err)
		}
	}
	// Reads during probing report records as they stand: after each probe
	// that journaled a usable record the readable manifest is built again,
	// and each settled failure shows as its probe_failed detail. Nothing is
	// frozen until Phase 2.
	current := built
	progress := func(res probeResult, wrote bool) {
		if wrote {
			rebuilt, err := build()
			if err != nil {
				log.Printf("engine: build manifest during probes: %v", err)
			} else {
				current = rebuilt
			}
		}
		readable := withProbeFailures(current, res.failed)
		e.mu.Lock()
		e.built = readable
		for id := range res.probed {
			e.probed[id] = true
		}
		e.probeFailed = res.failed
		e.mu.Unlock()
	}
	// The self-test runs commands, so it runs with e.mu released too.
	e.runExecSelfTest(context.Background(), execSt)
	probed := e.runStartupProbes(context.Background(), roster, built, adapters, versions, progress)
	e.mu.Lock()
	if probed.wrote {
		// The records the probes wrote are in the journal; build the manifest
		// again so it freezes them.
		rebuilt, err := build()
		if err != nil {
			// Probing must not stop the engine: freeze the state from before.
			log.Printf("engine: build manifest after probes: %v", err)
		} else {
			built = rebuilt
		}
	}
	built = withProbeFailures(built, probed.failed)
	// Populate the probed map for status reporting under the lock
	for id := range probed.probed {
		e.probed[id] = true
	}
	e.probeFailed = probed.failed
	unprobed = unprobed[:0]
	for _, p := range roster.Participants {
		if !built.Participants[p.ID].Usable {
			unprobed = append(unprobed, p.ID)
		}
	}

	// Phase 2: write the manifest once and announce engine_started.
	var manifestHash string
	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		var err error
		manifestHash, err = tx.FinalizeEngineRunManifest(runID, built.JSON)
		if err != nil {
			return err
		}

		// Map holds across roster changes
		uncertainCapacity, orphanedHolds, err := e.mapHoldsToNewRoster(tx, roster)
		if err != nil {
			return fmt.Errorf("map holds: %w", err)
		}

		cooldowns, unmatchedCooldowns, err := startCooldowns(tx, roster, e.clock.Now().UTC())
		if err != nil {
			return fmt.Errorf("read cooldowns: %w", err)
		}

		// No attempt survives a restart, so no trial owner does; every
		// other part of a row does.
		suspendedRows, err := startHealthRows(tx)
		if err != nil {
			return fmt.Errorf("read health rows: %w", err)
		}

		return emit("", wire.EventKindEngineStarted, wire.EvEngineStarted{
			RunID:              runID,
			ManifestHash:       manifestHash,
			RosterHash:         built.RosterHash,
			RecoveredAttempts:  recoveredAttempts,
			UncertainCapacity:  uncertainCapacity,
			OrphanedHolds:      orphanedHolds,
			Unprobed:           unprobed,
			Cooldowns:          cooldowns,
			UnmatchedCooldowns: unmatchedCooldowns,
			SuspendedRows:      suspendedRows,
			ReloadID:           e.startedByReload,
		})
	})
	if err != nil {
		return fmt.Errorf("engine: write run: %w", err)
	}

	// Set roster before loading holds so armHold can use it
	e.roster = roster
	e.rosterAbs = path
	e.adapters = adapters
	e.built = built
	e.execState = execSt
	e.manifestHash = manifestHash
	e.startedAt = startedAt
	e.logToolLoadWarnings()
	// A throttled row whose cooldown passed while the engine was down is
	// ready for its trial.
	e.promoteThrottled()

	// Load all unreleased holds into memory and arm their timers
	err = e.loadHoldsIntoMemory()
	if err == nil && e.failLoadHolds != nil {
		err = e.failLoadHolds()
	}
	if err != nil {
		return fmt.Errorf("engine: load holds: %w", err)
	}

	// Directories an earlier run left are removed only once nothing of their
	// containment is running; otherwise exec is not offered for the run.
	e.recoverExecDirs(context.Background())

	// Classify applies a crash left unfinished; this writes no workspace file.
	err = e.recoverApplies()
	if err == nil && e.failRecoverApplies != nil {
		err = e.failRecoverApplies()
	}
	if err != nil {
		return fmt.Errorf("engine: recover applies: %w", err)
	}
	// Recovery journals through the store, outside the hub's transaction;
	// publish its events to clients that attached while the engine probed.
	if err := e.hub.Flush(); err != nil {
		return fmt.Errorf("engine: publish recovered applies: %w", err)
	}

	// Nothing after this can fail: the loop starts only for an engine that did.
	go e.runHealthChecks()
	// R9: started is reported only now, after every step whose failure ends
	// the start has succeeded.
	e.runState = "started"
	e.started = true
	return nil
}

func (e *Engine) Hello() wire.HelloReply {
	e.mu.Lock()
	defer e.mu.Unlock()
	var manifestHash *string
	if e.manifestHash != "" && e.runState == "started" {
		manifestHash = &e.manifestHash
	}
	return wire.HelloReply{
		EngineVersion:    e.version,
		Protocol:         wire.ProtocolVersion,
		RunID:            e.runID,
		RunFirstSeq:      e.runFirstSeq,
		RosterHash:       e.built.RosterHash,
		RosterFileSHA256: e.built.RosterFileSHA256,
		ReloadID:         e.startedByReload,
		ManifestHash:     manifestHash,
		State:            e.runState,
		Features:         []string{wire.FeatureTurns, wire.FeatureConversationNames, wire.FeatureConversationSelect, wire.FeatureWorkspaces, wire.FeatureConversationHidden, wire.FeatureRetry, wire.FeatureCacheUsage, wire.FeatureSubmissions, wire.FeatureForks, wire.FeaturePresets, wire.FeatureConversationSandbox, wire.FeatureCanaryPublic, wire.FeatureTip},
	}
}

// Override marks an incomplete turn that has a candidate as overridden and
// sends its terminal deliveries. Deliveries still running from the incomplete
// outcome finish on their own; their results no longer pass acceptance.
func (e *Engine) Override(turnID, reason string) error {
	if reason == "" {
		return refusal(wire.ErrorCodeReasonRequired)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.started {
		return errors.New("engine: not started")
	}
	if e.stopping {
		return refusal(wire.ErrorCodeStopping)
	}

	row, err := e.store.GetTurn(turnID)
	switch {
	case errors.Is(err, journal.ErrTurnNotFound):
		r := refusal(wire.ErrorCodeNotFound)
		r.TurnID = strPtr(turnID)
		return r
	case err != nil:
		return fmt.Errorf("engine: override: %w", err)
	case row.TerminalState != StateIncomplete || row.CandidateID == "":
		r := refusal(wire.ErrorCodeNotIncomplete)
		r.TurnID = strPtr(turnID)
		return r
	}

	err = e.tx(func(tx *journal.Tx, emit hub.Emit) error {
		blocks, err := tx.OpenBlocks(turnID)
		if err != nil {
			return err
		}
		if _, err := tx.BumpEpoch(turnID); err != nil {
			return err
		}
		if err := tx.OverrideTurn(turnID, reason); err != nil {
			return err
		}
		for _, b := range blocks {
			if err := emit(turnID, wire.EventKindBlockState, wire.EvBlockState{BlockID: b.ID, State: StateOverridden}); err != nil {
				return err
			}
		}
		return emitTurnState(tx, emit, turnID, StateOverridden, &reason)
	})
	if err != nil {
		return fmt.Errorf("engine: override: %w", err)
	}

	if t := e.deliveryTurn(row); t != nil {
		e.deliverTerminal(t, StateOverridden, reason)
	}
	return nil
}

// deliveryTurn rebuilds, from the journal, the turn state terminal delivery
// reads for a turn that already left the registry. It returns nil when the
// turn cannot be rebuilt, in which case nothing is sent. e.mu is held.
func (e *Engine) deliveryTurn(row *journal.TurnRow) *openTurn {
	// The turn's preset is resolved against its own run's manifest, which is
	// immutable, not against the roster this engine started with.
	eff, err := e.manifestEffective(row)
	if err != nil {
		log.Printf("engine: turn %s: no delivery, preset unresolved: %v", row.ID, err)
		return nil
	}
	cand, err := e.store.GetCandidate(row.CandidateID)
	if err != nil {
		log.Printf("engine: turn %s: no delivery, candidate unreadable: %v", row.ID, err)
		return nil
	}
	attempts, err := e.store.ListAttempts(row.ID)
	if err != nil {
		log.Printf("engine: turn %s: no delivery, attempts unreadable: %v", row.ID, err)
		return nil
	}
	t := &openTurn{
		id:            row.ID,
		mode:          row.Mode,
		author:        eff.Preset.Author,
		eff:           eff,
		candidateHash: cand.ContentHash,
		outputs:       make(map[string]string),
		stopAttempt:   make(map[string]func() bool),
		pending:       make(map[string]time.Time),
	}
	texts, err := e.store.AttemptTexts(row.ID)
	if err != nil {
		log.Printf("engine: turn %s: no delivery, reviewer texts unreadable: %v", row.ID, err)
		return nil
	}
	// Only the current candidate's reviews are delivered, as in the live path.
	// Storing a candidate bumps the epoch, so those are the reviews of the
	// highest epoch, whether or not a later author attempt failed or changed
	// nothing.
	reviewEpoch := -1
	for _, a := range attempts {
		if a.Phase == phaseReview && a.Epoch > reviewEpoch {
			reviewEpoch = a.Epoch
		}
	}
	// Every accepted reply carries text, gate-failed ones included, as in the live path.
	for _, a := range attempts {
		if text, ok := texts[a.ID]; ok && a.Phase == phaseReview && !a.Quarantined && a.Epoch == reviewEpoch {
			t.outputs[a.ID] = text
		}
	}
	return t
}

// mapHoldsToNewRoster maps unreleased holds from previous runs to the new roster.
// Returns uncertain capacity pool names and orphaned holds.
func (e *Engine) mapHoldsToNewRoster(tx *journal.Tx, newRoster *config.Roster) ([]string, []wire.Hold, error) {
	// Get all unreleased holds
	holds, err := tx.UnreleasedHolds()
	if err != nil {
		return nil, nil, fmt.Errorf("get unreleased holds: %w", err)
	}

	index := poolMembers(newRoster)
	uncertainCapacitySet := make(map[string]bool)
	var orphanedHolds []wire.Hold

	for _, h := range holds {
		pools := appliedPools(index, h.Group)
		for _, pool := range pools {
			uncertainCapacitySet[pool] = true
		}
		if len(pools) == 0 {
			// This hold is orphaned
			orphanedHolds = append(orphanedHolds, wire.Hold{
				Pool:      h.Pool,
				AttemptID: h.AttemptID,
				Group: func() []wire.GroupMember {
					var g []wire.GroupMember
					for _, m := range h.Group {
						g = append(g, wire.GroupMember{
							EndpointName: m.EndpointName,
							Model:        m.Model,
						})
					}
					return g
				}(),
			})
		}
	}

	var uncertainCapacity []string
	for pool := range uncertainCapacitySet {
		uncertainCapacity = append(uncertainCapacity, pool)
	}
	sort.Strings(uncertainCapacity)

	return uncertainCapacity, orphanedHolds, nil
}

// loadHoldsIntoMemory loads all unreleased holds from the journal into e.holds
// and e.orphanedHolds, and arms their timers. e.roster must already be set. e.mu is held.
func (e *Engine) loadHoldsIntoMemory() error {
	holds, err := e.store.UnreleasedHolds()
	if err != nil {
		return fmt.Errorf("get unreleased holds: %w", err)
	}

	index := poolMembers(e.roster)
	for _, journalHold := range holds {
		participant := ""
		if a, err := e.store.GetAttempt(journalHold.AttemptID); err == nil {
			participant = a.Participant
		}
		// Convert journal hold to wire hold with group members
		var group []wire.GroupMember
		for _, m := range journalHold.Group {
			group = append(group, wire.GroupMember{
				EndpointName: m.EndpointName,
				Model:        m.Model,
			})
		}

		pools := appliedPools(index, journalHold.Group)
		if len(pools) > 0 {
			h := &hold{
				attemptID:    journalHold.AttemptID,
				pool:         journalHold.Pool, // original pool for display
				appliedPools: pools,
				participant:  participant,
				since:        journalHold.HeldSince,
				group:        group,
			}
			e.holds[journalHold.AttemptID] = h
			e.armHold(h)
		} else {
			// This hold is orphaned - store it in orphanedHolds
			h := &hold{
				attemptID:    journalHold.AttemptID,
				pool:         journalHold.Pool,
				appliedPools: []string{},
				participant:  participant,
				since:        journalHold.HeldSince,
				group:        group,
			}
			e.orphanedHolds[journalHold.AttemptID] = h
		}
	}

	return nil
}

// poolMembers indexes the roster's pools by the {endpoint, model} pairs of
// their participants.
func poolMembers(roster *config.Roster) map[string]map[string]bool {
	index := make(map[string]map[string]bool)
	for _, p := range roster.Participants {
		pool := poolName(p)
		if index[pool] == nil {
			index[pool] = make(map[string]bool)
		}
		index[pool][p.Endpoint+":"+p.Model] = true
	}
	return index
}

// appliedPools returns, sorted, every pool with at least one participant in
// the hold's group. None means the hold is orphaned.
func appliedPools(index map[string]map[string]bool, group []journal.GroupMember) []string {
	var pools []string
	for pool, members := range index {
		for _, m := range group {
			if members[m.EndpointName+":"+m.Model] {
				pools = append(pools, pool)
				break
			}
		}
	}
	sort.Strings(pools)
	return pools
}

// manifestRoster is the part of a run manifest recovery and override read.
type manifestRoster struct {
	Roster struct {
		Participants []struct {
			ID       string `json:"id"`
			Endpoint string `json:"endpoint"`
			Model    string `json:"model"`
			Pool     string `json:"pool"`
		} `json:"participants"`
		DefaultPreset string                          `json:"default_preset"`
		Presets       map[string]manifestPreset       `json:"presets"`
		Quick         map[string]manifestQuickProfile `json:"quick"`
		Selector      *struct {
			Endpoint string `json:"endpoint"`
			Model    string `json:"model"`
			Pool     string `json:"pool"`
		} `json:"selector"`
		Deadlines manifestDeadlines `json:"deadlines"`
		Budgets   manifestBudgets   `json:"budgets"`
	} `json:"roster"`
}

// manifestDeadlines and manifestBudgets have the fields of config.Deadlines
// and config.Budgets, with the manifest's JSON names.
type manifestDeadlines struct {
	Attempt     *config.Duration `json:"attempt"`
	Turn        *config.Duration `json:"turn"`
	Delivery    *config.Duration `json:"delivery"`
	Provisional *bool            `json:"provisional"`
}

type manifestBudgets struct {
	CalibrationSafety         *float64 `json:"calibration_safety"`
	MessageOverheadTokens     *int     `json:"message_overhead_tokens"`
	RequestOverheadTokens     *int     `json:"request_overhead_tokens"`
	ContextMargin             *float64 `json:"context_margin"`
	AuthorMaxOutputTokens     *int     `json:"author_max_output_tokens"`
	ReviewerMaxOutputTokens   *int     `json:"reviewer_max_output_tokens"`
	ProposerMaxOutputTokens   *int     `json:"proposer_max_output_tokens"`
	CritiqueMaxOutputTokens   *int     `json:"critique_max_output_tokens"`
	IntegratorMaxOutputTokens *int     `json:"integrator_max_output_tokens"`
	DeliveryMaxTokens         *int     `json:"delivery_max_tokens"`
	TurnMaxEstimatedTokens    *int     `json:"turn_max_estimated_tokens"`
}

type manifestPreset struct {
	Mode              string             `json:"mode"`
	Author            string             `json:"author"`
	RequiredReviewers []string           `json:"required_reviewers"`
	Proposers         []string           `json:"proposers"`
	Integrator        string             `json:"integrator"`
	Deadlines         *manifestDeadlines `json:"deadlines"`
	Budgets           *manifestBudgets   `json:"budgets"`
}

type manifestQuickProfile struct {
	Preset  string           `json:"preset"`
	Drafts  bool             `json:"drafts"`
	Budgets *manifestBudgets `json:"budgets"`
}

// manifestEffective resolves a turn's preset and quick profile as the run
// the turn belongs to resolved them, from that run's manifest. e.mu is held.
func (e *Engine) manifestEffective(row *journal.TurnRow) (config.Effective, error) {
	run, err := e.store.GetRun(row.RunID)
	if err != nil {
		return config.Effective{}, fmt.Errorf("get run %s: %w", row.RunID, err)
	}
	return effectiveFromManifest(run.Manifest, row.Preset, row.QuickProfile)
}

// effectiveFromManifest resolves a preset and quick profile against a run's
// manifest.
func effectiveFromManifest(manifest []byte, preset, quick string) (config.Effective, error) {
	var m manifestRoster
	if err := json.Unmarshal(manifest, &m); err != nil {
		return config.Effective{}, fmt.Errorf("unmarshal manifest: %w", err)
	}
	budgets := func(b *manifestBudgets) *config.Budgets {
		if b == nil {
			return nil
		}
		c := config.Budgets(*b)
		return &c
	}
	r := &config.Roster{
		DefaultPreset: m.Roster.DefaultPreset,
		Presets:       make(map[string]config.Preset, len(m.Roster.Presets)),
		Quick:         make(map[string]config.QuickProfile, len(m.Roster.Quick)),
		Deadlines:     config.Deadlines(m.Roster.Deadlines),
		Budgets:       config.Budgets(m.Roster.Budgets),
	}
	for name, p := range m.Roster.Presets {
		cp := config.Preset{Mode: p.Mode, Author: p.Author, RequiredReviewers: p.RequiredReviewers,
			Proposers: p.Proposers, Integrator: p.Integrator, Budgets: budgets(p.Budgets)}
		if p.Deadlines != nil {
			d := config.Deadlines(*p.Deadlines)
			cp.Deadlines = &d
		}
		r.Presets[name] = cp
	}
	for name, q := range m.Roster.Quick {
		r.Quick[name] = config.QuickProfile{Preset: q.Preset, Drafts: q.Drafts, Budgets: budgets(q.Budgets)}
	}
	r.ApplyDefaults()
	return r.Resolve(preset, quick)
}

// extractParticipantInfoFromManifest reads a participant's pool, endpoint and
// model from a run manifest, and the group of its pool: every {endpoint,
// model} in that pool, sorted. An empty pool is the default pool.
func (e *Engine) extractParticipantInfoFromManifest(raw json.RawMessage, participantID string) ([]journal.GroupMember, string, string, string, error) {
	var m manifestRoster
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, "", "", "", fmt.Errorf("unmarshal manifest: %w", err)
	}
	pool := func(p string) string {
		if p == "" {
			return defaultPool
		}
		return p
	}
	found := false
	var poolID, endpoint, model string
	for _, p := range m.Roster.Participants {
		if p.ID == participantID {
			found, poolID, endpoint, model = true, pool(p.Pool), p.Endpoint, p.Model
			break
		}
	}
	// The selector is no participant but is a member of the pool it runs in.
	sel := m.Roster.Selector
	if !found && sel != nil && participantID == manifest.SelectorLabel(sel.Endpoint, sel.Model) {
		found, poolID, endpoint, model = true, pool(sel.Pool), sel.Endpoint, sel.Model
	}
	if !found {
		return nil, "", "", "", fmt.Errorf("participant %s not found in manifest", participantID)
	}
	seen := make(map[journal.GroupMember]bool)
	var group []journal.GroupMember
	if sel != nil && pool(sel.Pool) == poolID {
		gm := journal.GroupMember{EndpointName: sel.Endpoint, Model: sel.Model}
		seen[gm] = true
		group = append(group, gm)
	}
	for _, p := range m.Roster.Participants {
		gm := journal.GroupMember{EndpointName: p.Endpoint, Model: p.Model}
		if pool(p.Pool) == poolID && !seen[gm] {
			seen[gm] = true
			group = append(group, gm)
		}
	}
	sort.Slice(group, func(i, j int) bool {
		if group[i].EndpointName != group[j].EndpointName {
			return group[i].EndpointName < group[j].EndpointName
		}
		return group[i].Model < group[j].Model
	})
	return group, poolID, endpoint, model, nil
}
