package local

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/mcp/mcptest"
	"github.com/boldfield/syndic/internal/sandbox"
)

// listOnFakes lists the roster's one local server through NewRun under the
// given exec sandbox setting, with a confined and an unconfined fake supplied,
// and returns the starts the two fakes recorded together.
func listOnFakes(t *testing.T, setting string) []sandbox.FakeStart {
	t.Helper()
	srv := mcptest.New(mcptest.Config{Revisions: []string{mcptest.Current}, Tools: []json.RawMessage{mcptest.NewTool("a", "d")}})
	conf := sandbox.NewFake(sandbox.Required(false), longRunning, longRunning)
	unconf := sandbox.NewFakeUnconfined(longRunning, longRunning)
	passing := func(context.Context, sandbox.Backend, sandbox.ServerSelfTestConfig) sandbox.SelfTestResult {
		return sandbox.SelfTestResult{}
	}
	o := runOptions(t, &bridgeBackend{Fake: conf, srv: srv, t: t}, passing)
	o.RunTurnSelfTest = passing
	o.Unconfined = &bridgeBackend{Fake: unconf, srv: srv, t: t}
	o.Roster.Tools = &config.ToolsConfig{Exec: &config.ExecConfig{Sandbox: setting}}
	l, err := NewRun(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.List(t.Context(), "l", o.Roster.MCP.Servers["l"], mcp.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	return sandbox.StartsConfined(conf, unconf)
}

// Under sandbox = "none" with Unconfined set, a local instance starts on the
// supplied fake and is recorded as unconfined.
func TestLocalInstanceStartRecordedUnconfinedUnderNone(t *testing.T) {
	starts := listOnFakes(t, config.ExecSandboxNone)
	if len(starts) != 1 || starts[0].Confined || !starts[0].Spec.ServerPipes {
		t.Fatalf("starts = %+v, want one unconfined start with server pipes", starts)
	}
}

// Under sandbox = "required" a local instance is recorded as confined.
func TestLocalInstanceStartRecordedConfinedUnderRequired(t *testing.T) {
	starts := listOnFakes(t, config.ExecSandboxRequired)
	if len(starts) != 1 || !starts[0].Confined || !starts[0].Spec.ServerPipes {
		t.Fatalf("starts = %+v, want one confined start with server pipes", starts)
	}
}
