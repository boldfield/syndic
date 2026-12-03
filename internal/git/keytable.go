package git

import (
	"sort"
	"strings"
)

// Treatment is what the engine does about a configuration key (v14 section 8, "The table of keys").
// There are two.
type Treatment string

const (
	// Overridden: the engine passes an explicit value that takes precedence over the repository's
	// file, using the reset the key itself documents where the key is a list.
	Overridden Treatment = "overridden"
	// Refused: the key's presence, in any file, is config_refused. A key that cannot be overridden
	// reliably is refused.
	Refused Treatment = "refused"
)

// hooksDirValue stands, in an explicit value, for the runner's own empty hooks directory.
const hooksDirValue = "\x00hooks"

// capturedValue stands, in an explicit value, for the values the capture holds for the key: each
// is passed again, in the order git read them, so that the one in effect is the captured one
// whatever the repository's file says when git reads it.
const capturedValue = "\x00captured"

// KeyRule is one row of the table of keys.
//
// Key is lower-case. "<x>" stands for a subsection of any text, and a final ".*" for every variable
// of the section, subsections included.
//
// An overridden row names how it is overridden, by one or more of:
//   - Explicit: Value is passed as explicit configuration (GIT_CONFIG_COUNT), which git reads after
//     every file. For a key with a subsection it is passed for each subsection of the section that
//     the captured configuration holds, which is every subsection git can read it for: one added
//     after the capture changes a hashed file and is refused before the process starts. Where
//     Value is capturedValue, the values passed are the captured ones, after the reset of a list
//     (Reset); a key the capture does not hold is absent from every file, and one added after the
//     capture is refused in the same way.
//   - Flags: options the runner adds to every invocation of the named command; git documents
//     each as taking precedence over the key.
//   - Env: variables the runner sets for every process, which take precedence over the key.
//   - Via: any other mechanism, said in words.
type KeyRule struct {
	Key       string
	Treatment Treatment

	Explicit bool
	// Value is the explicit value. For a list key it is "", the reset the key documents, or
	// capturedValue.
	Value string
	// List marks a key that git reads as a list.
	List bool
	// Reset is, for a list key passed as its captured values, the key whose empty value the key
	// documents as emptying the list; it is passed before the values.
	Reset string
	// Flags are the options added, by command name.
	Flags map[string][]string
	// Env are the variables set.
	Env map[string]string
	Via string

	// Program is the kind of authorized program the key names; CheckConfiguration refuses one
	// whose real location lies inside the work tree outside .git/.
	Program ProgramKind
	// Why says what the key does.
	Why string
}

// ProgramKind is how git runs the program a key names.
type ProgramKind string

const (
	// ProgramExec: the value is the program, run without a shell.
	ProgramExec ProgramKind = "exec"
	// ProgramShell: the value is a command line, run by a shell.
	ProgramShell ProgramKind = "shell"
	// ProgramCredential: a credential helper value: "!" and a command line, a path and arguments,
	// or the name of a git-credential-<name> program and arguments, each run by a shell.
	ProgramCredential ProgramKind = "credential"
	// ProgramRemoteHelper: a URL, whose "<transport>::" or unknown scheme names a
	// git-remote-<transport> program.
	ProgramRemoteHelper ProgramKind = "remote-helper"
)

// The commands that show a diff, the commands that compare the work tree, and the mechanism of the
// keys that name a fetch's or a push's remote or refspecs.
var (
	diffCommands       = []string{"diff", "diff-tree", "log", "show"}
	statusCommands     = []string{"diff", "status"}
	operandCommandsVia = "the runner gives every fetch and push its repository and its refspecs as operands (Command.args)"
	urlOperandVia      = "the runner gives every fetch, push and ls-remote a URL as its repository, never a remote's name (Command.args), so git reads no remote's URL; a URL that is also the name of a configured remote is refused before the process starts (Runner.checkRepository)"
	rewriteVia         = "the runner gives every fetch, push and ls-remote the URL the engine resolved, and refuses before the process starts one that a rewrite would change again (Runner.checkRepository), so no rewrite applies"
)

func flagsFor(commands []string, flags ...string) map[string][]string {
	m := map[string][]string{}
	for _, c := range commands {
		m[c] = flags
	}
	return m
}

// keyTable is the table of keys: every configuration key by which git runs a program, selects a
// host, or adds an effect to a command this delta uses, checked against each git version of the
// supported range (keytable_check_test.go). The order of the explicit rows is the order of the
// explicit configuration the runner passes.
var keyTable = []KeyRule{
	// Hooks of a hooks directory; hooks registered through configuration are refused below.
	{Key: "core.hooksPath", Treatment: Overridden, Explicit: true, Value: hooksDirValue, Why: "the hooks directory: the engine's own, empty"},
	// The filesystem monitor.
	{Key: "core.fsmonitor", Treatment: Overridden, Explicit: true, Value: "false", Why: "runs the filesystem monitor program"},
	{Key: "core.fsmonitorHookVersion", Treatment: Overridden, Via: "core.fsmonitor, which is off", Why: "the protocol of the filesystem monitor program"},
	// Ask-pass programs. GIT_ASKPASS and SSH_ASKPASS are never in the environment.
	{Key: "core.askPass", Treatment: Overridden, Explicit: true, Value: "", Why: "runs an ask-pass program; the empty value is none"},
	// Editors and pagers.
	{Key: "core.editor", Treatment: Overridden, Env: map[string]string{"GIT_EDITOR": ":"}, Why: "runs an editor"},
	{Key: "sequence.editor", Treatment: Overridden, Env: map[string]string{"GIT_SEQUENCE_EDITOR": ":"}, Why: "runs an editor"},
	{Key: "core.pager", Treatment: Overridden, Via: "--no-pager, which the runner gives every process", Env: map[string]string{"GIT_PAGER": "cat"}, Why: "runs a pager"},
	{Key: "pager.<x>", Treatment: Overridden, Via: "--no-pager, which the runner gives every process", Why: "runs a pager for one command"},
	// Replacement objects.
	{Key: "core.useReplaceRefs", Treatment: Overridden, Via: "--no-replace-objects, which the runner gives every process", Env: map[string]string{"GIT_NO_REPLACE_OBJECTS": "1"}, Why: "replaces objects by others"},
	// Automatic maintenance and commit-graph writing.
	{Key: "gc.auto", Treatment: Overridden, Explicit: true, Value: "0", Why: "runs automatic garbage collection"},
	{Key: "maintenance.auto", Treatment: Overridden, Explicit: true, Value: "false", Flags: map[string][]string{"fetch": {"--no-auto-maintenance"}}, Why: "runs automatic maintenance"},
	{Key: "fetch.writeCommitGraph", Treatment: Overridden, Explicit: true, Value: "false", Flags: map[string][]string{"fetch": {"--no-write-commit-graph"}}, Why: "writes a commit-graph after a fetch"},
	{Key: "gc.writeCommitGraph", Treatment: Overridden, Explicit: true, Value: "false", Why: "writes a commit-graph"},
	// Signature verification when showing history.
	{Key: "log.showSignature", Treatment: Overridden, Explicit: true, Value: "false", Flags: map[string][]string{"log": {"--no-show-signature"}, "show": {"--no-show-signature"}}, Why: "runs the signature verification program"},
	// Filters. The explicit empty command is no filter, and a filter that is not required is
	// skipped.
	{Key: "filter.<x>.clean", Treatment: Overridden, Explicit: true, Value: "", Why: "runs a clean filter"},
	{Key: "filter.<x>.smudge", Treatment: Overridden, Explicit: true, Value: "", Why: "runs a smudge filter"},
	{Key: "filter.<x>.process", Treatment: Overridden, Explicit: true, Value: "", Why: "runs a long-running filter"},
	{Key: "filter.<x>.required", Treatment: Overridden, Explicit: true, Value: "false", Why: "makes a filter that does not run fail the command"},
	// External diff and text conversion. An explicit empty value would be run as a program named
	// "", so these are overridden by the options git gives them.
	{Key: "diff.external", Treatment: Overridden, Flags: flagsFor(diffCommands, "--no-ext-diff"), Why: "runs an external diff program"},
	{Key: "diff.<x>.command", Treatment: Overridden, Flags: flagsFor(diffCommands, "--no-ext-diff"), Why: "runs an external diff program"},
	{Key: "diff.<x>.textconv", Treatment: Overridden, Flags: flagsFor(diffCommands, "--no-textconv"), Why: "runs a text conversion program"},
	{Key: "diff.<x>.cachetextconv", Treatment: Overridden, Flags: flagsFor(diffCommands, "--no-textconv"), Why: "writes notes of text conversion"},
	// Submodules are not entered.
	{Key: "diff.submodule", Treatment: Overridden, Flags: flagsFor(diffCommands, "--submodule=short"), Why: "runs git in a submodule to show its log or diff"},
	{Key: "diff.ignoreSubmodules", Treatment: Overridden, Flags: flagsFor(statusCommands, "--ignore-submodules=all"), Why: "runs git in a submodule to see whether it changed"},
	{Key: "submodule.<x>.ignore", Treatment: Overridden, Flags: flagsFor(statusCommands, "--ignore-submodules=all"), Why: "runs git in a submodule to see whether it changed"},
	{Key: "status.submoduleSummary", Treatment: Overridden, Explicit: true, Value: "false", Why: "runs git in a submodule for its summary"},
	{Key: "submodule.recurse", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--recurse-submodules=no"}, "push": {"--recurse-submodules=no"}, "read-tree": {"--no-recurse-submodules"}}, Why: "enters submodules"},
	{Key: "submodule.<x>.fetchRecurseSubmodules", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--recurse-submodules=no"}}, Why: "fetches in a submodule"},
	{Key: "fetch.recurseSubmodules", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--recurse-submodules=no"}}, Why: "fetches in submodules"},
	{Key: "push.recurseSubmodules", Treatment: Overridden, Flags: map[string][]string{"push": {"--recurse-submodules=no"}}, Why: "pushes or checks submodules"},
	// Objects missing from a partial clone are not fetched.
	{Key: "remote.<x>.promisor", Treatment: Overridden, Env: map[string]string{"GIT_NO_LAZY_FETCH": "1"}, Why: "fetches a missing object from the remote on demand"},
	{Key: "remote.<x>.partialclonefilter", Treatment: Overridden, Env: map[string]string{"GIT_NO_LAZY_FETCH": "1"}, Why: "the filter of an on-demand fetch"},
	{Key: "promisor.acceptFromServer", Treatment: Overridden, Explicit: true, Value: "None", Why: "accepts promisor remotes a server advertises, which selects a host"},

	// What a fetch writes and where it goes. Nothing is written but objects, the remote-tracking
	// refs the command names, and their reflogs.
	{Key: "remote.<x>.fetch", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--refmap="}}, Why: "the refspecs of a fetch; an empty --refmap makes git use only the refspecs on the command line, and refuse a fetch without any"},
	{Key: "fetch.followRemoteHEAD", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--refmap="}}, Why: "updates the remote's HEAD ref when the configured refspecs are used"},
	{Key: "remote.<x>.followRemoteHEAD", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--refmap="}}, Why: "updates the remote's HEAD ref when the configured refspecs are used"},
	{Key: "remote.<x>.tagOpt", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--no-tags"}}, Why: "fetches tags"},
	{Key: "fetch.prune", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--no-prune"}}, Why: "deletes remote-tracking refs"},
	{Key: "remote.<x>.prune", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--no-prune"}}, Why: "deletes remote-tracking refs"},
	{Key: "fetch.pruneTags", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--no-prune-tags"}}, Why: "deletes tags"},
	{Key: "remote.<x>.pruneTags", Treatment: Overridden, Flags: map[string][]string{"fetch": {"--no-prune-tags"}}, Why: "deletes tags"},
	{Key: "remote.<x>.serverOption", Treatment: Overridden, Explicit: true, Value: "", List: true, Why: "sends server options with a fetch; an empty value clears the list"},
	{Key: "fetch.all", Treatment: Overridden, Via: operandCommandsVia, Why: "fetches from every remote when none is named"},
	{Key: "remotes.<x>", Treatment: Overridden, Via: operandCommandsVia, Why: "a group of remotes a fetch can name"},

	// What a push sends and where.
	{Key: "remote.<x>.push", Treatment: Overridden, Via: operandCommandsVia, Why: "the refspecs of a push, which the refspecs on the command line replace"},
	{Key: "push.default", Treatment: Overridden, Via: operandCommandsVia, Why: "what a push without refspecs sends"},
	{Key: "remote.pushDefault", Treatment: Overridden, Via: operandCommandsVia, Why: "the remote of a push that names none"},
	{Key: "branch.<x>.remote", Treatment: Overridden, Via: operandCommandsVia, Why: "the remote of a fetch or push that names none"},
	{Key: "branch.<x>.pushRemote", Treatment: Overridden, Via: operandCommandsVia, Why: "the remote of a push that names none"},
	{Key: "branch.<x>.merge", Treatment: Overridden, Via: operandCommandsVia, Why: "the destination of a push that names none"},
	{Key: "remote.<x>.mirror", Treatment: Overridden, Explicit: true, Value: "false", Why: "pushes every ref and deletes the remote's others"},
	{Key: "push.followTags", Treatment: Overridden, Flags: map[string][]string{"push": {"--no-follow-tags"}}, Why: "pushes tags that were not named"},
	{Key: "push.gpgSign", Treatment: Overridden, Flags: map[string][]string{"push": {"--no-signed"}}, Why: "signs a push, which runs the signing program for something other than a commit"},
	{Key: "push.pushOption", Treatment: Overridden, Explicit: true, Value: "", List: true, Why: "sends push options, which have effects on the server; an empty value clears the list"},
	{Key: "push.autoSetupRemote", Treatment: Overridden, Explicit: true, Value: "false", Why: "writes the upstream into the repository's configuration"},
	{Key: "push.negotiate", Treatment: Overridden, Explicit: true, Value: "false", Why: "runs a fetch negotiation before a push"},

	// Hosts.
	{Key: "remote.<x>.url", Treatment: Overridden, Via: urlOperandVia, Program: ProgramRemoteHelper, Why: "the remote's host; a transport prefix or scheme names a remote helper"},
	{Key: "remote.<x>.pushurl", Treatment: Overridden, Via: urlOperandVia, Program: ProgramRemoteHelper, Why: "the remote's host for a push; a transport prefix or scheme names a remote helper"},
	{Key: "url.<x>.insteadOf", Treatment: Overridden, Via: rewriteVia, Program: ProgramRemoteHelper, Why: "rewrites a URL, which selects a host; the subsection is the URL written"},
	{Key: "url.<x>.pushInsteadOf", Treatment: Overridden, Via: rewriteVia, Program: ProgramRemoteHelper, Why: "rewrites a push URL, which selects a host; the subsection is the URL written"},
	{Key: "http.proxy", Treatment: Overridden, Explicit: true, Value: "", Why: "sends HTTP through another host; the empty value is no proxy"},
	{Key: "http.<x>.proxy", Treatment: Overridden, Explicit: true, Value: "", Why: "sends HTTP for one URL through another host"},
	{Key: "remote.<x>.proxy", Treatment: Overridden, Explicit: true, Value: "", Why: "sends the remote's HTTP through another host; the empty value is no proxy"},
	{Key: "http.curloptResolve", Treatment: Overridden, Explicit: true, Value: "", List: true, Why: "sends a host's requests to another address; an empty value clears the list"},
	{Key: "http.<x>.curloptResolve", Treatment: Refused, Why: "sends a host's requests to another address, for one URL; no reset of the list is documented for the URL-scoped form"},
	{Key: "http.extraHeader", Treatment: Overridden, Explicit: true, Value: "", List: true, Why: "adds request headers; an empty value clears the list"},
	{Key: "http.<x>.extraHeader", Treatment: Refused, Why: "adds request headers for one URL; no reset of the list is documented for the URL-scoped form"},
	{Key: "http.cookieFile", Treatment: Overridden, Explicit: true, Value: "", Why: "sends the cookies of a file; the empty value is none"},
	{Key: "http.<x>.cookieFile", Treatment: Overridden, Explicit: true, Value: "", Why: "sends the cookies of a file, for one URL"},
	{Key: "http.saveCookies", Treatment: Overridden, Explicit: true, Value: "false", Why: "writes the cookies a host sends to a file"},
	{Key: "http.<x>.saveCookies", Treatment: Overridden, Explicit: true, Value: "false", Why: "writes the cookies a host sends to a file, for one URL"},
	{Key: "http.followRedirects", Treatment: Overridden, Explicit: true, Value: "initial", Why: "follows a host's redirects to another host after the first request"},
	{Key: "http.<x>.followRedirects", Treatment: Overridden, Explicit: true, Value: "initial", Why: "follows a host's redirects to another host after the first request, for one URL"},
	{Key: "fetch.bundleURI", Treatment: Refused, Why: "downloads bundles from another host before a fetch; no value turns it off"},
	{Key: "promisor.acceptFromServerUrl", Treatment: Refused, Why: "accepts, and writes into the configuration, remotes a server advertises; read from every file, with no reset"},

	// Transports.
	{Key: "core.gitProxy", Treatment: Refused, Why: "runs a transport program for the git protocol"},
	{Key: "remote.<x>.uploadpack", Treatment: Refused, Why: "the program that serves a fetch, which for a local remote runs here"},
	{Key: "remote.<x>.receivepack", Treatment: Refused, Why: "the program that receives a push, which for a local remote runs here"},
	{Key: "remote.<x>.vcs", Treatment: Refused, Why: "selects a remote helper other than the one for the URL's scheme"},
	{Key: "core.alternateRefsCommand", Treatment: Refused, Why: "runs a program to list the refs of an alternate"},
	{Key: "protocol.ext.allow", Treatment: Overridden, Explicit: true, Value: "never", Why: "the ext transport runs a command that the URL names"},
	{Key: "protocol.fd.allow", Treatment: Overridden, Explicit: true, Value: "never", Why: "the fd transport speaks over descriptors that the URL names"},
	{Key: "protocol.<x>.allow", Treatment: Overridden, Explicit: true, Value: capturedValue, Why: "allows a transport; protocol.ext.allow and protocol.fd.allow, above, are never"},
	{Key: "protocol.allow", Treatment: Overridden, Explicit: true, Value: capturedValue, Why: "allows transports; protocol.ext.allow and protocol.fd.allow take precedence over it"},

	// The programs this delta authorizes.
	{Key: "core.sshCommand", Treatment: Overridden, Explicit: true, Value: capturedValue, Program: ProgramShell, Why: "the SSH command, for a fetch and a push"},
	{Key: "gpg.program", Treatment: Overridden, Explicit: true, Value: capturedValue, Program: ProgramExec, Why: "the signing program, for a commit"},
	{Key: "gpg.<x>.program", Treatment: Overridden, Explicit: true, Value: capturedValue, Program: ProgramExec, Why: "the signing program of one format, for a commit"},
	{Key: "credential.helper", Treatment: Overridden, Explicit: true, Value: capturedValue, List: true, Reset: "credential.helper", Program: ProgramCredential, Why: "a credential helper, for a fetch and a push"},
	{Key: "credential.<x>.helper", Treatment: Overridden, Explicit: true, Value: capturedValue, List: true, Reset: "credential.helper", Program: ProgramCredential, Why: "a credential helper for one URL, for a fetch and a push"},
	{Key: "gpg.ssh.defaultKeyCommand", Treatment: Refused, Why: "runs a program to choose the signing key, which this delta does not authorize"},
	{Key: "core.attributesFile", Treatment: Overridden, Via: "the resolved path, passed explicitly when the capture has one (Runner.environment)", Why: "an attribute file outside the tree, whose hash the capture records"},

	// Hooks registered through configuration, under every setting.
	{Key: "hook.*", Treatment: Refused, Why: "hooks registered through configuration (hook.<name>.command and its companions)"},
}

// KeyTable returns a copy of the table of keys.
func KeyTable() []KeyRule {
	out := make([]KeyRule, len(keyTable))
	copy(out, keyTable)
	return out
}

// keyMatches reports whether a configuration key, as git prints it, is the one the rule names.
func keyMatches(rule, key string) bool {
	rule, lower := strings.ToLower(rule), strings.ToLower(key)
	if section, ok := strings.CutSuffix(rule, ".*"); ok {
		return strings.HasPrefix(lower, section+".")
	}
	first, last := strings.Index(rule, "."), strings.LastIndex(rule, ".")
	kfirst, klast := strings.Index(lower, "."), strings.LastIndex(lower, ".")
	if first < 0 || kfirst < 0 {
		return false
	}
	if rule[:first] != lower[:kfirst] || rule[last+1:] != lower[klast+1:] {
		return false
	}
	switch {
	case first == last:
		return kfirst == klast
	case rule[first+1:last] == "<x>":
		return kfirst != klast
	}
	// A subsection is compared as git does: exactly. The rule's is lower-case.
	return kfirst != klast && rule[first+1:last] == key[kfirst+1:klast]
}

// ruleFor is the row of the table that holds key, if there is one.
func ruleFor(key string) (KeyRule, bool) {
	for _, r := range keyTable {
		if keyMatches(r.Key, key) {
			return r, true
		}
	}
	return KeyRule{}, false
}

// explicitOverrides is the explicit configuration the runner passes: the captured values of the
// rows that pass them, then each other explicit row, and for a row with a subsection, one entry for
// each subsection of its section that c holds. The fixed values come last, so that none of the
// captured ones can undo one. With c nil only the fixed rows without a subsection are passed.
func explicitOverrides(hooksDir string, c *Captured) [][2]string {
	var out [][2]string
	if c != nil {
		out = c.capturedOverrides()
	}
	for _, r := range keyTable {
		if !r.Explicit || r.Value == capturedValue {
			continue
		}
		v := r.Value
		if v == hooksDirValue {
			v = hooksDir
		}
		section, sub, variable := splitRuleKey(r.Key)
		if sub != "<x>" {
			out = append(out, [2]string{r.Key, v})
			continue
		}
		if c == nil {
			continue
		}
		for _, s := range c.subsections(section) {
			out = append(out, [2]string{section + "." + s + "." + variable, v})
		}
	}
	return out
}

// capturedOverrides are the explicit values of the rows whose value is the captured one: the reset
// of each list, then every captured value of those rows in the order git read it, so that the
// last one read is still the one in effect. A value is passed as the operation's file holds it.
func (c *Captured) capturedOverrides() [][2]string {
	var resets, values [][2]string
	seen := map[string]bool{}
	for _, r := range keyTable {
		if r.Value == capturedValue && r.Reset != "" && !seen[r.Reset] {
			seen[r.Reset] = true
			resets = append(resets, [2]string{r.Reset, ""})
		}
	}
	for _, e := range c.Entries {
		if r, ok := ruleFor(e.Key); ok && r.Value == capturedValue && e.HasValue {
			values = append(values, [2]string{e.Key, c.copiedValue(e)})
		}
	}
	return append(resets, values...)
}

// splitRuleKey splits a table key into its section, subsection ("" when it has none) and variable.
func splitRuleKey(key string) (section, sub, variable string) {
	first, last := strings.Index(key, "."), strings.LastIndex(key, ".")
	if first == last {
		return key[:first], "", key[last+1:]
	}
	return key[:first], key[first+1 : last], key[last+1:]
}

// subsections are the subsections of a section that the captured configuration holds, as written,
// sorted.
func (c *Captured) subsections(section string) []string {
	seen := map[string]bool{}
	for _, e := range c.Entries {
		first, last := strings.Index(e.Key, "."), strings.LastIndex(e.Key, ".")
		if first < 0 || first == last || !strings.EqualFold(e.Key[:first], section) {
			continue
		}
		seen[e.Key[first+1:last]] = true
	}
	return sortedKeys(seen)
}

// commandFlags are the options the table adds to every invocation of a command, in table order,
// each once.
func commandFlags(name string) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range keyTable {
		for _, f := range r.Flags[name] {
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// tableEnvironment is the environment the table sets for every process.
func tableEnvironment() map[string]string {
	out := map[string]string{}
	for _, r := range keyTable {
		for k, v := range r.Env {
			out[k] = v
		}
	}
	return out
}

// tableCommands are the commands the table adds options to, sorted; for the tests.
func tableCommands() []string {
	seen := map[string]bool{}
	for _, r := range keyTable {
		for c := range r.Flags {
			seen[c] = true
		}
	}
	out := make([]string, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}
