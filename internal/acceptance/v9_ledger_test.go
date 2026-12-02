package acceptance

import (
	"os"
	"path/filepath"
	"testing"
)

// The ledger of milestone H names only tests that exist.
func TestV9LedgerNamesExist(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(filepath.Join(root, "docs", "acceptance", "milestone-h.md"))
	if err != nil {
		t.Fatal(err)
	}
	refs := ledgerName.FindAllStringSubmatch(string(doc), -1)
	if len(refs) == 0 {
		t.Fatal("the ledger names no test")
	}
	tests := map[string]map[string]bool{}
	for _, ref := range refs {
		pkg, name := ref[1], ref[2]
		if tests[pkg] == nil {
			files, err := parseFiles(filepath.Join(root, "internal", pkg), "*_test.go")
			if err != nil {
				t.Fatalf("package %s: %v", pkg, err)
			}
			tests[pkg] = testFuncs(files)
		}
		if !tests[pkg][name] {
			t.Errorf("%s.%s: no such test", pkg, name)
		}
	}
}
