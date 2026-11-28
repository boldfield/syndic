package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/boldfield/syndic/internal/transport"
)

const (
	// modelsCheckTimeout bounds one health check, body read included.
	modelsCheckTimeout = 10 * time.Second
	// modelsCheckBodyLimit is the most of a check's body that is read.
	modelsCheckBodyLimit = 1 << 20
)

// nextPageKeys are the top-level fields by which a model list says there is
// a further page. has_more is the OpenAI and Claude form; the others are
// cursor forms other gateways use.
var nextPageKeys = []string{"next_page", "next_page_token", "next_cursor", "next"}

// CheckModels sends one GET to the endpoint's models route with its
// credential, a 10 s timeout and at most 1 MiB of body read (v10 delta
// section 4, "Recovery"). It follows no redirect, sends no completion and
// records no evidence. The response is classed as a probe's models step is.
func (a *Adapter) CheckModels(ctx context.Context) (transport.ModelsCheck, error) {
	out := transport.ModelsCheck{Usable: true}

	baseURL, err := url.Parse(a.profile.BaseURL)
	if err != nil {
		return notSent(out, err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, modelsCheckTimeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL.JoinPath("/models").String(), nil)
	if err != nil {
		return notSent(out, err)
	}
	secrets, err := a.resolveAuthHeaders(httpReq)
	if err != nil {
		return notSent(out, err)
	}

	// One GET: a redirect is answered as received, never followed.
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := client.Do(httpReq)
	if err != nil {
		in := transport.ClassifyInput{Err: err, EngineCancelled: errors.Is(ctx.Err(), context.Canceled)}
		switch {
		case isDeadlineExceededErr(err):
			in.TransportStatus = transport.TransportStatusTimeout
		case isConnectionResetErr(err):
			in.TransportStatus = transport.TransportStatusReset
		case isConnectionRefusedOrDNSErr(err):
			in.TransportStatus = transport.TransportStatusUnreachable
		}
		out.FailureClass = transport.Classify(in)
		return out, nil
	}

	body, over, readErr := readCheckBody(resp)
	readErr = errors.Join(readErr, resp.Body.Close())

	out.Status = resp.StatusCode
	out.FailureClass = a.responseClass(resp, body, over, modelsUsable, readErr)
	out.ServerWait = readServerWait(resp.StatusCode, resp.Header, time.Now())
	out.NoRetry = readNoRetry(resp.Header)
	out.OK = resp.StatusCode >= 200 && resp.StatusCode < 300
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		out.Usable = false
	}
	if out.OK && out.FailureClass == transport.FailureClassNone {
		if models, ok := parseModelList(body); ok {
			for i, m := range models {
				models[i], _ = transport.Scrub(m, secrets)
			}
			out.Listed, out.Models = true, models
		}
	}
	return out, nil
}

// notSent is the result of a check refused before any request was made.
func notSent(out transport.ModelsCheck, err error) (transport.ModelsCheck, error) {
	err = fmt.Errorf("%w: %w", transport.ErrNotSent, err)
	out.FailureClass = transport.Classify(transport.ClassifyInput{Err: err})
	return out, err
}

// readCheckBody reads at most modelsCheckBodyLimit bytes of resp's body. A
// body that fills the bound is cut unless its declared length says it ended
// there, since telling the two apart would mean reading past the bound.
func readCheckBody(resp *http.Response) ([]byte, bool, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, modelsCheckBodyLimit))
	over := len(body) == modelsCheckBodyLimit && resp.ContentLength != modelsCheckBodyLimit
	return body, over, err
}

// parseModelList reads a models listing: a JSON object whose data is an array
// of objects each with a non-empty string id, and that shows no further page.
// It reports false for anything else.
func parseModelList(body []byte) ([]string, bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil || top == nil {
		return nil, false
	}
	if raw, ok := top["has_more"]; ok {
		var more bool
		if json.Unmarshal(raw, &more) != nil || isJSONNull(raw) || more {
			return nil, false
		}
	}
	for _, k := range nextPageKeys {
		if raw, ok := top[k]; ok && !isJSONNull(raw) && !bytes.Equal(bytes.TrimSpace(raw), []byte(`""`)) {
			return nil, false
		}
	}
	raw, ok := top["data"]
	if !ok || isJSONNull(raw) {
		return nil, false
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil, false
	}
	models := make([]string, 0, len(entries))
	for _, e := range entries {
		var entry map[string]json.RawMessage
		if json.Unmarshal(e, &entry) != nil || entry == nil {
			return nil, false
		}
		rawID, ok := entry["id"]
		if !ok || isJSONNull(rawID) {
			return nil, false
		}
		var id string
		if json.Unmarshal(rawID, &id) != nil || id == "" {
			return nil, false
		}
		models = append(models, id)
	}
	return models, true
}

// isJSONNull reports whether raw is the JSON literal null, which decodes into
// any Go value without error.
func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
