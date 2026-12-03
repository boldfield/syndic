package git

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The table check classifies every key of git's documentation, so that a key a newer git adds
// fails until someone decides what it does. A key is in the table, in unusedKeys, in a section of
// inertSections, or in inertKeys; a section that is in none of the first three is accounted key by
// key through inertKeys.

// inertSections are sections none of whose keys runs a program, selects a host or adds an effect
// to a command this delta uses, with the reason. The suffix check (programVariables) still looks
// inside them.
var inertSections = map[string]string{
	"add": "git add interactive options", "advice": "hints", "alias": "aliases, which this delta never names as a command",
	"am": "git am", "apply": "git apply", "author": "identity, carried", "blame": "git blame", "branch": "git branch",
	"browser": "git web--browse", "bundle": "bundle URIs, which a clone uses", "checkout": "git checkout", "clean": "git clean",
	"clone": "git clone", "color": "colours", "column": "column output", "commit": "the message, cleanup and signing request, carried",
	"commitgraph": "commit-graph reads", "committer": "identity, carried", "completion": "shell completion",
	"credentialcache": "the cache helper's options", "credentialstore": "the store helper's options",
	"difftool": "git difftool", "extensions": "repository format", "fastimport": "git fast-import", "feature": "bundles of other keys",
	"format": "git format-patch", "fsck": "git fsck", "fsmonitor": "the filesystem monitor, which is off", "gitcvs": "git cvsserver",
	"gitweb": "gitweb", "grep": "git grep", "gui": "git gui", "guitool": "git gui", "help": "git help", "i18n": "encodings",
	"imap": "git imap-send", "include": "included files, which the capture follows and checks", "includeif": "included files, which the capture follows and checks",
	"index": "index format", "init": "git init", "instaweb": "git instaweb", "interactive": "interactive commands",
	"lsrefs": "server side", "mailinfo": "git mailinfo", "mailmap": "git mailmap", "man": "git help", "merge": "git merge",
	"mergetool": "git mergetool", "notes": "git notes", "pack": "packing", "pager": "the pager, which is off", "pretty": "log formats",
	"pull": "git pull", "rebase": "git rebase", "receive": "read from the receiving repository's own configuration",
	"remotes": "legacy remote files", "repack": "git repack", "rerere": "git rerere", "revert": "git revert",
	"safe": "ownership checks", "sendemail": "git send-email", "sequence": "the sequence editor, which is overridden",
	"showbranch": "git show-branch", "sparse": "sparse checkout", "splitindex": "index format", "ssh": "the SSH variant, carried",
	"stash": "git stash", "status": "git status output", "submodule": "submodules, which are never entered",
	"tag": "git tag", "tar": "git archive", "trace2": "refused as a section", "uploadarchive": "server side",
	"uploadpack":       "read from the serving repository's own configuration; the one program key is refused",
	"uploadpackfilter": "server side", "user": "identity and signing key, carried", "versionsort": "tag sorting",
	"web": "git web--browse", "worktree": "git worktree", "hook": "refused as a section",
}

// accountedSections are the sections whose every key is classified one by one.
var accountedSections = []string{"core", "http", "remote", "push", "fetch", "credential", "gpg", "protocol", "url", "transfer", "diff", "filter", "log", "gc", "maintenance"}

// inertKeys are the keys of the accounted sections that neither run a program, select a host nor
// add an effect to a command this delta uses, grouped by the reason.
var inertKeys = []struct {
	reason string
	keys   []string
}{
	{"repository layout and performance, which the commands of this delta do not turn into an effect", []string{
		"core.abbrev", "core.alternaterefsprefixes", "core.bare", "core.bigfilethreshold", "core.checkroundtripencoding",
		"core.checkstat", "core.commentchar", "core.commitgraph", "core.compression", "core.createobject",
		"core.deltabasecachelimit", "core.filemode", "core.filesreflocktimeout", "core.fsmonitorhookversion",
		"core.fsync", "core.fsyncmethod", "core.fsyncobjectfiles", "core.hidedotfiles", "core.ignorecase", "core.ignorestat",
		"core.logallrefupdates", "core.loosecompression", "core.multipackindex", "core.notesref", "core.packedgitlimit",
		"core.packedgitwindowsize", "core.packedrefstimeout", "core.precomposeunicode", "core.prefersymlinkrefs",
		"core.preloadindex", "core.protecthfs", "core.protectntfs", "core.quotepath", "core.repositoryformatversion",
		"core.restrictinheritedhandles", "core.sharedrepository", "core.sparsecheckout", "core.sparsecheckoutcone",
		"core.splitindex", "core.symlinks", "core.trustctime", "core.unsetenvvars", "core.untrackedcache",
		"core.warnambiguousrefs", "core.worktree", "core.excludesfile",
	}},
	{"line-ending and whitespace settings, which the operation's configuration file carries", []string{
		"core.autocrlf", "core.eol", "core.safecrlf", "core.whitespace",
	}},
	{"credential options that select no program and no host", []string{
		"credential.<x>.*", "credential.protectprotocol", "credential.sanitizeprompt", "credential.usehttppath", "credential.username",
	}},
	{"diff presentation", []string{
		"diff.<x>.binary", "diff.<x>.wordregex", "diff.<x>.xfuncname", "diff.algorithm", "diff.autorefreshindex",
		"diff.colormoved", "diff.colormovedws", "diff.context", "diff.dirstat", "diff.ignoresubmodules",
		"diff.indentheuristic", "diff.interhunkcontext", "diff.mnemonicprefix", "diff.noprefix", "diff.orderfile",
		"diff.relative", "diff.renamelimit", "diff.renames", "diff.statgraphwidth", "diff.submodule",
		"diff.suppressblankempty", "diff.wordregex", "diff.wserrorhighlight",
	}},
	{"fetch tuning and checks", []string{
		"fetch.fsck.<x>", "fetch.fsck.skiplist", "fetch.fsckobjects", "fetch.negotiationalgorithm", "fetch.output",
		"fetch.parallel", "fetch.showforcedupdates", "fetch.unpacklimit",
	}},
	{"automatic maintenance, which gc.auto, maintenance.auto and receive.autogc turn off", []string{
		"gc.<x>.reflogexpire", "gc.<x>.reflogexpireunreachable", "gc.aggressivedepth", "gc.aggressivewindow", "gc.autodetach",
		"gc.autopacklimit", "gc.bigpackthreshold", "gc.cruftpacks", "gc.logexpiry", "gc.packrefs", "gc.pruneexpire",
		"gc.reflogexpire", "gc.reflogexpireunreachable", "gc.rerereresolved", "gc.rerereunresolved", "gc.worktreepruneexpire",
		"maintenance.<x>.enabled", "maintenance.<x>.schedule", "maintenance.commit-graph.auto",
		"maintenance.incremental-repack.auto", "maintenance.loose-objects.auto", "maintenance.strategy",
	}},
	{"signing options, carried, and verification, which is off", []string{
		"gpg.format", "gpg.mintrustlevel", "gpg.ssh.allowedsignersfile", "gpg.ssh.revocationfile",
	}},
	{"HTTP transport tuning, TLS and cookies, which neither run a program nor select a host", []string{
		"http.<x>.*", "http.cookiefile", "http.delegation", "http.emptyauth", "http.followredirects", "http.lowspeedlimit",
		"http.lowspeedtime", "http.maxrequests", "http.minsessions", "http.noepsv", "http.pinnedpubkey", "http.postbuffer",
		"http.proxyauthmethod", "http.proxysslcainfo", "http.proxysslcert", "http.proxysslcertpasswordprotected",
		"http.proxysslkey", "http.savecookies", "http.schannelcheckrevoke", "http.schannelusesslcainfo", "http.sslbackend",
		"http.sslcainfo", "http.sslcapath", "http.sslcert", "http.sslcertpasswordprotected", "http.sslcipherlist",
		"http.sslkey", "http.ssltry", "http.sslverify", "http.sslversion", "http.useragent", "http.version",
	}},
	{"log presentation", []string{
		"log.abbrevcommit", "log.date", "log.decorate", "log.diffmerges", "log.excludedecoration", "log.follow",
		"log.graphcolors", "log.initialdecorationset", "log.mailmap", "log.showroot",
	}},
	{"protocol version, which git negotiates", []string{"protocol.version"}},
	{"the refspec of a push is always named, and the remote of a push is named", []string{
		"push.default", "push.usebitmaps", "push.useforceifincludes", "remote.pushdefault",
	}},
	{"remote options of commands this delta does not run, or that select no host", []string{
		"remote.<x>.proxyauthmethod", "remote.<x>.skipdefaultupdate", "remote.<x>.skipfetchall",
	}},
	{"transfer checks and limits", []string{
		"transfer.advertisesid", "transfer.credentialsinurl", "transfer.fsckobjects", "transfer.hiderefs", "transfer.unpacklimit",
	}},
}

// classified reports whether a documented key is accounted for.
func classified(key string) (string, bool) {
	if _, ok := ruleFor(key); ok {
		return "table", true
	}
	for _, u := range unusedKeys {
		if keyMatches(u.Key, key) {
			return "unused", true
		}
	}
	section := key[:strings.Index(key, ".")]
	if _, ok := inertSections[section]; ok {
		return "inert section", true
	}
	for _, g := range inertKeys {
		for _, k := range g.keys {
			if keyMatches(k, key) {
				return "inert key", true
			}
		}
	}
	return "", false
}

// gitBinaries are the binaries the table is checked against: the git on the PATH, and every one
// named in SYNDIC_GIT_BINARIES (a path list), which is how the supported range is covered on a
// machine that has more than one.
func gitBinaries(t *testing.T) []string {
	t.Helper()
	var bins []string
	if p, err := exec.LookPath("git"); err == nil {
		bins = append(bins, p)
	}
	for _, p := range strings.Split(os.Getenv("SYNDIC_GIT_BINARIES"), string(os.PathListSeparator)) {
		if p != "" {
			bins = append(bins, p)
		}
	}
	if len(bins) == 0 {
		t.Skip("no git on PATH")
	}
	return bins
}

func TestEveryDocumentedKeyIsClassified(t *testing.T) {
	for _, bin := range gitBinaries(t) {
		t.Run(bin, func(t *testing.T) {
			keys := documentedKeysOf(t, bin)
			if len(keys) < 100 {
				t.Fatalf("only %d keys listed", len(keys))
			}
			for _, k := range keys {
				if _, ok := classified(k); ok {
					variable := k[strings.LastIndex(k, ".")+1:]
					_, inTable := ruleFor(k)
					_, section := inertSections[k[:strings.Index(k, ".")]]
					if programVariables[variable] && section && !inTable && !heldUnused(k) {
						t.Errorf("git documents %q, which names a program, in a section held as inert", k)
					}
					continue
				}
				t.Errorf("git documents %q, and neither the table, the unused list nor the inert lists hold it", k)
			}
		})
	}
}

func heldUnused(key string) bool {
	for _, u := range unusedKeys {
		if keyMatches(u.Key, key) {
			return true
		}
	}
	return false
}

func TestInertListsHoldNothingTheTableHolds(t *testing.T) {
	for _, g := range inertKeys {
		for _, k := range g.keys {
			if _, ok := ruleFor(k); ok {
				t.Errorf("%q is inert and in the table", k)
			}
			section := k[:strings.Index(k, ".")]
			found := false
			for _, s := range accountedSections {
				found = found || s == section
			}
			if !found {
				t.Errorf("%q is in a section that is not accounted key by key", k)
			}
		}
	}
}
