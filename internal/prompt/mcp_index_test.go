package prompt

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/transport"
)

type scriptedReader struct {
	chunks [][]byte
}

func (r *scriptedReader) Read(p []byte) (int, error) {
	n := copy(p, r.chunks[0])
	r.chunks = r.chunks[1:]
	return n, nil
}

// The index is a user-role message with one engine-written line, fenced by a
// delimiter and labelled untrusted; a delimiter found in the lines is redrawn.
func TestMCPIndexFencingAndRedraw(t *testing.T) {
	first := strings.Repeat("\x01", 16)
	second := strings.Repeat("\x02", 16)
	firstHex, secondHex := strings.Repeat("01", 16), strings.Repeat("02", 16)
	lines := []string{"docs/a read: has " + firstHex + " in it", "docs/b effect: plain"}
	msg, err := MCPIndex(lines, &scriptedReader{chunks: [][]byte{[]byte(first), []byte(second)}})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Role != "user" {
		t.Fatalf("role %q", msg.Role)
	}
	if strings.Contains(msg.Content, "BEGIN "+MCPIndexLabel+" =====\n"+lines[0]) && strings.Contains(msg.Content, "===== "+firstHex+" BEGIN") {
		t.Fatal("the delimiter that occurs in the lines was used")
	}
	want := "===== " + secondHex + " BEGIN " + MCPIndexLabel + " =====\n" + strings.Join(lines, "\n") + "\n===== " + secondHex + " END " + MCPIndexLabel + " =====\n"
	if !strings.HasSuffix(msg.Content, want) {
		t.Fatalf("content %q does not end with %q", msg.Content, want)
	}
	head := strings.TrimSuffix(msg.Content, want)
	if strings.Contains(strings.TrimSuffix(head, "\n"), "\n") || !strings.Contains(head, "untrusted") || !strings.Contains(head, "mcp_describe") || !strings.Contains(head, "mcp_call") {
		t.Fatalf("engine line %q", head)
	}
}

func TestMCPIndexGivesUpAfterRepeatedCollisions(t *testing.T) {
	d := strings.Repeat("\x03", 16)
	var chunks [][]byte
	for range maxMCPIndexDelimiterTries {
		chunks = append(chunks, []byte(d))
	}
	if _, err := MCPIndex([]string{"docs/a read: " + strings.Repeat("03", 16)}, &scriptedReader{chunks: chunks}); err != ErrDelimiterCollision {
		t.Fatalf("err = %v", err)
	}
}

// MCPIndexLines reads back the lines of an index message and nothing else.
func TestMCPIndexLinesReadsTheIndexBack(t *testing.T) {
	lines := []string{"docs/a read: one", "docs/b effect: "}
	msg, err := MCPIndex(lines, &scriptedReader{chunks: [][]byte{[]byte(strings.Repeat("\x03", 16))}})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := MCPIndexLines(msg)
	if !ok || strings.Join(got, "|") != strings.Join(lines, "|") {
		t.Fatalf("lines %q, %v", got, ok)
	}
	for name, m := range map[string]transport.Message{
		"system role":   {Role: "system", Content: msg.Content},
		"other content": {Role: "user", Content: "hello"},
		"cut fence":     {Role: "user", Content: strings.TrimSuffix(msg.Content, "=====\n")},
	} {
		if _, ok := MCPIndexLines(m); ok {
			t.Errorf("%s: read as an index", name)
		}
	}
}
