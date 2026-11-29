package engine

import (
	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
)

// journalAttachmentsToPrompt converts a slice of journal.Attachment to prompt.Attachment.
// Attachments are assumed to be sorted in ascending byte order of path.
func journalAttachmentsToPrompt(atts []journal.Attachment) []prompt.Attachment {
	out := make([]prompt.Attachment, len(atts))
	for i, a := range atts {
		out[i] = prompt.Attachment{Path: a.Path, Content: a.Content}
	}
	return out
}

// attachmentBlockBytes is the length of the attachment block every request of
// a turn carries (v6 section 4, "What participants receive"): the note, the
// fences, the path labels and the content, as prompt.RenderAttachments
// renders them with a delimiter of the stand-in length. It is zero for a turn
// without attachments. Nothing is truncated or left out; a block that does
// not fit makes the request not fit.
func attachmentBlockBytes(atts []journal.AttachmentContent) int {
	sizes := make([]prompt.AttachmentSize, len(atts))
	for i, a := range atts {
		sizes[i] = prompt.AttachmentSize{Path: a.Path, ByteLen: len(a.Content)}
	}
	return prompt.AttachmentBlockLen(sizes, len(standInToken))
}

// admissionPlus is admission for a request that also carries an attachment
// block of extra bytes. The admission bound stays a bound: it uses
// tokens_per_byte_max, never the estimate's bytes_per_token.
func (pb partBudget) admissionPlus(msgs []transport.Message, defs []transport.Tool, extra int) int {
	return budget.RequestAdmissionTokensPlus(msgs, defs, extra, pb.tokensPerByteMax, pb.overheads)
}

// estimatePlus is estimate for a request that also carries an attachment
// block of extra bytes.
func (pb partBudget) estimatePlus(msgs []transport.Message, defs []transport.Tool, extra int) int {
	return budget.RequestEstimateTokensPlus(msgs, defs, extra, pb.bytesPerToken, pb.overheads)
}
