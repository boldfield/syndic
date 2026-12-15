package openai

import (
	"encoding/json"
	"strconv"
)

// readCachedTokens reads usage.<detailsKey>.cached_tokens from a response body
// apart from the response's own decoding, so a malformed details object cannot
// fail that decoding. It returns nil (absent) unless the member is a
// non-negative integer literal that fits a signed 64-bit integer. The number
// is parsed from its text, never through float64.
func readCachedTokens(body []byte, detailsKey string) *int64 {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return nil
	}
	var usage map[string]json.RawMessage
	if json.Unmarshal(top["usage"], &usage) != nil {
		return nil
	}
	var details map[string]json.RawMessage
	if json.Unmarshal(usage[detailsKey], &details) != nil {
		return nil
	}
	raw, ok := details["cached_tokens"]
	if !ok || (string(raw) != "-0" && !isPlainDigits(raw)) {
		return nil
	}
	if string(raw) == "-0" {
		var zero int64
		return &zero
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// isPlainDigits reports whether b is a JSON integer literal with no sign,
// fraction or exponent.
func isPlainDigits(b []byte) bool {
	if len(b) == 0 || (len(b) > 1 && b[0] == '0') {
		return false
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
