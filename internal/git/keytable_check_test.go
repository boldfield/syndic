package git

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// This file checks the table of keys against each git version of the supported range (v14 section
// 8, "The table of keys"). Every key git documents is either in the table or below, with the reason
// it needs no treatment: it runs no program, selects no host, and adds no effect to a command the
// delta uses. A key that is neither fails the check until someone classifies it.

// Why a key needs no treatment.
const (
	notRun      = "read only by a git command the delta never runs"
	cosmetic    = "changes only how output is formatted or shown"
	storage     = "tunes performance, storage, locking or the index's format; runs no program, selects no host, adds no effect"
	noMaint     = "read only by gc, repack or maintenance, which never run (gc.auto, maintenance.auto)"
	checkOnly   = "checks or limits what git accepts; runs no program and adds no effect"
	identity    = "identity or message text; runs no program"
	layout      = "the repository's format, layout or platform, which it already has"
	conversion  = "line-ending, encoding or attribute rules, applied by git itself with no program"
	server      = "read by the serving side (upload-pack, receive-pack), from the remote repository's own configuration"
	verifyOff   = "used only to verify a signature, which never happens (log.showSignature)"
	authorized  = "configures a program this delta authorizes, which the table holds"
	protected   = "read only from the system and user configuration, which the operation's file replaces without it"
	noProxy     = "applies only to a proxy, and there is none (http.proxy, remote.<x>.proxy)"
	connection  = "tunes the connection to, or authentication with, the host the URL names; selects no other host and runs no program"
	urlScoped   = "the URL-scoped forms of the keys of the section; the table holds by name each one it treats"
	includes    = "an include: its file is captured and hashed, and refused inside the work tree; onbranch is refused (CheckConfiguration)"
	noSubmodule = "used only inside a submodule or by git submodule, and no submodule is entered"
	ignoreRules = "which paths git ignores or checks out, read from files; runs no program"
	noAlias     = "aliases run only when named as a command, and the runner names only git's own commands"
	advertised  = "used only for a promisor remote accepted from a server's advertisement, and none is accepted (promisor.acceptFromServer, promisor.acceptFromServerUrl)"
)

// sectionsOfNoUse are sections whose every key is read only by commands the delta never runs, or
// tunes only what the table leaves alone. The check takes them whole.
var sectionsOfNoUse = map[string]string{
	"advice": cosmetic, "alias": noAlias, "am": notRun, "apply": notRun, "attr": conversion,
	"bitmappseudomerge": noMaint, "blame": notRun, "browser": notRun, "bundle": "a bundle list, read only from a bundle URI (fetch.bundleURI, refused; transfer.bundleURI, clone only)",
	"checkout": notRun, "clean": notRun, "clone": notRun, "color": cosmetic, "column": cosmetic,
	"commitgraph": storage, "completion": notRun, "credentialcache": authorized, "credentialstore": authorized,
	"difftool": notRun, "extensions": layout, "fastimport": notRun, "feature": storage, "format": notRun,
	"fsck": checkOnly, "fsmonitor": "settings of the filesystem monitor daemon, which is off (core.fsmonitor)",
	"gitcvs": notRun, "gitweb": notRun, "grep": notRun, "gui": notRun, "guitool": notRun,
	"hasconfig:remote": includes, "help": notRun, "i18n": identity, "imap": notRun, "init": notRun,
	"instaweb": notRun, "interactive": notRun, "lsrefs": server, "mailinfo": notRun, "mailmap": cosmetic,
	"man": notRun, "merge": notRun, "mergetool": notRun, "pretty": cosmetic, "pull": notRun,
	"rebase": notRun, "receive": server, "reftable": storage, "repack": noMaint, "replay": notRun,
	"rerere": notRun, "revert": notRun, "safe": checkOnly, "sendemail": notRun, "showbranch": notRun,
	"sideband": cosmetic, "sparse": ignoreRules, "splitindex": storage, "stash": notRun, "tag": notRun,
	"tar": notRun, "trace2": protected, "trailer": notRun, "uploadarchive": server, "uploadpackfilter": server,
	"versionsort": cosmetic, "web": notRun, "worktree": notRun,
}

// keyedSections are the sections the delta's commands read, or that run programs or reach hosts.
// Each of their keys is classified by name: none may be taken whole.
var keyedSections = []string{
	"add", "author", "branch", "commit", "committer", "core", "credential", "diff", "fetch", "filter",
	"gc", "gpg", "hook", "http", "include", "includeif", "index", "log", "maintenance", "notes", "pack",
	"pager", "promisor", "protocol", "push", "remote", "remotes", "sequence", "ssh", "status",
	"submodule", "transfer", "uploadpack", "url", "user",
}

// noTreatment classifies, by name, the keys of the keyed sections that the table does not hold.
var noTreatment = map[string]string{
	"add.ignoreerrors": "whether git add stops at a file it cannot add; runs no program", "add.interactive.usebuiltin": notRun,
	"author.email": identity, "author.name": identity, "committer.email": identity, "committer.name": identity,
	"user.email": identity, "user.name": identity, "user.useconfigonly": identity, "user.signingkey": authorized,

	"branch.<x>.deletemerged": notRun, "branch.<x>.description": notRun, "branch.<x>.mergeoptions": notRun,
	"branch.<x>.rebase": notRun, "branch.autosetupmerge": notRun, "branch.autosetuprebase": notRun, "branch.sort": notRun,

	"commit.cleanup": identity, "commit.gpgsign": authorized, "commit.status": identity, "commit.template": identity,
	"commit.verbose": identity,

	"core.abbrev": cosmetic, "core.alternaterefsprefixes": storage, "core.autocrlf": conversion, "core.bare": layout,
	"core.bigfilethreshold": storage, "core.checkroundtripencoding": conversion, "core.checkstat": storage,
	"core.commentchar": identity, "core.commentstring": identity, "core.commitgraph": storage,
	"core.compression": storage, "core.configlocktimeout": storage, "core.createobject": storage,
	"core.deltabasecachelimit": storage, "core.eol": conversion, "core.excludesfile": ignoreRules,
	"core.filemode": layout, "core.filesreflocktimeout": storage, "core.fsync": storage, "core.fsyncmethod": storage,
	"core.fsyncobjectfiles": storage, "core.hidedotfiles": layout, "core.ignorecase": layout, "core.ignorestat": storage,
	"core.lockfilepid": storage, "core.logallrefupdates": storage, "core.loosecompression": storage,
	"core.maxtreedepth": checkOnly, "core.multipackindex": storage, "core.notesref": cosmetic,
	"core.packedgitlimit": storage, "core.packedgitwindowsize": storage, "core.packedrefstimeout": storage,
	"core.precomposeunicode": layout, "core.prefersymlinkrefs": layout, "core.preloadindex": storage,
	"core.protecthfs": checkOnly, "core.protectntfs": checkOnly, "core.quotepath": cosmetic,
	"core.repositoryformatversion": layout, "core.restrictinheritedhandles": layout, "core.safecrlf": conversion,
	"core.sharedrepository": storage, "core.sparsecheckout": ignoreRules, "core.sparsecheckoutcone": ignoreRules,
	"core.splitindex": storage, "core.symlinks": layout, "core.trustctime": storage, "core.unsetenvvars": layout,
	"core.untrackedcache": storage, "core.warnambiguousrefs": cosmetic, "core.whitespace": cosmetic,
	"core.worktree": layout,

	"credential.<x>.*": urlScoped, "credential.interactive": connection, "credential.protectprotocol": checkOnly,
	"credential.sanitizeprompt": checkOnly, "credential.usehttppath": connection, "credential.username": connection,

	"diff.<x>.binary": cosmetic, "diff.<x>.trustexitcode": "the exit code of an external diff program, which never runs (--no-ext-diff)",
	"diff.<x>.wordregex": cosmetic, "diff.<x>.xfuncname": cosmetic, "diff.algorithm": cosmetic,
	"diff.autorefreshindex": storage, "diff.colormoved": cosmetic, "diff.colormovedws": cosmetic, "diff.context": cosmetic,
	"diff.dirstat": cosmetic, "diff.dstprefix": cosmetic, "diff.guitool": notRun, "diff.indentheuristic": cosmetic,
	"diff.interhunkcontext": cosmetic, "diff.mnemonicprefix": cosmetic, "diff.noprefix": cosmetic,
	"diff.orderfile": cosmetic, "diff.relative": cosmetic, "diff.renamelimit": cosmetic, "diff.renames": cosmetic,
	"diff.srcprefix": cosmetic, "diff.statgraphwidth": cosmetic, "diff.statnamewidth": cosmetic,
	"diff.suppressblankempty": cosmetic, "diff.tool": notRun,
	"diff.trustexitcode": "the exit code of an external diff program, which never runs (--no-ext-diff)",
	"diff.wordregex":     cosmetic, "diff.wserrorhighlight": cosmetic,

	"fetch.bundlecreationtoken": "a record of the bundles fetched from fetch.bundleURI, which is refused",
	"fetch.fsck.<x>":            checkOnly, "fetch.fsck.skiplist": checkOnly, "fetch.fsckobjects": checkOnly,
	"fetch.negotiationalgorithm": connection, "fetch.output": cosmetic, "fetch.parallel": storage,
	"fetch.showforcedupdates": cosmetic, "fetch.unpacklimit": storage,

	"gc.<x>.reflogexpire": noMaint, "gc.<x>.reflogexpireunreachable": noMaint, "gc.aggressivedepth": noMaint,
	"gc.aggressivewindow": noMaint, "gc.autodetach": noMaint, "gc.autopacklimit": noMaint,
	"gc.bigpackthreshold": noMaint, "gc.cruftpacks": noMaint, "gc.logexpiry": noMaint, "gc.maxcruftsize": noMaint,
	"gc.packrefs": noMaint, "gc.pruneexpire": noMaint, "gc.recentobjectshook": noMaint, "gc.reflogexpire": noMaint,
	"gc.reflogexpireunreachable": noMaint, "gc.repackfilter": noMaint, "gc.repackfilterto": noMaint,
	"gc.rerereresolved": noMaint, "gc.rerereunresolved": noMaint, "gc.worktreepruneexpire": noMaint,
	"maintenance.<x>.enabled": noMaint, "maintenance.<x>.schedule": noMaint, "maintenance.autodetach": noMaint,
	"maintenance.commit-graph.auto": noMaint, "maintenance.geometric-repack.auto": noMaint,
	"maintenance.geometric-repack.splitfactor": noMaint, "maintenance.incremental-repack.auto": noMaint,
	"maintenance.loose-objects.auto": noMaint, "maintenance.loose-objects.batchsize": noMaint,
	"maintenance.reflog-expire.auto": noMaint, "maintenance.rerere-gc.auto": noMaint, "maintenance.strategy": noMaint,
	"maintenance.worktree-prune.auto": noMaint,

	"gpg.format": authorized, "gpg.mintrustlevel": verifyOff, "gpg.ssh.allowedsignersfile": verifyOff,
	"gpg.ssh.revocationfile": verifyOff, "ssh.variant": authorized,

	"http.<x>.*": urlScoped, "http.delegation": connection, "http.emptyauth": connection,
	"http.keepalivecount": connection, "http.keepaliveidle": connection, "http.keepaliveinterval": connection,
	"http.lowspeedlimit": connection, "http.lowspeedtime": connection, "http.maxrequests": connection,
	"http.maxretries": connection, "http.maxretrytime": connection, "http.minsessions": connection,
	"http.noepsv": connection, "http.pinnedpubkey": connection, "http.postbuffer": connection,
	"http.proactiveauth": connection, "http.proxyauthmethod": noProxy, "http.proxysslcainfo": noProxy,
	"http.proxysslcert": noProxy, "http.proxysslcertpasswordprotected": noProxy, "http.proxysslkey": noProxy,
	"http.retryafter": connection, "http.schannelcheckrevoke": connection, "http.schannelusesslcainfo": connection,
	"http.sslbackend": connection, "http.sslcainfo": connection, "http.sslcapath": connection, "http.sslcert": connection,
	"http.sslcertpasswordprotected": connection, "http.sslcerttype": connection, "http.sslcipherlist": connection,
	"http.sslkey": connection, "http.sslkeytype": connection, "http.ssltry": connection, "http.sslverify": connection,
	"http.sslversion": connection, "http.useragent": connection, "http.version": connection,

	"include.path": includes, "includeif.<x>.path": includes,

	"index.maxpathlen": checkOnly, "index.recordendofindexentries": storage, "index.recordoffsettable": storage,
	"index.skiphash": storage, "index.sparse": storage, "index.threads": storage, "index.version": storage,

	"log.abbrevcommit": cosmetic, "log.date": cosmetic, "log.decorate": cosmetic, "log.diffmerges": cosmetic,
	"log.excludedecoration": cosmetic, "log.follow": cosmetic, "log.graphcolors": cosmetic, "log.graphindent": cosmetic,
	"log.initialdecorationset": cosmetic, "log.mailmap": cosmetic, "log.showroot": cosmetic,

	"notes.<x>.mergestrategy": notRun, "notes.displayref": cosmetic, "notes.mergestrategy": notRun,
	"notes.rewrite.<x>": notRun, "notes.rewritemode": notRun, "notes.rewriteref": notRun,

	"pack.allowpackreuse": storage, "pack.compression": storage, "pack.deltacachelimit": storage,
	"pack.deltacachesize": storage, "pack.depth": storage, "pack.indexversion": storage, "pack.island": storage,
	"pack.islandcore": storage, "pack.packsizelimit": storage, "pack.preferbitmaptips": storage,
	"pack.readreverseindex": storage, "pack.threads": storage, "pack.usebitmapboundarytraversal": storage,
	"pack.usebitmaps": storage, "pack.usepathwalk": storage, "pack.usesparse": storage, "pack.window": storage,
	"pack.windowmemory": storage, "pack.writebitmaphashcache": storage, "pack.writebitmaplookuptable": storage,
	"pack.writereverseindex": storage,

	"promisor.advertise": server, "promisor.checkfields": advertised, "promisor.quiet": cosmetic,
	"promisor.sendfields": server, "promisor.storefields": advertised,

	"protocol.version": connection,

	"push.usebitmaps": storage, "push.useforceifincludes": "used only by a forced push with a lease, which the delta never makes",

	"remote.<x>.advertisedas": advertised, "remote.<x>.negotiationinclude": connection,
	"remote.<x>.negotiationrestrict": connection, "remote.<x>.proxyauthmethod": noProxy,
	"remote.<x>.skipdefaultupdate": "used only by a fetch of every remote, and the runner names one (Command.args)",
	"remote.<x>.skipfetchall":      "used only by a fetch of every remote, and the runner names one (Command.args)",

	"status.aheadbehind": cosmetic, "status.branch": cosmetic, "status.comparebranches": cosmetic,
	"status.displaycommentprefix": cosmetic, "status.relativepaths": cosmetic, "status.renamelimit": cosmetic,
	"status.renames": cosmetic, "status.short": cosmetic, "status.showstash": cosmetic,
	"status.showuntrackedfiles": cosmetic,

	"submodule.<x>.active": noSubmodule, "submodule.<x>.branch": noSubmodule, "submodule.<x>.gitdir": noSubmodule,
	"submodule.<x>.update": noSubmodule, "submodule.<x>.url": noSubmodule, "submodule.active": noSubmodule,
	"submodule.alternateerrorstrategy": noSubmodule, "submodule.alternatelocation": noSubmodule,
	"submodule.fetchjobs": noSubmodule, "submodule.propagatebranches": noSubmodule,

	"transfer.advertiseobjectinfo": server, "transfer.advertisesid": connection, "transfer.bundleuri": notRun,
	"transfer.credentialsinurl": checkOnly, "transfer.fsckobjects": checkOnly, "transfer.hiderefs": server,
	"transfer.unpacklimit": storage,

	"uploadpack.allowanysha1inwant": server, "uploadpack.allowfilter": server, "uploadpack.allowreachablesha1inwant": server,
	"uploadpack.allowrefinwant": server, "uploadpack.allowtipsha1inwant": server, "uploadpack.hiderefs": server,
	"uploadpack.keepalive":       server,
	"uploadpack.packobjectshook": "read only from protected configuration (system, user, command line): the engine writes all three, without it",
}

// classified reports whether a documented key is in the table, or classified as needing no
// treatment.
func classified(key string) (inTable, noUse bool) {
	if _, ok := ruleFor(key); ok {
		return true, false
	}
	if _, ok := noTreatment[key]; ok {
		return false, true
	}
	section, _, _ := strings.Cut(key, ".")
	_, ok := sectionsOfNoUse[section]
	return false, ok
}

// recordedKey is one line of testdata/config-keys.tsv.
type recordedKey struct {
	key         string
	first, last Version
}

// recordedKeys reads testdata/config-keys.tsv: the keys, and the releases they were read from.
func recordedKeys(t *testing.T) ([]recordedKey, []Version) {
	t.Helper()
	fh, err := os.Open(filepath.Join("testdata", "config-keys.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fh.Close() }()
	var keys []recordedKey
	var releases []Version
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, "# releases: "); ok {
			for _, v := range strings.Fields(rest) {
				releases = append(releases, mustParseVersion(v))
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			t.Fatalf("malformed line %q", line)
		}
		keys = append(keys, recordedKey{key: f[0], first: mustParseVersion(f[1]), last: mustParseVersion(f[2])})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return keys, releases
}

func TestRecordedKeysSpanTheSupportedRange(t *testing.T) {
	keys, releases := recordedKeys(t)
	if len(releases) == 0 || len(keys) == 0 {
		t.Fatal("no recorded releases or keys")
	}
	if releases[0] != Minimum() || releases[len(releases)-1] != NewestChecked() {
		t.Errorf("recorded releases run from %v to %v; the supported range is %v to %v",
			releases[0], releases[len(releases)-1], Minimum(), NewestChecked())
	}
	// Every minor release of the range is recorded.
	minors := map[[2]int]bool{}
	for _, v := range releases {
		minors[[2]int{v.Major, v.Minor}] = true
	}
	for m := Minimum().Minor; m <= NewestChecked().Minor; m++ {
		if !minors[[2]int{Minimum().Major, m}] {
			t.Errorf("no release %d.%d is recorded", Minimum().Major, m)
		}
	}
}

func TestEveryKeyOfTheSupportedRangeIsClassified(t *testing.T) {
	keys, _ := recordedKeys(t)
	for _, k := range keys {
		inTable, noUse := classified(k.key)
		if !inTable && !noUse {
			t.Errorf("git %v to %v documents %q, which is neither in the table nor classified as needing no treatment", k.first, k.last, k.key)
		}
	}
}

var placeholder = regexp.MustCompile(`<[^>]*>`)

// documentedKeysOf lists the configuration keys a git binary documents (`git help --config`),
// spelled as the recorded ones are.
func documentedKeysOf(t *testing.T, bin string) []string {
	t.Helper()
	home := isolate(t)
	cmd := exec.Command(bin, "help", "--config")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git help --config: %v", err)
	}
	var keys []string
	for _, line := range strings.Split(string(out), "\n") {
		for _, k := range strings.Split(strings.TrimSpace(line), ", ") {
			if k != "" && strings.Contains(k, ".") && !strings.Contains(k, " ") {
				keys = append(keys, strings.ToLower(placeholder.ReplaceAllString(k, "<x>")))
			}
		}
	}
	if len(keys) == 0 {
		t.Fatalf("git help --config listed no keys:\n%s", out)
	}
	return keys
}

// expanded are the sections whose keys `git help --config` lists one by one where the
// documentation names a placeholder (advice, colour slots, fsck message ids).
var expanded = []string{"advice.", "color.", "fsck.", "receive.fsck."}

func TestEveryKeyOfTheRunningGitIsClassified(t *testing.T) {
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	keys := documentedKeysOf(t, bin)
	for _, k := range keys {
		inTable, noUse := classified(k)
		if !inTable && !noUse {
			t.Errorf("%s documents %q, which is neither in the table nor classified as needing no treatment", bin, k)
		}
	}

	// A git of the range documents what was recorded for its release.
	out, err := exec.Command(bin, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParseVersion(string(out))
	if err != nil || v.Compare(Minimum()) < 0 || v.Compare(NewestChecked()) > 0 {
		t.Logf("%s is %s, outside the supported range: its keys are classified, and not compared with the record", bin, strings.TrimSpace(string(out)))
		return
	}
	recorded, _ := recordedKeys(t)
	at := map[string]bool{}
	for _, r := range recorded {
		if r.first.Compare(v) <= 0 && v.Compare(r.last) <= 0 {
			at[r.key] = true
		}
	}
	for _, k := range keys {
		isExpanded := false
		for _, p := range expanded {
			isExpanded = isExpanded || strings.HasPrefix(k, p)
		}
		if !isExpanded && !at[k] {
			t.Errorf("git %v documents %q, which the record does not hold for that release", v, k)
		}
	}
}

func TestSectionsTakenWholeAreNotOnesTheDeltaReads(t *testing.T) {
	for _, s := range keyedSections {
		if _, ok := sectionsOfNoUse[s]; ok {
			t.Errorf("section %q is taken whole, but the delta's commands read it", s)
		}
	}
	// A classification by name of a key the table holds would hide the table's treatment.
	for k := range noTreatment {
		if r, ok := ruleFor(k); ok {
			t.Errorf("%q is classified as needing no treatment and is in the table as %q", k, r.Key)
		}
		section, _, _ := strings.Cut(k, ".")
		if !strings.Contains(strings.Join(keyedSections, " ")+" ", section+" ") {
			t.Errorf("%q is classified by name, but its section is not one of keyedSections", k)
		}
	}
}

// undocumentedRows are table rows that the configuration documentation does not list, with where
// git documents them.
var undocumentedRows = map[string]string{
	"filter.<x>.process":  "gitattributes(5), Long Running Filter Process",
	"filter.<x>.required": "gitattributes(5), filter",
	"protocol.ext.allow":  "an instance of protocol.<name>.allow",
	"protocol.fd.allow":   "an instance of protocol.<name>.allow",
	"gc.writecommitgraph": "git-gc(1), CONFIGURATION, which includes gc.writeCommitGraph",
}

func TestEveryRowOfTheTableIsAKeyGitDocuments(t *testing.T) {
	recorded, _ := recordedKeys(t)
	for _, r := range keyTable {
		if _, ok := undocumentedRows[strings.ToLower(r.Key)]; ok {
			continue
		}
		documented := map[string]bool{}
		for _, k := range recorded {
			documented[k.key] = true
		}
		found := false
		for _, k := range recorded {
			if keyMatches(r.Key, k.key) {
				found = true
				break
			}
		}
		// The URL-scoped form of a key: "<section>.<url>.*" with "<section>.<variable>".
		if section, sub, variable := splitRuleKey(strings.ToLower(r.Key)); sub == "<x>" && documented[section+".<x>.*"] && documented[section+"."+variable] {
			found = true
		}
		if !found {
			t.Errorf("table row %q matches no key the supported range documents", r.Key)
		}
	}
}
