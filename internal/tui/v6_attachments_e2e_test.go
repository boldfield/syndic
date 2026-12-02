package tui

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The whole path, engine to TUI over the socket: the file list is filled by the
// engine's files request, the chosen path is the only thing the submit sends,
// the engine reads and admits the file, and the chat then shows the admitted
// record (path, size, hash prefix of the bytes the engine read) after the live
// file was changed. The test file and the answer are fakes; no endpoint is used.
func TestV6AttachmentsEngineToTUIEndToEnd(t *testing.T) {
	dir := t.TempDir()
	body := "admitted content\n"
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	prefix := hex.EncodeToString(sum[:])[:attachmentHashPrefix]
	fileListDelay = 0
	t.Cleanup(func() { fileListDelay = defaultFileListDelay })
	d, rec := startRigWith(t, WithWorkDir(dir))
	a := d.app
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("read @not")})
	d.until("the engine's list", func(string) bool { return a.fileListOpen() && strings.Contains(a.View(), "notes.txt") })
	d.send(keyOf(tea.KeyTab))
	d.until("the token", func(string) bool { return !a.fileListOpen() && a.input.Value() == "read @notes.txt" })
	d.send(keyOf(tea.KeyEnter))
	d.until("the submit", func(string) bool { return len(rec.requests()) == 1 })
	req := rec.requests()[0]
	if len(req.Attachments) != 1 || req.Attachments[0] != "notes.txt" {
		t.Fatalf("attachments sent = %v", req.Attachments)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("changed after submit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.until("the admitted attachment line", func(v string) bool {
		return strings.Contains(a.View(), "attachment notes.txt 17 B "+prefix)
	})
}
