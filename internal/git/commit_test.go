package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// commitFixture makes a repository on main with the given committed files, an identity in its
// configuration and the extra configuration lines (key, value pairs), adopts the capture, and
// returns the runner, the repository and the tip.
func commitFixture(t *testing.T, files map[string]string, config ...string) (*Runner, *Repository, string) {
	t.Helper()
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	rawGit(t, dir, "config", "user.name", "Operator One")
	rawGit(t, dir, "config", "user.email", "operator@example.com")
	for i := 0; i+1 < len(config); i += 2 {
		rawGit(t, dir, "config", config[i], config[i+1])
	}
	tip := commitAs(t, dir, "one", "T", "t@example.com", files)
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return r, repo, tip
}

func buildCommit(t *testing.T, r *Runner, repo *Repository, in CommitInput) (*BuiltCommit, error) {
	t.Helper()
	return r.BuildCommit(context.Background(), repo, in, testTimeout)
}

func mustBuild(t *testing.T, r *Runner, repo *Repository, in CommitInput) *BuiltCommit {
	t.Helper()
	res, err := buildCommit(t, r, repo, in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func reg(path, content string) CommitPath {
	return CommitPath{Path: path, Bytes: []byte(content), Mode: ModeRegular}
}

func excludedMap(res *BuiltCommit) map[string]ExclusionReason {
	m := map[string]ExclusionReason{}
	for _, e := range res.Excluded {
		m[e.Path] = e.Reason
	}
	return m
}

func wantExcluded(t *testing.T, res *BuiltCommit, want map[string]ExclusionReason) {
	t.Helper()
	got := excludedMap(res)
	if len(got) != len(want) {
		t.Fatalf("excluded %v, want %v", got, want)
	}
	for p, reason := range want {
		if got[p] != reason {
			t.Fatalf("excluded %v, want %v", got, want)
		}
	}
}

func TestBuildCommitHoldsExactlyTheSuppliedBytesAndTouchesNothingElse(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "old\n", "keep.txt": "keep\n", "dir/b.txt": "b\n"})
	dir := repo.TopLevel
	// The operator has staged something of their own and modified another file.
	writeWork(t, dir, "keep.txt", "staged by the operator\n")
	rawGit(t, dir, "add", "--", "keep.txt")
	writeWork(t, dir, "dir/b.txt", "edited\n")
	indexBefore := rawGit(t, dir, "ls-files", "--stage")
	refsBefore := rawGit(t, dir, "for-each-ref")
	statusBefore := rawGit(t, dir, "status", "--porcelain")

	res := mustBuild(t, r, repo, CommitInput{
		Parent: tip, Message: []byte("subject\n"),
		Paths: []CommitPath{reg("a.txt", "new\n"), reg("fresh/c.txt", "created\n"), {Path: "run.sh", Bytes: []byte("#!/bin/sh\n"), Mode: ModeExecutable}},
	})
	if got := strings.Join(res.Paths, ","); got != "a.txt,fresh/c.txt,run.sh" {
		t.Fatalf("paths %s", got)
	}
	if len(res.Excluded) != 0 || res.Signed || res.Parent != tip {
		t.Fatalf("result %+v", res)
	}
	if got := rawGit(t, dir, "diff-tree", "-r", "--no-renames", "--name-only", tip, res.ID); got != "a.txt\nfresh/c.txt\nrun.sh" {
		t.Fatalf("the commit changes %q", got)
	}
	for path, want := range map[string]string{"a.txt": "new\n", "fresh/c.txt": "created\n", "keep.txt": "keep\n", "dir/b.txt": "b\n"} {
		if got := rawGit(t, dir, "cat-file", "-p", res.ID+":"+path); got+"\n" != want {
			t.Fatalf("%s holds %q, want %q", path, got, want)
		}
	}
	if got := rawGit(t, dir, "ls-tree", res.ID, "--", "run.sh", "a.txt"); !strings.Contains(got, "100755 blob") || !strings.Contains(got, "100644 blob") {
		t.Fatalf("modes: %s", got)
	}
	if got := rawGit(t, dir, "rev-list", "--parents", "-n", "1", res.ID); got != res.ID+" "+tip {
		t.Fatalf("parents %q", got)
	}
	if got := rawGit(t, dir, "log", "-n", "1", "--format=%an <%ae> | %cn <%ce>", res.ID); got != "Operator One <operator@example.com> | Operator One <operator@example.com>" {
		t.Fatalf("identity %q", got)
	}
	// No ref, no index entry and no work-tree file changed.
	if rawGit(t, dir, "ls-files", "--stage") != indexBefore || rawGit(t, dir, "for-each-ref") != refsBefore ||
		rawGit(t, dir, "status", "--porcelain") != statusBefore || rawGit(t, dir, "rev-parse", "HEAD") != tip {
		t.Fatal("the build changed the index, a ref or the work tree")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "dir/b.txt")); string(b) != "edited\n" {
		t.Fatal("the work tree was written")
	}
	if _, err := os.Stat(filepath.Join(dir, "fresh")); err == nil {
		t.Fatal("the work tree was written")
	}
}

func TestBuildCommitMessageBytesAreUnchanged(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "old\n"})
	for _, msg := range []string{
		"subject  \n\n\nbody with trailing spaces   \n# a comment line\n\n\n",
		"no final line feed",
		"# starts with a hash\n",
		"",
	} {
		res := mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte(msg), Paths: []CommitPath{reg("a.txt", "new\n")}})
		// Compare the raw bytes: rawGit trims.
		raw := gitBytes(t, repo.TopLevel, "cat-file", "commit", res.ID)
		_, body, _ := strings.Cut(string(raw), "\n\n")
		if body != msg {
			t.Fatalf("message %q came out as %q", msg, body)
		}
	}
}

func TestBuildCommitWithoutIdentityIsRefusedWithTheReason(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	tip := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"a.txt": "old\n"})
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	_, err = buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("a.txt", "new\n")}})
	if CodeOf(err) != CodeNoIdentity || !strings.Contains(err.Error(), "user.name") || !strings.Contains(err.Error(), "user.email") {
		t.Fatalf("error %v, want no_identity naming the keys", err)
	}
	// Only a name is not an identity.
	rawGit(t, dir, "config", "user.name", "Only Name")
	adopt(t, r)
	_, err = buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("a.txt", "new\n")}})
	if CodeOf(err) != CodeNoIdentity || !strings.Contains(err.Error(), "user.email") {
		t.Fatalf("error %v, want no_identity", err)
	}
}

func TestBuildCommitIdentityOverridesAndAuthorAndCommitterSeparate(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "old\n"}, "author.name", "Au Thor", "author.email", "author@example.com")
	res := mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("a.txt", "new\n")}})
	if got := rawGit(t, repo.TopLevel, "log", "-n", "1", "--format=%an <%ae> | %cn <%ce>", res.ID); got != "Au Thor <author@example.com> | Operator One <operator@example.com>" {
		t.Fatalf("identity %q", got)
	}
}

func TestBuildCommitNeedsAnAdoptedConfiguration(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	tip := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"a.txt": "old\n"})
	_, err := r.BuildCommit(context.Background(), nil, CommitInput{Parent: tip, Paths: []CommitPath{reg("a.txt", "x")}}, testTimeout)
	if err != ErrNotCaptured {
		t.Fatalf("error %v, want ErrNotCaptured", err)
	}
}

func TestBuildCommitNothingToCommit(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "same\n"})
	res, err := buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("a.txt", "same\n")}})
	if CodeOf(err) != CodeNothingToCommit {
		t.Fatalf("error %v, want nothing_to_commit", err)
	}
	wantExcluded(t, res, map[string]ExclusionReason{"a.txt": ReasonUnchanged})
	if res.ID != "" {
		t.Fatal("a commit was made")
	}
}

func TestBuildCommitUnchangedIsLeftOutOfAMixedSet(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "same\n", "b.txt": "old\n"})
	res := mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("a.txt", "same\n"), reg("b.txt", "new\n")}})
	wantExcluded(t, res, map[string]ExclusionReason{"a.txt": ReasonUnchanged})
	if strings.Join(res.Paths, ",") != "b.txt" {
		t.Fatalf("paths %v", res.Paths)
	}
}

func TestBuildCommitNotRegular(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	rawGit(t, dir, "config", "user.name", "O")
	rawGit(t, dir, "config", "user.email", "o@example.com")
	writeWork(t, dir, "target.txt", "t\n")
	writeWork(t, dir, "file", "f\n")
	writeWork(t, dir, "tree/inner.txt", "i\n")
	if err := os.Symlink("target.txt", filepath.Join(dir, "link")); err != nil {
		t.Skip("no symbolic links")
	}
	rawGit(t, dir, "add", "--", "target.txt", "file", "tree/inner.txt", "link")
	rawGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("a", 40)+",sub")
	rawGit(t, dir, "commit", "-q", "-m", "one")
	tip := rawGit(t, dir, "rev-parse", "HEAD")
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	res, err := buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{
		reg("link", "now a file\n"),             // the parent holds a symbolic link
		reg("sub", "now a file\n"),              // the parent holds a submodule entry
		reg("tree", "now a file\n"),             // the parent holds a directory
		reg("file/below.txt", "under a file\n"), // a leading component is a file in the parent
		reg("link/below.txt", "under a link\n"), // a leading component is a link in the parent
		{Path: "newlink", Bytes: []byte("x"), Mode: "120000"},
		reg("ok.txt", "fine\n"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	wantExcluded(t, res, map[string]ExclusionReason{
		"link": ReasonNotRegular, "sub": ReasonNotRegular, "tree": ReasonNotRegular,
		"file/below.txt": ReasonNotRegular, "link/below.txt": ReasonNotRegular, "newlink": ReasonNotRegular,
	})
	if strings.Join(res.Paths, ",") != "ok.txt" {
		t.Fatalf("paths %v", res.Paths)
	}
}

func TestBuildCommitNestedRepositoryAndSubmodule(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	rawGit(t, dir, "config", "user.name", "O")
	rawGit(t, dir, "config", "user.email", "o@example.com")
	writeWork(t, dir, "a.txt", "a\n")
	rawGit(t, dir, "add", "--", "a.txt")
	rawGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("b", 40)+",sub")
	rawGit(t, dir, "commit", "-q", "-m", "one")
	tip := rawGit(t, dir, "rev-parse", "HEAD")
	adopt(t, r)
	repo, err := r.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	asked := []string{}
	res, err := buildCommit(t, r, repo, CommitInput{
		Parent: tip, Message: []byte("m\n"),
		Paths: []CommitPath{reg("sub/x.txt", "x\n"), reg("vendored/lib/y.txt", "y\n"), reg("a.txt", "new\n")},
		NestedRepository: func(_ context.Context, d string) (bool, error) {
			asked = append(asked, d)
			return d == "vendored/lib", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantExcluded(t, res, map[string]ExclusionReason{"sub/x.txt": ReasonNestedRepository, "vendored/lib/y.txt": ReasonNestedRepository})
	if strings.Join(res.Paths, ",") != "a.txt" {
		t.Fatalf("paths %v", res.Paths)
	}
}

func TestBuildCommitIgnoredAppliesToPathsTheParentDoesNotHold(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"tracked.log": "t\n", "a.txt": "a\n"})
	ig, err := NewIgnores(context.Background(), []IgnoreSource{{Data: []byte("*.log\nbuild/\n"), Origin: OriginView}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := mustBuild(t, r, repo, CommitInput{
		Parent: tip, Message: []byte("m\n"), Ignores: ig,
		Paths: []CommitPath{reg("new.log", "n\n"), reg("build/out.txt", "o\n"), reg("tracked.log", "changed\n"), reg("a.txt", "new\n")},
	})
	wantExcluded(t, res, map[string]ExclusionReason{"new.log": ReasonIgnored, "build/out.txt": ReasonIgnored})
	if strings.Join(res.Paths, ",") != "a.txt,tracked.log" {
		t.Fatalf("paths %v (git does not ignore a path it tracks)", res.Paths)
	}
}

func TestBuildCommitConvertedWithNoProgramRun(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "mark")
	script := filepath.Join(t.TempDir(), "filter.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, repo, tip := commitFixture(t, map[string]string{
		".gitattributes": "*.filtered filter=probe\n*.ident ident\n*.enc working-tree-encoding=UTF-16\n*.eol text\n*.bin -text\n*.cr eol=crlf\n",
		"a.txt":          "a\n",
	}, "filter.probe.clean", script, "filter.probe.smudge", script)
	res, err := buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{
		reg("x.filtered", "plain\n"), reg("x.ident", "plain\n"), reg("x.enc", "plain\n"),
		reg("x.eol", "a\r\nb\r\n"), reg("x.cr", "a\r\n"),
		reg("x.eol.ok", "a\r\nb\r\n"), // no attribute: the line endings are committed as they are
		reg("x.bin", "a\r\nb\r\n"),    // -text: no conversion
		reg("x.eol.lf", "a\nb\n"),     // text, but no carriage return and line feed
		reg("a.txt", "new\n"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	wantExcluded(t, res, map[string]ExclusionReason{
		"x.filtered": ReasonConverted, "x.ident": ReasonConverted, "x.enc": ReasonConverted,
		"x.eol": ReasonConverted, "x.cr": ReasonConverted,
	})
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a filter program ran")
	}
	if got := strings.Join(res.Paths, ","); got != "a.txt,x.bin,x.eol.lf,x.eol.ok" {
		t.Fatalf("paths %s", got)
	}
	// The CRLF bytes of an unconverted path are in the blob as supplied.
	if got := gitBytes(t, repo.TopLevel, "cat-file", "-p", res.ID+":x.bin"); string(got) != "a\r\nb\r\n" {
		t.Fatalf("x.bin holds %q", got)
	}
}

func TestBuildCommitConvertedWhereTheChangeSetAddsTheAttribute(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "a\n"})
	res := mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{
		reg(".gitattributes", "*.txt filter=lfs\nsub/*.dat ident\n"),
		reg("a.txt", "new\n"), reg("sub/x.dat", "d\n"), reg("other.md", "o\n"),
	}})
	wantExcluded(t, res, map[string]ExclusionReason{"a.txt": ReasonConverted, "sub/x.dat": ReasonConverted})
	if got := strings.Join(res.Paths, ","); got != ".gitattributes,other.md" {
		t.Fatalf("paths %s", got)
	}
}

func TestBuildCommitAutocrlfFromTheCapturedConfiguration(t *testing.T) {
	for _, tc := range []struct {
		value string
		data  string
		want  ExclusionReason
	}{
		{"true", "a\r\nb\r\n", ReasonConverted},
		{"input", "a\r\nb\r\n", ReasonConverted},
		{"true", "a\nb\n", ""},
		{"false", "a\r\nb\r\n", ""},
		{"true", "bin\x00\r\n", ""},            // automatic detection leaves binary content alone
		{"true", "\x01\x02\x03\x04\r\n", ""},   // control characters outnumbering printable ones: binary without a NUL
		{"true", "a\r\n\x1a", ReasonConverted}, // a final Ctrl-Z is not counted as a control character
		{"true", "\x01\x02\r\n\x1a", ""},       // nor does it make other control characters printable
	} {
		r, repo, tip := commitFixture(t, map[string]string{"a.txt": "a\n"}, "core.autocrlf", tc.value)
		res, err := buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("a.txt", "x\n"), reg("n.txt", tc.data)}})
		if err != nil {
			t.Fatal(err)
		}
		if got := excludedMap(res)["n.txt"]; got != tc.want {
			t.Fatalf("autocrlf=%s %q: %q, want %q", tc.value, tc.data, got, tc.want)
		}
	}
}

// Automatic line-ending conversion leaves a path alone when the indexed blob, which is the
// parent's, already holds CRLF text (git's convert.c, has_crlf_in_index); where the parent holds
// LF, or binary content with CRLF, the path is still converted.
func TestBuildCommitAutomaticConversionKeepsCRLFTheParentHolds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		attr   bool // *.txt text=auto, else core.autocrlf=true
		parent string
		want   ExclusionReason
	}{
		{"text=auto, parent CRLF", true, "x\r\n", ""},
		{"text=auto, parent LF", true, "x\n", ReasonConverted},
		{"autocrlf, parent CRLF", false, "x\r\n", ""},
		{"autocrlf, parent LF", false, "x\n", ReasonConverted},
		{"autocrlf, parent binary with CRLF", false, "x\x00\r\n", ReasonConverted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, repo, tip := commitFixture(t, map[string]string{"w.txt": tc.parent})
			if tc.attr {
				tip = commitAs(t, repo.TopLevel, "two", "T", "t@example.com", map[string]string{".gitattributes": "*.txt text=auto\n"})
			} else {
				rawGit(t, repo.TopLevel, "config", "core.autocrlf", "true")
				adopt(t, r)
			}
			if got := gitBytes(t, repo.TopLevel, "cat-file", "-p", tip+":w.txt"); string(got) != tc.parent {
				t.Fatalf("parent w.txt holds %q, want %q", got, tc.parent)
			}
			res, err := buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("w.txt", "y\r\n"), reg("a.txt", "a\n")}})
			if err != nil {
				t.Fatal(err)
			}
			if got := excludedMap(res)["w.txt"]; got != tc.want {
				t.Fatalf("w.txt: %q, want %q", got, tc.want)
			}
			if tc.want == "" {
				if got := gitBytes(t, repo.TopLevel, "cat-file", "-p", res.ID+":w.txt"); string(got) != "y\r\n" {
					t.Fatalf("w.txt holds %q", got)
				}
			}
		})
	}
}

func TestBuildCommitAttributeFileOutsideTheTreeIsUsed(t *testing.T) {
	attrs := filepath.Join(t.TempDir(), "attributes")
	if err := os.WriteFile(attrs, []byte("*.secret filter=vault\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "a\n"}, "core.attributesFile", attrs)
	res := mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("x.secret", "s\n"), reg("a.txt", "n\n")}})
	wantExcluded(t, res, map[string]ExclusionReason{"x.secret": ReasonConverted})
}

func TestBuildCommitBelowTheTopOfTheWorkTree(t *testing.T) {
	r, dir := realRunner(t)
	rawGit(t, dir, "checkout", "-q", "-b", "main")
	rawGit(t, dir, "config", "user.name", "O")
	rawGit(t, dir, "config", "user.email", "o@example.com")
	tip := commitAs(t, dir, "one", "T", "t@example.com", map[string]string{"work/sub/a.txt": "a\n", "top.txt": "t\n"})
	// A runner whose directory is a workspace root below the top.
	r2, err := NewRunner(Config{Binary: r.binary, WorkTree: filepath.Join(dir, "work", "sub"), Path: os.Getenv("PATH")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r2.Close() })
	adopt(t, r2)
	repo, err := r2.Locate(context.Background(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Prefix != "work/sub" {
		t.Fatalf("prefix %q", repo.Prefix)
	}
	res := mustBuild(t, r2, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{
		reg(".gitattributes", "*.txt ident\n"), reg("work/sub/a.txt", "new\n"), reg("work/sub/b.md", "b\n"), reg("top.txt", "other\n"),
	}})
	// The attribute file at the top governs the paths below it, whichever directory git runs in.
	wantExcluded(t, res, map[string]ExclusionReason{"work/sub/a.txt": ReasonConverted, "top.txt": ReasonConverted})
	if got := strings.Join(res.Paths, ","); got != ".gitattributes,work/sub/b.md" {
		t.Fatalf("paths %s", got)
	}
}

func TestBuildCommitSignedByTheConfiguredProgram(t *testing.T) {
	programs := t.TempDir()
	marker := filepath.Join(programs, "signed")
	prog := filepath.Join(programs, "sign.sh")
	script := "#!/bin/sh\ncat > /dev/null\ntouch '" + marker + "'\necho '[GNUPG:] SIG_CREATED D 1 8 00 1767225600 AAAA' >&2\nprintf -- '-----BEGIN PGP SIGNATURE-----\\n\\nAAAA\\n-----END PGP SIGNATURE-----\\n'\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "a\n"}, "commit.gpgsign", "true", "gpg.program", prog, "user.signingkey", "KEY")
	res := mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte("signed message\n"), Paths: []CommitPath{reg("a.txt", "n\n")}})
	if !res.Signed {
		t.Fatal("not signed")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the signing program did not run")
	}
	raw := gitBytes(t, repo.TopLevel, "cat-file", "commit", res.ID)
	if !strings.Contains(string(raw), "gpgsig -----BEGIN PGP SIGNATURE-----") || !strings.HasSuffix(string(raw), "\n\nsigned message\n") {
		t.Fatalf("commit object %q", raw)
	}
}

func TestBuildCommitUnsignedRunsNoSigningProgram(t *testing.T) {
	programs := t.TempDir()
	marker := filepath.Join(programs, "signed")
	prog := filepath.Join(programs, "sign.sh")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "a\n"}, "gpg.program", prog)
	res := mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("a.txt", "n\n")}})
	if res.Signed {
		t.Fatal("signed with signing not configured")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the signing program ran")
	}
}

func TestBuildCommitRunsNoHookAndLeavesNoIndexFile(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "a\n"})
	marker := filepath.Join(t.TempDir(), "hook-ran")
	for _, h := range []string{"pre-commit", "commit-msg", "post-commit", "reference-transaction", "post-index-change"} {
		p := filepath.Join(repo.GitDir, "hooks", h)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(r.root)
	mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg("a.txt", "n\n")}})
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a hook ran")
	}
	after, _ := os.ReadDir(r.root)
	if len(after) != len(entries) {
		t.Fatalf("the runner's directory holds %d entries after the build, %d before", len(after), len(entries))
	}
}

func TestBuildCommitRefusesABadPath(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{"a.txt": "a\n"})
	for _, p := range []string{"", "/abs", "a/../b", ".git/config", "x/.GIT/y", "dir/", "a//b"} {
		_, err := buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{reg(p, "x")}})
		if CodeOf(err) != CodeBadPath {
			t.Fatalf("path %q: %v, want bad_path", p, err)
		}
	}
}

// gitBytes runs the developer's git as rawGit does and returns the output as it is.
func gitBytes(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_LITERAL_PATHSPECS=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func objectExists(t *testing.T, dir, content string) bool {
	t.Helper()
	cmd := exec.Command("git", "hash-object", "--stdin")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(content)
	id, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	probe := exec.Command("git", "cat-file", "-e", strings.TrimSpace(string(id)))
	probe.Dir = dir
	return probe.Run() == nil
}

func TestBuildCommitLeavesNoObjectForAPathLeftOut(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{
		".gitattributes": "*.bad text\n",
		"a.txt":          "same\n",
	})
	res := mustBuild(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{
		reg("x.bad", "converted-bytes\r\n"), reg("b.txt", "kept-bytes\n"),
	}})
	if got := excludedMap(res)["x.bad"]; got != ReasonConverted {
		t.Fatalf("x.bad: %v", got)
	}
	if objectExists(t, repo.TopLevel, "converted-bytes\r\n") {
		t.Fatal("the bytes of a converted path were written to the repository")
	}
	if !objectExists(t, repo.TopLevel, "kept-bytes\n") {
		t.Fatal("the bytes of a remaining path were not written")
	}
}

func TestBuildCommitNothingToCommitLeavesNoObject(t *testing.T) {
	r, repo, tip := commitFixture(t, map[string]string{".gitattributes": "*.bad text\n", "a.txt": "same\n"})
	_, err := buildCommit(t, r, repo, CommitInput{Parent: tip, Message: []byte("m\n"), Paths: []CommitPath{
		reg("a.txt", "same\n"), reg("x.bad", "only-converted\r\n"),
	}})
	if CodeOf(err) != CodeNothingToCommit {
		t.Fatalf("error %v", err)
	}
	if objectExists(t, repo.TopLevel, "only-converted\r\n") {
		t.Fatal("an object was left behind")
	}
}
