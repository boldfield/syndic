package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func TestFileListQueryExtraction(t *testing.T) {
	for line, want := range map[string]string{
		"@":      "",
		"@file":  "file",
		"@fi":    "fi",
		"@ file": "",
		"hello":  "",
		"/file":  "",
	} {
		if got := fileListQuery(line); got != want {
			t.Errorf("fileListQuery(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestFileListSelection(t *testing.T) {
	a := &App{fileList: fileListState{}}
	a.fileList.entries = []wire.FileEntry{
		{Path: "a.txt", Size: 100},
		{Path: "b.txt", Size: 200},
		{Path: "c.txt", Size: 300},
	}
	a.input = newInput()
	a.input.SetValue("@")

	a.moveFileListSel(1)
	if sel := a.fileListSel(); sel != 0 {
		t.Errorf("first down: selection = %d, want 0", sel)
	}

	a.moveFileListSel(1)
	if sel := a.fileListSel(); sel != 1 {
		t.Errorf("two downs: selection = %d, want 1", sel)
	}

	a.moveFileListSel(1)
	a.moveFileListSel(1)
	if sel := a.fileListSel(); sel != 2 {
		t.Errorf("at end: selection = %d, want 2", sel)
	}

	a.moveFileListSel(1)
	if sel := a.fileListSel(); sel != 2 {
		t.Errorf("past end: selection = %d, want 2", sel)
	}

	a.moveFileListSel(-1)
	a.moveFileListSel(-1)
	a.moveFileListSel(-1)
	if sel := a.fileListSel(); sel != 0 {
		t.Errorf("back to start: selection = %d, want 0", sel)
	}
}

func TestFileListPreviewsPathAndSize(t *testing.T) {
	a := &App{fileList: fileListState{}}
	a.fileList.entries = []wire.FileEntry{
		{Path: "test.txt", Size: 1024},
		{Path: "file.pdf", Size: 1048576},
	}
	a.fileList.sel = -1

	lines := a.fileListLines(10)
	if len(lines) != 2 {
		t.Fatalf("fileListLines = %d lines, want 2", len(lines))
	}
	if !strings.Contains(lines[0], "test.txt") || !strings.Contains(lines[0], "1.0 KB") {
		t.Errorf("line[0] = %q, want to contain test.txt and 1.0 KB", lines[0])
	}
	if !strings.Contains(lines[1], "file.pdf") || !strings.Contains(lines[1], "1.0 MB") {
		t.Errorf("line[1] = %q, want to contain file.pdf and 1.0 MB", lines[1])
	}
}
