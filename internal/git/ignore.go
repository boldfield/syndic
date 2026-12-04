package git

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Where the bytes of an ignore source came from (v14 section 3, "Discovery").
const (
	// OriginView is a .gitignore as the caller's view holds it.
	OriginView = "view"
	// OriginIndex is a .gitignore read through git from the index.
	OriginIndex = "index"
	// OriginTip is a .gitignore read through git from the tip commit.
	OriginTip = "tip"
	// OriginExclude is the repository's exclude file.
	OriginExclude = "exclude"
	// OriginExcludesFile is the excludes file the captured configuration names.
	OriginExcludesFile = "excludesfile"
)

// IgnoreSource is one file of ignore rules.
type IgnoreSource struct {
	// Dir is the directory the rules apply to, relative to the repository's top, slash-separated;
	// empty is the top. The repository's exclude file and the configured excludes file apply to
	// the whole repository, so their Dir is empty.
	Dir string
	// Data is the file's bytes.
	Data []byte
	// Origin says where Data came from; it is one of the Origin constants.
	Origin string
	// Counted is true when the bytes were already reported to a counter, as the ones read through
	// git by ReadAboveIgnores were, before they were read.
	Counted bool
}

// ByteCounter receives the number of bytes of rules about to be read or parsed. A non-nil error
// stops the work and is returned from it unchanged.
type ByteCounter func(n int) error

// Ignores evaluates git's ignore rules over a list of sources. Paths are slash-separated and
// relative to the repository's top, the coordinates of IgnoreSource.Dir.
type Ignores struct {
	files []ignoreFile
}

type ignoreFile struct {
	dir      string
	patterns []ignorePattern
}

type ignorePattern struct {
	text    string
	negate  bool
	dirOnly bool
	// slash is true when the pattern holds a slash other than a trailing one: it then matches the
	// path relative to its file's directory, and otherwise the last component alone.
	slash bool
}

// NewIgnores parses the sources, given in precedence order, highest first: the .gitignore files
// the caller's view holds, deepest directory first, then those above the workspace root,
// deepest first, then the repository's exclude file, then the configured excludes file. Within a
// file the last pattern that matches decides, as in git. Every byte of a source not yet Counted
// is reported to count (which may be nil) before it is parsed, and ctx is checked between files
// and every few hundred lines.
func NewIgnores(ctx context.Context, sources []IgnoreSource, count ByteCounter) (*Ignores, error) {
	ig := &Ignores{}
	for _, s := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !s.Counted && count != nil {
			if err := count(len(s.Data)); err != nil {
				return nil, err
			}
		}
		f, err := parseIgnoreFile(ctx, s)
		if err != nil {
			return nil, err
		}
		ig.files = append(ig.files, f)
	}
	return ig, nil
}

func parseIgnoreFile(ctx context.Context, s IgnoreSource) (ignoreFile, error) {
	f := ignoreFile{dir: strings.Trim(s.Dir, "/")}
	data := strings.TrimPrefix(string(s.Data), "\xef\xbb\xbf")
	for n := 0; data != ""; n++ {
		if n%256 == 255 {
			if err := ctx.Err(); err != nil {
				return ignoreFile{}, err
			}
		}
		var line string
		line, data, _ = strings.Cut(data, "\n")
		line = strings.TrimSuffix(line, "\r")
		if p, ok := parseIgnoreLine(line); ok {
			f.patterns = append(f.patterns, p)
		}
	}
	return f, nil
}

// parseIgnoreLine reads one line of an ignore file by git's rules: a blank line and a line that
// begins with "#" are nothing; trailing spaces go unless a backslash escapes them; "!" negates;
// a trailing "/" restricts the pattern to directories.
func parseIgnoreLine(line string) (ignorePattern, bool) {
	if line == "" || line[0] == '#' {
		return ignorePattern{}, false
	}
	line = trimTrailingSpaces(line)
	var p ignorePattern
	if strings.HasPrefix(line, "!") {
		p.negate = true
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		p.dirOnly = true
		line = line[:len(line)-1]
	}
	if line == "" {
		return ignorePattern{}, false
	}
	if strings.Contains(line, "/") {
		p.slash = true
		line = strings.TrimPrefix(line, "/")
	}
	p.text = line
	return p, true
}

// trimTrailingSpaces removes the spaces at the end of a pattern, except those a backslash
// escapes.
func trimTrailingSpaces(s string) string {
	last := -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ':
			if last < 0 {
				last = i
			}
		case '\\':
			i++
			if i >= len(s) {
				return s
			}
			last = -1
		default:
			last = -1
		}
	}
	if last >= 0 {
		return s[:last]
	}
	return s
}

// Ignored reports whether git would ignore the path, which is relative to the repository's top
// and, when isDir, names a directory. A path under an ignored directory is ignored whatever
// later rules say, as in git. It stops with ctx's error when ctx is done.
func (ig *Ignores) Ignored(ctx context.Context, path string, isDir bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	path = strings.Trim(path, "/")
	for i := 0; i < len(path); i++ {
		if path[i] != '/' {
			continue
		}
		if ignored, decided := ig.decide(path[:i], true); decided && ignored {
			return true, nil
		}
	}
	ignored, _ := ig.decide(path, isDir)
	return ignored, nil
}

// decide finds the rule that decides for the path alone, the first source that has a matching
// pattern, and in it the last.
func (ig *Ignores) decide(path string, isDir bool) (ignored, decided bool) {
	for _, f := range ig.files {
		rel := path
		if f.dir != "" {
			var ok bool
			if rel, ok = strings.CutPrefix(path, f.dir+"/"); !ok {
				continue
			}
		}
		base := rel[strings.LastIndexByte(rel, '/')+1:]
		for i := len(f.patterns) - 1; i >= 0; i-- {
			p := f.patterns[i]
			if p.dirOnly && !isDir {
				continue
			}
			var m bool
			if p.slash {
				m = matchPathname(p.text, rel)
			} else {
				m = wildmatch(p.text, base, false)
			}
			if m {
				return !p.negate, true
			}
		}
	}
	return false, false
}

// AboveIgnores are the .gitignore files of the directories above the workspace root.
type AboveIgnores struct {
	// Sources are those that exist, deepest directory first, ready for NewIgnores. Each has its
	// Origin, OriginIndex or OriginTip, and is Counted.
	Sources []IgnoreSource
	// ReadThroughGit is true: they were read through git, from the index or the tip, and not from
	// the work tree, which the result says (v14 section 3, "Discovery").
	ReadThroughGit bool
}

// ReadAboveIgnores reads, through git, the .gitignore files of the directories from the
// repository's top down to the parent of the workspace root: repo.Prefix names the workspace
// root. For each directory the index entry is read if the index has one, and otherwise the tip's
// (tip is a resolved commit id, or empty for none). Only a regular file is a rule file; a link or
// a submodule is not read. The size of each file is checked with count (which may be nil) before
// its bytes are read, and ctx is checked between files.
func (r *Runner) ReadAboveIgnores(ctx context.Context, repo *Repository, tip string, count ByteCounter, timeout time.Duration) (AboveIgnores, error) {
	res := AboveIgnores{ReadThroughGit: true}
	var dirs []string // top first
	if repo.Prefix != "" {
		dirs = append(dirs, "")
		comps := strings.Split(repo.Prefix, "/")
		for i := 1; i < len(comps); i++ {
			dirs = append(dirs, strings.Join(comps[:i], "/"))
		}
	}
	if len(dirs) == 0 {
		return res, nil
	}
	// The names, relative to the top, and the same files as the index reads them: relative to
	// the workspace root, where git runs.
	operands := make([]string, len(dirs))
	fromRoot := make([]string, len(dirs))
	for i, d := range dirs {
		operands[i] = ignoreFileName(d)
		fromRoot[i] = strings.Repeat("../", len(dirs)-i) + ".gitignore"
	}
	index, err := r.indexBlobs(ctx, fromRoot, timeout)
	if err != nil {
		return AboveIgnores{}, err
	}
	var tipBlobs map[string]string
	if tip != "" {
		if !objectIDPattern.MatchString(tip) {
			return AboveIgnores{}, fmt.Errorf("%w: %q is not a resolved commit id", ErrArgument, tip)
		}
		if tipBlobs, err = r.tipBlobs(ctx, tip, operands, timeout); err != nil {
			return AboveIgnores{}, err
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return AboveIgnores{}, err
		}
		name := operands[i]
		origin, id := OriginIndex, index[name]
		if id == "" {
			origin, id = OriginTip, tipBlobs[name]
		}
		if id == "" {
			continue
		}
		data, err := r.readBlob(ctx, id, count, timeout)
		if err != nil {
			return AboveIgnores{}, err
		}
		res.Sources = append(res.Sources, IgnoreSource{Dir: dirs[i], Data: data, Origin: origin, Counted: true})
	}
	return res, nil
}

func ignoreFileName(dir string) string {
	if dir == "" {
		return ".gitignore"
	}
	return dir + "/.gitignore"
}

// regularMode reports whether a tree or index mode is that of a regular file.
func regularMode(mode string) bool { return mode == "100644" || mode == "100755" }

// indexBlobs maps each of the paths the index holds, at stage 0 as a regular file, to its object
// id. The paths are given relative to the workspace root and the keys are relative to the top.
func (r *Runner) indexBlobs(ctx context.Context, paths []string, timeout time.Duration) (map[string]string, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{Name: "ls-files", Flags: []string{"--stage", "--full-name", "-z"}, Operands: paths}, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: reading the index failed: %s", strings.TrimSpace(stderr))
	}
	out := map[string]string{}
	for _, rec := range strings.Split(stdout, "\x00") {
		if rec == "" {
			continue
		}
		meta, path, found := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			return nil, fmt.Errorf("git: unexpected ls-files output %q", rec)
		}
		if fields[2] == "0" && regularMode(fields[0]) {
			out[path] = fields[1]
		}
	}
	return out, nil
}

// tipBlobs maps each of the paths, relative to the top, that the commit's tree holds as a regular
// file to its object id.
func (r *Runner) tipBlobs(ctx context.Context, tip string, paths []string, timeout time.Duration) (map[string]string, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{Name: "ls-tree", Flags: []string{"--full-tree", "-z"}, Revisions: []string{tip}, Operands: paths}, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: reading the tip failed: %s", strings.TrimSpace(stderr))
	}
	out := map[string]string{}
	for _, rec := range strings.Split(stdout, "\x00") {
		if rec == "" {
			continue
		}
		meta, path, found := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			return nil, fmt.Errorf("git: unexpected ls-tree output %q", rec)
		}
		if fields[1] == "blob" && regularMode(fields[0]) {
			out[path] = fields[2]
		}
	}
	return out, nil
}

// readBlob reads a blob's bytes after reporting its size to count.
func (r *Runner) readBlob(ctx context.Context, id string, count ByteCounter, timeout time.Duration) ([]byte, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{Name: "cat-file", Flags: []string{"-s"}, Revisions: []string{id}}, timeout)
	if err != nil {
		return nil, err
	}
	var size int
	if _, serr := fmt.Sscanf(strings.TrimSpace(stdout), "%d", &size); !ok || serr != nil {
		return nil, fmt.Errorf("git: reading the size of %s failed: %s", id, strings.TrimSpace(stderr))
	}
	if count != nil {
		if err := count(size); err != nil {
			return nil, err
		}
	}
	stdout, ok, stderr, err = r.out(ctx, Command{Name: "cat-file", Flags: []string{"-p"}, Revisions: []string{id}}, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: reading %s failed: %s", id, strings.TrimSpace(stderr))
	}
	return []byte(stdout), nil
}

// matchPathname matches a pattern that has a slash against a path as git's match_pathname does:
// the literal prefix, up to the first wildcard or escape, is compared byte for byte first, and
// wildmatch sees only the rest. So a "**" right after the prefix begins the rest and is special.
func matchPathname(pattern, rel string) bool {
	prefix := strings.IndexAny(pattern, "*?[\\")
	if prefix < 0 {
		prefix = len(pattern)
	}
	if prefix > len(rel) || pattern[:prefix] != rel[:prefix] {
		return false
	}
	pattern, rel = pattern[prefix:], rel[prefix:]
	if pattern == "" && rel == "" {
		return true
	}
	return wildmatch(pattern, rel, true)
}
