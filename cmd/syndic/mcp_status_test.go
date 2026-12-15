package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
)

// statusListing lists the named tools, each with the given description.
func statusListing(t *testing.T, descs map[string]string) *mcp.Listing {
	t.Helper()
	var tools []any
	for n, d := range descs {
		tools = append(tools, map[string]any{"name": n, "description": d, "inputSchema": map[string]any{"type": "object"}})
	}
	page, _ := json.Marshal(map[string]any{"tools": tools})
	ls, err := mcp.ListTools(func(string) (json.RawMessage, error) { return page, nil }, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

func statusBase(t *testing.T, servers map[string]map[string]string) *mcpTarget {
	t.Helper()
	m := map[string]config.MCPServer{}
	for n, tools := range servers {
		m[n] = config.MCPServer{Transport: "http", Tools: tools}
	}
	dir := t.TempDir()
	return &mcpTarget{
		roster:  &config.Roster{MCP: &config.MCPConfig{Servers: m}},
		pinPath: filepath.Join(dir, mcp.PinFileName),
	}
}

// statusPin records the pins of a listing for a server.
func statusPin(t *testing.T, base *mcpTarget, server string, ls *mcp.Listing) {
	t.Helper()
	snap, _, err := mcp.Load(base.pinPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, lt := range ls.Tools {
		if snap, err = snap.Set(server, lt.Definition); err != nil {
			t.Fatal(err)
		}
	}
	if err := snap.Save(base.pinPath); err != nil {
		t.Fatal(err)
	}
}

// statusLister replaces mcpLister and records the servers listed.
func statusLister(t *testing.T, results map[string]func() (*mcp.Listing, error)) *[]string {
	t.Helper()
	old := mcpLister
	t.Cleanup(func() { mcpLister = old })
	var called []string
	mcpLister = func(_ context.Context, tg *mcpTarget) (*mcp.Listing, error) {
		called = append(called, tg.name)
		return results[tg.name]()
	}
	return &called
}

// statusGuard records the pin file's bytes and the roster directory's files;
// the returned function fails the test if either changed.
func statusGuard(t *testing.T, base *mcpTarget) func() {
	t.Helper()
	dir := filepath.Dir(base.pinPath)
	names := func() string {
		entries, _ := os.ReadDir(dir)
		var n []string
		for _, e := range entries {
			n = append(n, e.Name())
		}
		return strings.Join(n, ",")
	}
	beforeBytes, beforeErr := os.ReadFile(base.pinPath)
	beforeNames := names()
	return func() {
		t.Helper()
		afterBytes, afterErr := os.ReadFile(base.pinPath)
		if (beforeErr == nil) != (afterErr == nil) || !bytes.Equal(beforeBytes, afterBytes) {
			t.Fatal("pin file changed")
		}
		if got := names(); got != beforeNames {
			t.Fatalf("roster directory files changed: %q -> %q", beforeNames, got)
		}
	}
}

func statusRun(t *testing.T, base *mcpTarget, names ...string) (int, string, string) {
	t.Helper()
	check := statusGuard(t, base)
	var out, errw bytes.Buffer
	code := runMCPStatus(context.Background(), base, names, &out, &errw)
	check()
	return code, out.String(), errw.String()
}

func fixed(ls *mcp.Listing) func() (*mcp.Listing, error) {
	return func() (*mcp.Listing, error) { return ls, nil }
}

func TestStatusEveryServerInOrderAllOK(t *testing.T) {
	base := statusBase(t, map[string]map[string]string{"zeta": {"a": "read"}, "alpha": {"a": "read"}})
	ls := statusListing(t, map[string]string{"a": "x", "extra": "y"})
	statusPin(t, base, "zeta", ls)
	statusPin(t, base, "alpha", ls)
	before, _ := os.ReadFile(base.pinPath)
	called := statusLister(t, map[string]func() (*mcp.Listing, error){"alpha": fixed(ls), "zeta": fixed(ls)})

	code, out, _ := statusRun(t, base)
	if code != 0 || strings.Join(*called, ",") != "alpha,zeta" {
		t.Fatalf("code=%d called=%v", code, *called)
	}
	want := "alpha: 2 listed, 1 in the roster, 1 ok\nzeta: 2 listed, 1 in the roster, 1 ok\n"
	if out != want {
		t.Fatalf("out=%q", out)
	}
	if after, _ := os.ReadFile(base.pinPath); !bytes.Equal(before, after) {
		t.Fatal("pin file changed")
	}
	entries, _ := os.ReadDir(filepath.Dir(base.pinPath))
	if len(entries) != 1 {
		t.Fatalf("files in roster directory: %v", entries)
	}
}

func TestStatusNamedServersInGivenOrderAndUnknownName(t *testing.T) {
	base := statusBase(t, map[string]map[string]string{"a": {"t": "read"}, "b": {"t": "read"}, "c": {"t": "read"}})
	ls := statusListing(t, map[string]string{"t": "x"})
	called := statusLister(t, map[string]func() (*mcp.Listing, error){"a": fixed(ls), "b": fixed(ls), "c": fixed(ls)})

	statusRun(t, base, "c", "a")
	if strings.Join(*called, ",") != "c,a" {
		t.Fatalf("called=%v", *called)
	}
	*called = nil
	code, out, errw := statusRun(t, base, "a", "nope")
	if code != 2 || len(*called) != 0 || out != "" || !strings.Contains(errw, `no mcp server "nope"`) {
		t.Fatalf("code=%d called=%v out=%q err=%q", code, *called, out, errw)
	}
}

func TestStatusNoServers(t *testing.T) {
	called := statusLister(t, nil)
	for _, base := range []*mcpTarget{
		statusBase(t, nil),
		{roster: &config.Roster{}, pinPath: filepath.Join(t.TempDir(), mcp.PinFileName)},
	} {
		code, out, _ := statusRun(t, base)
		if code != 0 || out != "no mcp servers in the roster\n" || len(*called) != 0 {
			t.Fatalf("code=%d out=%q", code, out)
		}
	}
}

func TestStatusEachStateCountedAndPinHint(t *testing.T) {
	base := statusBase(t, map[string]map[string]string{
		"aivo": {"ok": "read", "gone": "read", "nopin": "read", "changed": "read", "hidden": "read"},
	})
	pinned := statusListing(t, map[string]string{"ok": "1", "changed": "1"})
	statusPin(t, base, "aivo", pinned)
	before, _ := os.ReadFile(base.pinPath)

	listed := statusListing(t, map[string]string{"ok": "1", "changed": "2", "nopin": "1", "extra": "1"})
	// A tool listed without a definition: oversized under the bound.
	big := strings.Repeat("x", 200)
	page, _ := json.Marshal(map[string]any{"tools": []any{
		map[string]any{"name": "hidden", "description": big, "inputSchema": map[string]any{"type": "object"}},
	}})
	hid, err := mcp.ListTools(func(string) (json.RawMessage, error) { return page, nil }, mcp.ListOptions{MaxDefinitionBytes: 50})
	if err != nil {
		t.Fatal(err)
	}
	listed.Tools = append(listed.Tools, hid.Tools...)
	statusLister(t, map[string]func() (*mcp.Listing, error){"aivo": fixed(listed)})

	code, out, _ := statusRun(t, base, "aivo")
	want := "aivo: 5 listed, 5 in the roster, 1 ok, 1 absent_from_listing, 1 not_offered, 1 no_pin, 1 pin_mismatch\n" +
		"  changed: pin_mismatch\n  gone: absent_from_listing\n  hidden: not_offered: " + hid.Tools[0].NotOffered.Error() + "\n  nopin: no_pin\n" +
		"  run: syndic mcp pin aivo\n"
	if code != 1 || out != want {
		t.Fatalf("code=%d\n%s\nwant\n%s", code, out, want)
	}
	if after, _ := os.ReadFile(base.pinPath); !bytes.Equal(before, after) {
		t.Fatal("pin file changed")
	}
	if strings.Contains(out, big) || strings.Contains(out, "sha256") {
		t.Fatal("definition or pin printed")
	}
}

func TestStatusNoPinHintAbsentWithoutNoPinOrMismatch(t *testing.T) {
	base := statusBase(t, map[string]map[string]string{"s": {"gone": "read"}})
	statusLister(t, map[string]func() (*mcp.Listing, error){"s": fixed(statusListing(t, map[string]string{"x": "1"}))})
	code, out, _ := statusRun(t, base)
	if code != 1 || strings.Contains(out, "run:") || !strings.Contains(out, "1 absent_from_listing") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestStatusListingFailureDoesNotStopTheRest(t *testing.T) {
	base := statusBase(t, map[string]map[string]string{"a": {"t": "read"}, "b": {"t": "read"}})
	ls := statusListing(t, map[string]string{"t": "x"})
	statusPin(t, base, "b", ls)
	called := statusLister(t, map[string]func() (*mcp.Listing, error){
		"a": func() (*mcp.Listing, error) { return nil, errors.New("refused: no login") },
		"b": fixed(ls),
	})
	code, out, _ := statusRun(t, base)
	want := "a: listing_failed: refused: no login\nb: 1 listed, 1 in the roster, 1 ok\n"
	if code != 1 || out != want || len(*called) != 2 {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestStatusInvalidPinFile(t *testing.T) {
	base := statusBase(t, map[string]map[string]string{"a": {"t": "read", "u": "read"}, "b": {"t": "read"}})
	if err := os.WriteFile(base.pinPath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ls := statusListing(t, map[string]string{"t": "x", "u": "x"})
	called := statusLister(t, map[string]func() (*mcp.Listing, error){"a": fixed(ls), "b": fixed(ls)})
	code, out, errw := statusRun(t, base)
	if code != 1 || len(*called) != 2 || strings.Count(errw, "error:") != 1 {
		t.Fatalf("code=%d called=%v err=%q", code, *called, errw)
	}
	if !strings.Contains(out, "a: 2 listed, 2 in the roster, 0 ok, 2 pin_file_invalid") ||
		!strings.Contains(out, "b: 2 listed, 1 in the roster, 0 ok, 1 pin_file_invalid") {
		t.Fatalf("out=%s", out)
	}
	if got, _ := os.ReadFile(base.pinPath); string(got) != "not json" {
		t.Fatal("pin file changed")
	}
}

func TestStatusInterruptStops(t *testing.T) {
	base := statusBase(t, map[string]map[string]string{"a": {"t": "read"}, "b": {"t": "read"}})
	ctx, cancel := context.WithCancel(context.Background())
	old := mcpLister
	t.Cleanup(func() { mcpLister = old })
	var called []string
	mcpLister = func(_ context.Context, tg *mcpTarget) (*mcp.Listing, error) {
		called = append(called, tg.name)
		cancel()
		return nil, context.Canceled
	}
	check := statusGuard(t, base)
	var out, errw bytes.Buffer
	code := runMCPStatus(ctx, base, nil, &out, &errw)
	check()
	if code != 1 || len(called) != 1 {
		t.Fatalf("code=%d called=%v", code, called)
	}
}

func TestStatusCountsAddUp(t *testing.T) {
	tools := map[string]string{"a": "read", "b": "read", "c": "read"}
	ls := statusListing(t, map[string]string{"a": "1", "b": "1", "z": "1"})
	states := classifyMCPTools("s", tools, ls, nil, &mcp.Snapshot{})
	if len(states) != len(tools) {
		t.Fatalf("states=%v", states)
	}
	var buf bytes.Buffer
	writeMCPStatus(&buf, "s", ls, nil, states)
	if !strings.HasPrefix(buf.String(), "s: 3 listed, 3 in the roster, 0 ok, 1 absent_from_listing, 2 no_pin\n") {
		t.Fatal(buf.String())
	}
}
