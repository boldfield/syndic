package openai

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/transport"
)

const checkListBody = `{"object":"list","data":[{"id":"m","object":"model"},{"id":"n","object":"model"}]}`

func checkAdapter(url string) *Adapter {
	return classAdapter(url, func(p *config.EndpointProfile) {
		p.Auth = &config.SecretRef{Source: "env", Name: "test-secret"}
	})
}

// "A probe step's result and a health check's result carry the same class and
// wait as a completion with the same response."
func TestCheckModelsClassAndWaitMatchCompletionAndProbe(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		headers map[string]string
		// body is sent on every route; when ok is set, each route instead
		// gets a body it can use.
		body string
		ok   bool
		want transport.FailureClass
	}{
		{"429 retry-after", 429, map[string]string{"Retry-After": "7"}, `{}`, false, transport.FailureClassThrottled},
		{"429 retry-after-ms no-retry", 429, map[string]string{"Retry-After-Ms": "1500", "X-Should-Retry": "false"}, `{}`, false, transport.FailureClassThrottled},
		{"429 rate-limit reset", 429, map[string]string{"X-Ratelimit-Remaining-Requests": "0", "X-Ratelimit-Reset-Requests": "6m0s"}, `{}`, false, transport.FailureClassThrottled},
		{"429 unbounded", 429, map[string]string{"Retry-After": "99999999999999999999999"}, `{}`, false, transport.FailureClassThrottled},
		{"503 retry-after", 503, map[string]string{"Retry-After": "3"}, `{}`, false, transport.FailureClassThrottled},
		{"quota marker", 429, nil, `{"error":{"code":"insufficient_quota"}}`, false, transport.FailureClassQuota},
		{"402", 402, nil, `{}`, false, transport.FailureClassQuota},
		{"500", 500, map[string]string{"X-Should-Retry": "false"}, `{}`, false, transport.FailureClassServerFault},
		{"502", 502, nil, `{}`, false, transport.FailureClassUncertain},
		{"504", 504, nil, `{}`, false, transport.FailureClassUncertain},
		{"401", 401, nil, `{}`, false, transport.FailureClassRejectedConfig},
		{"404", 404, nil, `{}`, false, transport.FailureClassRejectedConfig},
		{"400", 400, nil, `{}`, false, transport.FailureClassRejectedRequest},
		{"2xx unparsable", 200, map[string]string{"Retry-After": "2"}, `not json`, false, transport.FailureClassBadResponse},
		{"2xx usable with wait and no-retry", 200, map[string]string{"Retry-After": "7", "X-Should-Retry": "false"}, "", true, transport.FailureClassNone},
		{"2xx usable", 200, nil, "", true, transport.FailureClassNone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range c.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(c.status)
				body := c.body
				if c.ok {
					body = classOKBody
					if strings.HasSuffix(r.URL.Path, "/models") {
						body = checkListBody
					}
				}
				_, _ = w.Write([]byte(body))
			})
			a := checkAdapter(s.URL)

			check, err := a.CheckModels(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			comp, err := a.Complete(context.Background(), classReq())
			if err != nil {
				t.Fatal(err)
			}
			var probe *transport.ProbeResponse
			_, _ = a.Probe(context.Background(), "t", "m", transport.ProbeOptions{
				Timeout: 10 * time.Second,
				AfterResponse: func(r transport.ProbeResponse) bool {
					probe = &r
					return false
				},
			})
			if probe == nil || probe.Step != "models" {
				t.Fatalf("probe models step not seen: %+v", probe)
			}

			if check.FailureClass != c.want {
				t.Errorf("check class = %q, want %q", check.FailureClass, c.want)
			}
			if check.Status != c.status {
				t.Errorf("check status = %d, want %d", check.Status, c.status)
			}
			if comp.FailureClass != check.FailureClass || probe.FailureClass != check.FailureClass {
				t.Errorf("class: completion %q, probe %q, check %q", comp.FailureClass, probe.FailureClass, check.FailureClass)
			}
			if comp.ServerWait != check.ServerWait || probe.ServerWait != check.ServerWait {
				t.Errorf("wait: completion %+v, probe %+v, check %+v", comp.ServerWait, probe.ServerWait, check.ServerWait)
			}
			if comp.NoRetry != check.NoRetry || probe.NoRetry != check.NoRetry {
				t.Errorf("no-retry: completion %v, probe %v, check %v", comp.NoRetry, probe.NoRetry, check.NoRetry)
			}
			if len(c.headers) > 0 && check.ServerWait.Kind == transport.ServerWaitAbsent && !check.NoRetry {
				t.Errorf("headers %v read as neither a wait nor no-retry", c.headers)
			}
		})
	}
}

func TestCheckModelsSendsOneGetToModelsRouteWithCredential(t *testing.T) {
	var hits atomic.Int32
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("request %s %s, want GET /v1/models", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer s" {
			t.Errorf("Authorization = %q, want the endpoint credential", got)
		}
		if b, _ := io.ReadAll(r.Body); len(b) != 0 {
			t.Errorf("check sent a body: %q", b)
		}
		_, _ = w.Write([]byte(checkListBody))
	})
	res, err := checkAdapter(s.URL + "/v1").CheckModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Errorf("requests = %d, want 1", hits.Load())
	}
	want := transport.ModelsCheck{Status: 200, OK: true, Usable: true, Listed: true, Models: []string{"m", "n"}}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("check = %+v, want %+v", res, want)
	}
}

func TestCheckModelsFollowsNoRedirect(t *testing.T) {
	var hits atomic.Int32
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/models" {
			http.Redirect(w, r, "/elsewhere/models", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte(checkListBody))
	})
	res, err := checkAdapter(s.URL).CheckModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Errorf("requests = %d, want 1", hits.Load())
	}
	if res.Status != http.StatusTemporaryRedirect || res.OK || res.Listed || res.FailureClass != transport.FailureClassRejectedConfig {
		t.Errorf("check = %+v, want an unfollowed 307 classed rejected_config", res)
	}
}

func TestCheckModelsUsable(t *testing.T) {
	for _, c := range []struct {
		status int
		usable bool
	}{{404, false}, {405, false}, {501, false}, {200, true}, {401, true}, {429, true}, {500, true}} {
		s := serve(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(checkListBody))
		})
		res, err := checkAdapter(s.URL).CheckModels(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if res.Usable != c.usable || res.OK != (c.status == 200) {
			t.Errorf("status %d: usable %v ok %v, want usable %v", c.status, res.Usable, res.OK, c.usable)
		}
		if c.status != 200 && res.Listed {
			t.Errorf("status %d: listed", c.status)
		}
	}
}

func TestCheckModelsListed(t *testing.T) {
	cases := map[string]struct {
		body string
		want []string
	}{
		"openai":         {checkListBody, []string{"m", "n"}},
		"no further":     {`{"data":[{"id":"m"}],"has_more":false,"first_id":"m","last_id":"m"}`, []string{"m"}},
		"null next page": {`{"data":[{"id":"m"}],"next_page":null}`, []string{"m"}},
		"empty list":     {`{"data":[]}`, []string{}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(c.body)) })
			res, err := checkAdapter(s.URL).CheckModels(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !res.Listed || !reflect.DeepEqual(res.Models, c.want) || res.FailureClass != transport.FailureClassNone {
				t.Errorf("check = %+v, want listed %v", res, c.want)
			}
		})
	}
}

func TestCheckModelsNotListed(t *testing.T) {
	cases := map[string]string{
		"not json":            `not json`,
		"top-level array":     `[{"id":"m"}]`,
		"null":                `null`,
		"no data":             `{"object":"list"}`,
		"data null":           `{"data":null}`,
		"data object":         `{"data":{"id":"m"}}`,
		"data string":         `{"data":"m"}`,
		"entry null":          `{"data":[null]}`,
		"entry string":        `{"data":["m"]}`,
		"entry without id":    `{"data":[{"object":"model"}]}`,
		"entry null id":       `{"data":[{"id":null}]}`,
		"entry numeric id":    `{"data":[{"id":7}]}`,
		"entry empty id":      `{"data":[{"id":""}]}`,
		"one bad entry":       `{"data":[{"id":"m"},{"id":3}]}`,
		"has more":            `{"data":[{"id":"m"}],"has_more":true}`,
		"has more not bool":   `{"data":[{"id":"m"}],"has_more":"no"}`,
		"has more null":       `{"data":[{"id":"m"}],"has_more":null}`,
		"next page token":     `{"data":[{"id":"m"}],"next_page_token":"abc"}`,
		"next cursor":         `{"data":[{"id":"m"}],"next_cursor":"abc"}`,
		"next link":           `{"data":[{"id":"m"}],"next":"/models?after=m"}`,
		"cut by the bound":    `{"data":[{"id":"m"}],"pad":"` + strings.Repeat("a", modelsCheckBodyLimit) + `"}`,
		"quota marker on 2xx": `{"data":[{"id":"m"}],"error":{"code":"insufficient_quota"}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) })
			res, err := checkAdapter(s.URL).CheckModels(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if res.Listed || res.Models != nil {
				t.Errorf("check = %+v, want not listed", res)
			}
			if !res.OK || !res.Usable {
				t.Errorf("check = %+v, want an ok, usable 2xx", res)
			}
		})
	}
}

// countingReader counts the bytes read from it.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestCheckModelsReadsAtMostTheBound(t *testing.T) {
	for _, size := range []int{modelsCheckBodyLimit - 1, modelsCheckBodyLimit, 2 * modelsCheckBodyLimit} {
		for _, declared := range []bool{false, true} {
			src := &countingReader{r: bytes.NewReader(make([]byte, size))}
			resp := &http.Response{Body: io.NopCloser(src), ContentLength: -1}
			if declared {
				resp.ContentLength = int64(size)
			}
			body, over, err := readCheckBody(resp)
			if err != nil {
				t.Fatal(err)
			}
			if src.n > modelsCheckBodyLimit {
				t.Errorf("size %d: read %d bytes, more than %d", size, src.n, modelsCheckBodyLimit)
			}
			wantOver := size > modelsCheckBodyLimit || (size == modelsCheckBodyLimit && !declared)
			if over != wantOver || len(body) != min(size, modelsCheckBodyLimit) {
				t.Errorf("size %d declared %v: over %v len %d, want over %v", size, declared, over, len(body), wantOver)
			}
		}
	}
}

func TestCheckModelsBodyCutIsUncertain(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[],"pad":"` + strings.Repeat("a", 2*modelsCheckBodyLimit) + `"}`))
	})
	res, err := checkAdapter(s.URL).CheckModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.FailureClass != transport.FailureClassUncertain || res.Listed {
		t.Errorf("check = %+v, want uncertain and not listed", res)
	}
}

func TestCheckModelsUnsent(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) { t.Error("sent") })
	a := classAdapter(s.URL, func(p *config.EndpointProfile) {
		p.Auth = &config.SecretRef{Source: "env", Name: "missing"}
	})
	res, err := a.CheckModels(context.Background())
	if !errors.Is(err, transport.ErrNotSent) || res.FailureClass != transport.FailureClassLocal {
		t.Errorf("check = %+v, err %v; want local and ErrNotSent", res, err)
	}
}

func TestCheckModelsUnreachable(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()
	res, err := checkAdapter(url).CheckModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.FailureClass != transport.FailureClassUnreachable || res.Status != 0 || res.OK {
		t.Errorf("check = %+v, want unreachable with no status", res)
	}
}

func TestCheckModelsEngineCancelledHasNoClass(t *testing.T) {
	arrived := make(chan struct{})
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-arrived
		cancel()
	}()
	res, err := checkAdapter(s.URL).CheckModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.FailureClass != transport.FailureClassNone || res.Status != 0 || res.OK {
		t.Errorf("check = %+v, want no class and no status", res)
	}
}
