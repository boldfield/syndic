package instructions

import "unicode/utf8"

// Reasons a file's bytes are withheld by the text tests (v15 section 3).
const (
	ReasonNotText           = "not_text"
	ReasonControlCharacters = "control_characters"
)

// CheckText applies the text test to data: valid UTF-8, else "not_text"; then
// "control_characters" for a C0 control other than line feed and tab, a
// carriage return not followed by a line feed, DEL, a C1 control, or one of
// U+061C, U+200E, U+200F, U+202A to U+202E and U+2066 to U+2069. It returns
// "" when the text passes.
func CheckText(data []byte) string {
	if !utf8.Valid(data) {
		return ReasonNotText
	}
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		switch {
		case r == '\n', r == '\t':
		case r == '\r':
			if i+1 >= len(data) || data[i+1] != '\n' {
				return ReasonControlCharacters
			}
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f,
			r == 0x061c, r == 0x200e, r == 0x200f,
			r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return ReasonControlCharacters
		}
		i += size
	}
	return ""
}

// Escaped renders data for `show --escaped`: every byte outside printable
// ASCII (0x20 to 0x7e) becomes a \xNN escape, as does the backslash so an
// escape can never be mistaken for literal text; line feeds are kept.
func Escaped(data []byte) string {
	const hex = "0123456789abcdef"
	out := make([]byte, 0, len(data))
	for _, b := range data {
		if b == '\n' || (b >= 0x20 && b <= 0x7e && b != '\\') {
			out = append(out, b)
			continue
		}
		out = append(out, '\\', 'x', hex[b>>4], hex[b&0xf])
	}
	return string(out)
}
