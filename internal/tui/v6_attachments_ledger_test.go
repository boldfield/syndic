package tui

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestV6AttachmentsLedger keeps docs/acceptance/v6-attachments.md honest the
// way TestV6PresentationLedger keeps its sibling: the design file is the
// ratified one, every row names an implementation `file.go:Symbol` declared in
// non-test code and tests that exist, and no named test (or same-package test
// helper it calls) skips or returns early under testing.Short(). Whether a test
// proves its clause is a review judgement the ledger records.
func TestV6AttachmentsLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "v6-attachments.md"))
	if err != nil {
		t.Fatal(err)
	}
	ledger := string(raw)
	design, err := os.ReadFile(filepath.Join(root, "docs", "design", "v6-delta-tui-presentation.md"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(design); hex.EncodeToString(sum[:]) != v6DesignSHA256 {
		t.Errorf("design file SHA-256 = %x, the ledger is for %s", sum, v6DesignSHA256)
	}
	if !strings.Contains(ledger, v6DesignSHA256) {
		t.Errorf("the ledger does not state the design SHA-256 %s", v6DesignSHA256)
	}

	type pkg struct {
		decls map[string]map[string]bool
		tests map[string]*ast.FuncDecl
	}
	pkgs := map[string]*pkg{}
	load := func(dir string) *pkg {
		if p, ok := pkgs[dir]; ok {
			return p
		}
		p := &pkg{decls: map[string]map[string]bool{}, tests: map[string]*ast.FuncDecl{}}
		pkgs[dir] = p
		files, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.go"))
		if len(files) == 0 {
			t.Errorf("no Go files in %s", dir)
		}
		for _, name := range files {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			isTest := strings.HasSuffix(name, "_test.go")
			set := map[string]bool{}
			if !isTest {
				p.decls[filepath.Base(name)] = set
			}
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					switch {
					case isTest && d.Recv == nil:
						p.tests[d.Name.Name] = d
					case isTest:
					case d.Recv == nil || len(d.Recv.List) == 0:
						set[d.Name.Name] = true
					default:
						set[receiverName(d.Recv.List[0].Type)+"."+d.Name.Name] = true
					}
				case *ast.GenDecl:
					if isTest {
						continue
					}
					for _, s := range d.Specs {
						switch s := s.(type) {
						case *ast.TypeSpec:
							set[s.Name.Name] = true
						case *ast.ValueSpec:
							for _, n := range s.Names {
								set[n.Name] = true
							}
						}
					}
				}
			}
		}
		return p
	}

	implRef := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)/([a-z0-9_]+\\.go):([A-Za-z_][A-Za-z0-9_.]*)`")
	testRef := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	checked := map[string]bool{}
	rows := 0
	for _, line := range strings.Split(ledger, "\n") {
		cells := splitRow(line)
		if len(cells) != 3 || cells[0] == "Clause" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		rows++
		where := "row " + short(cells[0])
		impls, tests := implRef.FindAllStringSubmatch(cells[1], -1), testRef.FindAllStringSubmatch(cells[2], -1)
		if len(impls) == 0 || len(tests) == 0 {
			t.Errorf("%s: needs an implementation file:Symbol and a test", where)
		}
		if n := strings.Count(cells[1], "`") / 2; n != len(impls) {
			t.Errorf("%s: an implementation reference is not file.go:Symbol", where)
		}
		if n := strings.Count(cells[2], "`") / 2; n != len(tests) {
			t.Errorf("%s: a test reference is not package.TestName", where)
		}
		for _, m := range impls {
			set, ok := load(m[1]).decls[m[2]]
			if !ok {
				t.Errorf("%s: %s/%s is not a non-test file", where, m[1], m[2])
			} else if !set[m[3]] {
				t.Errorf("%s: %s/%s declares no %s", where, m[1], m[2], m[3])
			}
		}
		for _, m := range tests {
			key := m[1] + "." + m[2]
			if checked[key] {
				continue
			}
			checked[key] = true
			p := load(m[1])
			fn, ok := p.tests[m[2]]
			if !ok {
				t.Errorf("%s: %s has no test %s", where, m[1], m[2])
				continue
			}
			for _, problem := range skipsOrShortReturns(fn, p.tests, map[string]bool{}) {
				t.Errorf("%s: %s %s", where, key, problem)
			}
		}
	}
	if rows < 40 {
		t.Errorf("only %d rows; the ledger lost clauses", rows)
	}

	// Every test named in prose (the version and gap sections) exists too.
	prose := regexp.MustCompile("`(Test[A-Za-z0-9_]+)`")
	for _, m := range prose.FindAllStringSubmatch(ledger, -1) {
		found := false
		for _, dir := range []string{"internal/candidate", "internal/tui", "internal/engine", "internal/acceptance", "internal/config"} {
			if _, ok := load(dir).tests[m[1]]; ok {
				found = true
			}
		}
		if !found {
			t.Errorf("prose names test %s, which exists in no package the ledger uses", m[1])
		}
	}

	if !regexp.MustCompile("(?m)^Tree: `[0-9a-f]{40}`").MatchString(ledger) {
		t.Error("the validation evidence names no 40-digit commit as `Tree:`")
	}
	for _, want := range []string{"make check: pass", "make test: pass"} {
		if !strings.Contains(ledger, want) {
			t.Errorf("the validation evidence lacks %q", want)
		}
	}
}
