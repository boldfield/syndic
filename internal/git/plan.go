package git

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// This file resolves the plan of v14 section 6, "The plan": where a fetch reads and where a push
// writes, from the captured configuration alone. It contacts nothing and starts no process.

// The refusals of resolving a plan. config_refused is CodeConfigRefused.
const (
	CodeNoRemote          Code = "no_remote"
	CodeMultiplePushURLs  Code = "multiple_push_urls"
	CodeSplitEndpoints    Code = "split_endpoints"
	CodeMirrorRemote      Code = "mirror_remote"
	codePlanEvidenceInput Code = "bad_evidence"
)

// Endpoint is a remote URL. The full form is for the process that contacts it; the form without
// user-info is the one for display and for the journal.
type Endpoint string

// WithUserInfo is the URL as the configuration resolved it. It is for starting a process and is
// never shown or recorded.
func (e Endpoint) WithUserInfo() string { return string(e) }

// WithoutUserInfo is the URL with the user-info part of a URL that has a scheme removed
// ("https://user:token@host/p" becomes "https://host/p"). A URL in the scp-like form
// ("git@host:path") has no user-info part in the URL grammar and is returned as it is.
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

// Plan is what a fetch or a push acts on.
type Plan struct {
	// Identity is the repository's identity: the absolute path of its git directory.
	Identity string
	// SourceBranch is the full name of the checked-out branch, and SourceTip its commit id.
	SourceBranch string
	SourceTip    string
	// Remote is the branch's upstream remote, or the configured default.
	Remote string
	// FetchURL and PushURL are the effective URLs after every rewrite.
	FetchURL Endpoint
	PushURL  Endpoint
	// DestinationRef is the upstream's branch, or refs/heads/<same name>.
	DestinationRef string
	// HasUpstream is true when the branch has an upstream remote and branch of its own, so that
	// Remote and DestinationRef come from them.
	HasUpstream bool
}

// PushEvidence is what a push adds to the plan: the fetch it rests on, and the destination's
// commit id in that fetch, or that the destination was absent. The caller supplies it.
type PushEvidence struct {
	// FetchNumber is the number of the completed fetch from the plan's endpoint.
	FetchNumber uint64
	// DestinationCommit is the destination's commit id in that fetch; empty when absent.
	DestinationCommit string
	// DestinationAbsent is true when the destination was not advertised.
	DestinationAbsent bool
}

// ResolvePlan resolves the plan of the checked-out branch from the captured configuration. The
// remote is the branch's upstream remote, else defaultRemote. It refuses with no_remote,
// mirror_remote, multiple_push_urls, config_refused (a URL that the configuration would rewrite a
// second time) and split_endpoints. A detached or unborn branch has no plan.
func ResolvePlan(c *Captured, repo *Repository, state State, defaultRemote string) (Plan, error) {
	switch {
	case state.UnbornBranch:
		return Plan{}, &refusal{code: CodeUnbornBranch, msg: "the branch has no commit"}
	case state.Detached || state.Branch == "" || state.Tip == "":
		return Plan{}, errors.New("git: no branch is checked out, so there is no plan")
	}
	short := strings.TrimPrefix(state.Branch, "refs/heads/")
	p := Plan{Identity: repo.GitDir, SourceBranch: state.Branch, SourceTip: state.Tip}

	p.Remote = defaultRemote
	p.DestinationRef = state.Branch
	if remote := lastValue(c, "branch."+short+".remote"); remote != "" && remote != "." {
		p.Remote, p.HasUpstream = remote, true
		if merge := lastValue(c, "branch."+short+".merge"); strings.HasPrefix(merge, "refs/heads/") && refPattern.MatchString(merge) && !strings.Contains(merge, "..") {
			p.DestinationRef = merge
		}
	}
	prefix := "remote." + p.Remote + "."
	urls := values(c, prefix+"url")
	pushURLs := values(c, prefix+"pushurl")
	if p.Remote == "" || len(urls) == 0 {
		return Plan{}, &refusal{code: CodeNoRemote, msg: "the branch has no upstream remote and no configured remote is set"}
	}
	if mirror(c, prefix+"mirror") {
		return Plan{}, &refusal{code: CodeMirrorRemote, msg: "remote " + p.Remote + " is configured as a mirror"}
	}
	// With pushurl set, git pushes to those and to no other; without it, to every url.
	pushSources := pushURLs
	if len(pushSources) == 0 {
		pushSources = urls
	}
	if len(pushSources) > 1 {
		return Plan{}, &refusal{code: CodeMultiplePushURLs, msg: "remote " + p.Remote + " has more than one push URL"}
	}

	// git fetches from the first url. A pushurl is rewritten by insteadOf only; a url used for
	// pushing is rewritten by pushInsteadOf when any matches, else by insteadOf.
	fetchURL, _ := c.ResolvedURLRewrite(urls[0], false)
	var pushURL string
	if len(pushURLs) > 0 {
		pushURL, _ = c.ResolvedURLRewrite(pushURLs[0], false)
	} else {
		pushURL, _ = c.ResolvedURLRewrite(urls[0], true)
	}
	if err := c.CheckResolvedURL(fetchURL, false); err != nil {
		return Plan{}, err
	}
	if err := c.CheckResolvedURL(pushURL, true); err != nil {
		return Plan{}, err
	}
	if fetchURL != pushURL {
		p.FetchURL, p.PushURL = Endpoint(fetchURL), Endpoint(pushURL)
		return Plan{}, &SplitEndpointsError{Plan: p}
	}
	p.FetchURL, p.PushURL = Endpoint(fetchURL), Endpoint(pushURL)
	return p, nil
}

// SplitEndpointsError is the refusal split_endpoints. Plan holds the two effective URLs, which the
// operator is shown (without user-info) to see why; it is not a plan to act on.
type SplitEndpointsError struct{ Plan Plan }

// Error implements error. The URLs are given without user-info.
func (e *SplitEndpointsError) Error() string {
	return string(CodeSplitEndpoints) + ": remote " + e.Plan.Remote + " fetches from " + e.Plan.FetchURL.WithoutUserInfo() +
		" and pushes to " + e.Plan.PushURL.WithoutUserInfo()
}

// lastValue is the last value of a key, as git reads it; "" when it has none.
func lastValue(c *Captured, key string) string {
	v := values(c, key)
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

// values are the values of a key in the order git reads them. An empty value resets a list.
func values(c *Captured, key string) []string {
	var out []string
	for _, e := range c.Entries {
		if !strings.EqualFold(e.Key, key) && !sameKey(e.Key, key) {
			continue
		}
		if !e.HasValue || e.Value == "" {
			out = out[:0]
			continue
		}
		out = append(out, e.Value)
	}
	return out
}

// sameKey compares keys as git does: the section and the variable without regard to case, the
// subsection exactly.
func sameKey(a, b string) bool {
	sa, va, oka := splitKey(a)
	sb, vb, okb := splitKey(b)
	if !oka || !okb {
		return strings.EqualFold(a, b)
	}
	return sa == sb && strings.EqualFold(va, vb) &&
		strings.EqualFold(a[:strings.Index(a, ".")], b[:strings.Index(b, ".")])
}

// mirror reports whether a boolean key is true at its last setting; a key written without "="
// is true.
func mirror(c *Captured, key string) bool {
	on := false
	for _, e := range c.Entries {
		if !sameKey(e.Key, key) {
			continue
		}
		if !e.HasValue {
			on = true
			continue
		}
		switch strings.ToLower(strings.TrimSpace(e.Value)) {
		case "true", "yes", "on":
			on = true
		case "", "false", "no", "off", "0":
			on = false
		default:
			n, err := strconv.ParseInt(strings.TrimSpace(e.Value), 0, 64)
			on = err == nil && n != 0
		}
	}
	return on
}

// planHashDomain separates the plan's hash from every other hash of the engine.
const planHashDomain = "syndic git plan v1"

// Hash is the plan's hash: SHA-256 over the plan's values, each length-prefixed. The URLs enter
// without user-info, so that the hash, which is shown and journaled, cannot be used to guess a
// credential; a change of user-info is a change of configuration, which the hash check of
// section 8 catches.
func (p Plan) Hash() string { return p.hash(nil) }

// HashWithEvidence is the hash of a push's plan: the plan's values and the evidence fields.
func (p Plan) HashWithEvidence(e PushEvidence) (string, error) {
	if e.FetchNumber == 0 {
		return "", &refusal{code: codePlanEvidenceInput, msg: "the evidence names no fetch"}
	}
	if e.DestinationAbsent == (e.DestinationCommit != "") {
		return "", &refusal{code: codePlanEvidenceInput, msg: "the evidence must give the destination's commit or that it was absent, not both and not neither"}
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
