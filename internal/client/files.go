package client

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/boldfield/syndic/internal/wire"
)

// Files fetches one page of the workspace file list. A nil cursor starts the
// list; a nil limit asks for the server's largest page.
func (c *Client) Files(ctx context.Context, workspace, query string, cursor *string, limit *int) (*wire.FilesReply, error) {
	body, err := c.doRequest(ctx, wire.RequestFiles, wire.FilesRequest{
		Workspace: workspace, Query: query, Cursor: cursor, Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	var reply wire.FilesReply
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("unmarshal files reply: %w", err)
	}
	return &reply, nil
}

// AllFiles pages through the whole file list with the largest page. The list
// is partial when truncated is true, which is reported with it.
func (c *Client) AllFiles(ctx context.Context, workspace, query string) (entries []wire.FileEntry, truncated bool, err error) {
	return c.AllFilesPaged(ctx, workspace, query, wire.MaxFilesLimit)
}

// AllFilesPaged is AllFiles with pages of at most limit entries. A limit
// outside 1..wire.MaxFilesLimit is refused before anything is sent, and a
// cursor the server has already issued ends the walk as an error, so a
// looping server cannot hang the caller. truncated is true if any page said so.
func (c *Client) AllFilesPaged(ctx context.Context, workspace, query string, limit int) (entries []wire.FileEntry, truncated bool, err error) {
	if limit < 1 || limit > wire.MaxFilesLimit {
		return nil, false, fmt.Errorf("limit %d outside 1..%d", limit, wire.MaxFilesLimit)
	}
	var cursor *string
	seen := map[string]bool{}
	for {
		page, err := c.Files(ctx, workspace, query, cursor, &limit)
		if err != nil {
			return nil, false, err
		}
		if len(page.Entries) > limit {
			return nil, false, fmt.Errorf("server returned %d entries, exceeding requested limit of %d", len(page.Entries), limit)
		}
		entries = append(entries, page.Entries...)
		truncated = truncated || page.Truncated
		if page.NextCursor == nil {
			return entries, truncated, nil
		}
		if seen[*page.NextCursor] {
			return nil, false, fmt.Errorf("server repeated files cursor")
		}
		seen[*page.NextCursor] = true
		cursor = page.NextCursor
	}
}
