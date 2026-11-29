package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
)

func listingOf(t *testing.T, desc string) *mcp.Listing {
	t.Helper()
	tool := map[string]any{
		"name": "search", "description": desc,
		"inputSchema": map[string]any{"type": "object"},
		"annotations": map[string]any{"readOnlyHint": true},
	}
	page, _ := json.Marshal(map[string]any{"tools": []any{tool}})
	ls, err := mcp.ListTools(func(string) (json.RawMessage, error) { return page, nil }, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

func pinTarget(t *testing.T) *mcpTarget {
	return &mcpTarget{
		name:    "docs",
		srv:     config.MCPServer{Transport: "http", Tools: map[string]string{"search": "read", "gone": "read"}},
		pinPath: filepath.Join(t.TempDir(), mcp.PinFileName),
	}
}

func pinRun(t *testing.T, tg *mcpTarget, ls *mcp.Listing, answer string) (int, string) {
	var out, errw bytes.Buffer
	code := runPin(tg, ls, bufio.NewReader(strings.NewReader(answer)), &out, &errw)
	return code, out.String() + errw.String()
}

func TestPinRecordsAndReportsMissing(t *testing.T) {
	tg := pinTarget(t)
	code, out := pinRun(t, tg, listingOf(t, "one"), "")
	if code != 1 || !strings.Contains(out, "gone: not in the server's listing") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	snap, _, err := mcp.Load(tg.pinPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := snap.Lookup("docs", "search"); !ok {
		t.Fatal("search not pinned")
	}
}

func TestPinDifferentShowsDiffAndChangesNothingWithoutConfirmation(t *testing.T) {
	tg := pinTarget(t)
	pinRun(t, tg, listingOf(t, "one"), "")
	before, _ := os.ReadFile(tg.pinPath)

	for _, answer := range []string{"", "n\n", "\n"} {
		_, out := pinRun(t, tg, listingOf(t, "two"), answer)
		if !strings.Contains(out, `-   "description": "one"`) || !strings.Contains(out, `+   "description": "two"`) {
			t.Fatalf("no diff shown: %s", out)
		}
		after, _ := os.ReadFile(tg.pinPath)
		if !bytes.Equal(before, after) {
			t.Fatalf("pin file changed without confirmation (answer %q)", answer)
		}
	}

	pinRun(t, tg, listingOf(t, "two"), "y\n")
	after, _ := os.ReadFile(tg.pinPath)
	if bytes.Equal(before, after) || !strings.Contains(string(after), "two") {
		t.Fatal("pin not replaced after confirmation")
	}
}

func TestInspectListsDefinitionAndAnnotations(t *testing.T) {
	tg := pinTarget(t)
	var out bytes.Buffer
	writeInspect(&out, tg, listingOf(t, "one"))
	for _, want := range []string{"search [read]", "readOnlyHint", `"description":"one"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
}
