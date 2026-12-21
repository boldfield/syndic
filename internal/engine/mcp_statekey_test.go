package engine

import (
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
)

// TestMCPStateKeyOfSaysWhetherUnconfinedUnderRequired: the engine's reader of
// a key asks for the unconfined key only for a turn recorded none's own
// instance under a roster whose sandbox is "required" (v26 delta, section 6,
// "Persistent state directories").
func TestMCPStateKeyOfSaysWhetherUnconfinedUnderRequired(t *testing.T) {
	cfg := config.MCPServer{Transport: config.MCPTransportStdio, State: config.MCPStatePersistent, Instance: config.MCPInstanceTurn}
	runCfg := cfg
	runCfg.Instance = config.MCPInstanceRun
	turn := &openTurn{workspace: "/ws"}
	required := &Engine{roster: &config.Roster{}}
	none := &Engine{roster: &config.Roster{Tools: &config.ToolsConfig{Exec: &config.ExecConfig{Sandbox: config.ExecSandboxNone}}}}

	key := func(e *Engine, c config.MCPServer, state string) string {
		return e.mcpStateKeyOf(turn, MCPCallRequest{Server: "s", Config: c, Participant: "p", SandboxState: state})
	}
	confined := key(required, cfg, journal.TurnSandboxRequired)
	if confined == "" {
		t.Fatal("no key")
	}
	if got := key(required, cfg, journal.TurnSandboxNone); got == confined || got == "" {
		t.Fatalf("unconfined turn under required has key %q, confined %q", got, confined)
	}
	if got := key(none, cfg, journal.TurnSandboxNone); got != confined {
		t.Fatalf("turn recorded none under sandbox none has key %q, want v9's %q", got, confined)
	}
	if a, b := key(required, runCfg, journal.TurnSandboxNone), key(required, runCfg, journal.TurnSandboxRequired); a != b || a == "" {
		t.Fatalf("run instance key moved with the turn's state: %q %q", a, b)
	}
}
