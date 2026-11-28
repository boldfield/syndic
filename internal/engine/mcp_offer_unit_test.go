package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
)

// An annotation that disagrees with the operator's class warns and the class
// stands (v9 delta, section 2, "Classes").
func TestMCPAnnotationDisagreementWarnsAndClassStands(t *testing.T) {
	roster := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{
		"docs": {Transport: config.MCPTransportHTTP, Tools: map[string]string{
			"reads": config.MCPClassRead, "acts": config.MCPClassEffect, "agrees": config.MCPClassRead,
		}},
	}}}
	defs := map[string]string{
		"reads":  `{"name":"reads","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}}`,
		"acts":   `{"name":"acts","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}`,
		"agrees": `{"name":"agrees","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}`,
	}
	snap, _, err := mcp.Load(t.TempDir() + "/none.json")
	if err != nil {
		t.Fatal(err)
	}
	var raws []string
	for _, raw := range defs {
		d, err := mcp.BuildDefinition([]byte(raw), 0)
		if err != nil {
			t.Fatal(err)
		}
		if snap, err = snap.Set("docs", d); err != nil {
			t.Fatal(err)
		}
		raws = append(raws, raw)
	}
	listing, err := mcp.ListTools(func(string) (json.RawMessage, error) {
		return json.RawMessage(`{"tools":[` + strings.Join(raws, ",") + `]}`), nil
	}, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]mcpListResult{"docs": {listed: MCPListed{Listing: listing, Revision: "2026-07-28"}}}
	refs := allMCPTools(roster)
	mt := buildMCPTurn(roster, snap, "h", nil, results, refs, nil)
	if len(mt.warnings) != 2 {
		t.Fatalf("warnings = %q, want one for reads and one for acts", mt.warnings)
	}
	for tool, class := range map[string]string{"reads": config.MCPClassRead, "acts": config.MCPClassEffect, "agrees": config.MCPClassRead} {
		o, ok := mt.offered[mcp.Tool{Server: "docs", Tool: tool}]
		if !ok || o.class != class {
			t.Fatalf("%s: offered %v class %q, want offered under %q", tool, ok, o.class, class)
		}
	}
}

// An invalid pin file offers nothing, but its hash as read is still kept for
// the turn's record and the manifest (v9 delta, section 2, "Pins").
func TestMCPInvalidPinFileStillHashes(t *testing.T) {
	dir := t.TempDir()
	rosterPath := filepath.Join(dir, "roster.toml")
	data := []byte(`{"servers":{"docs":{"alpha":{"definition":"{}","sha256":"nope"}}}}`)
	if err := os.WriteFile(filepath.Join(dir, mcp.PinFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	roster := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{
		"docs": {Transport: config.MCPTransportHTTP, Tools: map[string]string{"alpha": config.MCPClassRead}},
	}}}
	snap, hash, err := readMCPPins(roster, rosterPath)
	if err == nil || snap != nil {
		t.Fatalf("readMCPPins = %v, %v, want an invalid pin file and no snapshot", snap, err)
	}
	sum := sha256.Sum256(data)
	if want := hex.EncodeToString(sum[:]); hash != want {
		t.Fatalf("hash = %q, want %q (the file's bytes as read)", hash, want)
	}
	mt := buildMCPTurn(roster, snap, hash, err, map[string]mcpListResult{"docs": {listed: MCPListed{Listing: &mcp.Listing{}, Revision: "2026-07-28"}}}, allMCPTools(roster), nil)
	if len(mt.off) != 1 || !strings.HasPrefix(mt.off[0].Reason, mcpOffPinFile) || mt.pinHash != hash {
		t.Fatalf("off = %+v pinHash=%q, want alpha off as %s with the hash kept", mt.off, mt.pinHash, mcpOffPinFile)
	}
}
