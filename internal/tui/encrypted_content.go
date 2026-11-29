package tui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// encryptedKey is the object member whose long string value is drawn as a marker.
	encryptedKey = "encrypted_content"
	// encryptedMinBytes is the length above which such a string is replaced.
	encryptedMinBytes = 64
	// encryptedMaxDepth is the nesting beyond which an output is drawn whole.
	encryptedMaxDepth = 256
)

// jsonFrame is one open object or array of the scan in elideEncryptedContent.
type jsonFrame struct {
	object    bool
	expectKey bool // object: the next string is a member name
	encrypted bool // object: the current member is named encryptedKey
}

// elideEncryptedContent returns an attempt output with each string that is the value of an
// object member named encrypted_content, and is longer than encryptedMinBytes, replaced by a
// marker. Only the source span of such a string, quotes included, changes. An output that is
// not exactly one JSON value, or is nested deeper than encryptedMaxDepth, is returned as is.
// The work is linear in len(data) and uses no recursion.
func elideEncryptedContent(data string) string {
	if !strings.Contains(data, encryptedKey) || !json.Valid([]byte(data)) {
		return data
	}
	var out strings.Builder
	last := 0 // data[:last] has been written
	var stack []jsonFrame
	for i := 0; i < len(data); {
		c := data[i]
		switch c {
		case '{', '[':
			if len(stack) >= encryptedMaxDepth {
				return data
			}
			stack = append(stack, jsonFrame{object: c == '{', expectKey: c == '{'})
			i++
		case '}', ']':
			stack = stack[:len(stack)-1]
			i++
		case ',':
			if n := len(stack); n > 0 && stack[n-1].object {
				stack[n-1].expectKey, stack[n-1].encrypted = true, false
			}
			i++
		case '"':
			end := i + 1
			for data[end] != '"' {
				if data[end] == '\\' {
					end++
				}
				end++
			}
			end++
			span := data[i:end]
			if n := len(stack); n > 0 && stack[n-1].object {
				top := &stack[n-1]
				if top.expectKey {
					top.expectKey = false
					top.encrypted = jsonStringIs(span, encryptedKey)
				} else if top.encrypted {
					var value string
					if err := json.Unmarshal([]byte(span), &value); err == nil && len(value) > encryptedMinBytes {
						sum := sha256.Sum256([]byte(value))
						out.WriteString(data[last:i])
						fmt.Fprintf(&out, "<encrypted content, %d bytes, sha256 %s, not shown>", len(value), hex.EncodeToString(sum[:])[:12])
						last = end
					}
				}
			}
			i = end
		default:
			i++
		}
	}
	if last == 0 {
		return data
	}
	out.WriteString(data[last:])
	return out.String()
}

// jsonStringIs reports whether the JSON string literal span decodes to want.
func jsonStringIs(span, want string) bool {
	if !strings.Contains(span, `\`) {
		return span == `"`+want+`"`
	}
	var s string
	return json.Unmarshal([]byte(span), &s) == nil && s == want
}
