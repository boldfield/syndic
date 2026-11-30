package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func TestFileListQueryExtraction(t *testing.T) {
	tests := []struct {
		line      string
		cursorPos int
		wantQuery string
		wantStart int
		wantEnd   int
	}{
		{"@", 1, "", -1, -1},
		{"@file", 5, "file", 0, 5},
		{"@fi", 3, "fi", 0, 3},
		{"@fi", 2, "fi", 0, 3},
		{"@ file", 1, "", -1, -1},
		{"hello", 5, "", -1, -1},
		{"/file", 5, "", -1, -1},
		{"review @mai", 11, "mai", 7, 11},
		{"review @mai main.go", 11, "mai", 7, 11},
		{"@a @b", 2, "a", 0, 2},
		{"@a @b", 5, "b", 3, 5},
	}
	for _, tt := range tests {
		query, start, end := fileListQuery(tt.line, tt.cursorPos)
		if query != tt.wantQuery || start != tt.wantStart || end != tt.wantEnd {
			t.Errorf("fileListQuery(%q, %d) = (%q, %d, %d), want (%q, %d, %d)",
				tt.line, tt.cursorPos, query, start, end, tt.wantQuery, tt.wantStart, tt.wantEnd)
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
