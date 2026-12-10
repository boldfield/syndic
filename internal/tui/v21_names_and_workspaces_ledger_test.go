package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestV21NamesAndWorkspacesLedger keeps docs/acceptance/v21-names-and-workspaces.md honest: it
// has a row for every line of section 6 of the delta, quoting it, and every
// test it names exists.
func TestV21NamesAndWorkspacesLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v21-names-and-workspaces.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v21-delta-names-and-workspaces.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 6. Acceptance"):]
	section = section[:strings.Index(section, "\n## 7.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		} else if strings.HasPrefix(l, "`syndic conversations` prints") {
			lines = append(lines, l)
		}
	}

	cache := map[string]map[string]bool{}
	funcs := func(dir string) map[string]bool {
		if m, ok := cache[dir]; ok {
			return m
		}
		m := map[string]bool{}
		cache[dir] = m
		files, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*_test.go"))
		if len(files) == 0 {
			t.Errorf("no test files in %s", dir)
		}
		for _, name := range files {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
					m[fn.Name.Name] = true
				}
			}
		}
		return m
	}

	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ")
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(lines) && cells[0] != lines[rows] {
			t.Errorf("row %d does not quote section 6 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
		}
		rows++
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 {
			t.Errorf("row %d names no test", rows)
		}
		for _, m := range found {
			if !funcs(m[1])[m[2]] {
				t.Errorf("row %d: %s has no test %s", rows, m[1], m[2])
			}
		}
	}
	if len(lines) != 73 {
		t.Errorf("section 6 has %d lines, want 73", len(lines))
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}
