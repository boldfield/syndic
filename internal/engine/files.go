package engine

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/wire"
	"github.com/boldfield/syndic/internal/workspace"
)

const (
	maxFilesResults  = 200
	maxFilesExamined = 20000
	maxFilesLimit    = 200
)

// EnumerateFiles lists files matching a query within a confined workspace.
// It respects the confined walk rules: no symlinks, no protected paths, no control/non-UTF8 names.
// At most maxFilesResults are returned, and at most maxFilesExamined entries are examined.
// The function returns truncated=true when the scan bound stops it.
// path is the directory to list files from (relative to the workspace root; "" or "." means root).
// All results are returned in depth-first lexicographic order. Pagination uses the last
// returned path as the cursor.
func EnumerateFiles(c *workspace.Confined, path, query, cursor *string, limit *int) (*wire.FilesReply, error) {
	pathStr := "."
	if path != nil && *path != "" {
		pathStr = *path
	}

	// Validate that path is relative and doesn't escape the workspace
	if err := validateFileListPath(pathStr); err != nil {
		return nil, &wire.Error{Code: wire.ErrorCodeBadRequest}
	}

	queryStr := ""
	if query != nil {
		queryStr = strings.ToLower(*query)
	}

	pageLimit := maxFilesResults
	if limit != nil {
		if *limit < 1 || *limit > maxFilesLimit {
			return nil, &wire.Error{Code: wire.ErrorCodeBadRequest}
		}
		pageLimit = *limit
	}

	cursorStr := ""
	if cursor != nil {
		cursorStr = *cursor
	}

	// Enumerate files using confined walk
	var entries []wire.FileEntry
	examined := 0
	truncated := false

	err := enumerateFilesList(c, pathStr, queryStr, cursorStr, &entries, &examined, pageLimit, &truncated)
	if err != nil {
		// Don't expose internal filesystem errors; return empty list
		return &wire.FilesReply{Entries: []wire.FileEntry{}, Truncated: false}, nil
	}

	reply := &wire.FilesReply{
		Entries:   entries,
		Truncated: truncated,
	}

	// Set next cursor if there are more entries and we haven't hit truncation
	// When truncated, don't send a cursor as the scan bound was hit
	if len(entries) > 0 && !truncated {
		// Last entry path becomes the next cursor
		last := entries[len(entries)-1].Path
		reply.NextCursor = ptrString(last)
	}

	return reply, nil
}

// enumerateFilesList recursively enumerates all files in a directory tree, respecting pagination.
// Files are visited in depth-first lexicographic order. Directories are traversed in sorted order.
// The cursor is used to skip files lexicographically up to and including the cursor path.
func enumerateFilesList(c *workspace.Confined, root, query, cursor string, entries *[]wire.FileEntry, examined *int, limit int, truncated *bool) error {
	// Examine the root directory
	ex, err := c.Examine(root)
	if err != nil {
		// Silently skip inaccessible directories (confined walk behavior)
		return nil
	}

	if !ex.IsDir {
		// Not a directory, can't enumerate
		return nil
	}

	// Sort entries for deterministic ordering
	sort.Slice(ex.Entries, func(i, j int) bool {
		return ex.Entries[i].Name < ex.Entries[j].Name
	})

	for _, entry := range ex.Entries {
		// Check examination limit (count before we evaluate the entry)
		*examined++
		if *examined > maxFilesExamined {
			*truncated = true
			return nil
		}

		// Build the full relative path with forward slashes
		var entryRel string
		if root == "." {
			entryRel = entry.Name
		} else {
			entryRel = root + "/" + entry.Name
		}

		// Skip entries before the cursor (lexicographic order)
		if cursor != "" && entryRel <= cursor {
			continue
		}

		// Check if name contains control characters or is not valid UTF-8
		if !isValidName(entry.Name) {
			continue
		}

		// Process based on type
		switch entry.Type {
		case "f":
			// Regular file - check if it matches query and add to results
			if matchesQuery(entryRel, query) {
				// Get file size using Stat
				info, err := c.Stat(entryRel)
				if err == nil {
					*entries = append(*entries, wire.FileEntry{
						Path: entryRel,
						Size: info.Size(),
					})
					if len(*entries) >= limit {
						return nil
					}
				}
			}
		case "d":
			// Directory - recurse into it
			if err := enumerateFilesList(c, entryRel, query, cursor, entries, examined, limit, truncated); err != nil {
				return err
			}
			// Check if we've filled the limit or hit truncation
			if len(*entries) >= limit || *truncated {
				return nil
			}
		}
		// Ignore symlinks (type == "l") and other types (type == "o")
	}

	return nil
}

// isValidName checks if a filename contains no control characters and is valid UTF-8.
func isValidName(name string) bool {
	// Check if valid UTF-8
	if !utf8.ValidString(name) {
		return false
	}

	// Check for control characters (C0, DEL, C1 controls)
	for _, r := range name {
		if r < 32 || r == 127 || (r >= 128 && r < 160) {
			return false
		}
	}

	return true
}

// matchesQuery checks if a path matches the query as a case-insensitive substring.
func matchesQuery(path, query string) bool {
	if query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(path), query)
}

// validateFileListPath validates that a path is relative and doesn't escape.
func validateFileListPath(path string) error {
	if path == "" || path == "." {
		return nil // Root is valid
	}
	if strings.HasPrefix(path, "/") {
		return &wire.Error{Code: wire.ErrorCodeBadRequest}
	}
	if strings.Contains(path, "..") {
		return &wire.Error{Code: wire.ErrorCodeBadRequest}
	}
	return nil
}

func ptrString(s string) *string {
	return &s
}

// EnumerateFiles is an Engine method that lists files within the engine's confined workspace.
// The workspace parameter is relative to the engine's workspace root (e.g., ".", "src", "docs/api").
// Files are enumerated using the roster's protected patterns for confinement.
func (e *Engine) EnumerateFiles(workspacePath, query, cursor *string, limit *int) (*wire.FilesReply, error) {
	e.mu.Lock()
	patterns := []string{}
	if e.roster != nil && e.roster.Tools != nil {
		patterns = e.roster.Tools.ProtectedPaths
	}
	e.mu.Unlock()

	// For now, use the current working directory as the workspace root.
	// In a real deployment, this would be configured or determined from the run context.
	workspaceRoot := "."

	// Open the workspace with confined walk using the roster's protected patterns
	ws, err := workspace.OpenConfined(workspaceRoot, patterns)
	if err != nil {
		// If we can't open the workspace, return an empty list
		return &wire.FilesReply{Entries: []wire.FileEntry{}, Truncated: false}, nil
	}
	defer func() { _ = ws.Close() }()

	// Convert the workspace field to a path, or use "." if not provided
	pathStr := "."
	if workspacePath != nil && *workspacePath != "" {
		pathStr = *workspacePath
	}

	// Delegate to the focused helper
	return EnumerateFiles(ws, ptrString(pathStr), query, cursor, limit)
}
