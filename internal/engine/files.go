package engine

import (
	"encoding/json"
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
	maxFrameSize     = 65536 // Approximate frame cap
)

// EnumerateFiles lists files matching a query within a confined workspace.
// It respects the confined walk rules: no symlinks, no protected paths, no control/non-UTF8 names.
// At most maxFilesResults are returned, at most maxFilesExamined entries are examined per request,
// and the encoded response is bounded to fit one frame.
// Pagination uses the last returned path as the cursor.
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
	state := &enumerationState{
		query:       queryStr,
		cursor:      cursorStr,
		limit:       pageLimit,
		maxExamined: maxFilesExamined,
		workspace:   c,
		queryLower:  queryStr,
	}

	enumerateFilesList(c, pathStr, state)

	reply := &wire.FilesReply{
		Entries:   state.entries,
		Truncated: state.truncated,
	}

	// Set next cursor only if we have results and stopped due to limit (not truncation)
	// Never send next_cursor when truncated is true
	if len(state.entries) > 0 && !state.truncated && state.hasMore {
		last := state.entries[len(state.entries)-1].Path
		reply.NextCursor = ptrString(last)
	}

	return reply, nil
}

type enumerationState struct {
	query       string
	cursor      string
	limit       int
	maxExamined int
	workspace   *workspace.Confined
	queryLower  string

	entries   []wire.FileEntry
	examined  int
	truncated bool
	hasMore   bool // set when we stopped due to limit and more entries remain
}

// enumerateFilesList recursively enumerates all files in a directory tree.
// Files are visited in depth-first lexicographic order.
// The cursor is used to skip to the first entry after the cursor.
func enumerateFilesList(c *workspace.Confined, root string, state *enumerationState) {
	// Examine the root directory
	ex, err := c.Examine(root)
	if err != nil {
		return // Skip inaccessible directories
	}

	if !ex.IsDir {
		return // Not a directory
	}

	// Sort entries for deterministic ordering
	sort.Slice(ex.Entries, func(i, j int) bool {
		return ex.Entries[i].Name < ex.Entries[j].Name
	})

	for _, entry := range ex.Entries {
		// Build the full relative path with forward slashes
		var entryRel string
		if root == "." {
			entryRel = entry.Name
		} else {
			entryRel = root + "/" + entry.Name
		}

		// Check if name contains control characters or is not valid UTF-8
		if !isValidName(entry.Name) {
			continue
		}

		// Count this entry as examined
		state.examined++
		if state.examined > state.maxExamined {
			state.truncated = true
			return
		}

		// Process based on type
		switch entry.Type {
		case "f":
			// Regular file - skip if we've already returned it (cursor pagination)
			if state.cursor != "" && entryRel <= state.cursor {
				continue
			}

			// Check if it matches query and add to results
			if matchesQuery(entryRel, state.queryLower) {
				// Get file size using Stat
				info, err := c.Stat(entryRel)
				if err == nil {
					newEntry := wire.FileEntry{
						Path: entryRel,
						Size: info.Size(),
					}
					state.entries = append(state.entries, newEntry)

					// Check if we've hit the limit
					if len(state.entries) >= state.limit {
						// We hit the limit; check if there might be more
						state.hasMore = true
						return
					}

					// Check frame size (approximate)
					if len(state.entries) > 0 {
						if data, err := json.Marshal(state.entries); err == nil && len(data) > maxFrameSize {
							// Frame would be too large; treat as if we hit limit
							state.entries = state.entries[:len(state.entries)-1]
							state.hasMore = true
							return
						}
					}
				}
			}
		case "d":
			// Directory - always recurse, even if the directory path itself <= cursor
			// because there might be files inside with paths > cursor
			enumerateFilesList(c, entryRel, state)

			// Check if we need to stop after recursion
			if state.truncated || (len(state.entries) >= state.limit && state.hasMore) {
				return
			}
		}
		// Ignore symlinks (type == "l") and other types (type == "o")
	}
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
func matchesQuery(path, queryLower string) bool {
	if queryLower == "" {
		return true
	}
	return strings.Contains(strings.ToLower(path), queryLower)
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
// The workspace parameter is the workspace path relative to the engine's root (e.g., ".", "src").
// Files are enumerated using the roster's protected patterns for confinement.
func (e *Engine) EnumerateFiles(workspacePath, query, cursor *string, limit *int) (*wire.FilesReply, error) {
	e.mu.Lock()
	patterns := []string{}
	if e.roster != nil && e.roster.Tools != nil {
		patterns = e.roster.Tools.ProtectedPaths
	}
	e.mu.Unlock()

	// Use the current working directory as the workspace root.
	workspaceRoot := "."

	// Open the workspace with confined walk using the roster's protected patterns
	ws, err := workspace.OpenConfined(workspaceRoot, patterns)
	if err != nil {
		// If we can't open the workspace, return an error
		return nil, err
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
