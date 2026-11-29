package server

import (
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/wire"
)

// buildFiles answers a files request from the engine: regular files in the
// workspace matching a query.
func buildFiles(e Engine, id string, workspace string, query string, cursor *string, limit *int) (*wire.FilesReply, error) {
	maxBody := engine.FilesBodyBudget(id)
	page, err := e.EnumerateFiles(engine.FilesRequest{
		Workspace: workspace,
		Query:     query,
		Cursor:    cursor,
		Limit:     limit,
	}, maxBody)
	if err != nil {
		return nil, err
	}

	entries := make([]wire.FileEntry, len(page.Entries))
	for i, entry := range page.Entries {
		entries[i] = wire.FileEntry{
			Path: entry.Path,
			Size: entry.Size,
		}
	}

	return &wire.FilesReply{
		Entries:    entries,
		NextCursor: page.NextCursor,
		Truncated:  page.Truncated,
	}, nil
}
