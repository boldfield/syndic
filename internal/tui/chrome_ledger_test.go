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

// TestChromeLedger keeps docs/acceptance/v6-addendum-6.md honest: it has a row for every
// line of section 5 of the addendum, quoting it, and every test it names exists.
func TestChromeLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v6-addendum-6.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v6-addendum-6-chrome-and-turn-rule.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 5. Acceptance"):]
	section = section[:strings.Index(section, "\n## 6.")]
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimPrefix(l, "- "))
		}
	}
	if len(lines) != 24 {
		t.Errorf("section 5 has %d lines, want 24", len(lines))
	}
	funcs := map[string]bool{}
	files, _ := filepath.Glob("*_test.go")
	for _, name := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
				funcs[fn.Name.Name] = true
			}
		}
	}
	ref := regexp.MustCompile("`internal/tui\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		cells := splitRow(line)
		if len(cells) != 2 || cells[0] == "Line" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(lines) && cells[0] != lines[rows] {
			t.Errorf("row %d does not quote section 5 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
		}
		rows++
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 {
			t.Errorf("row %s names no test", short(cells[0]))
		}
		for _, m := range found {
			if !funcs[m[1]] {
				t.Errorf("row %s: internal/tui has no test %s", short(cells[0]), m[1])
			}
		}
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}

// TestRunningTurnProgressLedger keeps docs/acceptance/v6-addendum-9.md honest: it has a row for
// every case of section 4 of the addendum, quoting it, and every test it names exists.
func TestRunningTurnProgressLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v6-addendum-9.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v6-addendum-9-running-turn-progress.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 4. Acceptance"):]
	section = section[:strings.Index(section, "\n## 5.")]
	numbered := regexp.MustCompile(`^\d+a?\. `)
	var cases []string
	for _, l := range strings.Split(section, "\n") {
		if numbered.MatchString(l) {
			cases = append(cases, numbered.ReplaceAllString(l, ""))
		}
	}
	if len(cases) != 23 {
		t.Errorf("section 4 has %d cases, want 23", len(cases))
	}
	funcs := map[string]bool{}
	files, _ := filepath.Glob("*_test.go")
	for _, name := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
				funcs[fn.Name.Name] = true
			}
		}
	}
	ref := regexp.MustCompile("`internal/tui\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		cells := splitRow(line)
		if len(cells) != 2 || cells[0] == "Case" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(cases) && cells[0] != cases[rows] {
			t.Errorf("row %d does not quote section 4 case %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], cases[rows])
		}
		rows++
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 {
			t.Errorf("row %s names no test", short(cells[0]))
		}
		for _, m := range found {
			if !funcs[m[1]] {
				t.Errorf("row %s: internal/tui has no test %s", short(cells[0]), m[1])
			}
		}
	}
	if rows != len(cases) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(cases))
	}
}

// TestOpeningLedger keeps docs/acceptance/v6-addendum-8.md honest: it has a row for every
// case of section 5 of the addendum, quoting it, and every test it names exists.
func TestOpeningLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v6-addendum-8.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v6-addendum-8-opening-a-conversation.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 5. Acceptance"):]
	section = section[:strings.Index(section, "\n## 6.")]
	numbered := regexp.MustCompile(`^\d+\. `)
	var cases []string
	for _, l := range strings.Split(section, "\n") {
		if numbered.MatchString(l) {
			cases = append(cases, numbered.ReplaceAllString(l, ""))
		}
	}
	if len(cases) != 15 {
		t.Errorf("section 5 has %d cases, want 15", len(cases))
	}
	funcs := map[string]bool{}
	files, _ := filepath.Glob("*_test.go")
	for _, name := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
				funcs[fn.Name.Name] = true
			}
		}
	}
	ref := regexp.MustCompile("`internal/tui\\.(Test[A-Za-z0-9_]+)`")
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		cells := splitRow(line)
		if len(cells) != 2 || cells[0] == "Case" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(cases) && cells[0] != cases[rows] {
			t.Errorf("row %d does not quote section 5 case %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], cases[rows])
		}
		rows++
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 {
			t.Errorf("row %s names no test", short(cells[0]))
		}
		for _, m := range found {
			if !funcs[m[1]] {
				t.Errorf("row %s: internal/tui has no test %s", short(cells[0]), m[1])
			}
		}
	}
	if rows != len(cases) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(cases))
	}
}
