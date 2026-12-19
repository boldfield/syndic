package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/boldfield/syndic/internal/command"
	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/execproxy"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/observation"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/scratch"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/workspace"
)

// Execution of one bash call (v7 delta, section 6, "Order for one bash call"):
// the deterministic checks, the scratch build, the referee's decision, the
// re-check of the step and the run's execution gate, then the command, which
// is journaled with its decision before it starts. What a command writes
// stays in its call's directories, which are removed when the call ends
// (section 5, "Writes are discarded").

// Tool error codes of a bash call that fails a check before it runs.
const (
	execErrTooLong    = "command_too_long"
	execErrCallLimit  = "exec_call_limit"
	execErrNotOffered = toolErrNotOffered
	execErrBound      = "workspace_bound"
	execErrDenied     = "referee_denied"
	execErrUnverified = "containment_unverified"
)

// bashArgs are the validated arguments of a bash call.
type bashArgs struct {
	Command        string `json:"command"`
	TimeoutS       *int   `json:"timeout_s"`
	MaxOutputBytes *int   `json:"max_output_bytes"`
}

// execCallsRemaining is how many bash calls caller has left under
// tools.exec.max_calls (the author, per turn) or tools.exec.max_reviewer_calls
// (a reviewer, per round). e.mu is held.
func (e *Engine) execCallsRemaining(t *openTurn, caller string) int {
	ex := e.roster.ExecSettings()
	limit := ex.MaxReviewerCalls
	if t.authorRole(caller) {
		limit = ex.MaxCalls
	}
	return limit - t.execCalls[caller]
}

// authorRole reports whether caller acts as the author, v7's author, in turn
// t: the author outside deliberate mode, the integrator in integration and in
// every revision. The integrator's own proposal and critique are made as a
// reviewer. e.mu is held.
func (t *openTurn) authorRole(caller string) bool {
	if caller != t.author {
		return false
	}
	return t.mode != config.ModeDeliberate || t.integrationAttempt != ""
}

// reviewerExecPhase reports whether the turn is in a phase in which a
// reviewer may run commands: once a candidate is frozen, or in the proposal
// and critique phases of a deliberate turn. e.mu is held.
func (t *openTurn) reviewerExecPhase() bool {
	return t.candidateID != "" || t.mode == config.ModeDeliberate
}

// execGranted reports whether caller may run commands in turn t: the author
// under tools, a reviewer under reviewer_tools once a candidate is frozen. A
// call needs the turn's workspace. e.mu is held.
func (e *Engine) execGranted(t *openTurn, caller string, fs *workspace.Confined) bool {
	if fs == nil {
		return false
	}
	if t.authorRole(caller) {
		return slices.Contains(t.eff.Preset.Tools, tools.GroupExec)
	}
	return t.reviewerExecPhase() && slices.Contains(t.eff.Preset.ReviewerTools, tools.GroupExec)
}

// execOverlay is the staging map to lay over the record for caller's build:
// the author's own, and for a reviewer the frozen candidate's change set,
// whatever the author's staging holds since (v7 delta, section 5, "Snapshot
// and freeze").
func (e *Engine) execOverlay(t *openTurn, caller string) ([]journal.StagingEntry, error) {
	var staged []journal.StagingEntry
	err := e.store.Tx(func(tx *journal.Tx) error {
		if t.authorRole(caller) {
			var err error
			staged, err = tx.Staging(t.id)
			return err
		}
		cs, err := tx.ChangeSetForTurn(t.id)
		if errors.Is(err, journal.ErrNoChangeSet) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, p := range cs.Paths {
			base := p.BaseSHA256
			if p.Op == observation.OpCreate {
				base = ""
			}
			staged = append(staged, journal.StagingEntry{TurnID: t.id, Path: p.Path, BaseSHA256: base, NewSHA256: p.NewSHA256})
		}
		return nil
	})
	return staged, err
}

// execRunner is the runner of one call, over the run's backend and shell.
// Its output bound is the one in effect for the call.
func (e *Engine) execRunner(st *execState, maxOutputBytes int) *command.Runner {
	ex := e.roster.ExecSettings()
	return &command.Runner{
		Backend:  st.backend,
		Shell:    command.Shell(st.shell),
		Sequence: st.selfTest.Sequence,
		Bounds:   command.Bounds{DefaultTimeoutS: ex.TimeoutS, MaxTimeoutS: ex.MaxTimeoutS, MaxOutputBytes: maxOutputBytes},
	}
}

// journalToolError journals a tool error against the accepted call and
// returns it as the call's result.
func (e *Engine) journalToolError(callID string, lim tools.CallLimit, code, format string, args ...any) (tools.Result, error) {
	res := tools.FitResult(lim, tools.Result{Content: []byte(fmt.Sprintf(format, args...)), ErrorCode: code}, "")
	err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(callID, journal.ToolCallError, res.Content, res.ErrorCode, lim.Members())
		return err
	})
	if err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", callID, err)
	}
	return res, nil
}

// refuseBashOutput answers a bash call whose allowance is below the bound in
// effect plus the rendering's framing (rule 2). The command was not run and
// the tool not entered, so the result carries entered false with the limit
// refused, and the call counts against no bound.
func (e *Engine) refuseBashOutput(callID string, lim tools.CallLimit, outputBound int) (tools.Result, error) {
	res := tools.Result{Content: []byte(tools.BashRefusalText(outputBound, lim.Effective())), ErrorCode: tools.ErrCodeContextLimit, Refused: true}
	m := lim.Members()
	notEntered := false
	m.Entered = &notEntered
	err := e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordToolResultWith(callID, journal.ToolCallError, res.Content, res.ErrorCode, m)
		return err
	})
	if err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", callID, err)
	}
	return res, nil
}

// bashEffect is the effect of bash for the attempt's step of caller. The hook
// stands in for a wait inside the effect, as for the file tools.
func (e *Engine) bashEffect(fs *workspace.Confined, t *openTurn, caller, attemptID string, hook func(turnID, attemptID, name string)) toolEffect {
	return func(call journal.ToolCall, lim tools.CallLimit, raw json.RawMessage, recheck func() error) (tools.Result, error) {
		if hook != nil {
			hook(t.id, attemptID, call.Name)
			if err := recheck(); err != nil {
				return tools.Result{}, err
			}
		}
		var args bashArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return tools.Result{}, fmt.Errorf("engine: bash arguments: %w", err)
		}
		return e.runBash(fs, t, caller, attemptID, call, lim, args, recheck)
	}
}

func (e *Engine) runBash(fs *workspace.Confined, t *openTurn, caller, attemptID string, call journal.ToolCall, lim tools.CallLimit, args bashArgs, recheck func() error) (tools.Result, error) {
	// The deterministic checks: command length, call bounds, exec offered.
	if len(args.Command) > command.MaxCommandBytes {
		return e.journalToolError(call.ID, lim, execErrTooLong, "the command is %d bytes; the limit is %d", len(args.Command), command.MaxCommandBytes)
	}
	e.mu.Lock()
	if e.execCallsRemaining(t, caller) <= 0 {
		e.mu.Unlock()
		return e.journalToolError(call.ID, lim, execErrCallLimit, "no bash calls remain for you in this turn")
	}
	if t.execCalls == nil {
		t.execCalls = map[string]int{}
	}
	// Rule 2's test comes after the checks above and before anything is
	// counted or begun: a refusal by it counts against neither bound.
	ex := e.roster.ExecSettings()
	outputBound := command.Bounds{MaxOutputBytes: ex.MaxOutputBytes}.EffectiveMaxOutputBytes(args.MaxOutputBytes)
	if lim.Effective() < outputBound+command.FramingBytes {
		e.mu.Unlock()
		return e.refuseBashOutput(call.ID, lim, outputBound)
	}
	// A call refused below as not offered still counts against the bound.
	t.execCalls[caller]++
	reason := e.execOffReason(t, caller)
	if reason == "" && !e.execGranted(t, caller, fs) {
		reason = "not_granted:" + caller
	}
	st := e.turnExec(t)
	submitTime := t.submitTime
	allow := e.roster.EffectiveNetworkAllow(t.eff.Preset)
	if st.none {
		// A turn recorded none has the network without restriction: the list
		// is not applied, whatever the roster's or the preset's (v26 delta,
		// section 5).
		allow = nil
	}
	e.mu.Unlock()
	if reason != "" {
		return e.journalToolError(call.ID, lim, execErrNotOffered, "bash is not available: %s", reason)
	}

	ctx, cancel := e.execContext(t)
	defer cancel()
	if reason := e.ExecBeforeCommand(ctx, t.id); reason != "" {
		if ctx.Err() != nil {
			return tools.Result{}, errToolAbandoned
		}
		if err := recheck(); err != nil {
			return tools.Result{}, err
		}
		return e.journalToolError(call.ID, lim, execErrNotOffered, "bash is not available: %s", reason)
	}
	if err := recheck(); err != nil {
		return tools.Result{}, err
	}
	runner := e.execRunner(st, outputBound)
	timeoutS, err := runner.Bounds.EffectiveTimeoutS(args.TimeoutS)
	if err != nil {
		return e.journalToolError(call.ID, lim, tools.ErrCodeBadArguments, "invalid arguments: %v", err)
	}

	// A fresh directory for this call, holding the scratch directory and the
	// temporary directory; all of it is removed when the call ends.
	area := e.exec.TempDir
	if area == "" {
		area = os.TempDir()
	}
	root, err := os.MkdirTemp(area, "syndic-exec-")
	if err != nil {
		return tools.Result{}, fmt.Errorf("engine: exec directory: %w", err)
	}
	// A call whose containment is unverified keeps its directories (section
	// 3, "Containment unverified").
	retain := false
	defer func() {
		if retain {
			return
		}
		if err := removeCallArea(root); err != nil {
			log.Printf("engine: call %s: exec directory not removed: %v", call.ID, err)
		}
	}()
	// The marker names the call, so that recovery knows whose the directory is.
	if err := os.WriteFile(filepath.Join(root, execMarker), []byte(call.ID), 0o600); err != nil {
		return tools.Result{}, fmt.Errorf("engine: exec marker: %w", err)
	}
	spec := callSpec(root)
	scratchDir, tmpDir := spec.ScratchDir, spec.TempDir
	if err := os.Mkdir(tmpDir, 0o700); err != nil {
		return tools.Result{}, fmt.Errorf("engine: exec temporary directory: %w", err)
	}

	// The scratch build, with its bound.
	staged, err := e.execOverlay(t, caller)
	if err != nil {
		return tools.Result{}, err
	}
	view, err := scratch.Build(scratchDir,
		scratch.Record{Journal: e.store, Store: observation.NewStore(e.store), FS: fs, TurnID: t.id, AttemptID: attemptID},
		scratch.Overlay(staged),
		scratch.Config{MaxBytes: ex.MaxWorkspaceBytes, MaxFiles: int64(ex.MaxWorkspaceFiles), Exclude: ex.Exclude, SubmitTime: submitTime})
	if errors.Is(err, scratch.ErrBound) {
		return e.journalToolError(call.ID, lim, execErrBound, "%v", err)
	}
	if err != nil {
		return tools.Result{}, fmt.Errorf("engine: scratch build: %w", err)
	}
	if err := recheck(); err != nil {
		return tools.Result{}, err
	}

	// The referee's decision.
	out, err := e.dispatchCommandReferee(commandCall{turnID: t.id, caller: caller, callID: call.ID, command: args.Command})
	if errors.Is(err, errRefereeUnavailable) || (err == nil && !out.allow) {
		// The decision was a wait: a call whose step ended meanwhile is
		// abandoned, not refused, whatever the referee answered.
		if rerr := recheck(); rerr != nil {
			return tools.Result{}, rerr
		}
	}
	switch {
	case errors.Is(err, errRefereeUnavailable):
		return e.journalToolError(call.ID, lim, execErrNotOffered, "bash is not available: no usable referee")
	case err != nil:
		return tools.Result{}, err
	case !out.allow:
		return e.journalToolError(call.ID, lim, execErrDenied, "the command was refused: %s", out.reason)
	}

	// The re-check of the step, then the run's gate.
	if err := recheck(); err != nil {
		return tools.Result{}, err
	}
	if reason, closed := e.execGate.Closed(); closed {
		return e.execRefused(t, call.ID, lim, false, recheck, reason)
	}

	spec.System = st.selfTest.System
	envCfg := sandbox.EnvConfig{Path: ex.Path, TempDir: tmpDir, Passthrough: ex.EnvPassthrough, Source: e.environ()}
	var revoke func()
	if len(allow) > 0 && !st.none {
		proxy, err := e.newCallProxy(allow, call.ID, attemptID, root)
		if err != nil {
			return tools.Result{}, err
		}
		var once sync.Once
		revoke = func() { once.Do(proxy.Revoke) }
		defer revoke()
		spec.Proxy = &sandbox.Listener{Network: proxy.Network(), Address: proxy.Addr()}
		addr := e.exec.ProxyAddr
		if addr == "" {
			addr = proxy.Addr()
		}
		envCfg.ProxyURL = proxy.ProxyURL(addr)
	}
	spec.Env = sandbox.Env(envCfg)
	policyHash, err := e.execPolicyHash(st, ex.Path, ex.ReadOnlyPaths, allow, spec)
	if err != nil {
		return tools.Result{}, err
	}

	// From here Stop waits for the call; once it has begun, no command
	// starts.
	if !e.execBegin() {
		return tools.Result{}, errToolAbandoned
	}
	defer e.execDone()

	// The command is journaled with its decision before it starts.
	err = e.store.Tx(func(tx *journal.Tx) error {
		d, err := tx.RefereeDecisionForCall(call.ID)
		if err != nil {
			return err
		}
		_, err = tx.RecordExecCall(journal.ExecCallInput{
			ToolCallID:              call.ID,
			Command:                 []byte(args.Command),
			TimeoutSEffective:       timeoutS,
			MaxOutputBytesEffective: &outputBound,
			Shell:                   st.shell,
			View:                    journal.ExecView{SnapshotVersion: view.SnapshotVersion, OverlaySHA256: view.OverlaySHA256, ModesSHA256: view.ModesSHA256},
			RefereeDecisionID:       d.ID,
			SandboxBackend:          st.backend.Name(),
			PolicyHash:              policyHash,
		})
		return err
	})
	if err != nil {
		return tools.Result{}, err
	}

	if e.execBeforeRun != nil {
		e.execBeforeRun()
	}
	res, err := runner.Run(ctx, command.Call{Command: args.Command, TimeoutS: &timeoutS, Spec: spec, Revoke: revoke, Gate: e.execGate.Start})
	switch {
	case errors.Is(err, sandbox.ErrGateClosed):
		// Nothing started: the gate closed after the pre-check. The turn was
		// not cancelled and nothing was abandoned, so no outcome is
		// recorded while the turn is open; the tool error is the record.
		reason, _ := e.execGate.Closed()
		return e.execRefused(t, call.ID, lim, true, recheck, reason)
	case errors.Is(err, command.ErrContainmentUnverified):
		retain = true
		e.execGate.Close(fmt.Sprintf("call %s: containment not confirmed empty", call.ID))
		if err := e.recordExecOutcome(call.ID, journal.ExecContainmentUnverified, journal.ExecCauseCleanupDeadline); err != nil {
			return tools.Result{}, err
		}
		// The turn open and the epoch current, the caller's next attempt
		// carries the tool error; otherwise the call is abandoned beside the
		// containment failure and nothing is delivered.
		if err := recheck(); err != nil {
			if errors.Is(err, errToolAbandoned) {
				if rerr := e.recordAbandoned(t, call.ID); rerr != nil {
					return tools.Result{}, rerr
				}
			}
			return tools.Result{}, err
		}
		return e.journalToolError(call.ID, lim, execErrUnverified, "the command's containment could not be confirmed; bash is unavailable for the rest of the run")
	case errors.Is(err, command.ErrTerminatedByCaller):
		if err := e.recordAbandoned(t, call.ID); err != nil {
			return tools.Result{}, err
		}
		return tools.Result{}, errToolAbandoned
	case err != nil:
		return tools.Result{}, fmt.Errorf("engine: bash: %w", err)
	}

	content := []byte(command.RenderResult(res, view))
	in := journal.ExecResultInput{
		ExitCode:         res.ExitCode,
		TimedOut:         res.TimedOut,
		Truncated:        res.Truncated,
		CaptureComplete:  res.CaptureComplete,
		Output:           res.Kept,
		OutputBytesTotal: res.OutputBytesTotal,
		DurationMS:       res.DurationMS,
	}
	if res.Signal != 0 {
		sig := res.Signal
		in.Signal = &sig
	}
	err = e.store.Tx(func(tx *journal.Tx) error {
		if _, err := tx.RecordExecResult(call.ID, in); err != nil {
			return err
		}
		if _, err := tx.RecordToolResultWith(call.ID, journal.ToolCallExecuted, content, "", lim.Members()); err != nil {
			return err
		}
		// Inside the transaction: the store lock is held, so a web call of
		// another role cannot pass its journal recheck and be screened
		// between the result being recorded and the output joining the canary.
		e.exposeCommandOutput(t, res)
		return nil
	})
	if err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", call.ID, err)
	}
	return tools.Result{Content: content}, nil
}

// removeCallArea removes a call's directory. A command may have left a
// directory it cannot be searched or written in, so each directory below root
// is first made accessible to the engine; symbolic links are not followed.
func removeCallArea(root string) error {
	if err := os.RemoveAll(root); err == nil {
		return nil
	}
	if err := unlockDirs(root); err != nil {
		return err
	}
	return os.RemoveAll(root)
}

// unlockDirs gives the owner full access to dir and every directory below it.
func unlockDirs(dir string) error {
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.Type()&fs.ModeType != fs.ModeDir {
			continue
		}
		if err := unlockDirs(filepath.Join(dir, ent.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) recordExecOutcome(callID, kind, cause string) error {
	return e.store.Tx(func(tx *journal.Tx) error {
		_, err := tx.RecordExecOutcome(callID, kind, cause)
		return err
	})
}

// newCallProxy opens the call's proxy listener and credential, which refuse
// a connection once the step is no longer live. A Unix socket lies in the
// call's own directory.
func (e *Engine) newCallProxy(patterns []string, callID, attemptID, root string) (*execproxy.Proxy, error) {
	cfg := execproxy.Config{
		Patterns: patterns,
		Network:  e.exec.ProxyNetwork,
		Journal:  execproxy.StoreJournal{Store: e.store, CallID: callID},
		Check: func() error {
			var live bool
			if err := e.store.Tx(func(tx *journal.Tx) (err error) {
				live, _, err = tx.ToolStepLive(attemptID)
				return err
			}); err != nil {
				return err
			}
			if !live {
				return errToolAbandoned
			}
			return nil
		},
	}
	if cfg.Network == "" {
		cfg.Network = "tcp"
	}
	if cfg.Network == "unix" {
		cfg.Addr = filepath.Join(root, "proxy.sock")
	}
	p, err := execproxy.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("engine: call proxy: %w", err)
	}
	return p, nil
}

// execPolicyHash is the hash of the policy the call ran under, as the
// manifest records it.
func (e *Engine) execPolicyHash(st *execState, path string, readOnly, allow []string, spec sandbox.Spec) (string, error) {
	enforced, _ := st.backend.Capabilities()
	names := make([]string, 0, len(spec.Env))
	for _, kv := range spec.Env {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	return sandbox.Policy{
		Path:          path,
		ReadOnlyPaths: readOnly,
		Devices:       spec.System.Devices,
		EnvNames:      names,
		Capabilities:  enforced,
		NetworkAllow:  allow,
	}.Hash()
}

// environ is the environment env_passthrough names are taken from.
func (e *Engine) environ() map[string]string {
	src := e.exec.Environ
	if src == nil {
		src = os.Environ()
	}
	m := make(map[string]string, len(src))
	for _, kv := range src {
		if name, value, ok := strings.Cut(kv, "="); ok {
			m[name] = value
		}
	}
	return m
}
