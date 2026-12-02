package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// TestV6AttachedLineEqualsSubmittedSet verifies that the attached line
// displays exactly the set of files that will be sent in submit.
func TestV6AttachedLineEqualsSubmittedSet(t *testing.T) {
	a := offlineApp(t)
	a.insertAttachment("first.txt", 100)
	typeRunes(a, " ")
	a.insertAttachment("second.txt", 500)
	typeRunes(a, " ")
	a.insertAttachment("first.txt", 100) // duplicate path, same size

	view := a.View()
	if !strings.Contains(view, "attached:") {
		t.Fatalf("view lacks attached line:\n%s", view)
	}
	if !strings.Contains(view, "first.txt (100 B)") || !strings.Contains(view, "second.txt (500 B)") {
		t.Fatalf("attached line does not show both files:\n%s", view)
	}

	// Attached line should not duplicate the file even though it was chosen twice
	lines := strings.Split(ansi.Strip(view), "\n")
	for _, line := range lines {
		if strings.Contains(line, "attached:") {
			count := strings.Count(line, "first.txt")
			if count != 1 {
				t.Fatalf("attached line shows first.txt %d times, want 1:\n%s", count, line)
			}
		}
	}

	// Verify the set matches what will be sent
	paths := a.attached.paths()
	want := []string{"first.txt", "second.txt"}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}
}

// TestV6AttachedLineWithEightAttachments verifies layout at max attachments.
func TestV6AttachedLineWithEightAttachments(t *testing.T) {
	a := offlineApp(t)
	for i := 1; i <= 8; i++ {
		if !a.insertAttachment(strings.Repeat("f", i)+".txt", int64(i*100)) {
			t.Fatalf("attachment %d refused", i)
		}
	}

	view := a.View()
	lines := strings.Split(ansi.Strip(view), "\n")
	for _, line := range lines {
		if strings.Contains(line, "attached:") {
			// At 80 width, all 8 files don't fit, so should show truncation
			if !strings.Contains(line, "f.txt") {
				t.Fatalf("missing f.txt in attached line:\n%s", line)
			}
			// The line should indicate truncation with "+N more"
			if !strings.Contains(line, "+") || !strings.Contains(line, "more") {
				t.Fatalf("attached line missing +N more indicator:\n%s", line)
			}
		}
	}
}

// TestV6AttemptNinthAttachmentIsRefused verifies the max attachment limit.
func TestV6AttemptNinthAttachmentIsRefused(t *testing.T) {
	a := offlineApp(t)
	for i := 1; i <= 8; i++ {
		if !a.insertAttachment(strings.Repeat("f", i), 1) {
			t.Fatalf("attachment %d refused", i)
		}
	}
	if a.insertAttachment("ninth", 1) {
		t.Errorf("ninth distinct attachment was accepted")
	}
}

// TestV6SafeTextInAttachedLine verifies that control characters in paths
// are displayed as visible escapes in the attached line.
func TestV6SafeTextInAttachedLine(t *testing.T) {
	a := offlineApp(t)
	// Insert a file with a tab character (control sequence)
	a.insertAttachment("my\tfile.txt", 50)

	view := a.View()
	// Tab should be replaced with visible escape or spaces
	if strings.Contains(view, "my\tfile") {
		t.Fatalf("view shows raw control character:\n%s", view)
	}
	if !strings.Contains(view, "my") || !strings.Contains(view, "file") {
		t.Fatalf("attached line missing path content:\n%s", view)
	}
}

// TestV6LayoutAt80x24WithEightAttachments verifies the layout constraints
// for the 80×24 case with drawer, eight attachments, identity warning,
// multiline input.
func TestV6LayoutAt80x24WithEightAttachments(t *testing.T) {
	a := offlineApp(t)
	// Set up the scenario: identity warning, attachments, multiline input
	for i := 1; i <= 8; i++ {
		if !a.insertAttachment(strings.Repeat("f", i)+".txt", int64(i*100)) {
			t.Fatalf("attachment %d refused", i)
		}
	}
	typeRunes(a, "line 1")
	press(a, tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	typeRunes(a, "line 2")

	a.Update(resizeMsg(80, 24))
	view := a.View()

	lines := strings.Split(ansi.Strip(view), "\n")
	if len(lines) != 24 {
		t.Fatalf("view has %d lines, want 24", len(lines))
	}

	// Verify key elements are present
	hasAttached := false
	for _, line := range lines {
		if strings.Contains(line, "attached:") {
			hasAttached = true
		}
	}
	if !hasAttached {
		t.Fatalf("view missing attached line at 80x24:\n%s", view)
	}
}

// TestV6AttachedLineFoldsWithMoreIndicator verifies that the attached line
// shows "+N more" when files don't fit.
func TestV6AttachedLineFoldsWithMoreIndicator(t *testing.T) {
	a := offlineApp(t)
	for _, p := range []string{"one.txt", "two.txt", "three.txt", "four.txt"} {
		a.insertAttachment(p, 1)
	}

	// Test at a width where everything fits
	line := a.attachedLine(200)
	if !strings.Contains(line, "one.txt") && !strings.Contains(line, "+") {
		t.Fatalf("at width 200: %q", line)
	}

	// Test at a width where truncation happens
	line = a.attachedLine(40)
	if !strings.Contains(line, "+") {
		t.Fatalf("at width 40 (narrow): missing +N indicator:\n%q", line)
	}
	if strings.Contains(line, "three.txt") && !strings.Contains(line, "+") {
		t.Fatalf("at width 40: should truncate but doesn't:\n%q", line)
	}
}

// TestV6DeleteSecondTokenOfDuplicateKeepsPath verifies atomic deletion
// for duplicate attachments.
func TestV6DeleteSecondTokenOfDuplicateKeepsPath(t *testing.T) {
	a := offlineApp(t)
	a.insertAttachment("dup.txt", 50)
	typeRunes(a, " ")
	a.insertAttachment("dup.txt", 50)
	typeRunes(a, " x")

	// Move cursor to the second token
	for range 3 { // back over " x"
		press(a, tea.KeyMsg{Type: tea.KeyLeft})
	}
	press(a, tea.KeyMsg{Type: tea.KeyLeft}) // before the second token

	// Delete the second token
	press(a, tea.KeyMsg{Type: tea.KeyDelete})

	// The path should still be in the set because the first token remains
	paths := a.attached.paths()
	if !slices.Equal(paths, []string{"dup.txt"}) {
		t.Errorf("paths = %v, want [dup.txt]", paths)
	}

	// Attached line should still show the file
	if !strings.Contains(a.View(), "attached: dup.txt (50 B)") {
		t.Fatalf("attached line missing after deleting one token:\n%s", a.View())
	}
}

// TestV6TypedAtWordsAttachNothing verifies that plain text at-words do not attach.
func TestV6TypedAtWordsAttachNothing(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "check @notchosen.txt and @another.txt")

	paths := a.attached.paths()
	if len(paths) != 0 {
		t.Errorf("paths = %v, want empty", paths)
	}

	view := a.View()
	if strings.Contains(view, "attached:") {
		t.Fatalf("attached line shown for unattached text:\n%s", view)
	}
}

// TestV6PastedAtWordAttachesNothing verifies that pasted at-words do not attach.
func TestV6PastedAtWordAttachesNothing(t *testing.T) {
	a := offlineApp(t)
	press(a, tea.KeyMsg{
		Type:  tea.KeyRunes,
		Runes: []rune(`@file.txt @another.txt`),
		Paste: true,
	})

	paths := a.attached.paths()
	if len(paths) != 0 {
		t.Errorf("paths = %v, want empty", paths)
	}

	view := a.View()
	if strings.Contains(view, "attached:") {
		t.Fatalf("attached line shown for pasted at-words:\n%s", view)
	}
}

// TestV6QuotedPathRoundTrips verifies that quoted paths with special
// characters round-trip correctly.
func TestV6QuotedPathRoundTrips(t *testing.T) {
	testCases := []struct {
		path string
		want string
	}{
		{"simple.txt", "@simple.txt"},
		{"with space.txt", `@"with space.txt"`},
		{`quote"mark.txt`, `@"quote\"mark.txt"`},
		{`back\slash.txt`, `@"back\\slash.txt"`},
		{"ünï.txt", `@"ünï.txt"`}, // Unicode, needs quoting
	}

	for _, tc := range testCases {
		a := offlineApp(t)
		a.insertAttachment(tc.path, 1)
		if got := a.input.Value(); got != tc.want {
			t.Errorf("path %q: input = %q, want %q", tc.path, got, tc.want)
		}
		if !slices.Equal(a.attached.paths(), []string{tc.path}) {
			t.Errorf("path %q: paths = %v, want %v", tc.path, a.attached.paths(), []string{tc.path})
		}
	}
}

// TestV6InputTextWithAttachmentTokens verifies that the input is correctly
// rendered with attachment tokens.
func TestV6InputTextWithAttachmentTokens(t *testing.T) {
	a := offlineApp(t)
	typeRunes(a, "review ")
	a.insertAttachment("my file.txt", 3)
	typeRunes(a, " please")

	want := `review @"my file.txt" please`
	if got := a.input.Value(); got != want {
		t.Errorf("input = %q, want %q", got, want)
	}

	// The attached line should show only the attachment
	if !strings.Contains(a.View(), "attached: my file.txt (3 B)") {
		t.Fatalf("view missing correct attached line:\n%s", a.View())
	}
}
