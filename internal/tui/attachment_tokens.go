package tui

import (
	"strings"
)

// AttachmentToken represents a chosen attachment in the input.
type AttachmentToken struct {
	Path string
}

// PendingAttachments tracks the files the next submit will attach, indexed by path.
type PendingAttachments struct {
	paths map[string]bool // map of path -> true for each attached path
}

// NewPendingAttachments creates a new empty pending attachment set.
func NewPendingAttachments() *PendingAttachments {
	return &PendingAttachments{paths: make(map[string]bool)}
}

// Add adds a path to the pending attachment set.
func (pa *PendingAttachments) Add(path string) {
	pa.paths[path] = true
}

// Remove removes a path from the pending attachment set.
func (pa *PendingAttachments) Remove(path string) {
	delete(pa.paths, path)
}

// Paths returns a sorted list of all pending attachment paths.
func (pa *PendingAttachments) Paths() []string {
	var result []string
	for path := range pa.paths {
		result = append(result, path)
	}
	// Sort for deterministic output and consistent display order
	for i := 0; i < len(result); i++ {
		for j := i + 1; j < len(result); j++ {
			if result[j] < result[i] {
				result[i], result[j] = result[j], result[i]
			}
		}
	}
	return result
}

// Count returns the number of unique pending attachments.
func (pa *PendingAttachments) Count() int {
	return len(pa.paths)
}

// Has checks if a path is in the pending attachment set.
func (pa *PendingAttachments) Has(path string) bool {
	return pa.paths[path]
}

// Clear removes all pending attachments.
func (pa *PendingAttachments) Clear() {
	pa.paths = make(map[string]bool)
}

// SerializeToken converts a path to its attachment token text representation.
// Returns @path for simple paths or @"..." for paths requiring quoting.
func SerializeToken(path string) string {
	if isSimplePath(path) {
		return "@" + path
	}
	return "@" + quoteTokenPath(path)
}

// isSimplePath checks if a path contains only simple characters (letters, digits, . _ - /).
func isSimplePath(path string) bool {
	for _, r := range path {
		if !isSimpleChar(r) {
			return false
		}
	}
	return true
}

// isSimpleChar checks if a rune is allowed in a simple attachment token.
func isSimpleChar(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '-' || r == '/'
}

// quoteTokenPath escapes a path for use in @"..." token format.
// Backslashes and quotes are escaped with a backslash.
func quoteTokenPath(path string) string {
	var result strings.Builder
	result.WriteRune('"')
	for _, r := range path {
		if r == '\\' || r == '"' {
			result.WriteRune('\\')
		}
		result.WriteRune(r)
	}
	result.WriteRune('"')
	return result.String()
}

// UnquoteTokenPath unescapes a quoted path from @"..." token format.
// Returns the unescaped path and a flag indicating if it was successfully unquoted.
func UnquoteTokenPath(quoted string) (string, bool) {
	if len(quoted) < 2 || quoted[0] != '"' || quoted[len(quoted)-1] != '"' {
		return "", false
	}
	var result strings.Builder
	for i := 1; i < len(quoted)-1; i++ {
		if quoted[i] == '\\' && i+1 < len(quoted)-1 {
			next := quoted[i+1]
			if next == '\\' || next == '"' {
				result.WriteByte(next)
				i++
				continue
			}
		}
		result.WriteByte(quoted[i])
	}
	return result.String(), true
}

// ExtractTokenPaths extracts all attachment token paths from input text.
// A token is recognized as @path (simple) or @"..." (quoted).
// Only tokens that were added to pending are considered real attachments;
// typed @ words are plain text and ignored.
func ExtractTokenPaths(text string, pending *PendingAttachments) []string {
	var paths []string
	seen := make(map[string]bool)

	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		if runes[i] == '@' && i+1 < len(runes) {
			// Check for quoted token @"..."
			if runes[i+1] == '"' {
				j := i + 2
				escaped := false
				for j < len(runes) {
					if escaped {
						escaped = false
						j++
						continue
					}
					if runes[j] == '\\' {
						escaped = true
						j++
						continue
					}
					if runes[j] == '"' {
						quoted := string(runes[i+1 : j+1])
						if path, ok := UnquoteTokenPath(quoted); ok && pending.Has(path) && !seen[path] {
							paths = append(paths, path)
							seen[path] = true
						}
						i = j
						break
					}
					j++
				}
			} else {
				// Check for simple token @path
				j := i + 1
				for j < len(runes) && isSimpleChar(runes[j]) {
					j++
				}
				if j > i+1 {
					path := string(runes[i+1 : j])
					if pending.Has(path) && !seen[path] {
						paths = append(paths, path)
						seen[path] = true
					}
					i = j - 1
				}
			}
		}
	}

	return paths
}
