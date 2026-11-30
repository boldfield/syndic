package client

// The stored login of a remote server, for the listing and for a call (v9
// delta, section 7, "Use and refresh").

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp/auth"
	"github.com/boldfield/syndic/internal/secretstore"
)

// LoginStore is the secret store in a directory, where `syndic mcp login`
// writes, opened for reading logins on the first lookup that finds its file.
// A login completed after a LoginStore was made, even the one that creates
// the file, is found by the next lookup.
type LoginStore struct {
	dir   string
	mu    sync.Mutex
	store *secretstore.Store
}

// NewLoginStore returns the login store of dir. It opens and creates nothing.
func NewLoginStore(dir string) *LoginStore { return &LoginStore{dir: dir} }

// Store returns the opened store, or nil while no store file exists. A nil
// LoginStore gives nil.
func (l *LoginStore) Store() (*secretstore.Store, error) {
	if l == nil {
		return nil, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.store != nil {
		return l.store, nil
	}
	store, err := OpenLoginStore(l.dir)
	if err != nil {
		return nil, err
	}
	l.store = store
	return store, nil
}

// Create returns the store, creating its file when none exists: the store a
// server's identity reads the generations of its static secrets from. A nil
// LoginStore is an error.
func (l *LoginStore) Create() (*secretstore.Store, error) {
	if l == nil {
		return nil, errors.New("secret store: none configured")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.store != nil {
		return l.store, nil
	}
	store, err := secretstore.Open(l.dir)
	if err != nil {
		return nil, fmt.Errorf("secret store: %w", err)
	}
	l.store = store
	return store, nil
}

// LoginTokens returns the function that gives the token source of a remote
// server's stored login, under the same address settings login used, or nil
// when no login is stored for the server's URL. The store is looked up on
// each call; a nil logins gives nil for every server. onToken, when set,
// receives every token and client secret a source loads or receives, for the
// scrub list.
func LoginTokens(logins *LoginStore, onToken func(values ...string)) func(ctx context.Context, name string, cfg config.MCPServer) (*auth.TokenSource, error) {
	return func(_ context.Context, name string, cfg config.MCPServer) (*auth.TokenSource, error) {
		if cfg.Transport != "http" || cfg.Auth != nil {
			return nil, nil
		}
		store, err := logins.Store()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if store == nil {
			return nil, nil
		}
		ref, found, err := auth.FindLogin(store, cfg.URL)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if !found {
			return nil, nil
		}
		d, err := auth.NewDiscoverer(auth.Config{URL: cfg.URL, AddressAllow: cfg.AddressAllow, AuthOrigins: cfg.AuthOrigins})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		ts := auth.NewTokenSource(d, store, ref)
		ts.OnToken = onToken
		return ts, nil
	}
}

// OpenLoginStore opens the secret store in dir, where `syndic mcp login`
// writes, for reading the logins it holds. It returns nil, and creates
// nothing, when no store file exists there: no login has been stored.
func OpenLoginStore(dir string) (*secretstore.Store, error) {
	if _, err := os.Stat(filepath.Join(dir, secretstore.FileName)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	store, err := secretstore.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("secret store: %w", err)
	}
	return store, nil
}
