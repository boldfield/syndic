package instructions

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"github.com/boldfield/syndic/internal/history"
)

// SnapshotPreamble is the first line of a snapshot document (v15 section 6).
const SnapshotPreamble = "syndic-instructions/v1\n"

// States of a source (v15 section 3).
const (
	StateSent     = "sent"
	StateAbsent   = "absent"
	StateWithheld = "withheld"
)

// Details of an absent source (v15 section 3).
const (
	AbsentMissing     = "missing"
	AbsentEmpty       = "empty"
	AbsentNoWorkspace = "no_workspace"
)

// Reasons a source is withheld, beyond those of ReadFile and CheckText
// (v15 sections 3 and 4).
const (
	ReasonSymlink           = "symlink"
	ReasonRootUnavailable   = "root_unavailable"
	ReasonExposed           = "exposed"
	ReasonLinked            = "linked"
	ReasonNotAccepted       = "not_accepted"
	ReasonChanged           = "changed"
	ReasonAcceptanceInvalid = "acceptance_invalid"
)

// Entry is one configured source's outcome in a turn's snapshot. Detail is the
// absent detail or the withheld reason, else empty. SHA256 and Length are set
// only for a sent source; Acceptance only for a sent workspace source.
type Entry struct {
	Kind       string
	Name       string
	State      string
	Detail     string
	SHA256     string // lower-case hex
	Length     int
	Acceptance string
}

// SentEntry returns the entry of a sent source whose bytes are data.
// Acceptance is the current acceptance's row id for a workspace source and
// empty for the user source.
func SentEntry(kind, name string, data []byte, acceptance string) Entry {
	sum := sha256.Sum256(data)
	return Entry{
		Kind: kind, Name: name, State: StateSent,
		SHA256: hex.EncodeToString(sum[:]), Length: len(data), Acceptance: acceptance,
	}
}

var snapshotFieldNames = map[string]bool{
	"kind": true, "name": true, "state": true, "detail": true,
	"sha256": true, "length": true, "acceptance": true,
}

var absentDetails = map[string]bool{AbsentMissing: true, AbsentEmpty: true, AbsentNoWorkspace: true}

// withheldReasons maps each reason to whether the user source may have it
// and whether a workspace source may.
var withheldReasons = map[string]struct{ user, workspace bool }{
	ReasonSymlink:           {true, true},
	ReasonNotRegular:        {true, true},
	ReasonTooLarge:          {true, true},
	ReasonNotText:           {true, true},
	ReasonControlCharacters: {true, true},
	ReasonUnreadable:        {true, true},
	ReasonRootUnavailable:   {false, true},
	ReasonExposed:           {true, false},
	ReasonLinked:            {true, false},
	ReasonNotAccepted:       {false, true},
	ReasonChanged:           {false, true},
	ReasonAcceptanceInvalid: {false, true},
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ValidateEntry checks that an entry is one a snapshot can hold.
func ValidateEntry(e Entry) error {
	switch e.Kind {
	case KindUser:
		if e.Name != "" {
			return errors.New("the user source has no name")
		}
	case KindWorkspace:
		if !ValidName(e.Name) {
			return fmt.Errorf("name %q is not a valid file name", e.Name)
		}
	default:
		return fmt.Errorf("invalid kind %q", e.Kind)
	}
	user := e.Kind == KindUser
	switch e.State {
	case StateSent:
		if e.Detail != "" {
			return errors.New("a sent source has no detail")
		}
		if !isLowerHex64(e.SHA256) {
			return fmt.Errorf("invalid sha256 %q", e.SHA256)
		}
		if e.Length < 1 || e.Length > MaxMaxBytes {
			return fmt.Errorf("invalid length %d", e.Length)
		}
		if user && e.Acceptance != "" {
			return errors.New("the user source has no acceptance")
		}
		if !user && e.Acceptance == "" {
			return errors.New("a sent workspace source names its acceptance")
		}
		return nil
	case StateAbsent:
		if !absentDetails[e.Detail] || (user && e.Detail == AbsentNoWorkspace) {
			return fmt.Errorf("invalid absent detail %q", e.Detail)
		}
	case StateWithheld:
		r, ok := withheldReasons[e.Detail]
		if !ok || (user && !r.user) || (!user && !r.workspace) {
			return fmt.Errorf("invalid withheld reason %q", e.Detail)
		}
	default:
		return fmt.Errorf("invalid state %q", e.State)
	}
	if e.SHA256 != "" || e.Length != 0 || e.Acceptance != "" {
		return fmt.Errorf("a %s source carries no hash, length or acceptance", e.State)
	}
	return nil
}

func sentValue(e Entry, s string) []byte {
	if e.State != StateSent {
		return nil
	}
	return []byte(s)
}

// SnapshotBytes returns the canonical snapshot document of the configured
// sources, in order (v15 section 6). It refuses an entry that is not valid.
func SnapshotBytes(entries []Entry) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(SnapshotPreamble)
	for i, e := range entries {
		if err := ValidateEntry(e); err != nil {
			return nil, fmt.Errorf("source %d: %w", i, err)
		}
		history.WriteField(&buf, "kind", []byte(e.Kind))
		history.WriteField(&buf, "name", []byte(e.Name))
		history.WriteField(&buf, "state", []byte(e.State))
		history.WriteField(&buf, "detail", []byte(e.Detail))
		history.WriteField(&buf, "sha256", sentValue(e, e.SHA256))
		history.WriteField(&buf, "length", sentValue(e, strconv.Itoa(e.Length)))
		history.WriteField(&buf, "acceptance", []byte(e.Acceptance))
	}
	return buf.Bytes(), nil
}

// InstructionsHash returns the hex SHA-256 of a snapshot document: the
// turn's instructions_hash.
func InstructionsHash(doc []byte) string {
	sum := sha256.Sum256(doc)
	return hex.EncodeToString(sum[:])
}

// ParseSnapshot reads a snapshot document back to its sources. It accepts
// only the canonical form: anything SnapshotBytes would not write is refused.
func ParseSnapshot(doc []byte) ([]Entry, error) {
	if !bytes.HasPrefix(doc, []byte(SnapshotPreamble)) {
		return nil, errors.New("not a syndic-instructions/v1 document")
	}
	off := len(SnapshotPreamble)
	var entries []Entry
	for off < len(doc) {
		var vals [7][]byte
		for i, want := range [...]string{"kind", "name", "state", "detail", "sha256", "length", "acceptance"} {
			if off >= len(doc) {
				return nil, errors.New("truncated source")
			}
			name, content, next, err := history.ReadField(doc, off, snapshotFieldNames)
			if err != nil {
				return nil, err
			}
			if name != want {
				return nil, fmt.Errorf("field %q where %q belongs", name, want)
			}
			vals[i] = content
			off = next
		}
		e := Entry{
			Kind: string(vals[0]), Name: string(vals[1]), State: string(vals[2]),
			Detail: string(vals[3]), SHA256: string(vals[4]), Acceptance: string(vals[6]),
		}
		if e.State == StateSent {
			n, err := strconv.Atoi(string(vals[5]))
			if err != nil || strconv.Itoa(n) != string(vals[5]) {
				return nil, fmt.Errorf("invalid length %q", vals[5])
			}
			e.Length = n
		} else if len(vals[5]) != 0 {
			return nil, errors.New("a source that is not sent carries a length")
		}
		if err := ValidateEntry(e); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// AnySent reports whether at least one source was sent: the test that makes a
// turn's candidate syndic-candidate/v6.
func AnySent(entries []Entry) bool {
	for _, e := range entries {
		if e.State == StateSent {
			return true
		}
	}
	return false
}
