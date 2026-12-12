package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// CodeConfigRefused is the refusal code of v14 section 8 for configuration the engine will not run
// under, and for configuration that changed after it was captured.
const CodeConfigRefused Code = "config_refused"

// RefusedError is a refusal of the v14 delta. For config_refused, Key names the configuration key
// and File the file, when the refusal is about one.
type RefusedError struct {
	Code Code
	Key  string
	File string
}

// Error implements error.
func (e *RefusedError) Error() string {
	s := string(e.Code)
	if e.Key != "" {
		s += ": key " + e.Key
	}
	if e.File != "" {
		s += ": file " + e.File
	}
	return s
}

// ConfigEntry is one effective configuration value with the file it came from.
type ConfigEntry struct {
	Scope    string // "system", "global", "local", "worktree" or "command"
	Origin   string // absolute path of the file; empty when the value did not come from a file
	Key      string // as git prints it: section and variable lower-case, subsection as written
	Value    string
	HasValue bool // false for a key written without "="
}

// absentHash is recorded for a file that does not exist, so that its creation is a difference.
const absentHash = "absent"

// Captured is the effective configuration, read once, with the hashes that detect a change.
type Captured struct {
	// Entries are the effective values in the order git reads them.
	Entries []ConfigEntry
	// Files is every configuration file in effect, the files that includes name among them,
	// including those that do not exist yet; absolute paths, sorted.
	Files []string
	// AttributeFiles are the attribute files outside the work tree that conversion uses: the
	// repository's own (info/attributes) and the one the configuration names.
	AttributeFiles []string

	hashes map[string]string
	// attributesPath is the resolved absolute path of the attribute file outside the tree that the
	// operation's file names, or "" when there is none; operatorHome expands "~/" in copied values.
	attributesPath string
	operatorHome   string
	// gitDir, commonDir and topLevel are the repository's directory, its common directory and the
	// top of its work tree, absolute.
	gitDir, commonDir, topLevel string
	// objectFormat is the repository's object format as git reports it ("sha1" or "sha256"): the
	// one its own configuration file declares, which git reads without following an include. A
	// Captured built without a capture has "", read as SHA-1.
	objectFormat string
}

// Capture reads the effective configuration of the repository once, with the file each value came
// from, and records the SHA-256 of every file in effect and of every attribute file outside the
// tree. It runs git with the operator's own system and user configuration, which the processes of
// the operation never read again: Adopt replaces them.
func (r *Runner) Capture(ctx context.Context, timeout time.Duration) (*Captured, error) {
	return r.capture(ctx, timeout, false)
}

// capture is Capture. With contained, a process that could not be confirmed ended is
// ErrContainmentUnconfirmed, and no further process is started: it is for a capture inside an
// operation of v14 section 6.
func (r *Runner) capture(ctx context.Context, timeout time.Duration, contained bool) (*Captured, error) {
	read := func(c Command) ([]byte, error) {
		args, err := c.args()
		if err != nil {
			return nil, err
		}
		out, err := r.starter.Start(ctx, Process{
			Path:    r.binary,
			Args:    append([]string{"--no-pager", "--literal-pathspecs", "--no-replace-objects", "--no-optional-locks"}, args...),
			Env:     r.captureEnvironment(),
			Dir:     r.workTree,
			Timeout: timeout,
		})
		if contained && out.ContainmentUnconfirmed {
			return nil, fmt.Errorf("%w: git %s", ErrContainmentUnconfirmed, c.Name)
		}
		if err != nil {
			return nil, err
		}
		if out.TimedOut || out.ExitCode != 0 {
			return nil, fmt.Errorf("git: reading the configuration failed: exit %d: %s", out.ExitCode, strings.TrimSpace(string(out.Stderr)))
		}
		return out.Stdout, nil
	}
	listing, err := read(Command{Name: "config", Flags: []string{"--list", "--show-origin", "--show-scope", "-z"}})
	if err != nil {
		return nil, err
	}
	dirs, err := read(Command{Name: "rev-parse", Flags: []string{"--absolute-git-dir", "--git-common-dir", "--show-toplevel", "--show-object-format"}})
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(dirs)), "\n")
	if len(lines) != 4 {
		return nil, fmt.Errorf("git: unexpected rev-parse output %q", dirs)
	}
	gitDir, commonDir, topLevel, objectFormat := lines[0], lines[1], lines[2], lines[3]
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(r.workTree, commonDir)
	}
	// A relative origin is relative to the top of the work tree, to which git changes directory
	// before it reads the repository's configuration, not to the workspace root below it.
	entries, err := parseConfigList(listing, topLevel)
	if err != nil {
		return nil, err
	}
	c := &Captured{
		Entries: entries, hashes: map[string]string{}, operatorHome: r.operatorHome,
		gitDir: gitDir, commonDir: commonDir, topLevel: topLevel, objectFormat: objectFormat,
	}

	files := map[string]bool{
		filepath.Join(commonDir, "config"):       true,
		filepath.Join(gitDir, "config.worktree"): true,
	}
	if r.systemConfig != "" {
		files[r.systemConfig] = true
	} else {
		files["/etc/gitconfig"] = true
	}
	if r.operatorHome != "" {
		files[filepath.Join(r.operatorHome, ".gitconfig")] = true
		files[filepath.Join(r.operatorHome, ".config", "git", "config")] = true
	}
	for _, e := range entries {
		if e.Origin != "" {
			files[e.Origin] = true
		}
		if isIncludePath(e.Key) && e.HasValue {
			if p := r.includeTarget(e); p != "" {
				files[p] = true
			}
		}
	}
	c.Files = sortedKeys(files)

	attrs := map[string]bool{filepath.Join(commonDir, "info", "attributes"): true}
	if p := r.attributesFile(entries); p != "" {
		attrs[p] = true
		// An unset configuration names the user's default file; it is passed only when it exists.
		if _, err := os.Stat(p); err == nil || hasAttributesFile(entries) {
			c.attributesPath = p
		}
	}
	c.AttributeFiles = sortedKeys(attrs)

	for _, p := range append(append([]string{}, c.Files...), c.AttributeFiles...) {
		h, err := hashFile(p)
		if err != nil {
			return nil, err
		}
		c.hashes[p] = h
	}
	return c, nil
}

// Verify compares the recorded hashes with the files now. A difference is config_refused naming
// the file. It is called immediately before each process.
func (c *Captured) Verify() error {
	paths := make([]string, 0, len(c.hashes))
	for p := range c.hashes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		h, err := hashFile(p)
		if err != nil || h != c.hashes[p] {
			return &RefusedError{Code: CodeConfigRefused, File: p}
		}
	}
	return nil
}

// OperationFile renders the file the engine writes in place of the system and user configuration:
// only the values this delta uses, and only those that git would otherwise read from the system
// and user files. The repository's own values are read by git from the repository's file, so
// repeating them here would pass them twice.
func (c *Captured) OperationFile() []byte {
	var b strings.Builder
	for _, e := range c.Entries {
		if (e.Scope != "system" && e.Scope != "global") || !operationKey(e.Key) {
			continue
		}
		if strings.EqualFold(e.Key, "core.attributesfile") {
			// Written below as the resolved path: git would expand "~" under the runner's home.
			continue
		}
		e.Value = c.copiedValue(e)
		writeEntry(&b, e)
	}
	if c.attributesPath != "" {
		writeEntry(&b, ConfigEntry{Key: "core.attributesfile", Value: c.attributesPath, HasValue: true})
	}
	return []byte(b.String())
}

// copiedValue is a value as the engine passes it again: a system or user value with "~" resolved
// against the operator's home where git or the shell would resolve it against the runner's.
func (c *Captured) copiedValue(e ConfigEntry) string {
	if e.Scope != "system" && e.Scope != "global" {
		return e.Value
	}
	switch strings.ToLower(e.Key) {
	case "core.sshcommand":
		return expandHomeWords(e.Value, c.operatorHome)
	case "user.signingkey":
		return expandHome(e.Value, c.operatorHome)
	}
	return e.Value
}

// ResolvedURLRewrite reports the URL the configuration would turn url into, for a push or for a
// fetch, and whether that differs from url. A URL the engine has resolved is passed as resolved;
// a true result is a reason to refuse the operation. As git does, the longest matching prefix
// wins, and a push uses pushInsteadOf when any of those matches.
func (c *Captured) ResolvedURLRewrite(url string, push bool) (rewritten string, changed bool) {
	rewritten, changed, _ = c.rewrite(url, push)
	return rewritten, changed
}

// rewrite is ResolvedURLRewrite with the key that did the rewriting.
func (c *Captured) rewrite(url string, push bool) (rewritten string, changed bool, key string) {
	match := func(variable string) (base, prefix string, ok bool) {
		for _, e := range c.Entries {
			sub, v, found := splitKey(e.Key)
			if !found || !strings.HasPrefix(strings.ToLower(e.Key), "url.") || !strings.EqualFold(v, variable) {
				continue
			}
			if e.HasValue && strings.HasPrefix(url, e.Value) && (!ok || len(e.Value) > len(prefix)) {
				base, prefix, ok = sub, e.Value, true
			}
		}
		return
	}
	base, prefix, ok := "", "", false
	key = "url.%s.pushinsteadof"
	if push {
		base, prefix, ok = match("pushinsteadof")
	}
	if !ok {
		key = "url.%s.insteadof"
		base, prefix, ok = match("insteadof")
	}
	if !ok {
		return url, false, ""
	}
	out := base + strings.TrimPrefix(url, prefix)
	return out, out != url, fmt.Sprintf(key, base)
}

// CheckResolvedURL refuses, as config_refused naming the key, a resolved URL that the
// configuration would rewrite again.
func (c *Captured) CheckResolvedURL(url string, push bool) error {
	_, changed, key := c.rewrite(url, push)
	if !changed {
		return nil
	}
	return &RefusedError{Code: CodeConfigRefused, Key: key}
}

// Adopt makes every later process of the runner run under the captured configuration: the
// operation's file replaces the system and user files, the table's keys with a subsection are
// overridden for each subsection the capture holds, and the hashes are compared immediately before
// each process. Configuration the engine refuses (CheckConfiguration) is refused here, and the
// runner is left as it was. Adopt(nil) returns the runner to its plain state.
func (r *Runner) Adopt(c *Captured) error {
	if c != nil {
		if err := r.CheckConfiguration(c); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c == nil {
		r.captured, r.operationFile = nil, ""
		return nil
	}
	path := filepath.Join(r.root, "operation-config")
	if err := os.WriteFile(path, c.OperationFile(), 0o600); err != nil {
		return err
	}
	r.captured, r.operationFile = c, path
	return nil
}

// checkRepository refuses, as config_refused, the repository URL of a fetch, push or ls-remote
// that the captured configuration would not leave as it is: one a rewrite would change again
// (url.<x>.insteadOf, url.<x>.pushInsteadOf), one that is also the name of a configured remote,
// whose configuration git would read for it, and one whose remote helper lies
// inside the work tree outside .git/.
func (r *Runner) checkRepository(cmd Command) error {
	r.mu.Lock()
	c := r.captured
	r.mu.Unlock()
	if c == nil || !urlCommands[cmd.Name] || len(cmd.Operands) == 0 {
		return nil
	}
	url := cmd.Operands[0]
	if err := c.CheckResolvedURL(url, cmd.Name == "push"); err != nil {
		return err
	}
	for _, e := range c.Entries {
		// A group of remotes is named by a variable, which cannot hold ":" or "/".
		if sub, _, ok := splitKey(e.Key); ok && strings.HasPrefix(strings.ToLower(e.Key), "remote.") && sub == url {
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
	}
	if p, refused := r.programInWorkTree(c, ProgramRemoteHelper, url); refused {
		return &RefusedError{Code: CodeConfigRefused, File: p}
	}
	return nil
}

// verifyCaptured is the comparison made immediately before a process.
func (r *Runner) verifyCaptured() error {
	r.mu.Lock()
	c := r.captured
	r.mu.Unlock()
	if c == nil {
		return nil
	}
	return c.Verify()
}

// captureEnvironment is the environment of the reading of the configuration: the fixed one, with
// the operator's system and user files in place of the empty ones, and no explicit overrides.
func (r *Runner) captureEnvironment() []string {
	env := r.baseEnvironment()
	for k := range env {
		if strings.HasPrefix(k, "GIT_CONFIG_") {
			delete(env, k)
		}
	}
	if r.operatorHome != "" {
		env["HOME"] = r.operatorHome
		env["XDG_CONFIG_HOME"] = filepath.Join(r.operatorHome, ".config")
	}
	if r.systemConfig != "" {
		env["GIT_CONFIG_SYSTEM"] = r.systemConfig
	}
	// An explicit global file would hide the operator's; the home above is where it is.
	return flattenEnvironment(env)
}

// includeTarget is the file an include.path entry names, or "".
func (r *Runner) includeTarget(e ConfigEntry) string {
	p, ok := expandUserPath(e.Value, r.operatorHome)
	switch {
	case !ok:
		return ""
	case filepath.IsAbs(p):
	case e.Origin != "":
		p = filepath.Join(filepath.Dir(e.Origin), p)
	default:
		return ""
	}
	return filepath.Clean(p)
}

// attributesFile is the attribute file the configuration names, or the user's default one, as an
// absolute path.
func (r *Runner) attributesFile(entries []ConfigEntry) string {
	p := ""
	for _, e := range entries {
		if strings.EqualFold(e.Key, "core.attributesfile") && e.HasValue {
			p = e.Value
		}
	}
	if p == "" {
		if r.operatorHome != "" {
			return filepath.Join(r.operatorHome, ".config", "git", "attributes")
		}
		return ""
	}
	p, ok := expandUserPath(p, r.operatorHome)
	switch {
	case !ok:
		return ""
	case filepath.IsAbs(p):
		return filepath.Clean(p)
	default:
		// Git opens a relative path from its own directory, which for every process is the work
		// tree.
		return filepath.Join(r.workTree, p)
	}
}

func hasAttributesFile(entries []ConfigEntry) bool {
	for _, e := range entries {
		if strings.EqualFold(e.Key, "core.attributesfile") && e.HasValue {
			return true
		}
	}
	return false
}

// lookupUserHome is the home directory of a named user; a test replaces it.
var lookupUserHome = func(name string) (string, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

// expandUserPath resolves a leading "~" as git does for a path value: "~" and "~/" name the
// operator's home, and "~user" and "~user/" that user's home. It reports false when the home
// cannot be found. A value without a leading "~" is returned as it is.
func expandUserPath(v, home string) (string, bool) {
	rest, ok := strings.CutPrefix(v, "~")
	if !ok {
		return v, true
	}
	name, tail, _ := strings.Cut(rest, "/")
	if name == "" {
		if home == "" {
			return "", false
		}
		return filepath.Join(home, tail), true
	}
	dir, err := lookupUserHome(name)
	if err != nil || dir == "" {
		return "", false
	}
	return filepath.Join(dir, tail), true
}

// expandHome resolves a leading "~" or "~user" in a path value; one it cannot resolve is left as
// it is.
func expandHome(v, home string) string {
	if p, ok := expandUserPath(v, home); ok {
		return p
	}
	return v
}

// expandHomeWords resolves each whitespace- or quote-initial "~/" in a command, as the shell that
// runs it would, against the operator's home.
func expandHomeWords(v, home string) string {
	if home == "" {
		return v
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if strings.HasPrefix(v[i:], "~/") && (i == 0 || strings.ContainsRune(" \t\"'=", rune(v[i-1]))) {
			b.WriteString(home + "/")
			i++
			continue
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

func isIncludePath(key string) bool {
	k := strings.ToLower(key)
	return k == "include.path" || (strings.HasPrefix(k, "includeif.") && strings.HasSuffix(k, ".path"))
}

// parseConfigList reads "config --list --show-origin --show-scope -z": for each entry the scope,
// the origin, and "key\nvalue", each ended by NUL.
func parseConfigList(b []byte, dir string) ([]ConfigEntry, error) {
	fields := strings.Split(string(b), "\x00")
	if len(fields) > 0 && fields[len(fields)-1] == "" {
		fields = fields[:len(fields)-1]
	}
	if len(fields)%3 != 0 {
		return nil, errors.New("git: unexpected configuration listing")
	}
	var out []ConfigEntry
	for i := 0; i < len(fields); i += 3 {
		e := ConfigEntry{Scope: fields[i]}
		if p, ok := strings.CutPrefix(fields[i+1], "file:"); ok {
			if !filepath.IsAbs(p) {
				p = filepath.Join(dir, p)
			}
			e.Origin = filepath.Clean(p)
		}
		e.Key, e.Value, e.HasValue = strings.Cut(fields[i+2], "\n")
		out = append(out, e)
	}
	return out, nil
}

// splitKey splits "section.subsection.variable" into the subsection and the variable. It reports
// false for a key without a subsection.
func splitKey(key string) (sub, variable string, ok bool) {
	first := strings.Index(key, ".")
	last := strings.LastIndex(key, ".")
	if first < 0 || first == last {
		return "", "", false
	}
	return key[first+1 : last], key[last+1:], true
}

// operationKey reports whether a value is one the operation's file holds (v14 section 8, first
// item). Nothing else is copied.
func operationKey(key string) bool {
	k := strings.ToLower(key)
	first, last := strings.Index(k, "."), strings.LastIndex(k, ".")
	if first < 0 {
		return false
	}
	section, variable := k[:first], k[last+1:]
	sub, hasSub := "", first != last
	if hasSub {
		sub = k[first+1 : last]
	}
	switch section {
	case "user":
		return !hasSub && (variable == "name" || variable == "email" || variable == "signingkey")
	case "gpg":
		if !hasSub {
			return variable == "format" || variable == "program"
		}
		return variable == "program" && (sub == "openpgp" || sub == "x509" || sub == "ssh")
	case "remote":
		return hasSub && (variable == "url" || variable == "pushurl")
	case "url":
		return hasSub && (variable == "insteadof" || variable == "pushinsteadof")
	case "core":
		switch variable {
		case "sshcommand", "attributesfile", "autocrlf", "eol", "safecrlf":
			return !hasSub
		}
	case "credential":
		return variable == "helper" || variable == "usehttppath"
	}
	return false
}

func writeEntry(b *strings.Builder, e ConfigEntry) {
	key := e.Key
	first := strings.Index(key, ".")
	last := strings.LastIndex(key, ".")
	if first == last {
		fmt.Fprintf(b, "[%s]\n", key[:first])
	} else {
		sub := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(key[first+1 : last])
		fmt.Fprintf(b, "[%s \"%s\"]\n", key[:first], sub)
	}
	if !e.HasValue {
		fmt.Fprintf(b, "\t%s\n", key[last+1:])
		return
	}
	v := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`).Replace(e.Value)
	fmt.Fprintf(b, "\t%s = \"%s\"\n", key[last+1:], v)
}

func hashFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return absentHash, nil
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
