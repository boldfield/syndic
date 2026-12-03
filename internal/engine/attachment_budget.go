package engine

import (
	"github.com/boldfield/syndic/internal/budget"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/prompt"
	"github.com/boldfield/syndic/internal/transport"
)

// attachmentBlockBytes is the length of the attachment block every request of
// a turn carries (v6 section 4, "What participants receive"): the note, the
// fences, the path labels and the content, as prompt.RenderAttachments
// renders them with a delimiter of the stand-in length. It is zero for a turn
// without attachments. Nothing is truncated or left out; a block that does
// not fit makes the request not fit. The separator that precedes the block in
// each request is counted with it.
func attachmentBlockBytes(atts []journal.AttachmentContent) int {
	sizes := make([]prompt.AttachmentSize, len(atts))
	for i, a := range atts {
		sizes[i] = prompt.AttachmentSize{Path: a.Path, ByteLen: len(a.Content)}
	}
	n := prompt.AttachmentBlockLen(sizes, len(standInToken))
	if n == 0 {
		return 0
	}
	return n + len(prompt.AttachmentSeparator)
}

// admissionPlus is admission for a request that also carries an attachment
// block of extra bytes. The admission bound stays a bound: it uses
// tokens_per_byte_max, never the estimate's bytes_per_token.
func (pb partBudget) admissionPlus(msgs []transport.Message, defs []transport.Tool, extra int) int {
	return budget.RequestAdmissionTokensPlusFor(pb.dialect, msgs, defs, extra, pb.tokensPerByteMax, pb.overheads)
}

// estimatePlus is estimate for a request that also carries an attachment
// block of extra bytes.
func (pb partBudget) estimatePlus(msgs []transport.Message, defs []transport.Tool, extra int) int {
	return budget.RequestEstimateTokensPlusFor(pb.dialect, msgs, defs, extra, pb.bytesPerToken, pb.overheads)
}
