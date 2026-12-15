package selector

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// CauseMalformed is the fallback cause of an answer that is not valid.
const CauseMalformed = "malformed"

// MaxReasonBytes bounds the scrubbed reason.
const MaxReasonBytes = 200

// ErrMalformed is returned for every invalid answer.
var ErrMalformed = errors.New(CauseMalformed)

// ParseAnswer decides whether text is a valid answer to a request that listed
// names. It returns the chosen name and the reason after scrub, which may be
// nil for no scrub. Any other outcome is ErrMalformed.
func ParseAnswer(text string, names []string, scrub func(string) string) (preset, reason string, err error) {
	members, ok := parseObject(text)
	if !ok || len(members) != 2 {
		return "", "", ErrMalformed
	}
	p, okP := members["preset"]
	r, okR := members["reason"]
	if !okP || !okR {
		return "", "", ErrMalformed
	}
	listed := false
	for _, n := range names {
		if n == p {
			listed = true
			break
		}
	}
	if !listed {
		return "", "", ErrMalformed
	}
	if scrub != nil {
		r = scrub(r)
	}
	if len(r) < 1 || len(r) > MaxReasonBytes || !utf8.ValidString(r) {
		return "", "", ErrMalformed
	}
	return p, r, nil
}

// parseObject decodes exactly one JSON object whose members are all strings,
// rejecting duplicate members, surrounding text and invalid UTF-8.
func parseObject(text string) (map[string]string, bool) {
	if !utf8.ValidString(text) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	out := map[string]string{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, isStr := kt.(string)
		if !isStr {
			return nil, false
		}
		if _, dup := out[key]; dup {
			return nil, false
		}
		vt, err := dec.Token()
		if err != nil {
			return nil, false
		}
		val, isStr := vt.(string)
		if !isStr {
			return nil, false
		}
		out[key] = val
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return nil, false
	}
	// Nothing but whitespace may follow.
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return out, true
}
