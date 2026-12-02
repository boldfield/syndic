// Package instructions holds the checks every standing-instruction file
// passes before it is used (v15 sections 2 and 3). It knows nothing of the
// engine, the journal or the wire.
package instructions

import (
	"fmt"
)

// Limits of the `workspace_files` list and of a file name (v15 section 2).
const (
	MaxNames   = 8
	MaxNameLen = 64
)

// Limits of `max_bytes` (v15 section 2).
const (
	MinMaxBytes     = 1
	MaxMaxBytes     = 262144
	DefaultMaxBytes = 32768
)

// ValidName reports whether name matches [A-Za-z0-9._-]{1,64} and is not "."
// or "..".
func ValidName(name string) bool {
	if len(name) < 1 || len(name) > MaxNameLen || name == "." || name == ".." {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// ValidateNames checks a `workspace_files` list: at most eight names, each a
// valid name, none given twice. It touches no file.
func ValidateNames(names []string) error {
	if len(names) > MaxNames {
		return fmt.Errorf("at most %d names", MaxNames)
	}
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if !ValidName(n) {
			return fmt.Errorf("name %q is not a valid file name", n)
		}
		if seen[n] {
			return fmt.Errorf("name %q given twice", n)
		}
		seen[n] = true
	}
	return nil
}

// ValidMaxBytes reports whether n is an allowed `max_bytes`.
func ValidMaxBytes(n int64) bool { return n >= MinMaxBytes && n <= MaxMaxBytes }
