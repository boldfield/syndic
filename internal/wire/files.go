package wire

// FilesRequest asks for one page of files matching a query in a workspace.
type FilesRequest struct {
	Workspace string  `json:"workspace"`
	Query     string  `json:"query"`
	Cursor    *string `json:"cursor,omitempty"`
	Limit     *int    `json:"limit,omitempty"`
}

// FileEntry is one file entry in a files response.
type FileEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// FilesReply is one page of listed files.
type FilesReply struct {
	Entries    []FileEntry `json:"entries"`
	NextCursor *string     `json:"next_cursor,omitempty"`
	Truncated  bool        `json:"truncated,omitempty"`
}
