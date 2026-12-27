package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// v13LedgerLines is the number of acceptance lines in section 10 of the v13
// delta.
const v13LedgerLines = 31

// TestV13LedgerNamesExist keeps docs/acceptance/v13-tools-by-index.md honest:
// it has one row for every acceptance line of section 10 of the v13 delta, in
// order, quoting the line verbatim, and every test the ledger names, in a row
// or anywhere else, exists as a top-level test function in the directory it
// names.
func TestV13LedgerNamesExist(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v13-delta-deferred-tools.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 10. Acceptance"):]
	section = section[:strings.Index(section, "\n## 11.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
	}
	if len(lines) != v13LedgerLines {
		t.Fatalf("section 10 has %d lines, want %d: the ledger must be revised with it", len(lines), v13LedgerLines)
	}

	ledger, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v13-tools-by-index.md"))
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
			t.Errorf("row %d does not quote line %d of section 10 verbatim:\n got %q\nwant %q", rows, rows, cells[0], lines[rows-1])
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
	// Every test the ledger names anywhere, in its paragraphs and in the
	// table of outcomes as in the rows, exists.
	for _, m := range ref.FindAllStringSubmatch(string(ledger), -1) {
		dir := m[1]
		if cache[dir] == nil {
			cache[dir] = v16TestFuncs(t, filepath.Join(root, filepath.FromSlash(dir)))
		}
		if !cache[dir][m[2]] {
			t.Errorf("the ledger names %s.%s, which does not exist", dir, m[2])
		}
	}
}
