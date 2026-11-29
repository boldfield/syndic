package server

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/wire"
)

const (
	maxFilesResults  = 200
	maxFilesExamined = 20000
	maxFilesLimit    = 200
)

// buildFiles enumerates files in a workspace matching a query.
// It performs confined traversal: no symlinks, no protected subtrees, no control or non-UTF8 names.
// It returns at most maxFilesResults, examined at most maxFilesExamined entries, and
// reports truncated when scan bound stops it.
func buildFiles(workspace, query, cursor *string, limit *int) (*wire.FilesReply, error) {
	ws := ""
	if workspace != nil {
		ws = *workspace
	}
	if ws == "" {
		return nil, &wire.Error{Code: wire.ErrorCodeBadRequest}
	}

	q := ""
	if query != nil {
		q = strings.ToLower(*query)
	}

	pageLimit := maxFilesResults
	if limit != nil {
		if *limit < 1 {
			return nil, &wire.Error{Code: wire.ErrorCodeBadRequest}
		}
		pageLimit = min(*limit, maxFilesLimit)
	}

	// Open the workspace directory
	wsPath := ws
	dirInfo, err := os.Stat(wsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return &wire.FilesReply{Entries: []wire.FileEntry{}}, nil
		}
		return nil, err
	}
	if !dirInfo.IsDir() {
		return nil, &wire.Error{Code: wire.ErrorCodeBadRequest}
	}

	// Parse cursor to find the starting point
	startPath := ""
	if cursor != nil {
		startPath = *cursor
	}

	// Walk the directory tree, skipping through cursor
	var entries []wire.FileEntry
	examined := 0
	truncated := false

	err = walkFiles(wsPath, "", q, startPath, &entries, &examined, pageLimit, &truncated)
	if err != nil {
		return nil, err
	}

	reply := &wire.FilesReply{Entries: entries, Truncated: truncated}

	// Set next cursor if there are more entries and we haven't hit truncation
	if len(entries) > 0 && !truncated {
		// Provide next cursor only if there might be more entries
		// For now, we provide the last path as cursor for simplicity
		last := entries[len(entries)-1].Path
		reply.NextCursor = &last
	}

	return reply, nil
}

// walkFiles recursively walks a directory tree, enumerating files matching the query.
// It respects confined walk rules: no symlinks, no protected paths, no control/non-UTF8 names.
func walkFiles(root, rel, query, skipUntil string, entries *[]wire.FileEntry, examined *int, limit int, truncated *bool) error {
	dirPath := filepath.Join(root, rel)

	// Try to open the directory
	dir, err := os.Open(dirPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		// Skip inaccessible directories silently (confined walk)
		return nil
	}
	defer func() { _ = dir.Close() }()

	// Read all entries
	entries_raw, err := dir.Readdirnames(-1)
	if err != nil {
		return nil
	}
	sort.Strings(entries_raw)

	for _, name := range entries_raw {
		// Check examination limit
		*examined++
		if *examined > maxFilesExamined {
			*truncated = true
			return nil
		}

		// Skip entries before cursor
		entryRel := filepath.Join(rel, name)
		if skipUntil != "" && entryRel <= skipUntil {
			continue
		}

		// Check if name contains control characters or is not valid UTF-8
		if !isValidUTF8Name(name) {
			continue
		}

		// Check if it matches a protected pattern
		if isProtectedPath(entryRel) {
			continue
		}

		entryPath := filepath.Join(root, entryRel)

		// Get file info without following symlinks
		info, err := os.Lstat(entryPath)
		if err != nil {
			continue
		}

		// Skip symlinks
		if info.IsDir() {
			// Skip protected directories silently
			if !isProtectedPath(entryRel) {
				// Recursively walk subdirectories
				if err := walkFiles(root, entryRel, query, skipUntil, entries, examined, limit, truncated); err != nil {
					return err
				}
			}
		} else if info.Mode().IsRegular() {
			// Check if file matches query (case-insensitive substring)
			if matchesQuery(entryRel, query) {
				// Add entry with forward slashes for path
				displayPath := strings.ReplaceAll(entryRel, string(filepath.Separator), "/")
				*entries = append(*entries, wire.FileEntry{
					Path: displayPath,
					Size: info.Size(),
				})
				if len(*entries) >= limit {
					return nil
				}
			}
		}
	}

	return nil
}

// isValidUTF8Name checks if a filename contains no control characters and is valid UTF-8.
func isValidUTF8Name(name string) bool {
	// Check if valid UTF-8
	if !utf8.ValidString(name) {
		return false
	}

	// Check for control characters
	for _, r := range name {
		if r < 32 || (r >= 127 && r < 160) {
			return false
		}
	}

	return true
}

// isProtectedPath checks if a path matches a protected pattern.
// Based on sandbox confined walk rules (typically .git, .svn, node_modules, etc.)
func isProtectedPath(path string) bool {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, part := range parts {
		if part == ".git" || part == ".svn" || part == ".hg" ||
			part == "node_modules" || part == ".terraform" ||
			part == "venv" || part == ".venv" {
			return true
		}
	}
	return false
}

// matchesQuery checks if a path matches the query as a case-insensitive substring.
func matchesQuery(path, query string) bool {
	if query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(path), strings.ToLower(query))
}
