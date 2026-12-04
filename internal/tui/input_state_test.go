package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func attachedApp(t *testing.T) *App {
	t.Helper()
	a := offlineApp(t)
	typeRunes(a, "see ")
	a.insertAttachment("a/one.go", 10)
	typeRunes(a, " and ")
	a.insertAttachment("b/two.go", 20)
	typeRunes(a, " tail")
	return a
}

func TestSavedInputRestoresTextCursorAndAttachments(t *testing.T) {
	a := attachedApp(t)
	for i := 0; i < 3; i++ {
		press(a, ctrl('b'))
	}
	saved := a.saveInput()
	wantText, wantCur := a.input.Value(), inputOffset(a.input)
	wantTokens := slices.Clone(a.attached.tokens)
	wantLine, wantPaths := a.attachedLine(80), a.attached.paths()

	a.clearInput()
	typeRunes(a, "other")
	a.insertAttachment("c/three.go", 5)
	a.attached.sizes["a/one.go"] = 999

	a.restoreInput(saved)
	if a.input.Value() != wantText || inputOffset(a.input) != wantCur {
		t.Errorf("text/cursor = %q/%d, want %q/%d", a.input.Value(), inputOffset(a.input), wantText, wantCur)
	}
	if !slices.Equal(a.attached.tokens, wantTokens) {
		t.Errorf("tokens = %v, want %v", a.attached.tokens, wantTokens)
	}
	if a.attached.sizes["a/one.go"] != 10 || a.attached.sizes["b/two.go"] != 20 || len(a.attached.sizes) != 2 {
		t.Errorf("sizes = %v", a.attached.sizes)
	}
	if got := a.attachedLine(80); got != wantLine {
		t.Errorf("attached line = %q, want %q", got, wantLine)
	}
	if !slices.Equal(a.attached.paths(), wantPaths) {
		t.Errorf("paths = %v, want %v", a.attached.paths(), wantPaths)
	}
}

func TestSavedInputWithTwoTokensForOnePath(t *testing.T) {
	a := offlineApp(t)
	a.insertAttachment("x.go", 1)
	typeRunes(a, " ")
	a.insertAttachment("x.go", 1)
	saved := a.saveInput()
	a.clearInput()
	a.restoreInput(saved)
	if len(a.attached.tokens) != 2 || len(a.attached.paths()) != 1 {
		t.Errorf("tokens %d, paths %v; want 2 and 1", len(a.attached.tokens), a.attached.paths())
	}
}

func TestSavedInputIsACopy(t *testing.T) {
	a := attachedApp(t)
	saved := a.saveInput()
	a.attached.tokens[0].path = "changed"
	a.attached.sizes["a/one.go"] = 1234
	a.restoreInput(saved)
	if a.attached.tokens[0].path != "a/one.go" || a.attached.sizes["a/one.go"] != 10 {
		t.Errorf("saved copy changed: %v %v", a.attached.tokens, a.attached.sizes)
	}
	a.attached.tokens[0].path = "again"
	if saved.tokens[0].path != "a/one.go" {
		t.Error("restore shares tokens with the live input")
	}
}

func TestReplaceInputIsPlainTextWithNoAttachment(t *testing.T) {
	a := attachedApp(t)
	text := "see @a/one.go now"
	a.replaceInput(text, 6)
	if a.input.Value() != text || inputOffset(a.input) != 6 {
		t.Errorf("text/cursor = %q/%d", a.input.Value(), inputOffset(a.input))
	}
	if got := a.attachedLine(80); got != "" || len(a.attached.paths()) != 0 {
		t.Errorf("attached line %q, paths %v; want none", got, a.attached.paths())
	}
	a.replaceInput(text, len([]rune(text)))
	if inputOffset(a.input) != len([]rune(text)) {
		t.Errorf("cursor = %d, want end", inputOffset(a.input))
	}
}

func tallText(n int) string {
	var rows []string
	for i := 0; i < n; i++ {
		rows = append(rows, fmt.Sprintf("row%02d", i))
	}
	return strings.Join(rows, "\n")
}

func TestRestoredCursorRowIsDrawn(t *testing.T) {
	text := tallText(maxInputRows * 3)
	n := len([]rune(text))
	for name, off := range map[string]int{"last": n, "first": 0} {
		t.Run(name, func(t *testing.T) {
			a := offlineApp(t)
			a.replaceInput(text, n-off) // scrolled the other way first
			a.restoreInput(inputState{text: text, cursor: off})
			row := strings.Count(string([]rune(text)[:off]), "\n")
			want := fmt.Sprintf("row%02d", row)
			if got := strings.Join(inputRegion(t, a), "\n"); !strings.Contains(got, want) {
				t.Errorf("cursor row %s not drawn:\n%s", want, got)
			}
			if !a.inputOverflow {
				t.Error("inputOverflow not set for a tall input")
			}
		})
	}
}

func TestSavedInputSize(t *testing.T) {
	s := inputState{text: "héllo", tokens: []attachmentToken{{path: "ü/a"}, {path: "ü/a"}, {path: "b"}}}
	if got, want := s.size(), len("héllo")+len("ü/a")*2+len("b"); got != want {
		t.Errorf("size = %d, want %d", got, want)
	}
	if (inputState{}).size() != 0 {
		t.Error("empty size not 0")
	}
}

func TestCursorOnFirstAndLastRow(t *testing.T) {
	long := strings.Repeat("x", 80*2+10) // one line wrapping onto three rows
	cases := []struct {
		name        string
		text        string
		offs        []int
		first, last []bool
	}{
		{"one row", "hello", []int{0, 2, 5}, []bool{true, true, true}, []bool{true, true, true}},
		{"wrapped", long, []int{0, 100, len(long)}, []bool{true, false, false}, []bool{false, false, true}},
		{"lines", "a\nb\nc", []int{0, 2, 4}, []bool{true, false, false}, []bool{false, false, true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := offlineApp(t)
			a.replaceInput(c.text, 0)
			for i, off := range c.offs {
				setInputOffset(&a.input, []rune(c.text), off)
				if got := cursorOnFirstRow(a.input); got != c.first[i] {
					t.Errorf("off %d: first = %v, want %v", off, got, c.first[i])
				}
				if got := cursorOnLastRow(a.input); got != c.last[i] {
					t.Errorf("off %d: last = %v, want %v", off, got, c.last[i])
				}
			}
			if c.name == "wrapped" && inputLines(a.input) != 3 {
				t.Errorf("inputLines = %d, want 3", inputLines(a.input))
			}
		})
	}
}
