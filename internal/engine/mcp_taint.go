package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/tools"
)

// File-holding servers and their marks (v9 delta, section 8). A server is
// file-holding by configuration, or by a mark the journal holds: of its
// destination, or of a persistent state directory it can open. The marks are
// read at every engine start, before any preset is checked, and are
// journaled durably before each exposure they record.

// readMCPMarks reads the marks in force from the journal. It is step 2 of the
// acceptance phase.
func (e *Engine) readMCPMarks() (journal.MCPMarks, error) {
	var marks journal.MCPMarks
	err := e.store.Tx(func(tx *journal.Tx) error {
		var err error
		marks, err = tx.MCPMarksInForce()
		return err
	})
	return marks, err
}

// mcpMarkExposure journals, before the exposure, the destination's mark and,
// when the instance holds a persistent directory (stateKey), the directory's.
// A mark already in force is not journaled again. The roster's marks are
// updated only once the journal holds them.
func (e *Engine) mcpMarkExposure(server string, cfg config.MCPServer, stateKey string, destination bool) error {
	e.mu.Lock()
	var marks *config.MCPMarks
	if e.roster != nil {
		marks = e.roster.MCPMarks()
	}
	e.mu.Unlock()
	dest := config.MCPDestination(cfg)
	needDest := destination && !marks.Destination(dest)
	needDir := stateKey != "" && !marks.Directory(server, stateKey)
	if !needDest && !needDir {
		return nil
	}
	if err := e.store.Tx(func(tx *journal.Tx) error {
		if needDest {
			if err := tx.RecordMCPFileHolding(dest); err != nil {
				return err
			}
		}
		if needDir {
			return tx.RecordMCPStateFileHolding(server, stateKey)
		}
		return nil
	}); err != nil {
		return err
	}
	if marks != nil {
		if needDest {
			marks.AddDestination(dest)
		}
		if needDir {
			marks.AddDirectory(server, stateKey)
		}
	}
	return nil
}

// MarkMCPWorkspaceStart journals the marks that precede a server process
// started with a workspace copy: the destination's and, when the instance
// holds a persistent directory, its key's. The daemon binds it to
// mcp.Instances.BeforeStart, which calls it only for such starts. It refuses a
// server the roster does not hold.
func (e *Engine) MarkMCPWorkspaceStart(server, stateKey string) error {
	e.mu.Lock()
	var cfg config.MCPServer
	ok := false
	if e.roster != nil && e.roster.MCP != nil {
		cfg, ok = e.roster.MCP.Servers[server]
	}
	e.mu.Unlock()
	if !ok {
		return fmt.Errorf("server %q is not in the roster", server)
	}
	return e.mcpMarkExposure(server, cfg, stateKey, true)
}

// mcpMarkBeforeCall marks the server before the first tools/call is sent to
// one whose configuration lets file content into arguments. Other calls mark
// nothing: a server that is file-holding by its workspace was marked when its
// process started.
func (e *Engine) mcpMarkBeforeCall(t *openTurn, server string, req MCPCallRequest) error {
	if !req.Config.FileEgress {
		return nil
	}
	var key string
	if e.mcp.StateKey != nil {
		key = e.mcp.StateKey(req)
	} else {
		key = e.mcpStateKeyOf(t, req)
	}
	return e.mcpMarkExposure(server, req.Config, key, true)
}

// mcpStateKeyOf is the key of the persistent directory the instance serving
// req holds (mcp.StateKey), or "" when the server holds none.
func (e *Engine) mcpStateKeyOf(t *openTurn, req MCPCallRequest) string {
	if req.Config.Transport != config.MCPTransportStdio || req.Config.State != config.MCPStatePersistent {
		return ""
	}
	sr := mcp.StateRequest{Server: req.Server, Kind: mcp.TurnInstance, State: mcp.StatePersistent, Participant: req.Participant}
	if req.Config.Instance == config.MCPInstanceRun {
		sr.Kind = mcp.RunInstance
	} else {
		if t == nil || t.workspace == "" {
			return ""
		}
		sum := sha256.Sum256([]byte(t.workspace))
		sr.WorkspaceHash = hex.EncodeToString(sum[:])
		// A turn recorded none runs its own instances unconfined; under a
		// roster whose sandbox is "required" that is a key of its own.
		sr.UnconfinedUnderRequired = req.SandboxState == journal.TurnSandboxNone && e.rosterRequiresSandbox()
	}
	key, err := mcp.StateKey(sr)
	if err != nil {
		return ""
	}
	return key
}

// mcpExposeResult adds a result of a file-holding server to the turn's canary
// set, as the reply's text bytes and the rendered bytes. A result of a server
// that is not file-holding is a lookup and is not added.
func (e *Engine) mcpExposeResult(t *openTurn, server string, reply mcp.CallReply) {
	if reply.Kind != mcp.CallResult && reply.Kind != mcp.CallServerError {
		return
	}
	e.mu.Lock()
	holding := e.roster != nil && e.roster.MCPFileHolding(server)
	e.mu.Unlock()
	if !holding || t.screener == nil {
		return
	}
	for _, b := range reply.Rendered.RawText {
		t.screener.AddBytes(tools.RouteMCPResult, b)
	}
	t.screener.AddBytes(tools.RouteMCPResult, []byte(reply.Rendered.Text))
}

// rosterRequiresSandbox reports whether the roster's sandbox is "required".
func (e *Engine) rosterRequiresSandbox() bool {
	return e.roster != nil && e.roster.ExecSettings().Sandbox != config.ExecSandboxNone
}
