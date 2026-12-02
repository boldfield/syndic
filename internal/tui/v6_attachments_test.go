package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boldfield/syndic/internal/wire"
)

// At 80x24 with the drawer open, eight attachments, the three banners with
// the identity warning and a six-line input, every region the design names is
// shown, and the attached line folds the rest into "+<n> more".
func TestV6AttachmentsCrowded80x24(t *testing.T) {
	asciiProfile(t)
	a := crowded(t, 80, 24)
	a.workDir = "/work/space"
	addTurn(a, "t1", 1, "incomplete", "which flag turns on the race detector?", "Pass -race to go test.")
	approveBy(a, "t1", "alpha")
	a.state.CurrentTurn = ""
	a.reviewsDrawer.SetTurns([]string{"t1"})
	a.reviewsDrawer.SetRoster([]string{"alpha"})
	press(a, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	for _, p := range []string{"internal/engine/submit.go", "internal/tui/app.go", "docs/design/v6.md", "README.md", "Makefile", "go.mod", "go.sum", "cmd/syndic/main.go"} {
		a.insertAttachment(p, 2048)
		press(a, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	}
	openDrawerSettled(t, a)
	if in := a.input.Value(); strings.Contains(in, ".go@") || strings.Contains(in, "md@") || strings.Contains(in, "i8@") {
		t.Fatalf("attachment tokens are not space-separated: %q", in)
	}
	if n := len(a.attached.paths()); n != 8 {
		t.Fatalf("attached set has %d paths, want 8", n)
	}
	v := a.View()
	assertFits(t, "crowded attachments", v, 80, 24)
	lines := strings.Split(v, "\n")
	if len(lines) != 24 {
		t.Fatalf("frame has %d lines, want 24:\n%s", len(lines), v)
	}
	if !strings.HasPrefix(lines[0], "[chat]") || !strings.Contains(lines[23], "tab: switch") {
		t.Errorf("tab bar %q, status line %q", lines[0], lines[23])
	}
	id := lineOf(t, lines, "identity: unknown(name-matched)")
	drawer := lineOf(t, lines, "Reviews · Turn 1")
	att := lineOf(t, lines, "attached:")
	if !strings.Contains(lines[att], "more") {
		t.Errorf("attached line does not fold: %q", lines[att])
	}
	if id >= drawer || drawer >= att || att >= 23 {
		t.Errorf("order identity %d, drawer %d, attached %d:\n%s", id, drawer, att, v)
	}
	if body := id - 1; body < minBodyLines {
		t.Errorf("chat keeps %d lines, want at least %d", body, minBodyLines)
	}
	if att >= 22 {
		t.Errorf("no input line between the attached line and the status line:\n%s", v)
	}
	assertGolden(t, "attachments-crowded-80x24", v)
}

// The attached line, the file list and the chat show a hostile file name as
// safe text, and the set the line describes is the set that is sent.
func TestV6AttachmentsHostileNamesAreSafeText(t *testing.T) {
	asciiProfile(t)
	a := offlineApp(t)
	hostile := "x\x1b[31m\u202eevil\r.txt"
	a.insertAttachment(hostile, 7)
	line := a.attachedLine(120)
	onlyControlFree(t, "attached line", line)
	if !strings.Contains(line, `\x1b`) || !strings.Contains(line, `\u202e`) {
		t.Errorf("attached line lacks visible escapes: %q", line)
	}
	b := offlineApp(t)
	b.width, b.height = 100, 30
	typeRunes(b, "@x")
	answer(b, "x", []wire.FileEntry{{Path: hostile, Size: 7}}, false, nil)
	rows := strings.Join(b.fileListLines(5), "\n")
	if !strings.Contains(rows, `\x1b`) {
		t.Errorf("file list shows no row for the name:\n%s", rows)
	}
	onlyControlFree(t, "file list", rows)
	a2 := attachApp(t, false, attachRecord(hostile, 7, attachHash))
	onlyControlFree(t, "chat", renderChat(a2.state, a2.chatIn()))
}

// A chosen path with a space is sent in the quoted form, a typed @ word
// attaches nothing, a path chosen twice is sent once, and the attached line
// equals the attachments the submit sends.
func TestV6AttachmentsSubmitEqualsAttachedLine(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"my notes.txt", "plain.go"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fileListDelay = 0
	t.Cleanup(func() { fileListDelay = defaultFileListDelay })
	d, rec := startRigWith(t, WithWorkDir(dir))
	a := d.app
	choose := func(query, want string) {
		d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(query)})
		d.until("the list for "+query, func(string) bool { return a.fileListOpen() && strings.Contains(a.View(), want) })
		d.send(keyOf(tea.KeyTab))
		d.until("the token", func(string) bool { return !a.fileListOpen() })
	}
	choose("@my", "my notes.txt")
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" ")})
	choose("@my", "my notes.txt")
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" @typed.go")}) // typed, not chosen
	if got := a.attached.paths(); !slices.Equal(got, []string{"my notes.txt"}) {
		t.Fatalf("pending set = %v", got)
	}
	line := a.attachedLine(80)
	if line != "attached: my notes.txt (1 B)" {
		t.Fatalf("attached line = %q", line)
	}
	d.send(keyOf(tea.KeyEnter))
	d.until("the submit", func(string) bool { return len(rec.requests()) == 1 })
	req := rec.requests()[0]
	if !slices.Equal(req.Attachments, []string{"my notes.txt"}) {
		t.Errorf("attachments = %v", req.Attachments)
	}
	if want := `@"my notes.txt" @"my notes.txt" @typed.go`; req.Input != want {
		t.Errorf("input = %q, want %q", req.Input, want)
	}
}
