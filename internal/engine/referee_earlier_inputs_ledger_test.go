package engine_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/selector"
)

// TestRefereeEarlierInputsLedger keeps
// docs/acceptance/v5-addendum-2-referee-earlier-inputs.md honest: it has a row
// for every line of section 5 of the addendum, quoting it, and every test it
// names exists.
func TestRefereeEarlierInputsLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v5-addendum-2-referee-earlier-inputs.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v5-addendum-2-referee-earlier-inputs.md"))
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
			t.Errorf("row %d does not quote section 5 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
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
	if len(lines) != 23 {
		t.Errorf("section 5 has %d lines, want 23", len(lines))
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}

// Section 5 says the selector's request and its template hash are unchanged.
// The selector's request is rendered from its own parameters alone: the
// earlier inputs a referee is shown, and the bound on them, reach neither the
// rendered request nor the template hash.
func TestRefereeEarlierInputsLeaveSelectorRequestUnchanged(t *testing.T) {
	render := func(bound *int) (selector.Messages, string) {
		t.Helper()
		roster, err := config.Load(filepath.Join("..", "config", "testdata", "selector.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if bound != nil {
			roster.Tools = &config.ToolsConfig{Referee: &config.RefereeConfig{EarlierInputsMaxBytes: bound}}
		}
		sel, ok := roster.SelectorConfig()
		if !ok {
			t.Fatal("no selector in the fixture roster")
		}
		var cands []selector.Candidate
		for _, c := range sel.Candidates {
			cands = append(cands, selector.Candidate{Name: c.Name, Mode: c.Mode, Description: c.Description})
		}
		msgs, err := selector.Render(selector.Params{Candidates: cands, Context: sel.Context, Input: []byte("an input"), Delimiter: "D"})
		if err != nil {
			t.Fatal(err)
		}
		return msgs, selector.TemplateHash()
	}
	baseMsgs, baseHash := render(nil)
	for _, n := range []int{1, 65536} {
		n := n
		msgs, hash := render(&n)
		if msgs != baseMsgs || hash != baseHash {
			t.Errorf("earlier_inputs_max_bytes = %d changed the selector's request or template hash", n)
		}
	}
}
