package wire

import (
	"github.com/boldfield/syndic/internal/candidate"
	"github.com/boldfield/syndic/internal/journal"
)

// AttachmentsForCandidate converts journal attachment records to candidate attachments
// for use in building candidate identities. The input is assumed to be in path order
// as returned by journal.TurnAttachments.
func AttachmentsForCandidate(stored []journal.Attachment) []candidate.Attachment {
	if len(stored) == 0 {
		return nil
	}
	out := make([]candidate.Attachment, len(stored))
	for i, att := range stored {
		out[i] = candidate.Attachment{
			Path:          att.Path,
			ContentSHA256: att.SHA256,
			ContentLen:    att.ByteLen,
		}
	}
	return out
}
