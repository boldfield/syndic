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
		want           []string
	}{
		{
			name:           "no attachments",
			attachments:    nil,
			webFileAllowed: false,
			want:           nil,
		},
		{
			name: "single attachment",
			attachments: []wire.AttachmentRecord{
				{Path: "file.txt", SHA256: "abcdef1234567890", ByteLen: 1024},
			},
			webFileAllowed: false,
			want: []string{
				"  attachment file.txt 1.0KB abcdef1",
			},
		},
		{
			name: "multiple attachments",
			attachments: []wire.AttachmentRecord{
				{Path: "a.txt", SHA256: "aaaaaaaaaaaaaaaa", ByteLen: 512},
				{Path: "b.go", SHA256: "bbbbbbbbbbbbbbbb", ByteLen: 2048},
			},
			webFileAllowed: false,
			want: []string{
				"  attachment a.txt 512B aaaaaaa",
				"  attachment b.go 2.0KB bbbbbbb",
			},
		},
		{
			name: "attachment with web+file",
			attachments: []wire.AttachmentRecord{
				{Path: "data.json", SHA256: "cccccccccccccccc", ByteLen: 4096},
			},
			webFileAllowed: true,
			want: []string{
				"  attachment data.json 4.0KB ccccccc",
				"  web + file content",
			},
		},
		{
			name: "large file",
			attachments: []wire.AttachmentRecord{
				{Path: "large.bin", SHA256: "dddddddddddddddd", ByteLen: 2500000},
			},
			webFileAllowed: false,
			want: []string{
				"  attachment large.bin 2.4MB ddddddd",
			},
		},
		{
			name: "file with special chars",
			attachments: []wire.AttachmentRecord{
				{Path: "file\x1b[32m.txt", SHA256: "eeeeeeeeeeeeeeee", ByteLen: 100},
			},
			webFileAllowed: false,
			want: []string{
				"  attachment file\\x1b[32m.txt 100B eeeeeee",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := attachmentLines(tt.attachments, tt.webFileAllowed)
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

func TestFormatFileSize(t *testing.T) {
	tests := []struct {
		size int64
		want string
	}{
		{0, "0B"},
		{512, "512B"},
		{1024, "1.0KB"},
		{1536, "1.5KB"},
		{1048576, "1.0MB"},
		{2621440, "2.5MB"},
	}

	for _, tt := range tests {
		t.Run(strings.Join([]string{tt.want}, ""), func(t *testing.T) {
			got := formatFileSize(tt.size)
			if got != tt.want {
				t.Errorf("formatFileSize(%d) = %q, want %q", tt.size, got, tt.want)
			}
		})
	}
}
