package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func keyOf(t tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: t} }

func TestSerializeToken(t *testing.T) {
	for path, want := range map[string]string{
		"a/b-c_d.txt":   "@a/b-c_d.txt",
		"my file.txt":   `@"my file.txt"`,
		`q"uote`:        `@"q\"uote"`,
		`back\slash`:    `@"back\\slash"`,
		"ünï.txt":       `@"ünï.txt"`,
		`all "of" \ it`: `@"all \"of\" \\ it"`,
	} {
		if got := serializeToken(path); got != want {
			t.Errorf("serializeToken(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestChosenTokenIsSteppedOverWhole(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "hi ")
	if !a.insertAttachment("file.txt", 12) {
		t.Fatal("insert refused")
	}
	typeRunes(a, " end")
	if got := a.input.Value(); got != "hi @file.txt end" {
		t.Fatalf("value = %q", got)
	}
	for range 4 { // back over " end"
		press(a, keyOf(tea.KeyLeft))
	}
	if off := inputOffset(a.input); off != 12 {
		t.Fatalf("cursor at %d, want the token's end (12)", off)
	}
	press(a, keyOf(tea.KeyLeft))
	if off := inputOffset(a.input); off != 3 {
		t.Fatalf("cursor at %d after one Left, want the token's start (3)", off)
	}
	press(a, keyOf(tea.KeyRight))
	if off := inputOffset(a.input); off != 12 {
		t.Fatalf("cursor at %d after one Right, want the token's end (12)", off)
	}
	// Typing in front of the token moves it; it stays one token.
	for range 2 {
		press(a, keyOf(tea.KeyLeft))
	}
	typeRunes(a, "XY")
	if got := a.input.Value(); got != "hiXY @file.txt end" {
		t.Fatalf("value = %q", got)
	}
	if got := a.attached.paths(); !slices.Equal(got, []string{"file.txt"}) {
		t.Fatalf("paths = %v after typing before the token", got)
	}
}

func TestBackspaceAndDeleteRemoveWholeToken(t *testing.T) {
	a := offlineApp(t)
	a.insertAttachment("file.txt", 12)
	typeRunes(a, "x")
	press(a, keyOf(tea.KeyBackspace)) // the x
	press(a, keyOf(tea.KeyBackspace))
	if got := a.input.Value(); got != "" {
		t.Fatalf("value = %q after one Backspace at the token's end, want empty", got)
	}
	if got := a.attached.paths(); len(got) != 0 {
		t.Fatalf("paths = %v, want none", got)
	}

	a.insertAttachment("file.txt", 12)
	typeRunes(a, " tail")
	for range 5 {
		press(a, keyOf(tea.KeyLeft))
	}
	press(a, keyOf(tea.KeyLeft))
	press(a, keyOf(tea.KeyDelete))
	if got := a.input.Value(); got != " tail" || len(a.attached.paths()) != 0 {
		t.Fatalf("value %q paths %v after Delete at the token's start", a.input.Value(), a.attached.paths())
	}
}

func TestWordDeleteTakesTheTokenWhole(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "see ")
	a.insertAttachment("dir/file.txt", 1)
	press(a, tea.KeyMsg{Type: tea.KeyCtrlW})
	if got := a.input.Value(); got != "see " {
		t.Fatalf("value = %q, want %q", got, "see ")
	}
	if len(a.attached.paths()) != 0 {
		t.Fatalf("paths = %v", a.attached.paths())
	}
}

func TestDuplicateTokensKeepThePathUntilTheLastIsDeleted(t *testing.T) {
	a := offlineApp(t)
	a.insertAttachment("file.txt", 12)
	typeRunes(a, " ")
	a.insertAttachment("file.txt", 12)
	if got := a.attached.paths(); !slices.Equal(got, []string{"file.txt"}) {
		t.Fatalf("paths = %v, want one entry for two tokens", got)
	}
	if n := a.attached.refs("file.txt"); n != 2 {
		t.Fatalf("refs = %d, want 2", n)
	}
	press(a, keyOf(tea.KeyBackspace))
	if got := a.input.Value(); got != "@file.txt " {
		t.Fatalf("value = %q", got)
	}
	if got := a.attached.paths(); !slices.Equal(got, []string{"file.txt"}) {
		t.Fatalf("paths = %v after deleting one of two tokens", got)
	}
	press(a, keyOf(tea.KeyBackspace)) // the space
	press(a, keyOf(tea.KeyBackspace))
	if got := a.input.Value(); got != "" || len(a.attached.paths()) != 0 {
		t.Fatalf("value %q paths %v after deleting both", got, a.attached.paths())
	}
}

func TestTypedAndPastedAtWordsAttachNothing(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "look at @file.txt and ")
	press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(`@"other file.txt"`), Paste: true})
	if got := a.attached.paths(); len(got) != 0 {
		t.Fatalf("paths = %v, want none", got)
	}
	if strings.Contains(a.View(), "attached:") {
		t.Fatalf("attached line shown for plain text:\n%s", a.View())
	}
	// Plain text next to a chosen token does not join the set either.
	a.insertAttachment("real.txt", 5)
	typeRunes(a, " @file.txt")
	if got := a.attached.paths(); !slices.Equal(got, []string{"real.txt"}) {
		t.Fatalf("paths = %v", got)
	}
}

func TestPasteBeforeATokenKeepsIt(t *testing.T) {
	a := offlineApp(t)
	a.insertAttachment("file.txt", 12)
	press(a, keyOf(tea.KeyLeft))
	press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("@file.txt"), Paste: true})
	if got := a.input.Value(); got != "@file.txt@file.txt" {
		t.Fatalf("value = %q", got)
	}
	// The pasted text is plain; the chosen token is the one that follows it.
	if tk := a.attached.tokens; len(tk) != 1 || tk[0].start != 9 || tk[0].end != 18 {
		t.Fatalf("tokens = %+v, want one at [9,18)", tk)
	}
}

func TestTokenOnASecondLine(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "one")
	press(a, altEnter)
	typeRunes(a, "two ")
	a.insertAttachment("f.txt", 1)
	if got := a.input.Value(); got != "one\ntwo @f.txt" {
		t.Fatalf("value = %q", got)
	}
	press(a, keyOf(tea.KeyLeft))
	if off := inputOffset(a.input); off != 8 {
		t.Fatalf("cursor at %d, want 8", off)
	}
	typeRunes(a, "Z")
	if got := a.input.Value(); got != "one\ntwo Z@f.txt" {
		t.Fatalf("value = %q", got)
	}
	// Insert in the middle of the first line, with a token on the second.
	press(a, tea.KeyMsg{Type: tea.KeyCtrlP})
	a.insertAttachment("g.txt", 1)
	if got := a.attached.paths(); !slices.Equal(got, []string{"f.txt", "g.txt"}) {
		t.Fatalf("paths = %v", got)
	}
	if got := a.input.Value(); got != "one@g.txt\ntwo Z@f.txt" {
		t.Fatalf("value = %q", got)
	}
	// Both spans are in step with the text: one Backspace takes the first
	// token whole, and the second still goes whole as well.
	press(a, keyOf(tea.KeyBackspace))
	if got := a.input.Value(); got != "one\ntwo Z@f.txt" || !slices.Equal(a.attached.paths(), []string{"f.txt"}) {
		t.Fatalf("value %q paths %v", got, a.attached.paths())
	}
}

func TestAttachedLineListsExactlyTheSetWithSizes(t *testing.T) {
	a := offlineApp(t)
	a.insertAttachment("b.txt", 2048)
	typeRunes(a, " ")
	a.insertAttachment("a.txt", 12)
	typeRunes(a, " ")
	a.insertAttachment("b.txt", 2048)
	if !strings.Contains(a.View(), "attached: a.txt (12 B), b.txt (2.0 KB)") {
		t.Fatalf("view lacks the attached line:\n%s", a.View())
	}
	press(a, keyOf(tea.KeyBackspace)) // the last b.txt token... and nothing else
	press(a, keyOf(tea.KeyBackspace))
	press(a, keyOf(tea.KeyBackspace))
	if !strings.Contains(a.View(), "attached: b.txt (2.0 KB)") || strings.Contains(a.View(), "a.txt (") {
		t.Fatalf("attached line after deleting a.txt:\n%s", a.View())
	}
}

func TestQuotedPathRoundTrips(t *testing.T) {
	a := offlineApp(t)
	path := `d ir/my "f\x".txt`
	a.insertAttachment(path, 3)
	if got, want := a.input.Value(), `@"d ir/my \"f\\x\".txt"`; got != want {
		t.Fatalf("value = %q, want %q", got, want)
	}
	if got := a.attached.paths(); !slices.Equal(got, []string{path}) {
		t.Fatalf("paths = %v", got)
	}
	// One Left steps over the whole quoted token.
	press(a, keyOf(tea.KeyLeft))
	if off := inputOffset(a.input); off != 0 {
		t.Fatalf("cursor at %d, want 0", off)
	}
}

func TestNinthDistinctAttachmentIsRefused(t *testing.T) {
	a := offlineApp(t)
	for i := range maxAttachments {
		if !a.insertAttachment(strings.Repeat("a", i+1), 1) {
			t.Fatalf("attachment %d refused", i)
		}
	}
	if a.insertAttachment("zzz", 1) {
		t.Fatal("ninth distinct path accepted")
	}
	if !a.insertAttachment("a", 1) {
		t.Fatal("another token for a path already in the set refused")
	}
}

// The submit carries the set, once per path, and the input text as typed.
func TestSubmitSendsThePendingSet(t *testing.T) {
	d, rec := startRigWith(t)
	a := d.app
	typeRunes(a, "review ")
	a.insertAttachment("my file.txt", 3)
	typeRunes(a, " ")
	a.insertAttachment("b.txt", 3)
	typeRunes(a, " ")
	a.insertAttachment("my file.txt", 3)
	typeRunes(a, " @typed.txt")
	d.send(keyOf(tea.KeyEnter))
	d.until("the submit", func(string) bool { return len(rec.requests()) == 1 })
	req := rec.requests()[0]
	if want := []string{"b.txt", "my file.txt"}; !slices.Equal(req.Attachments, want) {
		t.Errorf("attachments = %v, want %v", req.Attachments, want)
	}
	if want := `review @"my file.txt" @b.txt @"my file.txt" @typed.txt`; req.Input != want {
		t.Errorf("input = %q, want %q", req.Input, want)
	}
}

func TestDeletingTypedAtNextToATokenKeepsTheToken(t *testing.T) {
	for _, typed := range []string{"@", "@@"} {
		a := offlineApp(t)
		typeRunes(a, typed)
		a.insertAttachment("a.txt", 1)
		press(a, keyOf(tea.KeyLeft))
		press(a, keyOf(tea.KeyBackspace))
		want := typed[1:] + "@a.txt"
		if got := a.input.Value(); got != want {
			t.Fatalf("%q: value = %q, want %q", typed, got, want)
		}
		if p := a.attached.paths(); len(p) != 1 || p[0] != "a.txt" || len(a.attached.tokens) != 1 {
			t.Fatalf("%q: paths = %v tokens = %+v", typed, p, a.attached.tokens)
		}
		if !strings.Contains(a.View(), "attached: a.txt") {
			t.Fatalf("%q: no attached line in view", typed)
		}
	}
}

func TestDeletingTypedAtBetweenTokensKeepsBoth(t *testing.T) {
	a := offlineApp(t)
	a.insertAttachment("a.txt", 1)
	typeRunes(a, "@")
	a.insertAttachment("b.txt", 1)
	press(a, keyOf(tea.KeyLeft)) // over b.txt
	press(a, keyOf(tea.KeyLeft)) // before the typed @
	press(a, keyOf(tea.KeyDelete))
	if got := a.input.Value(); got != "@a.txt@b.txt" {
		t.Fatalf("value = %q", got)
	}
	if p := a.attached.paths(); len(p) != 2 || len(a.attached.tokens) != 2 {
		t.Fatalf("paths = %v tokens = %+v", p, a.attached.tokens)
	}
}

func TestInPlaceRewriteOfTokenIsRefusedAndPlainTextKept(t *testing.T) {
	alt := func(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: true} }
	for name, tc := range map[string]struct {
		setup func(a *App)
		key   tea.KeyMsg
		want  string   // the value after the key
		paths []string // the set after the key
	}{
		"alt+u at token start": {func(a *App) {
			typeRunes(a, "see ")
			a.insertAttachment("my/File.txt", 1)
			typeRunes(a, " x")
			for range 3 { // x, the space, then the token whole
				press(a, keyOf(tea.KeyLeft))
			}
		}, alt('u'), "see @my/File.txt x", []string{"my/File.txt"}},
		"alt+c on a word glued to a token": {func(a *App) {
			typeRunes(a, "abc")
			a.insertAttachment("f.txt", 1)
			press(a, keyOf(tea.KeyHome))
		}, alt('c'), "Abc@f.txt", []string{"f.txt"}},
		"alt+l reaching token": {func(a *App) {
			typeRunes(a, "SEE ")
			a.insertAttachment("MY/File.TXT", 1)
			press(a, keyOf(tea.KeyHome))
			press(a, alt('l')) // the plain word: lowered
		}, alt('l'), "see @MY/File.TXT", []string{"MY/File.TXT"}},
		"alt+u on a word glued to a token": {func(a *App) {
			typeRunes(a, "abc")
			a.insertAttachment("f.txt", 1)
			press(a, keyOf(tea.KeyHome))
		}, alt('u'), "abc@f.txt", []string{"f.txt"}},
		"alt+l on a token glued to a word": {func(a *App) {
			a.insertAttachment("F.TXT", 1)
			typeRunes(a, "XY")
			press(a, keyOf(tea.KeyHome))
		}, alt('l'), "@F.TXTXY", []string{"F.TXT"}},
		"ctrl+t at token end before a typed rune": {func(a *App) {
			a.insertAttachment("ab.txt", 1)
			typeRunes(a, "y")
			press(a, keyOf(tea.KeyLeft))
		}, keyOf(tea.KeyCtrlT), "@ab.txty", []string{"ab.txt"}},
		"ctrl+t after a token and a typed rune": {func(a *App) {
			a.insertAttachment("ab.txt", 1)
			typeRunes(a, "y")
		}, keyOf(tea.KeyCtrlT), "@ab.txty", []string{"ab.txt"}},
		"ctrl+t at token start after a typed rune": {func(a *App) {
			typeRunes(a, "x")
			a.insertAttachment("f.txt", 1)
			press(a, keyOf(tea.KeyLeft))
		}, keyOf(tea.KeyCtrlT), "x@f.txt", []string{"f.txt"}},
		"ctrl+t at the end of a token": {func(a *App) {
			typeRunes(a, "x")
			a.insertAttachment("f.txt", 1)
		}, keyOf(tea.KeyCtrlT), "x@f.txt", []string{"f.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			a := offlineApp(t)
			tc.setup(a)
			before, beforeOff := a.input.Value(), inputOffset(a.input)
			press(a, tc.key)
			if got := a.input.Value(); got != tc.want {
				t.Fatalf("value = %q, want %q", got, tc.want)
			}
			if got := a.attached.paths(); !slices.Equal(got, tc.paths) || len(a.attached.tokens) != 1 {
				t.Fatalf("paths = %v tokens = %+v, want %v in one token", got, a.attached.tokens, tc.paths)
			}
			if tok := a.attached.tokens[0]; string([]rune(tc.want)[tok.start:tok.end]) != serializeToken(tc.paths[0]) {
				t.Fatalf("token span %+v does not cover its text in %q", tok, tc.want)
			}
			if got := inputOffset(a.input); tc.want == before && got != beforeOff {
				t.Fatalf("refused edit moved the cursor to %d, want it left at %d", got, beforeOff)
			}
			if !strings.Contains(a.View(), "attached: "+tc.paths[0]+" (1 B)") {
				t.Fatalf("view lacks the attached line:\n%s", a.View())
			}
		})
	}
}

func TestAttachedLineFoldsIntoMore(t *testing.T) {
	a := offlineApp(t)
	for _, p := range []string{"one.txt", "two.txt", "three.txt", "four.txt"} {
		a.insertAttachment(p, 1)
	}
	for _, tc := range []struct {
		width int
		want  string
	}{
		{200, "attached: four.txt (1 B), one.txt (1 B), three.txt (1 B), two.txt (1 B)"},
		{50, "attached: four.txt (1 B), one.txt (1 B), +2 more"},
		{20, "attached: +4 more"},
	} {
		if got := a.attachedLine(tc.width); got != tc.want {
			t.Fatalf("width %d: %q, want %q", tc.width, got, tc.want)
		}
	}
}

func TestWordTransformBesideTokenKeepsIt(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "see ")
	a.insertAttachment("file.txt", 1)
	press(a, keyOf(tea.KeyHome))
	press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}, Alt: true})
	if got := a.input.Value(); got != "SEE @file.txt" || !slices.Equal(a.attached.paths(), []string{"file.txt"}) {
		t.Fatalf("value = %q paths = %v", got, a.attached.paths())
	}
}
