package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// commitAs commits with the given message, author and an optional file change, and returns the id.
func commitAs(t *testing.T, dir, message, authorName, authorEmail string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		rawGit(t, dir, "add", "--", name)
	}
	rawGit(t, dir, "-c", "user.name="+authorName, "-c", "user.email="+authorEmail, "commit", "-q", "--allow-empty", "-m", message)
	return rawGit(t, dir, "rev-parse", "HEAD")
}

func logIDs(res LogResult) []string {
	var ids []string
	for _, c := range res.Commits {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestLogNewestFirstWithFields(t *testing.T) {
	h := newHistory(t)
	res, err := h.r.Log(context.Background(), h.c3, LogOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{h.c3, h.m, h.c2, h.f1, h.c1}
	if got := logIDs(res); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("log %v, want %v", got, want)
	}
	c := res.Commits[1]
	if len(c.Parents) != 2 || c.Parents[0] != h.c2 || c.Parents[1] != h.f1 {
		t.Fatalf("merge's parents %v", c.Parents)
	}
	if c.AuthorName != "T" || c.AuthorEmail != "" || c.AuthorDate != "2026-01-01T00:00:00+00:00" && c.AuthorDate != "2026-01-01T00:00:00Z" || c.Message != "merge" {
		t.Fatalf("commit %+v", c)
	}
	if len(res.Commits[4].Parents) != 0 {
		t.Fatalf("root commit has parents %v", res.Commits[4].Parents)
	}
}

func TestLogWithAndWithoutPath(t *testing.T) {
	h := newHistory(t)
	res, err := h.r.Log(context.Background(), h.c3, LogOptions{Path: "b.txt"}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got := logIDs(res); fmt.Sprint(got) != fmt.Sprint([]string{h.c2}) {
		t.Fatalf("log of b.txt %v, want %s", got, h.c2)
	}
	res, err = h.r.Log(context.Background(), h.c3, LogOptions{Path: "./f.txt"}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got := logIDs(res); fmt.Sprint(got) != fmt.Sprint([]string{h.f1}) {
		t.Fatalf("log of f.txt %v, want %s", got, h.f1)
	}
	if _, err := h.r.Log(context.Background(), h.c3, LogOptions{Path: "../x"}, testTimeout); CodeOf(err) != CodeBadPath {
		t.Fatalf("path leaving the workspace: %v", err)
	}
}

func TestLogPathIsLiteral(t *testing.T) {
	h := newHistory(t)
	res, err := h.r.Log(context.Background(), h.c3, LogOptions{Path: "*.txt"}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Commits) != 0 {
		t.Fatalf("wildcard matched: %v", logIDs(res))
	}
	res, err = h.r.Log(context.Background(), h.c3, LogOptions{Path: ":(glob)**"}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Commits) != 0 {
		t.Fatalf("pathspec magic matched: %v", logIDs(res))
	}
}

func TestLogMaxCount(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	var ids []string
	for i := 0; i < 105; i++ {
		ids = append(ids, commitAs(t, dir, fmt.Sprintf("c%d", i), "T", "t@example.com", map[string]string{"f": fmt.Sprint(i)}))
	}
	adopt(t, r)
	head := ids[len(ids)-1]
	for _, tc := range []struct{ ask, want int }{{0, 20}, {1, 1}, {100, 100}} {
		res, err := r.Log(context.Background(), head, LogOptions{MaxCount: tc.ask}, testTimeout)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Commits) != tc.want {
			t.Fatalf("max_count %d returned %d, want %d", tc.ask, len(res.Commits), tc.want)
		}
		if res.Commits[0].ID != head {
			t.Fatalf("first commit %s, want the head", res.Commits[0].ID)
		}
	}
	res, err := r.Log(context.Background(), head, LogOptions{MaxCount: 100, Path: "f"}, testTimeout)
	if err != nil || len(res.Commits) != 100 {
		t.Fatalf("limited by path: %d commits, %v", len(res.Commits), err)
	}
	for _, bad := range []int{101, -1} {
		if _, err := r.Log(context.Background(), head, LogOptions{MaxCount: bad}, testTimeout); err == nil {
			t.Fatalf("max_count %d accepted", bad)
		}
	}
}

func TestLogRefusesAnUnresolvedRevision(t *testing.T) {
	h := newHistory(t)
	if _, err := h.r.Log(context.Background(), "HEAD", LogOptions{}, testTimeout); err == nil {
		t.Fatal("the text HEAD was accepted in place of a commit id")
	}
}

func TestLogAddressesOff(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	message := "subject\n\nBody mentions bob <bob@example.com> and stays.\n\nSigned-off-by: Alice A <alice@example.com>\nCo-authored-by: Carol <carol@example.com>\nReviewed-by: <dan@example.com>\nSee: https://example.com/a@b\nBug: 7"
	id := commitAs(t, dir, message, "Author", "author@example.com", map[string]string{"f": "1"})
	adopt(t, r)
	res, err := r.Log(context.Background(), id, LogOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	c := res.Commits[0]
	if c.AuthorEmail != "" || c.AuthorName != "Author" {
		t.Fatalf("identity %+v", c)
	}
	want := "subject\n\nBody mentions bob <bob@example.com> and stays.\n\nSigned-off-by: Alice A\nCo-authored-by: Carol\nReviewed-by:\nSee: https://example.com/a@b\nBug: 7"
	if c.Message != want {
		t.Fatalf("message %q, want %q", c.Message, want)
	}
	if strings.Contains(fmt.Sprintf("%+v", res), "committer") {
		t.Fatal("a committer is returned")
	}
}

func TestLogAddressesOn(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	message := "subject\n\nBody <bob@example.com>\n\nCo-authored-by: Carol <carol@example.com>"
	id := commitAs(t, dir, message, "Author", "author@example.com", map[string]string{"f": "1"})
	adopt(t, r)
	res, err := r.Log(context.Background(), id, LogOptions{Emails: true}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if c := res.Commits[0]; c.AuthorEmail != "author@example.com" || c.Message != message {
		t.Fatalf("commit %+v", c)
	}
}

// redactCases are messages and what each is with log_emails = false: the address is removed from a
// trailer-block line of the form `<token>: <name> <address>` where git finds the block, and from
// nothing else.
var redactCases = []struct{ name, in, want string }{
	{"no trailer block", "subject\n\nbody", "subject\n\nbody"},
	{"subject only", "Signed-off-by: A <a@b.c>", "Signed-off-by: A <a@b.c>"},
	{"trailer", "s\n\nSigned-off-by: A B <a@b.c>", "s\n\nSigned-off-by: A B"},
	{"address in an earlier paragraph", "s\n\nCo-authored-by: A <a@b.c>\n\nlast paragraph", "s\n\nCo-authored-by: A <a@b.c>\n\nlast paragraph"},
	{"same text before the block", "s\n\nCc: A <a@x.com>\n\nCc: A <a@x.com>", "s\n\nCc: A <a@x.com>\n\nCc: A"},
	{"mixed last paragraph", "s\n\nprose <a@b.c>\nCc: A <a@b.c>", "s\n\nprose <a@b.c>\nCc: A <a@b.c>"},
	{"address not at the end", "s\n\nSigned-off-by: A <a@b.c> (note)", "s\n\nSigned-off-by: A <a@b.c> (note)"},
	{"no address", "s\n\nSigned-off-by: A", "s\n\nSigned-off-by: A"},
	{"cherry-picked line and sign-off", "s\n\n(cherry picked from commit 0123456789abcdef)\nSigned-off-by: A <a@x.com>", "s\n\n(cherry picked from commit 0123456789abcdef)\nSigned-off-by: A"},
	{"a quarter of the lines with a sign-off", "s\n\nprose one\nprose two\nSigned-off-by: A <a@x.com>", "s\n\nprose one\nprose two\nSigned-off-by: A"},
	{"a quarter of the lines without a git-written trailer", "s\n\nprose one\nprose two\nCc: A <a@x.com>", "s\n\nprose one\nprose two\nCc: A <a@x.com>"},
	{"continuation after the last trailer", "s\n\nCc: A <a@x.com>\n  continued", "s\n\nCc: A\n  continued"},
	{"leading continuation line", "s\n\n  lead\nCc: A <a@x.com>", "s\n\n  lead\nCc: A <a@x.com>"},
	{"continuation line", "s\n\nFixes: x\n  more <a@b.c>\nCc: A <a@b.c>", "s\n\nFixes: x\n  more <a@b.c>\nCc: A"},
	{"issue reference above a trailer", "fix thing\n\n#123\nCo-authored-by: X <x@y.com>", "fix thing\n\n#123\nCo-authored-by: X"},
	{"comment line above a trailer", "s\n\n#comment\nCc: A <a@x.com>", "s\n\n#comment\nCc: A"},
	{"comment line ends a continuation", "s\n\nprose\n  lead\n#comment\nCc: A <a@x.com>", "s\n\nprose\n  lead\n#comment\nCc: A <a@x.com>"},
	{"comment paragraph after the block", "s\n\nCc: A <a@x.com>\n\n# comment", "s\n\nCc: A\n\n# comment"},
	{"issue reference paragraph after the block", "s\n\nCo-authored-by: X <x@y.com>\n\n#123", "s\n\nCo-authored-by: X\n\n#123"},
	{"conflicts after the block", "s\n\nCc: A <a@x.com>\n\nConflicts:\n\tfoo.txt", "s\n\nCc: A\n\nConflicts:\n\tfoo.txt"},
	{"commented conflicts after the block", "s\n\nCc: A <a@x.com>\n\n# Conflicts:\n#\tfoo.txt", "s\n\nCc: A\n\n# Conflicts:\n#\tfoo.txt"},
	{"carriage return", "s\n\nCc: A <a@x.com>\r", "s\n\nCc: A\r"},
}

// TestLogRedactsTrailerAddresses commits each message verbatim and checks the log against what git
// itself takes for the trailer block.
func TestLogRedactsTrailerAddresses(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	ids := map[string]string{}
	var head string
	for _, tc := range redactCases {
		rawGit(t, dir, "commit", "-q", "--allow-empty", "--cleanup=verbatim", "-m", tc.in)
		head = rawGit(t, dir, "rev-parse", "HEAD")
		ids[head] = tc.name
	}
	adopt(t, r)
	res, err := r.Log(context.Background(), head, LogOptions{MaxCount: MaxLogCount}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Commits) != len(redactCases) {
		t.Fatalf("%d commits, want %d", len(res.Commits), len(redactCases))
	}
	for i, c := range res.Commits {
		tc := redactCases[len(redactCases)-1-i]
		if ids[c.ID] != tc.name {
			t.Fatalf("commit %d is %q, want %q", i, ids[c.ID], tc.name)
		}
		if c.Message != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, c.Message, tc.want)
		}
		if c.trailers != "" {
			t.Errorf("%s: the trailer block %q is kept on the commit", tc.name, c.trailers)
		}
	}
}

// TestLogTrailerBlockUsesTheConfiguredCommentCharacter: with core.commentChar set, a line that
// begins with it is a comment to git when it finds the trailer block, and "#" is not.
func TestLogTrailerBlockUsesTheConfiguredCommentCharacter(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	rawGit(t, dir, "config", "core.commentChar", ";")
	rawGit(t, dir, "commit", "-q", "--allow-empty", "--cleanup=verbatim", "-m", "s\n\n;123\nCo-authored-by: X <x@y.com>")
	semicolon := rawGit(t, dir, "rev-parse", "HEAD")
	rawGit(t, dir, "commit", "-q", "--allow-empty", "--cleanup=verbatim", "-m", "s\n\nprose\n  lead\n#123\nCc: A <a@x.com>")
	hash := rawGit(t, dir, "rev-parse", "HEAD")
	adopt(t, r)
	res, err := r.Log(context.Background(), hash, LogOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got := logIDs(res); fmt.Sprint(got) != fmt.Sprint([]string{hash, semicolon}) {
		t.Fatalf("log %v", got)
	}
	if got, want := res.Commits[1].Message, "s\n\n;123\nCo-authored-by: X"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := res.Commits[0].Message, "s\n\nprose\n  lead\n#123\nCc: A <a@x.com>"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// TestLogTrailerBlockUsesTheSystemAndUserTrailerConfiguration: the operation's file replaces the
// system and user configuration, but the values by which git finds the trailer block are passed
// again, so the block is the one the operator's git finds: a comment character from the user's
// file, a comment string from the system's, and a trailer key from the user's.
func TestLogTrailerBlockUsesTheSystemAndUserTrailerConfiguration(t *testing.T) {
	f := newConfigFixture(t, "[core]\n\tcommentChar = \";\"\n[trailer \"acked\"]\n\tkey = Acked\n")
	if err := os.WriteFile(filepath.Join(f.home, "gitconfig-system"), []byte("[core]\n\tcommentString = \"//\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit := func(message string) string {
		t.Helper()
		f.git(t, "commit", "-q", "--allow-empty", "--cleanup=verbatim", "-m", message)
		return strings.TrimSpace(f.git(t, "rev-parse", "HEAD"))
	}
	// The user's ";" is read after the system's "//", so ";" is the comment character.
	comment := commit("s\n\n;123\nCo-authored-by: X <x@y.com>")
	// One configured trailer in four lines is a trailer block.
	configured := commit("s\n\nprose one\nprose two\nprose three\nAcked: A <a@x.com>")
	// "//" is not in effect, so this is no trailer block.
	slashes := commit("s\n\n//123\nCc: B <b@x.com>")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	res, err := f.r.Log(context.Background(), slashes, LogOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got := logIDs(res); fmt.Sprint(got) != fmt.Sprint([]string{slashes, configured, comment}) {
		t.Fatalf("log %v", got)
	}
	for i, want := range []string{
		"s\n\n//123\nCc: B <b@x.com>",
		"s\n\nprose one\nprose two\nprose three\nAcked: A",
		"s\n\n;123\nCo-authored-by: X",
	} {
		if got := res.Commits[i].Message; got != want {
			t.Errorf("commit %d: %q, want %q", i, got, want)
		}
	}
}

func TestTrailerOverridesAreTheTrailerKeysInOrder(t *testing.T) {
	c := &Captured{Entries: []ConfigEntry{
		{Scope: "system", Key: "core.commentstring", Value: "//", HasValue: true},
		{Scope: "global", Key: "core.commentchar", Value: ";", HasValue: true},
		{Scope: "global", Key: "trailer.Acked.key", Value: "Acked", HasValue: true},
		{Scope: "global", Key: "trailer.acked.command", Value: "false", HasValue: true},
		{Scope: "global", Key: "core.autocrlf", Value: "true", HasValue: true},
		{Scope: "local", Key: "trailer.separators", Value: ":=", HasValue: true},
		{Scope: "local", Key: "core.commentchar"},
	}}
	got := c.trailerOverrides()
	want := [][2]string{{"core.commentstring", "//"}, {"core.commentchar", ";"}, {"trailer.Acked.key", "Acked"}, {"trailer.acked.command", "false"}, {"trailer.separators", ":="}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// TestLogTrailerTokenConfiguredByAnyVariable: git takes a token for a configured trailer when any
// trailer.<token>.* variable names it, not only key, so each is passed again from the system and
// user files. A command configured for a token is stored by the log process and never run.
func TestLogTrailerTokenConfiguredByAnyVariable(t *testing.T) {
	f := newConfigFixture(t, "")
	mark := filepath.Join(f.home, "trailer-command-ran")
	program := filepath.Join(f.home, "trailer-command")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n: > '"+mark+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	user := "[trailer \"acked\"]\n\twhere = after\n[trailer \"tested\"]\n\tcommand = \"" + program + " $ARG\"\n"
	if err := os.WriteFile(filepath.Join(f.home, ".gitconfig"), []byte(user), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.home, "gitconfig-system"), []byte("[trailer \"seen\"]\n\tifExists = add\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit := func(message string) string {
		t.Helper()
		f.git(t, "commit", "-q", "--allow-empty", "--cleanup=verbatim", "-m", message)
		return strings.TrimSpace(f.git(t, "rev-parse", "HEAD"))
	}
	// One configured trailer in four lines is a trailer block; an unconfigured one is not.
	where := commit("s\n\nprose one\nprose two\nprose three\nAcked: A <a@x.com>")
	command := commit("s\n\nprose one\nprose two\nprose three\nTested: B <b@x.com>")
	ifExists := commit("s\n\nprose one\nprose two\nprose three\nSeen: C <c@x.com>")
	plain := commit("s\n\nprose one\nprose two\nprose three\nNoted: D <d@x.com>")
	if err := f.r.Adopt(f.capture(t)); err != nil {
		t.Fatal(err)
	}
	res, err := f.r.Log(context.Background(), plain, LogOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got := logIDs(res); fmt.Sprint(got) != fmt.Sprint([]string{plain, ifExists, command, where}) {
		t.Fatalf("log %v", got)
	}
	for i, want := range []string{
		"s\n\nprose one\nprose two\nprose three\nNoted: D <d@x.com>",
		"s\n\nprose one\nprose two\nprose three\nSeen: C",
		"s\n\nprose one\nprose two\nprose three\nTested: B",
		"s\n\nprose one\nprose two\nprose three\nAcked: A",
	} {
		if got := res.Commits[i].Message; got != want {
			t.Errorf("commit %d: %q, want %q", i, got, want)
		}
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the configured trailer command ran")
	}
}

func TestLogProtectedPaths(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	c1 := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"d/a.txt": "1"})
	c2 := commitAs(t, dir, "secret only", "T", "t@example.com", map[string]string{"d/secret.key": "s"})
	c3 := commitAs(t, dir, "both", "T", "t@example.com", map[string]string{"d/a.txt": "2", "d/secret.key": "t"})
	rawGit(t, dir, "mv", "d/secret.key", "d/moved.txt")
	rawGit(t, dir, "commit", "-q", "-m", "rename out of protection")
	c4 := rawGit(t, dir, "rev-parse", "HEAD")
	adopt(t, r)
	protected := func(p string) bool { return strings.HasSuffix(p, ".key") }

	res, err := r.Log(context.Background(), c4, LogOptions{Path: "d", Protected: protected}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	// c2 touched only a protected path and does not count; c4's rename also added an unprotected one.
	if got, want := logIDs(res), []string{c4, c3, c1}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("log %v, want %v (c2 %s dropped)", got, want, c2)
	}
	if res.OmittedPaths != 1 {
		t.Fatalf("omitted %d paths, want 1", res.OmittedPaths)
	}
	// Without a path no paths appear, and every commit is listed.
	res, err = r.Log(context.Background(), c4, LogOptions{Protected: protected}, testTimeout)
	if err != nil || len(res.Commits) != 4 || res.OmittedPaths != 0 {
		t.Fatalf("unlimited log: %d commits, %d omitted, %v", len(res.Commits), res.OmittedPaths, err)
	}
	// A path that is protected is not_found.
	if _, err := r.Log(context.Background(), c4, LogOptions{Path: "d/secret.key", Protected: protected}, testTimeout); CodeOf(err) != CodeNotFound {
		t.Fatalf("protected path: %v", err)
	}
}

func TestLogProtectedPathsFillTheCount(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	first := commitAs(t, dir, "first", "T", "t@example.com", map[string]string{"a.txt": "0"})
	var head string
	for i := 0; i < 120; i++ {
		head = commitAs(t, dir, "secret", "T", "t@example.com", map[string]string{"s.key": fmt.Sprint(i)})
	}
	adopt(t, r)
	res, err := r.Log(context.Background(), head, LogOptions{Path: ".", MaxCount: 2, Protected: func(p string) bool { return p == "s.key" }}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got := logIDs(res); fmt.Sprint(got) != fmt.Sprint([]string{first}) {
		t.Fatalf("log %v, want only %s", got, first)
	}
}

func TestLogSubdirectoryWorkspaceRoot(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	outside := commitAs(t, dir, "outside only", "T", "t@example.com", map[string]string{"other/x": "1"})
	inside := commitAs(t, dir, "inside", "T", "t@example.com", map[string]string{"ws/y": "1"})
	sub, err := NewRunner(Config{Binary: r.binary, WorkTree: filepath.Join(dir, "ws"), Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	// The configuration is captured from the repository's top, which is where git prints the origins
	// of its files from; the subdirectory runner reads under it.
	captured, err := r.Capture(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if err := sub.Adopt(captured); err != nil {
		t.Fatal(err)
	}
	// A commit that touched only paths outside the workspace root is still listed when the log is
	// not limited by path; limited by path it is not, and no path outside is reported.
	res, err := sub.Log(context.Background(), inside, LogOptions{}, testTimeout)
	if err != nil || fmt.Sprint(logIDs(res)) != fmt.Sprint([]string{inside, outside}) {
		t.Fatalf("unlimited log %v, %v", logIDs(res), err)
	}
	var seen []string
	res, err = sub.Log(context.Background(), inside, LogOptions{Path: ".", Protected: func(p string) bool { seen = append(seen, p); return false }}, testTimeout)
	if err != nil || fmt.Sprint(logIDs(res)) != fmt.Sprint([]string{inside}) {
		t.Fatalf("limited log %v, %v", logIDs(res), err)
	}
	if fmt.Sprint(seen) != "[y]" {
		t.Fatalf("protected patterns saw %v, want [y]", seen)
	}
}

func TestLogReplacementObjectsAreOff(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	c1 := commitAs(t, dir, "real", "T", "t@example.com", map[string]string{"f": "1"})
	c2 := commitAs(t, dir, "tip", "T", "t@example.com", map[string]string{"f": "2"})
	rawGit(t, dir, "checkout", "-q", "-b", "other", c1)
	fake := commitAs(t, dir, "fake", "T", "t@example.com", map[string]string{"g": "1"})
	rawGit(t, dir, "replace", c1, fake)
	rawGit(t, dir, "checkout", "-q", "main")
	adopt(t, r)
	res, err := r.Log(context.Background(), c2, LogOptions{}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Commits[1]; got.ID != c1 || got.Message != "real" {
		t.Fatalf("a replacement changed the log: %+v", got)
	}
}

func TestLogMergeThatChangedOnlyProtectedPathsIsDropped(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	base := commitAs(t, dir, "base", "T", "t@example.com", map[string]string{"d/a.txt": "1", "d/s.key": "0"})
	rawGit(t, dir, "checkout", "-q", "-b", "side")
	commitAs(t, dir, "side", "T", "t@example.com", map[string]string{"d/s.key": "side"})
	rawGit(t, dir, "checkout", "-q", "main")
	commitAs(t, dir, "main", "T", "t@example.com", map[string]string{"d/s.key": "main"})
	cmd := exec.Command("git", "-c", "user.name=T", "-c", "user.email=t@example.com", "merge", "side")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	_ = cmd.Run()
	if err := os.WriteFile(filepath.Join(dir, "d/s.key"), []byte("resolved"), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "add", "d/s.key")
	rawGit(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "-m", "merge")
	merge := rawGit(t, dir, "rev-parse", "HEAD")
	adopt(t, r)
	res, err := r.Log(context.Background(), merge, LogOptions{Path: "d", Protected: func(p string) bool { return strings.HasSuffix(p, ".key") }}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := logIDs(res), []string{base}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("log %v, want %v", got, want)
	}
	if res.OmittedPaths != 1 {
		t.Fatalf("omitted %d paths, want 1", res.OmittedPaths)
	}
}

func TestLogCleanMergeOfTwoProtectedChangesIsDropped(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	base := commitAs(t, dir, "base", "T", "t@example.com", map[string]string{"d/a.txt": "1", "d/s1.key": "0", "d/s2.key": "0"})
	rawGit(t, dir, "checkout", "-q", "-b", "side")
	commitAs(t, dir, "side", "T", "t@example.com", map[string]string{"d/s1.key": "side"})
	rawGit(t, dir, "checkout", "-q", "main")
	commitAs(t, dir, "main", "T", "t@example.com", map[string]string{"d/s2.key": "main"})
	rawGit(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "merge", "-q", "--no-edit", "side")
	merge := rawGit(t, dir, "rev-parse", "HEAD")
	adopt(t, r)
	res, err := r.Log(context.Background(), merge, LogOptions{Path: "d", Protected: func(p string) bool { return strings.HasSuffix(p, ".key") }}, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := logIDs(res), []string{base}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("log %v, want %v", got, want)
	}
	if res.OmittedPaths != 2 {
		t.Fatalf("omitted %d paths, want 2", res.OmittedPaths)
	}
}
