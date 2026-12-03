package git

import (
	"os"
	"path/filepath"
	"strings"
)

// CheckConfiguration refuses, as config_refused naming the key, the configuration of v14
// section 8, "Configuration the engine refuses": a key the table refuses; an include conditioned on
// the branch name; a configuration file in effect, or one an include names, whose real location
// lies inside the work tree outside .git/; and an authorized program (the signing program, the SSH
// command, a credential helper, a remote helper) whose real location lies there too.
func (r *Runner) CheckConfiguration(c *Captured) error {
	for _, e := range c.Entries {
		if rule, ok := ruleFor(e.Key); ok && rule.Treatment == Refused {
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
		if isOnbranchInclude(e.Key) {
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
	}
	keyOf := map[string]string{}
	for _, e := range c.Entries {
		if isIncludePath(e.Key) && e.HasValue {
			if p := r.includeTarget(e); p != "" {
				keyOf[p] = e.Key
			}
		}
	}
	for _, p := range c.Files {
		if r.inWorkTree(c, p) {
			return &RefusedError{Code: CodeConfigRefused, Key: keyOf[p], File: p}
		}
	}
	for _, e := range c.Entries {
		if !e.HasValue {
			continue
		}
		for _, prog := range r.authorizedPrograms(e) {
			if p, found := r.locate(prog); found && r.inWorkTree(c, p) {
				return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: p}
			}
		}
	}
	return nil
}

// CheckPrePushHook refuses, as config_refused, a pre-push hook whose real location lies inside the
// work tree outside .git/. It is for a push with push_hooks, the only case where the hook runs.
// The hooks directory is the one the repository's own configuration names, or .git/hooks.
func (r *Runner) CheckPrePushHook(c *Captured) error {
	dir := filepath.Join(c.commonDir, "hooks")
	key := ""
	for _, e := range c.Entries {
		if strings.EqualFold(e.Key, "core.hookspath") && e.HasValue {
			p, ok := expandUserPath(e.Value, r.operatorHome)
			if !ok {
				continue
			}
			if !filepath.IsAbs(p) {
				p = filepath.Join(r.workTree, p)
			}
			dir, key = filepath.Clean(p), e.Key
		}
	}
	hook := filepath.Join(dir, "pre-push")
	if _, err := os.Stat(hook); err != nil {
		return nil
	}
	if r.inWorkTree(c, hook) {
		return &RefusedError{Code: CodeConfigRefused, Key: key, File: hook}
	}
	return nil
}

// isOnbranchInclude reports a conditional include whose condition is the branch name.
func isOnbranchInclude(key string) bool {
	k := strings.ToLower(key)
	return strings.HasPrefix(k, "includeif.onbranch:") && strings.HasSuffix(k, ".path")
}

// authorizedPrograms are the program names or paths a configuration entry hands to git to run:
// for the authorized keys of the table, and for a remote's URL when its scheme names a remote
// helper.
func (r *Runner) authorizedPrograms(e ConfigEntry) []string {
	if rule, ok := ruleFor(e.Key); ok && rule.Treatment == Authorized {
		switch strings.ToLower(e.Key[strings.LastIndex(e.Key, ".")+1:]) {
		case "sshcommand":
			return firstWord(e.Value)
		case "program":
			return firstWord(e.Value)
		case "helper":
			return credentialHelper(e.Value)
		}
		return nil
	}
	k := strings.ToLower(e.Key)
	if strings.HasPrefix(k, "remote.") && (strings.HasSuffix(k, ".url") || strings.HasSuffix(k, ".pushurl")) {
		if name := remoteHelperName(e.Value); name != "" {
			return []string{"git-remote-" + name}
		}
	}
	return nil
}

// firstWord is the program of a command line that git runs through a shell.
func firstWord(v string) []string {
	f := strings.Fields(v)
	if len(f) == 0 {
		return nil
	}
	return []string{strings.Trim(f[0], `"'`)}
}

// credentialHelper is the program of a credential helper value: a shell command after "!", an
// absolute path, or the name of a git-credential-<name> program. An empty value resets the list.
func credentialHelper(v string) []string {
	switch {
	case v == "":
		return nil
	case strings.HasPrefix(v, "!"):
		return firstWord(v[1:])
	case strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~"):
		return firstWord(v)
	}
	name := strings.Fields(v)
	if len(name) == 0 {
		return nil
	}
	return []string{"git-credential-" + name[0]}
}

// remoteHelperName is the helper a URL asks for: "name::address", or the scheme of "name://...".
// The schemes git speaks itself name no helper.
func remoteHelperName(url string) string {
	name := ""
	if n, _, ok := strings.Cut(url, "::"); ok && n != "" && !strings.ContainsAny(n, "/:") {
		name = n
	} else if n, _, ok := strings.Cut(url, "://"); ok {
		name = n
	}
	switch name {
	case "", "http", "https", "ssh", "git", "file", "ftp", "ftps", "git+ssh", "ssh+git":
		return ""
	}
	return name
}

// locate finds the program git would run: a path as it is (a relative one from the work tree, the
// directory of every process), and a bare name along the PATH the processes get.
func (r *Runner) locate(prog string) (string, bool) {
	if p, ok := expandUserPath(prog, r.operatorHome); !ok {
		return "", false
	} else {
		prog = p
	}
	if strings.Contains(prog, "/") {
		if !filepath.IsAbs(prog) {
			prog = filepath.Join(r.workTree, prog)
		}
		return filepath.Clean(prog), true
	}
	for _, d := range filepath.SplitList(r.path) {
		if d == "" {
			d = "."
		}
		if !filepath.IsAbs(d) {
			d = filepath.Join(r.workTree, d)
		}
		p := filepath.Join(d, prog)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

// inWorkTree reports whether the real location of path, after symbolic links are resolved, lies
// inside the work tree and outside the repository's own directories. A path that does not exist
// yet is placed by resolving its nearest existing parent.
func (r *Runner) inWorkTree(c *Captured, path string) bool {
	tree := realPath(r.workTree)
	real := realPath(path)
	if !within(tree, real) {
		return false
	}
	return !within(realPath(c.gitDir), real) && !within(realPath(c.commonDir), real)
}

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
