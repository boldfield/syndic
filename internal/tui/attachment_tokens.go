package tui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
)

// maxAttachments is how many distinct paths one submit may attach: the wire's
// limit.
const maxAttachments = 8

// attachmentToken is one chooser-origin token in the input: the path it
// attaches and the rune span [start, end) of its text within the input value.
type attachmentToken struct {
	path       string
	start, end int
}

// attachments is the pending attachment set. The tokens, not the input text,
// are what it is made of: a typed or pasted @ word has no token and attaches
// nothing. Each path is attached once, however many tokens carry it, and
// leaves the set when its last token is deleted.
type attachments struct {
	tokens []attachmentToken // in order of position
	sizes  map[string]int64  // size shown for a path, as the file list reported it
}

// paths is the set a submit sends: one entry per path, in ascending order.
func (s *attachments) paths() []string {
	var out []string
	for _, t := range s.tokens {
		if !slices.Contains(out, t.path) {
			out = append(out, t.path)
		}
	}
	slices.Sort(out)
	return out
}

// refs is how many tokens carry path.
func (s *attachments) refs(path string) int {
	n := 0
	for _, t := range s.tokens {
		if t.path == path {
			n++
		}
	}
	return n
}

func (s *attachments) clear() { s.tokens, s.sizes = nil, nil }

// serializeToken is a token's text: @ and the path when the path has only
// letters, digits and . _ - /; otherwise @"…" with " and \ escaped by a
// backslash.
func serializeToken(path string) string {
	simple := path != ""
	for _, r := range path {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !letter && !strings.ContainsRune("._-/", r) {
			simple = false
			break
		}
	}
	if simple {
		return "@" + path
	}
	var b strings.Builder
	b.WriteString(`@"`)
	for _, r := range path {
		if r == '"' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

// insertAttachment inserts a token for path at the cursor and adds the path
// to the set. It reports false, changing nothing, when the path is empty or
// would be a ninth distinct attachment. A path already in the set gets another
// token for the same attachment.
func (a *App) insertAttachment(path string, size int64) bool {
	if path == "" || (a.attached.refs(path) == 0 && len(a.attached.paths()) >= maxAttachments) {
		return false
	}
	text := serializeToken(path)
	at := inputOffset(a.input)
	a.updateInputFn(func() tea.Cmd {
		a.input.InsertString(text)
		return nil
	})
	// The insert was at the cursor, which is never inside a token, so the
	// reconciliation left the other tokens whole around the new one.
	a.attached.tokens = append(a.attached.tokens, attachmentToken{path: path, start: at, end: at + len([]rune(text))})
	slices.SortStableFunc(a.attached.tokens, func(x, y attachmentToken) int { return x.start - y.start })
	if a.attached.sizes == nil {
		a.attached.sizes = map[string]int64{}
	}
	a.attached.sizes[path] = size
	return true
}

// inputOffset is the cursor's position in the input's value, in runes.
func inputOffset(in textarea.Model) int {
	li := in.LineInfo()
	off := li.StartColumn + li.ColumnOffset
	for i, l := range strings.Split(in.Value(), "\n") {
		if i >= in.Line() {
			break
		}
		off += len([]rune(l)) + 1
	}
	return off
}

// setInputOffset sets the value of in to runes and puts the cursor at off.
func setInputOffset(in *textarea.Model, runes []rune, off int) {
	off = min(max(off, 0), len(runes))
	pre := string(runes[:off])
	row := strings.Count(pre, "\n")
	col := len([]rune(pre[strings.LastIndex(pre, "\n")+1:]))
	in.SetValue(string(runes))
	for i := 0; in.Line() > row && i <= len(runes); i++ {
		in.CursorUp()
	}
	in.SetCursor(col)
}

// reconcileTokens brings the token spans in step with an edit that turned the
// value old, with its cursor at oldCur, into the value cur. A token the edit
// did not touch keeps its text and moves with the text around it; a token it
// touched at all is deleted whole, along with its path's reference. It
// returns the value to show and the cursor in it, curOff mapped past the
// deletions; the value differs from cur only by the remains of deleted tokens.
func (s *attachments) reconcileTokens(old []rune, oldCur int, cur []rune, curOff int) ([]rune, int) {
	if len(s.tokens) == 0 {
		return cur, curOff
	}
	// The edit replaced old[p:oldEnd] with cur[p:curEnd].
	p, oldEnd, curEnd := 0, len(old), len(cur)
	if d := len(cur) - len(old); d > 0 && oldCur <= len(old) &&
		slices.Equal(cur[:oldCur], old[:oldCur]) && slices.Equal(cur[oldCur+d:], old[oldCur:]) {
		p, oldEnd, curEnd = oldCur, oldCur, oldCur+d // an insert at the cursor
	} else if k := len(old) - len(cur); k > 0 && curOff == oldCur && oldCur+k <= len(old) &&
		slices.Equal(cur[:oldCur], old[:oldCur]) && slices.Equal(cur[oldCur:], old[oldCur+k:]) {
		p, oldEnd, curEnd = oldCur, oldCur+k, oldCur // a delete forward from the cursor
	} else if k > 0 && curOff == oldCur-k && curOff >= 0 &&
		slices.Equal(cur[:curOff], old[:curOff]) && slices.Equal(cur[curOff:], old[oldCur:]) {
		p, oldEnd, curEnd = curOff, oldCur, curOff // a delete back from the cursor
	} else {
		for p < len(old) && p < len(cur) && old[p] == cur[p] {
			p++
		}
		for oldEnd > p && curEnd > p && old[oldEnd-1] == cur[curEnd-1] {
			oldEnd--
			curEnd--
		}
	}
	shift := curEnd - oldEnd
	intact := make([]attachmentToken, 0, len(s.tokens))
	drop := make([]bool, len(cur)) // runes of cur that remain of a deleted token
	for _, t := range s.tokens {
		switch {
		case t.end <= p:
			intact = append(intact, t)
		case t.start >= oldEnd:
			t.start, t.end = t.start+shift, t.end+shift
			intact = append(intact, t)
		default:
			for i := t.start; i < min(t.end, p); i++ {
				drop[i] = true
			}
			for i := max(t.start, oldEnd); i < t.end; i++ {
				drop[i+shift] = true
			}
			if oldEnd > p && curEnd > p {
				// A rewrite in place (case change, transpose): what it wrote
				// over the token is the token's remains, not new text.
				for i := p; i < curEnd; i++ {
					drop[i] = true
				}
			}
		}
	}
	out := make([]rune, 0, len(cur))
	at := make([]int, len(cur)+1) // where each rune of cur lands in out
	for i, r := range cur {
		at[i] = len(out)
		if !drop[i] {
			out = append(out, r)
		}
	}
	at[len(cur)] = len(out)
	for i := range intact {
		intact[i].start, intact[i].end = at[intact[i].start], at[intact[i].end]
	}
	s.tokens = intact
	return out, at[min(curOff, len(cur))]
}

// keepCursorOut moves a cursor that stopped inside a token to the token's
// edge on the side the cursor was heading: a token is stepped over whole.
func (s *attachments) keepCursorOut(from, to int) int {
	for _, t := range s.tokens {
		if to > t.start && to < t.end {
			if to > from {
				return t.end
			}
			return t.start
		}
	}
	return to
}

// attachedLine is the attached line: exactly the set the next submit sends,
// each path with its size.
func (a *App) attachedLine() string {
	if len(a.attached.tokens) == 0 {
		return ""
	}
	var parts []string
	for _, p := range a.attached.paths() {
		parts = append(parts, safeLine(p)+" ("+formatAttachmentSize(a.attached.sizes[p])+")")
	}
	return "attached: " + strings.Join(parts, ", ")
}

// formatAttachmentSize is a size in bytes as B, KB or MB.
func formatAttachmentSize(n int64) string {
	switch {
	case n < 1<<10:
		return strconv.FormatInt(n, 10) + " B"
	case n < 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KB"
	}
	return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
}
