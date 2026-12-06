package tools

import (
	"context"
	"net/http"
	"net/url"
)

const (
	// braveProviderName is the value [tools.web.search].provider selects the
	// Brave Search provider by.
	braveProviderName = "brave"
	// bravePath is Brave's web search endpoint.
	bravePath = "/res/v1/web/search"
	// braveTokenHeader carries the subscription key, Brave's only required
	// header.
	braveTokenHeader = "X-Subscription-Token"

	// braveResultCount asks for ten web results: with no extra excerpts or
	// markup it keeps the reply well inside the default result limit, and the
	// reply is what the model reads.
	braveResultCount = "10"
	// braveResultFilter asks for web results only, so the reply holds no other
	// result kinds for the model to read.
	braveResultFilter = "web"
	// braveTextDecorations is off so snippets carry no <strong> markup.
	braveTextDecorations = "false"
	// braveExtraSnippets is off so a result carries no further excerpts, which
	// keeps the reply small.
	braveExtraSnippets = "false"
)

// BraveProvider is the Brave Search provider of web_search: it renders a query
// as one GET to Brave's web search endpoint. The query is sent as given; a
// query Brave refuses is Brave's to refuse.
type BraveProvider struct{}

// Name is the value [tools.web.search].provider selects this provider by.
func (BraveProvider) Name() string { return braveProviderName }

// Request renders query as the GET request to https://<host>/res/v1/web/search
// with the credential in the X-Subscription-Token header and nowhere else. It
// sets no Accept-Encoding, so the transport asks for and undoes compression.
func (BraveProvider) Request(ctx context.Context, host, query, credential string) (*http.Request, error) {
	params := url.Values{}
	params.Set("q", query)
	params.Set("count", braveResultCount)
	params.Set("result_filter", braveResultFilter)
	params.Set("text_decorations", braveTextDecorations)
	params.Set("extra_snippets", braveExtraSnippets)
	target := url.URL{Scheme: searchScheme, Host: host, Path: bravePath, RawQuery: params.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(braveTokenHeader, credential)
	req.Header.Set("Accept", "application/json")
	return req, nil
}
