package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// Details of a bad_request that a failure of form carries (v24 delta,
// sections 2 and 3).
const (
	DetailRequestIDTooLong    = "request_id_too_long"
	DetailSubmissionIDTooLong = "submission_id_too_long"
	DetailRequireTip          = "require_tip"
)

// Bounds, in UTF-8 bytes of the decoded string (v24 delta, section 1,
// "Members and lengths").
const (
	MaxRequestIDBytes    = 128
	MaxCreationIDBytes   = 128
	MaxSubmissionIDBytes = 256
	MaxRequireTipBytes   = 256
)

// ErrMemberRepeated is the failure of a body that gives one of the request's
// own member names twice, in any spelling and with any values.
var ErrMemberRepeated = errors.New("member given twice")

// ErrMalformedString is the failure of a string value that is not valid UTF-8
// or holds a \u escape of a surrogate that is not half of a proper pair.
var ErrMalformedString = errors.New("string is not well-formed")

// ErrNotTrue is the failure of a value that is not the JSON value true.
var ErrNotTrue = errors.New("value is not true")

// Member is what a body holds under one of a request's own member names.
type Member struct {
	// Present is true when the body has the member. Under nullIsAbsent it is
	// false for a member whose value is JSON null.
	Present bool
	// Raw is the member's value as sent; nil when it is not Present.
	Raw []byte
}

// ReadMembers reads body, which must be one JSON object, from its own bytes
// and reports, for each of names, whether the body has that member and its
// raw value. A member is identified by its name as the JSON string decodes,
// compared byte for byte with names: From_turn is not from_turn, and "name"
// and "\u006eame" are the same name. A member whose decoded name is none of
// names is ignored, however often it is repeated. A name of names that occurs
// twice, in any spelling and with any values, is ErrMemberRepeated; a body that
// is not one JSON object is an error too. Nothing is decoded as a value.
//
// With nullIsAbsent, a member whose value is JSON null is reported as not
// present, as conversation_create's members are (v24 delta, section 3); the
// other requests (submission, preset) pass false, and a null is then a value
// of the wrong form for its handler to refuse. A repeated member counts
// whatever its values, null included.
func ReadMembers(body []byte, nullIsAbsent bool, names ...string) (map[string]Member, error) {
	found := make(map[string]Member, len(names))
	seen := make(map[string]bool, len(names))
	if !json.Valid(body) || !utf8.Valid(body) {
		return nil, errNotObject
	}
	i := skipSpace(body, 0)
	if i >= len(body) || body[i] != '{' {
		return nil, errNotObject
	}
	i = skipSpace(body, i+1)
	if i < len(body) && body[i] == '}' {
		return found, trailingSpace(body, i+1)
	}
	for {
		if i >= len(body) || body[i] != '"' {
			return nil, errNotObject
		}
		end, ok := stringEnd(body, i)
		if !ok {
			return nil, errNotObject
		}
		name, _ := unescapeString(body[i+1 : end-1])
		i = skipSpace(body, end)
		if i >= len(body) || body[i] != ':' {
			return nil, errNotObject
		}
		start := skipSpace(body, i+1)
		stop, ok := valueEnd(body, start)
		if !ok {
			return nil, errNotObject
		}
		if name != nil && isOwnName(string(name), names) {
			key := string(name)
			if seen[key] {
				return nil, ErrMemberRepeated
			}
			seen[key] = true
			raw := body[start:stop]
			if !nullIsAbsent || !bytes.Equal(raw, []byte("null")) {
				found[key] = Member{Present: true, Raw: raw}
			}
		}
		i = skipSpace(body, stop)
		if i >= len(body) {
			return nil, errNotObject
		}
		switch body[i] {
		case ',':
			i = skipSpace(body, i+1)
		case '}':
			return found, trailingSpace(body, i+1)
		default:
			return nil, errNotObject
		}
	}
}

func isOwnName(name string, names []string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func trailingSpace(body []byte, i int) error {
	if skipSpace(body, i) != len(body) {
		return errNotObject
	}
	return nil
}

// WellFormedString judges raw, a member's value as sent, as a well-formed
// string and returns the bytes it decodes to: raw is one JSON string, valid
// UTF-8, and holds no \u escape of a surrogate that is not half of a proper
// pair. A lone surrogate is ErrMalformedString and is never decoded to U+FFFD.
// None of JudgeName's rules (trimming, removal, control characters, display
// length) applies: "line\nbreak" is well-formed.
func WellFormedString(raw []byte) (string, error) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' || !utf8.Valid(raw) {
		return "", ErrMalformedString
	}
	if end, ok := stringEnd(raw, 0); !ok || end != len(raw) {
		return "", ErrMalformedString
	}
	decoded, ok := unescapeString(raw[1 : len(raw)-1])
	if !ok {
		return "", ErrMalformedString
	}
	return string(decoded), nil
}

// RequestIDWithinBound reports whether a frame's id is at most 128 bytes as
// decoded. If the frame's decoding has lost the id's spelling, the decoded
// value is what is measured.
func RequestIDWithinBound(id string) bool { return len(id) <= MaxRequestIDBytes }

// CreationIDWithinBound reports whether a decoded creation_id is at most 128
// bytes.
func CreationIDWithinBound(id string) bool { return len(id) <= MaxCreationIDBytes }

// SubmissionIDWithinBound reports whether a decoded submission_id of a
// submission request is at most 256 bytes.
func SubmissionIDWithinBound(id string) bool { return len(id) <= MaxSubmissionIDBytes }

// FormDetail picks the detail of a bad_request when several tests of form
// fail (v24 delta, section 1, "Form before state"): request_id_too_long when
// the request id is over its bound, otherwise other, the detail of any one of
// the failures.
func FormDetail(requestIDTooLong bool, other string) string {
	if requestIDTooLong {
		return DetailRequestIDTooLong
	}
	return other
}

// CloseIsTrue judges the value of a submission's close member, when present:
// it must be the JSON value true. false, a string, a number and null each
// fail with ErrNotTrue.
func CloseIsTrue(raw []byte) error {
	if string(raw) != "true" {
		return ErrNotTrue
	}
	return nil
}
