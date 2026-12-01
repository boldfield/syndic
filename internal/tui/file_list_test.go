package tui

import (
	"errors"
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

func TestFileListCompleteFileWithStaleSelection(t *testing.T) {
	a := &App{fileList: fileListState{}, attached: attachments{}}
	a.fileList.entries = []wire.FileEntry{
		{Path: "file1.txt", Size: 100},
		{Path: "file2.txt", Size: 200},
	}
	a.input = newInput()
	a.input.SetValue("@fi")
	a.fileList.sel = 10 // Out of range; should not panic
	a.fileList.selFor = "@fi"

	// Should not panic and should close the list
	a.completeFile()
	if a.fileList.dismissed == false {
		t.Errorf("completeFile with stale selection did not close the list")
	}
}

func TestFileListCompleteFileSkipsExistingToken(t *testing.T) {
	a := &App{fileList: fileListState{}, attached: attachments{sizes: make(map[string]int64)}}
	a.fileList.entries = []wire.FileEntry{
		{Path: "file.txt", Size: 100},
		{Path: "other.txt", Size: 200},
	}
	a.input = newInput()
	a.input.SetValue("@file.txt")
	a.fileList.sel = 1 // Try to select other.txt
	a.fileList.selFor = "@file.txt"

	// Add an existing token for file.txt
	a.attached.tokens = []attachmentToken{{path: "file.txt", start: 0, end: 9}}

	// completeFile should detect the @ word is an existing token and skip
	a.completeFile()
	if a.fileList.dismissed == false {
		t.Errorf("completeFile should close list when @ word is existing token")
	}
	if len(a.attached.tokens) != 1 {
		t.Errorf("completeFile changed tokens when it should not have")
	}
}

func TestFileListPartialResultsShowAllEntries(t *testing.T) {
	a := &App{fileList: fileListState{}}
	a.fileList.entries = []wire.FileEntry{
		{Path: "file1.txt", Size: 100},
	}
	a.fileList.truncated = true
	a.fileList.sel = 0
	a.fileList.selFor = ""

	lines := a.fileListLines(5)
	if len(lines) < 2 {
		t.Fatalf("fileListLines with truncated = %d lines, want at least 2 (indicator + entry)", len(lines))
	}
	if !strings.Contains(lines[0], "partial") {
		t.Errorf("first line should be partial indicator, got %q", lines[0])
	}
	if !strings.Contains(lines[1], "file1.txt") {
		t.Errorf("second line should be the entry, got %q", lines[1])
	}
}

func TestFileListErrorsShowWhenEntriesEmpty(t *testing.T) {
	a := &App{fileList: fileListState{}, reviewsDrawer: &ReviewsDrawer{}}
	a.fileList.entries = nil
	a.fileList.err = errors.New("test error")
	a.fileList.queryFor = "test" // Mark that we fetched for this query
	a.input = newInput()
	a.input.SetValue("@test")
	a.width = 100
	a.height = 24

	// fileListOpen should return true even with empty entries if there's an error
	if !a.fileListOpen() {
		t.Errorf("fileListOpen should return true when there's an error, even with no entries")
	}

	lines := a.fileListLines(5)
	if len(lines) == 0 {
		t.Fatalf("fileListLines should show error line")
	}
	if !strings.Contains(lines[0], "test error") {
		t.Errorf("error line should show the error, got %q", lines[0])
	}
}

func TestFileListStaleReplyIgnored(t *testing.T) {
	a := &App{fileList: fileListState{}}
	a.input = newInput()
	a.input.SetValue("@new")

	// Simulate an old reply for a different query
	oldMsg := updateFileListMsg{
		for_: "old",
		entries: []wire.FileEntry{
			{Path: "oldfile.txt", Size: 100},
		},
		truncated: false,
		err:       nil,
	}

	m, _ := a.onFileList(oldMsg)
	a = m.(*App)

	// The old reply should be ignored
	if len(a.fileList.entries) != 0 {
		t.Errorf("onFileList should ignore stale reply, got %d entries", len(a.fileList.entries))
	}
}

func TestFileListDoesNotOpenOnExistingToken(t *testing.T) {
	a := &App{
		fileList:       fileListState{},
		attached:       attachments{sizes: make(map[string]int64)},
		reviewsDrawer:  &ReviewsDrawer{},
	}
	a.input = newInput()
	a.input.SetValue("@file.txt")
	a.width = 100
	a.height = 24
	a.fileList.entries = []wire.FileEntry{
		{Path: "file.txt", Size: 100},
		{Path: "other.txt", Size: 200},
	}
	a.fileList.queryFor = "file.txt"
	a.attached.tokens = []attachmentToken{{path: "file.txt", start: 0, end: 9}}

	// fileListOpen should return false because the @ word is an existing token
	if a.fileListOpen() {
		t.Errorf("fileListOpen should return false when @ word is existing token")
	}
}

func TestFileListClampsSelectionOnShrink(t *testing.T) {
	a := &App{fileList: fileListState{}}
	a.input = newInput()
	a.input.SetValue("@query")
	a.fileList.sel = 10
	a.fileList.selFor = "@query"

	// Process a reply with fewer entries than the selection index
	msg := updateFileListMsg{
		for_: "query",
		entries: []wire.FileEntry{
			{Path: "file1.txt", Size: 100},
			{Path: "file2.txt", Size: 200},
		},
		truncated: false,
		err:       nil,
	}

	m, _ := a.onFileList(msg)
	a = m.(*App)

	// Selection should be clamped
	if a.fileList.sel >= 0 {
		t.Errorf("onFileList should clamp selection when it's out of bounds, got %d", a.fileList.sel)
	}
}

func TestFileListQueryMatchingPreventsStaleShow(t *testing.T) {
	a := &App{fileList: fileListState{}, reviewsDrawer: &ReviewsDrawer{}}
	a.input = newInput()
	a.input.SetValue("@new")
	a.width = 100
	a.height = 24
	a.fileList.entries = []wire.FileEntry{
		{Path: "oldfile.txt", Size: 100},
	}
	a.fileList.queryFor = "old" // Results are from a different query

	// fileListOpen should return false because queryFor doesn't match current query
	// (queryFor is non-empty and differs)
	if a.fileListOpen() {
		t.Errorf("fileListOpen should return false when queryFor doesn't match current query")
	}
}

func TestFileListUpdateDoesNotFetchForExistingToken(t *testing.T) {
	a := &App{fileList: fileListState{}, attached: attachments{}}
	a.input = newInput()
	a.input.SetValue("@file.txt")
	a.attached.tokens = []attachmentToken{{path: "file.txt", start: 0, end: 9}}

	// updateFileListBg should return nil when the word is an existing token
	cmd := a.updateFileListBg()
	if cmd != nil {
		t.Errorf("updateFileListBg should return nil for existing token, got %v", cmd)
	}
}

func TestFileListErrorEscaping(t *testing.T) {
	a := &App{fileList: fileListState{}}
	a.fileList.entries = nil
	a.fileList.err = errors.New("error with \x1b escape and\nnewline")
	a.fileList.sel = -1

	lines := a.fileListLines(10)
	if len(lines) == 0 {
		t.Fatalf("fileListLines should show error line")
	}

	// The error line should be safe (no raw escape sequences or newlines)
	errorLine := lines[0]
	if strings.Contains(errorLine, "\x1b") || strings.Contains(errorLine, "\n") {
		t.Errorf("error line should be escaped: %q", errorLine)
	}
}

func TestFileListCompleteReplacesStaleQueryOnMidText(t *testing.T) {
	a := &App{fileList: fileListState{}, attached: attachments{sizes: make(map[string]int64)}}
	a.fileList.entries = []wire.FileEntry{
		{Path: "main.go", Size: 100},
		{Path: "other.go", Size: 200},
	}
	a.input = newInput()
	a.input.SetValue("review @ma main.go")
	a.fileList.sel = 0
	a.fileList.selFor = "review @ma main.go"
	a.fileList.queryFor = "ma"

	// Position cursor at the end of @ma
	a.input.SetCursor(10) // After @ma

	a.completeFile()

	result := a.input.Value()
	if !strings.Contains(result, "@main.go") {
		t.Errorf("completeFile should insert token, got %q", result)
	}
	if strings.Count(result, "@") > 1 {
		t.Errorf("completeFile should not duplicate @, got %q", result)
	}
	if len(a.attached.paths()) != 1 || a.attached.paths()[0] != "main.go" {
		t.Errorf("completeFile should add exactly one attachment, got %v", a.attached.paths())
	}
}

func TestFileListClearsStaleDismissal(t *testing.T) {
	a := &App{fileList: fileListState{}}
	a.input = newInput()
	a.input.SetValue("@query")

	// Dismiss the list
	a.closeFileList()
	if !a.fileList.dismissed {
		t.Errorf("closeFileList should set dismissed")
	}

	// Change the input
	a.input.SetValue("@newquery")

	// forgetStaleFileList should clear dismissal for new input
	a.forgetStaleFileList()
	if a.fileList.dismissed {
		t.Errorf("forgetStaleFileList should clear dismissal when input changes")
	}
}
