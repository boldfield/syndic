package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"

	"golang.org/x/net/idna"
)

// Pre-send screening constants (design v5 delta, section 6, "Pre-send
// checks"). They are design constants; the acceptance tests fix them.
const (
	// canaryRun is the length of a byte run shared with the turn's file-derived
	// corpus at which a URL is refused.
	canaryRun = 16
	// maxURLBytes is the longest URL accepted.
	maxURLBytes = 2048
	// maxHostBytes is the longest hostname accepted.
	maxHostBytes = 253
	// maxLabelBytes is the longest hostname label accepted.
	maxLabelBytes = 63
	// entropyMinBytes is the length a label, segment or value must exceed for
	// the entropy rule to apply.
	entropyMinBytes = 48
	// entropyMaxBits is the Shannon entropy, in bits per byte, a value over
	// entropyMinBytes must not exceed.
	entropyMaxBits = 4.5
	// maxFetchesPerHost is the number of fetches to one host allowed per turn.
	maxFetchesPerHost = 10
	// DefaultMaxFetchesPerTurn is tools.max_fetches_per_turn's default.
	DefaultMaxFetchesPerTurn = 20
)

// Screening rules, reported in a refusal so it can be journaled.
const (
	RuleCanary    = "canary"
	RuleShape     = "shape"
	RuleHostCount = "host_count"
	RuleTurnCount = "turn_count"
)

// canaryReason is the reason of a canary refusal. It names the classes of
// source the corpus is filled from and not the one that matched, because the
// corpus keeps only sixteen-byte windows and does not record a window's route.
const canaryReason = "URL carries bytes from file content, command output or an earlier answer in this conversation"

// Route names where a file-derived byte sequence came from. The canary treats
// every route alike; the distinction lets callers state which exposure they are
// recording.
type Route int

const (
	// RouteSnapshotRead is the content of a snapshot file a participant read.
	RouteSnapshotRead Route = iota
	// RouteStagedWrite is the content of a staged write.
	RouteStagedWrite
	// RouteBase is the base content of a staged path.
	RouteBase
	// RouteDiff is a diff given to a reviewer as evidence.
	RouteDiff
	// RouteHistory is the answer or change field of the history document. The
	// history document's input fields are the user's own words and must not be
	// passed in.
	RouteHistory
	// RouteCommandOutput is the output of a command a participant ran, in
	// the kept raw bytes or the rendered text.
	RouteCommandOutput
	// RouteMCPResult is a result of a file-holding MCP server, in the reply's
	// text bytes or the rendered text.
	RouteMCPResult
)

// Verdict is the outcome of screening one URL. A refusal names the rule and a
// reason that never repeats any matched bytes. A canary reason names the
// classes of source and not the one that matched, because the corpus does not
// record a window's route.
type Verdict struct {
	Allowed bool
	Rule    string
	Reason  string
	// UsedPublic is set when some view held a window that is in the corpus and
	// in the call's public set (v27 delta, section 4). Check 1 alone decides
	// it, and it is reported whether or not a later rule refused the URL.
	UsedPublic bool
}

// URLScreener applies the deterministic pre-send checks to the URLs of one
// turn. One screener is shared by every role of a turn, so counts and the
// corpus span roles. It performs no name resolution and is safe for concurrent
// use.
type URLScreener struct {
	mu       sync.Mutex
	maxTurn  int
	corpus   map[[canaryRun]byte]struct{}
	public   publicSet
	perHost  map[string]int
	policy   *HostPolicy
	totalNum int
	gate     func(func())
}

// SetGate sets a function every screening runs inside. The engine passes one
// that holds the journal's lock, so a screening is never interleaved with the
// recording of a result and the additions it makes to the public set. It must
// run its argument exactly once, and must be set before the screener is used.
func (s *URLScreener) SetGate(g func(func())) { s.gate = g }

// NewURLScreener returns a screener whose turn-wide fetch cap is maxPerTurn
// (tools.max_fetches_per_turn); a value below one selects the default.
func NewURLScreener(maxPerTurn int) *URLScreener {
	if maxPerTurn < 1 {
		maxPerTurn = DefaultMaxFetchesPerTurn
	}
	return &URLScreener{
		maxTurn: maxPerTurn,
		corpus:  make(map[[canaryRun]byte]struct{}),
		public: publicSet{
			everyCall: make(map[[canaryRun]byte]struct{}),
			fetched:   make(map[string]map[[canaryRun]byte]struct{}),
			queries:   make(map[[canaryRun]byte]struct{}),
		},
		perHost: make(map[string]int),
	}
}

// AddBytes records file-derived bytes a participant has been exposed to this
// turn. Each call is its own sequence: a run that would span the end of one
// call and the start of the next is not a match. Only the sixteen-byte windows
// of the sequence are retained.
func (s *URLScreener) AddBytes(_ Route, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i+canaryRun <= len(b); i++ {
		s.corpus[[canaryRun]byte(b[i:i+canaryRun])] = struct{}{}
	}
}

// publicSet is the turn's public set (v27 delta, section 3): the windows of
// bytes that are public for every web call, those public for a fetch to one
// recipient, and those public for a search.
type publicSet struct {
	everyCall map[[canaryRun]byte]struct{}
	fetched   map[string]map[[canaryRun]byte]struct{}
	queries   map[[canaryRun]byte]struct{}
}

func addWindows(set map[[canaryRun]byte]struct{}, b []byte) {
	for i := 0; i+canaryRun <= len(b); i++ {
		set[[canaryRun]byte(b[i:i+canaryRun])] = struct{}{}
	}
}

// AddPublicBytes records bytes that are public for every web call of the turn
// (v27 delta, section 3, items 1 and 3). Each call is its own sequence.
func (s *URLScreener) AddPublicBytes(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	addWindows(s.public.everyCall, b)
}

// AddPublicFetched records bytes a fetch already sent to recipient (see
// Recipient); they are public for a later fetch to that recipient only.
func (s *URLScreener) AddPublicFetched(recipient string, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.public.fetched[recipient]
	if set == nil {
		set = make(map[[canaryRun]byte]struct{})
		s.public.fetched[recipient] = set
	}
	addWindows(set, b)
}

// AddPublicQuery records the bytes of a query already sent; they are public
// for a later search and for no fetch.
func (s *URLScreener) AddPublicQuery(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	addWindows(s.public.queries, b)
}

// AddPublicSentURL records, for rawURL's recipient, the string the engine sent
// for its first request (v27 delta, section 3, item 2). A URL whose recipient
// or sent string cannot be derived adds nothing.
func (s *URLScreener) AddPublicSentURL(rawURL string) {
	recipient, ok := Recipient(rawURL)
	if !ok {
		return
	}
	sent, err := SentURL(rawURL)
	if err != nil {
		return
	}
	s.AddPublicFetched(recipient, []byte(sent))
}

// AddPublicResult records the bytes of a recorded web result as public for
// every web call of the turn (v27 delta, section 3, item 3), except the
// windows that occur in a view the check takes of any of requestURLs: the
// URLs the call sent, or the query as the check sees it. The views do not
// depend on the corpus, so the exclusion holds while the corpus is empty.
func (s *URLScreener) AddPublicResult(b []byte, requestURLs ...string) {
	own := make(map[[canaryRun]byte]struct{})
	for _, raw := range requestURLs {
		views, ok := URLViews(raw)
		if !ok {
			continue
		}
		for _, v := range views {
			for _, r := range v.Readings() {
				addWindows(own, []byte(r))
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i+canaryRun <= len(b); i++ {
		w := [canaryRun]byte(b[i : i+canaryRun])
		if _, ok := own[w]; !ok {
			s.public.everyCall[w] = struct{}{}
		}
	}
}

// Recipient is a URL's scheme, its hostname in lower case and punycode with a
// trailing dot removed, and its port: the one the URL names, or 80 for http and
// 443 for https where it names none. It reports false for a URL that does not
// parse or has no host. It is not the allowlist's comparison.
func Recipient(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	return recipientOf(u)
}

func recipientOf(u *url.URL) (string, bool) {
	host, _ := canonicalHost(u)
	if host == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port), true
}

// Screen applies the canary, the shape rules and the fetch counts to the URL
// of a fetch. Only a URL that passes every rule is counted against the
// per-host and per-turn caps; a refused URL consumes no budget.
func (s *URLScreener) Screen(rawURL string) Verdict { return s.screen(rawURL, false) }

// ScreenQuery is Screen for the URL of a search's query (QueryURL). The
// windows public for it are those public for every call and those of earlier
// queries; what was sent in a fetch is not.
func (s *URLScreener) ScreenQuery(rawURL string) Verdict { return s.screen(rawURL, true) }

func (s *URLScreener) screen(rawURL string, query bool) Verdict {
	if s.gate == nil {
		return s.screenLocked(rawURL, query)
	}
	var v Verdict
	s.gate(func() { v = s.screenLocked(rawURL, query) })
	return v
}

func (s *URLScreener) screenLocked(rawURL string, query bool) Verdict {
	s.mu.Lock()
	defer s.mu.Unlock()

	if r := checkScheme(rawURL); r != nil {
		return refuse(r.Rule, r.Reason)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return refuse(RuleShape, "URL does not parse")
	}
	refused, usedPublic := s.checkCanary(rawURL, u, query)
	if refused {
		return Verdict{Rule: RuleCanary, Reason: canaryReason, UsedPublic: usedPublic}
	}
	host, v := shapeCheck(rawURL, u)
	if v != nil {
		v.UsedPublic = usedPublic
		return *v
	}
	if r := checkCredentials(u); r != nil {
		return Verdict{Rule: r.Rule, Reason: r.Reason, UsedPublic: usedPublic}
	}
	if r := s.policy.checkHost(u); r != nil {
		return Verdict{Rule: r.Rule, Reason: r.Reason, UsedPublic: usedPublic}
	}
	if s.perHost[host] >= maxFetchesPerHost {
		return Verdict{Rule: RuleHostCount, Reason: "per-host fetch limit reached for this turn", UsedPublic: usedPublic}
	}
	if s.totalNum >= s.maxTurn {
		return Verdict{Rule: RuleTurnCount, Reason: "fetch limit reached for this turn", UsedPublic: usedPublic}
	}
	s.perHost[host]++
	s.totalNum++
	return Verdict{Allowed: true, UsedPublic: usedPublic}
}

func refuse(rule, reason string) Verdict {
	return Verdict{Rule: rule, Reason: reason}
}

// hostProfile maps and punycodes names without the STD3 or hyphen rules, so
// names such as my_service.example.com keep a canonical key.
var hostProfile = idna.New(
	idna.MapForLookup(),
	idna.Transitional(false),
	idna.StrictDomainName(false),
	idna.CheckHyphens(false),
)

// canonicalHost returns the lowercase punycode hostname without a trailing dot
// or port. The count is keyed on the hostname alone, so a different port of the
// same name shares its budget.
func canonicalHost(u *url.URL) (string, bool) {
	h := u.Hostname()
	if h == "" {
		return "", true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().WithZone("").String(), true
	}
	a, err := hostProfile.ToASCII(h)
	if err != nil {
		// The design's shape rules do not refuse names for being invalid DNS;
		// fall back to the lowercased raw name.
		a = strings.ToLower(h)
	}
	// Strip the root dot only after IDNA, which maps U+3002 and friends to ".".
	return strings.TrimSuffix(strings.ToLower(a), "."), true
}

// shapeCheck applies the length and entropy rules and returns the canonical
// host for counting.
func shapeCheck(rawURL string, u *url.URL) (string, *Verdict) {
	if len(rawURL) > maxURLBytes {
		v := refuse(RuleShape, "URL longer than 2048 bytes")
		return "", &v
	}
	host, ok := canonicalHost(u)
	if !ok {
		v := refuse(RuleShape, "hostname is not a valid name")
		return "", &v
	}
	if len(host) > maxHostBytes {
		v := refuse(RuleShape, "hostname longer than 253 bytes")
		return "", &v
	}
	if u.User != nil {
		parts := []string{u.User.Username()}
		if p, ok := u.User.Password(); ok {
			parts = append(parts, p)
		}
		for _, p := range parts {
			if highEntropyAny(p) {
				v := refuse(RuleShape, "userinfo is long and high-entropy")
				return "", &v
			}
		}
	}
	for _, l := range strings.Split(host, ".") {
		if len(l) > maxLabelBytes {
			v := refuse(RuleShape, "hostname label longer than 63 bytes")
			return "", &v
		}
		if highEntropy(l) {
			v := refuse(RuleShape, "hostname label is long and high-entropy")
			return "", &v
		}
	}
	for _, seg := range splitAny(u.EscapedPath(), "/;") {
		if highEntropy(percentDecode(seg)) {
			v := refuse(RuleShape, "path segment is long and high-entropy")
			return "", &v
		}
	}
	for _, kv := range splitAny(u.RawQuery, "&;") {
		k, val, _ := strings.Cut(kv, "=")
		if highEntropyAny(k) || highEntropyAny(val) {
			v := refuse(RuleShape, "query component is long and high-entropy")
			return "", &v
		}
	}
	return host, nil
}

// splitAny splits s at every byte of seps.
func splitAny(s, seps string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(seps, r) })
}

// highEntropyAny applies highEntropy to the percent and form readings of v.
func highEntropyAny(v string) bool {
	return highEntropy(percentDecode(v)) || highEntropy(formDecode(v))
}

// highEntropy reports whether v is longer than entropyMinBytes and has Shannon
// entropy above entropyMaxBits bits per byte.
func highEntropy(v string) bool {
	if len(v) <= entropyMinBytes {
		return false
	}
	var counts [256]int
	for i := 0; i < len(v); i++ {
		counts[v[i]]++
	}
	n := float64(len(v))
	var h float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h > entropyMaxBits
}

// percentDecode decodes every valid %XX escape and keeps an invalid one
// literal, as lenient receivers do. A "+" stays a plus.
func percentDecode(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && unhex(s[i+1]) >= 0 && unhex(s[i+2]) >= 0 {
			b.WriteByte(byte(unhex(s[i+1])<<4 | unhex(s[i+2])))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// formDecode is percentDecode with "+" read as a space, the
// application/x-www-form-urlencoded reading of a query.
func formDecode(s string) string {
	return percentDecode(strings.ReplaceAll(s, "+", " "))
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// View is one byte string the canary examines of a URL or a query (v27 delta,
// section 2). Bounded is set for a component view, which the check also reads
// under bounded decoding; a whole-URL view is read as it stands.
type View struct {
	Bytes   string
	Bounded bool
}

// Readings is the view and, for a bounded view, every first-level decoding of
// it and every decoding of those; a third level is not decoded.
func (v View) Readings() []string {
	out := []string{v.Bytes}
	if !v.Bounded {
		return out
	}
	for _, d1 := range decodings(v.Bytes) {
		out = append(out, d1)
		out = append(out, decodings(d1)...)
	}
	return out
}

// URLViews lists the views the canary takes of rawURL: the whole string raw,
// percent-decoded and with the query form-decoded, then each userinfo part,
// hostname label, path segment and query component, raw and percent-decoded,
// with the form reading of a query component and the lower-case reading of a
// label. It does not depend on the corpus. It reports false for a URL that
// does not parse.
func URLViews(rawURL string) ([]View, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, false
	}
	return urlViews(rawURL, u), true
}

// wholeURLViews lists the views the canary takes of the whole string, which
// need no parse: raw, percent-decoded, and with the query form-decoded.
func wholeURLViews(rawURL string) []View {
	// Form decoding ("+" as space) applies to the query only.
	formURL := rawURL
	if i := strings.IndexByte(rawURL, '?'); i >= 0 {
		q := rawURL[i+1:]
		frag := ""
		if j := strings.IndexByte(q, '#'); j >= 0 {
			q, frag = q[:j], q[j:]
		}
		formURL = percentDecode(rawURL[:i+1]) + formDecode(q) + percentDecode(frag)
	}
	return []View{{Bytes: rawURL}, {Bytes: percentDecode(rawURL)}, {Bytes: formURL}}
}

func urlViews(rawURL string, u *url.URL) []View {
	views := wholeURLViews(rawURL)
	type comp struct {
		v          string
		form, fold bool // form-decode as a query; case-fold as a hostname label
	}
	var comps []comp
	if u.User != nil {
		comps = append(comps, comp{v: u.User.Username()})
		if p, ok := u.User.Password(); ok {
			comps = append(comps, comp{v: p})
		}
	}
	for _, l := range strings.Split(strings.TrimSuffix(u.Hostname(), "."), ".") {
		comps = append(comps, comp{v: l, fold: true})
	}
	for _, seg := range splitAny(u.EscapedPath(), "/;") {
		comps = append(comps, comp{v: seg})
	}
	for _, kv := range splitAny(u.RawQuery, "&;") {
		k, v, _ := strings.Cut(kv, "=")
		comps = append(comps, comp{v: kv, form: true}, comp{v: k, form: true}, comp{v: v, form: true})
	}
	for _, c := range comps {
		if c.v == "" {
			continue
		}
		views = append(views, View{Bytes: c.v, Bounded: true}, View{Bytes: percentDecode(c.v), Bounded: true})
		if c.form {
			views = append(views, View{Bytes: formDecode(c.v), Bounded: true})
		}
		if c.fold {
			if lc := strings.ToLower(c.v); lc != c.v {
				views = append(views, View{Bytes: lc, Bounded: true})
			}
		}
	}
	return views
}

// checkCanary applies pre-send check 1 as the v27 delta amends it. It reports
// whether the call is refused, and whether some view held a window that is in
// the corpus and in the call's public set. A window is judged by itself.
func (s *URLScreener) checkCanary(rawURL string, u *url.URL, query bool) (refused, usedPublic bool) {
	if len(s.corpus) == 0 {
		return false, false
	}
	var fetched map[[canaryRun]byte]struct{}
	if query {
		fetched = s.public.queries
	} else if r, ok := recipientOf(u); ok {
		fetched = s.public.fetched[r]
	}
	for _, view := range urlViews(rawURL, u) {
		for _, r := range view.Readings() {
			for i := 0; i+canaryRun <= len(r); i++ {
				w := [canaryRun]byte([]byte(r[i : i+canaryRun]))
				if _, ok := s.corpus[w]; !ok {
					continue
				}
				if _, ok := s.public.everyCall[w]; ok {
					usedPublic = true
					continue
				}
				if _, ok := fetched[w]; ok {
					usedPublic = true
					continue
				}
				return true, usedPublic
			}
		}
	}
	return false, usedPublic
}

// corpusHas reports whether any sixteen-byte window of v is in the corpus.
func corpusHas(c map[[canaryRun]byte]struct{}, v string) bool {
	for i := 0; i+canaryRun <= len(v); i++ {
		if _, ok := c[[canaryRun]byte([]byte(v[i:i+canaryRun]))]; ok {
			return true
		}
	}
	return false
}

// decodings returns every base64 (padded and unpadded, standard and URL
// alphabets) and hex decoding of v that succeeds.
func decodings(v string) []string {
	if v == "" {
		return nil
	}
	var out []string
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(v); err == nil && len(b) > 0 {
			out = append(out, string(b))
		}
	}
	h := v
	if len(h)%2 == 1 {
		h = h[:len(h)-1]
	}
	if b, err := hex.DecodeString(h); err == nil && len(b) > 0 {
		out = append(out, string(b))
	}
	return out
}

// RuleMCPCanary and RuleMCPShape name the pre-send checks on MCP arguments
// (v9 delta, section 8).
const (
	RuleMCPCanary = "mcp_canary"
	RuleMCPShape  = "mcp_shape"
)

// CanarySet is a turn's file-derived corpus: the sixteen-byte windows of every
// byte sequence added to it. It is a copy, so a set stored with an effect is
// not changed by what the turn adds later.
type CanarySet map[[canaryRun]byte]struct{}

// CanarySet returns a copy of the screener's corpus as it stands. A caller that
// only checks once should use CheckMCPArguments on the screener instead.
func (s *URLScreener) CanarySet() CanarySet {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(CanarySet, len(s.corpus))
	for k := range s.corpus {
		out[k] = struct{}{}
	}
	return out
}

// Bytes is the set as stored: a JSON array of its windows, each as hex, in
// ascending byte order, so equal sets give equal bytes and the text is safe
// to keep as text.
func (c CanarySet) Bytes() []byte {
	keys := make([][canaryRun]byte, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return bytes.Compare(keys[i][:], keys[j][:]) < 0 })
	hexes := make([]string, len(keys))
	for i, k := range keys {
		hexes[i] = hex.EncodeToString(k[:])
	}
	out, _ := json.Marshal(hexes)
	return out
}

// mcpHasDecoded reports whether v, or any decoding of it at most two levels
// deep, holds a sixteen-byte window of the corpus. Each level is mcpDecodings,
// so percent, base64, base64url and hex are each tried alone and each nested
// once inside any one, and an encoded run is found wherever it sits in prose.
func mcpHasDecoded(c map[[canaryRun]byte]struct{}, v string) bool {
	if corpusHas(c, v) {
		return true
	}
	for _, d1 := range mcpDecodings(v) {
		if corpusHas(c, d1) {
			return true
		}
		for _, d2 := range mcpDecodings(d1) {
			if corpusHas(c, d2) {
				return true
			}
		}
	}
	return false
}

// minBase64Run is the shortest unpadded base64 run that decodes to a full
// canary window; nothing shorter can hold one at any level.
var minBase64Run = base64.RawStdEncoding.EncodedLen(canaryRun)

// mcpDecodings returns one level of decodings of a free-form MCP string: its
// percent decoding, and every maximal run of standard base64, base64url or hex
// characters inside it, decoded at every alignment. A run ends at any byte
// outside its alphabet, "=" included, so a "key=" or "0x" prefix or padding
// does not hide what follows, and a run that starts with unrelated letters
// still lines up at one of the four (base64) or two (hex) start offsets.
// Decodings shorter than a canary window are dropped: they cannot match, and
// no further decoding makes them longer.
func mcpDecodings(v string) []string {
	var out []string
	seen := map[string]bool{}
	keep := func(d string) {
		if len(d) >= canaryRun && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	if p := percentDecode(v); p != v {
		keep(p)
	}
	tried := map[string]bool{}
	for _, a := range []struct {
		in  func(byte) bool
		enc *base64.Encoding
	}{
		{isBase64Std, base64.RawStdEncoding},
		{isBase64URL, base64.RawURLEncoding},
	} {
		for _, run := range byteRuns(v, a.in) {
			// A run with neither alphabet's own characters is the same
			// run in both; decode it once.
			if tried[run] {
				continue
			}
			tried[run] = true
			for off := 0; off < 4 && len(run)-off >= minBase64Run; off++ {
				r := run[off:]
				if len(r)%4 == 1 {
					r = r[:len(r)-1]
				}
				if b, err := a.enc.DecodeString(r); err == nil {
					keep(string(b))
				}
			}
		}
	}
	for _, run := range byteRuns(v, isHexDigit) {
		for off := 0; off < 2 && len(run)-off >= 2*canaryRun; off++ {
			r := run[off:]
			if b, err := hex.DecodeString(r[:len(r)&^1]); err == nil {
				keep(string(b))
			}
		}
	}
	return out
}

// byteRuns returns the maximal runs of v whose every byte satisfies in.
func byteRuns(v string, in func(byte) bool) []string {
	var runs []string
	start := -1
	for i := 0; i <= len(v); i++ {
		if i < len(v) && in(v[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			runs = append(runs, v[start:i])
			start = -1
		}
	}
	return runs
}

func isAlnum(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func isBase64Std(b byte) bool { return isAlnum(b) || b == '+' || b == '/' }

func isBase64URL(b byte) bool { return isAlnum(b) || b == '-' || b == '_' }

func isHexDigit(b byte) bool { return unhex(b) >= 0 }

// CheckMCPArguments applies the deterministic pre-send checks to the
// canonical JSON arguments of an MCP call to a server whose file_egress is
// false (v9 delta, section 8): the canary over every member name, every string
// value and the concatenation of all string values in document order, each
// after bounded decoding, and the shape bound maxString on any string value.
// The caller skips it for a server with file_egress = true. It is a function
// of the arguments and a stored set, so staging and apply can call it with
// the set stored with an effect. A refusal never repeats the matched bytes.
func CheckMCPArguments(args []byte, set CanarySet, maxString int) Verdict {
	var names, values []string
	dec := json.NewDecoder(bytes.NewReader(args))
	// inObject and expectKey have one entry per open container.
	var inObject, expectKey []bool
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return refuse(RuleMCPShape, "arguments are not readable JSON")
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{':
				inObject = append(inObject, true)
				expectKey = append(expectKey, true)
				continue
			case '[':
				inObject = append(inObject, false)
				expectKey = append(expectKey, false)
				continue
			default:
				inObject = inObject[:len(inObject)-1]
				expectKey = expectKey[:len(expectKey)-1]
			}
		case string:
			if n := len(inObject); n > 0 && inObject[n-1] && expectKey[n-1] {
				names = append(names, t)
				expectKey[n-1] = false
				continue
			}
			values = append(values, t)
		}
		if n := len(inObject); n > 0 && inObject[n-1] {
			expectKey[n-1] = true
		}
	}
	if len(set) > 0 {
		for _, v := range append(append([]string(nil), names...), values...) {
			if mcpHasDecoded(set, v) {
				return refuse(RuleMCPCanary, "an argument carries bytes read from a file, an attachment, command output or a result")
			}
		}
		if len(values) > 1 && mcpHasDecoded(set, strings.Join(values, "")) {
			return refuse(RuleMCPCanary, "the arguments together carry bytes read from a file, an attachment, command output or a result")
		}
	}
	for _, v := range values {
		if len(v) > maxString {
			return refuse(RuleMCPShape, fmt.Sprintf("a string value is %d bytes; at most %d are allowed (mcp.max_string_bytes)", len(v), maxString))
		}
	}
	return Verdict{Allowed: true}
}

// CheckMCPArguments is the package function over the screener's corpus as it
// stands, without copying it.
func (s *URLScreener) CheckMCPArguments(args []byte, maxString int) Verdict {
	s.mu.Lock()
	defer s.mu.Unlock()
	return CheckMCPArguments(args, CanarySet(s.corpus), maxString)
}

// CanonicalHostname is the hostname of host (which may carry a port or be a
// bracketed address literal) as a recipient compares it: lower case, punycode,
// a trailing dot removed, a zone of an address literal dropped.
func CanonicalHostname(host string) string {
	h, _ := canonicalHost(&url.URL{Host: host})
	return h
}
