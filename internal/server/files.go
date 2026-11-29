package server

import (
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/wire"
)

// buildFiles answers a files request through the engine's confined walk.
// The page is cut to the room one frame leaves for it, so the reply always
// fits; the server reads no file content and journals nothing.
func buildFiles(eng Engine, id string, req wire.FilesRequest) (*wire.FilesReply, error) {
	page, err := eng.EnumerateFiles(engine.FilesRequest{
		Workspace: req.Workspace,
		Query:     req.Query,
		Cursor:    req.Cursor,
		Limit:     req.Limit,
	}, engine.FilesBodyBudget(id))
	if err != nil {
		return nil, err
	}
	reply := &wire.FilesReply{
		Entries:    make([]wire.FileEntry, len(page.Entries)),
		NextCursor: page.NextCursor,
		Truncated:  page.Truncated,
	}
	for i, e := range page.Entries {
		reply.Entries[i] = wire.FileEntry{Path: e.Path, Size: e.Size}
	}
	return reply, nil
}

// attachmentRecords is the wire form of a turn's admitted attachments. They
// come from the journal's stored records, never from the live workspace file.
// The stored rows are re-verified against the turn's attachments hash, which
// also reads their bytes; that is deliberate, so a corrupted store is an
// error and not display data.
func attachmentRecords(atts []journal.Attachment) []wire.AttachmentRecord {
	if len(atts) == 0 {
		return nil
	}
	out := make([]wire.AttachmentRecord, len(atts))
	for i, a := range atts {
		out[i] = wire.AttachmentRecord{Path: a.Path, SHA256: a.SHA256, ByteLen: a.ByteLen, Ref: wire.ContentRef(a.SHA256)}
	}
	return out
}
