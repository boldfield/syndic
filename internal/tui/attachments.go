package tui

import (
	"fmt"

	"github.com/boldfield/syndic/internal/wire"
)

// attachmentLines renders the admitted attachments for display in the chat tab,
// one line per attachment: path, size, and hash prefix. If webFileAllowed is true,
// an additional line indicates "web + file content". Output is wrapped to width
// using SafeTextWithPrefix.
func attachmentLines(attachments []wire.AttachmentRecord, webFileAllowed bool, width int) []string {
	if len(attachments) == 0 && !webFileAllowed {
		return nil
	}
	var lines []string
	for _, att := range attachments {
		hashPrefix := att.SHA256
		if len(hashPrefix) > 7 {
			hashPrefix = hashPrefix[:7]
		}
		hashPrefix = safeLine(hashPrefix)
		line := fmt.Sprintf("attachment %s %s %s", safeLine(att.Path), formatAttachmentSize(att.ByteLen), hashPrefix)
		lines = append(lines, SafeTextWithPrefix(line, width)...)
	}
	if webFileAllowed {
		lines = append(lines, SafeTextWithPrefix("web + file content", width)...)
	}
	return lines
}
