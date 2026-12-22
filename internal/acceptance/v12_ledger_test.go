package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// v12LedgerLines is the number of acceptance lines in section 8 of the v12
// delta; the ledger adds one row for the first line of section 7.
const v12LedgerLines = 45

// TestV12ReloadLedger keeps docs/acceptance/v12-reload.md honest: it has one
// row for every acceptance line of section 8 of the v12 delta, in order,
// quoting the line verbatim, then one for the first line of section 7, and
// every test a row names exists as a top-level test function in the directory
// it names.
func TestV12ReloadLedger(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v12-delta-reload.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(design)
	section := func(from, to string) []string {
		s := text[strings.Index(text, from):]
		s = s[:strings.Index(s, to)]
		var lines []string
		for _, l := range strings.Split(s, "\n") {
			if strings.HasPrefix(l, "- ") {
				lines = append(lines, strings.TrimPrefix(l, "- "))
			}
		}
		return lines
	}
	lines := section("## 8. Acceptance", "\n## 9.")
	if len(lines) != v12LedgerLines {
		t.Fatalf("section 8 has %d lines, want %d: the ledger must be revised with it", len(lines), v12LedgerLines)
	}
	lines = append(lines, section("## 7. What this delta does not add", "\n## 8.")[0])

	ledger, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v12-reload.md"))
	if err != nil {
		t.Fatal(err)
	}
	cache := map[string]map[string]bool{}
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(ledger), "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ")
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		rows++
		if rows <= len(lines) && cells[0] != lines[rows-1] {
			t.Errorf("row %d does not quote line %d verbatim:\n got %q\nwant %q", rows, rows, cells[0], lines[rows-1])
		}
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 {
			t.Errorf("row %d names no test", rows)
		}
		for _, m := range found {
			dir := m[1]
			if cache[dir] == nil {
				cache[dir] = v16TestFuncs(t, filepath.Join(root, filepath.FromSlash(dir)))
			}
			if !cache[dir][m[2]] {
				t.Errorf("row %d names %s.%s, which does not exist", rows, dir, m[2])
			}
		}
	}
	if rows != len(lines) {
		t.Errorf("ledger has %d rows, want %d", rows, len(lines))
	}
}
