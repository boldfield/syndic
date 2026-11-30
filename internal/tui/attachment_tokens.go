package tui

import (
	"sort"
	"strings"
)

// AttachmentToken represents a chosen attachment in the input.
type AttachmentToken struct {
	Path string
}

// TokenPos represents the position of a token in the input text.
type TokenPos struct {
	Start int    // start rune index
	End   int    // end rune index (exclusive)
	Path  string // the attachment path
}

// PendingAttachments tracks the files the next submit will attach, with reference counts
// for duplicate tokens. Each token insertion increments the ref count; deletion decrements it.
// A path remains in the set only while its ref count > 0.
type PendingAttachments struct {
	refs map[string]int // map of path -> token reference count
}

// NewPendingAttachments creates a new empty pending attachment set.
func NewPendingAttachments() *PendingAttachments {
	return &PendingAttachments{refs: make(map[string]int)}
}

// Add increments the reference count for a path, adding it to the set if new.
func (pa *PendingAttachments) Add(path string) {
	if pa.refs == nil {
		pa.refs = make(map[string]int)
	}
	pa.refs[path]++
}

// Remove decrements the reference count for a path, removing it from the set when it reaches 0.
func (pa *PendingAttachments) Remove(path string) {
	if pa.refs == nil || pa.refs[path] <= 1 {
		delete(pa.refs, path)
	} else {
		pa.refs[path]--
	}
}

// Paths returns a sorted list of all pending attachment paths (one per unique path, regardless of ref count).
func (pa *PendingAttachments) Paths() []string {
	if pa.refs == nil {
		return nil
	}
	var result []string
	for path := range pa.refs {
		result = append(result, path)
	}
	sort.Strings(result)
	return result
}

// Count returns the number of unique pending attachment paths.
func (pa *PendingAttachments) Count() int {
	if pa.refs == nil {
		return 0
	}
	return len(pa.refs)
}

// RefCount returns the reference count (number of tokens) for a path.
func (pa *PendingAttachments) RefCount(path string) int {
	if pa.refs == nil {
		return 0
	}
	return pa.refs[path]
}

// Has checks if a path is in the pending attachment set.
func (pa *PendingAttachments) Has(path string) bool {
	if pa.refs == nil {
		return false
	}
	return pa.refs[path] > 0
}

// Clear removes all pending attachments.
func (pa *PendingAttachments) Clear() {
	pa.refs = make(map[string]int)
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
