package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The MCP clauses of section 7 of docs/design/v8-delta-deliberate-mode.md are
// proved by engine tests that drive the MCP seam (internal/engine,
// deliberate_mcp_test.go). This test closes the ledger of milestone G: no
// clause is left "not yet run", and each MCP clause names its tests.
//
//	Clause                                                              Test
//	the integrator's MCP result reaches every reviewer verbatim         engine.TestDeliberateMCPIntegratorResultBindsCandidate
//	an MCP effect staged in integration is sent only on apply           engine.TestDeliberateMCPEffectStagedInIntegration
func TestV8LedgerHasNoClauseNotRun(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "milestone-g.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, bad := range []string{"not yet run", "Not yet run", "owned by the MCP task"} {
		if strings.Contains(doc, bad) {
			t.Errorf("the ledger still says %q", bad)
		}
	}
	for _, name := range []string{
		"`engine.TestDeliberateMCPIntegratorResultBindsCandidate`",
		"`engine.TestDeliberateMCPEffectStagedInIntegration`",
		"`engine.TestDeliberateMCPReviewerToolsByPhase`",
	} {
		if !strings.Contains(doc, name) {
			t.Errorf("the ledger does not name %s", name)
		}
	}
}
