package tools

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const braveTestHost = "api.search.brave.com"

const braveAwkwardQuery = "go testing & a=b #frag café\nsecond line"

func TestBraveProviderName(t *testing.T) {
	if got := (BraveProvider{}).Name(); got != "brave" {
		t.Fatalf("Name = %q, want brave", got)
	}
}

func TestBraveRequestShape(t *testing.T) {
	for _, host := range []string{braveTestHost, "other.test"} {
		req, err := BraveProvider{}.Request(context.Background(), host, braveAwkwardQuery, searchCred)
		if err != nil {
			t.Fatal(err)
		}
		if req.Method != http.MethodGet {
			t.Fatalf("method %s", req.Method)
		}
		if req.URL.Scheme != "https" || req.URL.Host != host || req.URL.Path != "/res/v1/web/search" {
			t.Fatalf("url %s", req.URL)
		}
		q := req.URL.Query()
		want := map[string]string{"q": braveAwkwardQuery, "count": "10", "result_filter": "web", "text_decorations": "false", "extra_snippets": "false"}
		if len(q) != len(want) {
			t.Fatalf("parameters %v, want exactly %v", q, want)
		}
		for k, v := range want {
			if got := q[k]; len(got) != 1 || got[0] != v {
				t.Fatalf("parameter %s = %q, want %q", k, got, v)
			}
		}
		if req.Header.Get("X-Subscription-Token") != searchCred || req.Header.Get("Accept") != "application/json" {
			t.Fatalf("headers %v", req.Header)
		}
		if _, ok := req.Header["Accept-Encoding"]; ok {
			t.Fatal("Accept-Encoding is set")
		}
		if req.Body != nil && req.Body != http.NoBody {
			t.Fatal("request has a body")
		}
		if strings.Contains(req.URL.String(), searchCred) {
			t.Fatal("credential in URL")
		}
	}
}

// braveServer stands in for Brave: it records requests and answers with
// status and body, gzip-compressed when the request asked for it and gz is set.
type braveServer struct {
	ts   *httptest.Server
	mu   sync.Mutex
	seen []*http.Request
}

func newBraveServer(t *testing.T, status int, body string, gz bool) *braveServer {
	t.Helper()
	bs := &braveServer{}
	bs.ts = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bs.mu.Lock()
		bs.seen = append(bs.seen, r.Clone(context.Background()))
		bs.mu.Unlock()
		if gz && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			var buf bytes.Buffer
			zw := gzip.NewWriter(&buf)
			_, _ = zw.Write([]byte(body))
			_ = zw.Close()
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(status)
			_, _ = w.Write(buf.Bytes())
			return
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(bs.ts.Close)
	return bs
}

func (bs *braveServer) requests() []*http.Request {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	return append([]*http.Request(nil), bs.seen...)
}

func braveSearcher(t *testing.T, bs *braveServer, allow bool) *PinnedSearcher {
	t.Helper()
	return braveSearcherWith(t, bs, screenerWith(t, "context "+canaryText+" context"), allow)
}

func braveSearcherWith(t *testing.T, bs *braveServer, screener *URLScreener, allow bool) *PinnedSearcher {
	t.Helper()
	ps, err := NewPinnedSearcher(screener, &stubReferee{allow: allow}, BraveProvider{}, braveTestHost,
		func() (string, error) { return searchCred, nil },
		&SearchNetwork{
			Resolver: &stubResolver{addrs: map[string][]string{braveTestHost: {"93.184.216.34"}}},
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, bs.ts.Listener.Addr().String())
			},
			TLSConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // the test server's certificate is self-signed
		})
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func TestBravePassesPinnedSearcherRules(t *testing.T) {
	bs := newBraveServer(t, 200, `{"web":{"results":[]}}`, false)
	ps := braveSearcher(t, bs, true)
	resp, err := ps.Search(context.Background(), braveAwkwardQuery, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	seen := bs.requests()
	if len(seen) != 1 {
		t.Fatalf("%d requests", len(seen))
	}
	r := seen[0]
	if r.Method != http.MethodGet || r.URL.Path != "/res/v1/web/search" || r.Header.Get("X-Subscription-Token") != searchCred {
		t.Fatalf("request %s %s %v", r.Method, r.URL, r.Header)
	}
	q := r.URL.Query()
	if len(q) != 5 || q.Get("q") != braveAwkwardQuery || q.Get("count") != "10" || q.Get("result_filter") != "web" ||
		q.Get("text_decorations") != "false" || q.Get("extra_snippets") != "false" {
		t.Fatalf("parameters %v", q)
	}
	if strings.Contains(r.RequestURI, searchCred) {
		t.Fatal("credential in the request line")
	}
}

func TestBraveThroughWebSearchTools(t *testing.T) {
	const jsonBody = `{"web":{"results":[{"title":"Go","url":"https://go.dev","description":"The Go language"}]}}`
	run := func(t *testing.T, status int, body string, limit int) (Result, string) {
		t.Helper()
		f := newSearchFixture(t)
		if limit > 0 {
			f.lim = CallLimit{Bytes: limit}
		}
		bs := newBraveServer(t, status, body, true)
		ws := NewWebSearchTools(f.j, braveSearcher(t, bs, true))
		res, tc, err := f.run(ws, `{"query":"go testing"}`, nil)
		if err != nil {
			t.Fatal(err)
		}
		stored := ""
		if tc.Result != nil {
			b, _ := f.j.Content(tc.Result.ResultSHA256)
			stored = string(b)
		}
		return res, stored
	}

	t.Run("gzip body is journaled uncompressed", func(t *testing.T) {
		res, stored := run(t, 200, jsonBody, 0)
		if string(res.Content) != jsonBody || stored != jsonBody {
			t.Fatalf("result %q journaled %q", res.Content, stored)
		}
	})
	for _, status := range []int{422, 429} {
		t.Run(fmt.Sprint("status ", status), func(t *testing.T) {
			res, stored := run(t, status, `{"error":"detail-from-brave"}`, 0)
			want := fmt.Sprintf("HTTP status %d from the search provider", status)
			if !strings.Contains(string(res.Content), want) || strings.Contains(stored, "detail-from-brave") {
				t.Fatalf("result %q journaled %q", res.Content, stored)
			}
		})
	}
	t.Run("oversize", func(t *testing.T) {
		res, _ := run(t, 200, jsonBody, 20)
		if !strings.Contains(string(res.Content), "over the result limit of 20 bytes") {
			t.Fatalf("result %q", res.Content)
		}
	})
}

func TestBraveRefusedAndDeniedQueriesReachNoServer(t *testing.T) {
	bs := newBraveServer(t, 200, `{}`, false)
	ps := braveSearcher(t, bs, false)
	if _, err := ps.Search(context.Background(), "go testing", nil); err == nil {
		t.Fatal("referee deny was not an error")
	}
	allowing := braveSearcher(t, bs, true)
	_, err := allowing.Search(context.Background(), "please find "+canaryText+" online", nil)
	wantRefusal(t, err, RuleCanary)
	if n := len(bs.requests()); n != 0 {
		t.Fatalf("%d requests reached the server", n)
	}
}
