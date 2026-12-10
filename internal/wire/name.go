package wire

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

// Limits of a conversation's name (v21 section 2, "The text").
const (
	MaxNameCells = 80
	MaxNameBytes = 320
)

var errNotObject = errors.New("not a JSON object")

// FindMember reads body, a JSON object, from its own bytes and reports how
// many of its members have exactly key as their key once the key's JSON
// escapes are read, and the raw bytes of the first such member's value. Keys
// differing in case do not match. Nothing is decoded as a value and no byte is
// repaired. body is expected to be well-formed JSON; a body that is not an
// object, or that it cannot walk, is an error.
func FindMember(body []byte, key string) (count int, value []byte, err error) {
	i := skipSpace(body, 0)
	if i >= len(body) || body[i] != '{' {
		return 0, nil, errNotObject
	}
	i = skipSpace(body, i+1)
	if i < len(body) && body[i] == '}' {
		return 0, nil, nil
	}
	for {
		if i >= len(body) || body[i] != '"' {
			return 0, nil, errNotObject
		}
		end, ok := stringEnd(body, i)
		if !ok {
			return 0, nil, errNotObject
		}
		name, _ := unescapeString(body[i+1 : end-1])
		i = skipSpace(body, end)
		if i >= len(body) || body[i] != ':' {
			return 0, nil, errNotObject
		}
		start := skipSpace(body, i+1)
		stop, ok := valueEnd(body, start)
		if !ok {
			return 0, nil, errNotObject
		}
		if name != nil && string(name) == key {
			if count == 0 {
				value = body[start:stop]
			}
			count++
		}
		i = skipSpace(body, stop)
		if i >= len(body) {
			return 0, nil, errNotObject
		}
		switch body[i] {
		case ',':
			i = skipSpace(body, i+1)
		case '}':
			return count, value, nil
		default:
			return 0, nil, errNotObject
		}
	}
}

func skipSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// stringEnd returns the index just past the string that opens at b[i].
func stringEnd(b []byte, i int) (int, bool) {
	for j := i + 1; j < len(b); j++ {
		switch b[j] {
		case '\\':
			j++
		case '"':
			return j + 1, true
		}
	}
	return 0, false
}

// valueEnd returns the index just past the value that starts at b[i].
func valueEnd(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return 0, false
	}
	switch b[i] {
	case '"':
		return stringEnd(b, i)
	case '{', '[':
		depth := 0
		for j := i; j < len(b); j++ {
			switch b[j] {
			case '"':
				end, ok := stringEnd(b, j)
				if !ok {
					return 0, false
				}
				j = end - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1, true
				}
			}
		}
		return 0, false
	}
	j := i
	for j < len(b) && !strings.ContainsRune(",}] \t\r\n", rune(b[j])) {
		j++
	}
	return j, j > i
}

// unescapeString reads the JSON escapes of s, the bytes between a string's
// quotes, and returns the text they stand for with every other byte as it is.
// It is false when s holds an escape JSON does not have, a \u escape that is
// short or not hexadecimal, or a surrogate escape that is not half of a proper
// pair; and when it holds an unescaped byte below U+0020.
func unescapeString(s []byte) ([]byte, bool) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 {
			return nil, false
		}
		if c != '\\' {
			out = append(out, c)
			continue
		}
		i++
		if i >= len(s) {
			return nil, false
		}
		switch s[i] {
		case '"', '\\', '/':
			out = append(out, s[i])
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			r, ok := hex4(s, i+1)
			if !ok {
				return nil, false
			}
			i += 4
			switch {
			case utf16.IsSurrogate(r) && r >= 0xDC00:
				return nil, false
			case utf16.IsSurrogate(r):
				if i+2 >= len(s) || s[i+1] != '\\' || s[i+2] != 'u' {
					return nil, false
				}
				low, ok := hex4(s, i+3)
				if !ok || low < 0xDC00 || low > 0xDFFF {
					return nil, false
				}
				i += 6
				r = utf16.DecodeRune(r, low)
			}
			out = utf8.AppendRune(out, r)
		default:
			return nil, false
		}
	}
	return out, true
}

func hex4(s []byte, i int) (rune, bool) {
	if i+4 > len(s) {
		return 0, false
	}
	var r rune
	for _, c := range s[i : i+4] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

// JudgeName judges a name's value from its raw bytes as sent, by the rules of
// v21 section 2 in their order, the first one broken being the answer. When
// the value is acceptable it returns the text to store; remove is true, and
// text empty, when nothing remains and the request removes the name. Otherwise
// reason is one of the NameReason constants. The value is decoded here and
// nowhere else: text is what is stored.
func JudgeName(raw []byte) (text string, remove bool, reason string) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' || !utf8.Valid(raw) {
		return "", false, NameReasonMalformed
	}
	inner := raw[1 : len(raw)-1]
	if end, ok := stringEnd(raw, 0); !ok || end != len(raw) {
		return "", false, NameReasonMalformed
	}
	decoded, ok := unescapeString(inner)
	if !ok {
		return "", false, NameReasonMalformed
	}
	text = string(decoded)
	if strings.IndexFunc(text, isNameControl) >= 0 {
		return "", false, NameReasonControlCharacter
	}
	text = strings.Trim(text, " ")
	if text == "" {
		return "", true, ""
	}
	if len(text) > MaxNameBytes || runewidth.StringWidth(text) > MaxNameCells {
		return "", false, NameReasonTooLong
	}
	return text, false, ""
}

// isNameControl reports a character a name may not hold: category Cc, U+2028,
// U+2029 and the characters that change the direction of text.
func isNameControl(r rune) bool {
	switch {
	case unicode.Is(unicode.Cc, r):
		return true
	case r == 0x2028, r == 0x2029, r == 0x061C, r == 0x200E, r == 0x200F:
		return true
	case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// IsNameControl reports whether r is a character the name rules refuse as a
// control character (v21 section 2).
func IsNameControl(r rune) bool { return isNameControl(r) }
