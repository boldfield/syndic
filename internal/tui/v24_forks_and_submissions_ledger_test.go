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

// TestV24ForksAndSubmissionsLedger keeps docs/acceptance/v24-forks-and-submissions.md honest: it
// has a row for every case of section 6 of the delta, quoting it, and every
// test it names exists.
func TestV24ForksAndSubmissionsLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v24-forks-and-submissions.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v24-delta-forks-and-submissions.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 6. Acceptance"):]
	section = section[:strings.Index(section, "\n## 7.")]
	caseLine := regexp.MustCompile(`^[0-9]+[ab]?\. `)
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if caseLine.MatchString(l) {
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
		if len(cells) != 2 || cells[0] == "Case" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(lines) && cells[0] != lines[rows] {
			t.Errorf("row %d does not quote section 6 case %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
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
	if len(lines) != 30 {
		t.Errorf("section 6 has %d cases, want 30", len(lines))
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}

// TestV26ConversationSandboxLedger keeps docs/acceptance/v26-conversation-sandbox.md
// honest: it has a row for every line of section 10 of the delta, quoting it,
// every row names the tests that prove it as package.TestName, a clause no
// test covers is written after "Open:", and every named test exists.
func TestV26ConversationSandboxLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v26-conversation-sandbox.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v26-delta-conversation-sandbox.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 10. Acceptance"):]
	section = section[:strings.Index(section, "\n## 11.")]
	caseLine := regexp.MustCompile(`^[0-9]+[a-d]?\. `)
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if caseLine.MatchString(l) {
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

	span := regexp.MustCompile("`[^`]*`")
	ref := regexp.MustCompile(`^((?:cmd|internal)/[A-Za-z0-9_/]+)\.(Test[A-Za-z0-9_]+)$`)
	// The clauses task CS-21 owns stay open until it proves them.
	mustBeOpen := map[string]bool{"4": true, "11": true, "23": true}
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
			t.Errorf("row %d does not quote section 10 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
		}
		rows++
		tests, open, hasOpen := strings.Cut(cells[1], " Open: ")
		if hasOpen && strings.TrimSpace(open) == "" {
			t.Errorf("row %d: Open: says nothing", rows)
		}
		if rows <= len(lines) && mustBeOpen[strings.TrimSuffix(strings.Fields(lines[rows-1])[0], ".")] && !hasOpen {
			t.Errorf("row %d (%s) must stay open: task CS-21 owns the clause", rows, strings.Fields(lines[rows-1])[0])
		}
		spans := span.FindAllString(tests, -1)
		if rest := strings.ReplaceAll(span.ReplaceAllString(tests, ""), "; ", ""); rest != "" {
			t.Errorf("row %d: the tests cell holds text outside backticked references: %q", rows, rest)
		}
		if len(spans) == 0 {
			t.Errorf("row %d names no test", rows)
		}
		for _, sp := range spans {
			m := ref.FindStringSubmatch(strings.Trim(sp, "`"))
			if m == nil {
				t.Errorf("row %d: %s is not a package.TestName reference", rows, sp)
				continue
			}
			if !funcs(m[1])[m[2]] {
				t.Errorf("row %d: %s has no test %s", rows, m[1], m[2])
			}
		}
	}
	if len(lines) != 40 {
		t.Errorf("section 10 has %d lines, want 40", len(lines))
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}

// TestV27CanaryPublicLedger keeps docs/acceptance/v27-canary-public.md honest: it
// has a row for every line of section 9 of the delta, quoting it, and every
// test it names exists.
func TestV27CanaryPublicLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v27-canary-public.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v27-delta-canary-public.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 9. Acceptance"):]
	section = section[:strings.Index(section, "\n## 10.")]
	caseLine := regexp.MustCompile(`^[0-9]+[a-z]?\. `)
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if caseLine.MatchString(l) {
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

	span := regexp.MustCompile("`[^`]*`")
	ref := regexp.MustCompile(`^((?:cmd|internal)/[A-Za-z0-9_/]+)\.(Test[A-Za-z0-9_]+)$`)
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ")
		if len(cells) != 2 || cells[0] == "Case" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(lines) && cells[0] != lines[rows] {
			t.Errorf("row %d does not quote section 9 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
		}
		rows++
		spans := span.FindAllString(cells[1], -1)
		if rest := strings.ReplaceAll(span.ReplaceAllString(cells[1], ""), "; ", ""); rest != "" {
			t.Errorf("row %d: the tests cell holds text outside backticked references: %q", rows, rest)
		}
		if len(spans) == 0 {
			t.Errorf("row %d names no test", rows)
		}
		for _, sp := range spans {
			m := ref.FindStringSubmatch(strings.Trim(sp, "`"))
			if m == nil {
				t.Errorf("row %d: %s is not a package.TestName reference", rows, sp)
				continue
			}
			if !funcs(m[1])[m[2]] {
				t.Errorf("row %d: %s has no test %s", rows, m[1], m[2])
			}
		}
	}
	if len(lines) != 36 {
		t.Errorf("section 9 has %d lines, want 36", len(lines))
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}

// TestV28SubmitTipLedger keeps docs/acceptance/v28-submit-tip.md honest: it
// has a row for every line of section 5 of the delta, quoting it, and every
// test it names exists.
func TestV28SubmitTipLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v28-submit-tip.md"))
	if err != nil {
		t.Fatal(err)
	}
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v28-delta-submit-tip.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(design)[strings.Index(string(design), "## 5. Acceptance"):]
	section = section[:strings.Index(section, "\n## 6.")]
	caseLine := regexp.MustCompile(`^[0-9]+\. `)
	var lines []string
	for _, l := range strings.Split(section, "\n") {
		if caseLine.MatchString(l) {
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

	span := regexp.MustCompile("`[^`]*`")
	ref := regexp.MustCompile(`^((?:cmd|internal)/[A-Za-z0-9_/]+)\.(Test[A-Za-z0-9_]+)$`)
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ")
		if len(cells) != 2 || cells[0] == "Case" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		if rows < len(lines) && cells[0] != lines[rows] {
			t.Errorf("row %d does not quote section 5 line %d verbatim:\n got %q\nwant %q", rows+1, rows+1, cells[0], lines[rows])
		}
		rows++
		spans := span.FindAllString(cells[1], -1)
		if rest := strings.ReplaceAll(span.ReplaceAllString(cells[1], ""), "; ", ""); rest != "" {
			t.Errorf("row %d: the tests cell holds text outside backticked references: %q", rows, rest)
		}
		if len(spans) == 0 {
			t.Errorf("row %d names no test", rows)
		}
		for _, sp := range spans {
			m := ref.FindStringSubmatch(strings.Trim(sp, "`"))
			if m == nil {
				t.Errorf("row %d: %s is not a package.TestName reference", rows, sp)
				continue
			}
			if !funcs(m[1])[m[2]] {
				t.Errorf("row %d: %s has no test %s", rows, m[1], m[2])
			}
		}
	}
	if len(lines) != 18 {
		t.Errorf("section 5 has %d lines, want 18", len(lines))
	}
	if rows != len(lines) {
		t.Errorf("the ledger has %d rows, want %d", rows, len(lines))
	}
}
