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

// TestV25MessagesDialectLedger keeps docs/acceptance/v25-messages-dialect-and-prompt-cache.md
// honest: it has a row for every clause of section 9 of the delta, quoting it, and every test it
// names exists. Section 9 is prose; its clauses are its paragraphs cut after each ";" and each
// sentence end, less the two opening sentences that govern the whole section.
func TestV25MessagesDialectLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v25-messages-dialect-and-prompt-cache.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v25-delta-messages-dialect-and-prompt-cache.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 9. Acceptance"):]
	section = section[:strings.Index(section, "\n## 10.")]
	paragraphs := strings.Split(section, "\n\n")[1:]
	cut := regexp.MustCompile(`([;.]) `)
	var clauses []string
	for _, p := range paragraphs {
		p = strings.ReplaceAll(strings.TrimSpace(p), "\n", " ")
		for _, c := range strings.Split(cut.ReplaceAllString(p, "$1\x00"), "\x00") {
			if c != "" {
				clauses = append(clauses, c)
			}
		}
	}
	const opening = 2
	if len(clauses) < opening {
		t.Fatalf("section 9 has %d clauses", len(clauses))
	}
	clauses = clauses[opening:]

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
		if len(cells) != 2 || cells[0] == "Clause" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		quote := strings.ReplaceAll(cells[0], `\|`, "|")
		if rows < len(clauses) && quote != clauses[rows] {
			t.Errorf("row %d does not quote section 9 clause %d verbatim:\n got %q\nwant %q", rows+1, rows+1, quote, clauses[rows])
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
	if len(clauses) != 86 {
		t.Errorf("section 9 has %d clauses, want 86", len(clauses))
	}
	if rows != len(clauses) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(clauses))
	}
}
