package git

import (
	"os"
	"path/filepath"
	"strings"
)

// CheckConfiguration refuses, as config_refused naming the key, the configuration of v14 section 8,
// "Configuration the engine refuses":
//   - a key the table of keys refuses, in any file, and one the table passes as its captured value
//     that is written without a value;
//   - an include conditioned on the branch name (onbranch);
//   - a configuration file in effect, or a file an include names, whose real location lies inside
//     the work tree outside .git/;
//   - a program this delta authorizes (the signing program, the SSH command, a credential helper,
//     a remote helper) whose real location lies there.
//
// A command line that git runs through a shell is refused when any word of it, or of a command
// line quoted inside it, names a file there, and when the engine cannot tell which files it names:
// a shell expansion, a substitution, an escape, a pattern or a change of directory.
func (r *Runner) CheckConfiguration(c *Captured) error {
	for _, e := range c.Entries {
		rule, ok := ruleFor(e.Key)
		if ok && rule.Treatment == Refused {
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
		if ok && rule.Value == capturedValue && !e.HasValue {
			// Explicit configuration cannot pass a key written without a value, so the captured
			// value could not be passed again.
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
		if isOnbranchInclude(e.Key) {
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
	}
	includedBy := map[string]string{}
	for _, e := range c.Entries {
		if isIncludePath(e.Key) && e.HasValue {
			if p := r.includeTarget(e); p != "" {
				includedBy[p] = e.Key
			}
		}
	}
	for _, p := range c.Files {
		if c.inWorkTree(p) {
			return &RefusedError{Code: CodeConfigRefused, Key: includedBy[p], File: p}
		}
	}
	for _, e := range c.Entries {
		rule, ok := ruleFor(e.Key)
		if !ok || rule.Program == "" {
			continue
		}
		v := e.Value
		if rule.Program == ProgramRemoteHelper && strings.HasPrefix(strings.ToLower(e.Key), "url.") {
			// The URL a rewrite writes is its subsection.
			v, _, _ = splitKey(e.Key)
		}
		if p, refused := r.programInWorkTree(c, rule.Program, v); refused {
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: p}
		}
	}
	return nil
}

// CheckPrePushHook refuses, as config_refused, a pre-push hook whose real location lies inside the
// work tree outside .git/. The hook is the one of the repository's hooks directory: the one its
// configuration names, or hooks/ of its common directory. It is for a push with push_hooks, the
// only case in which the hook runs.
func (r *Runner) CheckPrePushHook(c *Captured) error {
	hook, key := r.prePushHook(c)
	if _, err := os.Lstat(hook); err != nil {
		return nil
	}
	if c.inWorkTree(hook) {
		return &RefusedError{Code: CodeConfigRefused, Key: key, File: hook}
	}
	return nil
}

// prePushHook is the path of the repository's pre-push hook, whether or not there is one, and the
// key that moved the hooks directory ("" when it did not move).
func (r *Runner) prePushHook(c *Captured) (hook, key string) {
	dir := filepath.Join(c.commonDir, "hooks")
	for _, e := range c.Entries {
		if !strings.EqualFold(e.Key, "core.hookspath") || !e.HasValue {
			continue
		}
		p, ok := expandUserPath(e.Value, r.operatorHome)
		if !ok {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(c.topLevel, p)
		}
		dir, key = filepath.Clean(p), e.Key
	}
	return filepath.Join(dir, "pre-push"), key
}

// isOnbranchInclude reports a conditional include whose condition is the branch name.
func isOnbranchInclude(key string) bool {
	k := strings.ToLower(key)
	return strings.HasPrefix(k, "includeif.onbranch:") && strings.HasSuffix(k, ".path")
}

// programInWorkTree reports whether the value of a key of the given kind runs a program whose real
// location lies inside the work tree outside .git/, with that location; or a command line the
// engine cannot read, with "".
func (r *Runner) programInWorkTree(c *Captured, kind ProgramKind, v string) (string, bool) {
	switch kind {
	case ProgramExec:
		return r.candidateInWorkTree(c, v)
	case ProgramShell:
		return r.shellInWorkTree(c, v)
	case ProgramCredential:
		switch {
		case v == "":
			// The empty value resets the list.
			return "", false
		case strings.HasPrefix(v, "!"):
			return r.shellInWorkTree(c, v[1:])
		case strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~"):
			return r.shellInWorkTree(c, v)
		}
		// "git credential-<name> <arguments>", through a shell.
		if name := strings.Fields(v); len(name) > 0 {
			if p, refused := r.candidateInWorkTree(c, "git-credential-"+name[0]); refused {
				return p, true
			}
		}
		return r.shellInWorkTree(c, v)
	case ProgramRemoteHelper:
		if name := remoteHelperName(v); name != "" {
			return r.candidateInWorkTree(c, "git-remote-"+name)
		}
	}
	return "", false
}

// shellInWorkTree is programInWorkTree for a command line run by a shell.
func (r *Runner) shellInWorkTree(c *Captured, line string) (string, bool) {
	words, ok := shellWords(line, 0)
	if !ok {
		return "", true
	}
	// Any word can be run as a program: after env, exec or an interpreter, or after an operator.
	for _, w := range words {
		if p, refused := r.candidateInWorkTree(c, w); refused {
			return p, true
		}
	}
	return "", false
}

// candidateInWorkTree places a word that may name a program, or a file a program runs: a path
// (with "~" expanded, a relative one from the directory of every process, which is the runner's
// work tree), a file of that directory, or the program of that name found along the PATH the
// processes get. A path is placed whether or not the file exists yet.
func (r *Runner) candidateInWorkTree(c *Captured, word string) (string, bool) {
	if word == "" {
		return "", false
	}
	p, ok := expandUserPath(word, r.operatorHome)
	if !ok {
		return "", false
	}
	if strings.Contains(p, "/") {
		if !filepath.IsAbs(p) {
			p = filepath.Join(r.workTree, p)
		}
		p = filepath.Clean(p)
		return p, c.inWorkTree(p)
	}
	// A bare word that is a file of the directory can be run as a script (`sh helper`).
	if local := filepath.Join(r.workTree, p); fileExists(local) && c.inWorkTree(local) {
		return local, true
	}
	for _, d := range filepath.SplitList(r.path) {
		if d == "" {
			d = "."
		}
		if !filepath.IsAbs(d) {
			d = filepath.Join(r.workTree, d)
		}
		if found := filepath.Join(d, p); fileExists(found) {
			return found, c.inWorkTree(found)
		}
	}
	return "", false
}

// shellOperators separate words outside quotes.
const shellOperators = ";&|()<>\n"

// shellWords splits a command line as a POSIX shell does, closely enough to list every word that
// can name a program or a file. Each word is followed by what follows an "=" in it (an assignment,
// or an option's value) and by what follows a short option's letter, and a word that is itself a
// command line (a quoted argument of `sh -c`, of ssh's ProxyCommand, of eval) by its own words. It
// reports false for what it cannot follow: an expansion, a substitution, an escape, a pattern, a
// comment, or a change of directory.
func shellWords(line string, depth int) ([]string, bool) {
	if depth > 4 {
		return nil, false
	}
	var raw []string
	var b strings.Builder
	inWord, quote := false, rune(0)
	flush := func() {
		if inWord {
			raw = append(raw, b.String())
		}
		b.Reset()
		inWord = false
	}
	for _, ch := range line {
		switch {
		case quote == '\'':
			if ch == '\'' {
				quote = 0
				continue
			}
			b.WriteRune(ch)
		case quote == '"':
			switch ch {
			case '"':
				quote = 0
				continue
			case '$', '`', '\\':
				return nil, false
			}
			b.WriteRune(ch)
		case ch == '\'' || ch == '"':
			quote, inWord = ch, true
		case ch == ' ' || ch == '\t' || strings.ContainsRune(shellOperators, ch):
			flush()
		case strings.ContainsRune("$`\\*?[{}", ch):
			return nil, false
		case ch == '#' && !inWord:
			return nil, false
		default:
			b.WriteRune(ch)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	flush()
	var out []string
	for _, w := range raw {
		switch w {
		case "cd", "pushd", "popd":
			return nil, false
		}
		out = append(out, w)
		for rest := w; ; {
			_, after, found := strings.Cut(rest, "=")
			if !found {
				break
			}
			out = append(out, after)
			rest = after
		}
		if len(w) > 2 && w[0] == '-' && w[1] != '-' {
			out = append(out, w[2:])
		}
		if strings.ContainsAny(w, " \t"+shellOperators+"'\"$`\\") {
			inner, ok := shellWords(w, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, inner...)
		}
	}
	return out, true
}

// remoteHelperName is the remote helper a URL asks for: the transport of "<transport>::<address>",
// or the scheme of "<scheme>://..." that git does not speak itself. The ext and fd transports are
// turned off by the table (protocol.ext.allow, protocol.fd.allow).
func remoteHelperName(url string) string {
	name := ""
	if n, _, ok := strings.Cut(url, "::"); ok && n != "" && !strings.ContainsAny(n, "/:") {
		name = n
	} else if n, _, ok := strings.Cut(url, "://"); ok && !strings.ContainsAny(n, "/:@") {
		name = strings.ToLower(n)
	}
	switch name {
	case "", "http", "https", "ftp", "ftps", "ssh", "git", "file", "git+ssh", "ssh+git", "ext", "fd":
		return ""
	}
	return name
}

// inWorkTree reports whether the real location of path, after symbolic links are resolved, lies
// inside the repository's work tree and outside its git directories. A path that does not exist
// yet is placed by resolving its longest existing prefix.
func (c *Captured) inWorkTree(path string) bool {
	real := realPath(path)
	if c.topLevel == "" || !within(realPath(c.topLevel), real) {
		return false
	}
	return !within(realPath(c.gitDir), real) && !within(realPath(c.commonDir), real)
}

// within reports whether p is dir or lies below it.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// realPath resolves symbolic links in the longest existing prefix of path and appends the rest.
func realPath(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for p := path; ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, rest)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		if filepath.Dir(p) == p {
			return path
		}
	}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
