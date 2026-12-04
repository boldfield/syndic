package git

import "strings"

// Results of dowild, as in git's wildmatch.c: a failure to match that no later position of the
// text can cure is an abort, and one that only a later "**" can cure aborts to it.
const (
	wildMatch           = 0
	wildNoMatch         = 1
	wildAbortAll        = -1
	wildAbortToStarStar = -2
)

// wildmatch reports whether pattern matches text by git's wildmatch rules. With pathname, "*" and
// "?" do not match "/" and "**" is special where it makes a whole path component; without it,
// "*" is "**".
func wildmatch(pattern, text string, pathname bool) bool {
	return dowild(pattern, 0, text, 0, pathname) == wildMatch
}

// at is the byte of s at i, or 0 past its end, as a C string reads.
func at(s string, i int) byte {
	if i < 0 || i >= len(s) {
		return 0
	}
	return s[i]
}

// dowild is the matcher of git's wildmatch.c, over bytes.
func dowild(pat string, pi int, text string, ti int, pathname bool) int {
	for ; pi < len(pat); pi, ti = pi+1, ti+1 {
		tch := at(text, ti)
		if ti >= len(text) && pat[pi] != '*' {
			return wildAbortAll
		}
		switch pch := pat[pi]; pch {
		case '\\':
			pi++
			if tch != at(pat, pi) {
				return wildNoMatch
			}
		case '?':
			if pathname && tch == '/' {
				return wildNoMatch
			}
		case '*':
			pi++
			matchSlash := !pathname
			if at(pat, pi) == '*' {
				prev := pi
				for pi++; at(pat, pi) == '*'; pi++ {
				}
				if pathname {
					matchSlash = false
					if (prev < 2 || at(pat, pi-3) == '/') &&
						(pi >= len(pat) || pat[pi] == '/' || (pat[pi] == '\\' && at(pat, pi+1) == '/')) {
						// "**/" or "**" at the end: any number of whole components.
						if at(pat, pi) == '/' && dowild(pat, pi+1, text, ti, pathname) == wildMatch {
							return wildMatch
						}
						matchSlash = true
					}
				}
			}
			if pi >= len(pat) {
				if !matchSlash && strings.IndexByte(text[min(ti, len(text)):], '/') >= 0 {
					return wildNoMatch
				}
				return wildMatch
			}
			if !matchSlash && pat[pi] == '/' {
				// "*/" can only match up to the next slash, which the pattern's slash consumes.
				idx := strings.IndexByte(text[min(ti, len(text)):], '/')
				if idx < 0 {
					return wildNoMatch
				}
				ti += idx
				break
			}
			for ; ti < len(text); ti++ {
				m := dowild(pat, pi, text, ti, pathname)
				if m != wildNoMatch {
					if !matchSlash || m != wildAbortToStarStar {
						return m
					}
				} else if !matchSlash && text[ti] == '/' {
					return wildAbortToStarStar
				}
			}
			return wildAbortAll
		case '[':
			end, res := bracket(pat, pi, tch, pathname)
			if res != wildMatch {
				return res
			}
			pi = end
		default:
			if tch != pch {
				return wildNoMatch
			}
		}
	}
	if ti >= len(text) {
		return wildMatch
	}
	return wildNoMatch
}

// bracket matches the bracket expression that begins at pat[pi] against the byte tch. It returns
// the index of the closing "]" and wildMatch when it matches, and otherwise a failure.
func bracket(pat string, pi int, tch byte, pathname bool) (int, int) {
	pch := at(pat, pi+1)
	pi++
	if pch == '^' {
		pch = '!'
	}
	negated := pch == '!'
	if negated {
		pi++
		pch = at(pat, pi)
	}
	var prev byte
	matched := false
	for {
		if pi >= len(pat) {
			return pi, wildAbortAll
		}
		switch {
		case pch == '\\':
			pi++
			if pi >= len(pat) {
				return pi, wildAbortAll
			}
			pch = pat[pi]
			if tch == pch {
				matched = true
			}
		case pch == '-' && prev != 0 && at(pat, pi+1) != 0 && at(pat, pi+1) != ']':
			pi++
			pch = pat[pi]
			if pch == '\\' {
				pi++
				if pi >= len(pat) {
					return pi, wildAbortAll
				}
				pch = pat[pi]
			}
			if tch <= pch && tch >= prev {
				matched = true
			}
			pch = 0
		case pch == '[' && at(pat, pi+1) == ':':
			s := pi + 2
			pi = s
			for pi < len(pat) && pat[pi] != ']' {
				pi++
			}
			if pi >= len(pat) {
				return pi, wildAbortAll
			}
			n := pi - s - 1
			if n < 0 || pat[pi-1] != ':' {
				// No ":]": the "[" is an ordinary member of the set.
				pi = s - 2
				pch = '['
				if tch == pch {
					matched = true
				}
				break
			}
			in, known := inClass(pat[s:s+n], tch)
			if !known {
				return pi, wildAbortAll
			}
			if in {
				matched = true
			}
			pch = 0
		default:
			if tch == pch {
				matched = true
			}
		}
		prev = pch
		pi++
		pch = at(pat, pi)
		if pch == ']' {
			break
		}
	}
	if matched == negated || (pathname && tch == '/') {
		return pi, wildNoMatch
	}
	return pi, wildMatch
}

// inClass reports whether c is in the POSIX character class name, and whether the name is one.
func inClass(name string, c byte) (in, known bool) {
	lower := c >= 'a' && c <= 'z'
	upper := c >= 'A' && c <= 'Z'
	digit := c >= '0' && c <= '9'
	switch name {
	case "alnum":
		return lower || upper || digit, true
	case "alpha":
		return lower || upper, true
	case "blank":
		return c == ' ' || c == '\t', true
	case "cntrl":
		return c < 0x20 || c == 0x7f, true
	case "digit":
		return digit, true
	case "graph":
		return c > 0x20 && c < 0x7f, true
	case "lower":
		return lower, true
	case "print":
		return c >= 0x20 && c < 0x7f, true
	case "punct":
		return c > 0x20 && c < 0x7f && !lower && !upper && !digit, true
	case "space":
		return c == ' ' || (c >= '\t' && c <= '\r'), true
	case "upper":
		return upper, true
	case "xdigit":
		return digit || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'), true
	}
	return false, false
}
