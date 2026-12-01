package tui

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
)

func TestAttachmentLines(t *testing.T) {
	tests := []struct {
		name           string
		attachments    []wire.AttachmentRecord
		webFileAllowed bool
		width          int
		want           []string
	}{
		{
			name:           "no attachments",
			attachments:    nil,
			webFileAllowed: false,
			width:          80,
			want:           nil,
		},
		{
			name: "single attachment",
			attachments: []wire.AttachmentRecord{
				{Path: "file.txt", SHA256: "abcdef1234567890", ByteLen: 1024},
			},
			webFileAllowed: false,
			width:          80,
			want: []string{
				"  attachment file.txt 1.0 KB abcdef1",
			},
		},
		{
			name: "multiple attachments",
			attachments: []wire.AttachmentRecord{
				{Path: "a.txt", SHA256: "aaaaaaaaaaaaaaaa", ByteLen: 512},
				{Path: "b.go", SHA256: "bbbbbbbbbbbbbbbb", ByteLen: 2048},
			},
			webFileAllowed: false,
			width:          80,
			want: []string{
				"  attachment a.txt 512 B aaaaaaa",
				"  attachment b.go 2.0 KB bbbbbbb",
			},
		},
		{
			name: "attachment with web+file",
			attachments: []wire.AttachmentRecord{
				{Path: "data.json", SHA256: "cccccccccccccccc", ByteLen: 4096},
			},
			webFileAllowed: true,
			width:          80,
			want: []string{
				"  attachment data.json 4.0 KB ccccccc",
				"  web + file content",
			},
		},
		{
			name: "large file",
			attachments: []wire.AttachmentRecord{
				{Path: "large.bin", SHA256: "dddddddddddddddd", ByteLen: 2500000},
			},
			webFileAllowed: false,
			width:          80,
			want: []string{
				"  attachment large.bin 2.4 MB ddddddd",
			},
		},
		{
			name: "file with special chars",
			attachments: []wire.AttachmentRecord{
				{Path: "file\x1b[32m.txt", SHA256: "eeeeeeeeeeeeeeee", ByteLen: 100},
			},
			webFileAllowed: false,
			width:          80,
			want: []string{
				"  attachment file\\x1b[32m.txt 100 B eeeeeee",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := attachmentLines(tt.attachments, tt.webFileAllowed, tt.width)
			if len(got) != len(tt.want) {
				t.Fatalf("attachmentLines returned %d lines, want %d", len(got), len(tt.want))
			}
			for i, line := range got {
				if line != tt.want[i] {
					t.Errorf("line %d: got %q, want %q", i, line, tt.want[i])
				}
			}
		})
	}
}

func TestAttachmentLinesWrapsLongPaths(t *testing.T) {
	longPath := "this/is/a/very/long/path/that/should/wrap/when/rendered/at/narrow/width/file.txt"
	att := []wire.AttachmentRecord{
		{Path: longPath, SHA256: "abcdefghijklmnop", ByteLen: 1024},
	}
	got := attachmentLines(att, false, 40)
	if len(got) < 2 {
		t.Fatalf("expected wrapping at 40 columns, got %d lines", len(got))
	}
	for i, line := range got {
		if !strings.HasPrefix(line, "  ") {
			t.Errorf("line %d should start with prefix: %q", i, line)
		}
	}
}
