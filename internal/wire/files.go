package wire

// FilesRequest asks for one page of workspace files matching a query.
type FilesRequest struct {
	Workspace string  `json:"workspace"`
	Query     string  `json:"query"`
	Cursor    *string `json:"cursor,omitempty"`
	Limit     *int    `json:"limit,omitempty"`
}

// FileEntry represents one file in the workspace.
type FileEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// FilesReply is one page of files matching the query.
type FilesReply struct {
	Entries    []FileEntry `json:"entries"`
	NextCursor *string     `json:"next_cursor,omitempty"`
	Truncated  bool        `json:"truncated"`
}

// AttachmentRecord is an admitted attachment's metadata and content reference.
type AttachmentRecord struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	ByteLen int64  `json:"byte_len"`
	Ref     string `json:"ref"`
}
