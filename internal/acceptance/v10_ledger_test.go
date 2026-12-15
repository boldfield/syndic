package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// v10LedgerLines is the number of acceptance lines in section 11 of the v10
// delta: A1 to A81, A37a and A64a.
const v10LedgerLines = 83

// TestV10LedgerNamesExist keeps docs/acceptance/v10-failure-handling.md
// honest: it has one row for every acceptance line of section 11 of the v10
// delta, in order, quoting the line verbatim, and every test a row names
// exists as a top-level test function in the directory it names.
func TestV10LedgerNamesExist(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v10-delta-failure-handling.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 11. Acceptance"):]
	section = section[:strings.Index(section, "\n## 12.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- A") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
	}
	if len(lines) != v10LedgerLines {
		t.Fatalf("section 11 has %d lines, want %d: the ledger must be revised with it", len(lines), v10LedgerLines)
	}

	ledger, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v10-failure-handling.md"))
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
			t.Errorf("row %d does not quote line %d of section 11 verbatim:\n got %q\nwant %q", rows, rows, cells[0], lines[rows-1])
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
