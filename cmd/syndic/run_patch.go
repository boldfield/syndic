package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
)

// contentReader reads a content ref; *client.Client is one.
type contentReader interface {
	Content(ctx context.Context, ref string) ([]byte, error)
}

var _ contentReader = (*client.Client)(nil)

// writeRunPatch writes the turn's change set to file as one unified diff and
// reports what a patch cannot hold on stderr. It returns whether a file was
// written: with no change set, no path, or no path that is text, no file is
// written, an existing file is left as it is, and stderr says "no changes".
func writeRunPatch(ctx context.Context, cr contentReader, turn wire.TurnReply, file string, stderr io.Writer) (bool, error) {
	for _, e := range turn.Effects {
		_, _ = fmt.Fprintf(stderr, "not in patch (effect): %s %s %s\n", e.Server, e.Tool, e.State)
	}
	if turn.ChangeSet == nil || len(turn.ChangeSet.Paths) == 0 {
		_, _ = fmt.Fprintln(stderr, "no changes")
		return false, nil
	}
	var patch bytes.Buffer
	text := false
	for _, p := range turn.ChangeSet.Paths {
		var base []byte
		if p.BaseRef != nil {
			data, err := cr.Content(ctx, *p.BaseRef)
			if err != nil {
				return false, fmt.Errorf("read the base of %s: %w", p.Path, err)
			}
			base = data
		}
		next, err := cr.Content(ctx, p.NewRef)
		if err != nil {
			return false, fmt.Errorf("read the new content of %s: %w", p.Path, err)
		}
		if !patchText(base) || !patchText(next) {
			_, _ = fmt.Fprintf(stderr, "not in patch (binary): %s\n", p.Path)
			continue
		}
		text = true
		patch.WriteString(filePatch(p.Path, p.Op == "create" || p.BaseRef == nil, string(base), string(next)))
	}
	if !text {
		_, _ = fmt.Fprintln(stderr, "no changes")
		return false, nil
	}
	if err := writeFileWhole(file, patch.Bytes()); err != nil {
		return false, fmt.Errorf("write the patch: %w", err)
	}
	return true, nil
}

// patchText reports whether content is text: valid UTF-8 without a NUL byte,
// the TUI's rule (internal/tui/changes.go).
func patchText(b []byte) bool {
	return utf8.Valid(b) && !bytes.Contains(b, []byte{0})
}

// writeFileWhole writes data to a temporary file beside path and renames it
// over path, so the file is written whole or not at all.
func writeFileWhole(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// filePatch is one file's section of a git-style patch, or "" when the
// content did not change.
func filePatch(path string, create bool, old, new string) string {
	if !create && old == new {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "diff --git %s %s\n", patchName("a/"+path), patchName("b/"+path))
	from := patchName("a/" + path)
	if create {
		sb.WriteString("new file mode 100644\n")
		from = "/dev/null"
	}
	lines := patchDiff(from, patchName("b/"+path), old, new)
	if len(lines) <= 2 {
		// An empty created file has no hunk, and git writes no file lines for it.
		return sb.String()
	}
	for _, l := range lines {
		sb.WriteString(l)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// patchName writes a patch pathname the way git does: bare unless it holds a
// quote, a backslash or a control character, then in double quotes with C
// escapes and octal for the other control bytes.
func patchName(name string) string {
	if !strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '"' || r == '\\' }) {
		return name
	}
	var sb strings.Builder
	sb.WriteByte('"')
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case c == '"' || c == '\\':
			sb.WriteByte('\\')
			sb.WriteByte(c)
		case c >= 0x20 && c != 0x7f:
			sb.WriteByte(c)
		default:
			if c >= 7 && c <= 13 {
				sb.WriteByte('\\')
				sb.WriteByte("abtnvfr"[c-7])
			} else {
				fmt.Fprintf(&sb, "\\%03o", c)
			}
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

const (
	patchContext  = 3
	patchMaxCells = 4_000_000
)

type patchEdit struct {
	op   byte   // ' ', '-', '+'
	text string // the line with its newline, if it has one
}

// patchDiff restates the TUI's unified diff (internal/tui/changes.go,
// unifiedDiff): the two file lines, then hunks of three lines of context,
// with the "\ No newline at end of file" marker where a line lacks its newline.
func patchDiff(from, to, old, new string) []string {
	out := []string{"--- " + from, "+++ " + to}
	script := patchScript(patchSplit(old), patchSplit(new))
	n := len(script)
	// aPos[i] and bPos[i] are the line numbers script[i] has in each file.
	aPos, bPos := make([]int, n+1), make([]int, n+1)
	aPos[0], bPos[0] = 1, 1
	for i, e := range script {
		aPos[i+1], bPos[i+1] = aPos[i], bPos[i]
		if e.op != '+' {
			aPos[i+1]++
		}
		if e.op != '-' {
			bPos[i+1]++
		}
	}
	for i := 0; i < n; {
		if script[i].op == ' ' {
			i++
			continue
		}
		start := max(i-patchContext, 0)
		// The hunk runs over changes and over gaps of context no longer than
		// two contexts, then takes one context after the last change.
		j, end := i, i
		for {
			for j < n && script[j].op != ' ' {
				j++
			}
			k := j
			for k < n && script[k].op == ' ' {
				k++
			}
			if k == n || k-j > 2*patchContext {
				end = min(j+patchContext, n)
				break
			}
			j = k
		}
		out = append(out, fmt.Sprintf("@@ -%s +%s @@",
			patchRange(aPos[start], aPos[end]-aPos[start]), patchRange(bPos[start], bPos[end]-bPos[start])))
		for _, e := range script[start:end] {
			out = append(out, string(e.op)+strings.TrimSuffix(e.text, "\n"))
			if !strings.HasSuffix(e.text, "\n") {
				out = append(out, `\ No newline at end of file`)
			}
		}
		i = end
	}
	return out
}

func patchRange(start, n int) string {
	if n == 1 {
		return fmt.Sprint(start)
	}
	if n == 0 {
		start--
	}
	return fmt.Sprintf("%d,%d", start, n)
}

// patchSplit is s's lines, each with its newline kept, so a file's last line
// matches the other side's only when both end the same way.
func patchSplit(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// patchScript is the line edits turning a into b: the common ends trimmed,
// the middle matched by longest common subsequence.
func patchScript(a, b []string) []patchEdit {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var out []patchEdit
	for _, l := range a[:pre] {
		out = append(out, patchEdit{' ', l})
	}
	out = append(out, patchMiddle(a[pre:len(a)-suf], b[pre:len(b)-suf])...)
	for _, l := range a[len(a)-suf:] {
		out = append(out, patchEdit{' ', l})
	}
	return out
}

func patchMiddle(a, b []string) []patchEdit {
	var out []patchEdit
	if len(a) == 0 || len(b) == 0 || (len(a)+1)*(len(b)+1) > patchMaxCells {
		for _, l := range a {
			out = append(out, patchEdit{'-', l})
		}
		for _, l := range b {
			out = append(out, patchEdit{'+', l})
		}
		return out
	}
	w := len(b) + 1
	lcs := make([]int32, (len(a)+1)*w)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			} else {
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, patchEdit{' ', a[i]})
			i++
			j++
		case lcs[(i+1)*w+j] >= lcs[i*w+j+1]:
			out = append(out, patchEdit{'-', a[i]})
			i++
		default:
			out = append(out, patchEdit{'+', b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		out = append(out, patchEdit{'-', a[i]})
	}
	for ; j < len(b); j++ {
		out = append(out, patchEdit{'+', b[j]})
	}
	return out
}
