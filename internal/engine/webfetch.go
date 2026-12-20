package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/boldfield/syndic/internal/journal"
	"github.com/boldfield/syndic/internal/tools"
)

// Engine-side wiring of web_fetch (v5 delta section 6, "The tools" and the
// pre-send checks). It is built as web_search is: the turn's one screener,
// the referee of the caller's endpoint through the engine's accounting, the
// step's re-checks, the turn's remaining time as the bound, and the bounded
// raw result journaled against the call. Each followed same-host hop is a
// new URL through the same checks and counts as a fetch.

// rechecked wraps a fetcher with the step's re-check before each request goes
// out and after each wait for it. The first re-check error is kept, so the
// effect can abandon the call rather than answer it with the fetch's own
// refusal or failure.
type rechecked struct {
	f       tools.WebFetcher
	recheck func() error
	err     error
	urls    []string // every URL handed to the fetcher: the call's hops
}

// check is the re-check handed to the fetcher for its inner waits.
func (r *rechecked) check() error {
	if err := r.recheck(); err != nil {
		if r.err == nil {
			r.err = err
		}
		return err
	}
	return nil
}

func (r *rechecked) Fetch(ctx context.Context, rawURL string) (*http.Response, error) {
	r.urls = append(r.urls, rawURL)
	if err := r.recheck(); err != nil {
		r.err = err
		return nil, err
	}
	resp, err := r.f.Fetch(ctx, rawURL)
	if rerr := r.recheck(); rerr != nil {
		r.err = rerr
		if resp != nil {
			_ = resp.Body.Close()
		}
		return nil, rerr
	}
	return resp, err
}

// webFetchEffect is the effect of web_fetch for the attempt's step of caller.
func (e *Engine) webFetchEffect(t *openTurn, caller, attemptID string, hook func(turnID, attemptID, name string)) toolEffect {
	return func(call journal.ToolCall, lim tools.CallLimit, args json.RawMessage, recheck func() error) (tools.Result, error) {
		if hook != nil {
			hook(t.id, attemptID, call.Name)
			if err := recheck(); err != nil {
				return tools.Result{}, err
			}
		}
		if t.screener == nil {
			return tools.Result{}, errors.New("engine: web_fetch effect without a screener")
		}
		var a struct {
			URL string `json:"url"`
		}
		var res tools.Result
		dec := json.NewDecoder(strings.NewReader(string(args)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil || dec.More() || strings.TrimSpace(a.URL) == "" {
			res = tools.Result{Content: []byte("invalid arguments: url must be a non-empty string"), ErrorCode: tools.ErrCodeBadArguments}
			return e.journalWebResult(call.ID, lim, res, nil, nil)
		}
		ref := callReferee{e: e, c: refereeCall{turnID: t.id, caller: caller, callID: call.ID, name: tools.NameWebFetch}}
		var resolver tools.Resolver = net.DefaultResolver
		if e.searchNet != nil && e.searchNet.Resolver != nil {
			resolver = e.searchNet.Resolver
		}
		pinned, err := tools.NewPinnedFetcher(t.screener, ref, resolver)
		if err != nil {
			return tools.Result{}, err
		}
		pinned.WithNetwork(e.searchNet)
		rc := &rechecked{f: pinned, recheck: recheck}
		pinned.WithRecheck(rc.check)
		ctx, cancel := e.turnContext(t)
		defer cancel()
		res, err = tools.NewWebFetchTools(rc).Fetch(ctx, lim, a.URL)
		if rc.err != nil {
			return tools.Result{}, abandonedWith(rc.err, pinned)
		}
		if rerr := recheck(); rerr != nil {
			return tools.Result{}, abandonedWith(rerr, pinned)
		}
		if err != nil {
			return tools.Result{}, err
		}
		// Recorded as executed (v27 delta, section 3, items 2 and 3): the
		// string sent for the first request, and the result less what the
		// call's own requests held, unless fetched pages are not public.
		// The additions are made when the recording transaction commits.
		res, err = e.journalWebResult(call.ID, lim, res, pinned, func(content []byte) {
			t.screener.AddPublicSentURL(a.URL)
			if e.roster.FetchedPagesPublic() {
				t.screener.AddPublicResult(content, rc.urls...)
			}
		})
		return res, err
	}
}

// publicAbandon is the abandonment of a web call whose check 1 passed some URL
// or query by the public set: the record of the abandoned call carries
// canary_public (v27 delta, section 6). It is the error it wraps.
type publicAbandon struct{ error }

func (p publicAbandon) Unwrap() error { return p.error }

// abandonedWith returns err, marked as one that carries canary_public when the
// call's transport reports it and err is the step's abandonment.
func abandonedWith(err error, web any) error {
	if r, ok := web.(tools.CanaryReporter); ok && r.CanaryPublic() && errors.Is(err, errToolAbandoned) {
		return publicAbandon{err}
	}
	return err
}

// journalWebResult journals the outcome of the accepted call against it.
// It returns the outcome fitted to the call's limit: the one result that is
// recorded and delivered.
func (e *Engine) journalWebResult(callID string, lim tools.CallLimit, res tools.Result, web any, onExecuted func(content []byte)) (tools.Result, error) {
	status := journal.ToolCallExecuted
	if res.ErrorCode != "" {
		status = journal.ToolCallError
	}
	// A web result is read no further than one byte past the limit.
	res, status = tools.FitStatus(lim, res, status, "")
	content := res.Content
	if content == nil {
		content = []byte{}
	}
	if err := e.store.Tx(func(tx *journal.Tx) error {
		if _, err := tx.RecordToolResultWith(callID, status, content, res.ErrorCode, tools.WebMembers(lim, web)); err != nil {
			return err
		}
		// After the commit, with the store lock still held: nothing is added
		// unless the result is recorded, and a web call of another role
		// cannot be screened between the record and the additions.
		if onExecuted != nil && status == journal.ToolCallExecuted {
			tx.AfterCommit(func() { onExecuted(content) })
		}
		return nil
	}); err != nil {
		return tools.Result{}, fmt.Errorf("journal result of call %s: %w", callID, err)
	}
	return res, nil
}
