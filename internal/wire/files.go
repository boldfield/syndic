package wire

// RequestFiles is the request type of the workspace file list (v6 section 3).
const RequestFiles = "files"

// FilesRequest asks for one page of the regular files of a workspace whose
// path contains Query, case-insensitively. Limit is at most MaxFilesLimit.
type FilesRequest struct {
	Workspace string  `json:"workspace"`
	Query     string  `json:"query"`
	Cursor    *string `json:"cursor,omitempty"`
	Limit     *int    `json:"limit,omitempty"`
}

// MaxFilesLimit is the largest page a files request may ask for.
const MaxFilesLimit = 200

// FileEntry is one listed file: its workspace-relative path, with "/"
// separators, and its size in bytes.
type FileEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// FilesReply is one page of the file list. NextCursor continues the list.
// Truncated is true when the list is partial because the scan bound, or a
// frame that could not carry a match, stopped it.
type FilesReply struct {
	Entries    []FileEntry `json:"entries"`
	NextCursor *string     `json:"next_cursor,omitempty"`
	Truncated  bool        `json:"truncated"`
}

// AttachmentRecord is one attachment as the engine admitted it at submit
// (v6 section 4): the stored record, not the live file. Ref is a content ref
// that the content request pages to the exact admitted bytes.
type AttachmentRecord struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	ByteLen int64  `json:"byte_len"`
	Ref     string `json:"ref"`
}
