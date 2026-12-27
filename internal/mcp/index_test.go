package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/transport"
)

func defWith(t *testing.T, desc string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"description": desc, "inputSchema": map[string]any{}, "name": "t"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestIndexLinesFormAndOrder(t *testing.T) {
	lines, err := IndexLines([]DeferredTool{
		{"b", "z", "effect", defWith(t, "Zed")},
		{"a", "y", "read", defWith(t, "")},
		{"a", "B", "read", defWith(t, "Bee")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a/B read: Bee", "a/y read: ", "b/z effect: Zed"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", lines)
	}
}

func TestSummaryLineFeedControlAndCut(t *testing.T) {
	for name, def := range map[string][]byte{
		"literal":  defWith(t, "first\x01line\x7f!\nsecond"),
		"escapes":  []byte(`{"description":"first\u0001line\u007f!\nsecond","inputSchema":{},"name":"t"}`),
		"escapedN": []byte(`{"description":"first\u0001line\u007f!\u000asecond","inputSchema":{},"name":"t"}`),
	} {
		got, err := Summary(def, nil)
		if err != nil || got != "first line !" {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
	// A multi-byte character straddles byte 160: the cut falls before it.
	long := strings.Repeat("a", 159) + "é" + "tail"
	for name, def := range map[string][]byte{
		"literal": defWith(t, long),
		"escapes": []byte(`{"description":"` + strings.Repeat("a", 159) + `\u00e9tail","inputSchema":{},"name":"t"}`),
	} {
		got, _ := Summary(def, nil)
		if got != strings.Repeat("a", 159) {
			t.Fatalf("%s: len %d", name, len(got))
		}
	}
	exact := strings.Repeat("a", 158) + "é"
	if got, _ := Summary(defWith(t, exact+"x"), nil); got != exact || len(got) != 160 {
		t.Fatalf("exact cut: %d", len(got))
	}
	// Exactly 160 bytes is not more than 160: the description is whole. One
	// byte more is cut to 160.
	whole := strings.Repeat("a", 160)
	if got, err := Summary(defWith(t, whole), nil); err != nil || got != whole {
		t.Fatalf("160 bytes: %q (%d) %v", got, len(got), err)
	}
	if got, _ := Summary(defWith(t, whole+"b"), nil); got != whole {
		t.Fatalf("161 bytes: len %d", len(got))
	}
}

func TestSummaryScrubBeforeCut(t *testing.T) {
	secret := "SECRETVALUE-0123456789"
	l := NewScrubList()
	l.Add(secret)
	desc := strings.Repeat("a", 150) + secret + " rest"
	got, err := Summary(defWith(t, desc), l)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "SECRET") || strings.Contains(got, "0123") {
		t.Fatalf("part of the value survives: %q", got)
	}
	// Scrubbed before the cut: the marker takes the value's place and is
	// itself cut at the 160th byte, so the summary is the 150 bytes before
	// the value and the marker's first ten.
	if want := strings.Repeat("a", 150) + transport.ScrubMarker[:10]; got != want || len(got) != 160 {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A value split by a line feed is still scrubbed whole.
	l.Add("AAAA\nBBBB")
	got, _ = Summary(defWith(t, "x AAAA\nBBBB y"), l)
	if strings.Contains(got, "AAAA") {
		t.Fatalf("got %q", got)
	}
}

func TestMappingByIndexRoundTrip(t *testing.T) {
	tools := []Tool{{"b", "t"}, {"a", "x"}, {"a", "y"}}
	plain, _ := BuildMapping(tools)
	m, err := BuildMappingDeferred(tools, map[Tool]bool{{"a", "y"}: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range m.Entries {
		if e.Name != plain.Entries[i].Name || e.ByIndex != (e.Tool == "y") {
			t.Fatalf("entry %d: %+v", i, e)
		}
	}
	data, _ := m.Serialize()
	back, err := ParseMapping(data)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := back.Serialize()
	if !bytes.Equal(data, again) || !back.Entries[1].ByIndex || back.Entries[0].ByIndex {
		t.Fatalf("round trip: %s", data)
	}
	if _, err := BuildMappingDeferred(tools, map[Tool]bool{{"a", "nope"}: true}); err == nil {
		t.Fatal("deferred tool outside the mapping accepted")
	}
}

func TestMappingWithoutDeferredIsUnchanged(t *testing.T) {
	m, _ := BuildMapping([]Tool{{"a", "x"}})
	data, _ := m.Serialize()
	if string(data) != `[{"name":"mcp_0_x","server":"a","tool":"x"}]` {
		t.Fatalf("%s", data)
	}
}

func TestAdvertisedExcludesDeferred(t *testing.T) {
	m, _ := BuildMappingDeferred([]Tool{{"a", "x"}, {"a", "y"}}, map[Tool]bool{{"a", "y"}: true})
	if got, ok := m.Advertised("mcp_0_x"); !ok || got != (Tool{"a", "x"}) {
		t.Fatal("direct tool not advertised")
	}
	if _, ok := m.Advertised("mcp_1_y"); ok {
		t.Fatal("deferred tool advertised")
	}
	if _, ok := m.Lookup("mcp_1_y"); !ok {
		t.Fatal("record lost the deferred tool")
	}
}
