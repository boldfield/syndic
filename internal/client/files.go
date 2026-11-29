package client

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/wire"
)

// Files retrieves one page of workspace files matching a query.
func (c *Client) Files(ctx context.Context, workspace string, query string, cursor *string, limit *int) (*wire.FilesReply, error) {
	var reply wire.FilesReply
	req := wire.FilesRequest{
		Workspace: workspace,
		Query:     query,
		Cursor:    cursor,
		Limit:     limit,
	}
	body, err := c.doRequest(ctx, wire.RequestFiles, req)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("unmarshal files reply: %w", err)
	}
	return &reply, nil
}

// AllFiles pages through all matching files for a workspace, stopping when no next_cursor is returned.
// It rejects a cursor the server has already issued, so a looping server cannot hang the caller.
func (c *Client) AllFiles(ctx context.Context, workspace string, query string) ([]wire.FileEntry, error) {
	return c.AllFilesPaged(ctx, workspace, query, engine.MaxFilesLimit)
}

// AllFilesPaged is AllFiles with an explicit page size (1 to MaxFilesLimit).
func (c *Client) AllFilesPaged(ctx context.Context, workspace string, query string, limit int) ([]wire.FileEntry, error) {
	if limit < 1 || limit > engine.MaxFilesLimit {
		return nil, fmt.Errorf("limit must be between 1 and %d: %d", engine.MaxFilesLimit, limit)
	}
	var allEntries []wire.FileEntry
	var cursor *string
	seen := map[string]bool{}

	for {
		reply, err := c.Files(ctx, workspace, query, cursor, &limit)
		if err != nil {
			return nil, fmt.Errorf("fetch files page: %w", err)
		}
		allEntries = append(allEntries, reply.Entries...)
		if reply.NextCursor == nil {
			break
		}
		if seen[*reply.NextCursor] {
			return nil, fmt.Errorf("server returned repeated cursor: %s", *reply.NextCursor)
		}
		seen[*reply.NextCursor] = true
		cursor = reply.NextCursor
	}

	return allEntries, nil
}
