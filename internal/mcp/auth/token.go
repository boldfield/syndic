package auth

// Use and refresh of a login's tokens (v9 delta, section 7, "Use and
// refresh" and "Generations"). The access token goes to the configured server
// and nowhere else; the refresh token and any client secret go only to the
// recorded issuer's token endpoint, over the connections discovery uses. An
// expired access token is refreshed before a call under one lock for the
// credential, and a new refresh token is stored before the new access token
// is returned. A refresh keeps the login's generation. Nothing here opens a
// login or sends a call, so nothing here can send a call a second time.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/boldfield/syndic/internal/mcp"
	"github.com/boldfield/syndic/internal/secretstore"
)

// expirySkew is how long before its expiry an access token counts as expired.
const expirySkew = 30 * time.Second

// ErrLoginUnusable is wrapped by every error that says the login cannot be
// used: none is stored, the issuer rejected a refresh, the resource names
// another issuer, or the stored record is not this server's. The operator
// must run `syndic mcp login`; the engine does not.
var ErrLoginUnusable = errors.New("login is unusable: run syndic mcp login")

// MissingScopeError is the reply that the token lacks a scope. The engine
// requests no further scope by itself.
type MissingScopeError struct {
	// Scope is the scope the server named, possibly empty.
	Scope string
}

func (e *MissingScopeError) Error() string {
	if e.Scope == "" {
		return "the server says the login's token lacks a scope it needs"
	}
	return fmt.Sprintf("the server says the login's token lacks scope %q", e.Scope)
}

// LoginRef names the stored tokens of one login: the issuer, the resource and
// the client identifier together.
type LoginRef struct {
	Issuer, Resource, ClientID string
}

// FindLogin returns the login stored for resource, a server's URL, reading
// only the store. Of several, from two issuers or two clients, the latest
// completed is in force; it is returned even when it is unusable, so an older
// login is never used in its place. found is false when none is stored.
func FindLogin(store *secretstore.Store, resource string) (ref LoginRef, found bool, err error) {
	keys, err := store.Keys(LoginKind)
	if err != nil {
		return LoginRef{}, false, fmt.Errorf("read logins: %w", err)
	}
	var latest time.Time
	for _, k := range keys {
		if len(k) != 4 || k[2] != resource {
			continue
		}
		raw, _, err := store.Get(k)
		if errors.Is(err, secretstore.ErrNotFound) {
			continue
		}
		if err != nil {
			return LoginRef{}, false, fmt.Errorf("read login: %w", err)
		}
		var t Tokens
		if json.Unmarshal(raw, &t) != nil {
			continue
		}
		cand := LoginRef{Issuer: k[1], Resource: k[2], ClientID: k[3]}
		if !found || t.LoggedIn.After(latest) || (t.LoggedIn.Equal(latest) && refLess(cand, ref)) {
			ref, latest, found = cand, t.LoggedIn, true
		}
	}
	return ref, found, nil
}

// refLess orders refs of logins completed at the same instant, so the choice
// does not depend on the store's order.
func refLess(a, b LoginRef) bool {
	if a.Issuer != b.Issuer {
		return a.Issuer < b.Issuer
	}
	return a.ClientID < b.ClientID
}

// TokenSource supplies the access token of one login. A Discoverer belongs to
// one TokenSource; calls to Header and Refresh are serialized by the lock of
// the credential, which is shared by every TokenSource of that credential in
// this process.
type TokenSource struct {
	d     *Discoverer
	store *secretstore.Store
	ref   LoginRef
	key   []string
	// OnToken, when set, is given every token and client secret this source
	// loads or receives, for the scrub list.
	OnToken func(values ...string)
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// NewTokenSource returns the source for the login ref, stored in store, of
// the server d belongs to.
func NewTokenSource(d *Discoverer, store *secretstore.Store, ref LoginRef) *TokenSource {
	return &TokenSource{d: d, store: store, ref: ref, key: LoginKey(ref.Issuer, ref.Resource, ref.ClientID)}
}

var credentialLocks sync.Map

// lockFor is the one lock of a credential.
func lockFor(key []string) *sync.Mutex {
	b, _ := json.Marshal(key)
	m, _ := credentialLocks.LoadOrStore(string(b), &sync.Mutex{})
	return m.(*sync.Mutex)
}

func (s *TokenSource) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *TokenSource) scrub(values ...string) {
	if s.OnToken != nil {
		s.OnToken(values...)
	}
}

func unusable(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrLoginUnusable, fmt.Sprintf(format, args...))
}

// Refresh makes the login ready for a call: it checks the stored login and
// refreshes an expired access token. It fits mcp.CallOptions.Refresh.
func (s *TokenSource) Refresh(ctx context.Context) error {
	_, err := s.Header(ctx)
	return err
}

// Header returns the value of the Authorization header for a call to the
// configured server, after the checks and any refresh.
func (s *TokenSource) Header(ctx context.Context) (string, error) {
	return s.header(ctx, true)
}

// header is Header; checkMeta says whether to read the server's metadata first.
func (s *TokenSource) header(ctx context.Context, checkMeta bool) (string, error) {
	// The metadata is read before the credential's lock is taken, so a slow
	// server delays only its own listing or call.
	if checkMeta {
		if _, _, err := s.load(); err != nil {
			return "", err
		}
		if err := s.checkIssuer(ctx); err != nil {
			return "", err
		}
	}
	mu := lockFor(s.key)
	mu.Lock()
	defer mu.Unlock()
	rec, _, err := s.load()
	if err != nil {
		return "", err
	}
	if s.expired(rec) {
		// The store's credential lock spans processes, so a daemon and a
		// command never present one refresh token twice. It is held only for
		// the refresh, and the record is read again under it, since another
		// process may have refreshed meanwhile.
		unlock, err := s.store.Lock(s.key)
		if err != nil {
			return "", fmt.Errorf("lock login: %w", err)
		}
		defer unlock()
		var gen string
		if rec, gen, err = s.load(); err != nil {
			return "", err
		}
		if s.expired(rec) {
			if rec, err = s.refresh(ctx, rec, gen); err != nil {
				return "", err
			}
		}
	}
	return "Bearer " + rec.AccessToken, nil
}

func (s *TokenSource) expired(t *Tokens) bool {
	return !t.Expiry.IsZero() && !s.now().Add(expirySkew).Before(t.Expiry)
}

// load reads the stored tokens and checks that they are this server's.
func (s *TokenSource) load() (*Tokens, string, error) {
	raw, gen, err := s.store.Get(s.key)
	if errors.Is(err, secretstore.ErrNotFound) {
		return nil, "", unusable("no login is stored for this server")
	}
	if err != nil {
		return nil, "", fmt.Errorf("read login: %w", err)
	}
	var t Tokens
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, "", unusable("the stored login is unreadable")
	}
	s.scrub(t.AccessToken, t.RefreshToken)
	if t.Issuer != s.ref.Issuer || t.Resource != s.ref.Resource || t.ClientID != s.ref.ClientID || t.Resource != s.d.server.String() {
		return nil, "", unusable("the stored login is not for this server")
	}
	if t.Unusable {
		return nil, "", unusable("the issuer rejected its refresh")
	}
	if t.AccessToken == "" {
		return nil, "", unusable("the stored login holds no access token")
	}
	return &t, gen, nil
}

// checkIssuer reads the server's protected-resource metadata, sending no
// credential, and refuses the stored tokens and registration when it now
// names another issuer than the one recorded: the issuer of s.ref, which
// load checks the stored tokens against.
func (s *TokenSource) checkIssuer(ctx context.Context) error {
	prm, err := s.d.protectedResource(ctx)
	if err != nil {
		return err
	}
	if prm.Resource != s.d.server.String() {
		return unusable("the server's metadata no longer names its URL as the resource")
	}
	if len(prm.AuthorizationServers) == 0 || prm.AuthorizationServers[0] != s.ref.Issuer {
		return unusable("the server's metadata now names another issuer than the one recorded")
	}
	return nil
}

// registeredSecret is the client secret of the registration stored under the
// issuer, for the recorded client; empty when there is none.
func (s *TokenSource) registeredSecret(t *Tokens) (string, error) {
	raw, _, err := s.store.Get(RegistrationKey(t.Issuer))
	if errors.Is(err, secretstore.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read registration: %w", err)
	}
	var reg registration
	if json.Unmarshal(raw, &reg) != nil || reg.Issuer != t.Issuer || reg.ClientID != t.ClientID {
		return "", nil
	}
	s.scrub(reg.ClientSecret)
	return reg.ClientSecret, nil
}

// refresh makes one refresh request to the recorded issuer's token endpoint
// and stores the result. The new refresh token is in the store before the new
// access token is returned. A rejection marks the login unusable.
func (s *TokenSource) refresh(ctx context.Context, t *Tokens, gen string) (*Tokens, error) {
	if t.RefreshToken == "" {
		return nil, unusable("the access token has expired and the login holds no refresh token")
	}
	meta, err := s.d.issuerMetadata(ctx, t.Issuer)
	if err != nil {
		return nil, err
	}
	secret, err := s.registeredSecret(t)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", t.RefreshToken)
	form.Set("client_id", t.ClientID)
	if secret != "" {
		form.Set("client_secret", secret)
	}
	form.Set("resource", t.Resource)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	hc, done := s.d.clientFor(req.URL)
	defer done()
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("refresh: token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenBytes+1))
	if err != nil {
		return nil, fmt.Errorf("refresh: token response: %w", err)
	}
	if len(body) > maxTokenBytes {
		return nil, errors.New("refresh: token response is too large")
	}
	var tr struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
		Error        string `json:"error"`
	}
	jerr := json.Unmarshal(body, &tr)
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && jerr == nil && tr.Error == "invalid_grant" {
		// The issuer rejected the refresh token. A failure to reach the
		// issuer, a 5xx, an unreadable reply and any other error (a client
		// or request fault, a rate limit) are not a rejection of the login
		// and mark nothing.
		bad := *t
		bad.Unusable = true
		rec, merr := json.Marshal(&bad)
		if merr != nil {
			return nil, merr
		}
		// Written only over the login this refresh began with: one completed
		// meanwhile is not marked.
		if _, perr := s.store.PutIf(s.key, rec, gen); perr != nil {
			return nil, fmt.Errorf("%w: the issuer rejected the refresh and the mark could not be stored: %w", ErrLoginUnusable, perr)
		}
		return nil, unusable("the issuer rejected the refresh: %s", oneLine(tr.Error))
	}
	if jerr != nil {
		return nil, fmt.Errorf("refresh: token endpoint answered %d with no usable document", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || tr.Error != "" {
		return nil, fmt.Errorf("refresh: token endpoint answered %d: %s", resp.StatusCode, oneLine(tr.Error))
	}
	if tr.AccessToken == "" || !strings.EqualFold(tr.TokenType, "bearer") {
		return nil, errors.New("refresh: token response carries no bearer access token")
	}
	s.scrub(tr.AccessToken, tr.RefreshToken)
	n := *t
	n.AccessToken = tr.AccessToken
	if tr.RefreshToken != "" {
		n.RefreshToken = tr.RefreshToken
	}
	if tr.Scope != "" {
		n.Scope = tr.Scope
	}
	n.Expiry = time.Time{}
	if tr.ExpiresIn > 0 {
		n.Expiry = s.now().Add(time.Duration(tr.ExpiresIn) * time.Second)
	}
	rec, err := json.Marshal(&n)
	if err != nil {
		return nil, err
	}
	// Keep the generation: a refresh and a rotation do not change it. A login
	// completed while the refresh was in flight is a new assignment of
	// authority; the check and the write are one step under the store's lock.
	wrote, err := s.store.PutIf(s.key, rec, gen)
	if err != nil {
		return nil, fmt.Errorf("refresh: store tokens: %w", err)
	}
	if !wrote {
		return nil, unusable("the login was replaced during a refresh")
	}
	return &n, nil
}

// DecodeLogin reads the issuer, resource and client identifier from a stored
// login record, for mcp.PresentInputs. The record's generation is the store's.
func DecodeLogin(record []byte) (mcp.LoginIdentity, error) {
	var t Tokens
	if err := json.Unmarshal(record, &t); err != nil || t.Issuer == "" || t.Resource == "" || t.ClientID == "" {
		return mcp.LoginIdentity{}, errors.New("the stored login is unreadable")
	}
	return mcp.LoginIdentity{Issuer: t.Issuer, Resource: t.Resource, ClientID: t.ClientID}, nil
}

var (
	insufficientScope = regexp.MustCompile(`(?i)error="?insufficient_scope"?`)
	scopeParam        = regexp.MustCompile(`(?i)(?:^|[\s,;])scope="([^"]*)"`)
)

// MissingScope reports whether the response is the reply that the token lacks
// a scope, and the scope it names.
func MissingScope(resp *http.Response) (*MissingScopeError, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		return nil, false
	}
	for _, h := range resp.Header.Values("WWW-Authenticate") {
		if !insufficientScope.MatchString(h) {
			continue
		}
		e := &MissingScopeError{}
		if m := scopeParam.FindStringSubmatch(h); m != nil {
			e.Scope = oneLine(m[1])
		}
		return e, true
	}
	return nil, false
}

// Transport returns a round tripper that attaches the login's access token to
// requests to the configured server's origin and to no other, whatever the
// caller set, and that turns a missing-scope reply into a *MissingScopeError.
// next carries the request; it is the server's remote.Transport. The request
// is sent once.
func (s *TokenSource) Transport(next http.RoundTripper) http.RoundTripper {
	return &tokenTransport{s: s, next: next}
}

// Ready checks the stored login and the server's metadata and refreshes an
// expired access token now, before anything is sent, and returns Transport's
// round tripper with the metadata already read. A listing uses it, so an
// unusable login fails the listing as itself and not as a failed request.
func (s *TokenSource) Ready(ctx context.Context, next http.RoundTripper) (http.RoundTripper, error) {
	if _, err := s.Header(ctx); err != nil {
		return nil, err
	}
	t := &tokenTransport{s: s, next: next}
	t.checked.Store(true)
	return t, nil
}

type tokenTransport struct {
	s    *TokenSource
	next http.RoundTripper
	// checked is set once the server's metadata has been read for this
	// transport; later requests of the same listing or call do not read it.
	checked atomic.Bool
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Del("Authorization")
	toServer := originOf(req.URL) == originOf(t.s.d.server)
	if toServer {
		h, err := t.s.header(req.Context(), !t.checked.Load())
		if err != nil {
			return nil, err
		}
		t.checked.Store(true)
		req.Header.Set("Authorization", h)
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if toServer {
		if e, ok := MissingScope(resp); ok {
			_ = resp.Body.Close()
			return nil, e
		}
	}
	return resp, nil
}

// DecodeTokens reads a stored login record.
func DecodeTokens(record []byte) (*Tokens, error) {
	var t Tokens
	if err := json.Unmarshal(record, &t); err != nil {
		return nil, errors.New("the stored login is unreadable")
	}
	return &t, nil
}
