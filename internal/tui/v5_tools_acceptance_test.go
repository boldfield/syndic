package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// Acceptance of what the user sees of the tools (the "TUI" text of section 6
// of the v5 delta and the E paragraphs of section 7). The first five tests
// drive the App and assert its view or what it sends; TestV5ToolsLedger keeps
// docs/acceptance/milestone-e.md honest against the design.

// TestV5ChangesTabShowsDiffBaseCheckAndAppliedState: the changes tab shows the
// staged diff, the base check and the applied state through a change set's
// life: appliable, then applied, then discarded after two of three files were
// applied.
func TestV5ChangesTabShowsDiffBaseCheckAndAppliedState(t *testing.T) {
	asciiProfile(t)
	a := chatApp(t)
	a.height = 50
	addTurn(a, "t1", 1, "approved", "q", "answer")
	approveBy(a, "t1", "rev")

	steps := []struct {
		state    string
		outcomes [3]string
		want     []string
		absent   []string
	}{
		{"appliable", [3]string{"pending", "pending", "pending"},
			[]string{"turn t1 · appliable · 3 paths", "base check: checking the workspace",
				"--- a/a.txt", "\n    -two", "\n    +TWO", "\n    +brand new", "a.txt (modify): pending", "b.txt (create): pending"}, nil},
		{"applied", [3]string{"applied", "applied", "applied"},
			[]string{"turn t1 · applied · 3 paths · 3 of 3 applied", "a.txt (modify): applied", "b.txt (create): applied", "c.txt (modify): applied"},
			[]string{"pending"}},
		{"discarded", [3]string{"applied", "applied", "pending"},
			[]string{"turn t1 · discarded · 3 paths · 2 of 3 applied", "a.txt (modify): applied", "b.txt (create): applied", "c.txt (modify): not applied"},
			[]string{"pending"}},
	}
	for _, s := range steps {
		withChangeSet(a, "t1", changeSetFixture(a, s.state, s.outcomes[0], s.outcomes[1], s.outcomes[2]))
		listed(a, "t1")
		goTab(t, a, tabChanges)
		v := a.View()
		for _, want := range s.want {
			if !strings.Contains(v, want) {
				t.Errorf("%s: the changes tab lacks %q:\n%s", s.state, want, v)
			}
		}
		for _, no := range s.absent {
			if strings.Contains(v, no) {
				t.Errorf("%s: the changes tab shows %q:\n%s", s.state, no, v)
			}
		}
	}

	// The base check reads the workspace: an edited path is named.
	dir := t.TempDir()
	for name, body := range map[string]string{"a.txt": "one\ntwo\nthree\n", "c.txt": "edited meanwhile\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a.workDir = dir
	withChangeSet(a, "t1", changeSetFixture(a, "appliable", "pending", "pending", "pending"))
	a.Update(a.checkBase("t1")())
	if v := a.View(); !strings.Contains(v, "base check: base changed: c.txt") {
		t.Errorf("an edited path is not named by the base check:\n%s", v)
	}
}

// TestV5ProgressLinesNameRoleToolTargetAndStatus: during a turn each tool call
// is one line with its role, tool, target and status, reviewers are named
// reviewer 1 and reviewer 2, and a referee denial is on the denied call alone.
func TestV5ProgressLinesNameRoleToolTargetAndStatus(t *testing.T) {
	asciiProfile(t)
	a := toolApp(t, "reviewing")
	a.width = 120 // wide enough that the longest call line does not wrap
	feed(a, toolFrames(t)...)
	loadArgs(a)
	lines := chatView(a)
	want := map[string]string{
		"author read_file main.go":                      "author read_file main.go ok",
		"reviewer 1 web_fetch https://example.test/doc": "reviewer 1 web_fetch https://example.test/doc error referee_denied · referee: deny",
		"reviewer 2 search_files TODO":                  "reviewer 2 search_files TODO ok",
		"reviewer 2 read_file x.go":                     "reviewer 2 read_file x.go ok",
	}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		n := 0
		for _, l := range lines {
			if strings.Contains(l, k) {
				n++
				if !strings.Contains(l, want[k]) {
					t.Errorf("the line for %q is %q, want it to contain %q", k, l, want[k])
				}
			}
		}
		if n != 1 {
			t.Errorf("%d lines show %q, want one:\n%s", n, k, strings.Join(lines, "\n"))
		}
	}
	if n := strings.Count(strings.Join(lines, "\n"), "referee: deny"); n != 1 {
		t.Errorf("%d lines show a referee denial, want one", n)
	}
}

// TestV5ApprovalLineIsFollowedByTheLookupCount: the approval line carries the
// number of lookups the reviewers made on the next line, and a turn with none
// shows no such line.
func TestV5ApprovalLineIsFollowedByTheLookupCount(t *testing.T) {
	asciiProfile(t)
	a := toolApp(t, "approved")
	addTurn(a, "t1", 1, "approved", "q", "answer")
	ti := a.state.Turns["t1"]
	ti.Author, ti.Reviewers = "auth", []string{"rev-a", "rev-b"}
	a.state.Turns["t1"] = ti
	approveBy(a, "t1", "rev-a")
	feed(a, toolFrames(t)...)
	lines := chatView(a)
	i := lineOf(t, lines, "approved by")
	if i+1 >= len(lines) || !strings.Contains(lines[i+1], "checked with 3 lookups") {
		t.Errorf("the approval line is not followed by the lookup count:\n%s", strings.Join(lines, "\n"))
	}
	b := chatApp(t)
	addTurn(b, "t1", 1, "approved", "q", "answer")
	approveBy(b, "t1", "rev")
	if v := b.View(); strings.Contains(v, "lookups") {
		t.Errorf("a turn without lookups shows a count:\n%s", v)
	}
}

// TestV5ApplyAndDiscardControls: /apply shows the change set and sends nothing
// until the user chooses; the choice sends apply for the turn; /discard sends
// discard, and a partial apply's per-path outcomes stay on screen.
func TestV5ApplyAndDiscardControls(t *testing.T) {
	e := &applyEngine{state: "applied", paths: []wire.ChangePath{
		{Path: "a.txt", Outcome: "applied"}, {Path: "b.txt", Outcome: "applied"}, {Path: "c.txt", Outcome: "applied"}}}
	a, _ := applyRig(t, e)
	openApply(t, a)
	v := a.View()
	for _, want := range []string{"Apply change set cs1 of turn t1?", "[a] Apply   [d] Discard   [n] Not now (esc)", "a.txt (modify): will be written", "\n+brand new"} {
		if !strings.Contains(v, want) {
			t.Errorf("the apply form lacks %q:\n%s", want, v)
		}
	}
	if ap, di := e.sent(); len(ap)+len(di) != 0 {
		t.Fatalf("opening the form sent apply %v discard %v", ap, di)
	}
	runCmd(t, a, press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")}))
	if ap, di := e.sent(); len(ap) != 1 || ap[0] != "t1" || len(di) != 0 {
		t.Fatalf("after choosing Apply: apply %v discard %v, want one apply of t1", ap, di)
	}
	if v := flat(a.View()); !strings.Contains(v, "applied change set cs1 of turn t1: applied (a.txt applied; b.txt applied; c.txt applied)") {
		t.Errorf("the apply result is not shown:\n%s", v)
	}

	d := &applyEngine{state: "discarded", paths: []wire.ChangePath{
		{Path: "a.txt", Outcome: "applied"}, {Path: "b.txt", Outcome: "applied"}, {Path: "c.txt", Outcome: "pending"}}}
	b, _ := applyRig(t, d)
	slashCommand(t, b, "/discard")
	if ap, di := d.sent(); len(di) != 1 || di[0] != "t1" || len(ap) != 0 {
		t.Fatalf("after /discard: apply %v discard %v, want one discard of t1", ap, di)
	}
	if v := flat(b.View()); !strings.Contains(v, "a.txt applied; b.txt applied; c.txt not applied") {
		t.Errorf("the discard result does not show each path's outcome:\n%s", v)
	}
}

// ledgerFuncs maps the Test functions of one package directory, found by
// parsing, so that a ledger row's test can be checked without running it.
type ledgerFuncs func(dir string) (map[string]*ast.FuncDecl, error)

func parsedFuncs(root string) ledgerFuncs {
	cache := map[string]map[string]*ast.FuncDecl{}
	return func(dir string) (map[string]*ast.FuncDecl, error) {
		if m, ok := cache[dir]; ok {
			return m, nil
		}
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*_test.go"))
		if err != nil {
			return nil, err
		}
		m := map[string]*ast.FuncDecl{}
		for _, name := range matches {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
					m[fn.Name.Name] = fn
				}
			}
		}
		if len(m) == 0 {
			m = nil
		}
		cache[dir] = m
		return m, nil
	}
}

// eParagraphs are the paragraphs of section 7 that milestone E owns, in the
// design's order, each held by the section of the ledger of the same name.
var eParagraphs = []string{"Tools", "Egress", "Pre-send checks", "Referee", "Reviewer tools"}

// designParagraphs returns the paragraphs of section 7 of the design, by lead
// word(s), each as its clauses split at "; ".
func designParagraphs(design string) (order []string, clauses map[string][]string) {
	clauses = map[string][]string{}
	in := false
	lead := regexp.MustCompile(`^([A-Z][A-Za-z -]*): `)
	for _, line := range strings.Split(design, "\n") {
		switch {
		case strings.HasPrefix(line, "## 7. "):
			in = true
		case strings.HasPrefix(line, "## ") && in:
			return order, clauses
		case in:
			if m := lead.FindStringSubmatch(line); m != nil {
				order = append(order, m[1])
				clauses[m[1]] = strings.Split(strings.TrimSuffix(line[len(m[0]):], "."), "; ")
			}
		}
	}
	return order, clauses
}

// callsShort reports whether the expression calls testing.Short.
func callsShort(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Short" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "testing" {
					found = true
				}
			}
		}
		return !found
	})
	return found
}

// ledgerProblems checks the milestone E ledger against the design's section 7
// and the tests it names.
func ledgerProblems(design, ledger string, funcs ledgerFuncs) []string {
	var problems []string
	order, clauses := designParagraphs(design)
	if len(order) == 0 {
		return []string{"the design has no section 7 paragraphs"}
	}
	ref := regexp.MustCompile("`((?:cmd|internal)/[a-z/]+)\\.(Test[A-Za-z0-9_]+)`")
	gapMark := regexp.MustCompile(`\[gap (\d+)\]`)
	gapItem := regexp.MustCompile(`^- \[gap (\d+)\]`)

	section := ""
	sectionRows := map[string][]string{}
	index := map[string]bool{}
	marked, listed := map[string]bool{}, map[string]bool{}
	for n, line := range strings.Split(ledger, "\n") {
		at := "milestone-e.md:" + strconv.Itoa(n+1)
		if strings.HasPrefix(line, "## ") {
			section = strings.TrimPrefix(line, "## ")
			continue
		}
		if m := gapItem.FindStringSubmatch(line); m != nil && section == "Open gaps" {
			listed[m[1]] = true
			continue
		}
		if !strings.HasPrefix(line, "| ") || strings.HasPrefix(line, "| ---") || line == "| Clause | Tests |" || line == "| Paragraph | Ledger |" || line == "| Gate | Tests |" {
			continue
		}
		cells := strings.SplitN(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ", 2)
		if len(cells) != 2 {
			problems = append(problems, at+": row is not two cells")
			continue
		}
		if section == "Index of section 7" {
			index[cells[0]] = true
			continue
		}
		sectionRows[section] = append(sectionRows[section], cells[0])
		for _, m := range gapMark.FindAllStringSubmatch(cells[1], -1) {
			marked[m[1]] = true
		}
		found := ref.FindAllStringSubmatch(cells[1], -1)
		if len(found) == 0 {
			problems = append(problems, at+": row names no test: "+cells[0])
		}
		for _, m := range found {
			dir, name := m[1], m[2]
			fns, err := funcs(dir)
			fn, ok := fns[name]
			if err != nil || !ok {
				problems = append(problems, at+": "+dir+" has no test "+name)
				continue
			}
			ast.Inspect(fn, func(node ast.Node) bool {
				if ifs, ok := node.(*ast.IfStmt); ok && callsShort(ifs.Cond) {
					// Running smaller under -short is the contract; leaving is not.
					ast.Inspect(ifs.Body, func(inner ast.Node) bool {
						if _, ok := inner.(*ast.ReturnStmt); ok {
							problems = append(problems, at+": "+dir+"."+name+" returns under testing.Short")
						}
						return true
					})
					return true
				}
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "Skip", "Skipf", "SkipNow":
					platform := false
					if len(call.Args) > 0 {
						if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							s, _ := strconv.Unquote(lit.Value)
							platform = dir == "internal/journal" && strings.HasPrefix(s, "mkfifo unavailable")
						}
					}
					if !platform {
						problems = append(problems, at+": "+dir+"."+name+" calls "+sel.Sel.Name)
					}
				}
				return true
			})
		}
	}

	for _, p := range order {
		if !index[p] {
			problems = append(problems, "the index of section 7 has no row for "+p)
		}
	}
	for _, p := range eParagraphs {
		want, got := clauses[p], sectionRows[p]
		have := map[string]int{}
		for _, c := range got {
			have[c]++
		}
		for _, c := range want {
			if have[c] == 0 {
				problems = append(problems, "section "+p+": no row for the design's clause: "+c)
			}
			delete(have, c)
		}
		for c := range have {
			problems = append(problems, "section "+p+": a row that is not a clause of the design: "+c)
		}
		if len(want) == 0 {
			problems = append(problems, "the design has no "+p+" paragraph")
		}
	}
	for g := range marked {
		if !listed[g] {
			problems = append(problems, "[gap "+g+"] is marked on a row and not listed under Open gaps")
		}
	}
	for g := range listed {
		if !marked[g] {
			problems = append(problems, "[gap "+g+"] is listed under Open gaps and marked on no row")
		}
	}
	sort.Strings(problems)
	return problems
}

// TestV5ToolsLedger keeps docs/acceptance/milestone-e.md honest: it holds every
// clause of the design's E paragraphs of section 7 word for word, each row
// names tests that exist and do not skip, and every gap is listed.
func TestV5ToolsLedger(t *testing.T) {
	root := filepath.Join("..", "..")
	read := func(parts ...string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(append([]string{root}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	design := read("docs", "design", "v5-delta-conversations-revision-tools.md")
	ledger := read("docs", "acceptance", "milestone-e.md")
	for _, p := range ledgerProblems(design, ledger, parsedFuncs(root)) {
		t.Error(p)
	}
}

// TestV5ToolsLedgerGuardCatchesProblems feeds the guard a small design and
// ledgers with each kind of fault, so a guard that stopped looking would fail.
func TestV5ToolsLedgerGuardCatchesProblems(t *testing.T) {
	src := `package p
import "testing"
func TestGood(t *testing.T) {}
func TestSkips(t *testing.T) { t.Skip("x") }
func TestShort(t *testing.T) { if testing.Short() { return } }
func TestEmptyShort(t *testing.T) { if testing.Short() {} }
func TestScaled(t *testing.T) { n := 10; if testing.Short() { n = 3 }; _ = n }
`
	f, err := parser.ParseFile(token.NewFileSet(), "p_test.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	fns := map[string]*ast.FuncDecl{}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			fns[fn.Name.Name] = fn
		}
	}
	funcs := func(dir string) (map[string]*ast.FuncDecl, error) {
		if dir == "internal/p" {
			return fns, nil
		}
		return nil, nil
	}
	var design strings.Builder
	design.WriteString("## 7. Acceptance\n\n")
	for _, p := range eParagraphs {
		design.WriteString(p + ": first clause; second clause.\n\n")
	}
	design.WriteString("Other: only clause.\n\n## 8. Next\n")
	ledger := func(drop, extra string) string {
		var b strings.Builder
		b.WriteString("## Index of section 7\n\n| Paragraph | Ledger |\n| --- | --- |\n")
		for _, p := range append(append([]string{}, eParagraphs...), "Other") {
			b.WriteString("| " + p + " | here |\n")
		}
		for _, p := range eParagraphs {
			b.WriteString("\n## " + p + "\n\n| Clause | Tests |\n| --- | --- |\n")
			for _, c := range []string{"first clause", "second clause"} {
				if p+": "+c != drop {
					b.WriteString("| " + c + " | `internal/p.TestGood` |\n")
				}
			}
		}
		return b.String() + extra
	}
	if got := ledgerProblems(design.String(), ledger("", ""), funcs); len(got) != 0 {
		t.Fatalf("a complete ledger reported %v", got)
	}
	for name, tc := range map[string]struct{ ledger, want string }{
		"omitted clause":        {ledger("Egress: second clause", ""), "no row for the design's clause: second clause"},
		"invented clause":       {ledger("", "\n## Tools\n\n| Clause | Tests |\n| --- | --- |\n| third clause | `internal/p.TestGood` |\n"), "not a clause of the design: third clause"},
		"missing test":          {ledger("", "\n## Tools\n\n| Clause | Tests |\n| --- | --- |\n| first clause | `internal/p.TestNope` |\n"), "has no test TestNope"},
		"no test named":         {ledger("", "\n## Tools\n\n| Clause | Tests |\n| --- | --- |\n| first clause | prose |\n"), "row names no test"},
		"skipping test":         {ledger("", "\n## Tools\n\n| Clause | Tests |\n| --- | --- |\n| first clause | `internal/p.TestSkips` |\n"), "calls Skip"},
		"short return":          {ledger("", "\n## Tools\n\n| Clause | Tests |\n| --- | --- |\n| first clause | `internal/p.TestShort` |\n"), "returns under testing.Short"},
		"gap marked not listed": {ledger("", "\n## Tools\n\n| Clause | Tests |\n| --- | --- |\n| first clause | `internal/p.TestGood` [gap 7] |\n"), "[gap 7] is marked on a row and not listed"},
		"gap listed not marked": {ledger("", "\n## Open gaps\n\n- [gap 3] something\n"), "[gap 3] is listed under Open gaps and marked on no row"},
	} {
		if got := strings.Join(ledgerProblems(design.String(), tc.ledger, funcs), "\n"); !strings.Contains(got, tc.want) {
			t.Errorf("%s: problems %q lack %q", name, got, tc.want)
		}
	}
	scaled := "\n## Tools\n\n| Clause | Tests |\n| --- | --- |\n| first clause | `internal/p.TestScaled`, `internal/p.TestEmptyShort` |\n"
	if got := strings.Join(ledgerProblems(design.String(), ledger("", scaled), funcs), "\n"); strings.Contains(got, "Short") {
		t.Errorf("a test that runs smaller under -short was reported: %q", got)
	}
	noIndex := strings.Replace(ledger("", ""), "| Other | here |\n", "", 1)
	if got := strings.Join(ledgerProblems(design.String(), noIndex, funcs), "\n"); !strings.Contains(got, "no row for Other") {
		t.Errorf("a missing index row was not reported: %q", got)
	}
}
