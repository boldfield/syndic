package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// Error codes of the web fetch tool.
const (
	ErrCodeRefused       = "refused"
	ErrCodeRedirectLimit = "redirect_limit"
	ErrCodeFetch         = "fetch_error"
	ErrCodeHTTPStatus    = "http_error"
)

// maxRedirectHops is the number of same-host redirects followed; the next one
// is refused (v5 delta section 6, pre-send check 3).
const maxRedirectHops = 3

// RuleRedirectLimit names the rule that refuses a redirect past the hop limit.
const RuleRedirectLimit = "redirect_limit"

// WebFetcher sends one screened, refereed GET. *PinnedFetcher is the
// production implementation and owns screening, the referee, address
// validation and pinning, so WebFetchTools adds none of them: each hop is
// passed to Fetch exactly once and counted exactly once.
type WebFetcher interface {
	Fetch(ctx context.Context, rawURL string) (*http.Response, error)
}

// WebFetchTools implements the GET fetch tool.
type WebFetchTools struct {
	fetcher WebFetcher
}

// NewWebFetchTools returns the fetch tool. The result limit is passed with each
// call to Fetch.
func NewWebFetchTools(f WebFetcher) *WebFetchTools {
	return &WebFetchTools{fetcher: f}
}

// fetchTooLarge is the too_large error of a fetch over limit bytes.
func fetchTooLarge(limit int) Result {
	r := fetchError(ErrCodeTooLarge, "result too large: more than %d bytes", limit)
	r.Oversize = fmt.Sprintf("more than %d bytes", limit)
	return r
}

func fetchError(code, format string, a ...any) Result {
	return Result{Content: []byte(fmt.Sprintf(format, a...)), ErrorCode: code}
}

// Fetch retrieves rawURL. A redirect to the same host is followed through the
// fetcher as a new URL, so every check repeats; after three followed hops the
// next redirect is refused. A redirect to another host is returned as data and
// never followed. A result over the size limit is an error stating the limit.
func (t *WebFetchTools) Fetch(ctx context.Context, lim CallLimit, rawURL string) (Result, error) {
	limitBytes := lim.Effective()
	cur := rawURL
	for hop := 0; ; hop++ {
		curURL, err := url.Parse(cur)
		if err != nil {
			return fetchError(ErrCodeBadArguments, "URL does not parse"), nil
		}
		resp, err := t.fetcher.Fetch(ctx, cur)
		if err != nil {
			var r *RefusalError
			if errors.As(err, &r) {
				if hop > 0 {
					return fetchError(ErrCodeRefused, "fetch refused: %s (redirect target not fetched: %s)", r.Error(), cur), nil
				}
				return fetchError(ErrCodeRefused, "fetch refused: %s", r.Error()), nil
			}
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			return fetchError(ErrCodeFetch, "fetch failed"), nil
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			_ = resp.Body.Close()
			if loc == "" {
				return fetchError(ErrCodeHTTPStatus, "HTTP status %d without a Location", resp.StatusCode), nil
			}
			next, err := curURL.Parse(loc)
			if err != nil {
				return fetchError(ErrCodeFetch, "redirect target does not parse"), nil
			}
			curHost, _ := canonicalHost(curURL)
			nextHost, _ := canonicalHost(next)
			if curHost != nextHost {
				msg := "redirect to a different host (not followed): " + next.String()
				if len(msg) > limitBytes {
					return fetchTooLarge(limitBytes), nil
				}
				return Result{Content: []byte(msg)}, nil
			}
			if hop >= maxRedirectHops {
				return fetchError(ErrCodeRedirectLimit, "fetch refused: rule %s: redirect limit reached: more than %d redirects (redirect target not fetched: %s)", RuleRedirectLimit, maxRedirectHops, next.String()), nil
			}
			cur = next.String()
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limitBytes)+1))
		_ = resp.Body.Close()
		if err != nil {
			return fetchError(ErrCodeFetch, "reading the response failed"), nil
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body = []byte(fmt.Sprintf("HTTP status %d\n%s", resp.StatusCode, body))
			if len(body) > limitBytes {
				return fetchTooLarge(limitBytes), nil
			}
			return Result{Content: body, ErrorCode: ErrCodeHTTPStatus}, nil
		}
		if len(body) > limitBytes {
			return fetchTooLarge(limitBytes), nil
		}
		return Result{Content: body}, nil
	}
}
