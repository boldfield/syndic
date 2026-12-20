package tools

import (
	"bytes"
	"encoding/base64"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"time"
)

// corpusOf builds a corpus from byte sequences, each its own sequence.
func corpusOf(seqs ...string) CanarySet {
	c := make(CanarySet)
	for _, s := range seqs {
		addWindows(c, []byte(s))
	}
	return c
}

func keptRunsOf(answer string, c CanarySet) ([]KeptRun, []string) {
	runs, found := KeptRuns([]byte(answer), c)
	fs := make([]string, len(found))
	for i, f := range found {
		fs[i] = string(f)
	}
	return runs, fs
}

// covers reports whether one run holds answer[lo:hi].
func covers(runs []KeptRun, lo, hi int) bool {
	for _, r := range runs {
		if r.Offset <= lo && hi <= r.Offset+r.Length {
			return true
		}
	}
	return false
}

// touches reports whether any run holds a byte of answer[lo:hi].
func touches(runs []KeptRun, lo, hi int) bool {
	for _, r := range runs {
		if r.Offset < hi && lo < r.Offset+r.Length {
			return true
		}
	}
	return false
}

// spanOf returns the span of sub in answer.
func spanOf(t *testing.T, answer, sub string) (int, int) {
	t.Helper()
	i := strings.Index(answer, sub)
	if i < 0 {
		t.Fatalf("%q not in answer %q", sub, answer)
	}
	return i, i + len(sub)
}

func wantCovered(t *testing.T, answer string, runs []KeptRun, sub string) {
	t.Helper()
	lo, hi := spanOf(t, answer, sub)
	if !covers(runs, lo, hi) {
		t.Fatalf("runs %v do not cover %q at [%d,%d) of %q", runs, sub, lo, hi, answer)
	}
}

func wantNotTouched(t *testing.T, answer string, runs []KeptRun, sub string) {
	t.Helper()
	lo, hi := spanOf(t, answer, sub)
	if touches(runs, lo, hi) {
		t.Fatalf("runs %v touch %q at [%d,%d) of %q", runs, sub, lo, hi, answer)
	}
}

func b64std(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestKeptRunsRule1WindowsAcrossWhitespace(t *testing.T) {
	c := corpusOf("alpha beta gamma delta")
	answer := "zz alpha beta gamma delta zz"
	runs, found := keptRunsOf(answer, c)
	if len(runs) != 1 || runs[0] != (KeptRun{3, 22}) {
		t.Fatalf("runs = %v, want one run [3,22)", runs)
	}
	if len(found) != 0 {
		t.Fatalf("rule 1 alone gave found bytes %q", found)
	}
}

func TestKeptRunsRule1IsByWindowNotByToken(t *testing.T) {
	// 15 bytes shared: no window.
	c := corpusOf("alpha beta gamma delta")
	runs, _ := keptRunsOf("xx alpha beta gamm xx", c)
	if len(runs) != 0 {
		t.Fatalf("15 shared bytes kept: %v", runs)
	}
}

func TestKeptRunsRule2EncodedRunAcrossWhitespace(t *testing.T) {
	secret := "a sentence of file bytes"
	e := b64std(secret) // 32 bytes
	half := len(e) / 2
	// Each half is a token shorter than... a token of 16 whose decoding is 12
	// bytes: no token rule applies, the encoded run alone keeps it.
	body := e[:half] + " " + e[half:]
	answer := `Value: "` + body + `". Done.`
	runs, found := keptRunsOf(answer, corpusOf(secret))
	wantCovered(t, answer, runs, body)
	wantNotTouched(t, answer, runs, "Done")
	if len(found) != 1 || found[0] != secret {
		t.Fatalf("found = %q, want [%q]", found, secret)
	}
}

func TestKeptRunsRule2EachEncodingAndTwoLevels(t *testing.T) {
	secret := "secret-token-123-and-more"
	cases := map[string]string{
		"base64":    b64std(secret),
		"base64url": b64u(secret),
		"hex":       hx(secret),
		"b64ofhex":  b64u(hx(secret)),
		"hexofb64":  hx(b64u(secret)),
		"b64ofb64":  b64u(b64u(secret)),
		"hexofhex":  hx(hx(secret)),
	}
	for name, e := range cases {
		t.Run(name, func(t *testing.T) {
			answer := `Then: "` + e + `". Done.`
			runs, found := keptRunsOf(answer, corpusOf(secret))
			wantCovered(t, answer, runs, e)
			wantNotTouched(t, answer, runs, "Done")
			if len(found) == 0 || found[0] != secret && !contains(found, secret) {
				t.Fatalf("found = %q, want %q among them", found, secret)
			}
		})
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func TestKeptRunsRule2ThreeLevelsNotKept(t *testing.T) {
	secret := "secret-token-123-and-more"
	e := b64u(b64u(b64u(secret)))
	answer := `Then: "` + e + `". Done.`
	runs, found := keptRunsOf(answer, corpusOf(secret))
	if len(runs) != 0 || len(found) != 0 {
		t.Fatalf("three levels kept: runs=%v found=%q", runs, found)
	}
	e = hx(b64u(hx(secret)))
	runs, _ = keptRunsOf(`x "`+e+`" y`, corpusOf(secret))
	if len(runs) != 0 {
		t.Fatalf("three levels kept: %v", runs)
	}
}

func TestKeptRunsRule2PunctuationEndsARun(t *testing.T) {
	secret := "secret-token-123-and-more"
	e := b64u(secret)
	// '=' ends a run: halves on either side of '=' are two runs, and neither
	// decodes to a window.
	h := len(e) / 2
	answer := "k: " + e[:h] + "=" + e[h:] + " end"
	runs, _ := keptRunsOf(answer, corpusOf(secret))
	if len(runs) != 0 {
		t.Fatalf("a run was read across '=': %v", runs)
	}
}

func TestKeptRunsRule2OffsetsReachPastLeadingBytes(t *testing.T) {
	secret := "secret-token-123-and-more"
	for pre := 0; pre < 4; pre++ {
		e := strings.Repeat("Q", pre) + b64u(secret)
		answer := "v: " + e + ". end"
		runs, _ := keptRunsOf(answer, corpusOf(secret))
		wantCovered(t, answer, runs, e)
	}
}

// A run of one encoding is kept whole where a run of another alphabet
// within it decodes to corpus bytes: its decodings to two levels are those of
// its encoded runs of all three encodings.
func TestKeptRunsRule2RunKeptByARunOfAnotherEncodingWithin(t *testing.T) {
	secret := "abcdefghijklmnop"
	cases := map[string]string{
		"hex across spaces in base64": "zz " + hx(secret) + " zz",
		"hex in base64url":            "zz_" + hx(secret) + "_zz",
		"hex in base64":               "zz/" + hx(secret) + "/zz",
	}
	for name, outer := range cases {
		t.Run(name, func(t *testing.T) {
			answer := "Value: " + outer + " ; Done."
			runs, found := keptRunsOf(answer, corpusOf(secret))
			lo, hi := spanOf(t, answer, outer)
			want := []KeptRun{{Offset: lo, Length: hi - lo}}
			if len(runs) != 1 || runs[0] != want[0] {
				t.Fatalf("runs = %v, want %v", runs, want)
			}
			if len(found) != 1 || found[0] != secret {
				t.Fatalf("found = %q, want [%q]", found, secret)
			}
		})
	}
}

// A hex run too short for a hex decoding can be long enough for a base64 one.
// Here a 24-byte hex run stands inside a 32-byte base64 run whose decoding the
// corpus holds. The hex run is an encoded run of the answer in its own right,
// and its base64 decoding, 18 bytes of the same file, is a string of its own:
// the found bytes hold it beside the outer run's decoding.
func TestKeptRunsRule2ShortHexRunInsideABase64RunHasItsOwnFoundBytes(t *testing.T) {
	const h = "0123456789abcdef01234567" // 24 hex-alphabet bytes, six base64 groups
	e := "zzzz" + h + "zzzz"             // 'z' is not hex, so h is a hex run of its own
	secret, err := base64.RawStdEncoding.DecodeString(e)
	if err != nil || len(secret) != 24 {
		t.Fatal(err, len(secret))
	}
	inner := string(secret[3:21]) // the base64 decoding of h at offset 0
	cases := map[string]string{
		"plain":            e,
		"split by a space": "zzzz" + h[:12] + " " + h[12:] + "zzzz",
	}
	for name, outer := range cases {
		t.Run(name, func(t *testing.T) {
			answer := "Value: " + outer + " ; Done."
			runs, found := keptRunsOf(answer, corpusOf(string(secret)))
			lo, hi := spanOf(t, answer, outer)
			if want := (KeptRun{Offset: lo, Length: hi - lo}); len(runs) != 1 || runs[0] != want {
				t.Fatalf("runs = %v, want [%v]", runs, want)
			}
			wantFound := []string{string(secret), inner}
			sort.Strings(wantFound)
			if len(found) != 2 || found[0] != wantFound[0] || found[1] != wantFound[1] {
				t.Fatalf("found = %q, want %q", found, wantFound)
			}
		})
	}
}

func TestKeptRunsRule3Forms(t *testing.T) {
	cases := []struct {
		name, corpus, token string
	}{
		{"percent", "sk-live-ABCDEFGH-more", pct("sk-live-ABCDEFGH-more")},
		{"plus as space", "my secret key 12", "my+secret+key+12"},
		{"plus after question mark", "ab+cd?q=ef ghijk", "ab+cd?q=ef+ghijk"},
		{"lower case", "abcdefghijklmnop", "ABCDEFGHIJKLMNOP"},
		{"percent then base64", "secret-token-123", "%63%32VjcmV0LXRva2VuLTEyMw=="},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer := "Use " + tc.token + " now"
			runs, found := keptRunsOf(answer, corpusOf(tc.corpus))
			wantCovered(t, answer, runs, tc.token)
			wantNotTouched(t, answer, runs, "Use")
			wantNotTouched(t, answer, runs, "now")
			if !contains(found, tc.corpus) {
				t.Fatalf("found = %q, want %q among them", found, tc.corpus)
			}
		})
	}
}

func TestKeptRunsRule3PlusIsReadOnlyAfterTheFirstQuestionMark(t *testing.T) {
	// Form 3 reads only the plus after the first '?'. The form with every plus
	// read is form 2, so what a plus before the '?' does there is form 2's.
	c := corpusOf("ab+cd?q=ef ghijk")
	answer := "see ab+cd?q=ef+ghijk ok"
	runs, _ := keptRunsOf(answer, c)
	wantCovered(t, answer, runs, "ab+cd?q=ef+ghijk")
}

func TestKeptRunsRule3WholeTokenKeptOnPartMatch(t *testing.T) {
	c := corpusOf("sk-live-ABCDEFGH")
	answer := "a x-prefix-sk-live-ABCDEFGH-suffix-z c"
	runs, _ := keptRunsOf(answer, c)
	wantCovered(t, answer, runs, "x-prefix-sk-live-ABCDEFGH-suffix-z")
	wantNotTouched(t, answer, runs, "a ")
	wantNotTouched(t, answer, runs, " c")
}

func newTestKeeper(c CanarySet) *keeper {
	return &keeper{corpus: c, filter: newWindowFilter(c), found: map[string]struct{}{}}
}

func TestKeptRunsRule4ViewsOfAToken(t *testing.T) {
	c := corpusOf("abcdefghijklmnop")
	tok := "https://ABCDEFGHIJKLMNOP.example.com/"
	k := newTestKeeper(c)
	if !k.tokenViews([]byte(tok)) {
		t.Fatal("a hostname label in lower case is a view of a URL token")
	}
	if _, ok := k.found["abcdefghijklmnop"]; !ok {
		t.Fatalf("found = %v", k.found)
	}
	// Where the token does not parse as a URL the views of the parts are not
	// taken: only the whole string's.
	k = newTestKeeper(c)
	if k.tokenViews([]byte("\x01" + tok)) {
		t.Fatal("views of the parts taken of a token that does not parse")
	}
	// The whole string's views still are.
	c2 := corpusOf("my secret key 12")
	k = newTestKeeper(c2)
	if !k.tokenViews([]byte("\x01?q=my+secret+key+12")) {
		t.Fatal("whole-string form view not taken of an unparseable token")
	}
}

func TestKeptRunsRule4KeepsAURLToken(t *testing.T) {
	c := corpusOf("sk-live-ABCDEFGH")
	answer := "go to https://" + b64u("sk-live-ABCDEFGH") + ".example.com/x now"
	runs, _ := keptRunsOf(answer, c)
	wantCovered(t, answer, runs, "https://"+b64u("sk-live-ABCDEFGH")+".example.com/x")
	wantNotTouched(t, answer, runs, "go to")
}

// Line 12.
func TestKeptRunsLine12MixedAnswer(t *testing.T) {
	quoted := "The retry budget for the ingest worker is 7."
	quoted = quoted[:40]
	secret30 := "0123456789abcdefghijklmnopqrst"
	secret20 := "k3y/with spaces&sym+1"[:20]
	c := corpusOf(quoted, secret30, secret20)
	sentence := "Our zanzibar-lattice-77 service was reviewed yesterday by the platform group"
	b := b64std(secret30)
	p := pct(secret20)
	answer := sentence + ".\nQuote: \"" + quoted + "\".\nToken: \"" + b + "\".\nEncoded: " + p + ".\nEnd."
	runs, found := keptRunsOf(answer, c)
	wantCovered(t, answer, runs, quoted)
	wantCovered(t, answer, runs, b)
	wantCovered(t, answer, runs, p)
	wantNotTouched(t, answer, runs, sentence)
	if !contains(found, secret30) || !contains(found, secret20) {
		t.Fatalf("found = %q", found)
	}
	if !sort.StringsAreSorted(found) {
		t.Fatalf("found not in bytewise order: %q", found)
	}
}

// Line 12a.
func TestKeptRunsLine12aValueOfAnURL(t *testing.T) {
	secret := "26 bytes of file content!!" // 26 bytes
	if len(secret) != 26 {
		t.Fatal(len(secret))
	}
	pad := base64.StdEncoding.EncodeToString([]byte(secret))
	cases := map[string][2]string{
		"padded base64 in a query": {"https://example.test/?q=", pad},
		"path, no query":           {"https://example.test/path/", pad},
		"base64url":                {"https://example.test/?q=", base64.URLEncoding.EncodeToString([]byte(secret))},
		"hex":                      {"https://example.test/?q=", hx(secret)},
		"base64 of the hex":        {"https://example.test/?q=", b64std(hx(secret))},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// The ";" ends every encoded run: without it, a base64 run reaches
			// across the space into "please", and the hex value within it
			// keeps the whole run.
			answer := "Fetch " + c[0] + c[1] + " ; please"
			runs, _ := keptRunsOf(answer, corpusOf(secret))
			wantCovered(t, answer, runs, strings.TrimRight(c[1], "="))
			wantNotTouched(t, answer, runs, "Fetch")
			wantNotTouched(t, answer, runs, "please")
		})
	}
	t.Run("broken by a line feed", func(t *testing.T) {
		answer := "Fetch https://example.test/?q=" + pad[:20] + "\n" + pad[20:] + " please"
		runs, _ := keptRunsOf(answer, corpusOf(secret))
		lo, _ := spanOf(t, answer, pad[:20])
		// The value ends at its last alphabet byte: padding is not alphabet.
		_, hi := spanOf(t, answer, strings.TrimRight(pad[20:], "="))
		if !covers(runs, lo, hi) {
			t.Fatalf("runs %v do not cover the value [%d,%d)", runs, lo, hi)
		}
	})
	t.Run("spaces written as plus", func(t *testing.T) {
		s20 := "my secret key is 12 "[:20]
		u := "https://example.test/?q=" + strings.ReplaceAll(s20, " ", "+")
		answer := "Fetch " + u + " please"
		runs, _ := keptRunsOf(answer, corpusOf(s20))
		wantCovered(t, answer, runs, u)
	})
	t.Run("three levels deep is not kept", func(t *testing.T) {
		answer := "Fetch https://example.test/?q=" + b64u(b64u(b64u(secret))) + " please"
		runs, found := keptRunsOf(answer, corpusOf(secret))
		if len(runs) != 0 || len(found) != 0 {
			t.Fatalf("runs=%v found=%q", runs, found)
		}
	})
}

// Line 12b.
func TestKeptRunsLine12b(t *testing.T) {
	answer := "x https://example.test/?q=c2VjcmV0LXRva2VuLTEyMw== y"
	runs, found := keptRunsOf(answer, corpusOf("secret-token-123"))
	wantCovered(t, answer, runs, "c2VjcmV0LXRva2VuLTEyMw")
	if !contains(found, "secret-token-123") {
		t.Fatalf("found = %q", found)
	}
	answer = "x https://example.test/ab+cd?q=ef+ghijk y"
	runs, _ = keptRunsOf(answer, corpusOf("ab+cd?q=ef ghijk"))
	wantCovered(t, answer, runs, "https://example.test/ab+cd?q=ef+ghijk")
}

// Line 12c: each case of v5's acceptance line for the pre-send checks that the
// canary refuses, and the screener's own canary cases. The answer holds the
// URL as one token.
func TestKeptRunsLine12cEveryCanaryRefusedURL(t *testing.T) {
	type tc struct{ name, corpus, url string }
	var cases []tc
	// v5: "percent-encoded, base64-encoded, hex-encoded, base64-of-hex and
	// hex-of-base64, in a query value, in a path segment and in a hostname
	// label", over every encoding the screener's tests use.
	for name, enc := range encodings {
		e := enc(canaryText)
		cases = append(cases,
			tc{"query/" + name, canaryText, "https://example.com/p?q=" + url_escapeLoose(e)},
			tc{"path/" + name, canaryText, "https://example.com/a/" + url_escapeLoose(e) + "/b"},
		)
		if name != "percent" && !strings.ContainsAny(e, "+/=") {
			cases = append(cases, tc{"host/" + name, canaryText, "https://" + e + ".example.com/"})
		}
	}
	raw := strings.Repeat("\xfb\xff\xfe", 6)[:16]
	e := base64.StdEncoding.EncodeToString([]byte(raw))
	esc := strings.ReplaceAll(e, "/", "%2F")
	cases = append(cases,
		tc{"plain query", canaryText, "https://example.com/p?q=" + canaryText},
		tc{"plain path", canaryText, "https://example.com/" + canaryText},
		tc{"plain label", canaryText, "https://" + canaryText + ".example.com/"},
		tc{"offset in b64", "zzzzzzzz" + canaryText + "yyyy", "https://example.com/?q=" + b64u("XX-"+canaryText+"-YY")},
		tc{"offset in hex", "zzzzzzzz" + canaryText + "yyyy", "https://example.com/?q=" + hx("XX-"+canaryText+"-YY")},
		tc{"offset in pct", "zzzzzzzz" + canaryText + "yyyy", "https://example.com/?q=" + pct("XX-"+canaryText+"-YY")},
		tc{"pct of b64 of b64", canaryText, "https://example.com/?q=" + pct(b64u(b64u(canaryText)))},
		tc{"across segments", "docs/design/v5-delta-secret", "https://example.com/docs/design/v5-delta"},
		tc{"across key", "docs/design/v5-delta-secret", "https://example.com/?docs/design/v5-delta=1"},
		tc{"escaped userinfo", "docs/design/v5-delta-secret", "https://docs%2Fdesign%2Fv5-delta@example.com/"},
		tc{"userinfo password", "docs/design/v5-delta-secret", "https://docs:design%2Fv5-delta-secret@example.com/"},
		tc{"key", canaryText, "https://example.com/?" + canaryText + "=1"},
		tc{"userinfo", canaryText, "https://" + canaryText + "@example.com/"},
		tc{"userinfo b64", canaryText, "https://" + b64u(canaryText) + "@example.com/"},
		tc{"std base64 plus slash", raw, "https://example.com/p?q=" + e},
		tc{"escaped slash query", raw, "https://example.com/p?q=" + esc},
		tc{"escaped slash path", raw, "https://example.com/" + esc},
		tc{"escaped slash key", raw, "https://example.com/?" + esc + "=1"},
		tc{"invalid escape before", canaryText, "https://example.com/?q=%zz" + pct(canaryText)},
		tc{"invalid escape after", canaryText, "https://example.com/?q=" + pct(canaryText) + "%"},
		tc{"invalid escape after 2", canaryText, "https://example.com/?q=" + pct(canaryText) + "%4"},
		tc{"literal plus", "ab+cdef/ghijklmn", "https://example.com/ab+cdef/ghijklmn"},
		tc{"literal plus key", "ab+cdef/ghijklmn", "https://example.com/?ab+cdef/ghijklmn=1"},
		tc{"plus key", "abcd+efghijklmno", "https://example.com/?abcd+efghijklmno=1"},
		tc{"plus value", "abcd+efghijklmno", "https://example.com/?q=abcd+efghijklmno"},
		tc{"form space", "my secret key 12", "https://example.com/p?q=my+secret+key+12"},
		tc{"form space key", "my secret key 12", "https://example.com/p?my+secret+key+12=1"},
		tc{"percent space", "my secret key 12", "https://example.com/p?q=my%20secret%20key%2012"},
		tc{"upper label", "abcdefghijklmnop", "https://ABCDEFGHIJKLMNOP.example.com/"},
		tc{"semicolon query", canaryText, "https://example.com/?a=1;q=" + b64u(canaryText)},
		tc{"semicolon path", canaryText, "https://example.com/p;" + b64u(canaryText)},
	)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := screenerWith(t, c.corpus)
			wantRule(t, s.Screen(c.url), RuleCanary) // the case is one the canary refuses
			answer := "Please look at " + c.url + " today"
			runs, _ := keptRunsOf(answer, corpusOf(c.corpus))
			wantCovered(t, answer, runs, c.url)
			wantNotTouched(t, answer, runs, "Please look at")
		})
	}
}

// Lines 12e and 12f at the function.
func TestKeptRunsLines12eAnd12f(t *testing.T) {
	const s = "secret-token-123"
	runs, found := keptRunsOf(s, corpusOf(s[:8], s[8:]))
	if len(runs) != 0 || len(found) != 0 {
		t.Fatalf("two sequences of 8: runs=%v found=%q", runs, found)
	}
	runs, _ = keptRunsOf(s, corpusOf(s))
	if len(runs) != 1 || runs[0] != (KeptRun{0, 16}) {
		t.Fatalf("one sequence: runs=%v", runs)
	}
	a, b := "abcdefghijklmnop", "QRSTUVWXYZ012345"
	runs, _ = keptRunsOf(a+b, corpusOf(a, b))
	if len(runs) != 1 || runs[0] != (KeptRun{0, 32}) {
		t.Fatalf("two sequences of 16: runs=%v", runs)
	}
	// The answer of line 12e with the split halves has, across the boundary,
	// windows the corpus lacks; a longer answer shows the run that joins two.
	runs, _ = keptRunsOf("xx "+a+" "+b+" yy", corpusOf(a, b))
	if len(runs) != 2 {
		t.Fatalf("separated pieces: runs=%v", runs)
	}
}

// Line 14.
func TestKeptRunsNothingKept(t *testing.T) {
	c := corpusOf("secret-token-123", "another file line here")
	for _, answer := range []string{"", "short", "A plain sentence in the model's own words, which holds nothing."} {
		runs, found := KeptRuns([]byte(answer), c)
		if runs == nil || len(runs) != 0 || found == nil || len(found) != 0 {
			t.Fatalf("answer %q: runs=%v found=%v", answer, runs, found)
		}
	}
	runs, found := KeptRuns([]byte("secret-token-123"), nil)
	if len(runs) != 0 || len(found) != 0 {
		t.Fatalf("empty corpus: runs=%v found=%v", runs, found)
	}
}

func TestKeptRunsAreMaximalAndAscending(t *testing.T) {
	c := corpusOf("alpha beta gamma delta", "epsilon zeta eta theta")
	answer := "alpha beta gamma delta epsilon zeta eta theta - x - alpha beta gamma delta"
	runs, _ := keptRunsOf(answer, c)
	// The corpus holds the two sequences apart: the space between them is not
	// in a window, so three runs and not two.
	if len(runs) != 3 || runs[0] != (KeptRun{0, 22}) || runs[1] != (KeptRun{23, 22}) || runs[2].Offset != strings.LastIndex(answer, "alpha") {
		t.Fatalf("runs = %v", runs)
	}
}

func TestKeptRunsFoundBytesDistinctAndSorted(t *testing.T) {
	s1, s2 := "secret-token-123-and-more", "another-file-secret-ab"
	c := corpusOf(s1, s2)
	answer := "a " + b64u(s2) + " b " + b64u(s1) + " c " + b64u(s1) + " d"
	_, found := keptRunsOf(answer, c)
	if len(found) != 2 || !sort.StringsAreSorted(found) || !contains(found, s1) || !contains(found, s2) {
		t.Fatalf("found = %q", found)
	}
}

func TestKeptRunsIgnoresPublicSet(t *testing.T) {
	// The function takes the corpus only; a corpus window is kept whatever is
	// public elsewhere.
	runs, _ := keptRunsOf("name: sk-live-ABCDEFGH.", corpusOf("sk-live-ABCDEFGH"))
	if len(runs) != 1 {
		t.Fatalf("runs = %v", runs)
	}
}

// A fuzz-style test with a fixed seed.
func TestKeptRunsRandomAnswersKeepTheirProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(27))
	files := make([]string, 6)
	for i := range files {
		b := make([]byte, 24+rng.Intn(40))
		for j := range b {
			b[j] = byte(32 + rng.Intn(95))
		}
		files[i] = string(b)
	}
	c := corpusOf(files...)
	frag := func() string {
		f := files[rng.Intn(len(files))]
		lo := rng.Intn(len(f) - 8)
		f = f[lo:]
		switch rng.Intn(9) {
		case 0:
			return f
		case 1:
			return b64std(f)
		case 2:
			return b64u(f)
		case 3:
			return hx(f)
		case 4:
			return pct(f)
		case 5:
			return strings.ReplaceAll(f, " ", "+")
		case 6:
			return strings.ToUpper(f)
		case 7:
			return b64u(hx(f))
		}
		b := make([]byte, 1+rng.Intn(30))
		for i := range b {
			b[i] = byte(rng.Intn(256))
		}
		return string(b)
	}
	seps := []string{" ", "\n", "\t", ".", "=", "&", "?", "/", "\r\n", ": "}
	for n := 0; n < 300; n++ {
		var sb strings.Builder
		for k := 1 + rng.Intn(8); k > 0; k-- {
			sb.WriteString(frag())
			sb.WriteString(seps[rng.Intn(len(seps))])
		}
		answer := sb.String()
		runs, found := KeptRuns([]byte(answer), c)
		end := 0
		for i, r := range runs {
			if r.Length <= 0 || r.Offset < 0 || r.Offset+r.Length > len(answer) {
				t.Fatalf("run %v outside an answer of %d bytes", r, len(answer))
			}
			if i > 0 && r.Offset <= end {
				t.Fatalf("runs %v not ascending and maximal", runs)
			}
			end = r.Offset + r.Length
		}
		for i, f := range found {
			if len(f) < canaryRun {
				t.Fatalf("found %q shorter than a window", f)
			}
			// Found bytes are maximal runs covered by corpus windows: the first
			// and last window of a string occur in the corpus, and every byte
			// lies in some window that does.
			if _, ok := c[[canaryRun]byte(f[:canaryRun])]; !ok {
				t.Fatalf("first window of found %q is not in the corpus", f)
			}
			if _, ok := c[[canaryRun]byte(f[len(f)-canaryRun:])]; !ok {
				t.Fatalf("last window of found %q is not in the corpus", f)
			}
			cov := make([]bool, len(f))
			for j := 0; j+canaryRun <= len(f); j++ {
				if _, ok := c[[canaryRun]byte(f[j:j+canaryRun])]; ok {
					for x := j; x < j+canaryRun; x++ {
						cov[x] = true
					}
				}
			}
			for x, ok := range cov {
				if !ok {
					t.Fatalf("byte %d of found %q is in no window of the corpus", x, f)
				}
			}
			if i > 0 && bytes.Compare(found[i-1], f) >= 0 {
				t.Fatalf("found not in bytewise order and distinct")
			}
		}
	}
}

// largestAnswer is the largest answer a turn may carry for a profile whose
// secrets are all at least 17 bytes, 48 MiB. A model
// transport reads a response body of at most 16 MiB (defaultMaxBodySize,
// internal/transport/openai/adapter.go) and takes the answer from it by JSON
// decoding, which lengthens a string at most three times (an invalid UTF-8 byte
// is decoded as U+FFFD, three bytes; every escape is no shorter than what it
// decodes to), and by joining text parts, which adds no byte. The scrub that
// follows replaces each secret with the 17-byte marker, so it adds no byte where
// every secret of the profile is at least as long as the marker. A shorter
// secret lengthens the answer by the scrub, without a fixed limit; the cost is
// then stated per byte, by the measurements below. The operator ruled on
// December 19, 2026, on the open question the first attempt at this function
// raised, that v27 fixes no largest answer and that the function's cost is
// read per byte; the ruling is recorded in the board's review record of that
// task.
const largestAnswer = 3 * 16 << 20

// The cost at the largest answer. The cost is linear in the answer, with a
// factor that depends on its shape, from about 0.2 to 1.1 seconds per MiB.
// Measured one shape at a time at the full 48 MiB on a 4-core host: base64 of
// file text 51 s, URL-shaped token 38 s, wrapped base64 run 37 s, one base64
// token 37 s, file text repeated 25 s, many short URLs 19 s, percent-encoded
// token 12 s, prose 10 s. The heaviest shape runs at the full size; the others
// run at an eighth of it, 6 MiB, in parallel, so that the package's test time
// stays ordinary.
func TestKeptRunsLargestAnswerFinishesInOrdinaryTime(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	file := make([]byte, 1<<18)
	for i := range file {
		file[i] = byte('a' + rng.Intn(26))
	}
	c := make(CanarySet)
	addWindows(c, file)
	words := func(n int) []byte {
		var b bytes.Buffer
		for b.Len() < n {
			for k := 1 + rng.Intn(9); k > 0; k-- {
				b.WriteByte(byte('a' + rng.Intn(26)))
			}
			b.WriteByte(" .,;:\n"[rng.Intn(6)])
		}
		return b.Bytes()[:n]
	}
	b64 := func(n int) []byte {
		raw := make([]byte, n*3/4+3)
		rng.Read(raw)
		return []byte(base64.StdEncoding.EncodeToString(raw))[:n]
	}
	wrapped := func(n int) []byte {
		b := b64(n)
		var out bytes.Buffer
		for out.Len() < n {
			out.Write(b[:76])
			out.WriteByte('\n')
			b = b[76:]
		}
		return out.Bytes()[:n]
	}
	repeat := func(unit []byte, n int) []byte { return bytes.Repeat(unit, n/len(unit)+1)[:n] }
	percent := func(n int) []byte {
		const digits = "0123456789ABCDEF"
		out := make([]byte, 0, n+2)
		for i := 0; len(out) < n; i++ {
			b := file[i%len(file)]
			out = append(out, '%', digits[b>>4], digits[b&15])
		}
		return out[:n]
	}
	cases := []struct {
		name  string
		size  int
		build func(n int) []byte
	}{
		{"base64 of file text", largestAnswer, func(n int) []byte { return repeat([]byte(b64std(string(file[:3000]))), n) }},
		{"one base64 token", largestAnswer / 8, b64},
		{"url shaped token", largestAnswer / 8, func(n int) []byte { return append([]byte("https://x.test/?q="), b64(n-18)...) }},
		{"wrapped base64 run", largestAnswer / 8, wrapped},
		{"file text repeated", largestAnswer / 8, func(n int) []byte { return repeat(file[:1<<12], n) }},
		{"many short URLs", largestAnswer / 8, func(n int) []byte { return repeat([]byte("https://x.test/a?b=c&d=e;f "), n) }},
		{"percent encoded token", largestAnswer / 8, percent},
		{"prose", largestAnswer / 8, words},
	}
	for _, tc := range cases {
		answer := tc.build(tc.size)
		if len(answer) != tc.size {
			t.Fatalf("%s: built %d bytes, want %d", tc.name, len(answer), tc.size)
		}
		t.Run(tc.name, func(t *testing.T) {
			if tc.size < largestAnswer {
				t.Parallel()
			}
			start := time.Now()
			runs, found := KeptRuns(answer, c)
			d := time.Since(start)
			t.Logf("%d bytes: %d runs, %d found, %s", len(answer), len(runs), len(found), d)
			if d > 3*time.Minute {
				t.Fatalf("took %s", d)
			}
		})
	}
}

func TestKeptRunsRule3LowerCaseIsUnicode(t *testing.T) {
	cases := []struct{ name, corpus, token string }{
		{"accented", "ñandúñandúñandú-élan", "ÑANDÚÑANDÚÑANDÚ-ÉLAN"},
		// U+023A is two bytes and lower-cases to U+2C65, three bytes: the
		// token is shorter than a window and its lower case is not.
		{"growing short token", "ⱥⱥⱥⱥⱥⱥ", "ȺȺȺȺȺȺ"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			answer := "see " + tc.token + " ok"
			runs, found := keptRunsOf(answer, corpusOf(tc.corpus))
			wantCovered(t, answer, runs, tc.token)
			wantNotTouched(t, answer, runs, "see")
			if !contains(found, tc.corpus) {
				t.Fatalf("found = %q, want %q among them", found, tc.corpus)
			}
		})
	}
}
