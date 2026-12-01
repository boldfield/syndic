package tui

import (
	"fmt"

	"github.com/boldfield/syndic/internal/wire"
)

// webFileNote is shown beside an attachment when the turn record states that
// web and file content were combined (v6 section 4, Display).
const webFileNote = "web + file content"

// attachmentHashPrefix is how many hex digits of a content hash the chat shows.
const attachmentHashPrefix = 7

// hashPrefix shortens a hash for display. The hash comes from the wire, so the
// result is still raw text for SafeTextWithPrefix.
func hashPrefix(h string) string {
	if len(h) > attachmentHashPrefix {
		return h[:attachmentHashPrefix]
	}
	return h
}

// attachmentLines are the chat lines for a turn's admitted attachments, one
// per attachment: path, size and hash prefix from the stored record, not from
// any discovery listing, and the web + file content note when the turn record
// carries it. Every line is escaped and wrapped to width as content.
func attachmentLines(ti TurnInfo, width int) []string {
	var lines []string
	for _, a := range ti.Attachments {
		text := fmt.Sprintf("attachment %s %s %s", a.Path, formatAttachmentSize(a.ByteLen), hashPrefix(a.SHA256))
		if ti.WebFileAllowed {
			text += " " + webFileNote
		}
		lines = append(lines, SafeTextWithPrefix(text, width)...)
	}
	return lines
}

// attachmentRefs lists the content refs of a turn's attachments, which the
// transcript fetches to show the admitted bytes.
func attachmentRefs(ti TurnInfo) []string {
	var refs []string
	for _, a := range ti.Attachments {
		if a.Ref != "" {
			refs = append(refs, a.Ref)
		}
	}
	return refs
}

// attachmentContentLines are the transcript lines for a turn's attachments: a
// header per attachment and its admitted content as safe text, then the
// web + file content statement when the turn record carries it. The content is
// fetched by the record's ref, so the original bytes are what is shown.
func attachmentContentLines(ti TurnInfo, content *ContentCache, width int) []string {
	if len(ti.Attachments) == 0 {
		return nil
	}
	lines := []string{"attachments:"}
	for _, a := range ti.Attachments {
		lines = append(lines, attachmentHeader(a, width)...)
		lines = append(lines, SafeTextWithPrefix(attachmentBody(a, content), width)...)
	}
	if ti.WebFileAllowed {
		lines = append(lines, SafeTextWithPrefix(webFileNote, width)...)
	}
	return append(lines, "")
}

func attachmentHeader(a wire.AttachmentRecord, width int) []string {
	return SafeTextWithPrefix(fmt.Sprintf("%s (%s, %s)", a.Path, formatAttachmentSize(a.ByteLen), hashPrefix(a.SHA256)), width)
}

// attachmentBody is the raw text behind an attachment's ref, or a note saying
// why there is none.
func attachmentBody(a wire.AttachmentRecord, content *ContentCache) string {
	if a.Ref == "" {
		return "(no content)"
	}
	c := content.Get(a.Ref)
	switch {
	case !c.Ready:
		return "(loading…)"
	case c.Err != nil:
		return "(could not load: " + c.Err.Error() + ")"
	}
	return c.Data
}
