package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// The file list and attachment tokens get their data from the files request and
// from what the engine admitted (design section 3: "The TUI reads no workspace
// file or directory itself"). The three source files of that path import no
// package that opens or lists the file system and call nothing of `os`, and the
// list is filled through the client's files request. This does not cover the
// apply form's base check in changes.go, which hashes live files; the ledger
// records that as a gap.
func TestFileListSourcesReadNoWorkspaceFile(t *testing.T) {
	forbidden := map[string]bool{"os": true, "io/fs": true, "io/ioutil": true, "path/filepath": true, "syscall": true}
	for _, name := range []string{"file_list.go", "attachment_tokens.go", "attachments.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if path := strings.Trim(imp.Path.Value, `"`); forbidden[path] {
				t.Errorf("%s imports %s", name, path)
			}
		}
	}
	f, err := parser.ParseFile(token.NewFileSet(), "file_list.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	filesCalls := 0
	ast.Inspect(f, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "AllFiles" {
				filesCalls++
			}
		}
		return true
	})
	if filesCalls != 1 {
		t.Errorf("file_list.go calls the client's AllFiles %d times, want 1", filesCalls)
	}
}
