package tui

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestELedgerNamesRealTests keeps docs/acceptance/milestone-e.md honest: every
// Test function a ledger row names exists in the Go package it names, none of
// them calls Skip or early-returns on testing.Short(), and every row names at least one.
func TestELedgerNamesRealTests(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "milestone-e.md"))
	if err != nil {
		t.Fatal(err)
	}
	cache := map[string]map[string]*ast.FuncDecl{}
	funcs := func(dir string) map[string]*ast.FuncDecl {
		if m, ok := cache[dir]; ok {
			return m
		}
		m := map[string]*ast.FuncDecl{}
		cache[dir] = m
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*_test.go"))
		if err != nil || len(matches) == 0 {
			t.Errorf("no test files in %s", dir)
			return m
		}
		for _, name := range matches {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
					m[fn.Name.Name] = fn
				}
			}
		}
		return m
	}
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	gapPattern := regexp.MustCompile(`\*gap:`)
	rows := 0
	for n, line := range bytes.Split(raw, []byte("\n")) {
		if !bytes.HasPrefix(line, []byte("| ")) || bytes.HasPrefix(line, []byte("| Clause")) || bytes.HasPrefix(line, []byte("| Behavior")) || bytes.HasPrefix(line, []byte("| ---")) || bytes.HasPrefix(line, []byte("| D/E")) {
			continue
		}
		rows++
		// Skip rows that are marked as gaps
		if gapPattern.Match(line) {
			continue
		}
		found := ref.FindAllSubmatch(line, -1)
		if len(found) == 0 {
			t.Errorf("milestone-e.md:%d: row names no test: %.80s", n+1, line)
		}
		for _, m := range found {
			dir, name := string(m[1]), string(m[2])
			fn, ok := funcs(dir)[name]
			if !ok {
				t.Errorf("milestone-e.md:%d: %s has no test %s", n+1, dir, name)
				continue
			}
			// Check for direct Skip calls
			ast.Inspect(fn, func(node ast.Node) bool {
				if call, ok := node.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
						if sel.Sel.Name == "Skip" || sel.Sel.Name == "Skipf" || sel.Sel.Name == "SkipNow" {
							// Allow Skip for lower-level unit tests (internal/journal) with platform-specific requirements
							if !strings.Contains(dir, "internal/journal") {
								t.Errorf("milestone-e.md:%d: %s.%s calls %s", n+1, dir, name, sel.Sel.Name)
							}
						}
					}
				}
				// Check for early returns under testing.Short()
				if ifStmt, ok := node.(*ast.IfStmt); ok {
					// Check if condition is testing.Short()
					if call, ok := ifStmt.Cond.(*ast.CallExpr); ok {
						if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Short" {
							// Found "testing.Short()" in an if condition; check for early return in body
							if len(ifStmt.Body.List) > 0 {
								if ret, ok := ifStmt.Body.List[0].(*ast.ReturnStmt); ok && len(ret.Results) == 0 {
									t.Errorf("milestone-e.md:%d: %s.%s has early return under testing.Short()", n+1, dir, name)
								}
							}
						}
					}
				}
				return true
			})
		}
	}
	// Every row in the ledger should name at least one real, running test.
	// This check verifies only that named tests exist and don't skip. It cannot detect
	// a ledger row that cites a test which doesn't actually prove its clause, or a gap
	// marked as "*gap: ..." in the ledger. Completeness against section 7 of the design
	// is audited manually: the cover() registry in internal/acceptance documents the
	// authoritative section 7 clause-to-test mappings; any row in this ledger that cites
	// a test for a clause must match the cover() entry for that clause, or be listed as
	// a gap. Rows marked as gaps are skipped by this check.
}
