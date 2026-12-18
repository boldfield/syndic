package tools

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	publicName   = "pubname-0123456789" // 18 bytes, public
	fileOnlyTail = "FILEONLY-BYTES-xy"  // 17 bytes, held only by a file
)

// publicScreener has a corpus holding the public name and the file-only bytes,
// as a file read this turn would.
func publicScreener() *URLScreener {
	s := NewURLScreener(0)
	s.AddBytes(RouteSnapshotRead, []byte(publicName+fileOnlyTail))
	return s
}

func wantUsedPublic(t *testing.T, v Verdict, want bool) {
	t.Helper()
	if v.UsedPublic != want {
		t.Fatalf("verdict = %+v, UsedPublic want %v", v, want)
	}
}

func TestRecipient(t *testing.T) {
	same := [][2]string{
		{"https://example.test/", "https://example.test:443/x"},
		{"https://EXAMPLE.test./", "https://example.test:443/"},
		{"http://example.test/", "http://Example.Test:80/"},
	}
	for _, c := range same {
		a, ok1 := Recipient(c[0])
		b, ok2 := Recipient(c[1])
		if !ok1 || !ok2 || a != b {
			t.Fatalf("Recipient(%q)=%q, Recipient(%q)=%q, want equal", c[0], a, c[1], b)
		}
	}
	base, _ := Recipient("https://example.test/")
	for _, u := range []string{"https://example.test:8443/", "http://example.test/", "http://example.test:443/", "https://other.test/"} {
		if r, _ := Recipient(u); r == base {
			t.Fatalf("Recipient(%q) = %q, want it to differ from %q", u, r, base)
		}
	}
}

func TestSentURLMatchesWhatServerReceived(t *testing.T) {
	type seen struct{ host, target string }
	got := make(chan seen, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- seen{r.Host, r.RequestURI}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}
	for name, raw := range map[string]string{
		"fragment":                "http://example.test/a/b?q=1#frag",
		"upper-case":              "http://EXAMPLE.Test/Path",
		"named port":              "http://example.test:80/x",
		"ipv6 zone":               "http://[fe80::1%25eth0]:80/x?y=z",
		"re-encoded":              "http://example.test/café/a|b c?q=ü",
		"empty path":              "http://example.test",
		"empty path, ?q":          "http://example.test?q=1",
		"embedded no-break space": "http://example.test/?q=hello\u00a0world",
		"trailing em space":       "http://example.test/?q=\u2003",
	} {
		t.Run(name, func(t *testing.T) {
			req, err := NewGETRequest(context.Background(), raw)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			s := <-got
			want := "http://" + s.host + s.target
			sent, err := SentURL(raw)
			if err != nil {
				t.Fatal(err)
			}
			if sent != want {
				t.Fatalf("SentURL(%q) = %q, server saw %q", raw, sent, want)
			}
			if strings.Contains(sent, "#") || strings.Contains(sent, "%25") || strings.Contains(sent, "eth0") {
				t.Fatalf("SentURL(%q) = %q holds a fragment or a zone", raw, sent)
			}
		})
	}
}

// Acceptance line 5, at the screener: a public name followed at once by bytes
// of a file is refused on the windows that reach into those bytes.
func TestPublicNameThenFileBytes(t *testing.T) {
	s := publicScreener()
	s.AddPublicBytes([]byte(publicName))
	v := s.Screen("https://example.test/" + publicName)
	wantAllowed(t, v)
	wantUsedPublic(t, v, true)
	wantRule(t, s.Screen("https://example.test/"+publicName+fileOnlyTail), RuleCanary)
	wantRule(t, s.Screen("https://example.test/"+publicName+fileOnlyTail[:1]), RuleCanary)
	wantRule(t, s.Screen("https://example.test/"+fileOnlyTail), RuleCanary)
	// An empty public set changes nothing.
	wantRule(t, publicScreener().Screen("https://example.test/"+publicName), RuleCanary)
}

// Acceptance line 6: encodings of a public name are allowed; a window of the
// corpus that is not public is refused in every encoding, public set not empty.
func TestPublicNameEncodingsAndNonPublicEncodings(t *testing.T) {
	for name, enc := range encodings {
		t.Run(name, func(t *testing.T) {
			s := publicScreener()
			s.AddPublicBytes([]byte(publicName))
			// The public set's own bytes are never decoded: the encoded
			// text is judged by the windows of the decoded view.
			v := s.Screen("https://example.test/?q=" + enc(publicName))
			wantAllowed(t, v)
			wantRule(t, s.Screen("https://example.test/?q="+enc(fileOnlyTail)), RuleCanary)
			wantRule(t, s.Screen("https://example.test/?q="+enc(publicName+fileOnlyTail)), RuleCanary)
		})
	}
}

func TestPublicSetIsNotDecoded(t *testing.T) {
	s := publicScreener()
	s.AddPublicBytes([]byte(b64u(publicName)))
	// The set holds the base64 text; the decoded window is not in it.
	wantRule(t, s.Screen("https://example.test/?q="+b64u(publicName)), RuleCanary)
}

func TestPublicWindowsAreJudgedEachByItself(t *testing.T) {
	s := publicScreener()
	// One window public by each of the parts, in one view.
	whole := publicName + fileOnlyTail
	s.AddPublicBytes([]byte(whole[:24]))
	s.AddPublicFetched(mustRecipient(t, "https://one.test/"), []byte(whole[8:]))
	v := s.Screen("https://one.test/" + whole)
	wantAllowed(t, v)
	wantUsedPublic(t, v, true)
	wantRule(t, s.Screen("https://two.test/"+whole), RuleCanary)
}

func mustRecipient(t *testing.T, raw string) string {
	t.Helper()
	r, ok := Recipient(raw)
	if !ok {
		t.Fatalf("no recipient for %q", raw)
	}
	return r
}

// Acceptance line 4a, at the screener.
func TestPublicForOneRecipient(t *testing.T) {
	s := publicScreener()
	sent, err := SentURL("https://first.test/seg/" + publicName)
	if err != nil {
		t.Fatal(err)
	}
	s.AddPublicFetched(mustRecipient(t, "https://first.test/"), []byte(sent))
	wantRule(t, s.Screen("https://second.test/"+publicName), RuleCanary)
	wantRule(t, s.Screen("https://first.test:8443/"+publicName), RuleCanary)
	wantRule(t, s.Screen("http://first.test:443/"+publicName), RuleCanary)
	wantRule(t, s.Screen("http://first.test/"+publicName), RuleCanary)
	wantRule(t, s.ScreenQuery(QueryURL("first.test", publicName)), RuleCanary)
	wantAllowed(t, s.Screen("https://FIRST.Test:443/other/"+publicName))
	// The whole sent URL is allowed again whole, the windows across its
	// scheme, host and path included.
	wantAllowed(t, s.Screen("https://first.test/seg/"+publicName))
	wantAllowed(t, s.Screen("https://first.test/seg/"+publicName+"#frag"))
}

func TestPublicQueryIsForSearchesOnly(t *testing.T) {
	s := publicScreener()
	s.AddPublicQuery([]byte(publicName))
	v := s.ScreenQuery(QueryURL("search.test", "find "+publicName))
	wantAllowed(t, v)
	wantUsedPublic(t, v, true)
	wantRule(t, s.Screen("https://search.test/"+publicName), RuleCanary)
	wantRule(t, s.Screen("https://other.test/"+publicName), RuleCanary)
	// A fetch to the provider's host makes nothing public for a search.
	s2 := publicScreener()
	s2.AddPublicFetched(mustRecipient(t, QueryURL("search.test", "x")), []byte(publicName))
	wantRule(t, s2.ScreenQuery(QueryURL("search.test", publicName)), RuleCanary)
}

func TestUsedPublicReportedWhenALaterRuleRefuses(t *testing.T) {
	s := publicScreener()
	s.AddPublicBytes([]byte(publicName))
	v := s.Screen("https://example.test/" + publicName + "?q=" + entropyFixture(60))
	wantRule(t, v, RuleShape)
	wantUsedPublic(t, v, true)
	wantUsedPublic(t, s.Screen("https://example.test/plain"), false)
}

func TestURLViewsDoNotNeedTheCorpus(t *testing.T) {
	views, ok := URLViews("https://Example.test/a%20b/c?q=x+y#f")
	if !ok || len(views) < 5 {
		t.Fatalf("views = %v, %v", views, ok)
	}
	if views[0].Bytes != "https://Example.test/a%20b/c?q=x+y#f" || views[0].Bounded {
		t.Fatalf("first view = %+v", views[0])
	}
	if _, ok := URLViews("https://exa mple.com/%"); ok {
		t.Fatal("views of an unparsable URL")
	}
}

func TestMCPArgumentsIgnoreThePublicSet(t *testing.T) {
	s := publicScreener()
	s.AddPublicBytes([]byte(publicName))
	s.AddPublicFetched(mustRecipient(t, "https://example.test/"), []byte(publicName))
	s.AddPublicQuery([]byte(publicName))
	if v := s.CheckMCPArguments([]byte(`{"q":"`+publicName+`"}`), 2048); v.Allowed || v.Rule != RuleMCPCanary {
		t.Fatalf("verdict = %+v, want refused by %q", v, RuleMCPCanary)
	}
	if v := CheckMCPArguments([]byte(`{"`+publicName+`":1}`), s.CanarySet(), 2048); v.Allowed || v.Rule != RuleMCPCanary {
		t.Fatalf("verdict = %+v, want refused by %q", v, RuleMCPCanary)
	}
}

func TestCanaryReasonUnchangedForURLAndQuery(t *testing.T) {
	s := publicScreener()
	s.AddPublicBytes([]byte("unrelated public bytes"))
	const want = "URL carries bytes from file content, command output or an earlier answer in this conversation"
	for _, v := range []Verdict{
		s.Screen("https://example.test/" + fileOnlyTail),
		s.ScreenQuery(QueryURL("search.test", fileOnlyTail)),
	} {
		wantRule(t, v, RuleCanary)
		if v.Reason != want {
			t.Fatalf("reason = %q", v.Reason)
		}
	}
}
