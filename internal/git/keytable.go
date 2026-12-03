package git

import "strings"

// Treatment is what the engine does about a configuration key (v14 section 8, "The table of keys").
type Treatment string

const (
	// Overridden: the engine passes an explicit value that takes precedence over the repository's
	// file. The key's presence in a file is not a refusal.
	Overridden Treatment = "overridden"
	// Refused: the key's presence, in any file, is config_refused. A key that cannot be overridden
	// reliably is refused.
	Refused Treatment = "refused"
)

// hooksDirValue stands, in an overridden value, for the runner's own empty hooks directory.
const hooksDirValue = "\x00hooks"

// KeyRule is one row of the table of keys. Key is lower-case. "<x>" stands for a subsection of any
// text, and a final ".*" for every variable of the section, subsections included.
type KeyRule struct {
	Key       string
	Treatment Treatment
	// Value is, for an overridden key, the value passed as explicit configuration. For a list key
	// it is the empty string, which is how the key itself documents that the list is reset.
	Value string
	// List marks an overridden list key; the empty Value is its reset.
	List bool
	// Via names the mechanism, other than explicit configuration, that overrides the key, when
	// there is one (the key's own pattern has a subsection, which explicit configuration cannot
	// name).
	Via string
	// Program marks an overridden key whose value names a program the delta authorizes, which
	// CheckConfiguration refuses when its real location lies in the work tree outside .git/.
	Program ProgramKind
	// Why says what the key does.
	Why string
}

// ProgramKind is the kind of authorized program a key names.
type ProgramKind string

const (
	ProgramSSH    ProgramKind = "ssh"
	ProgramSigner ProgramKind = "signing"
	ProgramHelper ProgramKind = "credential-helper"
)

// carried is the mechanism for a key whose captured value the engine writes into the operation's
// own configuration file, which replaces the system and user files, and which a repository key of
// the same name cannot outrank without being seen by the capture's hash check.
const carried = "the operation's configuration file, from the captured value"

// keyTable is the table of keys: every configuration key by which git runs a program, selects a
// host, or adds an effect to a command this delta uses. Order is the order of the explicit
// configuration the runner passes.
var keyTable = []KeyRule{
	// Overridden.
	{Key: "core.hooksPath", Treatment: Overridden, Value: hooksDirValue, Why: "hooks of a hooks directory"},
	{Key: "core.fsmonitor", Treatment: Overridden, Value: "false", Why: "filesystem monitor program"},
	{Key: "core.askPass", Treatment: Overridden, Value: "", Why: "ask-pass program"},
	{Key: "core.editor", Treatment: Overridden, Value: ":", Why: "editor program"},
	{Key: "sequence.editor", Treatment: Overridden, Value: ":", Why: "editor program"},
	{Key: "core.pager", Treatment: Overridden, Value: "cat", Why: "pager program"},
	{Key: "core.attributesFile", Treatment: Overridden, Via: "the resolved path the runner passes as explicit configuration", Why: "attribute file outside the tree, which the capture hashes"},
	{Key: "core.useReplaceRefs", Treatment: Overridden, Via: "--no-replace-objects and GIT_NO_REPLACE_OBJECTS", Why: "replacement objects"},
	{Key: "pager.<x>", Treatment: Overridden, Via: "--no-pager", Why: "pager program of one command"},
	{Key: "gc.auto", Treatment: Overridden, Value: "0", Why: "automatic maintenance"},
	{Key: "gc.writeCommitGraph", Treatment: Overridden, Value: "false", Why: "commit-graph writing"},
	{Key: "maintenance.auto", Treatment: Overridden, Value: "false", Why: "automatic maintenance"},
	{Key: "receive.autogc", Treatment: Overridden, Value: "false", Why: "automatic maintenance"},
	{Key: "fetch.writeCommitGraph", Treatment: Overridden, Value: "false", Why: "commit-graph writing"},
	{Key: "log.showSignature", Treatment: Overridden, Value: "false", Why: "signature verification program"},
	{Key: "http.extraHeader", Treatment: Overridden, Value: "", List: true, Why: "adds request headers; an empty value resets the list"},

	// Authorized programs. The key is kept: its captured value is written to the operation's
	// configuration file, and the program it names is refused when it lies in the work tree.
	{Key: "core.sshCommand", Treatment: Overridden, Via: carried, Program: ProgramSSH, Why: "the SSH command, for a fetch and a push"},
	{Key: "gpg.program", Treatment: Overridden, Via: carried, Program: ProgramSigner, Why: "the signing program, for a commit"},
	{Key: "gpg.<x>.program", Treatment: Overridden, Via: carried, Program: ProgramSigner, Why: "the signing program of one format, for a commit"},
	{Key: "credential.helper", Treatment: Overridden, Via: carried, Program: ProgramHelper, Why: "a credential helper, for a fetch and a push"},
	{Key: "credential.<x>.helper", Treatment: Overridden, Via: carried, Program: ProgramHelper, Why: "a credential helper scoped to a URL, for a fetch and a push"},

	// Keys that select a host, carried like the programs above: the URLs and rewrites are
	// resolved by the engine, and a resolved URL that would be rewritten again is refused.
	{Key: "remote.<x>.url", Treatment: Overridden, Via: carried, Why: "selects a host"},
	{Key: "remote.<x>.pushurl", Treatment: Overridden, Via: carried, Why: "selects a host"},
	{Key: "url.<x>.insteadof", Treatment: Overridden, Via: carried, Why: "rewrites a URL, which selects a host"},
	{Key: "url.<x>.pushinsteadof", Treatment: Overridden, Via: carried, Why: "rewrites a push URL, which selects a host"},

	// Transports that run a command named by the URL itself. Their presence in a file is not a
	// refusal; the explicit value shuts them off, and it outranks protocol.allow and
	// protocol.<name>.allow wherever they are set.
	{Key: "protocol.ext.allow", Treatment: Overridden, Value: "never", Why: "the ext transport runs a command taken from the URL"},
	{Key: "protocol.fd.allow", Treatment: Overridden, Value: "never", Why: "the fd transport reads a file descriptor taken from the URL"},
	{Key: "protocol.allow", Treatment: Overridden, Via: "protocol.ext.allow and protocol.fd.allow, which outrank it", Why: "can allow the ext and fd transports"},
	{Key: "protocol.<x>.allow", Treatment: Overridden, Via: "protocol.ext.allow and protocol.fd.allow, which outrank it", Why: "can allow the ext and fd transports"},

	// Keys that add an effect to a fetch, a push or a read, overridden explicitly or by the
	// option of the command that outranks them.
	{Key: "fetch.prune", Treatment: Overridden, Value: "false", Why: "deletes remote-tracking refs on a fetch"},
	{Key: "fetch.pruneTags", Treatment: Overridden, Value: "false", Why: "deletes tags on a fetch"},
	{Key: "fetch.recurseSubmodules", Treatment: Overridden, Value: "false", Why: "enters submodules on a fetch"},
	{Key: "submodule.recurse", Treatment: Overridden, Via: "--recurse-submodules=no", Why: "enters submodules on a fetch"},
	{Key: "submodule.<x>.fetchrecursesubmodules", Treatment: Overridden, Via: "--recurse-submodules=no", Why: "enters a submodule on a fetch"},
	{Key: "push.followTags", Treatment: Overridden, Value: "false", Why: "pushes tags that were not named"},
	{Key: "push.recurseSubmodules", Treatment: Overridden, Value: "no", Why: "enters submodules on a push"},
	{Key: "push.autoSetupRemote", Treatment: Overridden, Value: "false", Why: "writes branch configuration on a push"},
	{Key: "push.gpgSign", Treatment: Overridden, Value: "false", Why: "signs a push, which runs the signing program"},
	{Key: "push.negotiate", Treatment: Overridden, Value: "false", Why: "extra negotiation round trips on a push"},
	{Key: "push.pushOption", Treatment: Overridden, Value: "", List: true, Why: "sends push options, which have effects on the server; an empty value resets the list"},
	{Key: "remote.<x>.fetch", Treatment: Overridden, Via: "the refspec the command names", Why: "refspecs of a fetch, which an explicit refspec replaces"},
	{Key: "remote.<x>.push", Treatment: Overridden, Via: "the refspec the command names", Why: "refspecs of a push, which an explicit refspec replaces"},
	{Key: "remote.<x>.tagopt", Treatment: Overridden, Via: "--no-tags", Why: "fetches all tags or none"},
	{Key: "remote.<x>.prune", Treatment: Overridden, Via: "--no-prune", Why: "deletes remote-tracking refs on a fetch"},
	{Key: "remote.<x>.prunetags", Treatment: Overridden, Via: "--no-prune-tags", Why: "deletes tags on a fetch"},
	{Key: "remote.<x>.promisor", Treatment: Overridden, Via: "--no-lazy-fetch", Why: "fetches a missing object on demand"},
	{Key: "remote.<x>.partialclonefilter", Treatment: Overridden, Via: "--no-lazy-fetch", Why: "filter of an on-demand fetch"},

	// Refused.
	{Key: "core.gitProxy", Treatment: Refused, Why: "transport program"},
	{Key: "core.alternateRefsCommand", Treatment: Refused, Why: "program run for a fetch from a local repository"},
	{Key: "uploadpack.packObjectsHook", Treatment: Refused, Why: "program run by a local upload-pack"},
	{Key: "remote.<x>.vcs", Treatment: Refused, Why: "selects a remote helper"},
	{Key: "remote.<x>.uploadpack", Treatment: Refused, Why: "names the program that serves a fetch"},
	{Key: "remote.<x>.receivepack", Treatment: Refused, Why: "names the program that receives a push"},
	{Key: "remote.<x>.proxy", Treatment: Refused, Why: "selects a host"},
	{Key: "remote.<x>.mirror", Treatment: Refused, Why: "a push of every ref, which no refspec of the command replaces"},
	{Key: "http.curloptResolve", Treatment: Refused, Why: "sends a host to another address, and no documented value resets the list"},
	{Key: "http.<x>.curloptresolve", Treatment: Refused, Why: "sends a host to another address, and a subsection cannot be overridden"},
	{Key: "http.proxy", Treatment: Refused, Why: "selects a host"},
	{Key: "http.<x>.proxy", Treatment: Refused, Why: "selects a host"},
	{Key: "http.<x>.extraheader", Treatment: Refused, Why: "adds request headers, and the explicit reset of http.extraHeader cannot name a URL"},
	{Key: "gpg.ssh.defaultKeyCommand", Treatment: Refused, Why: "program that picks the signing key"},
	// An empty diff.external is run as a program named "", so the key cannot be overridden.
	{Key: "diff.external", Treatment: Refused, Why: "external diff program, which no explicit value turns off"},
	{Key: "diff.<x>.command", Treatment: Refused, Why: "external diff program, and a subsection cannot be overridden"},
	{Key: "diff.<x>.textconv", Treatment: Refused, Why: "text conversion program, and a subsection cannot be overridden"},
	{Key: "diff.<x>.cachetextconv", Treatment: Refused, Why: "text conversion cache"},
	{Key: "filter.<x>.clean", Treatment: Refused, Why: "filter program, and a subsection cannot be overridden"},
	{Key: "filter.<x>.smudge", Treatment: Refused, Why: "filter program, and a subsection cannot be overridden"},
	{Key: "filter.<x>.process", Treatment: Refused, Why: "filter program, and a subsection cannot be overridden"},
	{Key: "filter.<x>.required", Treatment: Refused, Why: "makes a filter's failure fail the command"},
	{Key: "hook.*", Treatment: Refused, Why: "hooks registered through configuration (hook.<name>.command and its companions), under every setting"},
	{Key: "trace2.*", Treatment: Refused, Why: "selects a trace output"},
}

// unusedKeys are keys that name a program for a git command this delta does not run, and that
// therefore need no treatment. The table check lists them, so that a key it finds is either in the
// table or here, with the reason.
var unusedKeys = []KeyRule{
	{Key: "browser.<x>.cmd", Why: "git web--browse"},
	{Key: "browser.<x>.path", Why: "git web--browse"},
	{Key: "difftool.<x>.cmd", Why: "git difftool"},
	{Key: "difftool.<x>.path", Why: "git difftool"},
	{Key: "diff.tool", Why: "git difftool"},
	{Key: "diff.guitool", Why: "git difftool"},
	{Key: "mergetool.<x>.cmd", Why: "git mergetool"},
	{Key: "mergetool.<x>.path", Why: "git mergetool"},
	{Key: "merge.tool", Why: "git mergetool"},
	{Key: "merge.guitool", Why: "git mergetool"},
	{Key: "guitool.<x>.cmd", Why: "git gui"},
	{Key: "man.<x>.cmd", Why: "git help"},
	{Key: "man.<x>.path", Why: "git help"},
	{Key: "sendemail.cccmd", Why: "git send-email"},
	{Key: "sendemail.tocmd", Why: "git send-email"},
	{Key: "completion.commands", Why: "shell completion"},
	{Key: "column.clean", Why: "git clean"},
	{Key: "color.pager", Why: "whether the pager is coloured"},
	{Key: "merge.<x>.driver", Why: "git merge"},
	{Key: "gitweb.description", Why: "gitweb"},
	{Key: "alias.<x>.command", Why: "runs only when the alias is named as a git command, which this delta never does"},
	{Key: "trailer.<x>.cmd", Why: "git interpret-trailers and commit --trailer, which this delta does not run"},
	{Key: "trailer.<x>.command", Why: "git interpret-trailers and commit --trailer, which this delta does not run"},
}

// KeyTable returns a copy of the table of keys.
func KeyTable() []KeyRule { return append([]KeyRule(nil), keyTable...) }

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
	return kfirst != klast && rule[first+1:last] == lower[kfirst+1:klast]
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

// overrides is the explicit configuration the runner passes, from the table.
func overrides(hooksDir string) [][2]string {
	var out [][2]string
	for _, r := range keyTable {
		if r.Treatment != Overridden || r.Via != "" {
			continue
		}
		v := r.Value
		if v == hooksDirValue {
			v = hooksDir
		}
		out = append(out, [2]string{r.Key, v})
	}
	return out
}
