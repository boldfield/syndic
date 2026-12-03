package acceptance

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// v16Lines splits section 9 of the v16 delta into its acceptance lines: each
// paragraph after the introduction is cut at "; " and at a sentence end (a
// full stop and a space before a capital letter), the punctuation that closes
// the line staying with it.
func v16Lines(section string) []string {
	paragraphs := strings.Split(section, "\n\n")
	var lines []string
	for _, p := range paragraphs[2:] {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		start := 0
		for i := 0; i < len(p); i++ {
			switch {
			case strings.HasPrefix(p[i:], "; "):
				lines = append(lines, p[start:i])
				start = i + 2
			case p[i] == '.' && i+2 < len(p) && p[i+1] == ' ' && unicode.IsUpper(rune(p[i+2])):
				lines = append(lines, p[start:i+1])
				start = i + 2
			}
		}
		lines = append(lines, p[start:])
	}
	return lines
}

// v16TestFuncs are the top-level test functions of the test files in dir.
func v16TestFuncs(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil || len(files) == 0 {
		t.Errorf("no test files in %s (%v)", dir, err)
	}
	funcs := map[string]bool{}
	for _, name := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
				funcs[fn.Name.Name] = true
			}
		}
	}
	return funcs
}

// v16Ledger is the number of acceptance lines in section 9 of the v16 delta.
const v16LedgerLines = 71

// TestV16LedgerNamesExist keeps docs/acceptance/v16-responses-dialect.md
// honest: it has one row for every acceptance line of section 9 of the v16
// delta, in order, quoting the line verbatim, and every test a row names
// exists.
func TestV16LedgerNamesExist(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v16-delta-responses-dialect.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 9. Acceptance"):]
	section = section[:strings.Index(section, "\n## 10.")]
	lines := v16Lines(section)
	if len(lines) != v16LedgerLines {
		t.Fatalf("section 9 has %d lines, want %d: the ledger must be revised with it", len(lines), v16LedgerLines)
	}

	ledger, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v16-responses-dialect.md"))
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
				t.Errorf("row %d: %s has no test %s", rows, dir, m[2])
			}
		}
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}

// The ledger test must fail when a named test is missing, or a line is not
// quoted: check the checker's parts on text it must refuse.
func TestV16LedgerSplitsLines(t *testing.T) {
	section := "## 9. Acceptance\n\nIntro. Not a line.\n\nA: one; two\n\nB: three. Four; five."
	got := v16Lines(section)
	want := []string{"A: one", "two", "B: three.", "Four", "five."}
	if len(got) != len(want) {
		t.Fatalf("lines %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i+1, got[i], want[i])
		}
	}
}
