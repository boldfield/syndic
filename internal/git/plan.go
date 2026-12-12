package git

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// This file resolves the plan of v14 section 6, "The plan": where a fetch reads and where a push
// writes, from the captured configuration alone. It contacts nothing and starts no process.

// The refusals of resolving a plan, besides config_refused (CodeConfigRefused).
const (
	CodeNoRemote         Code = "no_remote"
	CodeMultiplePushURLs Code = "multiple_push_urls"
	CodeSplitEndpoints   Code = "split_endpoints"
	CodeMirrorRemote     Code = "mirror_remote"
)

// Endpoint is a remote URL as the configuration resolved it. The full form is for the process that
// contacts it; the form without user-info is the one for display and for the journal.
type Endpoint string

// WithUserInfo is the URL as the configuration resolved it. It is for starting a process and is
// never shown or recorded.
func (e Endpoint) WithUserInfo() string { return string(e) }

// WithoutUserInfo is the URL with the user-info part of a URL that has a scheme removed
// ("https://user:token@host/p" becomes "https://host/p"). The authority ends at the first "/", "?"
// or "#", and the user-info at the last "@" before it. A URL in the scp-like form
// ("git@host:path") or a path has no user-info part and is returned as it is.
func (e Endpoint) WithoutUserInfo() string {
	s := string(e)
	i := strings.Index(s, "://")
	if i <= 0 {
		return s
	}
	rest := s[i+3:]
	end := len(rest)
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		end = j
	}
	at := strings.LastIndex(rest[:end], "@")
	if at < 0 {
		return s
	}
	return s[:i+3] + rest[at+1:]
}

// String is the form without user-info, so that printing an Endpoint cannot show a credential.
func (e Endpoint) String() string { return e.WithoutUserInfo() }

// Plan is what a fetch or a push acts on (v14 section 6, "The plan").
type Plan struct {
	// Identity is the repository's identity: the absolute path of its git directory.
	Identity string
	// SourceBranch is the full name of the checked-out branch, and SourceTip the commit id at its
	// tip.
	SourceBranch string
	SourceTip    string
	// Remote is the branch's upstream remote, or the configured default when it has none.
	Remote string
	// FetchURL and PushURL are the remote's effective URLs after every rewrite. A plan has them
	// equal; they differ only in a SplitEndpointsError.
	FetchURL Endpoint
	PushURL  Endpoint
	// DestinationRef is the upstream's branch, or refs/heads/<same name> when there is none.
	DestinationRef string
	// HasUpstream is true when Remote and DestinationRef come from the branch's upstream.
	HasUpstream bool
}

// PushEvidence is what a push adds to its plan: the fetch it rests on, and the destination's
// commit id in that fetch or that the destination was absent. The caller supplies it.
type PushEvidence struct {
	// FetchNumber is the number of the completed fetch from the plan's endpoint.
	FetchNumber uint64
	// DestinationCommit is the destination's commit id in that fetch; empty when it was absent.
	DestinationCommit string
	// DestinationAbsent is true when that fetch did not advertise the destination.
	DestinationAbsent bool
}

// SplitEndpointsError is the refusal split_endpoints. Plan holds the two effective URLs, so that
// the operator can be shown (without user-info) why; it is not a plan to act on.
type SplitEndpointsError struct{ Plan Plan }

// Error implements error. The URLs are given without user-info.
func (e *SplitEndpointsError) Error() string {
	return string(CodeSplitEndpoints) + ": remote " + e.Plan.Remote + " fetches from " + e.Plan.FetchURL.WithoutUserInfo() +
		" and pushes to " + e.Plan.PushURL.WithoutUserInfo()
}

// ResolvePlan resolves the plan of the checked-out branch from the captured configuration, as git
// would read that configuration. The remote is the branch's upstream remote, else defaultRemote
// (git.remote). It refuses:
//   - no_remote: no remote is named, or the one named has no URL;
//   - mirror_remote: the remote is configured as a mirror;
//   - multiple_push_urls: git would push to more than one URL;
//   - split_endpoints: the effective fetch URL and push URL differ;
//   - config_refused: what CheckConfiguration refuses; a remote, branch or url entry git cannot
//     read, of any remote or branch (checkRemoteConfig); an upstream that names something that is
//     not a remote or a branch; and a resolved URL that the configuration would rewrite a second
//     time, that is also the name of a configured remote, or whose remote helper lies inside the
//     work tree outside .git/.
//
// A detached or unborn branch has no plan.
func (r *Runner) ResolvePlan(c *Captured, repo *Repository, state State, defaultRemote string) (Plan, error) {
	switch {
	case state.UnbornBranch:
		return Plan{}, &refusal{code: CodeUnbornBranch, msg: "the branch has no commit"}
	case state.Detached || state.Branch == "" || state.Tip == "":
		return Plan{}, errors.New("git: no branch is checked out, so there is no plan")
	}
	if err := r.CheckConfiguration(c); err != nil {
		return Plan{}, err
	}
	if err := checkRemoteConfig(c); err != nil {
		return Plan{}, err
	}
	p := Plan{
		Identity: repo.GitDir, SourceBranch: state.Branch, SourceTip: state.Tip,
		Remote: defaultRemote, DestinationRef: state.Branch,
	}
	if err := p.resolveUpstream(c); err != nil {
		return Plan{}, err
	}
	if p.Remote == "" {
		return Plan{}, &refusal{code: CodeNoRemote, msg: "the branch has no upstream and no remote is configured"}
	}
	if !validRemoteName(p.Remote) {
		return Plan{}, &refusal{code: CodeNoRemote, msg: fmt.Sprintf("%q is not the name of a remote", p.Remote)}
	}

	prefix := "remote." + p.Remote + "."
	urls, err := urlList(c, prefix+"url")
	if err != nil {
		return Plan{}, err
	}
	pushURLs, err := urlList(c, prefix+"pushurl")
	if err != nil {
		return Plan{}, err
	}
	if len(urls) == 0 {
		return Plan{}, &refusal{code: CodeNoRemote, msg: "remote " + p.Remote + " has no URL"}
	}
	mirror, err := boolValue(c, prefix+"mirror")
	if err != nil {
		return Plan{}, err
	}
	if mirror {
		return Plan{}, &refusal{code: CodeMirrorRemote, msg: "remote " + p.Remote + " is configured as a mirror"}
	}

	pushList := pushURLList(c, urls, pushURLs)
	if len(pushList) > 1 {
		return Plan{}, &refusal{code: CodeMultiplePushURLs, msg: "remote " + p.Remote + " has more than one push URL"}
	}
	if len(pushList) == 0 || pushList[0] == "" {
		return Plan{}, &refusal{code: CodeNoRemote, msg: "remote " + p.Remote + " has no push URL"}
	}
	// A fetch reads from the first url.
	fetchURL, _ := c.ResolvedURLRewrite(urls[0], false)
	if fetchURL == "" {
		return Plan{}, &refusal{code: CodeNoRemote, msg: "remote " + p.Remote + " has no URL"}
	}
	p.FetchURL, p.PushURL = Endpoint(fetchURL), Endpoint(pushList[0])
	if err := r.checkResolved(c, fetchURL, false); err != nil {
		return Plan{}, err
	}
	if err := r.checkResolved(c, pushList[0], true); err != nil {
		return Plan{}, err
	}
	if p.FetchURL != p.PushURL {
		return Plan{}, &SplitEndpointsError{Plan: p}
	}
	return p, nil
}

// resolveUpstream sets the remote and the destination from the branch's upstream, when it has one.
// As in git, a branch has an upstream when both branch.<name>.remote and branch.<name>.merge are
// set: the last remote value and the first merge value. A remote of "." is the repository itself,
// which is no remote to fetch from or push to, and is refused.
func (p *Plan) resolveUpstream(c *Captured) error {
	short := strings.TrimPrefix(p.SourceBranch, "refs/heads/")
	remoteKey, mergeKey := "branch."+short+".remote", "branch."+short+".merge"
	remotes, err := stringValues(c, remoteKey)
	if err != nil {
		return err
	}
	merges, err := stringValues(c, mergeKey)
	if err != nil {
		return err
	}
	if len(remotes) == 0 || len(merges) == 0 {
		return nil
	}
	remote, merge := remotes[len(remotes)-1], merges[0]
	switch {
	case remote == "" || remote == "." || !validRemoteName(remote):
		return &RefusedError{Code: CodeConfigRefused, Key: remoteKey}
	case !validBranchRef(merge):
		// Git would push a short or other name as written, to a ref the remote chooses; the
		// destination must be a branch the engine can name.
		return &RefusedError{Code: CodeConfigRefused, Key: mergeKey}
	}
	p.Remote, p.DestinationRef, p.HasUpstream = remote, merge, true
	return nil
}

// pushURLList is the list of URLs git pushes to, as remote.c builds it (alias_all_urls, then
// push_url_of_remote). The push list starts as the pushurl values, each rewritten in place by
// insteadOf. When there is no pushurl, each url that a pushInsteadOf matches adds its rewritten
// form to the push list, in url order; one that maps a url to itself still adds it, and one that
// maps a url to the empty string clears the list, as an empty pushurl does, after which later urls
// add to it again. A push list that is empty at the end falls back to the urls, rewritten by
// insteadOf: the pushInsteadOf that cleared it does not take the remote's URLs away.
func pushURLList(c *Captured, urls, pushURLs []string) []string {
	out := make([]string, 0, len(pushURLs))
	for _, u := range pushURLs {
		rewritten, _ := c.ResolvedURLRewrite(u, false)
		out = append(out, rewritten)
	}
	if len(pushURLs) == 0 {
		for _, u := range urls {
			rewritten, _, key := c.rewrite(u, true)
			if !strings.HasSuffix(key, ".pushinsteadof") {
				continue
			}
			if rewritten == "" {
				out = out[:0]
				continue
			}
			out = append(out, rewritten)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, u := range urls {
		rewritten, _ := c.ResolvedURLRewrite(u, false)
		out = append(out, rewritten)
	}
	return out
}

// checkResolved refuses, as config_refused, a resolved URL that git would not use as it is: one
// the configuration would rewrite again, one that is also the name of a configured remote, whose
// configuration git would read for it, and one whose remote helper lies inside the work tree
// outside .git/. It is the check the runner makes of the URL operand of a fetch or a push.
func (r *Runner) checkResolved(c *Captured, url string, push bool) error {
	if err := c.CheckResolvedURL(url, push); err != nil {
		return err
	}
	for _, e := range c.Entries {
		if sub, _, ok := splitKey(e.Key); ok && strings.HasPrefix(strings.ToLower(e.Key), "remote.") && sub == url {
			return &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
	}
	if p, refused := r.programInWorkTree(c, ProgramRemoteHelper, url); refused {
		return &RefusedError{Code: CodeConfigRefused, File: p}
	}
	return nil
}

// urlList is the list of a url or pushurl key. As in git 2.46 and later, the supported range, an
// empty value clears the list. A value git cannot read (written without "=") is config_refused.
func urlList(c *Captured, key string) ([]string, error) {
	var out []string
	for _, e := range c.Entries {
		if !sameKey(e.Key, key) {
			continue
		}
		if !e.HasValue {
			return nil, &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
		if e.Value == "" {
			out = nil
			continue
		}
		out = append(out, e.Value)
	}
	return out, nil
}

// stringValues are the values of a string key in the order git reads them. A value git cannot read
// (written without "=") is config_refused.
func stringValues(c *Captured, key string) ([]string, error) {
	var out []string
	for _, e := range c.Entries {
		if !sameKey(e.Key, key) {
			continue
		}
		if !e.HasValue {
			return nil, &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
		out = append(out, e.Value)
	}
	return out, nil
}

// boolValue is a boolean key at its last setting, false when it is not set. A value git would not
// accept as a boolean is config_refused: git stops on it.
func boolValue(c *Captured, key string) (bool, error) {
	on := false
	for _, e := range c.Entries {
		if !sameKey(e.Key, key) {
			continue
		}
		v, ok := parseGitBool(e)
		if !ok {
			return false, &RefusedError{Code: CodeConfigRefused, Key: e.Key, File: e.Origin}
		}
		on = v
	}
	return on, nil
}

// parseGitBool reads a boolean as git_config_bool does: a key written without "=" is true and an
// empty value false; "true", "yes" and "on", and "false", "no" and "off", in any case; otherwise an
// integer as strtoimax reads it with base 0 (decimal, 0x hexadecimal or 0 octal), with an optional
// unit k, m or g, that fits an int, true when it is not zero. ok is false for anything else.
func parseGitBool(e ConfigEntry) (value, ok bool) {
	if !e.HasValue {
		return true, true
	}
	v := e.Value
	switch strings.ToLower(v) {
	case "":
		return false, true
	case "true", "yes", "on":
		return true, true
	case "false", "no", "off":
		return false, true
	}
	n, ok := parseGitInt(v)
	return n != 0, ok
}

// parseGitInt reads an integer as git_parse_int does, in the newest checked version: the value with
// its unit must fit an int, from -2147483648 to 2147483647. Git 2.50 and later accept the minimum;
// the versions of the range before it refuse it, and an operation under one of those fails as git
// fails on that value.
func parseGitInt(v string) (int64, bool) {
	s := strings.TrimLeft(v, " \t\n\v\f\r")
	negative := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		negative = s[0] == '-'
		s = s[1:]
	}
	base := 10
	switch {
	case len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") && isDigitIn(s[2], 16):
		base, s = 16, s[2:]
	case len(s) > 0 && s[0] == '0':
		base = 8
	}
	digits := 0
	for digits < len(s) && isDigitIn(s[digits], base) {
		digits++
	}
	if digits == 0 {
		return 0, false
	}
	n, err := strconv.ParseUint(s[:digits], base, 64)
	if err != nil {
		return 0, false
	}
	var factor uint64
	switch strings.ToLower(s[digits:]) {
	case "":
		factor = 1
	case "k":
		factor = 1 << 10
	case "m":
		factor = 1 << 20
	case "g":
		factor = 1 << 30
	default:
		return 0, false
	}
	// The unit factors divide 2^31 exactly, so the magnitude's bound is an exact quotient.
	limit := uint64(math.MaxInt32) / factor
	if negative {
		limit = (uint64(math.MaxInt32) + 1) / factor
	}
	if n > limit {
		return 0, false
	}
	x := int64(n * factor)
	if negative {
		x = -x
	}
	return x, true
}

func isDigitIn(b byte, base int) bool {
	switch {
	case b >= '0' && b <= '7':
		return true
	case b == '8' || b == '9':
		return base >= 10
	case (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F'):
		return base == 16
	}
	return false
}

// sameKey compares keys as git does: the section and the variable without regard to case, the
// subsection exactly.
func sameKey(a, b string) bool {
	fa, la := strings.Index(a, "."), strings.LastIndex(a, ".")
	fb, lb := strings.Index(b, "."), strings.LastIndex(b, ".")
	if fa < 0 || fb < 0 {
		return strings.EqualFold(a, b)
	}
	if (fa == la) != (fb == lb) {
		return false
	}
	return strings.EqualFold(a[:fa], b[:fb]) && strings.EqualFold(a[la+1:], b[lb+1:]) && a[fa+1:la+1] == b[fb+1:lb+1]
}

// validRemoteName reports whether git accepts a name as a remote's: refs/remotes/<name>/test must
// be a valid ref name.
func validRemoteName(name string) bool {
	return name != "" && validRefName("refs/remotes/"+name+"/test")
}

// validBranchRef reports whether a name is a full branch name git check-ref-format accepts.
func validBranchRef(ref string) bool {
	return strings.HasPrefix(ref, "refs/heads/") && len(ref) > len("refs/heads/") && validRefName(ref)
}

// validRefName applies the rules of git check-ref-format to a full ref name, within the characters
// the engine passes as a ref (refPattern): no "..", no empty component, none beginning with "." or
// ending with ".lock", and no "." or "/" at the end.
func validRefName(ref string) bool {
	if !refPattern.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// planHashDomain separates the plan's hash from every other hash of the engine.
const planHashDomain = "syndic git plan v1"

// Hash is the plan's hash: SHA-256 over the plan's values, each named and length-prefixed. The
// URLs enter without user-info, as they are shown and journaled, so that the hash, which is shown
// too, says nothing of a credential.
func (p Plan) Hash() string { return p.hash(nil) }

// HashWithEvidence is the hash of a push's plan: the plan's values and the evidence fields. The
// evidence must name a fetch, and give either the destination's commit or that it was absent.
func (p Plan) HashWithEvidence(e PushEvidence) (string, error) {
	switch {
	case e.FetchNumber == 0:
		return "", errors.New("git: the push evidence names no fetch")
	case e.DestinationAbsent == (e.DestinationCommit != ""):
		return "", errors.New("git: the push evidence must give the destination's commit or that it was absent, and not both")
	}
	return p.hash(&e), nil
}

func (p Plan) hash(e *PushEvidence) string {
	h := sha256.New()
	field := func(name, value string) {
		_, _ = fmt.Fprintf(h, "%d:%s=%d:%s\n", len(name), name, len(value), value)
	}
	field("domain", planHashDomain)
	field("identity", p.Identity)
	field("source_branch", p.SourceBranch)
	field("source_tip", p.SourceTip)
	field("remote", p.Remote)
	field("fetch_url", p.FetchURL.WithoutUserInfo())
	field("push_url", p.PushURL.WithoutUserInfo())
	field("destination_ref", p.DestinationRef)
	field("has_upstream", strconv.FormatBool(p.HasUpstream))
	if e != nil {
		field("fetch_number", strconv.FormatUint(e.FetchNumber, 10))
		field("destination_commit", e.DestinationCommit)
		field("destination_absent", strconv.FormatBool(e.DestinationAbsent))
	}
	return hex.EncodeToString(h.Sum(nil))
}
