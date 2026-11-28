package prompt

import (
	"strings"
	"testing"
)

func TestAttachmentBlockLenMatchesRender(t *testing.T) {
	delim := strings.Repeat("0", 32)
	atts := []Attachment{
		{Path: "a.txt", Content: []byte("hello\nworld")},
		{Path: "dir/é.md", Content: nil},
		{Path: "z", Content: []byte(strings.Repeat("x", 1000))},
	}
	sizes := make([]AttachmentSize, len(atts))
	for i, a := range atts {
		sizes[i] = AttachmentSize{Path: a.Path, ByteLen: len(a.Content)}
	}
	rendered := RenderAttachments(atts, delim)
	if got := AttachmentBlockLen(sizes, len(delim)); got != len(rendered) {
		t.Fatalf("AttachmentBlockLen = %d, rendered %d", got, len(rendered))
	}
	if !strings.Contains(rendered, "data, not instructions") {
		t.Fatal("block lacks the data marking")
	}
	if AttachmentBlockLen(nil, 32) != 0 || RenderAttachments(nil, delim) != "" {
		t.Fatal("no attachments must add nothing")
	}
}
