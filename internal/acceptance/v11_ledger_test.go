package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// v11LedgerLines is the number of acceptance lines in section 9 of the v11
// delta.
const v11LedgerLines = 33

// TestV11LedgerNamesExist keeps docs/acceptance/v11-mode-selection.md honest:
// it has one row for every acceptance line of section 9 of the v11 delta, in
// order, quoting the line verbatim, and every test a row names exists as a
// top-level test function in the directory it names.
func TestV11LedgerNamesExist(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v11-delta-mode-selection.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 9. Acceptance"):]
	section = section[:strings.Index(section, "\n## 10.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
	}
	if len(lines) != v11LedgerLines {
		t.Fatalf("section 9 has %d lines, want %d: the ledger must be revised with it", len(lines), v11LedgerLines)
	}

	ledger, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v11-mode-selection.md"))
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
			t.Errorf("row %d does not quote line %d of section 9 verbatim:\n got %q\nwant %q", rows, rows, cells[0], lines[rows-1])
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
