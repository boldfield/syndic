package tui

import (
	"fmt"

	"github.com/boldfield/syndic/internal/wire"
)

// attachmentLines renders the admitted attachments for display in the chat tab,
// one line per attachment: path, size, and hash prefix. If webFileAllowed is true,
// an additional line indicates "web + file content".
func attachmentLines(attachments []wire.AttachmentRecord, webFileAllowed bool) []string {
	if len(attachments) == 0 {
		return nil
	}
	var lines []string
	for _, att := range attachments {
		hashPrefix := att.SHA256
		if len(hashPrefix) > 7 {
			hashPrefix = hashPrefix[:7]
		}
		line := fmt.Sprintf("  attachment %s %s %s", safeLine(att.Path), formatFileSize(att.ByteLen), hashPrefix)
		lines = append(lines, line)
	}
	if webFileAllowed {
		lines = append(lines, "  web + file content")
	}
	return lines
}

// formatFileSize returns a human-readable file size in bytes, KB or MB.
func formatFileSize(n int64) string {
	const (
		kb = 1024
		mb = kb * 1024
	)
	switch {
	case n < kb:
		return fmt.Sprintf("%dB", n)
	case n < mb:
		return fmt.Sprintf("%.1fKB", float64(n)/kb)
	default:
		return fmt.Sprintf("%.1fMB", float64(n)/mb)
	}
}
