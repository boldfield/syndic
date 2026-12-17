package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
)

// The check (v12 delta, section 2): the acceptance phase run without an engine.

const (
	// CheckHeader is the first line of the check's output.
	CheckHeader = "syndic-check/1"
	// maxCheckRefusals is the most refusals the check prints.
	maxCheckRefusals = 64
	// maxCheckLineBytes is the most bytes one printed refusal has.
	maxCheckLineBytes = 512
)

// CheckOptions are the inputs of CheckRoster.
type CheckOptions struct {
	// RosterPath is the roster file.
	RosterPath string
	// JournalPath is the journal whose marks are read, without migrating it.
	JournalPath string
	// Exec is the daemon's exec wiring, as a start gets it.
	Exec ExecOptions
	// NewAdapter is the adapter constructor of a start.
	NewAdapter func(p config.Participant, ep config.EndpointProfile) (transport.Adapter, string, error)
	// Context bounds the backend support probe, which takes what remains of
	// its deadline. Nil means no deadline.
	Context context.Context
}

// CheckRoster runs the acceptance phase for the roster file. It returns the
// SHA-256 of the buffer that was parsed when the roster is accepted. A
// refusal of the roster is a *RosterError; any other error is not one.
func CheckRoster(o CheckOptions) (string, error) {
	path, err := filepath.Abs(o.RosterPath)
	if err != nil {
		return "", fmt.Errorf("resolve roster path: %w", err)
	}
	file, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read roster file: %w", err)
	}
	ctx := o.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ex := o.Exec
	if newBackend := ex.NewBackend; newBackend != nil {
		ex.NewBackend = func(_ context.Context, sup sandbox.Supervisor, sys sandbox.SystemLocations) sandbox.Backend {
			return newBackend(ctx, sup, sys)
		}
	}
	e := &Engine{exec: ex, newAdapter: o.NewAdapter}
	in := e.AcceptInput(file)
	in.Marks = func() (journal.MCPMarks, error) {
		marks, err := journal.ReadMCPMarksReadOnly(o.JournalPath)
		if errors.Is(err, journal.ErrNoJournal) {
			return journal.MCPMarks{}, nil
		}
		return marks, err
	}
	if _, err := AcceptRoster(in); err != nil {
		return "", err
	}
	sum := sha256.Sum256(file)
	return hex.EncodeToString(sum[:]), nil
}

// CheckRefusalLines returns the lines the check prints under `refused <n>`:
// the refusals sanitized, sorted bytewise and cut at a character boundary,
// at most 64, the last being `… <m> more` when there are more.
func CheckRefusalLines(refusals []string) []string {
	lines := make([]string, len(refusals))
	for i, r := range refusals {
		lines[i] = sanitizeRefusal(r)
	}
	sort.Strings(lines)
	for i, l := range lines {
		lines[i] = cutAtRune(l, maxCheckLineBytes)
	}
	if len(lines) > maxCheckRefusals {
		more := len(lines) - (maxCheckRefusals - 1)
		lines = append(lines[:maxCheckRefusals-1], fmt.Sprintf("… %d more", more))
	}
	return lines
}

// sanitizeRefusal makes s valid UTF-8 and replaces every byte below 0x20 and
// the byte 0x7F with a space.
func sanitizeRefusal(s string) string {
	b := []byte(strings.ToValidUTF8(s, "�"))
	for i, c := range b {
		if c < 0x20 || c == 0x7F {
			b[i] = ' '
		}
	}
	return string(b)
}

// cutAtRune cuts s to at most n bytes without splitting a character.
func cutAtRune(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
