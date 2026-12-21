package engine

// What the engine does when a local MCP server cannot be confirmed gone, and
// how the next start resolves the instances an unclean stop left (v9 delta,
// section 6, "Containment unverified" and "Instances"). The run has one
// execution gate, v7's: a server that is not confirmed gone closes it, as a
// command does, and then no command and no server process starts.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/wire"
)

// effectRuleGate is the rule that skips an effect of a local server once the
// run's execution gate is closed.
const effectRuleGate = "execution_gate_closed"

// errMCPGateClosed is the error of a listing refused because the run's
// execution gate is closed; it carries the gate's reason.
type errMCPGateClosed struct{ reason string }

func (g errMCPGateClosed) Error() string { return execOffGateClosed + ":" + g.reason }

// mcpLocalGate returns the reason the run's gate is closed, for a local
// server. A remote server is unaffected by it.
func (e *Engine) mcpLocalGate(cfg config.MCPServer) (string, bool) {
	if cfg.Transport != config.MCPTransportStdio {
		return "", false
	}
	return e.execGate.Closed()
}

// noteMCPContainment closes the run's gate when reply says the server and
// what it started were not confirmed gone within the cleanup deadline. The
// instance's failure is journaled by the instance itself, which keeps its
// directories.
func (e *Engine) noteMCPContainment(server string, reply mcp.CallReply) {
	if !errors.Is(reply.Err, mcp.ErrContainmentUnverified) && !errors.Is(reply.CancelErr, mcp.ErrContainmentUnverified) {
		return
	}
	e.closeMCPGate(server, "containment not confirmed empty")
}

func (e *Engine) closeMCPGate(server, why string) {
	e.execGate.Close(fmt.Sprintf("mcp server %s: %s", server, why))
}

// mcpGateOffs are the tools of local servers that participant id holds, as
// not offered because the gate is closed, for the participants reply. e.mu is
// held. A tool already reported is not repeated.
func (e *Engine) mcpGateOffs(id string, have []wire.MCPOff) []wire.MCPOff {
	reason, closed := e.execGate.Closed()
	if !closed || e.roster == nil || e.roster.MCP == nil {
		return have
	}
	var held []config.MCPToolRef
	for _, p := range e.roster.Presets {
		held = append(held, mcpGrantsOf(e.roster, mcpRoleSets(p, id))...)
	}
	out := have
	for _, r := range held {
		if e.roster.MCP.Servers[r.Server].Transport != config.MCPTransportStdio {
			continue
		}
		dup := false
		for i := range out {
			if out[i].Server == r.Server && out[i].Tool == r.Tool {
				out[i].Reason = execOffGateClosed + ":" + reason
				dup = true
			}
		}
		if !dup {
			out = append(out, wire.MCPOff{Server: r.Server, Tool: r.Tool, Reason: execOffGateClosed + ":" + reason})
		}
	}
	return out
}

// recoverMCPInstances resolves, at engine start, every instance an unclean
// stop left with a start and no end: the backend's recovery finds what
// remains and v7's sequence ends it. A confirmed instance is journaled ended
// and its temporary and workspace directories removed; any other is journaled
// as containment unverified, its directories stay, and the gate closes. With
// no way to recover an instance none can be confirmed.
func (e *Engine) recoverMCPInstances(ctx context.Context, roster *config.Roster, execSt *execState) {
	var open []journal.MCPInstance
	if err := e.store.Tx(func(tx *journal.Tx) (err error) {
		open, err = tx.UnresolvedMCPInstances("")
		return err
	}); err != nil {
		log.Printf("engine: unresolved mcp instances: %v", err)
		e.closeMCPGate("", "unresolved instances could not be read")
		return
	}
	for _, in := range open {
		if e.establishNoInstance(ctx, roster, execSt, in) {
			if err := e.store.Tx(func(tx *journal.Tx) error { return tx.RecordMCPInstanceEnded(in.ID) }); err != nil {
				log.Printf("engine: mcp instance %s: end not journaled: %v", in.ID, err)
				continue
			}
			if in.TempDir != "" && filepath.IsAbs(in.TempDir) {
				_ = os.Remove(mcp.InstanceLock(in.TempDir))
			}
			for _, dir := range []string{in.TempDir, in.WorkspaceDir, freshStateDir(in.StateDir)} {
				if dir == "" || !filepath.IsAbs(dir) {
					continue
				}
				if err := os.RemoveAll(dir); err != nil {
					log.Printf("engine: mcp instance %s: directory %s not removed: %v", in.ID, dir, err)
				}
			}
			continue
		}
		if err := e.store.Tx(func(tx *journal.Tx) error {
			return tx.RecordMCPContainmentFailure(in.ID, "containment of an earlier run not confirmed empty")
		}); err != nil {
			log.Printf("engine: mcp instance %s: containment failure not journaled: %v", in.ID, err)
		}
		e.closeMCPGate(in.Server, fmt.Sprintf("instance %s of an earlier run not confirmed empty", in.ID))
	}
}

// establishNoInstance terminates whatever remains of an earlier run's
// instance and reports whether its containment is confirmed empty. The
// backend that started the instance, told by the container its supervisor
// lock records, finds the instance by its state directory and supervisor
// lock, and v7's sequence, bounded by the cleanup deadline, ends what it
// finds.
func (e *Engine) establishNoInstance(ctx context.Context, roster *config.Roster, execSt *execState, in journal.MCPInstance) bool {
	// An instance with a temporary directory has its lock from before it is
	// journaled. One whose lock is missing was journaled before that was so:
	// nothing shows what it started, so it is not confirmed. One with no
	// temporary directory has no lock, and a backend that recovers by locks
	// confirms none.
	spec := sandbox.Spec{ScratchDir: in.StateDir, TempDir: in.TempDir}
	var container string
	if in.TempDir != "" {
		spec.Lock = mcp.InstanceLock(in.TempDir)
		if _, err := os.Lstat(spec.Lock); err != nil {
			return false
		}
		c, err := sandbox.LockRecordContainer(spec.Lock)
		if err != nil {
			log.Printf("engine: mcp instance %s: lock record not read: %v", in.ID, err)
			return false
		}
		container = c
	}
	backend, seq := e.mcpRecoveryBackend(roster, execSt, container)
	if backend == nil {
		return false
	}
	if seq.CleanupDeadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, seq.KillGrace+seq.CleanupDeadline)
		defer cancel()
	}
	_, ok := e.establishNoContainment(ctx, backend, seq, spec)
	return ok
}

// mcpRecoveryBackend is the backend that started an earlier run's instance,
// and the termination sequence. Recovery reads the recorded state (v26
// delta, section 4): under sandbox = "required" a turn recorded none starts
// its listing and turn instances on the unconfined backend while the run
// instance and a sandboxed turn's instances are confined, and the journal
// does not say which an instance was. The record of the instance's
// supervisor lock does: the engine writes the container's name there before
// the supervisor starts, and each backend's recovery reads that record. So
// container, the name the record gives, chooses. The unconfined backend's
// container gives the unconfined backend. Any other gives the confined one:
// the run's when the run is confined, and otherwise the one the exec options
// supply or build, so that a roster loaded now with sandbox = "none" does
// not give a confined leftover the unconfined backend. An empty container is
// a lock with no record, which is a supervisor that started nothing or that
// confirmed its containment empty before it ended: either backend finds
// nothing, and the choice is as before this distinction, exec's when the run
// chose one and otherwise as exec chooses it, since a run with servers and
// no exec still has servers to recover. A nil backend is one that cannot be
// found.
func (e *Engine) mcpRecoveryBackend(roster *config.Roster, execSt *execState, container string) (sandbox.Backend, sandbox.Sequence) {
	if roster == nil {
		return nil, sandbox.Sequence{}
	}
	ex := roster.ExecSettings()
	seq := sandbox.Sequence{
		KillGrace:       time.Duration(ex.KillGraceS) * time.Second,
		CleanupDeadline: time.Duration(ex.CleanupDeadlineS) * time.Second,
	}
	switch {
	case container == sandbox.UnconfinedContainer:
		return e.unconfinedBackend(), seq
	case container != "":
		return e.mcpConfinedBackend(execSt, ex), seq
	case execSt != nil && execSt.backend != nil:
		return execSt.backend, seq
	case ex.Sandbox == config.ExecSandboxNone:
		return e.unconfinedBackend(), seq
	}
	return e.mcpConfinedBackend(execSt, ex), seq
}

// mcpConfinedBackend is the confined backend recovery uses for an instance
// started confined: the run's when the run is confined, otherwise the one
// the exec options supply or build for the roster's system locations. A nil
// backend is one the platform cannot give.
func (e *Engine) mcpConfinedBackend(execSt *execState, ex config.ExecSettings) sandbox.Backend {
	switch {
	case execSt != nil && execSt.backend != nil && !execSt.none:
		return execSt.backend
	case e.exec.Backend != nil:
		return e.exec.Backend
	case e.exec.NewBackend != nil:
		system := sandbox.SystemLocations{
			Path:          filepath.SplitList(ex.Path),
			ReadOnlyPaths: slices.Clone(ex.ReadOnlyPaths),
			Devices:       slices.Clone(sandbox.DeviceNodes),
		}
		return e.exec.NewBackend(context.Background(), e.exec.Supervisor, system)
	}
	return nil
}

// freshStateDir is dir when it is a fresh state directory, which is removed
// once its instance is confirmed gone, and empty when it is a persistent one
// or none, which stay. The state directories hand out fresh ones under a
// "fresh" parent and persistent ones under a "persistent" parent.
func freshStateDir(dir string) string {
	if dir == "" || filepath.Base(filepath.Dir(dir)) != "fresh" {
		return ""
	}
	return dir
}
